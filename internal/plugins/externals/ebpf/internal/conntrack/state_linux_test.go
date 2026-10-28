//go:build linux
// +build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package conntrack

import (
	"context"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"
	"unsafe"

	"github.com/cilium/ebpf"
	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

type fakeLookup struct {
	values map[interface{}]interface{}
	before func()
}

func (f *fakeLookup) Lookup(key, value interface{}) error {
	if f.before != nil {
		f.before()
	}
	k := reflect.ValueOf(key)
	if k.Kind() == reflect.Ptr {
		k = k.Elem()
	}
	v, ok := f.values[k.Interface()]
	if !ok {
		return ebpf.ErrKeyNotExist
	}
	reflect.ValueOf(value).Elem().Set(reflect.ValueOf(v))
	return nil
}
func testNATState() (natMaps, originTupleKey, natRecord, *fakeLookup, *fakeLookup, *fakeLookup) {
	key := originTupleKey{SrcIP: [4]uint32{0, 0, 0, 1}, DstIP: [4]uint32{0, 0, 0, 2}, SrcPort: 40000, DstPort: 80, NetNS: 5, Family: unix.AF_INET, Protocol: unix.IPPROTO_TCP}
	record := natRecord{FirstSeen: 100, LastSeen: 200, Origin: key, SourceNS: 5, Target: [4]uint32{0, 0, 0, 3}, Port: 8080, RevisionEpoch: 10}
	index := &fakeLookup{values: map[interface{}]interface{}{key: replyTupleValue{Owner: 7, Birth: 100, Target: record.Target, Port: 8080, NatNS: 5}}}
	owners := &fakeLookup{values: map[interface{}]interface{}{uint64(7): record}}
	revisions := &fakeLookup{values: map[interface{}]interface{}{key: natRevision{Epoch: 10, Version: 2, Members: 1}}}
	return natMaps{index: index, owners: owners, revisions: revisions}, key, record, index, owners, revisions
}
func TestNATRejectsIncompleteOrReusedEvidence(t *testing.T) {
	for _, mode := range []string{"valid", "conflict", "capacity", "new_socket", "before_mapping", "writer", "owner_reuse", "source_epoch", "wrong_namespace", "projection_stale", "delete_during_lookup", "insert_during_lookup"} {
		t.Run(mode, func(t *testing.T) {
			maps, key, record, index, owners, revisions := testNATState()
			window := ObservationWindow{Birth: 90, At: 210}
			value := index.values[key].(replyTupleValue)
			rev := revisions.values[key].(natRevision)
			switch mode {
			case "conflict":
				rev.Members = 2
			case "capacity":
				value.Blocked = capacityGap
			case "new_socket":
				window.Birth = 201
			case "before_mapping":
				window.At = 99
			case "writer":
				record.Writers = 1
			case "owner_reuse":
				record.FirstSeen = 101
			case "source_epoch":
				record.RevisionEpoch = 9
			case "wrong_namespace":
				record.SourceNS = 6
			case "projection_stale":
				value.Epoch = 10
				value.Version = 1
			case "delete_during_lookup":
				owners.before = func() { delete(revisions.values, key) }
			case "insert_during_lookup":
				owners.before = func() {
					r := revisions.values[key].(natRevision)
					r.Version += 2
					r.Members = 2
					revisions.values[key] = r
				}
			}
			index.values[key] = value
			owners.values[uint64(7)] = record
			revisions.values[key] = rev
			_, ok := maps.lookup(key, window)
			if ok != (mode == "valid") {
				t.Fatalf("association=%v for %s", ok, mode)
			}
		})
	}
}
func TestNATConflictRecoveryDoesNotAffectOtherTuples(t *testing.T) {
	maps, key, record, index, owners, revisions := testNATState()
	other := key
	other.DstPort++
	otherRecord := record
	otherRecord.Origin.DstPort++
	otherRecord.FirstSeen = 101
	index.values[other] = replyTupleValue{Owner: 8, Birth: 101}
	owners.values[uint64(8)] = otherRecord
	revisions.values[other] = natRevision{Epoch: 10, Version: 2, Members: 1}
	ref := revisions.values[key].(natRevision)
	ref.Members = 2
	revisions.values[key] = ref
	if _, ok := maps.lookup(key, ObservationWindow{}); ok {
		t.Fatal("zone collision accepted")
	}
	if _, ok := maps.lookup(other, ObservationWindow{}); !ok {
		t.Fatal("unrelated tuple disabled")
	}
	ref.Members = 1
	ref.Version += 2
	revisions.values[key] = ref
	index.values[key] = replyTupleValue{Owner: 7, Birth: 100, Epoch: ref.Epoch, Version: ref.Version}
	if _, ok := maps.lookup(key, ObservationWindow{}); !ok {
		t.Fatal("singleton did not recover")
	}
	ref.Version += 2
	revisions.values[key] = ref
	if _, ok := maps.lookup(key, ObservationWindow{}); ok {
		t.Fatal("concurrent revision accepted")
	}
}
func TestNATSnapshotRequiresAllEpochs(t *testing.T) {
	key := originTupleKey{NetNS: 5}
	record := natRecord{Origin: key, SourceNS: 5, RevisionEpoch: 10}
	stale := record
	stale.RevisionEpoch = 9
	groups := groupOwners(map[originTupleKey]natRevision{key: {Epoch: 10, Members: 1}}, []ownerSnapshot{{7, record}, {8, stale}})
	if !groups[key].invalid || groups[key].count != 2 {
		t.Fatal("stale epoch owner silently removed from ambiguity proof")
	}
}
func TestNATPrivateABI(t *testing.T) {
	for _, item := range []struct {
		value  interface{}
		memory uintptr
		size   int
	}{{natRecord{}, unsafe.Sizeof(natRecord{}), 152}, {natRevision{}, unsafe.Sizeof(natRevision{}), 32}, {replyTupleValue{}, unsafe.Sizeof(replyTupleValue{}), 64}, {natPeer{}, unsafe.Sizeof(natPeer{}), 8}} {
		if binary.Size(item.value) != item.size || item.memory != uintptr(item.size) {
			t.Fatalf("ABI %T binary=%d memory=%d", item.value, binary.Size(item.value), item.memory)
		}
	}
}
func TestReceiveFormatNativePointerAndDynamicName(t *testing.T) {
	text := "field:void * skbaddr; offset:8; size:" + map[int]string{4: "4", 8: "8"}[int(unsafe.Sizeof(uintptr(0)))] + "; signed:0;\nfield:__data_loc char[] name; offset:" + map[int]string{4: "16", 8: "20"}[int(unsafe.Sizeof(uintptr(0)))] + "; size:4; signed:0;"
	if patches, err := parseReceiveFormat(text); err != nil || len(patches) != 2 {
		t.Fatalf("format: %v", err)
	}
	if _, err := parseReceiveFormat("field:void * skbaddr; offset:8; size:3;"); err == nil {
		t.Fatal("foreign pointer accepted")
	}
}
func TestVethRequiresNamespaceAndReverseIndex(t *testing.T) {
	host := &netlink.Veth{LinkAttrs: netlink.LinkAttrs{Index: 12, ParentIndex: 2, NetNsID: 10}}
	peer := &netlink.Veth{LinkAttrs: netlink.LinkAttrs{Index: 2, ParentIndex: 12, NetNsID: 11}}
	if !verifiedPeer(host, peer, 11, 10) {
		t.Fatal("valid peer rejected")
	}
	peer.ParentIndex = 13
	if verifiedPeer(host, peer, 11, 10) {
		t.Fatal("unrelated same-index peer accepted")
	}
	peer.ParentIndex = 12
	peer.NetNsID = -1
	if verifiedPeer(host, peer, 11, 10) {
		t.Fatal("unknown namespace accepted")
	}
}
func nla(kind uint16, data []byte) []byte {
	b := make([]byte, (len(data)+7)&^3)
	binary.LittleEndian.PutUint16(b, uint16(len(data)+4))
	binary.LittleEndian.PutUint16(b[2:], kind)
	copy(b[4:], data)
	return b
}
func ctTupleData(src, dst []byte, sport, dport uint16) []byte {
	ip := append(nla(1, src), nla(2, dst)...)
	a, b := make([]byte, 2), make([]byte, 2)
	binary.BigEndian.PutUint16(a, sport)
	binary.BigEndian.PutUint16(b, dport)
	proto := append(nla(1, []byte{6}), nla(2, a)...)
	proto = append(proto, nla(3, b)...)
	return append(nla(1, ip), nla(2, proto)...)
}
func TestConntrackDecoderRejectsPartialEvidence(t *testing.T) {
	data := []byte{unix.AF_INET, 0, 0, 0}
	data = append(data, nla(1, ctTupleData([]byte{10, 0, 0, 1}, []byte{10, 0, 0, 2}, 40000, 80))...)
	data = append(data, nla(2, ctTupleData([]byte{10, 0, 0, 3}, []byte{10, 0, 0, 1}, 8080, 40000))...)
	data = append(data, nla(18, []byte{0, 7})...) // Zone is not a guessed socket identity.
	identities, relevant, err := parseConntrackIdentities(data, 42)
	identity := identities[0]
	if err != nil || !relevant[0] || identity.Origin.NetNS != 42 || identity.Port != 8080 || identity.Target[3] != 0x0300000a {
		t.Fatalf("decode %+v %v", identity, err)
	}
	for n := 0; n < len(data); n++ {
		_, _, err := parseConntrackIdentities(data[:n], 42)
		// A complete origin+reply without the optional zone is legitimate.
		if n != len(data)-8 && err == nil {
			t.Fatalf("truncated %d-byte entry accepted", n)
		}
	}
}

func TestNamespaceEvidenceRejectsRegularFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "net")
	if err := os.WriteFile(path, []byte("not a namespace"), 0600); err != nil {
		t.Fatal(err)
	}
	if ns, err := openNamespace(path); err == nil {
		ns.file.Close()
		t.Fatal("ordinary file admitted as namespace evidence")
	}
}

