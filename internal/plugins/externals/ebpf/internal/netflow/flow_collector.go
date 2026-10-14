//go:build linux

package netflow

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"
	"unsafe"

	dkct "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/conntrack"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/cilium/ebpf"
	"golang.org/x/sys/unix"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
)

func primeUDPSKBLayout(runtime *bpfutil.Runtime) error {
	layout, err := runtime.LookupMap("bpfmap_skb_layout")
	if err != nil {
		return err
	}
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero})
	if err != nil {
		return err
	}
	defer server.Close()
	peer := server.LocalAddr().(*net.UDPAddr)
	peer.IP = net.IPv4(127, 0, 0, 1)
	client, err := net.DialUDP("udp4", nil, peer)
	if err != nil {
		return err
	}
	defer client.Close()
	key := uint32(0)
	var offset uint64
	var data [32]byte
	for i := 0; i < 1792; i++ {
		if _, err = client.Write(data[:]); err != nil {
			return err
		}
		_ = server.SetReadDeadline(time.Now().Add(time.Second))
		if _, _, err = server.ReadFromUDP(data[:]); err != nil {
			return err
		}
		if err = layout.Lookup(&key, &offset); err != nil {
			return err
		}
		if offset != 0 {
			l.Infof("validated UDP skb offsets: head=%d transport=%d network=%d", offset&0xffff, (offset>>16)&0xffff, (offset>>32)&0xffff)
			return nil
		}
	}
	return fmt.Errorf("could not validate skb address layout; UDP collection cannot start reliably")
}
func monotonicNS() uint64 {
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts); err != nil {
		return 0
	}
	return uint64(ts.Sec)*uint64(time.Second) + uint64(ts.Nsec)
}
func (tracer *NetFlowTracer) flowInfo(key flowKey, raw flowSnapshot) ConnectionInfo {
	info := ReadConnInfo(&key.Conn, raw.Stats.nat_daddr, uint32(raw.Stats.nat_dport))
	if raw.Stats.cmd[0] != 0 {
		info.ProcessName = strings.TrimRight(string(raw.Stats.cmd[:]), "\x00")
	}
	fillConntrackNATFallback(&info, dkct.ObservationWindow{Birth: key.Birth, At: raw.Stats.timestamp})
	if tracer.catalog != nil {
		if p, ok := tracer.processLookup.LookupBorn(int(info.Pid), key.Birth); ok {
			info.ProcessName = p.Name()
			info.ServiceName = p.ServiceName()
		} else {
			tracer.catalog.ResolveLater(int(info.Pid))
		}
	}
	return info
}

type flowStore interface {
	scan(func(flowKey, flowSnapshot) error) (uint32, error)
	remove(flowKey) error
	capacity() uint32
}
type kernelFlowStore struct {
	mp, faults *ebpf.Map
	deferred   *uint64
	identity   func(flowKey)
	batch      *kernelFlowBatch
}

func (s kernelFlowStore) capacity() uint32 { return s.mp.MaxEntries() }
func (s kernelFlowStore) remove(key flowKey) error {
	// The ledger already owns final evidence. Delete its dependent payload first;
	// a failed delete leaves the parent available for retry instead of an orphan.
	if s.faults != nil && ConnProtocolIsTCP(key.Conn.meta) {
		fk := faultKey{Socket: key.Socket, Birth: key.Birth}
		if err := s.faults.Delete(&fk); err != nil && !errors.Is(err, ebpf.ErrKeyNotExist) {
			return err
		}
	}
	return s.mp.Delete(unsafe.Pointer(&key))
}
func (s kernelFlowStore) scan(visit func(flowKey, flowSnapshot) error) (uint32, error) {
	if s.mp.KeySize() != uint32(unsafe.Sizeof(flowKey{})) || s.mp.ValueSize() != uint32(unsafe.Sizeof(kernelFlowSnapshot{})) {
		return 0, fmt.Errorf("unexpected kernel flow layout key=%d value=%d", s.mp.KeySize(), s.mp.ValueSize())
	}
	if s.faults != nil && (s.faults.KeySize() != uint32(unsafe.Sizeof(faultKey{})) || s.faults.ValueSize() != uint32(unsafe.Sizeof(flowFaults{}))) {
		return 0, errors.New("unexpected kernel flow fault layout")
	}
	if s.batch != nil && !s.batch.disabled {
		count, err := s.scanBatches(visit)
		if !flowBatchFallback(err) {
			return count, err
		}
		s.batch.disabled = true
		l.Debugf("netflow batch scan unavailable; using iterator: %v", err)
		// A partially visited scan must fail transactionally. The next recovery uses
		// the iterator; only an unsupported first call can safely fall back in-place.
		if count != 0 {
			return count, err
		}
	}
	return s.scanIterator(visit)
}

