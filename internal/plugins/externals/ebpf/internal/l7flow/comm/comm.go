//go:build linux
// +build linux

// Package comm stores connection information
package comm

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
	"golang.org/x/sys/unix"

	"github.com/GuanceCloud/cliutils/logger"
	expRand "golang.org/x/exp/rand"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netflow"
)

type FnID int

const (
	FnUnknown FnID = iota
	FnSysWrite
	FnSysRead
	FnSysSendto
	FnSysRecvfrom
	FnSysWritev
	FnSysReadv
	FnSysSendfile
	FnSysClose
	FnSSLWrite
	FnSSLRead
)

type Direcion uint8

const (
	DUnknown Direcion = iota
	DIn
	DOut
)

const (
	DirectionOutgoing = "outgoing"
	DirectionIncoming = "incoming"
	DirectionUnknown  = "unknown"

	FieldPid          = "pid"
	FieldUserThread   = "tid_usr"
	FieldKernelThread = "tid"
	FieldKernelTime   = "ktime"

	FieldBytesWritten = "bytes_written"
	FieldBytesRead    = "bytes_read"

	FieldHTTPRoute      = "http_route"
	FieldHTTPMethod     = "http_method"
	FieldHTTPHost       = "http_host"
	FieldHTTPStatusCode = "http_status_code"
	FieldHTTPVersion    = "http_version"

	FieldGRPCStatusCode = "grpc_status_code"
	FieldGRPCMessage    = "grpc_message"

	FieldMysqlStatusCode = "mysql_status_code"
	FieldMysqlErrMsg     = "mysql_err_msg"
	FieldMysqlComment    = "mysql_comment"

	FieldAMQPReqMethod  = "amqp_req_method"
	FieldAMQPRespMethod = "amqp_resp_method"
	FieldAMQPClass      = "amqp_class"
	FieldAMQPQueue      = "amqp_queue"
	FieldAMQPExchange   = "amqp_exchange"
	FieldAMQPRoutingKey = "amqp_routing_key"
	FieldAMQPVhost      = "amqp_vhost"

	FieldPgsqlComment     = "pgsql_comment"
	FieldPgsqlAffectedRow = "pgsql_affected_row"
	FieldPgsqlStatusCode  = "pgsql_status_code"
	FieldPgsqlErrMsg      = "pgsql_err_msg"
	FieldPgsqlMsg         = "pgsql_msg"
	FieldPgsqlStatus      = "pgsql_status"
	FieldPgsqlReqType     = "pgsql_request_type"
	FieldPgsqlRespType    = "pgsql_response_type"

	FieldResourceType = "resource_type"
	FieldStatusMsg    = "status_msg"
	FieldErrMsg       = "err_msg"
	FieldErrCode      = "err_code"
	FieldStatusCode   = "status_code"

	FieldStatus    = "status"
	FieldStatusI   = "status_mode"
	FieldOperation = "operation"
	FieldResource  = "resource"

	NoValue = "N/A"
)

func (d Direcion) String() string {
	switch d { //nolint:exhaustive
	case DIn:
		return DirectionIncoming
	case DOut:
		return DirectionOutgoing
	default:
		return DirectionUnknown
	}
}

func (fn FnID) String() string {
	switch fn { //nolint:exhaustive
	case FnSysWrite:
		return "write"
	case FnSysRead:
		return "read"
	case FnSysSendto:
		return "sendto"
	case FnSysRecvfrom:
		return "recvfrom"
	case FnSysWritev:
		return "writev"
	case FnSysReadv:
		return "readv"
	case FnSysSendfile:
		return "sendfile"
	case FnSSLWrite:
		return "ssl_write"
	case FnSSLRead:
		return "ssl_read"
	case FnSysClose:
		return "close"
	default:
		return "unknown"
	}
}

