//go:build linux
// +build linux

// Package protodec implements the protocol decoder
package protodec

import (
	"hash/maphash"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/spf13/cast"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/ntp"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netflow"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/pkg/cli"
)

const httpAggShards = 16

type httpAggShard struct {
	mu   sync.Mutex
	data map[aggKey]*aggValue
}

type HTTPAggP struct {
	window  sync.RWMutex
	init    sync.Once
	seed    maphash.Seed
	shards  [httpAggShards]httpAggShard
	entries atomic.Int64
	limit   int
}

func (agg *HTTPAggP) initialize() {
	agg.init.Do(func() {
		agg.seed = maphash.MakeSeed()
		if agg.limit <= 0 {
			agg.limit = httpAggLimit()
		}
	})
}

const (
	httpAggLimitEnv     = "DK_EBPF_L7FLOW_HTTP_AGG_LIMIT"
	defaultHTTPAggLimit = 32_768
	maxHTTPAggLimit     = 1_000_000
)

type aggKey struct {
	saddr, daddr, nataddr             [4]uint32
	sport, dport, natport, netns, pid uint32
	isV6, tcp                         bool

	sType string
	dType string

	httpVersion string
	method      string
	path        string
	dstDomain   string
	statusCode  int

	family    string
	direction string

	processName string

	pathTrunc bool
}

type aggValue struct {
	latency   int64
	count     int
	recvBytes int64
	sendBytes int64
}

func ConnNotNeedToFilter(conn *comm.ConnectionInfo) bool {
	if (conn.Saddr[0]|conn.Saddr[1]|conn.Saddr[2]|conn.Saddr[3]) == 0 ||
		(conn.Daddr[0]|conn.Daddr[1]|conn.Daddr[2]|conn.Daddr[3]) == 0 ||
		conn.Sport == 0 || conn.Dport == 0 {
		return false
	}
	if netflow.ConnAddrIsIPv4(conn.Meta) { // IPv4
		if (conn.Saddr[3]&0xff) == 127 && (conn.Daddr[3]&0xff) == 127 {
			return false
		}
	} else { // IPv6
		if conn.Saddr[2] == 0xffff0000 && conn.Daddr[2] == 0xffff0000 {
			if (conn.Saddr[3]&0xff) == 127 && (conn.Daddr[3]&0xff) == 127 {
				return false
			}
		} else if (conn.Saddr[0]|conn.Saddr[1]|conn.Saddr[2]) == 0 && conn.Saddr[3] == 0x01000000 &&
			(conn.Daddr[0]|conn.Daddr[1]|conn.Daddr[2]) == 0 && conn.Daddr[3] == 0x01000000 {
			return false
		}
	}
	return true
}

