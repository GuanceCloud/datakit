//go:build linux
// +build linux

package l7flow

import (
	"context"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/GuanceCloud/cliutils/point"
	"golang.org/x/sys/unix"

	bpfutil "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
	dkct "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/conntrack"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/protodec"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netflow"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/procwatch"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/pkg/cli"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/pkg/spanid"
)

type NetTrace struct {
	payload             *payloadCache
	stateBytes          atomic.Int64
	currentLoss         func() uint64
	currentLossBoundary func() uint64
	// 对于每个服务，ingress 请求抵达时，后续的网络请求都应该继承此生成的 innter trace id
	ESpanLinkDuration time.Duration

	// (kernel) sock ptr and random id ==> network flow pipe
	connShards [connMapShardCount]connMapShard

	threadInnerID  comm.ThreadTrace
	protocolFilter *protoKernelFilter
	enabledProto   map[protodec.L7Protocol]struct{}
	traceProtos    map[protodec.L7Protocol]struct{}
	protoSet       *protodec.ProtoSet

	connShardLimit int

	ptsPrv []*point.Point
	ptsCur []*point.Point

	allowESPan bool
}

const (
	maxDetec                    = 64
	connMapCompactThreshold     = 160_000
	connMapShardCount           = 32
	connWatcherDefaultQueueSize = 4096
	connWatcherDefaultWorkers   = 4
	connWatcherWorkersEnv       = "DK_EBPF_L7FLOW_ASYNC_WORKERS"
	connWatcherQueueSizeEnv     = "DK_EBPF_L7FLOW_ASYNC_QUEUE_SIZE"
	connMapLimitEnv             = "DK_EBPF_L7FLOW_CONN_MAP_LIMIT"
	defaultConnMapLimit         = 65_536
	maxConnMapLimit             = 1_000_000
	defaultTracePointBufferSize = 20000
	maxTracePointBufferSize     = 200000
	tracePointBufferSizeEnv     = "DK_EBPF_L7FLOW_TRACE_POINT_BUFFER_SIZE"
	maxConnWatcherQueueSize     = 8192
)

type connWatcherTask struct {
	tn            int64
	uniID         CUniID
	netdata       *comm.NetwrkData
	reservedBytes int64
}

func connWatcherWorkerCount() int {
	workers := connWatcherDefaultWorkers
	if maxProcs := runtime.GOMAXPROCS(0); maxProcs > 0 && workers > maxProcs {
		workers = maxProcs
	}
	if raw := os.Getenv(connWatcherWorkersEnv); raw != "" {
		switch v, err := strconv.Atoi(raw); {
		case err != nil:
			log.Warnf("invalid %s=%q: %v", connWatcherWorkersEnv, raw, err)
		case v <= 0:
			log.Warnf("invalid %s=%q: must be > 0", connWatcherWorkersEnv, raw)
		default:
			workers = v
		}
	}
	if workers > connMapShardCount {
		workers = connMapShardCount
	}
	if workers <= 0 {
		workers = 1
	}
	return workers
}

func connWatcherQueueSize() int {
	size := connWatcherDefaultQueueSize
	if raw := os.Getenv(connWatcherQueueSizeEnv); raw != "" {
		switch v, err := strconv.Atoi(raw); {
		case err != nil:
			log.Warnf("invalid %s=%q: %v", connWatcherQueueSizeEnv, raw, err)
		case v <= 0:
			log.Warnf("invalid %s=%q: must be > 0", connWatcherQueueSizeEnv, raw)
		default:
			size = v
		}
	}
	if size > maxConnWatcherQueueSize {
		size = maxConnWatcherQueueSize
	}
	return size
}

func tracePointBufferSize() int {
	limit := defaultTracePointBufferSize
	if raw := os.Getenv(tracePointBufferSizeEnv); raw != "" {
		switch v, err := strconv.Atoi(raw); {
		case err != nil:
			log.Warnf("invalid %s=%q: %v", tracePointBufferSizeEnv, raw, err)
		case v <= 0:
			log.Warnf("invalid %s=%q: must be > 0", tracePointBufferSizeEnv, raw)
		default:
			limit = v
		}
	}
	if limit > maxTracePointBufferSize {
		limit = maxTracePointBufferSize
	}
	return limit
}

func connMapLimit() int {
	limit := defaultConnMapLimit
	if raw := strings.TrimSpace(os.Getenv(connMapLimitEnv)); raw != "" {
		switch v, err := strconv.Atoi(raw); {
		case err != nil:
			log.Warnf("invalid %s=%q: %v", connMapLimitEnv, raw, err)
		case v <= 0:
			log.Warnf("invalid %s=%q: must be > 0", connMapLimitEnv, raw)
		default:
			limit = v
		}
	}
	if limit > maxConnMapLimit {
		limit = maxConnMapLimit
	}
	if limit < connMapShardCount {
		limit = connMapShardCount
	}
	return limit
}

func connMapShardLimit() int {
	return (connMapLimit() + connMapShardCount - 1) / connMapShardCount
}

type connMapShard struct {
	mu            sync.Mutex
	open          map[CUniID]*FlowPipe
	closed        map[CUniID]*FlowPipe
	retired       map[CUniID]int64
	retiredBefore uint64

	delCount [2]int
}

func (s *connMapShard) ensureMaps() {
	if s.open == nil {
		s.open = make(map[CUniID]*FlowPipe)
	}
	if s.closed == nil {
		s.closed = make(map[CUniID]*FlowPipe)
	}
	if s.retired == nil {
		s.retired = make(map[CUniID]int64)
	}
}

func (s *connMapShard) maybeCompact() {
	if s.delCount[0] > connMapCompactThreshold {
		s.delCount[0] = 0
		s.open = cloneFlowPipeMap(s.open)
	}

	if s.delCount[1] > connMapCompactThreshold {
		s.delCount[1] = 0
		s.closed = cloneFlowPipeMap(s.closed)
	}
}

func connMapShardIndex(uniID CUniID) int {
	//nolint:gosec
	b := unsafe.Slice((*byte)(unsafe.Pointer(&uniID)), unsafe.Sizeof(uniID))
	var h uint32 = 2166136261
	for _, v := range b {
		h ^= uint32(v)
		h *= 16777619
	}
	return int(h % connMapShardCount)
}

func (netTrace *NetTrace) shardFor(uniID CUniID) *connMapShard {
	return &netTrace.connShards[connMapShardIndex(uniID)]
}

func (netTrace *NetTrace) StreamHandle(tn int64, uniID CUniID, data *comm.NetwrkData,
) *streamHandleResult {
	pipe, inClosedMap := netTrace.getOrCreatePipe(tn, uniID, data)
	if pipe == nil {
		putNetwrkData(data)
		return nil
	}

	result, connClose := netTrace.processPipe(tn, pipe, data)
	if connClose {
		netTrace.finalizePipeClose(uniID, pipe, inClosedMap)
	}
	return result
}

func (netTrace *NetTrace) getOrCreatePipe(tn int64, uniID CUniID, data *comm.NetwrkData) (*FlowPipe, bool) {
	if data == nil {
		return nil, false
	}

	shard := netTrace.shardFor(uniID)
	shard.mu.Lock()
	defer shard.mu.Unlock()
	shard.ensureMaps()

	var pipe *FlowPipe
	inClosedMap := false

	if p, ok := shard.closed[uniID]; ok {
		pipe = p
		inClosedMap = true
	}

	if pipe == nil {
		var ok bool
		pipe, ok = shard.open[uniID]
		if !ok {
			if _, retired := shard.retired[uniID]; retired || uniID.ktime != 0 && uniID.ktime <= shard.retiredBefore {
				exporter.IncBPFEventDrop("l7flow", "event_sequence", "closed_lifetime")
				return nil, false
			}
			if data.Fn == comm.FnSysClose {
				return nil, false
			}
			limit := netTrace.shardStateLimit()
			if len(shard.open)+len(shard.closed) >= limit {
				exporter.IncBPFEventDrop("l7flow", "conn_map", "limit")
				return nil, false
			}
			if netTrace.stateBytes.Add(flowPipeBaseBytes) > flowPipeMemoryLimit {
				netTrace.stateBytes.Add(-flowPipeBaseBytes)
				exporter.IncBPFEventDrop("l7flow", "conn_map", "memory_limit")
				return nil, false
			}
			pipe = &FlowPipe{
				budget: &netTrace.stateBytes, memoryBytes: flowPipeBaseBytes,
				Conn: data.Conn, identity: uniID, lastLossEpoch: data.LossEpoch,
				sort: dataQueue{prvDataPos: 0},
			}
			if netTrace.currentLossBoundary != nil {
				boundary := netTrace.currentLossBoundary()
				if boundary != 0 && uniID.ktime <= boundary {
					pipe.desynchronized = true
					exporter.IncBPFEventDrop("l7flow", "decoder", "pre_loss_stream")
				}
			}
			if netTrace.payload != nil {
				pipe.sort.recoverPayload = netTrace.payload.recover
			}
			shard.open[uniID] = pipe
		}
	}

	pipe.lastTime.Store(tn)
	if data != nil && data.Fn == comm.FnSysClose {
		delete(shard.open, uniID)
		shard.closed[uniID] = pipe
		inClosedMap = true
	}

	return pipe, inClosedMap
}