type ConnectionInfo struct {
	Saddr [4]uint32 `json:"saddr"`
	Daddr [4]uint32 `json:"daddr"`
	Sport uint32    `json:"sport"`
	Dport uint32    `json:"dport"`
	Pid   uint32    `json:"pid"`
	Netns uint32    `json:"netns"`
	Meta  uint32    `json:"meta"`

	BirthMonoNS    uint64 `json:"-"`
	ObservedMonoNS uint64 `json:"-"`

	NATDaddr [4]uint32 `json:"nat_daddr"`
	NATDport uint32    `json:"nat_dport"`
	NATState uint16    `json:"-"`

	ProcessName string `json:"process_name"`
	TaskName    string `json:"task_name"`
	ServiceName string `json:"service_name"`
}

const (
	NATUnknown uint16 = iota
	NATProven
	NATConflict
)

// ObserveNAT retains only packet proof for this socket generation. Conflicting
// evidence stays unknown even when a later event is delayed or lacks a binding.
func (conn *ConnectionInfo) ObserveNAT(event ConnectionInfo) {
	if conn.NATState == NATConflict {
		return
	}
	if event.NATState != NATConflict && (event.NATState != NATProven ||
		event.NATDport == 0 || event.NATDaddr == [4]uint32{}) {
		return
	}
	if event.NATState == NATConflict || conn.NATState == NATProven &&
		(conn.NATDaddr != event.NATDaddr || conn.NATDport != event.NATDport) {
		conn.NATDaddr, conn.NATDport, conn.NATState = [4]uint32{}, 0, NATConflict
	} else {
		conn.NATDaddr, conn.NATDport, conn.NATState = event.NATDaddr, event.NATDport, NATProven
	}
}

func (conn ConnectionInfo) String() string {
	return fmt.Sprintf("%s:%d -> %s:%d, pid:%d, tcp:%t", netflow.U32BEToIP(conn.Saddr,
		!netflow.ConnAddrIsIPv4(conn.Meta)), conn.Sport,
		netflow.U32BEToIP(conn.Daddr, !netflow.ConnAddrIsIPv4(conn.Meta)),
		conn.Dport, conn.Pid, netflow.ConnProtocolIsTCP(conn.Meta))
}

type NICDirection int

const (
	NICDUnknown NICDirection = iota
	NICDIngress
	NICDEgress
)

func FnInOut(fn FnID) NICDirection {
	switch fn { //nolint:exhaustive
	case FnSysWrite:
		return NICDEgress
	case FnSysRead:
		return NICDIngress
	case FnSysSendto:
		return NICDEgress
	case FnSysRecvfrom:
		return NICDIngress
	case FnSysWritev:
		return NICDEgress
	case FnSysReadv:
		return NICDIngress
	case FnSysSendfile:
		return NICDEgress
	case FnSSLWrite:
		return NICDEgress
	case FnSSLRead:
		return NICDIngress
	default:
		return NICDUnknown
	}
}

type NetwrkData struct {
	Conn         ConnectionInfo `json:"conn"`
	CaptureSize  int            `json:"act_size"`
	FnCallSize   int            `json:"fn_call_size"`
	TCPSeq       uint32         `json:"tcp_seq"`
	Thread       [2]uint64      `json:"thread"`
	TS           uint64         `json:"ts"`
	TSTail       uint64         `json:"ts_tail"`
	Index        uint64         `json:"index"`
	Fn           FnID           `json:"fn_id"`
	Payload      []byte         `json:"payload"`
	SockPtr      uint64
	Gap          bool      `json:"-"`
	Timeline     bool      `json:"-"`
	WireSeq      bool      `json:"-"`
	WireBase     [2]uint32 `json:"-"`
	SourceCPU    int       `json:"-"`
	SourceSeq    uint64    `json:"-"`
	GapCount     uint64    `json:"-"`
	MissingBytes uint32    `json:"-"`
	LossEpoch    uint64    `json:"-"`
	QueuedAt     time.Time `json:"-"`
	WireClose    bool      `json:"-"`
	CloseEnd     [2]uint32 `json:"-"`
}

// IOBytes is the completed I/O size, distinct from the bounded parse prefix.
func (d *NetwrkData) IOBytes() int {
	if d.FnCallSize > 0 {
		return d.FnCallSize
	}
	return len(d.Payload)
}

