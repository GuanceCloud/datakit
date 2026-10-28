//go:build linux

package netflow

import (
	"encoding/hex"
	"errors"
	"time"
	"unsafe"
)

const (
	defaultOutputQueueBytes   = 16 << 20
	defaultOutputQueueBatches = 1024
)

// One collector goroutine owns watermarks, pending deltas and encoded output.
// Kernel records are released only after their deltas belong to this bounded
// in-memory state. Notifications never change counters, and restarts start fresh.
type flowCore struct {
	clockMono              uint64
	clockWall              time.Time
	state                  coreState
	maxFlows               int
	maxOutboxBytes         int
	maxOutboxBatches       int
	scanRows               []flowObservation
	scanSeen               map[flowKey]bool
	scanNewFlows           int
	scanFrameDelta         map[frameKey]int64
	diagnosticDirty        []flowKey
	diagnosticRetired      []flowKey
	diagnosticsInitialized bool
}

// Counts of explicitly discarded output, visible through local diagnostics.
type outputDropCounts struct {
	RejectedBatches   uint64 `json:"rejected_batches"`
	RejectedPoints    uint64 `json:"rejected_points"`
	QueueFullBatches  uint64 `json:"queue_full_batches"`
	QueueFullPoints   uint64 `json:"queue_full_points"`
	EncodeErrorPoints uint64 `json:"encode_error_points"`
	ShutdownPoints    uint64 `json:"shutdown_points"`
	ShutdownFrames    uint64 `json:"shutdown_frames"`
}

type flowContribution struct {
	Stats ConnFullStats
	Extra networkSummary
}

type flowLedger struct {
	Contribution        *flowContribution
	LifecycleIncomplete bool
	Diagnostics         flowTCPDiagnostics
	Faults              flowFaults
	Outcome             uint8
	EvidencePeriod      uint64
	EvidenceMask        uint16
	Birth               uint64
	AppClose            uint64
	Destroy             uint64
	LastActor           uint32
	LastError           int32
	SendErrors          uint32
	RecvErrors          uint32
	Last                ConnFullStats
	Info                ConnectionInfo
	Closed              bool
	Final               bool
	Period              uint64
	Frame               uint64
}
type flowFrame struct {
	ID                             uint64
	Info                           ConnectionInfo
	Stats                          ConnFullStats
	RTT                            uint64
	RTTVar                         uint64
	Samples                        uint64
	Extra                          networkSummary
	MaxDirty                       bool
	FinalDurationMax, FinalSRTTMax uint64
}
type encodedOutput struct {
	EnqueuedAt int64
	ID         uint64
	Payload    []byte
	Points     int
}
type coreState struct {
	Period      uint64
	NextID      uint64
	NextFrameID uint64
	Flows       map[flowKey]flowLedger
	Finals      []flowKey // Only these identities can retire; idle live flows need no sweep.
	Frames      map[frameKey]flowFrame
	Outbox      []encodedOutput
	OutboxBytes int
	Dropped     outputDropCounts
}

func flowID(k flowKey) string {
	return hex.EncodeToString(unsafe.Slice((*byte)(unsafe.Pointer(&k)), int(unsafe.Sizeof(k))))
}
func newCoreState() coreState {
	return coreState{Period: 1, NextID: 1, NextFrameID: 1,
		Flows: map[flowKey]flowLedger{}, Frames: map[frameKey]flowFrame{}}
}
func newFlowCore(maxFlows int) *flowCore {
	return &flowCore{state: newCoreState(), maxFlows: maxFlows, clockMono: monotonicNS(), clockWall: time.Now(),
		maxOutboxBytes: defaultOutputQueueBytes, maxOutboxBatches: defaultOutputQueueBatches}
}

// Keep the oldest immutable payloads during an outage. New batches that exceed
// either queue limit are counted and discarded; they must not be replayed later.
func (c *flowCore) enqueue(s *coreState, payload []byte, points int) bool {
	if !c.canEnqueue(s, len(payload)) {
		s.Dropped.QueueFullBatches++
		s.Dropped.QueueFullPoints += uint64(points)
		return false
	}
	s.Outbox = append(s.Outbox, encodedOutput{ID: s.NextID, Payload: payload, Points: points, EnqueuedAt: time.Now().UnixNano()})
	s.NextID++
	s.OutboxBytes += len(payload)
	return true
}
func (c *flowCore) canEnqueue(s *coreState, bytes int) bool {
	return len(s.Outbox) < c.maxOutboxBatches && bytes <= c.maxOutboxBytes-s.OutboxBytes
}

