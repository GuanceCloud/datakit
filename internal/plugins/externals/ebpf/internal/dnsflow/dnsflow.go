//go:build linux
// +build linux

// Package dnsflow collects eBPF-network dnsflow metrics
package dnsflow

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/GuanceCloud/cliutils/logger"
	"github.com/GuanceCloud/cliutils/point"
	"github.com/google/gopacket/afpacket"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/networkdiag"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/pkg/cli"
)

const (
	srcNameM   = "dnsflow"
	inputName  = "ebpf-net/dnsflow"
	DNSTIMEOUT = time.Second * 6
)

const (
	defaultPendingQueryLimit = 65536
	maxPendingQueryLimit     = 1_000_000
	pendingQueryLimitEnv     = "DK_EBPF_DNSFLOW_PENDING_QUERY_LIMIT"
)

var l = logger.DefaultSLogger("ebpf")

func SetLogger(nl *logger.Logger) {
	l = nl
}

var k8sNetInfo *cli.K8sInfo

func SetK8sNetInfo(n *cli.K8sInfo) {
	k8sNetInfo = n
}

func NewDNSFlowTracer() *DNSFlowTracer {
	return &DNSFlowTracer{
		pInfoCh:           make(chan *DNSPacketInfo, 1024),
		pendingQueryLimit: dnsPendingQueryLimit(),
	}
}

type DNSFlowTracer struct {
	diagnostics       *networkdiag.Monitor
	statsMap          dnsPendingQueries
	timeoutSink       func(DNSQAKey, DNSStats)
	pInfoCh           chan *DNSPacketInfo
	packetQueueBytes  atomic.Int64
	pendingQueryLimit int
	nextLimitSweep    time.Time

	lastTPacketStats tpacketStatsSnapshot
	lossEpoch        atomic.Uint64
	appliedLossEpoch uint64
}

func (tracer *DNSFlowTracer) SetDiagnostics(m *networkdiag.Monitor) { tracer.diagnostics = m }

func dnsPendingQueryLimit() int {
	raw := strings.TrimSpace(os.Getenv(pendingQueryLimitEnv))
	if raw == "" {
		return defaultPendingQueryLimit
	}

	limit, err := strconv.Atoi(raw)
	if err != nil || limit <= 0 {
		l.Warnf("invalid %s=%q, use default %d", pendingQueryLimitEnv, raw, defaultPendingQueryLimit)
		return defaultPendingQueryLimit
	}
	if limit > maxPendingQueryLimit {
		return maxPendingQueryLimit
	}
	return limit
}

type tpacketStatsSnapshot struct {
	packets uint64
	drops   uint64
	freezes uint64
}

func (s *tpacketStatsSnapshot) observe(component string, packets, drops, freezes uint64) {
	var (
		deltaPackets uint64
		deltaDrops   uint64
		deltaFreezes uint64
	)
	if packets >= s.packets {
		deltaPackets = packets - s.packets
	}
	if drops >= s.drops {
		deltaDrops = drops - s.drops
	}
	if freezes >= s.freezes {
		deltaFreezes = freezes - s.freezes
	}
	exporter.AddTPacketStats(component, deltaPackets, deltaDrops, deltaFreezes)
	s.packets = packets
	s.drops = drops
	s.freezes = freezes
}

