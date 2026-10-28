//go:build linux
// +build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package conntrack

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/cilium/ebpf"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/networkdiag"
	"golang.org/x/sys/unix"
)

const (
	ownerMapName    = "bpfmap_conntrack_owners"
	revisionMapName = "bpfmap_conntrack_revisions"
	capacityGap     = uint64(1) << 63
	scanBudget      = 500 * time.Millisecond
)

type natRecord struct {
	Writers, Version, FirstSeen, LastSeen uint64
	Origin                                originTupleKey
	Kind                                  uint32
	Target                                [4]uint32
	Port, Invalid                         uint16
	SourceNS                              uint32
	Ingress                               [16]byte
	RevisionEpoch                         uint64
	PacketSource                          [4]uint32
	PacketPort, Reserved                  uint16
	Padding                               uint32
}
type natRevision struct{ Epoch, Writers, Version, Members uint64 }
type replyTupleValue struct {
	Owner, Birth, Epoch, Version, Blocked uint64
	Target                                [4]uint32
	Port, Pad                             uint16
	NatNS                                 uint32
}

// ObservationWindow uses the same monotonic clock as BPF. It prevents tuple
// reuse from attributing a previous connection's endpoint to a new socket.
type ObservationWindow struct{ Birth, At uint64 }
type mapLookup interface {
	Lookup(key, value interface{}) error
}
type natMaps struct{ index, owners, revisions mapLookup }

var tupleMapMu sync.RWMutex
var sharedMaps natMaps
var sharedMapGeneration uint64
var debugTupleMap *ebpf.Map

func SetTupleMap(mp *ebpf.Map, sources ...*ebpf.Map) {
	tupleMapMu.Lock()
	defer tupleMapMu.Unlock()
	sharedMapGeneration++
	endpointCache.reset(sharedMapGeneration)
	sharedMaps, debugTupleMap = natMaps{}, mp
	if mp == nil {
		debugMaps = natDebugMaps{}
	}
	if mp != nil && len(sources) == 2 && sources[0] != nil && sources[1] != nil {
		sharedMaps = natMaps{index: mp, owners: sources[0], revisions: sources[1]}
	}
}
func LookupDNATTuple(saddr, daddr [4]uint32, sport, dport, netns, meta uint32, windows ...ObservationWindow) ([4]uint32, uint32, bool) {
	if netns == 0 || sport == 0 || sport > math.MaxUint16 || dport == 0 || dport > math.MaxUint16 {
		return [4]uint32{}, 0, false
	}
	key, valid := makeOriginTupleKey(saddr, daddr, sport, dport, netns, meta)
	if !valid {
		return [4]uint32{}, 0, false
	}
	tupleMapMu.RLock()
	maps, generation := sharedMaps, sharedMapGeneration
	tupleMapMu.RUnlock()
	var window ObservationWindow
	if len(windows) > 0 {
		window = windows[0]
	}
	record, ok := endpointCache.lookup(maps, key, window, generation)
	if !ok {
		return [4]uint32{}, 0, false
	}
	return record.Target, uint32(record.Port), true
}

// SocketTuple is the original socket endpoint proven by a packet NAT lifetime.
type SocketTuple struct {
	Source, Destination                [4]uint32
	SourcePort, DestinationPort, NetNS uint32
	IPv6                               bool
}

// LookupPacketSocketTuple never scans or guesses a namespace. Packet aliases
// share the original membership/revision protocol, including zone ambiguity.
func LookupPacketSocketTuple(saddr, daddr [4]uint32, sport, dport, netns, meta uint32, window ObservationWindow) (SocketTuple, bool) {
	if window.Birth == 0 || window.At < window.Birth || netns == 0 || sport == 0 || sport > math.MaxUint16 || dport == 0 || dport > math.MaxUint16 {
		return SocketTuple{}, false
	}
	key, valid := makeOriginTupleKey(saddr, daddr, sport, dport, netns, meta)
	if !valid {
		return SocketTuple{}, false
	}
	key.Pad = 1
	tupleMapMu.RLock()
	maps, generation := sharedMaps, sharedMapGeneration
	tupleMapMu.RUnlock()
	record, ok := endpointCache.lookup(maps, key, window, generation)
	if !ok || record.Kind != 1 || record.SourceNS == 0 {
		return SocketTuple{}, false
	}
	return SocketTuple{Source: record.Origin.SrcIP, Destination: record.Origin.DstIP, SourcePort: uint32(record.Origin.SrcPort), DestinationPort: uint32(record.Origin.DstPort), NetNS: record.SourceNS, IPv6: record.Origin.Family == unix.AF_INET6}, true
}