func (c *flowCore) acknowledge(id uint64) bool {
	if len(c.state.Outbox) == 0 || c.state.Outbox[0].ID != id {
		return false
	}
	c.state.OutboxBytes -= len(c.state.Outbox[0].Payload)
	c.state.Outbox[0] = encodedOutput{}
	c.state.Outbox = c.state.Outbox[1:]
	return true
}

type outputDelivery struct {
	ID       uint64
	Rejected bool
}

func (c *flowCore) completeOutput(result outputDelivery) bool {
	if len(c.state.Outbox) == 0 || c.state.Outbox[0].ID != result.ID {
		return false
	}
	if result.Rejected {
		c.state.Dropped.RejectedBatches++
		c.state.Dropped.RejectedPoints += uint64(c.state.Outbox[0].Points)
	}
	return c.acknowledge(result.ID)
}
func (c *flowCore) discardPending() (points, frames int) {
	for _, batch := range c.state.Outbox {
		points += batch.Points
	}
	frames = len(c.state.Frames)
	c.state.Dropped.ShutdownPoints += uint64(points)
	c.state.Dropped.ShutdownFrames += uint64(frames)
	c.state.Outbox = nil
	c.state.OutboxBytes = 0
	c.state.Frames = map[frameKey]flowFrame{}
	return points, frames
}

func counterDelta(cur, previous uint64) uint64 {
	if cur >= previous {
		return cur - previous
	}
	return 0 // same identity: an older observation must not reset a watermark
}
func maxCounter(cur, previous uint64) uint64 {
	if cur > previous {
		return cur
	}
	return previous
}
func packetCounter(cur, previous uint64, tcp bool) uint64 {
	if !tcp {
		return maxCounter(cur, previous)
	}
	const wrap = uint64(1) << 32
	low := previous & (wrap - 1)
	base := previous &^ (wrap - 1)
	if cur < low && low-cur > wrap/2 {
		return base + wrap + cur
	}
	if cur > low && cur-low > wrap/2 && base >= wrap {
		return previous
	} // old pre-wrap sample
	return maxCounter(base+cur, previous)
}
func cumulativeSnapshot(raw flowSnapshot) ConnFullStats {
	return ConnFullStats{Stats: ConnectionStats{
		SentBytes: raw.Stats.sent_bytes, RecvBytes: raw.Stats.recv_bytes,
		SentPackets: raw.Stats.sent_packets, RecvPackets: raw.Stats.recv_packets,
		Timestamp: raw.Stats.timestamp, Direction: raw.Stats.direction, Flags: raw.Stats.flags,
	}, TCPStats: ConnectionTCPStats{
		StateTransitions: raw.TCP.state_transitions, Retransmits: int64(raw.TCP.retransmits),
		Rtt: raw.TCP.rtt, RttVar: raw.TCP.rtt_var, ConnectAttempts: raw.TCP.connect_attempts,
		ConnectFailures: raw.TCP.connect_failures, CloseWait: raw.TCP.close_wait,
		LastAck: raw.TCP.last_ack, TimeWait: raw.TCP.time_wait,
	}}
}
func projectedFlowDirection(raw uint8, info ConnectionInfo) uint8 {
	if raw == ConnDirectionIncoming || raw == ConnDirectionOutgoing {
		return raw
	}
	if ConnProtocolIsTCP(info.Meta) && info.listenerRole {
		return ConnDirectionIncoming
	}
	if !ConnProtocolIsTCP(info.Meta) {
		switch NormalizeDirectionByPorts(DirectionUnknown, info.Sport, info.Dport) {
		case DirectionIncoming:
			return ConnDirectionIncoming
		case DirectionOutgoing:
			return ConnDirectionOutgoing
		}
	}
	return ConnDirectionUnknown
}

type frameKey struct {
	Source, Destination, NAT             [4]uint32
	SourcePort, DestinationPort, NATPort uint32
	PID, NetNS, Meta                     uint32
	Direction                            uint8
}

func frameID(info ConnectionInfo, direction uint8) (frameKey, ConnectionInfo) {
	_, info.Sport, info.Dport = NormalizeDirectionAndPorts(ConnDirection2Str(direction), info.Sport, info.Dport)
	// Enrichment labels do not participate in accounting identity.
	key := frameKey{info.Saddr, info.Daddr, info.NATDaddr, info.Sport, info.Dport, info.NATDport, info.Pid, info.Netns, info.Meta, direction}
	return key, info
}