func (s kernelFlowStore) scanIterator(visit func(flowKey, flowSnapshot) error) (uint32, error) {
	if s.batch == nil {
		s.batch = &kernelFlowBatch{disabled: true}
	}
	b := s.batch
	b.cursor = flowKey{}
	var count, attempts uint32
	for first := true; ; first = false {
		var previous unsafe.Pointer
		if !first {
			previous = unsafe.Pointer(&b.cursor)
		}
		if err := readKernelMap(s.mp, b, unix.BPF_MAP_GET_NEXT_KEY, previous, unsafe.Pointer(&b.cursor)); err != nil {
			if errors.Is(err, ebpf.ErrKeyNotExist) {
				return count, nil
			}
			return count, err
		}
		attempts++
		if attempts > 4*s.capacity() {
			return count, errors.New("flow iterator traversal exceeded its scan budget")
		}
		if err := lookupKernelFlow(s.mp, b, unsafe.Pointer(&b.cursor), unsafe.Pointer(&b.rowRaw)); err != nil {
			if errors.Is(err, ebpf.ErrKeyNotExist) {
				continue
			}
			return count, err
		}
		count++
		if err := s.visitSnapshot(b.cursor, b.rowRaw, visit); err != nil {
			return count, err
		}
	}
}

func (s kernelFlowStore) visitSnapshot(key flowKey, raw flowSnapshot, visit func(flowKey, flowSnapshot) error) error {
	if s.identity != nil {
		s.identity(key)
	}
	b := s.batch
	b.rowKey, b.rowRaw, b.rowAfter = key, raw, flowSnapshot{}
	stable := false
	for attempt := 0; attempt < 8; attempt++ {
		if b.rowRaw.Writers == 0 {
			b.rowRaw.Faults = flowFaults{}
			if s.faults != nil && ConnProtocolIsTCP(key.Conn.meta) {
				b.faultKey = faultKey{Socket: key.Socket, Birth: key.Birth}
				if err := lookupKernelFlow(s.faults, b, unsafe.Pointer(&b.faultKey), unsafe.Pointer(&b.rowRaw.Faults)); err == nil {
					b.rowRaw.Faults.Flags |= 8
				} else if !errors.Is(err, ebpf.ErrKeyNotExist) {
					return err
				}
			}
			if err := lookupKernelFlow(s.mp, b, unsafe.Pointer(&b.rowKey), unsafe.Pointer(&b.rowAfter)); err != nil {
				if errors.Is(err, ebpf.ErrKeyNotExist) {
					break
				}
				return err
			}
			if b.rowAfter.Writers == 0 && b.rowAfter.Version == b.rowRaw.Version {
				stable = true
				break
			}
			b.rowRaw = b.rowAfter
		} else {
			if err := lookupKernelFlow(s.mp, b, unsafe.Pointer(&b.rowKey), unsafe.Pointer(&b.rowRaw)); err != nil {
				if errors.Is(err, ebpf.ErrKeyNotExist) {
					break
				}
				return err
			}
		}
	}
	if !stable {
		if s.deferred != nil {
			*s.deferred++
		}
		exporter.IncBPFMapObserveError(componentID, "bpfmap_flows", "busy_snapshot")
		return nil
	}
	return visit(key, b.rowRaw)
}

