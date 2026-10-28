//go:build linux
// +build linux

package l4log

import (
	"strconv"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netrole"

	"github.com/goccy/go-json"

	"github.com/GuanceCloud/cliutils/point"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/ntp"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netflow"
)

const chunkTimeoutDuration = int64(time.Second * 30)

func formatUintPair(a, b uint64) string {
	var buf [41]byte
	dst := strconv.AppendUint(buf[:0], a, 10)
	dst = append(dst, '_')
	dst = strconv.AppendUint(dst, b, 10)
	return string(dst)
}

type httpLogTCPSummary struct {
	TXBytes   int64 `json:"tx_bytes"`
	RXBytes   int64 `json:"rx_bytes"`
	TXPackets int64 `json:"tx_packets"`
	RXPackets int64 `json:"rx_packets"`
	TXRetrans int   `json:"tx_retrans"`
	RXRetrans int   `json:"rx_retrans"`
}

type httpLogMessage struct {
	L4Proto string            `json:"l4_proto"`
	L7Proto string            `json:"l7_proto"`
	HTTP    *HTTPLogElem      `json:"http"`
	TCP     httpLogTCPSummary `json:"tcp"`
}

type http2LogMessage struct {
	L4Proto string        `json:"l4_proto"`
	L7Proto string        `json:"l7_proto"`
	HTTP2   *HTTP2LogElem `json:"http2"`
}

const (
	maxFeedCount = 32
)

const baseTagCacheTTL = time.Minute

func needConnMapFullScan(pool *connMap, timeout time.Duration, force bool) bool {
	if force || pool == nil {
		return true
	}
	if time.Since(pool.tn) >= timeout {
		return true
	}
	if enableNetlog && time.Since(pool.lastFullScan) >= time.Duration(chunkTimeoutDuration) {
		return true
	}
	return false
}

// Capture and gather share a bounded dirty-key ring under the connection lock.
// Each pass consumes its starting prefix; packets arriving during encoding keep
// their new markers for the next pass. No iterator or duplicate key buffer escapes.
func (conns *TCPConns) feedNetworkLog(pool *connMap,
	cal2mslDelete bool, forceDelete bool, fullScan bool, flushTCP bool, nicIPList []string,
) {
	if pool == nil {
		return
	}
	tn := ntp.Now()
	ts := tn.UnixNano()
	var logOpt []point.Option
	if enableNetlog {
		logOpt = append(point.CommonLoggingOptions(), point.WithTime(tn))
	}
	conns.conns.Lock()
	if fullScan {
		for k := range pool.m {
			pool.markDirty(k)
		}
		pool.lastFullScan = tn
	}
	count := pool.dirtyCount
	conns.conns.Unlock()
	// Only one connection's payload leaves the capture state at a time. This
	// keeps a slow encoder from retaining a second namespace-sized working set.
	pts := make([]*point.Point, 0, maxFeedCount)
	emit := func(pt *point.Point) {
		pts = append(pts, pt)
		if len(pts) >= maxFeedCount {
			conns.feedDetachedNetworkLog(pts)
			pts = make([]*point.Point, 0, maxFeedCount)
		}
	}
	for i := 0; i < count; i++ {
		snapshot := conns.snapshotNetworkLogEntry(pool, cal2mslDelete, forceDelete, ts, flushTCP, nicIPList)
		snapshot.emit(logOpt, conns.nsUID, emit)
	}
	conns.feedDetachedNetworkLog(pts)
	conns.conns.Lock()
	pool.trimDirty()
	conns.conns.Unlock()
}