func (c *flowCore) observe(s *coreState, key flowKey, raw flowSnapshot, info ConnectionInfo, final bool) error {
	return c.observeWithLimits(s, key, raw, info, final, true)
}

func (c *flowCore) observeWithLimits(s *coreState, key flowKey, raw flowSnapshot, info ConnectionInfo, final, checkLimits bool) error {
	id := key
	prev, exists := s.Flows[id]
	if checkLimits && !exists && len(s.Flows) >= c.maxFlows {
		return errors.New("netflow connection-state budget full")
	}
	// A proven DNAT destination belongs to this TCP socket generation. Losing
	// a conntrack lookup later must not erase it or split the reporting bucket.
	// UDP remains observation-scoped because its peer/backend may change.
	if exists {
		retainSocketNAT(&info, prev.Info)
		retainSocketDNS(&info, prev.Info)
	}

	current := cumulativeSnapshot(raw)
	// Counters merge independently, while actor/errno/latency belong to the
	// newest observation. A delayed copy must not rewind local evidence.
	if current.Stats.Timestamp < prev.Last.Stats.Timestamp {
		current.TCPStats.Rtt, current.TCPStats.RttVar = prev.Last.TCPStats.Rtt, prev.Last.TCPStats.RttVar
		raw.LastActor, raw.LastError = prev.LastActor, prev.LastError
	}
	current.Stats.Timestamp = max(current.Stats.Timestamp, prev.Last.Stats.Timestamp)
	tcp := ConnProtocolIsTCP(info.Meta)
	if prev.Last.Stats.Direction == ConnDirectionIncoming || prev.Last.Stats.Direction == ConnDirectionOutgoing {
		current.Stats.Direction = prev.Last.Stats.Direction
	}
	current.Stats.SentBytes = maxCounter(current.Stats.SentBytes, prev.Last.Stats.SentBytes)
	current.Stats.RecvBytes = maxCounter(current.Stats.RecvBytes, prev.Last.Stats.RecvBytes)
	current.Stats.SentPackets = packetCounter(current.Stats.SentPackets, prev.Last.Stats.SentPackets, tcp)
	current.Stats.RecvPackets = packetCounter(current.Stats.RecvPackets, prev.Last.Stats.RecvPackets, tcp)
	current.TCPStats.Retransmits = int64(packetCounter(uint64(raw.TCP.retransmits), uint64(prev.Last.TCPStats.Retransmits), true))
	delta := StatsTCPOp("-", prev.Last, current.Stats, current.TCPStats)
	current.TCPStats.StateTransitions |= prev.Last.TCPStats.StateTransitions
	current.Stats.Flags |= prev.Last.Stats.Flags & connFlagEstablishedEvent
	current.TCPStats.ConnectAttempts = max(current.TCPStats.ConnectAttempts, prev.Last.TCPStats.ConnectAttempts)
	current.TCPStats.ConnectFailures = max(current.TCPStats.ConnectFailures, prev.Last.TCPStats.ConnectFailures)
	current.TCPStats.CloseWait = max(current.TCPStats.CloseWait, prev.Last.TCPStats.CloseWait)
	current.TCPStats.LastAck = max(current.TCPStats.LastAck, prev.Last.TCPStats.LastAck)
	current.TCPStats.TimeWait = max(current.TCPStats.TimeWait, prev.Last.TCPStats.TimeWait)
	delta.TotalEstablished = establishmentDelta(prev.Last, current.Stats, current.TCPStats)
	delta.TotalClosed = 0
	closed := raw.Lifecycle&1 != 0 || final
	if tcp && closed && !prev.Closed {
		delta.TotalClosed = 1
	}
	current.TotalEstablished = prev.Last.TotalEstablished + delta.TotalEstablished
	current.TotalClosed = prev.Last.TotalClosed + delta.TotalClosed
	delta.Stats.Direction = projectedFlowDirection(current.Stats.Direction, info)
	if tcp && exists && projectedFlowDirection(prev.Last.Stats.Direction, prev.Info) != delta.Stats.Direction {
		info.dnsDomain, info.dnsBound = "", false
	}
	if tcp && (delta.Stats.Direction == ConnDirectionIncoming || delta.Stats.Direction == ConnDirectionOutgoing) && dnsRecord != nil && (!info.dnsBound || (info.dnsDomain == "" && prev.Period != s.Period)) {
		at := time.Time{}
		if c.clockMono != 0 && key.Birth != 0 {
			at = c.clockWall.Add(time.Duration(int64(key.Birth) - int64(c.clockMono)))
		}
		info.dnsDomain, info.dnsBound = socketDNSDomain(info, delta.Stats.Direction, at), true
	}

	fID, display := frameID(info, delta.Stats.Direction)
	if _, ok := s.Frames[fID]; checkLimits && !ok && len(s.Frames) >= c.maxFlows && !replaceableFrame(s, key, info, delta.Stats.Direction) {
		return errors.New("netflow projection budget full")
	}
	frame := s.Frames[fID]
	if frame.ID == 0 {
		frame.ID = s.NextFrameID
		s.NextFrameID++
	}
	if display.ProcessName == "" {
		display.ProcessName = frame.Info.ProcessName
	}
	if display.ServiceName == "" {
		display.ServiceName = frame.Info.ServiceName
	}
	// Keep the existing aggregation key. Mixed DNS candidates make this bucket
	// unknown rather than splitting output or assigning one connection's name to all.
	if frame.Samples > 0 && (frame.Info.dnsDomain != display.dnsDomain || frame.Info.dnsBound != display.dnsBound) {
		display.dnsDomain, display.dnsBound = "", true
	}
	frame.Info = display
	contribution := prev.Contribution
	if tcp && contribution == nil {
		contribution = &flowContribution{}
	} else if tcp && prev.Period != s.Period {
		*contribution = flowContribution{}
	}
	transferred := networkSummary{}
	moved := false
	if tcp && exists && prev.Period == s.Period && prev.Frame != frame.ID {
		oldKey, _ := frameID(prev.Info, projectedFlowDirection(prev.Last.Stats.Direction, prev.Info))
		oldFrame, ok := s.Frames[oldKey]
		if ok && oldFrame.ID == prev.Frame {
			oldFrame.Stats = subtractFrameStats(oldFrame.Stats, contribution.Stats)
			oldFrame.RTT -= uint64(prev.Last.TCPStats.Rtt)
			oldFrame.RTTVar -= uint64(prev.Last.TCPStats.RttVar)
			oldFrame.Samples--
			oldFrame.Extra.subtract(contribution.Extra)
			oldFrame.MaxDirty = true
			if oldFrame.Samples == 0 {
				delete(s.Frames, oldKey)
			} else {
				s.Frames[oldKey] = oldFrame
			}
			delta = addFrameStats(contribution.Stats, delta)
			transferred = contribution.Extra
			moved = true
		}
	}
	// One latency sample per connection per reporting period, even when map
	// recovery runs much more frequently than the external reporting interval.
	if prev.Period == s.Period && prev.Frame == frame.ID {
		frame.RTT -= uint64(prev.Last.TCPStats.Rtt)
		frame.RTTVar -= uint64(prev.Last.TCPStats.RttVar)
	} else {
		frame.Samples++
	}
	frame.RTT += uint64(current.TCPStats.Rtt)
	frame.RTTVar += uint64(current.TCPStats.RttVar)
	frame.Stats = addFrameStats(frame.Stats, delta)
	ledger := flowLedger{Contribution: contribution, LifecycleIncomplete: prev.LifecycleIncomplete, Diagnostics: mergeTCPDiagnostics(prev.Diagnostics, raw.Diagnostics), Birth: key.Birth, AppClose: max(raw.AppClose, prev.AppClose), Destroy: max(raw.Destroy, prev.Destroy), LastActor: raw.LastActor, LastError: raw.LastError, SendErrors: max(raw.SendErrors, prev.SendErrors), RecvErrors: max(raw.RecvErrors, prev.RecvErrors), Last: current, Info: info, Closed: prev.Closed || closed, Final: prev.Final || final, Period: s.Period, Frame: frame.ID, Faults: mergeFaults(prev.Faults, raw.Faults), Outcome: prev.Outcome, EvidencePeriod: prev.EvidencePeriod, EvidenceMask: prev.EvidenceMask}
	if ledger.Outcome == 0 {
		ledger.Outcome = connectOutcome(ledger)
	}
	extra := summaryDelta(prev, ledger)
	frame.Extra.add(transferred)
	frame.Extra.add(extra)
	// Contribution already contains the transferred part; append only new deltas.
	if contribution != nil {
		if !moved {
			contribution.Stats = addFrameStats(contribution.Stats, delta)
		} else {
			contribution.Stats = delta
		}
		contribution.Extra.add(extra)
	}

	if ledger.Final && !prev.Final {
		s.Finals = append(s.Finals, id)
	}
	s.Flows[id] = ledger
	s.Frames[fID] = frame
	return nil
}
func udpWindowFinal(key flowKey, now uint64) bool {
	return !ConnProtocolIsTCP(key.Conn.meta) && now > (key.Epoch+1)*uint64(time.Minute)+uint64(2*time.Second)
}