// The async queue knows the dropped record's socket identity. Keep unrelated
// streams valid; use global loss only if bounded state cannot retain this identity.
func (netTrace *NetTrace) quarantine(tn int64, id CUniID, data *comm.NetwrkData) bool {
	if netTrace == nil || data == nil {
		return false
	}
	metadata := *data
	metadata.Fn = comm.FnSysWrite
	pipe, _ := netTrace.getOrCreatePipe(tn, id, &metadata)
	if pipe == nil {
		return false
	}
	pipe.mu.Lock()
	defer pipe.mu.Unlock()
	pipe.desynchronized = true
	pipe.Decoder = nil
	pipe.Proto = protodec.ProtoUnknown
	pipe.detectRecords = nil
	pipe.detectPrefix = [2][]byte{}
	pipe.reconcileMemoryBudget()
	return true
}

func (netTrace *NetTrace) shardStateLimit() int {
	if netTrace == nil || netTrace.connShardLimit <= 0 {
		return connMapShardLimit()
	}
	return netTrace.connShardLimit
}

func (netTrace *NetTrace) finalizePipeClose(uniID CUniID, pipe *FlowPipe, inClosedMap bool) {
	if pipe == nil {
		return
	}
	shard := netTrace.shardFor(uniID)
	shard.mu.Lock()

	removed := false
	if inClosedMap {
		if cur, ok := shard.closed[uniID]; ok && cur == pipe {
			shard.delCount[1]++
			delete(shard.closed, uniID)
			removed = true
		}
	} else if cur, ok := shard.open[uniID]; ok && cur == pipe {
		shard.delCount[0]++
		delete(shard.open, uniID)
		removed = true
	}
	if removed {
		shard.rememberRetired(uniID, pipe.lastTime.Load(), netTrace.shardStateLimit())
	}
	shard.mu.Unlock()

	if removed {
		pipe.releaseQueuedData("conn_closed")
	}
}

func (netTrace *NetTrace) traceProtocolEnabled(proto protodec.L7Protocol) bool {
	if !netTrace.allowESPan {
		return false
	}
	protos := netTrace.traceProtos
	if protos == nil {
		protos = netTrace.enabledProto
	}
	_, enabled := protos[proto]
	return enabled
}

func (netTrace *NetTrace) processPipe(tn int64, pipe *FlowPipe, data *comm.NetwrkData) (result *streamHandleResult, closed bool) {
	if pipe == nil {
		return nil, false
	}

	pipe.mu.Lock()
	defer pipe.mu.Unlock()
	if pipe.retired {
		closed := data != nil && data.Fn == comm.FnSysClose
		putNetwrkData(data)
		return nil, closed
	}
	if data != nil {
		pipe.Conn.ObservedMonoNS = max(pipe.Conn.ObservedMonoNS, max(data.TS, data.TSTail))
	}
	defer pipe.reconcileMemoryBudget()
	// Completed transactions belong to the output, independently of parser
	// resets, later gaps, TLS changes, or the budget for unfinished messages.
	var tail *streamHandleResult
	collectCompleted := func(force bool) {
		if pipe.Decoder == nil {
			return
		}
		if decoder, ok := pipe.Decoder.(interface{ SetDetailedExport(bool) }); ok {
			decoder.SetDetailedExport(false)
		}
		v := pipe.Decoder.Export(force)
		if len(v) == 0 {
			return
		}
		if tail != nil && tail.proto == pipe.Proto {
			tail.protoData = append(tail.protoData, v...)
			return
		}
		enabled := netTrace.traceProtocolEnabled(pipe.Proto)
		conn := pipe.Conn
		conn.NATDaddr, conn.NATDport = [4]uint32{}, 0
		if addr, port, ok := dkct.LookupDNATTuple(conn.Saddr, conn.Daddr, conn.Sport, conn.Dport, conn.Netns, conn.Meta, dkct.ObservationWindow{Birth: conn.BirthMonoNS, At: conn.ObservedMonoNS}); ok {
			conn.NATDaddr, conn.NATDport = addr, port
		}

		batch := &streamHandleResult{proto: pipe.Proto, conn: conn, protoData: v,
			appendESpan: enabled && pipe.Conn.ProcessName != "datakit" && pipe.Conn.ProcessName != "datakit-ebpf"}
		if tail == nil {
			result = batch
		} else {
			tail.next = batch
		}
		tail = batch
	}
	resetDecoder := func() {
		collectCompleted(false)
		pipe.Decoder, pipe.Proto = nil, protodec.ProtoUnknown
		pipe.detecTimes = 0
		pipe.detectPrefix, pipe.detectRecords = [2][]byte{}, nil
	}

	if data != nil && data.Fn == comm.FnSysClose {
		pipe.connClosed = true
	}

	if data != nil && (data.Fn == comm.FnSSLRead || data.Fn == comm.FnSSLWrite) && !pipe.tls {
		pipe.tls = true
		pipe.sort.beginTLS()
		pipe.Decoder, pipe.Proto = nil, protodec.ProtoUnknown
		pipe.detecTimes = 0
		pipe.detectPrefix, pipe.detectRecords = [2][]byte{}, nil
	}
	if pipe.tls && data != nil && data.Fn != comm.FnSSLRead && data.Fn != comm.FnSSLWrite && data.Fn != comm.FnSysClose {
		putNetwrkData(data)
		return nil, false
	}
	if pipe.detecTimes >= maxDetec && pipe.Decoder == nil {
		netTrace.payload.exclude(data)
		pipe.detectPrefix, pipe.detectRecords = [2][]byte{}, nil
		if netTrace.protocolFilter != nil && !pipe.protocolFilterQueued {
			if data != nil {
				pipe.protocolFilterQueued = netTrace.protocolFilter.tryFilter(data.SockPtr, pipe.identity)
			}
		}
		if n := pipe.releaseQueuedDataLocked(); n > 0 {
			recordFlowPipeQueueRelease("protocol_giveup", n)
		}
		connClose := data != nil && data.Fn == comm.FnSysClose
		putNetwrkData(data)
		return nil, connClose
	}

	dataLi := pipe.sort.Queue(data)
	pipe.hasQueued.Store(len(pipe.sort.li) > 0)
	defer func(li []*comm.NetwrkData) {
		for _, d := range li {
			putNetwrkData(d)
		}
	}(dataLi)

	var connClose bool
	nowNS := tn
	for _, d := range dataLi {
		if d.Timeline {
			if d.GapCount < pipe.lastGapCount {
				exporter.IncBPFEventDrop("l7flow", "event_sequence", "stale_connection_gap")
				if d.Fn == comm.FnSysClose {
					connClose = true
				}
				continue
			}
			if netTrace.currentLoss != nil && d.LossEpoch < netTrace.currentLoss() {
				resetDecoder()
				pipe.desynchronized = true
				if d.Fn == comm.FnSysClose {
					connClose = true
				}
				exporter.IncBPFEventDrop("l7flow", "event_sequence", "stale_loss_epoch")
				continue
			}
			if d.LossEpoch > pipe.lastLossEpoch || d.GapCount > pipe.lastGapCount {
				d.Gap = true
			}
			if d.LossEpoch > pipe.lastLossEpoch {
				pipe.lastLossEpoch = d.LossEpoch
			}
			if d.GapCount > pipe.lastGapCount {
				pipe.lastGapCount = d.GapCount
			}
		}
		if d.Gap {
			resetDecoder()
			// Ordered request/response alignment cannot be reconstructed after
			// unknown bytes. A new socket identity starts a fresh stream.
			if !pipe.desynchronized {
				exporter.IncBPFEventDrop("l7flow", "decoder", "stream_quarantined")
			}
			pipe.desynchronized = true
		}
		if d.Fn == comm.FnSysClose {
			if pipe.wireTLS && !pipe.tls {
				exporter.IncBPFEventDrop("l7flow", "decoder", "tls_plaintext_unobserved")
			}
			connClose = true
			continue
		}
		if pipe.desynchronized {
			if !pipe.protocolFilterQueued {
				pipe.protocolFilterQueued = netTrace.protocolFilter.tryFilter(d.SockPtr, pipe.identity)
			}
			continue
		}
		if pipe.tls && d.Fn != comm.FnSSLRead && d.Fn != comm.FnSSLWrite {
			continue
		}
		txRx := comm.FnInOut(d.Fn)
		if txRx == comm.NICDUnknown {
			continue
		}
		if pipe.Proto != protodec.ProtoUnknown && pipe.Proto != protodec.ProtoHTTP && d.IOBytes() != len(d.Payload) {
			exporter.IncBPFEventDrop("l7flow", "decoder", "truncated_protocol_frame")
			resetDecoder()
			pipe.desynchronized = true
			pipe.detectRecords = nil
			pipe.detectPrefix = [2][]byte{}
			continue
		}
		if pipe.Proto == protodec.ProtoUnknown {
			netTrace.detectProtocol(pipe, d, txRx, nowNS, collectCompleted, resetDecoder)
			continue
		}
		if pipe.Decoder != nil && d.IOBytes() > 0 {
			pipe.Decoder.Decode(txRx, d, nowNS, &netTrace.threadInnerID)
			collectCompleted(false)
		}
	}

	if connClose {
		pipe.connClosed = true
		if pipe.Decoder != nil {
			pipe.Decoder.ConnClose()
		}
	}

	collectCompleted(connClose)
	return result, connClose
}