func (conns *TCPConns) snapshotNetworkLogEntry(pool *connMap, waiting, force bool, ts int64, flushTCP bool, nics []string) networkLogSnapshot {
	conns.conns.Lock()
	k, pending := pool.popDirty()
	if !pending {
		conns.conns.Unlock()
		return networkLogSnapshot{}
	}
	v, ok := pool.get(k)
	if !ok || v == nil {
		conns.conns.Unlock()
		return networkLogSnapshot{}
	}
	first, last, needRole := v.firstSeenTS, v.lastGetTS, v.tcpInfo.roleSource < netrole.Observed
	v6, local := v.v6, v.sMACEQ
	conns.conns.Unlock()
	role, source := "", netrole.Unknown
	if needRole {
		if first > 0 {
			role, source = netflow.ResolvePacketRole(k.SrcIP, k.DstIP, uint32(k.SrcPort), uint32(k.DstPort), conns.nsUID, first, last)
		}
		if source == netrole.Unknown && conns.portListen.Query(conns.nsUID, &k, v6, local) == directionIncoming {
			role, source = netflow.DirectionIncoming, netrole.Listener
		}
	}
	conns.conns.Lock()
	defer conns.conns.Unlock()
	current, found := pool.get(k)
	if !found || current != v || current.firstSeenTS != first {
		return networkLogSnapshot{}
	}
	remove := force
	if waiting {
		remove = remove || v.reuseByNxt || ts-v.lastGetTS >= twoMSL.Nanoseconds()
	} else {
		remove = remove || v.tcpInfo.Closed() || ts-v.lastGetTS >= defaultTCPKeepAlive.Nanoseconds()
	}
	if remove {
		pool.delete(k)
	}
	v.tcpInfo.metric.RTT = v.tcpInfo.rtt.getRTT() / int64(time.Microsecond)
	if v.tcpInfo.Closed() && !v.tcpInfo.metric.recClose[0] {
		v.tcpInfo.metric.recClose = [2]bool{true, true}
	}
	resolved := v.tcpInfo.direction.String()
	if source > v.tcpInfo.roleSource {
		resolved = role
	}
	direction := v.tcpInfo.direction
	switch resolved {
	case netflow.DirectionIncoming:
		direction = directionIncoming
	case netflow.DirectionOutgoing:
		direction = directionOutgoing
	}
	// Resolve the key once per reporting window, using the latest role. Detail
	// gathers must not split one connection's counters between old and new keys.
	if flushTCP || remove {
		conns.agg.Append(&k, &v.tcpInfo.metric, conns.nsUID, direction, v.v6, v.sMACEQ, nics)
	}
	return conns.detachNetworkLog(&k, v, remove, ts, nics, resolved)
}

func (conns *TCPConns) feedDetachedNetworkLog(pts []*point.Point) {
	if len(pts) == 0 {
		return
	}
	feed := conns.feed
	if feed == nil {
		// Payload ownership has left capture and no connection lock is held.
		// A bounded wait can absorb output bursts without stalling the reader.
		feed = exporter.FeedSelectedPoint
	}
	if err := feed("bpf-netlog/netlog", point.Logging, pts); err != nil {
		log.Errorf("feed point(total %d) failed: %v", len(pts), err)
	}
}