// A final kernel record may disappear before an initially busy NAT read
// succeeds. Refine its retained reporting contribution once before retirement,
// with a fixed lookup budget and the original socket's observation window.
func (c *flowCore) stageRetiredNAT(lookup func(*ConnectionInfo, uint64, uint64)) {
	budget := 1024
	for _, key := range c.state.Finals {
		prev, exists := c.state.Flows[key]
		if _, seen := c.scanSeen[key]; seen || !exists || !prev.Final {
			continue
		}
		c.diagnosticRetired = append(c.diagnosticRetired, key)
		if budget == 0 || prev.Period != c.state.Period || !ConnProtocolIsTCP(prev.Info.Meta) || prev.Info.NATDport != 0 || prev.Info.natConflict {
			continue
		}
		budget--
		info := prev.Info
		lookup(&info, key.Birth, max(prev.Last.Stats.Timestamp, prev.Destroy, prev.AppClose))
		if info.NATDport == 0 {
			continue
		}
		c.scanRows = append(c.scanRows, flowObservation{Key: key, Raw: snapshotOfLedger(prev), Info: info, Final: true})
	}
}

// Count the whole scan before committing. A migration frees its old bucket only
// when every contributor leaves and no arrival refills it. Scratch deltas cover
// changed buckets only; neither the ledger nor reporting frames are copied.
func (c *flowCore) validateProjection() error {
	for i := range c.scanRows {
		row := &c.scanRows[i]
		prev := c.state.Flows[row.Key]
		direction := row.Raw.Stats.direction
		if prev.Last.Stats.Direction == ConnDirectionIncoming || prev.Last.Stats.Direction == ConnDirectionOutgoing {
			direction = prev.Last.Stats.Direction
		}
		nextKey, _ := frameID(row.Info, projectedFlowDirection(direction, row.Info))
		next := c.state.Frames[nextKey]
		if prev.Period == c.state.Period && prev.Frame == next.ID {
			continue
		}
		c.scanFrameDelta[nextKey]++
		if ConnProtocolIsTCP(row.Info.Meta) && prev.Period == c.state.Period && prev.Contribution != nil {
			oldKey, _ := frameID(prev.Info, projectedFlowDirection(prev.Last.Stats.Direction, prev.Info))
			if old, exists := c.state.Frames[oldKey]; exists && old.ID == prev.Frame {
				c.scanFrameDelta[oldKey]--
			}
		}
	}
	frames := len(c.state.Frames)
	for key, delta := range c.scanFrameDelta {
		if frame, exists := c.state.Frames[key]; exists {
			if delta < 0 && uint64(-delta) == frame.Samples {
				frames--
			}
		} else if delta > 0 {
			frames++
		}
	}
	if frames > c.maxFlows {
		return errors.New("netflow projection budget full")
	}
	return nil
}