func (agg *HTTPAggP) Obs(conn *comm.ConnectionInfo, data *ProtoData) {
	if agg == nil || conn == nil || data == nil {
		return
	}

	if !ConnNotNeedToFilter(conn) {
		return
	}

	var key aggKey
	key.netns = conn.Netns
	key.pid = conn.Pid
	key.processName = conn.ProcessName

	// direction
	key.direction = data.Direction.String()

	// family
	isV6 := !netflow.ConnAddrIsIPv4(conn.Meta)
	// Only IPv4-mapped IPv6 may be normalized to IPv4. A zero IPv6
	// prefix does not change the actual address family (for example ::2).
	if isV6 && conn.Saddr[0] == 0 && conn.Saddr[1] == 0 && conn.Saddr[2] == 0xffff0000 &&
		conn.Daddr[0] == 0 && conn.Daddr[1] == 0 && conn.Daddr[2] == 0xffff0000 {
		isV6 = false
	}

	// ip type
	if isV6 {
		key.sType = netflow.ConnIPv6Type(conn.Saddr)
		key.dType = netflow.ConnIPv6Type(conn.Daddr)
		key.family = "IPv6"
	} else {
		key.sType = netflow.ConnIPv4Type(conn.Saddr[3])
		key.dType = netflow.ConnIPv4Type(conn.Daddr[3])
		key.family = "IPv4"
	}

	// saddr, daddr, sport, dport, transport
	key.saddr = conn.Saddr
	key.daddr = conn.Daddr
	key.isV6 = isV6
	if !isV6 {
		key.saddr = [4]uint32{0, 0, 0, conn.Saddr[3]}
		key.daddr = [4]uint32{0, 0, 0, conn.Daddr[3]}
	}

	if conn.NATDport != 0 && (conn.NATDaddr[0]|
		conn.NATDaddr[1]|conn.NATDaddr[2]|conn.NATDaddr[3]) != 0 {
		key.natport = conn.NATDport
		key.nataddr = conn.NATDaddr
		if !isV6 {
			key.nataddr = [4]uint32{0, 0, 0, conn.NATDaddr[3]}
		}
	}

	key.sport = conn.Sport
	key.dport = conn.Dport
	key.direction, key.sport, key.dport = netflow.NormalizeDirectionAndPorts(key.direction, key.sport, key.dport)

	key.tcp = netflow.ConnProtocolIsTCP(conn.Meta)
	summary := data.HTTP
	if summary == nil {
		// Accept older callers constructing ProtoData directly.
		summary = &HTTPTransaction{Path: data.KVs.Get(comm.FieldHTTPRoute).GetS(), Method: data.KVs.Get(comm.FieldHTTPMethod).GetS(),
			Host: data.KVs.Get(comm.FieldHTTPHost).GetS(), Version: data.KVs.Get(comm.FieldHTTPVersion).GetS(),
			ReadBytes: data.KVs.Get(comm.FieldBytesRead).GetI(), WrittenBytes: data.KVs.Get(comm.FieldBytesWritten).GetI()}
		summary.Status, _ = strconv.Atoi(data.KVs.Get(comm.FieldHTTPStatusCode).GetS())
	}
	key.path, key.method, key.dstDomain, key.statusCode, key.httpVersion = summary.Path, summary.Method, summary.Host, summary.Status, summary.Version
	rcv, snd := summary.ReadBytes, summary.WrittenBytes
	if key.dstDomain != "" && data.Direction == comm.DOut {
		transport := "udp"
		if key.tcp {
			transport = "tcp"
		}
		netflow.RecordPeerDomain(netflow.U32BEToIP(key.daddr, key.isV6).String(), key.dport, transport, strconv.FormatUint(uint64(key.netns), 10), key.dstDomain)
	}

	agg.initialize()
	// One read lock pins the aggregation window while independent shards update.
	// Export detaches the whole window atomically, so a transaction is in one report.
	agg.window.RLock()
	defer agg.window.RUnlock()
	shard := &agg.shards[maphash.Comparable(agg.seed, key)%httpAggShards]
	shard.mu.Lock()
	defer shard.mu.Unlock()
	if shard.data == nil {
		shard.data = make(map[aggKey]*aggValue)
	}
	if v, ok := shard.data[key]; ok {
		v.count++
		v.latency += data.Cost
		v.recvBytes += rcv
		v.sendBytes += snd
		return
	}
	for {
		count := agg.entries.Load()
		if count >= int64(agg.limit) {
			exporter.IncBPFEventDrop("l7flow", "http_agg", "limit")
			return
		}
		if agg.entries.CompareAndSwap(count, count+1) {
			break
		}
	}
	shard.data[key] = &aggValue{count: 1, latency: data.Cost, recvBytes: rcv, sendBytes: snd}
}

func (agg *HTTPAggP) Proto() L7Protocol {
	return ProtoHTTP
}

func (agg *HTTPAggP) Len() int {
	if agg == nil {
		return 0
	}
	return int(agg.entries.Load())
}

func (agg *HTTPAggP) Export(tags map[string]string, k8sInfo *cli.K8sInfo) []*point.Point {
	agg.window.Lock()
	var windows [httpAggShards]map[aggKey]*aggValue
	for i := range agg.shards {
		windows[i] = agg.shards[i].data
		agg.shards[i].data = nil
	}
	agg.entries.Store(0)
	agg.window.Unlock()
	var result []*point.Point
	pTime := ntp.Now()
	for _, data := range windows {
		for k, v := range data {
			if pt, err := kv2point(&k, v, pTime, tags, k8sInfo); err != nil {
				log.Debug(err)
			} else {
				result = append(result, pt)
			}
		}
	}
	return result
}