// Brief packet writers can overlap a flow scan. Retry only unstable evidence,
// with a fixed syscall bound and no sleeps; missing or ambiguous tuples stop.
func (m natMaps) lookup(key originTupleKey, window ObservationWindow) (natRecord, bool) {
	for attempt := 0; attempt < 3; attempt++ {
		record, ok, retry := m.lookupOnce(key, window)
		if ok || !retry {
			return record, ok
		}
	}
	return natRecord{}, false
}
func (m natMaps) lookupOnce(key originTupleKey, window ObservationWindow) (natRecord, bool, bool) {
	if m.index == nil || m.owners == nil || m.revisions == nil {
		return natRecord{}, false, false
	}
	return m.lookupAvailable(key, window)
}

func (m natMaps) lookupAvailable(key originTupleKey, window ObservationWindow) (natRecord, bool, bool) {
	var before natRevision
	if m.revisions.Lookup(&key, &before) != nil {
		return natRecord{}, false, false
	}
	return m.lookupRevision(key, window, before)
}
func (m natMaps) lookupRevision(key originTupleKey, window ObservationWindow, before natRevision) (natRecord, bool, bool) {
	var after natRevision
	var index replyTupleValue
	if before.Writers != 0 {
		return natRecord{}, false, true
	}
	if before.Members != 1 || before.Epoch == 0 {
		return natRecord{}, false, false
	}
	if m.index.Lookup(&key, &index) != nil || index.Blocked != 0 {
		return natRecord{}, false, false
	}
	if index.Epoch != 0 && (index.Epoch != before.Epoch || index.Version != before.Version) {
		// A writer may have published the next index after our first revision
		// read. This is unstable evidence, not a definitive absent endpoint.
		return natRecord{}, false, true
	}
	record, ok := readEndpointOwner(m.owners, index.Owner)
	if !ok {
		return natRecord{}, false, true
	}
	if record.Invalid != 0 || record.FirstSeen != index.Birth || record.RevisionEpoch != before.Epoch || ownerKey(record) != key || record.Port == 0 || record.Target == [4]uint32{} {
		return natRecord{}, false, false
	}
	if window.Birth != 0 && (record.LastSeen < window.Birth || window.At != 0 && record.FirstSeen > window.At) {
		return natRecord{}, false, false
	}
	if m.revisions.Lookup(&key, &after) != nil || after != before {
		return natRecord{}, false, true
	}
	return record, true, false
}

// Packet freshness advances without a membership revision. Validate the
// immutable endpoint twice while allowing completed freshness-only writes;
// cleanup still uses readStableOwner's complete snapshot validation.
func readEndpointOwner(mp mapLookup, owner uint64) (natRecord, bool) {
	var a, b natRecord
	if owner == 0 || mp.Lookup(&owner, &a) != nil || a.Writers != 0 || a.Version&1 != 0 {
		return natRecord{}, false
	}
	if mp.Lookup(&owner, &b) != nil || b.Writers != 0 || b.Version&1 != 0 || b.Version < a.Version {
		return natRecord{}, false
	}
	if a.Version == b.Version {
		return a, a == b
	}
	// observe_nat never rewrites an owner's identity. Membership changes or
	// invalidation are checked by the surrounding revision reads as well.
	first, second := a, b
	first.Version, second.Version = 0, 0
	first.LastSeen, second.LastSeen = 0, 0
	if first != second {
		return natRecord{}, false
	}
	a.LastSeen = min(a.LastSeen, b.LastSeen)
	return a, true
}