func snapshotOfLedger(f flowLedger) flowSnapshot {
	s, t := f.Last.Stats, f.Last.TCPStats
	return flowSnapshot{
		Stats:       ConnectionStatsC{sent_bytes: s.SentBytes, recv_bytes: s.RecvBytes, sent_packets: s.SentPackets, recv_packets: s.RecvPackets, timestamp: s.Timestamp, direction: s.Direction, flags: s.Flags},
		TCP:         ConnectionTCPStatsC{state_transitions: t.StateTransitions, retransmits: uint32(t.Retransmits), rtt: t.Rtt, rtt_var: t.RttVar, connect_attempts: t.ConnectAttempts, connect_failures: t.ConnectFailures, close_wait: t.CloseWait, last_ack: t.LastAck, time_wait: t.TimeWait},
		Diagnostics: f.Diagnostics, Faults: f.Faults, Lifecycle: 3, AppClose: f.AppClose, Destroy: f.Destroy, LastActor: f.LastActor, LastError: f.LastError, SendErrors: f.SendErrors, RecvErrors: f.RecvErrors,
	}
}

func replaceableFrame(s *coreState, key flowKey, info ConnectionInfo, direction uint8) bool {
	prev, exists := s.Flows[key]
	if !exists || !ConnProtocolIsTCP(info.Meta) || prev.Period != s.Period || prev.Contribution == nil {
		return false
	}
	oldKey, _ := frameID(prev.Info, projectedFlowDirection(prev.Last.Stats.Direction, prev.Info))
	nextKey, _ := frameID(info, direction)
	old, ok := s.Frames[oldKey]
	return ok && old.ID == prev.Frame && old.Samples == 1 && oldKey != nextKey
}