func (netTrace *NetTrace) detectProtocol(pipe *FlowPipe, d *comm.NetwrkData, txRx comm.NICDirection, nowNS int64,
	collectCompleted func(bool), resetDecoder func(),
) {
	if pipe.detecTimes >= maxDetec {
		netTrace.payload.exclude(d)
		return
	}
	if pipe.wireTLS && !pipe.tls {
		return
	}
	i := 0
	if txRx == comm.NICDIngress {
		i = 1
	}
	prefix := pipe.detectPrefix[i]
	// Protocol detection needs a bounded prefix, not a second full body copy.
	// Keep the beginning when a completed sendfile includes headers and a body.
	count := min(len(d.Payload), 4096-len(prefix))
	pipe.detectPrefix[i] = append(prefix, d.Payload[:count]...)
	if !pipe.tls && tlsRecordPrefix(pipe.detectPrefix[i]) {
		// A slow handshake can flush ciphertext before the first plaintext
		// uprobe. Ciphertext capture limits must not filter those uprobes.
		pipe.wireTLS = true
		pipe.detectRecords = nil
		pipe.detectPrefix = [2][]byte{}
		return
	}
	proto, dec, ok := netTrace.protoSet.ProtoDetector(pipe.detectPrefix[i], len(pipe.detectPrefix[i]))
	if ok {
		pipe.Proto = proto
		if _, enabled := netTrace.enabledProto[proto]; !enabled {
			pipe.detecTimes = maxDetec
			pipe.detectRecords = nil
			return
		}
		pipe.Decoder = dec
		for _, pending := range pipe.detectRecords {
			dec.Decode(comm.FnInOut(pending.Fn), pending, nowNS, &netTrace.threadInnerID)
			collectCompleted(false)
		}
		// The current event remains owned by processPipe until Decode returns.
		// Only records waiting for detection need their own payload copy.
		dec.Decode(txRx, d, nowNS, &netTrace.threadInnerID)
		collectCompleted(false)
		pipe.detectRecords = nil
		pipe.detectPrefix = [2][]byte{}
		return
	}
	pipe.detecTimes++
	if len(pipe.detectPrefix[i]) == 4096 {
		// Restarting in the middle of a stream can mistake body bytes for a
		// new protocol. Retire detection at its byte budget instead.
		pipe.detecTimes = maxDetec
		netTrace.payload.exclude(d)
		pipe.detectPrefix, pipe.detectRecords = [2][]byte{}, nil
		pipe.protocolFilterQueued = netTrace.protocolFilter.tryFilter(d.SockPtr, pipe.identity)
		exporter.IncBPFEventDrop("l7flow", "decoder", "detection_prefix_budget")
		return
	}
	// Reject a definite non-HTTP prefix early when HTTP is the only
	// requested decoder. Binary bulk traffic must not retain a parser
	// history merely to exhaust an event-count probe budget.
	if len(pipe.detectPrefix[i]) >= 32 && netTrace.onlyHTTPDecoders() && !protodec.PossibleHTTPStart(pipe.detectPrefix[i]) {
		pipe.detecTimes = maxDetec
		netTrace.payload.exclude(d)
		pipe.detectPrefix, pipe.detectRecords = [2][]byte{}, nil
		pipe.protocolFilterQueued = netTrace.protocolFilter.tryFilter(d.SockPtr, pipe.identity)
		return
	}
	if d.IOBytes() > len(d.Payload) {
		// Missing bytes before protocol detection can include requests or
		// framing. Starting later could pair a reply with the wrong request.
		exporter.IncBPFEventDrop("l7flow", "decoder", "uncaptured_protocol_start")
		resetDecoder()
		pipe.desynchronized = true
		pipe.protocolFilterQueued = netTrace.protocolFilter.tryFilter(d.SockPtr, pipe.identity)
	}
	if !pipe.desynchronized && pipe.detecTimes < maxDetec {
		copyData := *d
		copyData.Payload = append([]byte(nil), d.Payload...)
		pipe.detectRecords = append(pipe.detectRecords, &copyData)
	}
	if pipe.detecTimes >= maxDetec {
		pipe.detectPrefix, pipe.detectRecords = [2][]byte{}, nil
		if netTrace.protocolFilter != nil {
			pipe.protocolFilterQueued = netTrace.protocolFilter.tryFilter(d.SockPtr, pipe.identity)
		}
	}
	return
}

func (netTrace *NetTrace) onlyHTTPDecoders() bool {
	if len(netTrace.enabledProto) == 0 {
		return false
	}
	for proto := range netTrace.enabledProto {
		if proto != protodec.ProtoHTTP && proto != protodec.ProtoHTTP2 && proto != protodec.ProtoGRPC {
			return false
		}
	}
	return true
}

func tlsRecordPrefix(prefix []byte) bool {
	if len(prefix) < 5 || prefix[0] < 20 || prefix[0] > 23 || prefix[1] != 3 || prefix[2] > 4 {
		return false
	}
	length := int(prefix[3])<<8 | int(prefix[4])
	return length > 0 && length <= (1<<14)+2048
}

type streamHandleResult struct {
	next        *streamHandleResult
	proto       protodec.L7Protocol
	conn        comm.ConnectionInfo
	protoData   []*protodec.ProtoData
	appendESpan bool
}

type FlowPipe struct {
	budget      *atomic.Int64
	memoryBytes int64
	retired     bool
	mu          sync.Mutex

	Conn       comm.ConnectionInfo
	identity   CUniID
	Decoder    protodec.ProtoDecPipe
	Proto      protodec.L7Protocol
	detecTimes int

	sort dataQueue

	lastTime atomic.Int64

	connClosed bool

	protocolFilterQueued bool
	detectPrefix         [2][]byte
	tls                  bool
	wireTLS              bool
	hasQueued            atomic.Bool
	detectRecords        []*comm.NetwrkData
	lastLossEpoch        uint64
	lastGapCount         uint64
	desynchronized       bool
}