func readStableOwner(mp mapLookup, owner uint64) (natRecord, bool) {
	var a, b natRecord
	if owner == 0 || mp.Lookup(&owner, &a) != nil || a.Writers != 0 {
		return natRecord{}, false
	}
	if mp.Lookup(&owner, &b) != nil || b.Writers != 0 || a != b {
		return natRecord{}, false
	}
	return a, true
}
func ownerKey(record natRecord) originTupleKey {
	key := record.Origin
	if record.Kind == 1 {
		key.SrcIP, key.DstIP = record.PacketSource, record.Target
		key.SrcPort, key.DstPort = record.PacketPort, record.Port
		key.Pad = 1
	} else {
		key.NetNS = record.SourceNS
	}
	return key
}
func DumpTupleMap(limit int) []string {
	tupleMapMu.RLock()
	mp := debugTupleMap
	tupleMapMu.RUnlock()
	if mp == nil || limit <= 0 {
		return nil
	}
	var key originTupleKey
	var value replyTupleValue
	var lines []string
	iter := mp.Iterate()
	for iter.Next(&key, &value) {
		lines = append(lines, fmt.Sprintf("origin=%s:%d->%s:%d netns=%d reply=%s:%d rnetns=%d blocked=%d", formatTupleIP(key.SrcIP), key.SrcPort, formatTupleIP(key.DstIP), key.DstPort, key.NetNS, formatTupleIP(value.Target), value.Port, value.NatNS, value.Blocked))
		if len(lines) >= limit {
			break
		}
	}
	if err := iter.Err(); err != nil {
		lines = append(lines, fmt.Sprintf("iterate_error=%v", err))
	}
	return lines
}
func monotonicNS() uint64 {
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts); err != nil {
		return 0
	}
	return uint64(ts.Sec)*uint64(time.Second) + uint64(ts.Nsec)
}

type ownerSnapshot struct {
	owner  uint64
	record natRecord
}
type keyOwners struct {
	count   uint64
	single  ownerSnapshot
	invalid bool
}
type natObserver struct {
	ipvsLayout                                    *ebpf.Map
	reportedIPVSLayoutInvalid                     bool
	index, owners, revisions, failures, peers, rx *ebpf.Map
	maintenance                                   *bpfutil.CommandRunner
	pruneProgram                                  *bpfutil.CommandRunner
	monitor                                       *networkdiag.Monitor
	topology                                      peerTopology
	ownerCursor                                   uint64
	ownerCursorSet                                bool
	previousFailures                              [3]uint64
	calibrationCursor                             int
	previousConflicts                             uint64
	lastCalibration                               time.Time
}

