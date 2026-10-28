//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package netflow

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/networkdiag"
)

var errorClasses = [...]string{"refused", "timeout", "unreachable", "resource", "permission", "message_size", "reset", "other"}

// New netflow counts are interval deltas and measurements are sampled extrema.
// Role counts stay internal; export derives a string from the observed roles.
// The existing fields keep their original semantics and types.
type networkSummary struct {
	Errors                                                           [8]uint64
	SocketErrors                                                     uint64
	SendErrors, RecvErrors                                           uint64
	Roles                                                            [3]uint64
	Outcomes                                                         [4]uint64
	ConnectDurationCount, ConnectDurationSumUS, ConnectDurationMaxUS uint64
	RTOFires, Probe0Calls, ActiveResetCalls, ReceivedResets          uint64
	SRTTSamples, SRTTMaxUS                                           uint64
}

func (s *networkSummary) add(v networkSummary) {
	for i := range s.Errors {
		s.Errors[i] += v.Errors[i]
	}
	for i := range s.Roles {
		s.Roles[i] += v.Roles[i]
	}
	for i := range s.Outcomes {
		s.Outcomes[i] += v.Outcomes[i]
	}
	s.SocketErrors += v.SocketErrors
	s.SendErrors += v.SendErrors
	s.RecvErrors += v.RecvErrors
	s.ConnectDurationCount += v.ConnectDurationCount
	s.ConnectDurationSumUS += v.ConnectDurationSumUS
	s.ConnectDurationMaxUS = max(s.ConnectDurationMaxUS, v.ConnectDurationMaxUS)
	s.RTOFires += v.RTOFires
	s.Probe0Calls += v.Probe0Calls
	s.ActiveResetCalls += v.ActiveResetCalls
	s.ReceivedResets += v.ReceivedResets
	s.SRTTSamples += v.SRTTSamples
	s.SRTTMaxUS = max(s.SRTTMaxUS, v.SRTTMaxUS)
}

// Maxima are refreshed from finalized and live contributors before export.
func (s *networkSummary) subtract(v networkSummary) {
	for i := range s.Errors {
		s.Errors[i] -= v.Errors[i]
	}
	for i := range s.Roles {
		s.Roles[i] -= v.Roles[i]
	}
	for i := range s.Outcomes {
		s.Outcomes[i] -= v.Outcomes[i]
	}
	s.SocketErrors -= v.SocketErrors
	s.SendErrors -= v.SendErrors
	s.RecvErrors -= v.RecvErrors
	s.ConnectDurationCount -= v.ConnectDurationCount
	s.ConnectDurationSumUS -= v.ConnectDurationSumUS
	s.RTOFires -= v.RTOFires
	s.Probe0Calls -= v.Probe0Calls
	s.ActiveResetCalls -= v.ActiveResetCalls
	s.ReceivedResets -= v.ReceivedResets
	s.SRTTSamples -= v.SRTTSamples
}

func (s networkSummary) fields(dst map[string]any, tcp bool) {
	if !tcp {
		return
	}
	addCount := func(name string, value uint64) {
		if value != 0 {
			dst[name] = int64(value)
		}
	}
	for i, name := range errorClasses {
		addCount("io_errors_"+name, s.Errors[i])
	}
	addCount("tcp_socket_errors", s.SocketErrors)
	addCount("io_send_errors", s.SendErrors)
	addCount("io_recv_errors", s.RecvErrors)
	role := ""
	for i, name := range []string{"client", "server", "unknown"} {
		if s.Roles[i] == 0 {
			continue
		}
		if role != "" {
			role = "mixed"
			break
		}
		role = name
	}
	if role != "" {
		dst["tcp_role_observed"] = role
	}
	for i, name := range []string{"success", "failure", "canceled", "unknown"} {
		addCount("tcp_connect_result_"+name, s.Outcomes[i])
	}
	if s.ConnectDurationCount != 0 {
		dst["tcp_connect_success_duration_count"] = int64(s.ConnectDurationCount)
		dst["tcp_connect_success_duration_sum_us"] = int64(s.ConnectDurationSumUS)
		dst["tcp_connect_success_duration_max_us"] = int64(s.ConnectDurationMaxUS)
	}
	addCount("tcp_rto_timer_fires", s.RTOFires)
	addCount("tcp_probe0_calls", s.Probe0Calls)
	addCount("tcp_active_reset_calls", s.ActiveResetCalls)
	addCount("tcp_resets_received", s.ReceivedResets)
	if s.SRTTSamples != 0 {
		dst["tcp_srtt_snapshot_count"] = int64(s.SRTTSamples)
		dst["tcp_srtt_snapshot_max_us"] = int64(s.SRTTMaxUS)
	}
}