func (pipe *FlowPipe) releaseQueuedData(reason string) {
	if pipe == nil {
		return
	}
	pipe.mu.Lock()
	n := pipe.releaseQueuedDataLocked()
	pipe.Decoder = nil
	pipe.detectPrefix = [2][]byte{}
	pipe.detectRecords = nil
	pipe.retired = true
	if pipe.budget != nil {
		pipe.budget.Add(-pipe.memoryBytes)
		pipe.memoryBytes = 0
	}
	pipe.mu.Unlock()
	if n > 0 {
		recordFlowPipeQueueRelease(reason, n)
	}
}

func (pipe *FlowPipe) releaseQueuedDataLocked() int {
	if pipe == nil {
		return 0
	}
	n := len(pipe.sort.li)
	for _, data := range pipe.sort.li {
		putNetwrkData(data)
	}
	pipe.sort.li = nil
	pipe.sort.ownedBytes = 0
	pipe.sort.memoryReady = true
	pipe.hasQueued.Store(false)
	return n
}

func recordFlowPipeQueueRelease(reason string, count int) {
	exporter.AddCacheEvictions("l7flow", "flowpipe_queue", reason, count)
}

func cloneFlowPipeMap(src map[CUniID]*FlowPipe) map[CUniID]*FlowPipe {
	dst := make(map[CUniID]*FlowPipe, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func (netTrace *NetTrace) sweepExpiredConnMaps(groupTime int64) (int, int) {
	if netTrace == nil {
		return 0, 0
	}

	openTotal := 0
	closedTotal := 0
	for i := range netTrace.connShards {
		shard := &netTrace.connShards[i]
		var expired []*FlowPipe
		shard.mu.Lock()
		shard.ensureMaps()
		for uniID, pipe := range shard.open {
			if groupTime-pipe.lastTime.Load() > int64(time.Minute)*3 {
				delete(shard.open, uniID)
				shard.delCount[0]++
				expired = append(expired, pipe)
			}
		}

		for uniID, pipe := range shard.closed {
			if groupTime-pipe.lastTime.Load() > int64(time.Minute) {
				delete(shard.closed, uniID)
				shard.delCount[1]++
				expired = append(expired, pipe)
			}
		}

		for id, stamp := range shard.retired {
			if groupTime-stamp > int64(time.Minute) {
				shard.retiredBefore = max(shard.retiredBefore, id.ktime)
				delete(shard.retired, id)
			}
		}
		shard.maybeCompact()
		openTotal += len(shard.open)
		closedTotal += len(shard.closed)
		shard.mu.Unlock()

		for _, pipe := range expired {
			pipe.releaseQueuedData("expired")
		}
	}
	return openTotal, closedTotal
}

type ConnWatcher struct {
	workers sync.WaitGroup
	done    chan struct{}
	trace   *NetTrace
	aggPool map[protodec.L7Protocol]protodec.AggPool

	tags        map[string]string
	k8sInfo     *cli.K8sInfo
	enableTrace bool

	eventQueues        []chan connWatcherTask
	queueBytes         atomic.Int64
	queueByteLimit     int64
	stopCh             <-chan struct{}
	tracePointLimit    int
	ptsMu              sync.Mutex
	traceBuilding      int
	traceBuildingBytes int64
	traceCurrentBytes  int64
	tracePreviousBytes int64
	traceSendingBytes  int64
	traceByteLimit     int64
	lossEpoch          atomic.Uint64
	lossBoundary       atomic.Uint64
}

// A short burst may fill the queue while a worker is decoding its previous
// batch. Bounded backpressure avoids throwing away such records immediately.
func (watcher *ConnWatcher) enqueue(q chan connWatcherTask, task connWatcherTask) string {
	bytes := int64(unsafe.Sizeof(connWatcherTask{}))
	if task.netdata != nil {
		bytes += ownedNetworkDataBytes + int64(cap(task.netdata.Payload))
	}
	limit := watcher.queueByteLimit
	if limit <= 0 {
		limit = 32 << 20
	}
	for {
		previous := watcher.queueBytes.Load()
		if bytes > limit-previous {
			return "queue_byte_limit"
		}
		if watcher.queueBytes.CompareAndSwap(previous, previous+bytes) {
			break
		}
	}
	task.reservedBytes = bytes
	accepted := false
	defer func() {
		if !accepted {
			watcher.queueBytes.Add(-bytes)
		}
	}()
	select {
	case q <- task:
		accepted = true
		return ""
	case <-watcher.stopCh:
		return "stopped"
	default:
	}
	timer := time.NewTimer(20 * time.Millisecond)
	defer timer.Stop()
	select {
	case q <- task:
		accepted = true
		return ""
	case <-watcher.stopCh:
		return "stopped"
	case <-timer.C:
		return "queue_full"
	}
}

func (watcher *ConnWatcher) handle(tn int64, uniID CUniID, netdata *comm.NetwrkData) {
	if watcher.stopped() {
		putNetwrkData(netdata)
		exporter.IncBPFEventDrop("l7flow", "async_event", "stopped")
		return
	}

	if netdata != nil && netdata.Timeline {
		netdata.LossEpoch += watcher.lossEpoch.Load()
	}
	task := connWatcherTask{
		tn:      tn,
		uniID:   uniID,
		netdata: netdata,
	}
	if len(watcher.eventQueues) > 0 {
		q := watcher.eventQueues[connMapShardIndex(uniID)%len(watcher.eventQueues)]
		waitStart := time.Now()
		reason := watcher.enqueue(q, task)
		switch reason {
		case "":
			exporter.ObserveAsyncQueueWait("l7flow", time.Since(waitStart))
		case "stopped":
			putNetwrkData(netdata)
			exporter.IncBPFEventDrop("l7flow", "async_event", reason)
		default:
			if !watcher.trace.quarantine(tn, uniID, netdata) {
				stampCaptureLoss(&watcher.lossBoundary)
				watcher.lossEpoch.Add(1)
			}
			putNetwrkData(netdata)
			exporter.IncBPFEventDrop("l7flow", "async_event", reason)
		}
		watcher.observeAsyncQueueDepth()
		return
	}

	watcher.processTask(task)
}

func (watcher *ConnWatcher) stopped() bool {
	if watcher == nil || watcher.stopCh == nil {
		return false
	}
	select {
	case <-watcher.stopCh:
		return true
	default:
		return false
	}
}

func (watcher *ConnWatcher) processTask(task connWatcherTask) {
	if watcher != nil && task.reservedBytes > 0 {
		watcher.queueBytes.Add(-task.reservedBytes)
	}
	start := time.Now()
	defer func() {
		if r := recover(); r != nil {
			log.Errorf("l7flow async event panic recovered: %v", r)
			exporter.IncBPFEventDrop("l7flow", "async_event", "panic")
		}
		exporter.ObserveAsyncProcess("l7flow", time.Since(start))
	}()

	if watcher == nil || watcher.trace == nil {
		putNetwrkData(task.netdata)
		exporter.IncBPFEventDrop("l7flow", "async_event", "invalid_watcher")
		return
	}

	result := watcher.trace.StreamHandle(task.tn, task.uniID, task.netdata)
	watcher.acceptResult(result)
}

func (watcher *ConnWatcher) acceptResult(result *streamHandleResult) {
	for ; result != nil; result = result.next {
		if p := watcher.aggPool[result.proto]; p != nil {
			for _, protoData := range result.protoData {
				if protoData == nil {
					continue
				}
				// Maybe the connection was closed before the response was sent.
				if protoData.Cost < 0 || protoData.Duration < 0 {
					continue
				}
				p.Obs(&result.conn, protoData)
			}
		}

		if result.appendESpan {
			watcher.buildTracePoints(result.protoData, &result.conn)
		}
	}
}

func (watcher *ConnWatcher) startEventWorkers(ctx context.Context) {
	workers := connWatcherWorkerCount()
	queueSize := connWatcherQueueSize()
	watcher.eventQueues = make([]chan connWatcherTask, 0, workers)
	log.Infof("l7flow async workers=%d queue_size=%d conn_shards=%d", workers, queueSize, connMapShardCount)

	for i := 0; i < workers; i++ {
		q := make(chan connWatcherTask, queueSize)
		watcher.eventQueues = append(watcher.eventQueues, q)

		watcher.workers.Add(1)
		go func(worker int, queue <-chan connWatcherTask) {
			defer watcher.workers.Done()
			ticker := time.NewTicker(queueGapWait)
			defer ticker.Stop()
			for {
				select {
				case task := <-queue:
					watcher.processTask(task)
					watcher.observeAsyncQueueDepth()
				case <-ticker.C:
					watcher.flushSequenceGaps(worker, workers)
				case <-ctx.Done():
					for {
						select {
						case task := <-queue:
							watcher.processTask(task)
						default:
							return
						}
					}
				}
			}
		}(i, q)
	}
}

func (watcher *ConnWatcher) flushSequenceGaps(worker, workers int) {
	if watcher.trace == nil {
		return
	}
	for i := worker; i < connMapShardCount; i += workers {
		shard := &watcher.trace.connShards[i]
		shard.mu.Lock()
		type queuedPipe struct {
			id     CUniID
			pipe   *FlowPipe
			closed bool
		}
		pipes := make([]queuedPipe, 0, 16)
		for id, p := range shard.open {
			if p.hasQueued.Load() {
				pipes = append(pipes, queuedPipe{id, p, false})
			}
		}
		for id, p := range shard.closed {
			if p.hasQueued.Load() {
				pipes = append(pipes, queuedPipe{id, p, true})
			}
		}
		shard.mu.Unlock()
		for _, p := range pipes {
			result, closed := watcher.trace.processPipe(time.Now().UnixNano(), p.pipe, nil)
			watcher.acceptResult(result)
			if closed {
				watcher.trace.finalizePipeClose(p.id, p.pipe, p.closed)
			}
		}
	}
}

func (watcher *ConnWatcher) observeAsyncQueueDepth() {
	if len(watcher.eventQueues) == 0 {
		return
	}

	total := 0
	max := 0
	for _, q := range watcher.eventQueues {
		if q == nil {
			continue
		}
		n := len(q)
		total += n
		if n > max {
			max = n
		}
	}
	exporter.ObserveCacheBytes("l7flow", "async_queue", watcher.queueBytes.Load())
	exporter.ObserveCacheEntries("l7flow", "async_queue_total", total)
	exporter.ObserveCacheEntries("l7flow", "async_queue_max", max)
}

const defaultTraceByteLimit = 64 << 20

// Charges include field objects and owned strings; they are an admission
// estimate, not an upper bound for Go heap metadata or total RSS.
func traceTransactionBytes(data *protodec.ProtoData, conn *comm.ConnectionInfo) int64 {
	bytes := int64(512 + 128*(len(data.KVs)+64))
	if conn != nil {
		bytes += int64(2*len(conn.ProcessName) + len(conn.ServiceName) + 2*len(conn.TaskName))
	}
	if h := data.HTTP; h != nil {
		bytes += int64(2*len(h.Method) + 2*len(h.Path) + len(h.Host) + len(h.Version) + len(h.GRPCMessage))
	}
	for _, f := range data.KVs {
		if f != nil {
			bytes += int64(f.Size())
		}
	}
	return bytes
}

func tracePointBytes(pt *point.Point) int64 {
	if pt == nil {
		return 0
	}
	return int64(512 + 128*len(pt.PBPoint().Fields) + pt.Size())
}

func (watcher *ConnWatcher) traceBytesLocked() int64 {
	return watcher.traceBuildingBytes + watcher.traceCurrentBytes + watcher.tracePreviousBytes + watcher.traceSendingBytes
}

func (watcher *ConnWatcher) traceBudgetLimit() int64 {
	if watcher.traceByteLimit > 0 {
		return watcher.traceByteLimit
	}
	return defaultTraceByteLimit
}

func (watcher *ConnWatcher) buildTracePoints(data []*protodec.ProtoData, conn *comm.ConnectionInfo) {
	if conn == nil {
		return
	}
	// Aggregation consumed every transaction before detailed sampling/admission.
	selected := data[:0]
	for _, transaction := range data {
		if transaction != nil && transaction.Cost >= 0 && transaction.Duration >= 0 && exporter.SelectDetail(inputTracing, point.Tracing) {
			selected = append(selected, transaction)
		}
	}
	clear(data[len(selected):])
	watcher.ptsMu.Lock()
	limit := watcher.tracePointLimit
	if limit <= 0 {
		limit = defaultTracePointBufferSize
	}
	available := 0
	if watcher.trace != nil {
		available = max(0, limit-len(watcher.trace.ptsCur)-watcher.traceBuilding)
	}
	bytesAvailable := max(int64(0), watcher.traceBudgetLimit()-watcher.traceBytesLocked())
	accepted := selected[:0]
	var reserved int64
	var countDrops, byteDrops int
	for _, transaction := range selected {
		if len(accepted) >= available {
			countDrops++
			continue
		}
		charge := traceTransactionBytes(transaction, conn)
		if charge > bytesAvailable-reserved {
			byteDrops++
			continue
		}
		reserved += charge
		accepted = append(accepted, transaction)
	}
	watcher.traceBuilding += len(accepted)
	watcher.traceBuildingBytes += reserved
	watcher.ptsMu.Unlock()
	clear(selected[len(accepted):])
	exporter.AddSenderDropped("trace_buffer_full", countDrops)
	exporter.AddSenderDropped("trace_byte_limit", byteDrops)
	if len(accepted) == 0 {
		return
	}
	for _, transaction := range accepted {
		transaction.PointFields()
	}
	pts := genPts(accepted, conn)
	var charge int64
	for _, pt := range pts {
		charge += tracePointBytes(pt)
	}
	watcher.ptsMu.Lock()
	watcher.traceBuilding -= len(accepted)
	watcher.traceBuildingBytes -= reserved
	if watcher.trace != nil && charge <= watcher.traceBudgetLimit()-watcher.traceBytesLocked() {
		watcher.trace.ptsCur = append(watcher.trace.ptsCur, pts...)
		watcher.traceCurrentBytes += charge
	} else {
		exporter.AddSenderDropped("trace_byte_limit", len(pts))
	}
	watcher.ptsMu.Unlock()
}

func (watcher *ConnWatcher) appendTracePoints(pts []*point.Point) {
	if len(pts) == 0 {
		return
	}

	watcher.ptsMu.Lock()
	defer watcher.ptsMu.Unlock()

	if watcher.trace != nil {
		limit := watcher.tracePointLimit
		if limit <= 0 {
			limit = defaultTracePointBufferSize
		}
		available := limit - len(watcher.trace.ptsCur) - watcher.traceBuilding
		if available <= 0 {
			exporter.AddSenderDropped("trace_buffer_full", len(pts))
			return
		}
		if len(pts) > available {
			exporter.AddSenderDropped("trace_buffer_full", len(pts)-available)
			pts = pts[:available]
		}

		bytesAvailable := max(int64(0), watcher.traceBudgetLimit()-watcher.traceBytesLocked())
		for _, pt := range pts {
			charge := tracePointBytes(pt)
			if charge > bytesAvailable {
				exporter.AddSenderDropped("trace_byte_limit", 1)
				continue
			}
			bytesAvailable -= charge
			watcher.traceCurrentBytes += charge
			watcher.trace.ptsCur = append(watcher.trace.ptsCur, pt)
		}
	}
}

func (watcher *ConnWatcher) rotateTracePoints() ([]*point.Point, *comm.ThreadTrace, int, int) {
	watcher.ptsMu.Lock()
	defer watcher.ptsMu.Unlock()

	if watcher.trace == nil {
		return nil, nil, 0, 0
	}

	tracer := watcher.trace
	prevLen := len(tracer.ptsPrv)
	currLen := len(tracer.ptsCur)
	pts := tracer.ptsPrv
	watcher.traceSendingBytes += watcher.tracePreviousBytes
	watcher.tracePreviousBytes = watcher.traceCurrentBytes
	watcher.traceCurrentBytes = 0
	tracer.ptsPrv = tracer.ptsCur
	tracer.ptsCur = nil
	return pts, &tracer.threadInnerID, prevLen, currLen
}

func (watcher *ConnWatcher) cleanupThreadTrace() {
	if watcher.trace != nil {
		watcher.trace.threadInnerID.Cleanup()
		stats := watcher.trace.threadInnerID.Stats()
		exporter.ObserveCacheEntries("l7flow", "thread_correlation", stats.Keys)
		exporter.ObserveCacheBytes("l7flow", "thread_correlation", stats.Bytes)
	}
}

func (watcher *ConnWatcher) start(ctx context.Context) {
	defer close(watcher.done)
	ticker := time.NewTicker(time.Second * 10)
	tickerClean := time.NewTicker(30 * time.Second)
	tickerCheck := time.NewTicker(time.Minute * 2)
	defer ticker.Stop()
	defer tickerClean.Stop()
	defer tickerCheck.Stop()

	for {
		select {
		case <-tickerCheck.C:
			groupTime := time.Now().UnixNano()
			openLen, closedLen := watcher.trace.sweepExpiredConnMaps(groupTime)
			exporter.ObserveCacheEntries("l7flow", "conn_map", openLen)
			exporter.ObserveCacheEntries("l7flow", "conn_closed_map", closedLen)
		case <-tickerClean.C:
			watcher.cleanupThreadTrace()
		case <-ticker.C:
			exporter.ObserveCacheBytes("l7flow", "decoder_state", watcher.trace.stateBytes.Load())
			watcher.ptsMu.Lock()
			exporter.ObserveCacheBytes("l7flow", "trace_buffer", watcher.traceBytesLocked())
			watcher.ptsMu.Unlock()
			pts, threadInnerID, prevLen, currLen := watcher.rotateTracePoints()
			exporter.ObserveCacheEntries("l7flow", "span_prev", prevLen)
			exporter.ObserveCacheEntries("l7flow", "span_curr", currLen)
			if threadInnerID != nil {
				for _, pt := range pts {
					setInnerID(pt, threadInnerID)
				}
			}
			if err := feedEBPFSpan(inputTracing, point.Tracing, pts); err != nil {
				log.Error(err)
			}
			watcher.ptsMu.Lock()
			watcher.traceSendingBytes = 0
			watcher.ptsMu.Unlock()
		case <-ctx.Done():
			return
		}
	}
}

func setInnerID(pt *point.Point, threadInnerID *comm.ThreadTrace) {
	if pt == nil || threadInnerID == nil {
		return
	}
	direction, _ := pt.Get(spanid.Direction).(string)
	if direction != comm.DirectionOutgoing {
		return
	}

	var tid [2]uint64
	if v1 := pt.Get(comm.FieldUserThread); v1 != nil {
		if v, ok := v1.(int64); ok {
			tid[1] = uint64(v)
		}
	}
	if v1 := pt.Get(comm.FieldKernelThread); v1 != nil {
		if v, ok := v1.(int64); ok {
			tid[0] = uint64(v)
		}
	}
	var ktime uint64
	if v1 := pt.Get(comm.FieldKernelTime); v1 != nil {
		if v, ok := v1.(int64); ok {
			ktime = uint64(v)
		}
	}
	var pid int32
	if v := pt.Get(comm.FieldPid); v != nil {
		if v, ok := v.(int64); ok {
			pid = int32(v)
		}
	}
	id := threadInnerID.GetInnerID(pid, tid, ktime)
	pt.Add(spanid.ThrTraceID, id)
}

func newConnWatcher(ctx context.Context, cfg *connWatcherConfig) *ConnWatcher {
	p := &ConnWatcher{
		done: make(chan struct{}),
		trace: &NetTrace{
			protocolFilter: cfg.protocolFilter,
			enabledProto:   cfg.protos,
			traceProtos:    cfg.traceProtos,
			allowESPan:     cfg.enableTrace,
			protoSet:       cfg.protoSet,
			connShardLimit: connMapShardLimit(),
		},
		aggPool:     cfg.aggPool,
		tags:        cfg.tags,
		k8sInfo:     cfg.k8sNetInfo,
		enableTrace: cfg.enableTrace,
		stopCh:      ctx.Done(),

		tracePointLimit: tracePointBufferSize(),
	}
	p.trace.currentLoss = func() uint64 {
		epoch := p.lossEpoch.Load()
		if cfg.sourceEpoch != nil {
			epoch += cfg.sourceEpoch.Load()
		}
		return epoch
	}
	p.trace.currentLossBoundary = func() uint64 {
		stamp := p.lossBoundary.Load()
		if cfg.sourceLossBoundary != nil {
			stamp = max(stamp, cfg.sourceLossBoundary.Load())
		}
		return stamp
	}
	p.startEventWorkers(ctx)
	go p.start(ctx)
	return p
}

func appendTraceKV(kvs point.KVs, key string, val any) point.KVs {
	return append(kvs, point.NewKV(key, val))
}

type Tracer struct {
	connWatcher *ConnWatcher

	aggPool map[protodec.L7Protocol]protodec.AggPool

	tags    map[string]string
	k8sInfo *cli.K8sInfo

	catalog        *procwatch.Catalog
	processMu      sync.Mutex
	processLookup  procwatch.GenerationLookup
	protocolFilter *protoKernelFilter

	selfPid int

	debugPerfEvents atomic.Int64
	sourceMu        sync.Mutex
	sourceSequence  map[int]uint64
	kernelLossEpoch uint64
	lossEpoch       atomic.Uint64
	lossBoundary    atomic.Uint64
}

func (tracer *Tracer) populateProcessInfo(conn *comm.ConnectionInfo, birth ...uint64) bool {
	if tracer == nil || tracer.catalog == nil || conn == nil {
		return true
	}

	born := uint64(0)
	if len(birth) > 0 {
		born = birth[0]
	}
	tracer.processMu.Lock()
	tracer.processLookup.Refresh(tracer.catalog, time.Now())
	info, ok := tracer.processLookup.LookupBorn(int(conn.Pid), born)
	tracer.processMu.Unlock()
	if !ok || info == nil {
		tracer.catalog.ResolveLater(int(conn.Pid))
		return true
	}
	if !info.Collectable() {
		return false
	}

	conn.ProcessName = info.Name()
	conn.ServiceName = info.ServiceName()
	return true
}

func (tracer *Tracer) Start(ctx context.Context, interval time.Duration) {
	if ctx == nil {
		ctx = context.Background()
	}
	if interval <= 0 {
		interval = time.Minute
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			for _, p := range tracer.aggPool {
				component := "l7flow_" + p.Proto().StringLower()
				if ag, ok := p.(interface{ Len() int }); ok {
					exporter.ObserveAggEntries(component, ag.Len())
				}
				flushStart := time.Now()
				pts := p.Export(tracer.tags, tracer.k8sInfo)
				exporter.ObserveAggEntries(component, 0)
				if len(pts) > 0 {
					if err := feed(inputHTTPFlow, point.Network, pts); err != nil {
						log.Error(err)
						exporter.ObserveAggFlush(component, len(pts), time.Since(flushStart), "error")
					} else {
						exporter.ObserveAggFlush(component, len(pts), time.Since(flushStart), "queued")
					}
				} else {
					exporter.ObserveAggFlush(component, 0, time.Since(flushStart), "queued")
				}
			}
		case <-ctx.Done():
			return
		}
	}
}

const (
	//nolint:gosec
	eventsHdrSize = int(unsafe.Sizeof(CNetEvents{})) -
		int(unsafe.Sizeof(CNetEvents{}.payload))
	//nolint:gosec
	commHdrSize = int(unsafe.Sizeof(CNetEventComm{}))
)

// A captured I/O range with unreadable user memory can use exact packet bytes.
// Missing events and unpositioned/TLS payloads still invalidate their framing.
func eventPayloadGap(flags uint32) bool {
	return flags&2 != 0 || flags&8 != 0 && flags&4 == 0
}

func (tracer *Tracer) PerfEventHandle(cpu int, data []byte,
	stream *bpfutil.PerfStream, runtime *bpfutil.Runtime,
) {
	if len(data) < eventsHdrSize {
		tracer.markLoss()
		log.Debugf("drop short l7 batch event: got %d want >= %d", len(data), eventsHdrSize)
		return
	}

	events := (*CNetEvents)(unsafe.Pointer(&data[0])) //nolint:gosec

	eventsNum := int(events.rec.num)

	pos := eventsHdrSize // nolint:gosec
	groupTime := time.Now().UnixNano()

	for i := 0; i < eventsNum; i++ {
		curHdrPos := pos
		if curHdrPos+commHdrSize > len(data) {
			tracer.markLoss()
			log.Debugf("drop truncated l7 event header: pos=%d hdr=%d len=%d", curHdrPos, commHdrSize, len(data))
			return
		}
		eventHdr := *(*CNetEventComm)(unsafe.Pointer(&data[curHdrPos])) //nolint:gosec
		pos += commHdrSize
		curPayloadPos := pos
		payloadLen := int(eventHdr.rec.bytes)
		if payloadLen < 0 || curPayloadPos+payloadLen > len(data) {
			tracer.markLoss()
			log.Debugf("drop truncated l7 payload: pos=%d bytes=%d len=%d", curPayloadPos, payloadLen, len(data))
			return
		}
		pos += payloadLen

		netdata := getNetwrkData(payloadLen)
		if netdata == nil {
			tracer.markLoss()
			log.Debugf("drop oversized l7 payload: bytes=%d", payloadLen)
			exporter.IncBPFEventDrop("l7flow", "perf_event", "oversized_payload")
			continue
		}
		if eventHdr.meta.flags&1 != 0 {
			netdata.Timeline = true
			netdata.SourceCPU = cpu
			netdata.SourceSeq = eventHdr.meta.source_seq
			netdata.GapCount = eventHdr.meta.sk_inf.index
			var current bool
			netdata.LossEpoch, current = tracer.observeSource(cpu, eventHdr.meta.source_seq, eventHdr.meta.loss_epoch)
			if !current {
				putNetwrkData(netdata)
				exporter.IncBPFEventDrop("l7flow", "event_sequence", "stale_kernel_epoch")
				continue
			}
		}
		readMeta(&eventHdr, &netdata.Conn)

		// pos must be calculated before the filter is run
		pid := int(netdata.Conn.Pid)
		if pid == tracer.selfPid {
			putNetwrkData(netdata)
			continue
		}

		if !tracer.populateProcessInfo(&netdata.Conn, eventHdr.meta.sk_inf.uni_id.ktime) {
			putNetwrkData(netdata)
			continue
		}

		if payloadLen > 0 {
			v := unsafe.Slice((*byte)(unsafe.Pointer(&data[curPayloadPos])), payloadLen) //nolint:gosec
			netdata.Payload = append(netdata.Payload, v...)
		}
		netdata.Fn = comm.FnID(eventHdr.meta.func_id)
		netdata.SockPtr = eventHdr.meta.sk_inf.skptr
		netdata.CaptureSize = payloadLen
		netdata.FnCallSize = int(eventHdr.meta.original_size)
		netdata.TCPSeq = eventHdr.meta.tcp_seq
		netdata.WireSeq = eventHdr.meta.flags&4 != 0
		netdata.WireBase = [2]uint32{eventHdr.meta.sk_inf.read_base, eventHdr.meta.sk_inf.write_base}
		netdata.WireClose = netdata.Timeline && netdata.Fn == comm.FnSysClose
		netdata.CloseEnd = [2]uint32{netdata.WireBase[0] + uint32(eventHdr.meta.sk_inf.read_bytes), netdata.WireBase[1] + uint32(eventHdr.meta.sk_inf.write_bytes)}
		netdata.Gap = eventPayloadGap(uint32(eventHdr.meta.flags))
		netdata.Thread = [2]uint64{uint64(eventHdr.meta.tid), eventHdr.meta.goid}
		netdata.TS = eventHdr.meta.ts
		netdata.TSTail = eventHdr.meta.ts_tail
		netdata.Index = eventHdr.meta.sk_inf.index

		if n := tracer.debugPerfEvents.Add(1); n <= 16 {
			snippet := netdata.Payload
			if len(snippet) > 64 {
				snippet = snippet[:64]
			}
			log.Debugf("l7 perf event: fn=%s capture=%d pid=%d conn=%s payload=%q",
				netdata.Fn.String(), netdata.CaptureSize, netdata.Conn.Pid,
				netdata.Conn.String(), string(snippet))
		}

		tracer.connWatcher.handle(groupTime, eventHdr.meta.sk_inf.uni_id, netdata)
	}
}

type connWatcherConfig struct {
	sourceEpoch        *atomic.Uint64
	sourceLossBoundary *atomic.Uint64
	apiTracerConfig
	protoSet       *protodec.ProtoSet
	aggPool        map[protodec.L7Protocol]protodec.AggPool
	protocolFilter *protoKernelFilter
}

type protocolFilterKey struct {
	Socket   uint64
	Identity CUniID
}

type protoKernelFilter struct {
	fn    chan func(protocolFilterKey)
	keySk chan protocolFilterKey

	firstRun atomic.Int64
}

func (f *protoKernelFilter) tryFilter(socket uint64, identity CUniID) bool {
	if f == nil || f.keySk == nil {
		return false
	}
	select {
	case f.keySk <- protocolFilterKey{Socket: socket, Identity: identity}:
		return true
	default:
		return false
	}
}

func (f *protoKernelFilter) setFn(fn func(protocolFilterKey)) {
	if f == nil || f.fn == nil {
		return
	}
	select {
	case f.fn <- fn:
		return
	default:
	}

	select {
	case <-f.fn:
	default:
	}

	select {
	case f.fn <- fn:
	default:
	}
}

func (f *protoKernelFilter) run(ctx context.Context) {
	if v := f.firstRun.Swap(1); v != 0 {
		return
	}

	var kFilter func(protocolFilterKey)
	for {
		select {
		case fn := <-f.fn:
			kFilter = fn
		case k := <-f.keySk:
			if kFilter != nil {
				kFilter(k)
			}
		case <-ctx.Done():
			return
		}
	}
}

func newTracer(ctx context.Context, cfg *apiTracerConfig) *Tracer {
	if cfg == nil {
		return nil
	}

	protos := enabledProtoList(cfg.protos)
	pset := protodec.SubProtoSet(protos...)
	aggP := pset.NewProtoAggregators()

	protoFilter := &protoKernelFilter{
		fn:    make(chan func(protocolFilterKey), 1),
		keySk: make(chan protocolFilterKey, 256),
	}
	go protoFilter.run(ctx)

	tracer := &Tracer{aggPool: aggP, tags: cfg.tags, k8sInfo: cfg.k8sNetInfo, selfPid: cfg.selfPid, catalog: cfg.catalog, protocolFilter: protoFilter}
	tracer.connWatcher = newConnWatcher(ctx, &connWatcherConfig{
		apiTracerConfig: *cfg, aggPool: aggP, protoSet: pset, protocolFilter: protoFilter, sourceEpoch: &tracer.lossEpoch, sourceLossBoundary: &tracer.lossBoundary,
	})
	return tracer
}

func enabledProtoList(enabled map[protodec.L7Protocol]struct{}) []protodec.L7Protocol {
	if len(enabled) == 0 {
		return []protodec.L7Protocol{protodec.ProtoHTTP}
	}

	protos := make([]protodec.L7Protocol, 0, len(enabled))
	for _, proto := range protodec.AllProtos {
		if _, ok := enabled[proto]; ok {
			protos = append(protos, proto)
		}
	}
	return protos
}

func genPts(data []*protodec.ProtoData, conn *comm.ConnectionInfo) []*point.Point {
	if conn == nil {
		return nil
	}

	var pts []*point.Point
	for _, v := range data {
		if v == nil {
			continue
		}

		// comm trace fields
		var spanType string
		switch v.Direction { //nolint:exhaustive
		case comm.DIn:
			spanType = "entry"
		case comm.DOut:
			spanType = "exit"
		default:
			spanType = "unknown"
		}

		// network tracing
		v.KVs = appendTraceKV(v.KVs, spanid.EBPFSpanType, spanType)
		v.KVs = appendTraceKV(v.KVs, spanid.ReqSeq, int64(v.Meta.ReqTCPSeq))
		v.KVs = appendTraceKV(v.KVs, spanid.RespSeq, int64(v.Meta.RespTCPSeq))
		v.KVs = appendTraceKV(v.KVs, spanid.Direction, v.Direction.String())
		// working for process thread inner tracing
		if v.Direction == comm.DIn {
			v.KVs = appendTraceKV(v.KVs, spanid.ThrTraceID, v.Meta.InnerID)
		}
		v.KVs = appendTraceKV(v.KVs, comm.FieldKernelThread, int64(v.Meta.Threads[0][0]))
		if v.Meta.Threads[0][1] != 0 {
			v.KVs = appendTraceKV(v.KVs, comm.FieldUserThread, int64(v.Meta.Threads[0][1]))
		}
		v.KVs = appendTraceKV(v.KVs, comm.FieldKernelTime, int64(v.KTime))

		// app trace info
		if !v.Meta.TraceID.Zero() && !v.Meta.ParentSpanID.Zero() {
			v.KVs = appendTraceKV(v.KVs, spanid.AppTraceIDL, int64(v.Meta.TraceID.Low))
			v.KVs = appendTraceKV(v.KVs, spanid.AppTraceIDH, int64(v.Meta.TraceID.High))
			v.KVs = appendTraceKV(v.KVs, spanid.AppParentIDL, int64(v.Meta.ParentSpanID))
			var aSampled int64
			if v.Meta.SampledSpan {
				aSampled = 1
			} else {
				aSampled = -1
			}
			v.KVs = appendTraceKV(v.KVs, spanid.AppSpanSampled, aSampled)
			if v.Meta.SpanHexEnc {
				v.KVs = appendTraceKV(v.KVs, "app_trace_id", v.Meta.TraceID.StringHex())
				v.KVs = appendTraceKV(v.KVs, "app_parent_id", v.Meta.ParentSpanID.StringHex())
			} else {
				v.KVs = appendTraceKV(v.KVs, "app_trace_id", v.Meta.TraceID.StringDec())
				v.KVs = appendTraceKV(v.KVs, "app_parent_id", v.Meta.ParentSpanID.StringDec())
			}
		}

		// service info
		v.KVs = appendTraceKV(v.KVs, "source_type", "ebpf")
		v.KVs = appendTraceKV(v.KVs, "process_name", conn.ProcessName)
		v.KVs = appendTraceKV(v.KVs, "thread_name", conn.TaskName)
		if conn.ServiceName == "" {
			if conn.ProcessName != "" {
				v.KVs = appendTraceKV(v.KVs, "service", conn.ProcessName)
			} else {
				v.KVs = appendTraceKV(v.KVs, "service", conn.TaskName)
			}
		} else {
			v.KVs = appendTraceKV(v.KVs, "service", conn.ServiceName)
		}
		v.KVs = appendTraceKV(v.KVs, comm.FieldPid, int64(conn.Pid))

		// conn info
		isV6 := !netflow.ConnAddrIsIPv4(conn.Meta)
		ip := netflow.U32BEToIP(conn.Daddr, isV6)
		v.KVs = appendTraceKV(v.KVs, "dst_ip", ip.String())
		ip = netflow.U32BEToIP(conn.Saddr, isV6)
		v.KVs = appendTraceKV(v.KVs, "src_ip", ip.String())
		v.KVs = appendTraceKV(v.KVs, "src_port", strconv.Itoa(int(conn.Sport)))
		v.KVs = appendTraceKV(v.KVs, "dst_port", strconv.Itoa(int(conn.Dport)))

		// span info
		v.KVs = appendTraceKV(v.KVs, "start", v.Time/1000)        // conv ns to us
		v.KVs = appendTraceKV(v.KVs, "duration", v.Duration/1000) // conv ns to us
		// v.KVs = v.KVs.Add("cost", v.Cost, false, true)
		v.KVs = appendTraceKV(v.KVs, "span_type", spanType)

		opt := point.CommonLoggingOptions()
		opt = append(opt, point.WithTimestamp(v.Time))
		pt := point.NewPoint("dketrace", v.KVs, opt...)
		pts = append(pts, pt)
	}
	return pts
}

func stampCaptureLoss(boundary *atomic.Uint64) {
	var ts unix.Timespec
	stamp := ^uint64(0)
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts); err != nil {
		log.Warnf("capture loss clock: %v", err)
	} else {
		stamp = uint64(ts.Sec)*uint64(time.Second) + uint64(ts.Nsec)
	}
	for previous := boundary.Load(); stamp > previous; previous = boundary.Load() {
		if boundary.CompareAndSwap(previous, stamp) {
			return
		}
	}
}

