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
		pInfoCh:           make(chan *DNSPacketInfo, dnsPacketQueueSlots),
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

// gopacket keeps accumulated PACKET_STATISTICS in uint32 counters.
func packetStatsDelta(current, previous uint64) uint64 {
	return uint64(uint32(current) - uint32(previous))
}

func (s *tpacketStatsSnapshot) observe(component string, packets, drops, freezes uint64) {
	exporter.AddTPacketStats(component, packetStatsDelta(packets, s.packets), packetStatsDelta(drops, s.drops), packetStatsDelta(freezes, s.freezes))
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
		// Answer filtering and CNAME attribution need the same query anchor.
		packetInfo.QueryDomain, packetInfo.QueryType = matched.Question, matched.QuestionType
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
			QueryDomain: packetInfo.QueryDomain, QueryType: packetInfo.QueryType, unverifiedTCP: packetInfo.unverifiedTCP})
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
			if v.unverifiedTCP {
				// A midstream start cannot distinguish new I/O from retransmitted
				// bytes of a retired generation. Do not turn that uncertainty into
				// a network timeout after the bounded identity cache expires.
				tracer.statsMap.Delete(k)
				exporter.IncBPFEventDrop("dnsflow", "query", "unverified_tcp_timeout")
				if tracer.diagnostics != nil {
					tracer.diagnostics.Count("dns_query_unknown", 1)
				}
				return
			}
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
	tracer.readPackets(ctx, tp, func() (dnsCaptureSocket, error) { return NewTPacketDNS() })
}

// Rebuild the failed socket while keeping matching and export workers alive.
func (tracer *DNSFlowTracer) readPackets(ctx context.Context, tp dnsCaptureSocket, open func() (dnsCaptureSocket, error)) {
	if ctx == nil {
		ctx = context.Background()
	}
	if tracer.pInfoCh == nil {
		tracer.pInfoCh = make(chan *DNSPacketInfo, dnsPacketQueueSlots)
	}
	defer tracer.captureHealth(false)
	for {
		err := tracer.readPacketSocket(ctx, tp)
		if ctx.Err() != nil {
			return
		}
		tracer.captureHealth(false)
		l.Warnf("restart DNS packet socket after read error: %v", err)
		var lastOpenError time.Time
		for {
			retry := time.NewTimer(time.Second)
			select {
			case <-ctx.Done():
				retry.Stop()
				return
			case <-retry.C:
			}
			tp, err = open()
			if err == nil {
				break
			}
			if time.Since(lastOpenError) >= time.Minute {
				l.Warnf("reopen DNS packet socket: %v", err)
				lastOpenError = time.Now()
			}
		}
		tracer.captureHealth(true)
	}
}

func (tracer *DNSFlowTracer) captureHealth(available bool) {
	if tracer.diagnostics != nil {
		tracer.diagnostics.Health(nil, map[string]bool{"dns_capture": available})
	}
}

func (tracer *DNSFlowTracer) readPacketSocket(ctx context.Context, tp dnsCaptureSocket) error {
	// PACKET_STATISTICS belongs to this socket, not the previous session.
	tracer.lastTPacketStats = tpacketStatsSnapshot{}
	reader := tracer.newPacketReader()
	defer tp.Close()
	defer tracer.finalDNSPacketStats(tp)
	defer func() {
		if ctx.Err() != nil {
			tracer.drainDNSPackets(tp, reader)
		}
	}()
	lastStats := time.Now()
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		d, ci, err := tp.ZeroCopyReadPacketData()
		ts := ci.Timestamp
		if time.Since(lastStats) >= time.Second {
			lastStats = time.Now()
			if _, s3, statErr := tp.SocketStats(); statErr == nil {
				drops := uint64(s3.Drops())
				if packetStatsDelta(drops, tracer.lastTPacketStats.drops) > 0 {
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
				return ctx.Err()
			default:
			}
			if errors.Is(err, afpacket.ErrTimeout) {
				continue
			}
			tracer.lossEpoch.Add(1)
			exporter.IncBPFEventDrop("dnsflow", "packet", "read_error")
			return err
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
	gTag map[string]string, dnsRecord *DNSAnswerRecord, interval time.Duration,
) {
	if tracer == nil || tp == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if tracer.pInfoCh == nil {
		tracer.pInfoCh = make(chan *DNSPacketInfo, dnsPacketQueueSlots)
	}

	tracer.captureHealth(true)
	readerDone := make(chan struct{})
	go func() { defer close(readerDone); tracer.readPacket(ctx, tp) }()
	tracer.runPackets(ctx, readerDone, dnsRecord, interval, func(snapshot FlowAgg) {
		flushStart := time.Now()
		pts := snapshot.ToPoint(gTag, k8sNetInfo)
		n := len(pts)
		if err := exporter.FeedPoint(inputName, point.Network, pts); err != nil {
			exporter.ObserveAggFlush("dnsflow", n, time.Since(flushStart), "error")
			l.Error(err)
		} else {
			exporter.ObserveAggFlush("dnsflow", n, time.Since(flushStart), "queued")
		}
	})
}

// The packet consumer owns query matching and the active aggregate. A single
// export worker owns each detached window, so tag resolution, encoding and output
// backpressure cannot pause capture consumption. A busy exporter leaves the
// current window accumulating under the existing aggregate limit.
func (tracer *DNSFlowTracer) runPackets(ctx context.Context, readerDone <-chan struct{},
	dnsRecord *DNSAnswerRecord, interval time.Duration, export func(FlowAgg),
) {
	if interval <= 0 {
		interval = time.Minute
	}
	flushTicker := time.NewTicker(interval)
	defer flushTicker.Stop()
	agg := FlowAgg{}
	if k8sNetInfo != nil {
		agg.pods = k8sNetInfo
	}
	tracer.timeoutSink = func(key DNSQAKey, stats DNSStats) {
		if err := agg.Append(key, stats); err != nil {
			l.Debug(err)
		}
	}
	defer func() { tracer.timeoutSink = nil }()
	snapshots := make(chan FlowAgg)
	exportDone := make(chan struct{})
	go func() {
		defer close(exportDone)
		for snapshot := range snapshots {
			export(snapshot)
		}
	}()
	defer func() {
		if agg.Len() > 0 {
			snapshots <- agg
		}
		close(snapshots)
		<-exportDone
	}()
	timeoutTicker := time.NewTicker(DNSTIMEOUT)
	defer timeoutTicker.Stop()
	for {
		select {
		case <-timeoutTicker.C:
			tracer.appendTimeoutDNSStats(&agg)
			exporter.ObserveAggEntries("dnsflow", agg.Len())
		case <-flushTicker.C:
			exporter.ObserveCacheEntries("dnsflow", "service_clients", len(agg.services))
			exporter.ObserveCacheEntries("dnsflow", "pending_queries", tracer.statsMap.Len())
			exporter.ObserveCacheEntries("dnsflow", "packet_queue", len(tracer.pInfoCh))
			exporter.ObserveCacheBytes("dnsflow", "packet_queue", tracer.packetQueueBytes.Load())
			tracer.appendTimeoutDNSStats(&agg)
			if agg.Len() > 0 {
				select {
				case snapshots <- agg:
					agg = FlowAgg{limit: agg.limit, pods: agg.pods}
				default:
				}
			}
			exporter.ObserveAggEntries("dnsflow", agg.Len())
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
					return
				}
			}
		}
	}
}
