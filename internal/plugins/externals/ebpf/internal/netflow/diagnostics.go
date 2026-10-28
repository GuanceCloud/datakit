//go:build linux

package netflow

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"sync"
	"syscall"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netrole"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/conntrack"
)

// This is collector-local evidence, never an additional DataKit measurement.
type DiagnosticConnection struct {
	ID              string         `json:"id"`
	Info            ConnectionInfo `json:"tuple"`
	Protocol        string         `json:"protocol"`
	Local           string         `json:"local"`
	Remote          string         `json:"remote"`
	NATDest         string         `json:"nat_destination,omitempty"`
	Role            string         `json:"role"`
	RoleSource      string         `json:"role_source"`
	Start           int64          `json:"start_ns"`
	LastSeen        int64          `json:"last_seen_ns"`
	AppClose        int64          `json:"app_close_ns,omitempty"`
	Destroy         int64          `json:"destroy_ns,omitempty"`
	LastActor       uint32         `json:"last_actor_pid"`
	LastError       int32          `json:"last_errno,omitempty"`
	ErrorText       string         `json:"last_error,omitempty"`
	SendErrors      uint32         `json:"send_errors"`
	RecvErrors      uint32         `json:"recv_errors"`
	Faults          flowFaults     `json:"faults"`
	Counters        ConnFullStats  `json:"cumulative"`
	TCP             *DiagnosticTCP `json:"tcp,omitempty"`
	PacketSemantics string         `json:"packet_semantics"`
	Final           bool           `json:"final"`
}

// Timer and reset counts describe kernel function invocations. A zero count
// is meaningful only when health.tcp_hooks reports that capability attached.
type DiagnosticTCP struct {
	LifecycleIncomplete bool   `json:"lifecycle_incomplete"`
	State               string `json:"state"`
	StateChanged        int64  `json:"state_changed_ns,omitempty"`
	Established         int64  `json:"established_ns,omitempty"`
	ConnectDuration     uint64 `json:"connect_duration_ns,omitempty"`
	CloseWaitDuration   uint64 `json:"close_wait_duration_ns,omitempty"`
	RTOFires            uint32 `json:"rto_timer_fires"`
	Probe0Calls         uint32 `json:"probe0_calls"`
	ActiveResetCalls    uint32 `json:"active_reset_calls"`
	ReceivedResets      uint32 `json:"received_resets"`
	LastRTO             int64  `json:"last_rto_ns,omitempty"`
	LastProbe0          int64  `json:"last_probe0_ns,omitempty"`
	LastReset           int64  `json:"last_reset_ns,omitempty"`
}

func diagnosticTCP(flow flowLedger, mono uint64, wall func(uint64) int64) *DiagnosticTCP {
	if !ConnProtocolIsTCP(flow.Info.Meta) {
		return nil
	}
	d := flow.Diagnostics
	names := [...]string{"unknown", "ESTABLISHED", "SYN_SENT", "SYN_RECV", "FIN_WAIT1", "FIN_WAIT2", "TIME_WAIT", "CLOSE", "CLOSE_WAIT", "LAST_ACK", "LISTEN", "CLOSING", "NEW_SYN_RECV"}
	state := "unknown"
	if d.State < uint32(len(names)) {
		state = names[d.State]
	}
	result := &DiagnosticTCP{LifecycleIncomplete: flow.LifecycleIncomplete, State: state, StateChanged: wall(d.StateChanged),
		Established: wall(d.Established), RTOFires: d.RTOFires, Probe0Calls: d.Probe0Calls,
		ActiveResetCalls: d.ActiveResetCalls, ReceivedResets: d.ReceivedResets,
		LastRTO: wall(d.LastRTO), LastProbe0: wall(d.LastProbe0), LastReset: wall(d.LastReset)}
	if flow.Last.Stats.Direction == ConnDirectionOutgoing && d.Established >= flow.Birth && flow.Birth != 0 {
		result.ConnectDuration = d.Established - flow.Birth
	}
	if d.CloseWaitStart != 0 {
		end := d.CloseWaitEnd
		if end == 0 {
			end = mono
			if flow.Destroy != 0 {
				end = flow.Destroy
			}
		}
		if end >= d.CloseWaitStart {
			result.CloseWaitDuration = end - d.CloseWaitStart
		}
	}
	return result
}