func StartMapObserver(ctx context.Context, rt *bpfutil.Runtime, interval time.Duration, monitors ...*networkdiag.Monitor) func() {
	if rt == nil {
		return func() {}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	o := &natObserver{}
	var err error
	for name, dst := range map[string]**ebpf.Map{conntrackTupleMapName: &o.index, ownerMapName: &o.owners, revisionMapName: &o.revisions, conntrackUpdateFailMapName: &o.failures, "bpfmap_conntrack_peers": &o.peers, "bpfmap_conntrack_rx": &o.rx} {
		*dst, err = rt.LookupMap(name)
		if err != nil {
			log.Warnf("NAT observer: %v", err)
			return func() {}
		}
	}
	if layout, err := rt.LookupMap("bpfmap_ipvs_skb_layout"); err == nil {
		o.ipvsLayout = layout
	} else {
		log.Debugf("IPVS pointer-layout state unavailable: %v", err)
	}
	tupleMapMu.Lock()
	debugMaps = natDebugMaps{o.peers, o.failures}
	tupleMapMu.Unlock()
	makeRunner := func(name string) *bpfutil.CommandRunner {
		program, err := rt.LookupProgram(name)
		if err != nil {
			log.Warnf("NAT maintenance unavailable: %v", err)
			return nil
		}
		runner, err := bpfutil.NewCommandRunner(program)
		if err != nil {
			log.Warnf("NAT maintenance runner unavailable: %v", err)
			return nil
		}
		return runner
	}
	o.maintenance = makeRunner("socket__nat_maintenance")
	o.pruneProgram = makeRunner("socket__nat_prune")
	if len(monitors) > 0 {
		o.monitor = monitors[0]
	}
	if interval <= 0 || interval > 10*time.Second {
		interval = 10 * time.Second
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		o.observe(ctx)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		topology := time.NewTicker(2 * time.Second)
		defer topology.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				o.observe(ctx)
			case <-topology.C:
				if err := o.topology.refresh(ctx, o.peers); err != nil {
					log.Debugf("NAT topology refresh: %v", err)
				}
			}
		}
	}()
	return func() {
		cancel()
		<-done
		if err := o.maintenance.Close(); err != nil {
			log.Debugf("NAT maintenance close: %v", err)
		}
		if err := o.pruneProgram.Close(); err != nil {
			log.Debugf("NAT prune close: %v", err)
		}
	}
}
func (o *natObserver) report(count uint64, detail string) {
	if o.monitor != nil {
		o.monitor.Observe(networkdiag.Observation{Entity: networkdiag.Entity{Scope: "collector", Service: "conntrack_dnat"}, Type: "capture_unavailable", Level: "info", Count: count, Partial: true, Sample: networkdiag.Sample{AtNS: time.Now().UnixNano(), Stage: "collection", Detail: detail}})
	}
}
func (o *natObserver) retire(item ownerSnapshot) {
	if o.maintenance == nil {
		return
	}
	command := make([]byte, 32)
	binary.LittleEndian.PutUint32(command, 1)
	binary.LittleEndian.PutUint64(command[8:], item.owner)
	binary.LittleEndian.PutUint64(command[16:], item.record.FirstSeen)
	binary.LittleEndian.PutUint64(command[24:], item.record.LastSeen)
	if err := o.maintenance.Run(command); err != nil {
		exporter.IncBPFMapObserveError(componentID, ownerMapName, "retire")
		log.Debugf("NAT retire: %v", err)
	}
}
func (o *natObserver) observe(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	if err := o.topology.refresh(ctx, o.peers); err != nil {
		exporter.IncBPFMapObserveError(componentID, "bpfmap_conntrack_peers", "topology")
		log.Debugf("NAT topology: %v", err)
	}
	if o.ipvsLayout != nil {
		var layout struct{ Offset, Invalid uint32 }
		ready := 0
		if err := o.ipvsLayout.Lookup(uint32(0), &layout); err == nil {
			if layout.Invalid == 0 && layout.Offset < 256 {
				ready = 1
			}
			if layout.Invalid != 0 && !o.reportedIPVSLayoutInvalid {
				o.report(1, "IPVS skb/conntrack pointer proof conflicted; preexisting IPVS translation remains unknown")
				o.reportedIPVSLayoutInvalid = true
			}
		} else if !errors.Is(err, ebpf.ErrKeyNotExist) {
			exporter.IncBPFMapObserveError(componentID, "bpfmap_ipvs_skb_layout", "lookup")
		}
		exporter.ObserveCacheEntries(componentID, "ipvs_skb_layout_ready", ready)
	}
	changed := false
	for key := uint32(0); key < 3; key++ {
		var count uint64
		if err := o.failures.Lookup(&key, &count); err != nil {
			exporter.IncBPFMapObserveError(componentID, conntrackUpdateFailMapName, "lookup")
			continue
		}
		if count > o.previousFailures[key] {
			changed = true
			o.report(count-o.previousFailures[key], "NAT evidence map admission failed; affected tuples remain unknown")
		}
		o.previousFailures[key] = count
		exporter.ObserveCacheEntries(componentID, fmt.Sprintf("evidence_update_fail_%d_total", key), uint64ToInt(count))
	}
	refs, records, complete := o.snapshot(ctx)
	if !complete {
		o.report(1, "NAT ownership scan budget reached; repairs for unsampled tuples are deferred")
	}
	conflicts := uint64(0)
	for _, group := range groupOwners(refs, records) {
		if group.count > 1 || group.invalid || group.single.record.Invalid != 0 {
			conflicts++
		}
	}
	exporter.ObserveCacheEntries(componentID, "conflicting_tuples", uint64ToInt(conflicts))
	if conflicts > o.previousConflicts {
		o.report(conflicts-o.previousConflicts, "NAT tuple has multiple or inconsistent owners; affected endpoints remain unknown until verified membership changes")
	}
	o.previousConflicts = conflicts
	now := monotonicNS()
	retired := 0
	for _, item := range records {
		if retired < 256 && (item.record.Invalid == 2) {
			o.retire(item)
			retired++
		}
	}
	var live map[ctIdentity]bool
	var calibratedNS uint32
	var started uint64
	if changed || time.Since(o.lastCalibration) >= time.Minute {
		live, calibratedNS, started = o.calibrate(ctx, records, refs)
		o.lastCalibration = time.Now()
		if calibratedNS != 0 {
			for _, item := range records {
				if retired >= 256 {
					break
				}
				if item.record.Origin.NetNS == calibratedNS && item.record.LastSeen < started && !live[recordIdentity(item.record)] {
					o.retire(item)
					retired++
				}
			}
		}
	}
	o.repair(refs, records, live, calibratedNS, started)
	o.cleanRX(now)
	if o.monitor != nil {
		o.monitor.Health(nil, map[string]bool{"conntrack_dnat": true})
	}
}
func (o *natObserver) snapshot(ctx context.Context) (map[originTupleKey]natRevision, []ownerSnapshot, bool) {
	deadline := time.Now().Add(scanBudget)
	refs := map[originTupleKey]natRevision{}
	records := []ownerSnapshot{}
	seen := map[uint64]bool{}
	startedWithCursor := o.ownerCursorSet
	complete := false
	for len(seen) < int(o.owners.MaxEntries()) && ctx.Err() == nil && time.Now().Before(deadline) {
		var owner uint64
		var current interface{}
		if o.ownerCursorSet {
			current = &o.ownerCursor
		}
		err := o.owners.NextKey(current, &owner)
		if errors.Is(err, ebpf.ErrKeyNotExist) {
			complete = true
			o.ownerCursorSet = false
			break
		}
		if err != nil {
			exporter.IncBPFMapObserveError(componentID, ownerMapName, "iterate")
			break
		}
		o.ownerCursor, o.ownerCursorSet = owner, true
		if seen[owner] {
			continue
		}
		seen[owner] = true
		var raw natRecord
		if o.owners.Lookup(&owner, &raw) != nil {
			continue
		}
		key := ownerKey(raw)
		if _, ok := refs[key]; !ok {
			var ref natRevision
			if o.revisions.Lookup(&key, &ref) != nil || ref.Writers != 0 {
				continue
			}
			refs[key] = ref
		}
		record, ok := readStableOwner(o.owners, owner)
		if !ok || ownerKey(record) != key {
			continue
		}
		records = append(records, ownerSnapshot{owner, record})
	}
	if complete && !startedWithCursor {
		exporter.ObserveBPFMap(componentID, ownerMapName, uint32(len(seen)), o.owners.MaxEntries())
	}
	exporter.ObserveCacheEntries(componentID, "ownership_scan_samples", len(records))
	return refs, records, complete
}