func (tracer *Tracer) markLoss() {
	stampCaptureLoss(&tracer.lossBoundary)
	tracer.lossEpoch.Add(1)
}
func (tracer *Tracer) observeSource(cpu int, seq, kernelEpoch uint64) (uint64, bool) {
	tracer.sourceMu.Lock()
	defer tracer.sourceMu.Unlock()
	if tracer.sourceSequence == nil {
		tracer.sourceSequence = make(map[int]uint64)
	}
	if previous, ok := tracer.sourceSequence[cpu]; ok && seq != previous+1 {
		tracer.markLoss()
		exporter.IncBPFEventDrop("l7flow", "event_sequence", "source_gap")
	}
	tracer.sourceSequence[cpu] = seq
	tracer.observeKernelLossLocked(kernelEpoch)
	return tracer.lossEpoch.Load(), kernelEpoch >= tracer.kernelLossEpoch
}

func (tracer *Tracer) observeKernelLoss(epoch uint64) {
	tracer.sourceMu.Lock()
	defer tracer.sourceMu.Unlock()
	tracer.observeKernelLossLocked(epoch)
}

func (tracer *Tracer) observeKernelLossLocked(epoch uint64) {
	if epoch > tracer.kernelLossEpoch {
		tracer.kernelLossEpoch = epoch
		tracer.markLoss()
	}
}