func buildCommKVs(k *PMeta, v *PValue, conns *TCPConns, resolved ...string) point.KVs {
	now := ntp.Now().UnixNano()
	dir := v.tcpInfo.direction.String()
	if v.tcpInfo.roleSource < netrole.Observed {
		if len(resolved) > 0 {
			dir = resolved[0]
		} else {
			dir = packetDirection(k, v, conns)
		}
	}
	runtimeTags := conns.runtimeTags()

	cacheBaseKVs := netlogBaseKVsCacheEnabled()
	if cacheBaseKVs {
		if cached := v.baseKVsCache; len(cached) > 0 &&
			v.baseTagsCacheDir == dir &&
			now-v.baseTagsCacheTS < baseTagCacheTTL.Nanoseconds() {
			return appendCommDynamicKVs(cloneBaseKVs(cached, len(runtimeTags)+10), k, conns.nsUID, runtimeTags)
		}
	} else {
		v.baseKVsCache = nil
		v.baseTagsCacheTS = 0
		v.baseTagsCacheDir = ""
	}

	kvs := make(point.KVs, 0, 18)
	kvs = appendStringTagKVFast(kvs, "src_ip", k.SrcIP)
	kvs = appendStringTagKVFast(kvs, "dst_ip", k.DstIP)
	kvs = appendStringTagKVFast(kvs, "src_port", strconv.FormatInt(int64(k.SrcPort), 10))
	kvs = appendStringTagKVFast(kvs, "dst_port", strconv.FormatInt(int64(k.DstPort), 10))
	kvs = appendStringTagKVFast(kvs, "l4_proto", "tcp")
	kvs = appendStringTagKVFast(kvs, "nic_mac", conns.ifaceNameMAC[1])
	kvs = appendStringTagKVFast(kvs, "nic_name", conns.ifaceNameMAC[0])
	kvs = appendStringTagKVFast(kvs, "nic_traceid", formatUintPair(uint64(v.tcpInfo.synSeq), uint64(v.tcpInfo.synAckSeq)))
	kvs = appendStringTagKVFast(kvs, "netns", conns.nsUID)
	kvs = appendStringTagKVFast(kvs, "vni_id", strconv.FormatInt(int64(k.VNIID), 10))
	kvs = appendStringTagKVFast(kvs, "vxlan_packet", strconv.FormatBool(k.VXLAN))
	kvs = appendStringTagKVFast(kvs, "host_network", strconv.FormatBool(conns.hostNetwork))
	kvs = appendStringTagKVFast(kvs, "virtual_nic", strconv.FormatBool(conns.virtualNIC))

	if v.connTraceID != nil {
		kvs = appendStringTagKVFast(kvs, "inner_traceid", v.connTraceID.StringHex())
	}

	switch dir {
	case netflow.DirectionOutgoing:
		kvs = appendStringTagKVFast(kvs, "conn_side", "client")
		kvs = appendStringTagKVFast(kvs, "client_ip", k.SrcIP)
		kvs = appendStringTagKVFast(kvs, "client_port", strconv.FormatInt(int64(k.SrcPort), 10))
		kvs = appendStringTagKVFast(kvs, "server_ip", k.DstIP)
		kvs = appendStringTagKVFast(kvs, "server_port", strconv.FormatInt(int64(k.DstPort), 10))
	case netflow.DirectionIncoming:
		kvs = appendStringTagKVFast(kvs, "conn_side", "server")
		kvs = appendStringTagKVFast(kvs, "client_ip", k.DstIP)
		kvs = appendStringTagKVFast(kvs, "client_port", strconv.FormatInt(int64(k.DstPort), 10))
		kvs = appendStringTagKVFast(kvs, "server_ip", k.SrcIP)
		kvs = appendStringTagKVFast(kvs, "server_port", strconv.FormatInt(int64(k.SrcPort), 10))
	default:
		kvs = appendStringTagKVFast(kvs, "conn_side", "unknown")
	}

	kvs = appendStringTagKVFast(kvs, "direction", dir)

	if cacheBaseKVs {
		v.baseKVsCache = kvs
		v.baseTagsCacheTS = now
		v.baseTagsCacheDir = dir
	}
	return appendCommDynamicKVs(cloneBaseKVs(kvs, len(runtimeTags)+10), k, conns.nsUID, runtimeTags)
}

func appendCommDynamicKVs(kvs point.KVs, k *PMeta, nsUID string, runtimeTags map[string]string) point.KVs {
	if k != nil {
		key := netflow.BaseKey{
			SAddr: k.SrcIP, DAddr: k.DstIP,
			SPort: uint32(k.SrcPort), DPort: uint32(k.DstPort),
			Transport: "tcp", NetNS: nsUID,
		}
		destination, server := flowDomains(&key, kvs.Get("direction").GetS())
		if destination != "" {
			kvs = appendStringTagKVFast(kvs, "dst_domain", destination)
		}
		if server != "" {
			kvs = appendStringTagKVFast(kvs, "server_domain", server)
		}
		kvs = appendTagMapKVs(kvs, netflow.AddK8sTags2Map(k8sNetInfo, &key, map[string]string{"direction": kvs.Get("direction").GetS()}), map[string]struct{}{"direction": {}})
	}
	return appendTagMapKVs(kvs, runtimeTags, nil)
}

func cloneBaseKVs(base point.KVs, extra int) point.KVs {
	dst := make(point.KVs, len(base), len(base)+extra)
	copy(dst, base)
	return dst
}