// Run the replaced path in a child so a regression cannot hang the test suite.
func TestNamespaceEvidenceRejectsFIFOWithoutWriter(t *testing.T) {
	const childPath = "DKE_TEST_NAMESPACE_FIFO"
	if path := os.Getenv(childPath); path != "" {
		if ns, err := openNamespace(path); err == nil {
			ns.file.Close()
			t.Fatal("FIFO admitted as namespace evidence")
		}
		return
	}
	path := filepath.Join(t.TempDir(), "net")
	if err := unix.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestNamespaceEvidenceRejectsFIFOWithoutWriter$")
	cmd.Env = append(os.Environ(), childPath+"="+path)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("namespace FIFO open did not reject promptly: %v: %s", err, output)
	}
}

func TestNamespaceEvidenceAcceptsActualNetworkNamespace(t *testing.T) {
	ns, err := openNamespace("/proc/self/ns/net")
	if err != nil {
		t.Fatal(err)
	}
	if err := ns.file.Close(); err != nil {
		t.Fatal(err)
	}
	if ns.id == 0 {
		t.Fatal("missing namespace identity")
	}
}

// Peer discovery proves source identity when the packet is captured. A veth
// may disappear before the final aggregate; that must not erase its evidence.
func TestCapturedNATSurvivesVethRemovalButRejectsNewSocket(t *testing.T) {
	maps, key, record, _, owners, _ := testNATState()
	record.Origin.NetNS = 1
	copy(record.Ingress[:], "deleted-veth")
	owners.values[uint64(7)] = record
	if _, ok := maps.lookup(key, ObservationWindow{Birth: 90, At: 210}); !ok {
		t.Fatal("historical source proof withdrawn after veth removal")
	}
	if _, ok := maps.lookup(key, ObservationWindow{Birth: 201, At: 210}); ok {
		t.Fatal("historical proof attributed to a new socket")
	}
}