func (tracer *DNSFlowTracer) updateDNSStats(packetInfo *DNSPacketInfo, dnsRecord *DNSAnswerRecord) *DNSStats {
	if tracer == nil || packetInfo == nil {
		return nil
	}

	epoch := tracer.applyCaptureLoss()
	if packetInfo.LossEpoch < epoch {
		return nil
	}
	if packetInfo.QR && packetInfo.Key.Question == "" && packetInfo.Key.QuestionType == "" {
		// Some error responses omit the question. Match only one outstanding
		// transaction in that transport tuple and namespace.
		matched, unique := tracer.statsMap.Unique(packetInfo.Key)
		if !unique {
			exporter.IncBPFEventDrop("dnsflow", "response", "ambiguous_questionless")
			return nil
		}
		packetInfo.Key = matched
	}
	if !packetInfo.QR {
		if _, exists := tracer.statsMap.Get(packetInfo.Key); exists {
			return nil
		}
		if tracer.pendingQueryLimit <= 0 {
			tracer.pendingQueryLimit = defaultPendingQueryLimit
		}
		if tracer.statsMap.Len() >= tracer.pendingQueryLimit && time.Now().After(tracer.nextLimitSweep) {
			// Outages must not make every rejected query scan the full table.
			tracer.nextLimitSweep = time.Now().Add(time.Second)
			timeoutStats := tracer.checkTimeoutDNSQuery()
			if tracer.timeoutSink != nil {
				for key, stats := range timeoutStats {
					tracer.timeoutSink(key, stats)
				}
			}
			if len(timeoutStats) > 0 {
				exporter.AddCacheEvictions("dnsflow", "pending_queries", "timeout_on_limit", len(timeoutStats))
			}
		}
		// Expiration may have applied a newer loss epoch while the packet was waiting.
		if packetInfo.LossEpoch < tracer.applyCaptureLoss() {
			return nil
		}
		if tracer.statsMap.Len() >= tracer.pendingQueryLimit {
			exporter.IncBPFEventDrop("dnsflow", "query", "pending_query_limit")
			if tracer.diagnostics != nil {
				tracer.diagnostics.Count("dns_query_unknown", 1)
			}
			return nil
		}
		tracer.statsMap.Set(packetInfo.Key, DNSStats{TS: packetInfo.TS, RCODE: -1,
			QueryDomain: packetInfo.QueryDomain, QueryType: packetInfo.QueryType})
		return nil
	}
	stats, exists := tracer.statsMap.Get(packetInfo.Key)
	if !exists || packetInfo.TS.Before(stats.TS) {
		return nil
	}
	if stats.QueryDomain == "" {
		stats.QueryDomain = packetInfo.QueryDomain
	}
	if stats.QueryType == "" {
		stats.QueryType = packetInfo.QueryType
	}
	stats.RespTime, stats.RCODE = packetInfo.TS.Sub(stats.TS), int(packetInfo.RCODE)
	stats.Timeout = false
	tracer.statsMap.Delete(packetInfo.Key)
	if !stats.Responded {
		stats.Responded = true
		if dnsRecord != nil && packetInfo.RCODE == 0 {
			dnsRecord.addRecord(packetInfo)
		}
		tracer.observeDNS(packetInfo.Key, stats)
		return &stats
	}
	return nil
}

func (tracer *DNSFlowTracer) applyCaptureLoss() uint64 {
	epoch := tracer.lossEpoch.Load()
	if epoch != tracer.appliedLossEpoch {
		exporter.AddCacheEvictions("dnsflow", "pending_queries", "capture_loss", tracer.statsMap.Len())
		if tracer.diagnostics != nil {
			tracer.diagnostics.Health(map[string]int64{"dns_capture_loss_epoch_total": int64(epoch)}, nil)
			tracer.diagnostics.Observe(networkdiag.Observation{Entity: networkdiag.Entity{Scope: "collector", Service: "dns_capture"}, Type: "capture_loss", Level: "warn", Count: epoch - tracer.appliedLossEpoch, Partial: true,
				Sample: networkdiag.Sample{AtNS: time.Now().UnixNano(), Stage: "dns_capture", Detail: "capture loss invalidated pending DNS queries; missing responses are not reported as timeouts"}})
		}
		tracer.statsMap.Reset()
		tracer.appliedLossEpoch = epoch
	}
	return epoch
}

func (tracer *DNSFlowTracer) checkTimeoutDNSQuery() map[DNSQAKey]DNSStats {
	qaStats := map[DNSQAKey]DNSStats{}
	if tracer == nil {
		return qaStats
	}
	epoch := tracer.applyCaptureLoss()
	now := time.Now()
	tracer.statsMap.Range(func(k DNSQAKey, v DNSStats) {
		if !v.Responded && now.Sub(v.TS) > DNSTIMEOUT {
			v.Responded, v.Timeout = true, true
			qaStats[k] = v
		}
	})
	if !tracer.commitTimeoutDNSStats(epoch, qaStats) {
		return map[DNSQAKey]DNSStats{}
	}
	return qaStats
}

// Validate the loss boundary after collecting candidates, before publishing a
// missing response. Later loss belongs to a later observation boundary.
func (tracer *DNSFlowTracer) commitTimeoutDNSStats(epoch uint64, stats map[DNSQAKey]DNSStats) bool {
	if tracer.lossEpoch.Load() != epoch {
		tracer.applyCaptureLoss()
		return false
	}
	for key, stat := range stats {
		tracer.statsMap.Delete(key)
		tracer.observeDNS(key, stat)
	}
	return true
}

func (tracer *DNSFlowTracer) appendTimeoutDNSStats(agg *FlowAgg) {
	if tracer == nil || agg == nil {
		return
	}
	stats := tracer.checkTimeoutDNSQuery()
	for k, v := range stats {
		err := agg.Append(k, v)
		if err != nil {
			l.Debug(err)
		}
	}
}

func (tracer *DNSFlowTracer) newPacketReader() *dnsPacketReader {
	r := newDNSPacketReader()
	r.onLoss = func() { tracer.lossEpoch.Add(1) }
	return r
}