func appendTagMapKVs(base point.KVs, tags map[string]string, skip map[string]struct{}) point.KVs {
	if len(tags) == 0 {
		return base
	}

	dst := base
	for key, val := range tags {
		if skip != nil {
			if _, ok := skip[key]; ok {
				continue
			}
		}
		if containsKVKey(dst, key) {
			continue
		}
		dst = appendStringTagKVFast(dst, key, val)
	}
	return dst
}

func containsKVKey(kvs point.KVs, key string) bool {
	for _, kv := range kvs {
		if kv != nil && kv.Key == key {
			return true
		}
	}
	return false
}

func appendStringTagKVFast(kvs point.KVs, key, val string) point.KVs {
	return append(kvs, &point.Field{
		Key:   key,
		Val:   &point.Field_S{S: val},
		IsTag: true,
	})
}

func appendStringFieldKVFast(kvs point.KVs, key, val string) point.KVs {
	return append(kvs, &point.Field{
		Key: key,
		Val: &point.Field_S{S: val},
	})
}

func appendBoolFieldKVFast(kvs point.KVs, key string, val bool) point.KVs {
	return append(kvs, &point.Field{
		Key: key,
		Val: &point.Field_B{B: val},
	})
}

func appendFloatFieldKVFast(kvs point.KVs, key string, val float64) point.KVs {
	return append(kvs, &point.Field{
		Key: key,
		Val: &point.Field_F{F: val},
	})
}

func appendIntFieldKVFast(kvs point.KVs, key string, val int64) point.KVs {
	return append(kvs, &point.Field{
		Key: key,
		Val: &point.Field_I{I: val},
	})
}

func appendUintFieldKVFast(kvs point.KVs, key string, val uint64) point.KVs {
	return append(kvs, &point.Field{
		Key: key,
		Val: &point.Field_U{U: val},
	})
}