func TestNATReadRetriesOnlyTransientWriters(t *testing.T) {
	for _, mode := range []string{"brief", "continuous", "missing"} {
		t.Run(mode, func(t *testing.T) {
			maps, key, _, _, _, revisions := testNATState()
			calls := 0
			revisions.before = func() {
				calls++
				if mode == "missing" {
					delete(revisions.values, key)
					return
				}
				rev := revisions.values[key].(natRevision)
				if mode == "continuous" || calls == 1 {
					rev.Writers = 1
				} else {
					rev.Writers = 0
				}
				revisions.values[key] = rev
			}
			_, ok := maps.lookup(key, ObservationWindow{Birth: 90, At: 210})
			if ok != (mode == "brief") {
				t.Fatalf("available=%v", ok)
			}
			if mode == "continuous" && calls != 3 || mode == "missing" && calls != 1 {
				t.Fatalf("unbounded or unnecessary retry: %d", calls)
			}
		})
	}
}

type fakeProjection struct {
	*fakeLookup
	onUpdate func()
	writes   int
}

func (f *fakeProjection) Update(key, value interface{}, _ ebpf.MapUpdateFlags) error {
	f.writes++
	if f.onUpdate != nil {
		f.onUpdate()
	}
	k := reflect.ValueOf(key).Elem().Interface()
	f.values[k] = reflect.ValueOf(value).Elem().Interface()
	return nil
}

func TestNATProjectionRechecksPublicationRace(t *testing.T) {
	for _, mode := range []string{"packet_revision", "new_owner", "ambiguous", "new_epoch", "continuous_writer", "continuous_packet"} {
		t.Run(mode, func(t *testing.T) {
			maps, key, _, index, owners, revisions := testNATState()
			projected := index.values[key].(replyTupleValue)
			projected.Epoch = 10
			projected.Version = 2
			writer := &fakeProjection{fakeLookup: index}
			writer.onUpdate = func() {
				if writer.writes != 1 && mode != "continuous_packet" {
					return
				}
				ref := revisions.values[key].(natRevision)
				ref.Version += 2
				switch mode {
				case "new_owner":
					delete(owners.values, uint64(7))
				case "ambiguous":
					ref.Members = 2
				case "new_epoch":
					ref.Epoch++
				}
				revisions.values[key] = ref
			}
			if mode == "continuous_writer" {
				ref := revisions.values[key].(natRevision)
				ref.Writers = 1
				revisions.values[key] = ref
			}
			ok, err := publishProjection(writer, owners, revisions, key, projected)
			if err != nil || ok != (mode == "packet_revision") {
				t.Fatalf("publication %s: %v, %v", mode, ok, err)
			}
			_, associated := maps.lookup(key, ObservationWindow{Birth: 90, At: 210})
			if associated != (mode == "packet_revision") {
				t.Fatalf("stale/replaced owner accepted for %s", mode)
			}
			if mode == "packet_revision" && writer.writes != 2 {
				t.Fatalf("did not repair racing revision: writes=%d", writer.writes)
			}
			if mode == "continuous_writer" && writer.writes != 0 {
				t.Fatal("published over active writer")
			}
			if mode == "continuous_packet" && writer.writes != 3 {
				t.Fatal("unbounded packet-revision retry")
			}
		})
	}
}