func (d NetwrkData) String() string {
	str := fmt.Sprintf("\tconn %s\n", d.Conn.String())
	str += fmt.Sprintf("\nthread %d, user thread %d, idx %d\n",
		d.Thread[0], d.Thread[1], d.Index)
	str += fmt.Sprintf("\tfn %s, size %d, tcp seq: %d\n", d.Fn.String(),
		d.CaptureSize, d.TCPSeq)

	ts := d.TS
	tsNano := ts % uint64(time.Second)
	ts -= tsNano

	str += fmt.Sprintf("\tts %s %s %s\n", time.Duration(ts).String(),
		time.Duration(tsNano).String(),
		time.Duration(tsNano+d.TSTail).String())
	if len(d.Payload) > 16 {
		str += fmt.Sprintf("\t%s\n", string(d.Payload[:16]))
	} else {
		str += fmt.Sprintf("\t%s\n", string(d.Payload))
	}
	return str
}

var (
	randInnerIDMu sync.Mutex
	randInnerID   = newRandFunc()
)

func newRandFunc() func() int64 {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err == nil {
		v := binary.LittleEndian.Uint64(b)
		r := expRand.New(expRand.NewSource(v))
		r.Seed(v)
		return func() int64 {
			return r.Int63()
		}
	}
	return func() int64 {
		return -1
	}
}

func nextInnerID() int64 {
	randInnerIDMu.Lock()
	defer randInnerIDMu.Unlock()
	if randInnerID == nil {
		randInnerID = newRandFunc()
	}
	return randInnerID()
}

type ThrEntry struct {
	ts      uint64
	innerID int64
}
type threadKey struct {
	pid  uint32
	tid  uint32
	goid uint64
}

func makeThreadKey(pid int32, ids [2]uint64) threadKey {
	key := threadKey{pid: uint32(pid)}
	if ids[1] != 0 {
		key.goid = ids[1]
	} else {
		key.tid = uint32(ids[0])
	}
	return key
}

const threadTraceKeyLimit = 131072
const threadTraceRecordLimit = 524288
const threadTraceHistoryLimit = 4096
const threadTraceRetention = uint64(10 * time.Minute)

// The common timestamp-ordered append overwrites one ring slot at the history
// limit. Old lookups use binary search; delayed inserts shift only this bounded
// thread's history. It avoids copying a full hot history on every request.
type threadHistory struct {
	values       []ThrEntry
	start, count int
}

func (h *threadHistory) at(index int) ThrEntry { return h.values[(h.start+index)%len(h.values)] }
func (h *threadHistory) set(index int, value ThrEntry) {
	h.values[(h.start+index)%len(h.values)] = value
}
func (h *threadHistory) resize(size int) {
	values := make([]ThrEntry, size)
	for index := 0; index < h.count; index++ {
		values[index] = h.at(index)
	}
	h.values = values
	h.start = 0
}

type ThreadTrace struct {
	sync.RWMutex
	Threads                      map[threadKey]*threadHistory
	lastTS                       uint64
	records, slots, delCount     int
	misses                       atomic.Uint64
	historyDrops, admissionDrops uint64
}
type ThreadTraceStats struct {
	Keys, Records int
	Bytes         int64
}

func (t *ThreadTrace) Stats() ThreadTraceStats {
	t.RLock()
	defer t.RUnlock()
	bytes := int64(t.slots)*int64(unsafe.Sizeof(ThrEntry{})) + int64(len(t.Threads))*int64(unsafe.Sizeof(threadKey{})+unsafe.Sizeof(threadHistory{})+unsafe.Sizeof(&threadHistory{}))
	return ThreadTraceStats{len(t.Threads), t.records, bytes}
}