func buildHTTPLog(k *PMeta, v *PValue, elem *HTTPLogElem, baseKVs point.KVs,
	agg *FlowAggHTTP, nsUID string, nicIPList []string,
) (point.KVs, int64, bool, error) {
	waitRespDur := httpResponseWait(elem.txFirstByteTS, elem.rxLastByteTS, elem.rxFirstByteTS, elem.txLastByteTS)
	if agg != nil {
		agg.Append(k, elem, nsUID, v.v6, v.sMACEQ, nicIPList, waitRespDur)
	}
	kvs := cloneBaseKVs(baseKVs, 34)
	kvs = appendHTTPDomainTags(kvs, k, elem.Direction, elem.Host, nsUID)

	// tags
	kvs = appendStringTagKVFast(kvs, "trace_id", elem.TraceID)
	kvs = appendStringTagKVFast(kvs, "parent_id", elem.ParentID)
	kvs = appendStringTagKVFast(kvs, "l7_proto", "http")
	kvs = appendStringTagKVFast(kvs, "http_path", elem.Path)
	kvs = appendIntFieldKVFast(kvs, "http_status_code", int64(elem.StatusCode))
	kvs = appendStringTagKVFast(kvs, "http_method", elem.Method)
	if elem.TraceProvider != "" {
		kvs = appendStringFieldKVFast(kvs, "trace_provider", elem.TraceProvider)
	}
	if elem.UserAgent != "" {
		kvs = appendStringFieldKVFast(kvs, "http_user_agent", elem.UserAgent)
	}
	if elem.ReqContentType != "" {
		kvs = appendStringFieldKVFast(kvs, "http_req_content_type", elem.ReqContentType)
	}
	if elem.RespContentType != "" {
		kvs = appendStringFieldKVFast(kvs, "http_resp_content_type", elem.RespContentType)
	}
	if elem.ReqContentLength != nil {
		kvs = appendIntFieldKVFast(kvs, "http_req_content_length", *elem.ReqContentLength)
	}
	if elem.RespContentLength != nil {
		kvs = appendIntFieldKVFast(kvs, "http_resp_content_length", *elem.RespContentLength)
	}
	if elem.HeaderCount > 0 {
		kvs = appendIntFieldKVFast(kvs, "http_header_count", int64(elem.HeaderCount))
		kvs = appendIntFieldKVFast(kvs, "http_header_bytes", int64(elem.HeaderBytes))
	}
	kvs = appendStringFieldKVFast(kvs, "req_seq", strconv.FormatInt(int64(elem.reqSeq), 10))
	kvs = appendStringFieldKVFast(kvs, "resp_seq", strconv.FormatInt(int64(elem.respSeq), 10))
	kvs = appendStringTagKVFast(kvs, "l7_traceid", formatUintPair(uint64(elem.reqSeq), uint64(elem.respSeq)))

	if elem.Direction == DOutging {
		kvs = appendIntFieldKVFast(kvs, "tx_seq", int64(elem.reqSeq))
		kvs = appendIntFieldKVFast(kvs, "rx_seq", int64(elem.respSeq))
	} else {
		kvs = appendIntFieldKVFast(kvs, "tx_seq", int64(elem.respSeq))
		kvs = appendIntFieldKVFast(kvs, "rx_seq", int64(elem.reqSeq))
	}

	reqTS, reqDlDur, respDlDur := httpTransferTiming(elem.Direction,
		elem.txFirstByteTS, elem.txLastByteTS, elem.rxFirstByteTS, elem.rxLastByteTS)

	kvs = appendFloatFieldKVFast(kvs, "cost_req_sent", reqDlDur)
	kvs = appendFloatFieldKVFast(kvs, "cost_cnt_dl", respDlDur)

	// conv to millsecond
	kvs = appendFloatFieldKVFast(kvs, "cost_resp_wait", float64(waitRespDur)/float64(time.Millisecond))

	// same as tcp
	kvs = appendIntFieldKVFast(kvs, "tx_packets", elem.txPkts)
	kvs = appendIntFieldKVFast(kvs, "rx_packets", elem.rxPkts)
	kvs = appendIntFieldKVFast(kvs, "tx_bytes", elem.txBytes)
	kvs = appendIntFieldKVFast(kvs, "rx_bytes", elem.rxBytes)
	kvs = appendIntFieldKVFast(kvs, "tx_retrans", int64(elem.txRetransmits))
	kvs = appendIntFieldKVFast(kvs, "rx_retrans", int64(elem.rxRetransmits))

	msg, err := httpLogMessageJSON(elem)
	if err != nil {
		return nil, 0, false, err
	}
	kvs = appendStringFieldKVFast(kvs, "message", msg)
	return kvs, reqTS, true, nil
}