func (agg *HTTPAggP) Cleanup() {
	agg.window.Lock()
	defer agg.window.Unlock()
	for i := range agg.shards {
		agg.shards[i].data = nil
	}
	agg.entries.Store(0)
}

func newHTTPAggP(p L7Protocol) AggPool { return &HTTPAggP{limit: httpAggLimit()} }

func httpAggLimit() int {
	raw := strings.TrimSpace(os.Getenv(httpAggLimitEnv))
	if raw == "" {
		return defaultHTTPAggLimit
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit <= 0 {
		log.Warnf("invalid %s=%q, use default %d", httpAggLimitEnv, raw, defaultHTTPAggLimit)
		return defaultHTTPAggLimit
	}
	if limit > maxHTTPAggLimit {
		return maxHTTPAggLimit
	}
	return limit
}

func kv2point(key *aggKey, value *aggValue, pTime time.Time,
	addTags map[string]string, k8sNetInfo *cli.K8sInfo,
) (*point.Point, error) {
	base := netflow.BaseKey{SAddr: netflow.U32BEToIP(key.saddr, key.isV6).String(), DAddr: netflow.U32BEToIP(key.daddr, key.isV6).String(),
		SPort: key.sport, DPort: key.dport, DNATPort: key.natport, PID: int(key.pid), NetNS: strconv.FormatUint(uint64(key.netns), 10), Transport: "udp"}
	if key.tcp {
		base.Transport = "tcp"
	}
	if key.natport != 0 {
		base.DNATAddr = netflow.U32BEToIP(key.nataddr, key.isV6).String()
	}
	tags := map[string]string{
		"family": key.family,

		"direction": key.direction,
		"transport": base.Transport,

		"src_ip": base.SAddr,
		"dst_ip": base.DAddr,

		"src_ip_type": key.sType,
		"dst_ip_type": key.dType,

		"pid":   strconv.FormatUint(uint64(key.pid), 10),
		"netns": base.NetNS,
	}

	if base.DNATAddr != "" && base.DNATPort != 0 {
		tags["dst_nat_ip"] = base.DNATAddr
		tags["dst_nat_port"] = strconv.FormatInt(int64(base.DNATPort), 10)
		log.Debugf("httpflow NAT point: dst=%s:%d nat=%s:%d transport=%s netns=%s process=%s",
			base.DAddr, key.dport, base.DNATAddr, base.DNATPort,
			base.Transport, base.NetNS, key.processName)
	} else {
		tags["dst_nat_ip"] = NoValue
		tags["dst_nat_port"] = NoValue
	}

	tags["process_name"] = key.processName

	if key.sport == math.MaxUint32 {
		tags["src_port"] = "*"
	} else {
		tags["src_port"] = cast.ToString(key.sport)
	}

	if key.dport == math.MaxUint32 {
		tags["dst_port"] = "*"
	} else {
		tags["dst_port"] = cast.ToString(key.dport)
	}

	if key.dstDomain != "" {
		tags["dst_domain"] = key.dstDomain
		if key.direction == netflow.DirectionIncoming {
			tags["server_domain"] = key.dstDomain
		}
	} else if domain := netflow.LookupPeerDomain(base.DAddr, key.dport, base.Transport, base.NetNS); domain != "" {
		tags["dst_domain"] = domain
	}

	for k, v := range addTags {
		if _, ok := tags[k]; !ok {
			tags[k] = v
		}
	}

	fields := map[string]any{
		"method":       key.method,
		"http_version": key.httpVersion,
		"path":         key.path,

		"status_code": key.statusCode,
		"latency":     value.latency / int64(value.count),

		"bytes_read":    value.recvBytes,
		"bytes_written": value.sendBytes,

		"truncated": key.pathTrunc,

		"count": value.count,
	}

	tags = netflow.AddK8sTags2Map(k8sNetInfo, &base, tags)

	tags, fields = netflow.AddClientServerInf(tags, fields)

	kvs := point.NewTags(tags)
	kvs = append(kvs, point.NewKVs(fields)...)
	pt := point.NewPoint("httpflow", kvs, append(
		point.CommonLoggingOptions(), point.WithTime(pTime))...)
	return pt, nil
}
