//go:build linux
// +build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package conntrack

import (
	"context"
	"math"
	"os"
	"testing"

	"github.com/cilium/ebpf"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
	"golang.org/x/sys/unix"
)

// Run only in the disposable VM. Normal unit tests never attach or create BPF
// maps on the developer's host; the native suite uses the actual built object.
func TestNativeNATMembershipRepair(t *testing.T) {
	if os.Getenv("DK_EBPF_NATIVE_NAT_TESTS") != "1" {
		t.Skip("disposable native VM only")
	}
	if err := unix.Setrlimit(unix.RLIMIT_MEMLOCK, &unix.Rlimit{Cur: math.MaxUint64, Max: math.MaxUint64}); err != nil {
		t.Fatal(err)
	}
	spec, err := ebpf.LoadCollectionSpec("/objects/conntrack_legacy.o")
	if err != nil {
		t.Fatal(err)
	}
	for name := range spec.Programs {
		if name != "socket__nat_maintenance" && name != "socket__nat_prune" {
			delete(spec.Programs, name)
		}
	}
	for _, name := range []string{ownerMapName, revisionMapName, conntrackTupleMapName} {
		spec.Maps[name].MaxEntries = 1024
	}
	collection, err := ebpf.NewCollection(spec)
	if err != nil {
		t.Fatal(err)
	}
	defer collection.Close()
	runner, err := bpfutil.NewCommandRunner(collection.Programs["socket__nat_maintenance"])
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := runner.Close(); err != nil {
			t.Error(err)
		}
	}()
	o := &natObserver{owners: collection.Maps[ownerMapName], revisions: collection.Maps[revisionMapName], index: collection.Maps[conntrackTupleMapName], maintenance: runner}
	maps := natMaps{owners: o.owners, revisions: o.revisions, index: o.index}
	key := originTupleKey{SrcIP: [4]uint32{0, 0, 0, 1}, DstIP: [4]uint32{0, 0, 0, 2}, SrcPort: 40000, DstPort: 80, NetNS: 5, Family: unix.AF_INET, Protocol: unix.IPPROTO_TCP}
	first := natRecord{FirstSeen: 100, LastSeen: 200, Origin: withNamespace(key, 1), SourceNS: 5, Target: [4]uint32{0, 0, 0, 3}, Port: 8080, RevisionEpoch: 10}
	second := first
	second.Target[3] = 4
	second.FirstSeen = 101
	update := func(mp *ebpf.Map, key, value interface{}) {
		t.Helper()
		if err := mp.Update(key, value, ebpf.UpdateAny); err != nil {
			t.Fatal(err)
		}
	}
	update(o.revisions, &key, &natRevision{Epoch: 10, Version: 2, Members: 2})
	update(o.owners, uint64(1), &first)
	update(o.owners, uint64(2), &second)
	update(o.index, &key, &replyTupleValue{Owner: 1, Birth: 100, Blocked: 1})
	if _, ok := maps.lookup(key, ObservationWindow{Birth: 90, At: 210}); ok {
		t.Fatal("two owners were attributed")
	}
	o.retire(ownerSnapshot{2, second})
	if _, ok := maps.lookup(key, ObservationWindow{}); ok {
		t.Fatal("retirement bypassed the blocked index")
	}
	refs, records, _ := o.snapshot(context.Background())
	o.repair(refs, records, nil, 0, 0)
	if got, ok := maps.lookup(key, ObservationWindow{Birth: 90, At: 210}); !ok || got.Target != first.Target {
		t.Fatal("singleton recovery failed")
	}
	// Refresh only packet time between actual kernel map reads. Endpoint
	// association must survive; complete snapshots remain required for prune.
	maps.owners = &nativeFreshnessLookup{mp: o.owners, owner: 1, value: first}
	if got, ok := maps.lookup(key, ObservationWindow{Birth: 90, At: 210}); !ok || got.Target != first.Target {
		t.Fatal("packet freshness rejected stable native endpoint")
	}
	maps.owners = o.owners
	update(o.owners, uint64(1), &first)
	// One writer must defer its own tuple while another singleton stays usable.
	busyKey := key
	busyKey.DstPort++
	busy := first
	busy.Origin = withNamespace(busyKey, 1)
	busy.Writers = 1
	busy.RevisionEpoch = 11
	update(o.revisions, &busyKey, &natRevision{Epoch: 11, Version: 2, Members: 1})
	update(o.owners, uint64(3), &busy)
	refs, records, _ = o.snapshot(context.Background())
	o.repair(refs, records, nil, 0, 0)
	if _, ok := maps.lookup(key, ObservationWindow{}); !ok {
		t.Fatal("unrelated busy owner blocked recovery")
	}
	if _, ok := maps.lookup(busyKey, ObservationWindow{}); ok {
		t.Fatal("incomplete owner was published")
	}
	// A source mutation invalidates a previously captured repair token.
	oldRefs, oldRecords, _ := o.snapshot(context.Background())
	var changed natRevision
	if err := o.revisions.Lookup(&key, &changed); err != nil {
		t.Fatal(err)
	}
	changed.Version += 2
	changed.Members = 2
	update(o.revisions, &key, &changed)
	update(o.owners, uint64(2), &second)
	o.repair(oldRefs, oldRecords, nil, 0, 0)
	if _, ok := maps.lookup(key, ObservationWindow{}); ok {
		t.Fatal("stale projection survived membership change")
	}
	ns, err := openNamespace("/proc/self/ns/net")
	if err != nil {
		t.Fatal(err)
	}
	defer closeNamespaces([]namespaceFile{ns})
	if _, _, err := dumpConntrack(context.Background(), ns); err != nil {
		t.Fatalf("bounded netlink calibration: %v", err)
	}
	t.Log("native NAT membership, concurrent projection and netlink calibration verified")
}