func mergeFaults(old, cur flowFaults) flowFaults {
	if cur.SampledAt < old.SampledAt {
		cur.SampledAt, cur.ACKProgressAt = old.SampledAt, old.ACKProgressAt
		cur.SndUna, cur.UnackedBytes, cur.UnsentBytes, cur.UnreadBytes, cur.SendWindow = old.SndUna, old.UnackedBytes, old.UnsentBytes, old.UnreadBytes, old.SendWindow
		cur.Flags = (cur.Flags &^ 5) | (old.Flags & 5)
	}
	if cur.LastErrorAt < old.LastErrorAt {
		cur.LastErrorAt, cur.LastError = old.LastErrorAt, old.LastError
	}
	if cur.SocketErrorAt < old.SocketErrorAt {
		cur.SocketErrorAt, cur.SocketError = old.SocketErrorAt, old.SocketError
	}
	cur.Flags |= old.Flags & 2
	for i := range cur.Errors {
		cur.Errors[i] = max(cur.Errors[i], old.Errors[i])
	}
	cur.SendErrors = max(cur.SendErrors, old.SendErrors)
	cur.RecvErrors = max(cur.RecvErrors, old.RecvErrors)
	return cur
}
func connectOutcome(f flowLedger) uint8 {
	if !ConnProtocolIsTCP(f.Info.Meta) || f.Last.Stats.Direction != ConnDirectionOutgoing {
		return 0
	}
	if f.Diagnostics.Established != 0 || f.Last.TotalEstablished > 0 {
		return 1
	}
	if f.Faults.SocketError < 0 && (f.AppClose == 0 || f.Faults.SocketErrorAt <= f.AppClose || (f.Diagnostics.State == TCP_CLOSE && f.Diagnostics.StateChanged < f.AppClose)) {
		return 2
	}
	if f.AppClose != 0 && (f.Diagnostics.StateChanged >= f.AppClose || f.Diagnostics.State != TCP_CLOSE) {
		return 3
	}
	if f.Final || f.Diagnostics.State == TCP_CLOSE {
		return 4
	}
	return 0
}
func summaryDelta(old, cur flowLedger) networkSummary {
	var s networkSummary
	if old.Birth == 0 {
		i := 2
		switch cur.Last.Stats.Direction {
		case ConnDirectionOutgoing:
			i = 0
		case ConnDirectionIncoming:
			i = 1
		}
		s.Roles[i] = 1
	}
	for i, n := range cur.Faults.Errors {
		s.Errors[i] = counterDelta(n, old.Faults.Errors[i])
	}
	if cur.Faults.SocketErrorAt > old.Faults.SocketErrorAt && cur.Faults.SocketError < 0 {
		s.SocketErrors = 1
	}
	s.SendErrors = counterDelta(cur.Faults.SendErrors, old.Faults.SendErrors)
	s.RecvErrors = counterDelta(cur.Faults.RecvErrors, old.Faults.RecvErrors)
	if old.Outcome == 0 && cur.Outcome > 0 {
		s.Outcomes[cur.Outcome-1] = 1
	}
	if old.Diagnostics.Established == 0 && cur.Diagnostics.Established >= cur.Birth && cur.Birth != 0 && cur.Last.Stats.Direction == ConnDirectionOutgoing {
		duration := (cur.Diagnostics.Established - cur.Birth) / uint64(time.Microsecond)
		s.ConnectDurationCount = 1
		s.ConnectDurationSumUS = duration
		s.ConnectDurationMaxUS = duration
	}
	s.RTOFires = counterDelta(uint64(cur.Diagnostics.RTOFires), uint64(old.Diagnostics.RTOFires))
	s.Probe0Calls = counterDelta(uint64(cur.Diagnostics.Probe0Calls), uint64(old.Diagnostics.Probe0Calls))
	s.ActiveResetCalls = counterDelta(uint64(cur.Diagnostics.ActiveResetCalls), uint64(old.Diagnostics.ActiveResetCalls))
	s.ReceivedResets = counterDelta(uint64(cur.Diagnostics.ReceivedResets), uint64(old.Diagnostics.ReceivedResets))
	if cur.Faults.Flags&4 != 0 && cur.Faults.SampledAt > old.Faults.SampledAt && cur.Last.TCPStats.Rtt > 0 {
		s.SRTTSamples = 1
		s.SRTTMaxUS = uint64(cur.Last.TCPStats.Rtt)
	}
	return s
}
func connectionRole(f flowLedger) (string, string) {
	switch f.Last.Stats.Direction {
	case ConnDirectionOutgoing:
		return "client", "connect"
	case ConnDirectionIncoming:
		return "server", "accept"
	default:
		if f.Info.listenerRole {
			return "server", "listener"
		}
		return "unknown", "unknown"
	}
}
func networkEntity(f flowLedger) networkdiag.Entity {
	role, source := connectionRole(f)
	port := f.Info.Dport
	switch f.Last.Stats.Direction {
	case ConnDirectionOutgoing:
		role, source, port = "client", "connect", f.Info.Dport
	case ConnDirectionIncoming:
		role, source, port = "server", "accept", f.Info.Sport
	default:
		if f.Info.listenerRole {
			port = f.Info.Sport
		}
	}
	e := networkdiag.Entity{Scope: "connection", NetNS: strconv.FormatUint(uint64(f.Info.Netns), 10),
		PID: f.Info.Pid, Process: f.Info.ProcessName, Service: f.Info.ServiceName,
		Protocol: map[bool]string{true: "tcp", false: "udp"}[ConnProtocolIsTCP(f.Info.Meta)], Role: role, RoleSource: source,
		LocalIP:  U32BEToIP(f.Info.Saddr, !ConnAddrIsIPv4(f.Info.Meta)).String(),
		RemoteIP: U32BEToIP(f.Info.Daddr, !ConnAddrIsIPv4(f.Info.Meta)).String(), ServicePort: port}
	if role == "client" {
		e.LocalIP = ""
	}
	return e
}
func tcpQueueStateAvailable(state uint32) bool {
	switch state {
	case TCP_CLOSE, TCP_TIME_WAIT, TCP_LISTEN, TCP_NEW_SYN_RECV:
		return false
	default:
		return true
	}
}