type diagnosticState struct {
	Evidence      NetworkEvidence               `json:"network_evidence"`
	Health        diagnosticHealth              `json:"health"`
	Updated       int64                         `json:"updated_ns"`
	Error         string                        `json:"error,omitempty"`
	OutboxBatches int                           `json:"pending_batches"`
	Dropped       outputDropCounts              `json:"output_drops"`
	OutboxBytes   int                           `json:"pending_bytes"`
	Rows          map[flowKey]diagnosticEntry   `json:"-"`
	Index         map[diagnosticTuple][]flowKey `json:"-"`
	Retired       []flowKey                     `json:"-"`
	ClockOffset   int64                         `json:"-"`
}
type diagnosticMap struct {
	Entries  uint32 `json:"entries"`
	Capacity uint32 `json:"capacity"`
}
type diagnosticHealth struct {
	DiagnosticMapFailures        map[string]uint64        `json:"diagnostic_map_failures,omitempty"`
	TCPLifecycleCPUs             []int                    `json:"tcp_lifecycle_online_cpus"`
	TCPLifecycleCoverageComplete bool                     `json:"tcp_lifecycle_cpu_coverage_complete"`
	TCPLifecycleSource           string                   `json:"tcp_lifecycle_source"`
	TCPLifecycleRecords          uint64                   `json:"tcp_lifecycle_records"`
	TCPLifecycleLost             uint64                   `json:"tcp_lifecycle_lost"`
	TCPLifecycleReadErrors       uint64                   `json:"tcp_lifecycle_read_errors"`
	TCPHooks                     map[string]bool          `json:"tcp_hooks"`
	Maps                         map[string]diagnosticMap `json:"maps"`
	Failures                     map[string]uint64        `json:"failures"`
	KprobeMisses                 map[string]uint64        `json:"kprobe_misses"`
	KprobeProfileAvailable       bool                     `json:"kprobe_profile_available"`
}

func updateDiagnosticTCPHooks(runtime *bpfutil.Runtime, source *tcpTraceSource) {
	hooks := map[string]bool{"state_changes": false, "socket_destroy": false, "rto_timer_fires": false, "probe0_calls": false, "active_reset_calls": false, "received_resets": false, "retransmit_events": false}
	programs := map[string]string{"tracepoint__tcp_retransmit_skb": "retransmit_events", "kprobe__tcp_set_state": "state_changes", "tracepoint__tcp_set_state": "state_changes", "tracepoint__inet_sock_set_state": "state_changes", "kprobe__tcp_v4_destroy_sock": "socket_destroy", "kprobe__sk_destruct": "socket_destroy", "tracepoint__tcp_destroy_sock": "socket_destroy", "kprobe__tcp_retransmit_timer": "rto_timer_fires", "kprobe__tcp_send_probe0": "probe0_calls", "kprobe__tcp_send_active_reset": "active_reset_calls", "kprobe__tcp_reset": "received_resets"}
	for _, spec := range runtime.Probes {
		if spec != nil {
			if name, ok := programs[spec.ID.Program]; ok {
				hooks[name] = true
			}
		}
	}
	lifecycle := "tracing BPF fallback; inspect probe missed-instance counters"
	if source != nil {
		hooks["state_changes"], hooks["socket_destroy"] = true, true
		lifecycle = "native perf: " + source.stateTracepoint + ", tcp:tcp_destroy_sock"
	}
	diagnosticCache.Lock()
	diagnosticCache.State.Health.TCPLifecycleSource = lifecycle
	diagnosticCache.State.Health.TCPLifecycleLost = 0
	diagnosticCache.State.Health.TCPLifecycleReadErrors = 0
	diagnosticCache.State.Health.TCPHooks = hooks
	diagnosticCache.Unlock()
}

func updateDiagnosticMap(name string, count, capacity uint32) {
	diagnosticCache.Lock()
	defer diagnosticCache.Unlock()
	if diagnosticCache.State.Health.Maps == nil {
		diagnosticCache.State.Health.Maps = map[string]diagnosticMap{}
	}
	maps := make(map[string]diagnosticMap, len(diagnosticCache.State.Health.Maps)+1)
	for key, value := range diagnosticCache.State.Health.Maps {
		maps[key] = value
	}
	maps[name] = diagnosticMap{count, capacity}
	diagnosticCache.State.Health.Maps = maps
}
func updateDiagnosticFailures(counts map[string]uint64, misses map[string]uint64, available bool) {
	diagnosticCache.Lock()
	defer diagnosticCache.Unlock()
	diagnosticCache.State.Health.Failures = counts
	diagnosticCache.State.Health.KprobeMisses = misses
	diagnosticCache.State.Health.KprobeProfileAvailable = available
}