func buildTCPLog(chunk *PktChunk, tsnow int64, baseKVs point.KVs, summary tcpLogSummary) (point.KVs, int64, bool, error) {
	kvs := cloneBaseKVs(baseKVs, 20)
	kvs = appendStringTagKVFast(kvs, "l7_proto", summary.proto.String())
	kvs = appendIntFieldKVFast(kvs, "chunk_id", chunk.ChunkID)
	kvs = appendUintFieldKVFast(kvs, "tx_seq_min", uint64(chunk.txSeq[0]))
	kvs = appendUintFieldKVFast(kvs, "tx_seq_max", uint64(chunk.txSeq[1]))
	kvs = appendUintFieldKVFast(kvs, "rx_seq_min", uint64(chunk.rxSeq[0]))
	kvs = appendUintFieldKVFast(kvs, "rx_seq_max", uint64(chunk.rxSeq[1]))

	if isSYNChunk(chunk.chunkKind) {
		kvs = appendBoolFieldKVFast(kvs, "chunk_syn", true)
		s0 := summary.synfin[0]
		s1 := summary.synfin[1]
		if s0 != 0 && s1 != 0 && s1 > s0 {
			kvs = appendFloatFieldKVFast(kvs, "tcp_3whs_cost", float64(s1-s0)/float64(time.Millisecond))
		}
	}
	if isFINChunk(chunk.chunkKind) {
		kvs = appendBoolFieldKVFast(kvs, "chunk_fin", true)
		f0 := summary.synfin[2]
		f1 := summary.synfin[3]
		if f0 != 0 && f1 != 0 && f1 > f0 {
			kvs = appendFloatFieldKVFast(kvs, "tcp_4whs_cost", float64(f1-f0)/float64(time.Millisecond))
		}
	}

	kvs = appendFloatFieldKVFast(kvs, "tcp_rtt", float64(summary.rtt)/float64(time.Millisecond))
	kvs = appendIntFieldKVFast(kvs, "tx_packets", chunk.TXPacket)
	kvs = appendIntFieldKVFast(kvs, "rx_packets", chunk.RXPacket)
	kvs = appendIntFieldKVFast(kvs, "tx_bytes", int64(chunk.TxBytes))
	kvs = appendIntFieldKVFast(kvs, "rx_bytes", int64(chunk.RxBytes))
	kvs = appendIntFieldKVFast(kvs, "tx_retrans", int64(chunk.RetransmitsTx))
	kvs = appendIntFieldKVFast(kvs, "rx_retrans", int64(chunk.RetransmitsRx))
	kvs = appendIntFieldKVFast(kvs, "tcp_syn_retrans", int64(summary.synRetrans))

	msg, err := tcpLogMessageJSON(chunk)
	if err != nil {
		return nil, 0, false, err
	}
	kvs = appendStringFieldKVFast(kvs, "message", msg)

	if len(chunk.TCPSreries) > 0 {
		return kvs, chunk.TCPSreries[0].TS + chunk.TimePos, true, nil
	} else {
		return kvs, tsnow, true, nil
	}
}

var _ = buildH2Log

func buildH2Log(k *PMeta, v *PValue, elem *HTTP2LogElem, baseKVs point.KVs,
	agg *FlowAggHTTP, nsUID string, nicIPList []string,
) (point.KVs, int64, bool, error) {
	waitRespDur := httpResponseWait(elem.txFirstByteTS, elem.rxLastByteTS, elem.rxFirstByteTS, elem.txLastByteTS)
	if agg != nil {
		agg.AppendH2(k, elem, nsUID, v.v6, v.sMACEQ, nicIPList, waitRespDur)
	}
	kvs := cloneBaseKVs(baseKVs, 30)
	kvs = appendHTTPDomainTags(kvs, k, elem.Direction, elem.Host, nsUID)

	// tags
	kvs = appendStringTagKVFast(kvs, "trace_id", elem.TraceID)
	kvs = appendStringTagKVFast(kvs, "parent_id", elem.ParentID)
	kvs = appendStringTagKVFast(kvs, "l7_proto", "http2")
	kvs = appendStringTagKVFast(kvs, "req_seq", strconv.FormatInt(int64(elem.reqSeq), 10))
	kvs = appendStringTagKVFast(kvs, "resp_seq", strconv.FormatInt(int64(elem.respSeq), 10))
	kvs = appendStringTagKVFast(kvs, "l7_traceid", formatUintPair(uint64(elem.reqSeq), uint64(elem.respSeq)))

	// fields
	kvs = appendStringFieldKVFast(kvs, "http_method", elem.Method)
	kvs = appendStringFieldKVFast(kvs, "http_path", elem.Path)
	kvs = appendIntFieldKVFast(kvs, "http_status_code", int64(elem.StatusCode))
	if elem.StreamID != 0 {
		kvs = appendUintFieldKVFast(kvs, "http2_stream_id", uint64(elem.StreamID))
	}
	if elem.TraceProvider != "" {
		kvs = appendStringFieldKVFast(kvs, "trace_provider", elem.TraceProvider)
	}
	if elem.UserAgent != "" {
		kvs = appendStringFieldKVFast(kvs, "http_user_agent", elem.UserAgent)
	}
	if elem.ReqContentType != "" {
		kvs = appendStringFieldKVFast(kvs, "http_req_content_type", elem.ReqContentType)
	}
	if elem.RespContentType != "" {
		kvs = appendStringFieldKVFast(kvs, "http_resp_content_type", elem.RespContentType)
	}
	if elem.ReqContentLength != nil {
		kvs = appendIntFieldKVFast(kvs, "http_req_content_length", *elem.ReqContentLength)
	}
	if elem.RespContentLength != nil {
		kvs = appendIntFieldKVFast(kvs, "http_resp_content_length", *elem.RespContentLength)
	}
	if elem.GRPCStatus != "" {
		kvs = appendStringFieldKVFast(kvs, "grpc_status", elem.GRPCStatus)
	}
	if elem.GRPCMessage != "" {
		kvs = appendStringFieldKVFast(kvs, "grpc_message", elem.GRPCMessage)
	}
	if elem.HeaderCount > 0 {
		kvs = appendIntFieldKVFast(kvs, "http_header_count", int64(elem.HeaderCount))
		kvs = appendIntFieldKVFast(kvs, "http_header_bytes", int64(elem.HeaderBytes))
	}

	reqTS, reqDlDur, respDlDur := httpTransferTiming(elem.Direction,
		elem.txFirstByteTS, elem.txLastByteTS, elem.rxFirstByteTS, elem.rxLastByteTS)

	kvs = appendFloatFieldKVFast(kvs, "cost_req_sent", reqDlDur)
	kvs = appendFloatFieldKVFast(kvs, "cost_cnt_dl", respDlDur)

	// conv to millsecond
	kvs = appendFloatFieldKVFast(kvs, "cost_resp_wait", float64(waitRespDur)/float64(time.Millisecond))

	msg, err := http2LogMessageJSON(elem)
	if err != nil {
		return nil, 0, false, err
	}

	kvs = appendStringFieldKVFast(kvs, "message", msg)
	return kvs, reqTS, true, nil
}