type nativeFreshnessLookup struct {
	mp    *ebpf.Map
	owner uint64
	value natRecord
}

func (m *nativeFreshnessLookup) Lookup(key, value interface{}) error {
	m.value.Version += 2
	m.value.LastSeen++
	if err := m.mp.Update(&m.owner, &m.value, ebpf.UpdateAny); err != nil {
		return err
	}
	return m.mp.Lookup(key, value)
}

func TestNativePacketAliasMembershipAndPairedRetirement(t *testing.T) {
	if os.Getenv("DK_EBPF_NATIVE_NAT_TESTS") != "1" {
		t.Skip("disposable native VM only")
	}
	if err := unix.Setrlimit(unix.RLIMIT_MEMLOCK, &unix.Rlimit{Cur: math.MaxUint64, Max: math.MaxUint64}); err != nil {
		t.Fatal(err)
	}
	spec, err := ebpf.LoadCollectionSpec("/objects/conntrack_legacy.o")
	if err != nil {
		t.Fatal(err)
	}
	for name := range spec.Programs {
		if name != "socket__nat_maintenance" {
			delete(spec.Programs, name)
		}
	}
	for _, name := range []string{ownerMapName, revisionMapName, conntrackTupleMapName} {
		spec.Maps[name].MaxEntries = 1024
	}
	collection, err := ebpf.NewCollection(spec)
	if err != nil {
		t.Fatal(err)
	}
	defer collection.Close()
	runner, err := bpfutil.NewCommandRunner(collection.Programs["socket__nat_maintenance"])
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := runner.Close(); err != nil {
			t.Error(err)
		}
	}()
	o := &natObserver{owners: collection.Maps[ownerMapName], revisions: collection.Maps[revisionMapName], index: collection.Maps[conntrackTupleMapName], maintenance: runner}
	maps := natMaps{owners: o.owners, revisions: o.revisions, index: o.index}
	original := natRecord{FirstSeen: 100, LastSeen: 200, Origin: originTupleKey{SrcIP: [4]uint32{0, 0, 0, 1}, DstIP: [4]uint32{0, 0, 0, 2}, SrcPort: 40000, DstPort: 80, NetNS: 1, Family: unix.AF_INET, Protocol: unix.IPPROTO_TCP}, SourceNS: 5, Target: [4]uint32{0, 0, 0, 3}, Port: 45000, RevisionEpoch: 10}
	alias := original
	alias.Kind = 1
	alias.PacketSource = [4]uint32{0, 0, 0, 4}
	alias.PacketPort = 2967
	originalKey, aliasKey := ownerKey(original), ownerKey(alias)
	update := func(mp *ebpf.Map, key, value interface{}) {
		t.Helper()
		if err := mp.Update(key, value, ebpf.UpdateAny); err != nil {
			t.Fatal(err)
		}
	}
	update(o.owners, uint64(8), &original)
	update(o.owners, uint64(9), &alias)
	for _, key := range []originTupleKey{originalKey, aliasKey} {
		update(o.revisions, &key, &natRevision{Epoch: 10, Version: 2, Members: 1})
	}
	refs, records, _ := o.snapshot(context.Background())
	o.repair(refs, records, nil, 0, 0)
	if got, ok := maps.lookup(aliasKey, ObservationWindow{Birth: 90, At: 210}); !ok || got.SourceNS != 5 || got.Origin.SrcPort != 40000 {
		t.Fatal("packet alias did not resolve original socket")
	}
	collision := alias
	collision.SourceNS = 6
	update(o.owners, uint64(17), &collision)
	update(o.revisions, &aliasKey, &natRevision{Epoch: 10, Version: 4, Members: 2})
	refs, records, _ = o.snapshot(context.Background())
	o.repair(refs, records, nil, 0, 0)
	if _, ok := maps.lookup(aliasKey, ObservationWindow{}); ok {
		t.Fatal("alias collision attributed a socket")
	}
	if _, ok := maps.lookup(originalKey, ObservationWindow{}); !ok {
		t.Fatal("alias collision disabled original DNAT")
	}
	o.retire(ownerSnapshot{17, collision})
	refs, records, _ = o.snapshot(context.Background())
	o.repair(refs, records, nil, 0, 0)
	if _, ok := maps.lookup(aliasKey, ObservationWindow{}); !ok {
		t.Fatal("unique alias did not recover")
	}
	stale := original
	stale.FirstSeen++
	o.retire(ownerSnapshot{8, stale})
	if _, ok := maps.lookup(aliasKey, ObservationWindow{}); !ok {
		t.Fatal("stale maintenance retired a current alias")
	}
	o.retire(ownerSnapshot{8, original})
	if _, ok := maps.lookup(aliasKey, ObservationWindow{}); ok {
		t.Fatal("parent retirement left a packet alias")
	}
	if _, ok := maps.lookup(originalKey, ObservationWindow{}); ok {
		t.Fatal("parent retirement left original DNAT")
	}
	t.Log("native alias collision, recovery and paired retirement passed")
}