type diagnosticTuple struct {
	Src, Dst            [4]uint32
	Netns, Sport, Dport uint32
}

// Diagnostics owns a read-only projection, never reporting watermarks or Extra.
// Keeping Extra here would retain aggregation state after its output was sent.
type diagnosticFlow struct {
	Info                ConnectionInfo
	Last                ConnFullStats
	Faults              flowFaults
	Diagnostics         flowTCPDiagnostics
	Birth               uint64
	AppClose            uint64
	Destroy             uint64
	LastActor           uint32
	LastError           int32
	SendErrors          uint32
	RecvErrors          uint32
	LifecycleIncomplete bool
	Final               bool
}

func newDiagnosticFlow(flow flowLedger) diagnosticFlow {
	last := flow.Last
	last.Extra = nil
	return diagnosticFlow{Info: flow.Info, Last: last, Faults: flow.Faults, Diagnostics: flow.Diagnostics,
		Birth: flow.Birth, AppClose: flow.AppClose, Destroy: flow.Destroy, LastActor: flow.LastActor,
		LastError: flow.LastError, SendErrors: flow.SendErrors, RecvErrors: flow.RecvErrors,
		LifecycleIncomplete: flow.LifecycleIncomplete, Final: flow.Final}
}

func (flow diagnosticFlow) ledger() flowLedger {
	return flowLedger{Info: flow.Info, Last: flow.Last, Faults: flow.Faults, Diagnostics: flow.Diagnostics,
		Birth: flow.Birth, AppClose: flow.AppClose, Destroy: flow.Destroy, LastActor: flow.LastActor,
		LastError: flow.LastError, SendErrors: flow.SendErrors, RecvErrors: flow.RecvErrors,
		LifecycleIncomplete: flow.LifecycleIncomplete, Final: flow.Final}
}

type diagnosticEntry struct {
	Flow    diagnosticFlow
	Offset  int64
	Retired bool
}

func tupleForFlow(flow flowLedger) diagnosticTuple {
	return tupleForInfo(flow.Info)
}

func tupleForInfo(info ConnectionInfo) diagnosticTuple {
	src, dst := info.Saddr, info.Daddr
	if src[0] == 0 && src[1] == 0 && src[2] == 0xffff0000 {
		src[2] = 0
	}
	if dst[0] == 0 && dst[1] == 0 && dst[2] == 0xffff0000 {
		dst[2] = 0
	}
	return diagnosticTuple{src, dst, info.Netns, info.Sport, info.Dport}
}

var diagnosticCache = struct {
	sync.RWMutex
	State diagnosticState
}{State: diagnosticState{Rows: map[flowKey]diagnosticEntry{}, Index: map[diagnosticTuple][]flowKey{}}}

// ACKs only change queue health; they never rebuild connection evidence.
func publishOutputDiagnostics(state coreState) {
	diagnosticCache.Lock()
	defer diagnosticCache.Unlock()
	diagnosticCache.State.OutboxBatches = len(state.Outbox)
	diagnosticCache.State.OutboxBytes = state.OutboxBytes
	diagnosticCache.State.Dropped = state.Dropped
}

func publishDiagnosticError(err error) {
	diagnosticCache.Lock()
	defer diagnosticCache.Unlock()
	diagnosticCache.State.Error = err.Error()
}

func removeDiagnosticEntry(state *diagnosticState, id flowKey) {
	entry := state.Rows[id]
	delete(state.Rows, id)
	key := tupleForInfo(entry.Flow.Info)
	ids := state.Index[key]
	for i, value := range ids {
		if value == id {
			copy(ids[i:], ids[i+1:])
			ids[len(ids)-1] = flowKey{}
			ids = ids[:len(ids)-1]
			break
		}
	}
	if len(ids) == 0 {
		delete(state.Index, key)
	} else {
		state.Index[key] = ids
	}
}