func networkSample(id string, f flowLedger, mono uint64, now time.Time, retransmitAvailable bool) networkdiag.Sample {
	wall := func(v uint64) int64 {
		if v == 0 {
			return 0
		}
		return now.UnixNano() + int64(v) - int64(mono)
	}
	_, local, remote, nat := diagnosticEndpoints(f.Info)
	sum := sha256.Sum256([]byte(id))
	sample := networkdiag.Sample{ID: hex.EncodeToString(sum[:12]), AtNS: now.UnixNano(), Local: local, Remote: remote, NATDestination: nat,
		Stage: "transfer", LastActor: f.LastActor, SRTTUS: f.Last.TCPStats.Rtt, RTTVarUS: f.Last.TCPStats.RttVar,
		Errno: f.Faults.LastError, SampleAtNS: wall(f.Faults.SampledAt), ACKProgressAtNS: wall(f.Faults.ACKProgressAt),
		UnackedBytes: f.Faults.UnackedBytes, UnsentBytes: f.Faults.UnsentBytes, UnreadBytes: f.Faults.UnreadBytes, SendWindow: f.Faults.SendWindow,
		FaultValuesAvailable: f.Faults.Flags&8 != 0, QueueValuesAvailable: f.Faults.Flags&1 != 0, RTOFires: f.Diagnostics.RTOFires, Probe0Calls: f.Diagnostics.Probe0Calls,
		ReceivedResets: f.Diagnostics.ReceivedResets, ActiveResetCalls: f.Diagnostics.ActiveResetCalls,
		LifecycleIncomplete: f.LifecycleIncomplete, Final: f.Final}
	sample.RetransmitCounterAvailable = retransmitAvailable
	if retransmitAvailable {
		sample.RetransmitsSinceObserved = uint64(max(f.Last.TCPStats.Retransmits, 0))
	}
	sample.SocketErrno, sample.SocketErrorAtNS = f.Faults.SocketError, wall(f.Faults.SocketErrorAt)
	// Lifecycle notifications can precede the final accounting snapshot. A
	// terminal state cannot present its old sequence sample as a current queue.
	if !sample.QueueValuesAvailable || !tcpQueueStateAvailable(f.Diagnostics.State) {
		sample.QueueValuesAvailable = false
		sample.UnackedBytes, sample.UnsentBytes, sample.UnreadBytes, sample.SendWindow = 0, 0, 0, 0
	}
	if mono >= f.Birth && f.Birth != 0 {
		sample.AgeMS = (mono - f.Birth) / uint64(time.Millisecond)
	}
	if tcp := diagnosticTCP(f, mono, wall); tcp != nil {
		sample.State = tcp.State
		sample.ConnectMS = tcp.ConnectDuration / uint64(time.Millisecond)
		if f.Last.TotalEstablished == 0 {
			sample.Stage = "connect"
		}
		if f.AppClose != 0 {
			sample.Stage = "close"
		}
	}
	return sample
}
func ioErrorClass(errno int32) string {
	switch -errno {
	case 90:
		return "message_size"
	case 104, 32, 107, 103:
		return "reset"
	default:
		class := errnoClass(errno)
		if class == "failed" {
			return "other"
		}
		return class
	}
}
func errnoClass(errno int32) string {
	switch -errno {
	case 111:
		return "refused"
	case 110:
		return "timeout"
	case 101, 113, 100, 112:
		return "unreachable"
	case 105, 12, 99, 98:
		return "resource"
	case 13, 1:
		return "permission"
	default:
		return "failed"
	}
}