// A tuple can recover only when its sampled owners equal the kernel's complete
// membership count and its revision is unchanged. Other busy or deferred tuples
// do not stall it. A later mutation invalidates the revision in the projection.
func (o *natObserver) repair(refs map[originTupleKey]natRevision, records []ownerSnapshot, live map[ctIdentity]bool, calibratedNS uint32, started uint64) {
	groups := groupOwners(refs, records)
	repaired := 0
	for key, group := range groups {
		if repaired >= 1024 {
			break
		}
		ref := refs[key]
		if group.invalid || group.count != ref.Members || group.count != 1 || group.single.record.Invalid != 0 {
			continue
		}
		var current natRevision
		if o.revisions.Lookup(&key, &current) != nil || current != ref {
			continue
		}
		var index replyTupleValue
		lookupErr := o.index.Lookup(&key, &index)
		if lookupErr == nil && index.Blocked&capacityGap != 0 {
			found := index.Owner == group.single.owner && index.Target == group.single.record.Target && index.Port == group.single.record.Port
			absent := calibratedNS != 0 && index.NatNS == calibratedNS && index.Birth < started && !live[ctIdentity{Origin: withNamespace(key, index.NatNS), Target: index.Target, Port: index.Port}]
			if !found && !absent {
				continue
			}
		}
		record := group.single.record
		projected := replyTupleValue{Owner: group.single.owner, Birth: record.FirstSeen, Epoch: ref.Epoch, Version: ref.Version, Target: record.Target, Port: record.Port, NatNS: record.Origin.NetNS}
		if lookupErr == nil && index == projected {
			continue
		}
		if ok, err := publishProjection(o.index, o.owners, o.revisions, key, projected); err != nil {
			exporter.IncBPFMapObserveError(componentID, conntrackTupleMapName, "repair")
			continue
		} else if !ok {
			continue
		}
		repaired++
	}
	if calibratedNS != 0 && o.pruneProgram != nil {
		for key, ref := range refs {
			if repaired >= 1024 {
				break
			}
			if ref.Writers != 0 || ref.Members != 0 {
				continue
			}
			var index replyTupleValue
			if o.index.Lookup(&key, &index) != nil || index.NatNS != calibratedNS || index.Birth >= started {
				continue
			}
			if live[ctIdentity{Origin: withNamespace(key, index.NatNS), Target: index.Target, Port: index.Port}] {
				continue
			}
			var command bytes.Buffer
			payload := struct {
				Key            originTupleKey
				Pad            uint32
				Epoch, Version uint64
			}{Key: key, Epoch: ref.Epoch, Version: ref.Version}
			if err := binary.Write(&command, binary.LittleEndian, payload); err != nil {
				continue
			}
			if err := o.pruneProgram.Run(command.Bytes()); err != nil {
				exporter.IncBPFMapObserveError(componentID, revisionMapName, "prune")
			}
			repaired++
		}
	}
	exporter.ObserveCacheEntries(componentID, "tuple_repairs", repaired)
}