func retireDiagnosticEntry(next *diagnosticState, id flowKey) {
	entry, exists := next.Rows[id]
	if !exists || entry.Retired {
		return
	}
	entry.Retired = true
	if next.ClockOffset != 0 {
		entry.Offset = next.ClockOffset
	}
	next.Rows[id] = entry
	next.Retired = append(next.Retired, id)
}

func expireDiagnosticHistory(next *diagnosticState, now int64) {
	kept := next.Retired[:0]
	for _, id := range next.Retired {
		entry, exists := next.Rows[id]
		if !exists || !entry.Retired {
			continue
		}
		if now-(entry.Offset+int64(entry.Flow.Last.Stats.Timestamp)) > int64(2*time.Minute) {
			removeDiagnosticEntry(next, id)
		} else {
			kept = append(kept, id)
		}
	}
	clear(next.Retired[len(kept):])
	next.Retired = kept
	if len(kept) == 0 {
		next.Retired = nil
	}
}

func upsertDiagnosticEntry(next *diagnosticState, id flowKey, flow flowLedger, limit int) {
	previous, exists := next.Rows[id]
	if !exists && len(next.Rows) >= limit {
		for len(next.Retired) > 0 {
			stale := next.Retired[0]
			next.Retired[0] = flowKey{}
			next.Retired = next.Retired[1:]
			if entry, present := next.Rows[stale]; present && entry.Retired {
				removeDiagnosticEntry(next, stale)
				break
			}
		}
	}
	if exists && tupleForInfo(previous.Flow.Info) != tupleForFlow(flow) {
		removeDiagnosticEntry(next, id)
		exists = false
	}
	if !exists && ConnProtocolIsTCP(flow.Info.Meta) {
		key := tupleForFlow(flow)
		next.Index[key] = append(next.Index[key], id)
	}
	next.Rows[id] = diagnosticEntry{Flow: newDiagnosticFlow(flow), Offset: next.ClockOffset}
}

func publishDiagnostics(state coreState, err error) {
	publishDiagnosticRows(state, nil, nil, err, true)
}

// Changes are published only after the collector's complete scan commits.
// Expiration visits retired history, never all unchanged active connections.
func publishDiagnosticChanges(state coreState, dirty, retired []flowKey, err error) {
	publishDiagnosticRows(state, dirty, retired, err, false)
}

func publishDiagnosticRows(state coreState, dirty, retired []flowKey, err error, full bool) {
	now, mono := time.Now().UnixNano(), monotonicNS()
	diagnosticCache.Lock()
	defer diagnosticCache.Unlock()
	next := &diagnosticCache.State
	if next.Rows == nil {
		next.Rows = make(map[flowKey]diagnosticEntry)
	}
	if next.Index == nil {
		next.Index = make(map[diagnosticTuple][]flowKey)
	}
	if full {
		for id := range next.Rows {
			if _, active := state.Flows[id]; !active {
				retireDiagnosticEntry(next, id)
			}
		}
	} else {
		for _, id := range retired {
			retireDiagnosticEntry(next, id)
		}
	}
	next.Updated, next.OutboxBatches, next.OutboxBytes, next.Dropped = now, len(state.Outbox), state.OutboxBytes, state.Dropped
	next.ClockOffset = now - int64(mono)
	next.Error = ""
	if err != nil {
		next.Error = err.Error()
	}
	limit := 2 * max(len(state.Flows), defaultNetflowMapMaxEntries)
	if full {
		for id, flow := range state.Flows {
			upsertDiagnosticEntry(next, id, flow, limit)
		}
	} else {
		for _, id := range dirty {
			if flow, exists := state.Flows[id]; exists {
				upsertDiagnosticEntry(next, id, flow, limit)
			}
		}
	}
	expireDiagnosticHistory(next, now)
}

// Active rows use the current monotonic-to-wall conversion without rewriting
// every ledger on clock adjustment. Retired history keeps its last active offset.
func diagnosticEntryAt(entry diagnosticEntry, offset int64) diagnosticEntry {
	if !entry.Retired && offset != 0 {
		entry.Offset = offset
	}
	return entry
}