func httpLogMessageJSON(elem *HTTPLogElem) (string, error) {
	if elem != nil && !elem.messageDirty && elem.messageCache != "" {
		return elem.messageCache, nil
	}

	buf, err := json.Marshal(httpLogMessage{
		L4Proto: "tcp",
		L7Proto: "http",
		HTTP:    elem,
		TCP: httpLogTCPSummary{
			TXBytes:   elem.txBytes,
			RXBytes:   elem.rxBytes,
			TXPackets: elem.txPkts,
			RXPackets: elem.rxPkts,
			TXRetrans: elem.txRetransmits,
			RXRetrans: elem.rxRetransmits,
		},
	})
	if err != nil {
		return "", err
	}

	elem.messageCache = string(buf)
	elem.messageDirty = false
	return elem.messageCache, nil
}

func tcpLogMessageJSON(chunk *PktChunk) (string, error) {
	if chunk == nil {
		return "", nil
	}

	buf := make([]byte, 0, 160+len(chunk.TCPSreries)*48+chunk.macCount*24+len(chunk.extraMAC)*32)
	buf = append(buf, `{"l4_proto":"tcp","tcp":`...)
	buf = chunk.appendJSON(buf)
	buf = append(buf, '}')

	chunk.messageDirty = false
	return string(buf), nil
}

func clearPktChunks(chunks []*PktChunk) {
	for i := range chunks {
		if chunks[i] != nil {
			chunks[i].releaseLogPayload()
		}
		chunks[i] = nil
	}
}

func http2LogMessageJSON(elem *HTTP2LogElem) (string, error) {
	if elem != nil && !elem.messageDirty && elem.messageCache != "" {
		return elem.messageCache, nil
	}

	buf, err := json.Marshal(http2LogMessage{
		L4Proto: "tcp",
		L7Proto: "http2",
		HTTP2:   elem,
	})
	if err != nil {
		return "", err
	}

	elem.messageCache = string(buf)
	elem.messageDirty = false
	return elem.messageCache, nil
}

func packetDirection(k *PMeta, v *PValue, conns *TCPConns) string {
	dir := v.tcpInfo.direction.String()
	if v.tcpInfo.roleSource == netrole.Observed {
		return dir
	}
	ts := v.lastGetTS
	if len(v.tcpInfo.chunk) > 0 && v.tcpInfo.chunk[0] != nil {
		ts = v.tcpInfo.chunk[0].TimePos
	}
	if role, source := netflow.ResolvePacketRole(k.SrcIP, k.DstIP, uint32(k.SrcPort), uint32(k.DstPort), conns.nsUID, v.firstSeenTS, ts); source > v.tcpInfo.roleSource {
		return role
	}
	if v.tcpInfo.direction == directionUnknown {
		return conns.portListen.Query(conns.nsUID, k, v.v6, v.sMACEQ).String()
	}
	return dir
}