func (tracer *NetFlowTracer) recoverFlows(core *flowCore, flows *ebpf.Map) (resultErr error) {
	defer func() {
		if resultErr != nil {
			tracer.scanErrors++
		}
	}()
	tracer.lifecycle.beginDrain()
	faults, _ := tracer.runtime.LookupMap("bpfmap_flow_faults")
	if tracer.flowBatch == nil {
		tracer.flowBatch = &kernelFlowBatch{}
	}
	return tracer.recoverFromStore(core, kernelFlowStore{mp: flows, faults: faults, deferred: &tracer.scanDeferred, batch: tracer.flowBatch, identity: tracer.lifecycle.trackIdentity})
}

type flowObservation struct {
	Key   flowKey
	Raw   flowSnapshot
	Info  ConnectionInfo
	Final bool
}

// Stage only changed records. Reusable binary sets and a dense slice replace
// full copies of both ledgers; a failed traversal never advances watermarks.
func (tracer *NetFlowTracer) recoverFromStore(core *flowCore, flows flowStore) error {
	if core.scanSeen == nil {
		core.scanSeen = make(map[flowKey]bool)
		core.scanNewFlows = make(map[flowKey]struct{})
		core.scanNewFrames = make(map[frameKey]struct{})
		core.scanRemovedFrames = make(map[frameKey]struct{})
	}
	clear(core.scanSeen)
	clear(core.scanNewFlows)
	clear(core.scanNewFrames)
	clear(core.scanRemovedFrames)
	core.scanRows = core.scanRows[:0]
	core.diagnosticDirty = core.diagnosticDirty[:0]
	core.diagnosticRetired = core.diagnosticRetired[:0]
	defer func() { clear(core.scanRows); core.scanRows = core.scanRows[:0] }()
	var retire []flowKey
	tracer.processLookup.Reset(tracer.catalog, time.Now())
	now := monotonicNS()
	stage := func(key flowKey, raw flowSnapshot) error {
		raw = tracer.lifecycle.merge(key, raw)
		if _, ok := core.scanSeen[key]; ok {
			return nil
		}
		// Bound the scratch identity set even if a rotating map traversal
		// observes more distinct records than its instantaneous capacity.
		if len(core.scanSeen) >= max(core.maxFlows, int(flows.capacity())) {
			return errors.New("netflow scan-state budget full")
		}
		core.scanSeen[key] = false
		final := raw.Lifecycle&2 != 0 || (now != 0 && udpWindowFinal(key, now))
		info := tracer.flowInfo(key, raw)
		SrcIPPortRecorder.InsertAndUpdate(info.Saddr)
		if !IPPortFilterIn(&info) {
			if final {
				retire = append(retire, key)
			}
			return nil
		}
		previous, exists := core.state.Flows[key]
		if exists && ConnProtocolIsTCP(info.Meta) && info.NATDport == 0 && previous.Info.NATDport != 0 {
			info.NATDaddr, info.NATDport = previous.Info.NATDaddr, previous.Info.NATDport
		}
		if !exists {
			if len(core.state.Flows)+len(core.scanNewFlows) >= core.maxFlows {
				return errors.New("netflow connection-state budget full")
			}
			core.scanNewFlows[key] = struct{}{}
		}
		direction := raw.Stats.direction
		if previous.Last.Stats.Direction == ConnDirectionIncoming || previous.Last.Stats.Direction == ConnDirectionOutgoing {
			direction = previous.Last.Stats.Direction
		}
		frame, _ := frameID(info, legacyFlowDirection(direction, info))
		if replaceableFrame(&core.state, key, info, legacyFlowDirection(direction, info)) {
			oldKey, _ := frameID(previous.Info, legacyFlowDirection(previous.Last.Stats.Direction, previous.Info))
			core.scanRemovedFrames[oldKey] = struct{}{}
		}
		if _, present := core.state.Frames[frame]; !present {
			if _, pending := core.scanNewFrames[frame]; !pending {
				if len(core.state.Frames)+len(core.scanNewFrames)-len(core.scanRemovedFrames) >= core.maxFlows {
					return errors.New("netflow projection budget full")
				}
				core.scanNewFrames[frame] = struct{}{}
			}
		}
		if !flowObservationUnchanged(previous, raw, info, final, core.state.Period) {
			core.scanRows = append(core.scanRows, flowObservation{key, raw, info, final})
		}
		if final {
			retire = append(retire, key)
		}
		return nil
	}
	entries, err := flows.scan(func(key flowKey, raw flowSnapshot) error {
		if _, seen := core.scanSeen[key]; seen {
			return nil
		}
		if len(core.scanSeen) >= max(core.maxFlows, int(flows.capacity())) {
			return errors.New("netflow scan-state budget full")
		}
		if tracer.lifecycle.deferSnapshot(key, raw) {
			core.scanSeen[key] = false
			return nil
		}
		return stage(key, raw)
	})
	if err == nil {
		err = tracer.lifecycle.finishDrain(func(key flowKey, raw flowSnapshot) error { delete(core.scanSeen, key); return stage(key, raw) })
	}
	tracer.lifecycle.releaseSnapshots()
	if err == nil {
		err = core.stageRetiredNAT(func(info *ConnectionInfo, birth, at uint64) {
			fillConntrackNATFallback(info, dkct.ObservationWindow{Birth: birth, At: at})
		})
	}
	exporter.ObserveBPFMap(componentID, "bpfmap_flows", entries, flows.capacity())
	updateDiagnosticMap("flows", entries, flows.capacity())
	if err != nil {
		publishOutputDiagnostics(core.state)
		publishDiagnosticError(err)
		exporter.IncBPFMapObserveError(componentID, "bpfmap_flows", "iterate")
		return err
	}
	// All fallible traversal/admission work precedes this single-owner commit.
	// Final records are removed from the kernel only after the commit succeeds.
	for _, row := range core.scanRows {
		previous := core.state.Flows[row.Key]
		if err := core.observeWithLimits(&core.state, row.Key, row.Raw, row.Info, row.Final, false); err != nil {
			return err
		}
		ledger := core.state.Flows[row.Key]
		if tracer.lifecycle != nil && row.Key.Birth <= tracer.lifecycle.lossAt {
			ledger.LifecycleIncomplete = true
		}
		if tracer.diagnostics != nil {
			ledger = tracer.observeNetworkFlowID(func() string { return flowID(row.Key) }, previous, ledger)
		}
		core.state.Flows[row.Key] = ledger
		core.scanSeen[row.Key] = true
		core.diagnosticDirty = append(core.diagnosticDirty, row.Key)
	}
	for key, changed := range core.scanSeen {
		if changed {
			continue
		}
		if previous, exists := core.state.Flows[key]; exists {
			ledger := previous
			if tracer.lifecycle != nil && key.Birth <= tracer.lifecycle.lossAt {
				ledger.LifecycleIncomplete = true
			}
			if tracer.diagnostics != nil {
				ledger = tracer.observeNetworkFlowID(func() string { return flowID(key) }, previous, ledger)
			}
			if ledger != previous {
				core.state.Flows[key] = ledger
				core.diagnosticDirty = append(core.diagnosticDirty, key)
			}
		}
	}

	for key, ledger := range core.state.Flows {
		if _, seen := core.scanSeen[key]; !seen && ledger.Final {
			foldFinalContribution(&core.state, ledger)
			delete(core.state.Flows, key)
			core.diagnosticRetired = append(core.diagnosticRetired, key)
		}
	}
	if !core.diagnosticsInitialized {
		publishDiagnostics(core.state, nil)
		core.diagnosticsInitialized = true
	} else {
		publishDiagnosticChanges(core.state, core.diagnosticDirty, core.diagnosticRetired, nil)
	}
	for _, key := range retire {
		if err := flows.remove(key); err != nil && !os.IsNotExist(err) && !errors.Is(err, ebpf.ErrKeyNotExist) {
			exporter.AddBPFMapCleanup(componentID, "bpfmap_flows", "error", 1)
		} else {
			exporter.AddBPFMapCleanup(componentID, "bpfmap_flows", "ok", 1)
			tracer.lifecycle.retire(key)
		}
	}
	exporter.ObserveCacheEntries(componentID, "connection_state", len(core.state.Flows))
	exporter.ObserveCacheEntries(componentID, "output_queue", len(core.state.Outbox))
	return nil
}