// Only observed completed I/O is drained. Incomplete protocol operations are
// discarded visibly; shutdown never manufactures a response or socket close.
func (watcher *ConnWatcher) finish() {
	if watcher == nil {
		return
	}
	if watcher.done != nil {
		<-watcher.done
	}
	watcher.workers.Wait()
	if watcher.trace == nil {
		return
	}
	for i := range watcher.trace.connShards {
		shard := &watcher.trace.connShards[i]
		shard.mu.Lock()
		for _, flows := range []map[CUniID]*FlowPipe{shard.open, shard.closed} {
			for _, pipe := range flows {
				pipe.mu.Lock()
				// Producers and packet rings have drained; pending ranges now
				// use the normal incomplete-payload rules without waiting again.
				pipe.sort.finishing = true
				pipe.mu.Unlock()
			}
		}
		shard.mu.Unlock()
	}
	watcher.flushSequenceGaps(0, 1)
	for i := range watcher.trace.connShards {
		shard := &watcher.trace.connShards[i]
		shard.mu.Lock()
		for _, flows := range []map[CUniID]*FlowPipe{shard.open, shard.closed} {
			for id, pipe := range flows {
				if decoder, ok := pipe.Decoder.(interface{ BufferedBytes() int }); ok && decoder.BufferedBytes() > 0 {
					exporter.IncBPFEventDrop("l7flow", "stream", "shutdown_incomplete")
				}
				pipe.releaseQueuedData("shutdown")
				delete(flows, id)
			}
		}
		shard.mu.Unlock()
	}
	watcher.ptsMu.Lock()
	pts := append(watcher.trace.ptsPrv, watcher.trace.ptsCur...)
	watcher.trace.ptsPrv, watcher.trace.ptsCur = nil, nil
	watcher.traceSendingBytes += watcher.traceCurrentBytes + watcher.tracePreviousBytes
	watcher.traceCurrentBytes, watcher.tracePreviousBytes = 0, 0
	watcher.ptsMu.Unlock()
	for _, pt := range pts {
		setInnerID(pt, &watcher.trace.threadInnerID)
	}
	if err := feedEBPFSpan(inputTracing, point.Tracing, pts); err != nil {
		log.Error(err)
	}
	watcher.ptsMu.Lock()
	watcher.traceSendingBytes = 0
	watcher.ptsMu.Unlock()
	exporter.ObserveCacheBytes("l7flow", "trace_buffer", 0)
}
func (tracer *Tracer) flushAggregates() {
	for _, pool := range tracer.aggPool {
		if pts := pool.Export(tracer.tags, tracer.k8sInfo); len(pts) > 0 {
			if err := feed(inputHTTPFlow, point.Network, pts); err != nil {
				log.Error(err)
			}
		}
	}
}

// Late records cannot reopen a completed kernel socket generation. When the
// bounded tombstones fill, a birth-time boundary keeps removed identities dead;
// active pipes remain valid, and only unseen older identities are rejected.
func (s *connMapShard) rememberRetired(id CUniID, stamp int64, limit int) {
	s.ensureMaps()
	if len(s.retired) >= limit {
		for id := range s.retired {
			s.retiredBefore = max(s.retiredBefore, id.ktime)
		}
		s.retired = make(map[CUniID]int64)
	}
	s.retired[id] = stamp
}