// Transfer costs follow the HTTP role, independently of the local NIC direction.
func httpTransferTiming(direction string, txFirst, txLast, rxFirst, rxLast int64) (timestamp int64, requestMS, responseMS float64) {
	requestFirst, requestLast, responseFirst, responseLast := txFirst, txLast, rxFirst, rxLast
	switch direction {
	case DOutging:
	case DIncoming:
		requestFirst, requestLast, responseFirst, responseLast = rxFirst, rxLast, txFirst, txLast
	default:
		return rxFirst, 0, 0
	}
	timestamp = requestFirst
	if timestamp == 0 {
		// A late-attached response has no observed request timestamp.
		timestamp = responseFirst
	}
	if requestFirst > 0 && requestLast >= requestFirst {
		requestMS = float64(requestLast-requestFirst) / float64(time.Millisecond)
	}
	if responseFirst > 0 && responseLast >= responseFirst {
		responseMS = float64(responseLast-responseFirst) / float64(time.Millisecond)
	}
	return timestamp, requestMS, responseMS
}

// Host describes the requested server, not necessarily the destination of a
// local socket. Uncertain roles cannot establish an endpoint-domain binding.
func recordHTTPHost(k *PMeta, direction, host, ns string) {
	if k == nil || host == "" {
		return
	}
	switch direction {
	case DOutging:
		netflow.RecordPeerDomain(k.DstIP, uint32(k.DstPort), "tcp", ns, host)
	case DIncoming:
		netflow.RecordPeerDomain(k.SrcIP, uint32(k.SrcPort), "tcp", ns, host)
	}
}

func appendHTTPDomainTags(kvs point.KVs, k *PMeta, direction, host, ns string) point.KVs {
	if k == nil || host == "" {
		return kvs
	}
	recordHTTPHost(k, direction, host, ns)
	// A transaction's Host is more specific than a connection-wide cached domain.
	// Replace the slice entry, leaving the shared base fields immutable.
	set := func(key string) {
		if value := kvs.Get(key); value == nil || value.GetS() != host {
			kvs = kvs.SetKV(&point.Field{Key: key, Val: &point.Field_S{S: host}, IsTag: true})
		}
	}
	if direction == DOutging {
		set("dst_domain")
	}
	set("server_domain")
	return kvs
}

func httpResponseWait(txFirst, rxLast, rxFirst, txLast int64) int64 {
	if txFirst <= 0 || txLast <= 0 || rxFirst <= 0 || rxLast <= 0 {
		return 0
	}
	var duration int64
	switch {
	case txFirst > rxLast:
		duration = txFirst - rxLast
	case rxFirst > txLast:
		duration = rxFirst - txLast
	}
	if duration > int64(time.Hour) {
		return 0
	}
	return duration
}

func observeHTTPMetric(k *PMeta, v *PValue, elem *HTTPLogElem, agg *FlowAggHTTP, ns string, nics []string) {
	recordHTTPHost(k, elem.Direction, elem.Host, ns)
	agg.Append(k, elem, ns, v.v6, v.sMACEQ, nics,
		httpResponseWait(elem.txFirstByteTS, elem.rxLastByteTS, elem.rxFirstByteTS, elem.txLastByteTS))
}

func observeH2Metric(k *PMeta, v *PValue, elem *HTTP2LogElem, agg *FlowAggHTTP, ns string, nics []string) {
	recordHTTPHost(k, elem.Direction, elem.Host, ns)
	agg.AppendH2(k, elem, ns, v.v6, v.sMACEQ, nics,
		httpResponseWait(elem.txFirstByteTS, elem.rxLastByteTS, elem.rxFirstByteTS, elem.txLastByteTS))
}