func flowObservationUnchanged(previous flowLedger, raw flowSnapshot, info ConnectionInfo, final bool, period uint64) bool {
	if previous.Birth == 0 || previous.Period != period || previous.Info != info || previous.Final != final {
		return false
	}
	current := cumulativeSnapshot(raw)
	current.TotalEstablished, current.TotalClosed = previous.Last.TotalEstablished, previous.Last.TotalClosed
	return current == previous.Last && previous.Diagnostics == raw.Diagnostics && previous.Faults == raw.Faults &&
		previous.AppClose == raw.AppClose && previous.Destroy == raw.Destroy && previous.LastActor == raw.LastActor &&
		previous.LastError == raw.LastError && previous.SendErrors == raw.SendErrors && previous.RecvErrors == raw.RecvErrors
}

func (tracer *NetFlowTracer) prepareOutput(core *flowCore, tags map[string]string) error {
	if len(core.state.Frames) == 0 {
		return nil
	}
	refreshFrameMaxima(&core.state)
	next := core.state
	agg := FlowAgg{}
	for _, frame := range next.Frames {
		stats := frame.Stats
		stats.Extra = &frame.Extra
		if frame.Samples > 0 {
			stats.TCPStats.Rtt = uint32(frame.RTT / frame.Samples)
			stats.TCPStats.RttVar = uint32(frame.RTTVar / frame.Samples)
		}
		tracer.schedulePathCandidate(frame.Info, stats)
		if err := agg.appendWithRTT(frame.Info, stats, frame.Samples, frame.RTT, frame.RTTVar); err != nil {
			return err
		}
	}
	oldOutboxLen := len(core.state.Outbox)
	err := exporter.EncodePointStream(inputName, point.Network,
		func(emit func(*point.Point) error) error { return agg.ForEachPoint(tags, k8sNetInfo, emit) },
		func(batch exporter.EncodedPoints) error { core.enqueue(&next, batch.Payload, batch.Points); return nil })
	if err != nil {
		clear(next.Outbox[oldOutboxLen:])
		return err
	}
	next.Frames = map[frameKey]flowFrame{}
	next.Period++
	next.NextFrameID = 1
	// Even rejected batches advance the period: explicit drops are not replayed.
	droppedBatches := next.Dropped.QueueFullBatches - core.state.Dropped.QueueFullBatches
	droppedPoints := next.Dropped.QueueFullPoints - core.state.Dropped.QueueFullPoints
	core.state = next
	var queueErr error
	if droppedBatches > 0 {
		queueErr = fmt.Errorf("netflow output queue full: discarded %d batches (%d points), pending %d bytes / %d batches", droppedBatches, droppedPoints, next.OutboxBytes, len(next.Outbox))
		l.Warnf("%v", queueErr)
		exporter.AddBPFEventDrop(componentID, "output_queue", "full", droppedPoints)
	}
	publishDiagnostics(next, queueErr)
	return nil
}
func (tracer *NetFlowTracer) collectFlows(ctx context.Context, core *flowCore, flows, sockets, failures *ebpf.Map, interval time.Duration, tags map[string]string) {
	defer close(tracer.done)
	defer tracer.lifecycle.Close()
	recovery := time.NewTicker(time.Second)
	defer recovery.Stop()
	reporting := time.NewTicker(interval)
	defer reporting.Stop()
	work := make(chan encodedOutput)
	workerDone := make(chan struct{})
	defer func() { tracer.cancel(); <-workerDone }()
	delivered := make(chan outputDelivery, 1)
	go func() {
		defer close(workerDone)
		for {
			select {
			case <-ctx.Done():
				return
			case batch := <-work:
				backoff := time.Second
				result := outputDelivery{ID: batch.ID}
				for {
					err := exporter.PostEncoded(ctx, inputName, point.Network, batch.Payload, batch.Points)
					if err == nil {
						break
					}
					if errors.Is(err, exporter.ErrBadPayload) {
						result.Rejected = true
						exporter.AddBPFEventDrop(componentID, "output_queue", "bad_payload", uint64(batch.Points))
						l.Warnf("discard rejected netflow batch: %v", err)
						break
					}
					exporter.IncBPFMapObserveError(componentID, "output_queue", "send_retry")
					select {
					case <-ctx.Done():
						return
					case <-time.After(backoff):
					}
					backoff = min(backoff*2, 30*time.Second)
				}
				// There is at most one in-flight batch and one buffered ack. Keep a
				// confirmed success even if cancellation races with the response.
				delivered <- result
			}
		}
	}()
	inFlight := uint64(0)
	lastScan := time.Time{}
	failureCounts := [6]uint64{}
	previousMisses := map[string]uint64{}
	cork, _ := tracer.runtime.LookupMap("bpfmap_udp_cork")
	faultMap, _ := tracer.runtime.LookupMap("bpfmap_flow_faults")
	auxiliary := map[string]*ebpf.Map{"sockets": sockets, "udp_cork": cork, "flow_faults": faultMap}
	for {
		var send chan encodedOutput
		var head encodedOutput
		if inFlight == 0 && len(core.state.Outbox) > 0 {
			send = work
			head = core.state.Outbox[0]
		}
		select {
		case <-ctx.Done():
			if err := tracer.quiesce(); err != nil {
				l.Warnf("stop netflow probes: %v", err)
			}
			<-workerDone
			tracer.lifecycle.Stop()
			select {
			case result := <-delivered:
				core.completeOutput(result)
			default:
			}
			var finalErr error
			if err := tracer.recoverFlows(core, flows); err != nil {
				finalErr = errors.Join(finalErr, err)
				l.Warnf("final netflow recovery: %v", err)
			}
			if err := tracer.prepareOutput(core, tags); err != nil {
				finalErr = errors.Join(finalErr, err)
				l.Warnf("final netflow output: %v", err)
			}
			flushCtx, cancelFlush := context.WithTimeout(context.Background(), 5*time.Second)
			flushErr := drainOutput(flushCtx, core, func(ctx context.Context, batch encodedOutput) error {
				return exporter.PostEncoded(ctx, inputName, point.Network, batch.Payload, batch.Points)
			})
			cancelFlush()
			flushErr = errors.Join(finalErr, flushErr)
			points, frames := core.discardPending()
			if points != 0 || frames != 0 {
				flushErr = fmt.Errorf("netflow shutdown discarded %d pending points and %d unencoded frames: %v", points, frames, flushErr)
				l.Warnf("%v", flushErr)
				exporter.AddBPFEventDrop(componentID, "output_queue", "shutdown", uint64(points))
				exporter.AddBPFEventDrop(componentID, "output_frames", "shutdown", uint64(frames))
			}
			publishDiagnostics(core.state, flushErr)
			observeFlowFailures(failures, &failureCounts, previousMisses)
			tracer.observeNetworkEvidence(core.state)
			return
		case send <- head:
			inFlight = head.ID
		case result := <-delivered:
			if core.completeOutput(result) {
				inFlight = 0
				publishOutputDiagnostics(core.state)
			}
		case <-tracer.wakeup:
			// Coalesce bursts; the periodic scan guarantees bounded recovery delay.
			if time.Since(lastScan) < time.Second {
				continue
			}
			lastScan = time.Now()
			if err := tracer.recoverFlows(core, flows); err != nil {
				l.Warnf("netflow recovery: %v", err)
				exporter.IncBPFMapObserveError(componentID, "bpfmap_flows", "handoff")
			}
		case <-recovery.C:
			lastScan = time.Now()
			if err := tracer.recoverFlows(core, flows); err != nil {
				l.Warnf("netflow recovery: %v", err)
				exporter.IncBPFMapObserveError(componentID, "bpfmap_flows", "handoff")
			}
			observeFlowFailures(failures, &failureCounts, previousMisses)
			tracer.observeNetworkEvidence(core.state)
			tracer.observeAuxiliaryMapUsage(auxiliary)
		case <-reporting.C:
			start := time.Now()
			if err := tracer.recoverFlows(core, flows); err != nil {
				l.Warnf("netflow reporting recovery: %v", err)
			}
			if err := tracer.prepareOutput(core, tags); err != nil {
				l.Warnf("netflow output: %v", err)
				exporter.ObserveAggFlush(componentID, len(core.state.Frames), time.Since(start), "error")
			} else {
				exporter.ObserveAggFlush(componentID, len(core.state.Frames), time.Since(start), "ok")
			}
		}
	}
}