func (tracer *DNSFlowTracer) readPacket(ctx context.Context, tp *afpacket.TPacket) {
	if tracer == nil || tp == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if tracer.pInfoCh == nil {
		tracer.pInfoCh = make(chan *DNSPacketInfo, 1024)
	}

	reader := tracer.newPacketReader()
	defer tp.Close()
	defer tracer.finalDNSPacketStats(tp)
	defer func() { tracer.drainDNSPackets(tp, reader) }()
	lastStats := time.Now()
	for {
		if ctx.Err() != nil {
			return
		}
		d, ci, err := tp.ZeroCopyReadPacketData()
		ts := ci.Timestamp
		if time.Since(lastStats) >= time.Second {
			lastStats = time.Now()
			if _, s3, statErr := tp.SocketStats(); statErr == nil {
				drops := uint64(s3.Drops())
				if drops > tracer.lastTPacketStats.drops {
					tracer.lossEpoch.Add(1)
					reader = tracer.newPacketReader()
				}
				tracer.lastTPacketStats.observe("dnsflow", uint64(s3.Packets()), drops, uint64(s3.QueueFreezes()))
			} else {
				exporter.IncBPFMapObserveError("dnsflow", "packet_socket", "stats")
			}
		}
		if err != nil {
			select {
			case <-ctx.Done():
				return
			default:
			}
			if errors.Is(err, afpacket.ErrTimeout) {
				continue
			}
			tracer.lossEpoch.Add(1)
			reader = tracer.newPacketReader()
			exporter.IncBPFEventDrop("dnsflow", "packet", "read_error")
			continue
		}

		epoch := tracer.lossEpoch.Load()
		infos := reader.Decode(d, ts)
		if tracer.lossEpoch.Load() != epoch {
			reader = tracer.newPacketReader()
			continue
		}
		for _, pinfo := range infos {
			pinfo.LossEpoch = epoch
			if !tracer.enqueueDNSPacket(ctx, pinfo) {
				reader = tracer.newPacketReader()
				break
			}
		}
	}
}

func (tracer *DNSFlowTracer) Run(ctx context.Context, tp *afpacket.TPacket,
	gTag map[string]string, dnsRecord *DNSAnswerRecord,
) {
	if tracer == nil || tp == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if tracer.pInfoCh == nil {
		tracer.pInfoCh = make(chan *DNSPacketInfo, 1024)
	}

	if tracer.diagnostics != nil {
		tracer.diagnostics.Health(nil, map[string]bool{"dns_capture": true})
	}
	agg := FlowAgg{}
	tracer.timeoutSink = func(key DNSQAKey, stats DNSStats) {
		if err := agg.Append(key, stats); err != nil {
			l.Debug(err)
		}
	}
	defer func() { tracer.timeoutSink = nil }()
	readerDone := make(chan struct{})
	go func() { defer close(readerDone); tracer.readPacket(ctx, tp) }()
	flush := func() {
		pts := agg.ToPoint(gTag, k8sNetInfo)
		agg.Clean()
		if err := exporter.FeedPoint(inputName, point.Network, pts); err != nil {
			l.Error(err)
		}
	}
	func() {
		flushTicker := time.NewTicker(time.Second * 30)
		timeoutTicker := time.NewTicker(DNSTIMEOUT)
		defer flushTicker.Stop()
		defer timeoutTicker.Stop()
		for {
			select {
			case <-timeoutTicker.C:
				tracer.appendTimeoutDNSStats(&agg)
				exporter.ObserveAggEntries("dnsflow", agg.Len())
			case <-flushTicker.C:
				exporter.ObserveCacheEntries("dnsflow", "pending_queries", tracer.statsMap.Len())
				exporter.ObserveCacheEntries("dnsflow", "packet_queue", len(tracer.pInfoCh))
				exporter.ObserveCacheBytes("dnsflow", "packet_queue", tracer.packetQueueBytes.Load())
				tracer.appendTimeoutDNSStats(&agg)

				exporter.ObserveAggEntries("dnsflow", agg.Len())
				flushStart := time.Now()
				pts := agg.ToPoint(gTag, k8sNetInfo)
				agg.Clean()
				exporter.ObserveAggEntries("dnsflow", 0)
				if err := exporter.FeedPoint(inputName, point.Network, pts); err != nil {
					exporter.ObserveAggFlush("dnsflow", len(pts), time.Since(flushStart), "error")
					l.Error(err)
				} else {
					exporter.ObserveAggFlush("dnsflow", len(pts), time.Since(flushStart), "queued")
				}

			case pinfo := <-tracer.pInfoCh:
				tracer.consumeDNSPacket(pinfo, &agg, dnsRecord)
			case <-ctx.Done():
				<-readerDone
				for {
					select {
					case pinfo := <-tracer.pInfoCh:
						tracer.consumeDNSPacket(pinfo, &agg, dnsRecord)
					default:
						exporter.AddBPFEventDrop("dnsflow", "query", "shutdown_incomplete", uint64(tracer.statsMap.Len()))
						tracer.statsMap.Reset()
						exporter.ObserveCacheBytes("dnsflow", "packet_queue", tracer.packetQueueBytes.Load())
						flush()
						return
					}
				}
			}
		}
	}()
}