func addFrameStats(a, b ConnFullStats) ConnFullStats {
	out := StatsTCPOp("+", a, b.Stats, b.TCPStats)
	out.TotalEstablished = a.TotalEstablished + b.TotalEstablished
	out.TotalClosed = a.TotalClosed + b.TotalClosed
	return out
}

func subtractFrameStats(total, part ConnFullStats) ConnFullStats {
	out := StatsTCPOp("-", part, total.Stats, total.TCPStats)
	out.TotalEstablished = max(int64(0), total.TotalEstablished-part.TotalEstablished)
	out.TotalClosed = max(int64(0), total.TotalClosed-part.TotalClosed)
	return out
}

// Finalized contributions no longer have a live ledger; retain their maxima
// separately so migrating another flow cannot leave a stale maximum behind.
func foldFinalContribution(s *coreState, ledger flowLedger) {
	if ledger.Period != s.Period || ledger.Contribution == nil {
		return
	}
	key, _ := frameID(ledger.Info, projectedFlowDirection(ledger.Last.Stats.Direction, ledger.Info))
	frame, ok := s.Frames[key]
	if !ok || frame.ID != ledger.Frame {
		return
	}
	frame.FinalDurationMax = max(frame.FinalDurationMax, ledger.Contribution.Extra.ConnectDurationMaxUS)
	frame.FinalSRTTMax = max(frame.FinalSRTTMax, ledger.Contribution.Extra.SRTTMaxUS)
	s.Frames[key] = frame
}

func refreshFrameMaxima(s *coreState) {
	dirty := false
	for key, frame := range s.Frames {
		if frame.MaxDirty {
			frame.Extra.ConnectDurationMaxUS = frame.FinalDurationMax
			frame.Extra.SRTTMaxUS = frame.FinalSRTTMax
			s.Frames[key] = frame
			dirty = true
		}
	}
	if !dirty {
		return
	}
	for _, ledger := range s.Flows {
		if ledger.Period != s.Period || ledger.Contribution == nil {
			continue
		}
		key, _ := frameID(ledger.Info, projectedFlowDirection(ledger.Last.Stats.Direction, ledger.Info))
		frame := s.Frames[key]
		if !frame.MaxDirty || frame.ID != ledger.Frame {
			continue
		}
		frame.Extra.ConnectDurationMaxUS = max(frame.Extra.ConnectDurationMaxUS, ledger.Contribution.Extra.ConnectDurationMaxUS)
		frame.Extra.SRTTMaxUS = max(frame.Extra.SRTTMaxUS, ledger.Contribution.Extra.SRTTMaxUS)
		s.Frames[key] = frame
	}
	for key, frame := range s.Frames {
		if frame.MaxDirty {
			frame.MaxDirty = false
			s.Frames[key] = frame
		}
	}
}

// Map snapshots can race with hook updates. Never regress event counts or
// timestamps, and select the current state using its own transition timestamp.
func mergeTCPDiagnostics(previous, current flowTCPDiagnostics) flowTCPDiagnostics {
	if current.StateChanged < previous.StateChanged {
		current.State, current.StateChanged = previous.State, previous.StateChanged
	}
	current.Established = max(current.Established, previous.Established)
	current.CloseWaitStart = max(current.CloseWaitStart, previous.CloseWaitStart)
	current.CloseWaitEnd = max(current.CloseWaitEnd, previous.CloseWaitEnd)
	current.LastRTO = max(current.LastRTO, previous.LastRTO)
	current.LastProbe0 = max(current.LastProbe0, previous.LastProbe0)
	current.LastReset = max(current.LastReset, previous.LastReset)
	current.RTOFires = max(current.RTOFires, previous.RTOFires)
	current.Probe0Calls = max(current.Probe0Calls, previous.Probe0Calls)
	current.ActiveResetCalls = max(current.ActiveResetCalls, previous.ActiveResetCalls)
	current.ReceivedResets = max(current.ReceivedResets, previous.ReceivedResets)
	return current
}