func (tracer *NetFlowTracer) observeNetworkFlow(id string, old, cur flowLedger) flowLedger {
	return tracer.observeNetworkFlowID(func() string { return id }, old, cur)
}

func (tracer *NetFlowTracer) observeNetworkFlowID(id func() string, old, cur flowLedger) flowLedger {
	if !tracer.diagnostics.Enabled() {
		return cur
	}
	return tracer.observeNetworkFlowAt(id, old, cur, monotonicNS(), time.Now())
}

// These two bits survive the per-minute clue deduplication. No extra connection
// table is needed: only sockets with a severe observation enter the log groups.
const (
	connectionIssueActive uint16 = 1 << 15
	connectionIssueClosed uint16 = 1 << 14
)

func connectionIssueChange(old, cur flowLedger, extra networkSummary, retrans uint64, stall, fresh bool) (string, bool) {
	if !ConnProtocolIsTCP(cur.Info.Meta) || cur.EvidenceMask&connectionIssueClosed != 0 {
		return "", false
	}
	active := cur.EvidenceMask&connectionIssueActive != 0
	established := cur.Outcome == 1 || cur.Last.TotalEstablished > 0 || cur.Diagnostics.Established != 0 || cur.Diagnostics.State == TCP_ESTABLISHED || cur.Diagnostics.State == TCP_CLOSE_WAIT
	reason := ""
	if established {
		switch {
		case extra.SocketErrors > 0:
			reason = "socket_error"
		case extra.SendErrors > 0 || extra.RecvErrors > 0:
			reason = "io_error"
		case stall && !active:
			reason = "ack_stall"
		}
	}
	if active && reason == "" {
		switch {
		case cur.Diagnostics.State != old.Diagnostics.State:
			reason = "state_change"
		case extra.ReceivedResets > 0:
			reason = "received_reset"
		case extra.ActiveResetCalls > 0:
			reason = "active_reset_call"
		case extra.RTOFires > 0:
			reason = "rto"
		case retrans > 0:
			reason = "retransmit"
		case fresh && old.Faults.Flags&1 != 0 && cur.Faults.Flags&1 != 0 && old.Faults.UnackedBytes > 0 && cur.Faults.UnackedBytes == 0 && cur.Faults.SndUna != old.Faults.SndUna:
			reason = "ack_progress"
		}
	}
	closed := (active || reason != "") && (cur.Final || cur.Diagnostics.State == TCP_CLOSE)
	if closed && reason == "" {
		reason = "socket_closed"
	}
	return reason, closed
}