type projectionMap interface {
	mapLookup
	Update(key, value interface{}, flags ebpf.MapUpdateFlags) error
}

// A packet can change the revision after the scan validates it but before
// userspace publishes the index. Revalidate after publication; otherwise a
// closed short flow can see a stale projection until the next maintenance tick.
func publishProjection(index projectionMap, owners, revisions mapLookup, key originTupleKey, projected replyTupleValue) (bool, error) {
	for attempt := 0; attempt < 3; attempt++ {
		var before, after natRevision
		if err := revisions.Lookup(&key, &before); err != nil {
			if errors.Is(err, ebpf.ErrKeyNotExist) {
				return false, nil
			}
			return false, err
		}
		if before.Epoch != projected.Epoch || before.Members != 1 {
			return false, nil
		}
		if before.Writers != 0 {
			continue
		}
		record, ok := readStableOwner(owners, projected.Owner)
		if !ok {
			continue
		}
		if record.Invalid != 0 || record.FirstSeen != projected.Birth || record.RevisionEpoch != before.Epoch || ownerKey(record) != key || record.Target != projected.Target || record.Port != projected.Port {
			return false, nil
		}
		projected.Version = before.Version
		if err := index.Update(&key, &projected, ebpf.UpdateAny); err != nil {
			return false, err
		}
		if err := revisions.Lookup(&key, &after); err != nil {
			if errors.Is(err, ebpf.ErrKeyNotExist) {
				return false, nil
			}
			return false, err
		}
		if after == before {
			return true, nil
		}
	}
	return false, nil
}

func groupOwners(refs map[originTupleKey]natRevision, records []ownerSnapshot) map[originTupleKey]keyOwners {
	groups := make(map[originTupleKey]keyOwners)
	for _, item := range records {
		key := ownerKey(item.record)
		ref, ok := refs[key]
		if !ok {
			continue
		}
		group := groups[key]
		group.count++
		group.invalid = group.invalid || ref.Epoch != item.record.RevisionEpoch
		group.single = item
		groups[key] = group
	}
	return groups
}
func withNamespace(key originTupleKey, ns uint32) originTupleKey { key.NetNS = ns; return key }
func (o *natObserver) cleanRX(now uint64) {
	var key uint64
	var value struct {
		Device              [16]byte
		Seen                uint64
		LocalNS, Pad        uint32
		Socket, SocketBirth uint64
		CTOwner, CTBirth    uint64
	}
	iter := o.rx.Iterate()
	n := 0
	for iter.Next(&key, &value) {
		if n >= 8192 {
			break
		}
		n++
		if now > value.Seen && now-value.Seen > uint64(time.Second) {
			if err := o.rx.Delete(&key); err != nil && err != ebpf.ErrKeyNotExist {
				exporter.IncBPFMapObserveError(componentID, "bpfmap_conntrack_rx", "delete")
			}
		}
	}
	if iter.Err() != nil {
		exporter.IncBPFMapObserveError(componentID, "bpfmap_conntrack_rx", "iterate")
	}
}