func (t *ThreadTrace) Insert(d Direcion, pid int32, ids [2]uint64, ts uint64) int64 {
	if d != DIn {
		return -1
	}
	id := nextInnerID()
	if pid <= 0 || (ids[0] == 0 && ids[1] == 0) {
		return id
	}
	key := makeThreadKey(pid, ids)
	t.Lock()
	defer t.Unlock()
	if ts > t.lastTS {
		t.lastTS = ts
	}
	if t.Threads == nil {
		t.Threads = make(map[threadKey]*threadHistory)
	}
	history := t.Threads[key]
	if history == nil {
		if len(t.Threads) >= threadTraceKeyLimit || t.records >= threadTraceRecordLimit {
			t.admissionDrops++
			return id
		}
		history = &threadHistory{}
	}
	at := history.count
	if history.count > 0 && ts < history.at(history.count-1).ts {
		at = sort.Search(history.count, func(index int) bool { return history.at(index).ts > ts })
	}
	if history.count >= threadTraceHistoryLimit || t.records >= threadTraceRecordLimit {
		if at == 0 {
			t.historyDrops++
			return id
		}
		history.start = (history.start + 1) % len(history.values)
		history.count--
		at--
		t.records--
		t.historyDrops++
	}
	if history.count == len(history.values) {
		old := len(history.values)
		history.resize(min(threadTraceHistoryLimit, max(1, old*2)))
		t.slots += len(history.values) - old
	}
	for index := history.count; index > at; index-- {
		history.set(index, history.at(index-1))
	}
	history.set(at, ThrEntry{ts: ts, innerID: id})
	history.count++
	t.records++
	t.Threads[key] = history
	return id
}
func (t *ThreadTrace) GetInnerID(pid int32, ids [2]uint64, ts uint64) int64 {
	t.RLock()
	history := t.Threads[makeThreadKey(pid, ids)]
	if history != nil && history.count > 0 {
		last := history.at(history.count - 1)
		if ts >= last.ts {
			t.RUnlock()
			return last.innerID
		}
		at := sort.Search(history.count, func(index int) bool { return history.at(index).ts > ts })
		if at > 0 {
			id := history.at(at - 1).innerID
			t.RUnlock()
			return id
		}
	}
	t.RUnlock()
	t.misses.Add(1)
	return nextInnerID()
}
func (t *ThreadTrace) Cleanup() {
	var clock unix.Timespec
	now := uint64(0)
	if unix.ClockGettime(unix.CLOCK_MONOTONIC, &clock) == nil {
		now = uint64(clock.Nano())
	}
	t.cleanupAt(now)
	exporter.AddThreadCorrelationMisses("l7flow", t.misses.Swap(0))
	t.Lock()
	history, admission := t.historyDrops, t.admissionDrops
	t.historyDrops, t.admissionDrops = 0, 0
	t.Unlock()
	exporter.AddCacheEvictions("l7flow", "thread_correlation", "history", int(history))
	exporter.AddCacheEvictions("l7flow", "thread_correlation", "admission", int(admission))
}
func (t *ThreadTrace) cleanupAt(now uint64) {
	t.Lock()
	defer t.Unlock()
	now = max(now, t.lastTS)
	if now <= threadTraceRetention {
		return
	}
	cutoff := now - threadTraceRetention
	expired := 0
	for key, history := range t.Threads {
		at := sort.Search(history.count, func(index int) bool { return history.at(index).ts >= cutoff })
		if at == 0 {
			continue
		}
		t.records -= at
		expired += at
		if at == history.count {
			t.slots -= len(history.values)
			delete(t.Threads, key)
			t.delCount++
		} else {
			history.start = (history.start + at) % len(history.values)
			history.count -= at
			if len(history.values) > 4*history.count && len(history.values) > 64 {
				old := len(history.values)
				history.resize(history.count)
				t.slots += len(history.values) - old
			}
		}
	}
	if expired > 0 {
		exporter.AddCacheEvictions("l7flow", "thread_correlation", "expired", expired)
	}
	if t.delCount > 1000 && t.delCount >= len(t.Threads) {
		compact := make(map[threadKey]*threadHistory, len(t.Threads))
		for key, history := range t.Threads {
			compact[key] = history
		}
		t.Threads = compact
		t.delCount = 0
	}
}

var log = logger.DefaultSLogger("tracer-comm")

func Init(nl *logger.Logger) {
	randInnerIDMu.Lock()
	randInnerID = newRandFunc()
	randInnerIDMu.Unlock()
	log = nl
	_ = log
}