// Display strings and JSON objects are created only for the bounded response.
func diagnosticConnection(id flowKey, entry diagnosticEntry, mono uint64) DiagnosticConnection {
	flow := entry.Flow.ledger()
	wall := func(value uint64) int64 {
		if value == 0 {
			return 0
		}
		return entry.Offset + int64(value)
	}
	role, source := connectionRole(flow)
	sum := sha256.Sum256([]byte(flowID(id)))
	row := DiagnosticConnection{ID: hex.EncodeToString(sum[:12]), Info: flow.Info, Role: role, RoleSource: source,
		Start: wall(flow.Birth), LastSeen: wall(flow.Last.Stats.Timestamp), AppClose: wall(flow.AppClose), Destroy: wall(flow.Destroy),
		LastActor: flow.LastActor, LastError: flow.LastError, Faults: flow.Faults, SendErrors: flow.SendErrors, RecvErrors: flow.RecvErrors,
		Counters: flow.Last, TCP: diagnosticTCP(flow, mono, wall), Final: flow.Final}
	row.Protocol, row.Local, row.Remote, row.NATDest = diagnosticEndpoints(flow.Info)
	row.PacketSemantics = "sampled kernel TCP segments; late FIN/ACK and offload can differ from wire packets"
	if !ConnProtocolIsTCP(flow.Info.Meta) {
		row.PacketSemantics = "completed application I/O calls; cork/GSO/GRO can change wire datagram count"
	}
	if flow.LastError < 0 {
		row.ErrorText = syscall.Errno(-int64(flow.LastError)).Error()
	}
	return row
}

// Addresses retain the socket perspective and raw ports, including IPv6 brackets.
func diagnosticEndpoints(info ConnectionInfo) (protocol, local, remote, nat string) {
	protocol = "udp"
	if ConnProtocolIsTCP(info.Meta) {
		protocol = "tcp"
	}
	v6 := !ConnAddrIsIPv4(info.Meta)
	endpoint := func(addr [4]uint32, port uint32) string {
		return net.JoinHostPort(U32BEToIP(addr, v6).String(), strconv.FormatUint(uint64(port), 10))
	}
	local, remote = endpoint(info.Saddr, info.Sport), endpoint(info.Daddr, info.Dport)
	if info.NATDport != 0 {
		nat = endpoint(info.NATDaddr, info.NATDport)
	}
	return protocol, local, remote, nat
}

// ResolveSocketDirection associates only a unique tuple, namespace and lifetime.
// Ambiguous generations (including NAT collisions) leave packet evidence alone.
func ResolveSocketDirection(src, dst string, sport, dport uint32, netns string, ts int64) (string, bool) {
	role, source := resolveSocketRole(src, dst, sport, dport, netns, ts)
	return role, source == netrole.Observed
}

func resolveSocketRole(src, dst string, sport, dport uint32, netns string, ts int64) (string, netrole.Source) {
	ns, err := strconv.ParseUint(netns, 10, 32)
	if err != nil || ts == 0 {
		return "", netrole.Unknown
	}
	sourceIP, target := net.ParseIP(src), net.ParseIP(dst)
	if sourceIP == nil || target == nil {
		return "", netrole.Unknown
	}
	key := diagnosticTuple{diagnosticAddress(sourceIP), diagnosticAddress(target), uint32(ns), sport, dport}
	diagnosticCache.RLock()
	defer diagnosticCache.RUnlock()
	found, matches := "", 0
	source := netrole.Unknown
	for _, id := range diagnosticCache.State.Index[key] {
		entry, ok := diagnosticCache.State.Rows[id]
		if !ok {
			continue
		}
		entry = diagnosticEntryAt(entry, diagnosticCache.State.ClockOffset)
		flow := entry.Flow
		if !ConnProtocolIsTCP(flow.Info.Meta) {
			continue
		}
		start, destroy := entry.Offset+int64(flow.Birth), int64(0)
		if flow.Destroy != 0 {
			destroy = entry.Offset + int64(flow.Destroy)
		}
		if ts < start || (destroy != 0 && ts > destroy) {
			continue
		}
		matches++
		switch flow.Last.Stats.Direction {
		case ConnDirectionIncoming, ConnDirectionOutgoing:
			found = ConnDirection2Str(flow.Last.Stats.Direction)
			source = netrole.Observed
		default:
			// The external compatibility fallback isn't observed socket evidence.
			found = DirectionUnknown
			source = netrole.Unknown
			if flow.Info.listenerRole && projectedListener(flow.Info) {
				found, source = DirectionIncoming, netrole.Listener
			}
		}
	}
	if matches != 1 {
		return "", netrole.Unknown
	}
	return found, source
}