// The worker has stopped before this runs, so only this owner can acknowledge.
// Stop on a temporary failure; discard permanent rejections so later batches
// still get their bounded shutdown attempt.
func drainOutput(ctx context.Context, core *flowCore, post func(context.Context, encodedOutput) error) error {
	var rejectedErr error
	for len(core.state.Outbox) > 0 {
		if err := ctx.Err(); err != nil {
			return errors.Join(rejectedErr, err)
		}
		batch := core.state.Outbox[0]
		if err := post(ctx, batch); err != nil {
			if !errors.Is(err, exporter.ErrBadPayload) {
				return errors.Join(rejectedErr, err)
			}
			core.completeOutput(outputDelivery{ID: batch.ID, Rejected: true})
			exporter.AddBPFEventDrop(componentID, "output_queue", "bad_payload", uint64(batch.Points))
			rejectedErr = errors.Join(rejectedErr, err)
			continue
		}
		core.acknowledge(batch.ID)
	}
	return rejectedErr
}

func observeFlowFailures(mp *ebpf.Map, previous *[6]uint64, previousMisses map[string]uint64) {
	if mp == nil {
		return
	}
	counts := map[string]uint64{}
	for idx, name := range []string{"flow_admission", "socket_admission", "io_correlation", "notification", "udp_tuple", "diagnostic_admission"} {
		key := uint32(idx)
		var current uint64
		if err := mp.Lookup(&key, &current); err != nil {
			exporter.IncBPFMapObserveError(componentID, mapNetflowUpdateFail, "lookup")
			continue
		}
		exporter.AddBPFEventDrop(componentID, "kernel", name, counterDelta(current, previous[idx]))
		previous[idx] = maxCounter(current, previous[idx])
		counts[name] = current
		exporter.ObserveCacheEntries(componentID, "update_fail_"+name, int(min(current, uint64(^uint(0)>>1))))
	}
	misses, available := bpfutil.KprobeMisses(netflowProbePrefix())
	for name, count := range misses {
		exporter.AddBPFEventDrop(componentID, "probe", name, counterDelta(count, previousMisses[name]))
		previousMisses[name] = maxCounter(count, previousMisses[name])
	}
	updateDiagnosticFailures(counts, misses, available)
}

func (tracer *NetFlowTracer) observeAuxiliaryMapUsage(maps map[string]*ebpf.Map) {
	now := time.Now()
	if !tracer.mapUsageAt.IsZero() && now.Sub(tracer.mapUsageAt) < 30*time.Second {
		return
	}
	tracer.mapUsageAt = now
	if tracer.mapCounters == nil {
		tracer.mapCounters = make(map[string]*bpfutil.MapEntryCounter)
	}
	for name, mp := range maps {
		if mp == nil {
			continue
		}
		counter := tracer.mapCounters[name]
		if counter == nil {
			counter = &bpfutil.MapEntryCounter{}
			tracer.mapCounters[name] = counter
		}
		count, err := counter.Count(mp)
		if err != nil {
			exporter.IncBPFMapObserveError(componentID, "bpfmap_"+name, "count_keys")
			continue
		}
		exporter.ObserveBPFMap(componentID, "bpfmap_"+name, count, mp.MaxEntries())
		updateDiagnosticMap(name, count, mp.MaxEntries())
	}
}