func (tracer *NetFlowTracer) observeNetworkFlowAt(id func() string, old, cur flowLedger, mono uint64, now time.Time) flowLedger {
	m := tracer.diagnostics
	// Healthy unchanged connections take the allocation-free path. Endpoints,
	// process strings, hashes and samples are built only for actual evidence.
	period := mono / uint64(time.Minute)
	cur.EvidencePeriod = period
	if old.EvidencePeriod != period {
		cur.EvidenceMask &= connectionIssueActive | connectionIssueClosed
	}
	extra := summaryDelta(old, cur)
	retrans := counterDelta(uint64(max(cur.Last.TCPStats.Retransmits, 0)), uint64(max(old.Last.TCPStats.Retransmits, 0)))
	fresh := cur.Faults.SampledAt > old.Faults.SampledAt && mono >= cur.Faults.SampledAt && mono-cur.Faults.SampledAt <= uint64(10*time.Second)
	pending := cur.Outcome == 0 && cur.Last.Stats.Direction == ConnDirectionOutgoing && cur.Birth != 0 && mono >= cur.Birth+uint64(10*time.Second) && !cur.Final
	closeWait := cur.Diagnostics.State == TCP_CLOSE_WAIT && cur.Diagnostics.CloseWaitStart != 0 && mono >= cur.Diagnostics.CloseWaitStart+uint64(time.Minute)
	elevated := fresh && cur.Faults.Flags&4 != 0 && cur.Last.TCPStats.Rtt >= 200000
	stall := fresh && (cur.Diagnostics.State == TCP_ESTABLISHED || cur.Diagnostics.State == TCP_CLOSE_WAIT) && cur.Faults.Flags&1 != 0 && cur.Faults.UnackedBytes > 0 && cur.Faults.ACKProgressAt != 0 && mono >= cur.Faults.ACKProgressAt+uint64(10*time.Second)
	backlog := fresh && tcpQueueStateAvailable(cur.Diagnostics.State) && cur.Faults.Flags&1 != 0 && cur.Faults.UnreadBytes >= 65536
	issueReason, issueClosed := connectionIssueChange(old, cur, extra, retrans, stall, fresh)
	persistent := (pending && cur.EvidenceMask&1 == 0) || (closeWait && cur.EvidenceMask&2 == 0) || (elevated && cur.EvidenceMask&4 == 0) || (stall && cur.EvidenceMask&8 == 0) || (backlog && cur.EvidenceMask&16 == 0)
	if issueReason == "" && !persistent && !(old.Outcome == 0 && cur.Outcome > 0) && retrans == 0 && extra.SocketErrors == 0 && extra.SendErrors == 0 && extra.RecvErrors == 0 && extra.RTOFires == 0 && extra.Probe0Calls == 0 && extra.ActiveResetCalls == 0 && extra.ReceivedResets == 0 {
		return cur
	}
	entity := networkEntity(cur)
	sample := networkSample(id(), cur, mono, now, tracer.retransmitOffset)
	if issueReason != "" {
		issue := sample
		issue.Reason, issue.Phase = issueReason, "updated"
		firstIssue := cur.EvidenceMask&connectionIssueActive == 0
		if firstIssue {
			issue.Phase = "started"
		}
		cur.EvidenceMask |= connectionIssueActive
		if issueClosed {
			issue.Phase = "closed"
			cur.EvidenceMask = (cur.EvidenceMask &^ connectionIssueActive) | connectionIssueClosed
		}
		issueEntity := entity
		if firstIssue && k8sNetInfo != nil && cur.Info.Pid != 0 {
			// Cached PID ownership only: a later Pod reusing the local IP must
			// not become the owner of an old socket. This performs no I/O.
			if pod, ok := k8sNetInfo.QueryPodInfo(int(cur.Info.Pid), "", int(cur.Info.Sport), transportTCP); ok && pod != nil {
				issueEntity.K8sPodName, issueEntity.K8sNamespace, issueEntity.K8sWorkloadName = pod.PodName, pod.NS, pod.WorkloadName
			}
		}
		m.Observe(networkdiag.Observation{Entity: issueEntity, Type: networkdiag.ConnectionIssue, Level: "warn", Count: 1, Sample: issue, Partial: cur.LifecycleIncomplete || cur.Faults.Flags&8 == 0})
	}
	observe := func(typ, level string, count uint64) {
		// The per-connection issue carries these samples. Preserve its aggregate
		// counter without emitting a second, rotating sample log for the same stall.
		if typ == "tcp_ack_stall" {
			m.Count(typ, count)
			return
		}
		m.Observe(networkdiag.Observation{Entity: entity, Type: typ, Level: level, Count: count, Sample: sample, Partial: cur.LifecycleIncomplete || cur.Faults.Flags&8 == 0})
	}
	if old.Outcome == 0 {
		switch cur.Outcome {
		case 1:
			m.ConfirmSuccess(entity, now, !cur.LifecycleIncomplete && cur.Faults.Flags&8 != 0)
			if sample.ConnectMS >= 3000 {
				observe("connect_slow", "info", 1)
			}
		case 2:
			sample.Errno = cur.Faults.SocketError
			observe("connect_"+errnoClass(sample.Errno), "warn", 1)
		case 3:
			sample.Detail = "application closed before establishment; no final network error observed"
			observe("connect_canceled", "info", 1)
		case 4:
			sample.Detail = "closed before observed establishment; final errno unavailable"
			observe("connect_unknown", "info", 1)
		}
	}
	for i, n := range extra.Errors {
		sample.Errno = 0
		if ioErrorClass(cur.Faults.LastError) == errorClasses[i] {
			sample.Errno = cur.Faults.LastError
		}
		observe("io_"+errorClasses[i], "warn", n)
	}
	if extra.SocketErrors > 0 && cur.Outcome != 2 {
		sample.Errno = cur.Faults.SocketError
		sample.Detail = "kernel socket error observed; independent of application I/O return"
		observe("tcp_socket_error", "warn", extra.SocketErrors)
	}
	sample.Errno, sample.Detail = 0, ""
	observe("tcp_retransmit", "info", retrans)
	observe("tcp_rto", "info", extra.RTOFires)
	observe("tcp_zero_window_probe", "info", extra.Probe0Calls)
	observe("tcp_received_reset", "info", extra.ReceivedResets)
	observe("tcp_active_reset", "info", extra.ActiveResetCalls)
	// Persistent clues are emitted at most once per connection per minute.
	once := func(bit uint16, condition bool, typ, detail string) {
		if condition && cur.EvidenceMask&bit == 0 {
			cur.EvidenceMask |= bit
			sample.Detail = detail
			observe(typ, "info", 1)
		}
	}
	if pending {
		once(1, true, "connect_pending", "connection pending; not a completed failure")
	}
	if closeWait {
		once(2, true, "tcp_close_wait", "peer half-closed; local application has not closed")
	}
	if elevated {
		once(4, true, "tcp_srtt_elevated", "sampled kernel SRTT; not application latency or a wire loss rate")
	}
	if fresh && cur.Faults.Flags&1 != 0 {
		if stall {
			once(8, true, "tcp_ack_stall", "outstanding data; no ACK advancement in the observed snapshots")
		}
		if backlog {
			once(16, true, "tcp_receive_backlog", "unread receive data snapshot; inspect local consumer")
		}
	}
	return cur
}