// ResolvePacketDirection is called by gather, never the packet hot path. NAT
// restores identity only; the original socket must still have an observed role.
func ResolvePacketDirection(src, dst string, sport, dport uint32, netns string, first, last int64) (string, bool) {
	role, source := ResolvePacketRole(src, dst, sport, dport, netns, first, last)
	return role, source == netrole.Observed
}

// ResolvePacketRole keeps listener inference distinguishable from observed socket
// roles, including after a unique namespace/lifetime-qualified NAT association.
func ResolvePacketRole(src, dst string, sport, dport uint32, netns string, first, last int64) (string, netrole.Source) {
	if role, source := resolveSocketRole(src, dst, sport, dport, netns, last); source != netrole.Unknown {
		return role, source
	}
	ns, err := strconv.ParseUint(netns, 10, 32)
	if err != nil || first <= 0 || last < first {
		return "", netrole.Unknown
	}
	source, target := net.ParseIP(src), net.ParseIP(dst)
	if source == nil || target == nil || (source.To4() == nil) != (target.To4() == nil) {
		return "", netrole.Unknown
	}
	diagnosticCache.RLock()
	offset := diagnosticCache.State.ClockOffset
	diagnosticCache.RUnlock()
	if offset == 0 || first <= offset || last <= offset {
		return "", netrole.Unknown
	}
	var meta uint32
	if source.To4() == nil {
		meta = ConnL3IPv6
	}
	original, ok := conntrack.LookupPacketSocketTuple(diagnosticAddress(source), diagnosticAddress(target), sport, dport, uint32(ns), meta, conntrack.ObservationWindow{Birth: uint64(first - offset), At: uint64(last - offset)})
	if !ok {
		return "", netrole.Unknown
	}
	return resolveSocketRole(U32BEToIP(original.Source, original.IPv6).String(), U32BEToIP(original.Destination, original.IPv6).String(), original.SourcePort, original.DestinationPort, strconv.FormatUint(uint64(original.NetNS), 10), last)
}

// ServeDiagnostics shares the opt-in local profiling listener. Limit/filter
// parameters bound response size; payloads and kernel pointers are excluded.
func ServeDiagnostics(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	limit := 100
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil {
		limit = max(1, min(n, 1000))
	}
	pid, _ := strconv.ParseUint(r.URL.Query().Get("pid"), 10, 32)
	port, _ := strconv.ParseUint(r.URL.Query().Get("port"), 10, 16)
	diagnosticCache.RLock()
	state := diagnosticCache.State
	rows := make([]DiagnosticConnection, 0, limit)
	mono := monotonicNS()
	for id, entry := range state.Rows {
		info := entry.Flow.Info
		if port != 0 && info.Sport != uint32(port) && info.Dport != uint32(port) {
			continue
		}
		if pid != 0 && info.Pid != uint32(pid) {
			continue
		}
		if ns := r.URL.Query().Get("netns"); ns != "" && ns != strconv.FormatUint(uint64(info.Netns), 10) {
			continue
		}
		rows = append(rows, diagnosticConnection(id, diagnosticEntryAt(entry, state.ClockOffset), mono))
		if len(rows) == limit {
			break
		}
	}
	diagnosticCache.RUnlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(struct {
		Evidence            NetworkEvidence        `json:"network_evidence"`
		Health              diagnosticHealth       `json:"health"`
		Updated             int64                  `json:"updated_ns"`
		Error               string                 `json:"error,omitempty"`
		Pending             int                    `json:"pending_batches"`
		PendingBytes        int                    `json:"pending_bytes"`
		PendingLimitBytes   int                    `json:"pending_limit_bytes"`
		PendingLimitBatches int                    `json:"pending_limit_batches"`
		Dropped             outputDropCounts       `json:"output_drops"`
		Connections         []DiagnosticConnection `json:"connections"`
	}{state.Evidence, state.Health, state.Updated, state.Error, state.OutboxBatches, state.OutboxBytes, defaultOutputQueueBytes, defaultOutputQueueBatches, state.Dropped, rows})
}

func diagnosticAddress(ip net.IP) [4]uint32 {
	var addr [4]uint32
	if v4 := ip.To4(); v4 != nil {
		addr[3] = binary.LittleEndian.Uint32(v4)
		return addr
	}
	v6 := ip.To16()
	for i := range addr {
		addr[i] = binary.LittleEndian.Uint32(v6[i*4:])
	}
	return addr
}
