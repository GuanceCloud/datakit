//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package conntrack

import (
	"testing"

	"golang.org/x/sys/unix"
)

func TestPacketAliasRestoresProvenSocketIdentity(t *testing.T) {
	maps, _, record, index, owners, revisions := testNATState()
	record.Origin.NetNS = 7
	record.Kind = 1
	record.PacketSource = [4]uint32{0, 0, 0, 4}
	record.PacketPort = 2967
	key := ownerKey(record)
	index.values = map[interface{}]interface{}{key: replyTupleValue{Owner: 9, Birth: record.FirstSeen, Target: record.Target, Port: record.Port, NatNS: record.Origin.NetNS}}
	owners.values = map[interface{}]interface{}{uint64(9): record}
	revisions.values = map[interface{}]interface{}{key: natRevision{Epoch: 10, Version: 2, Members: 1}}
	tupleMapMu.Lock()
	previous, generation := sharedMaps, sharedMapGeneration
	sharedMaps = maps
	sharedMapGeneration++
	endpointCache.reset(sharedMapGeneration)
	tupleMapMu.Unlock()
	defer func() {
		tupleMapMu.Lock()
		sharedMaps = previous
		sharedMapGeneration = generation + 2
		endpointCache.reset(sharedMapGeneration)
		tupleMapMu.Unlock()
	}()
	lookup := func(ns uint32, window ObservationWindow) (SocketTuple, bool) {
		return LookupPacketSocketTuple(key.SrcIP, key.DstIP, uint32(key.SrcPort), uint32(key.DstPort), ns, 0, window)
	}
	got, ok := lookup(key.NetNS, ObservationWindow{Birth: 90, At: 210})
	if !ok || got.Source != record.Origin.SrcIP || got.Destination != record.Origin.DstIP || got.SourcePort != uint32(record.Origin.SrcPort) || got.DestinationPort != uint32(record.Origin.DstPort) || got.NetNS != record.SourceNS {
		t.Fatalf("wrong original socket: %+v %v", got, ok)
	}
	if _, ok := lookup(key.NetNS+1, ObservationWindow{Birth: 90, At: 210}); ok {
		t.Fatal("cross-namespace alias matched")
	}
	for _, window := range []ObservationWindow{{}, {Birth: 201, At: 210}, {Birth: 80, At: 99}, {Birth: 210, At: 90}} {
		if _, ok := lookup(key.NetNS, window); ok {
			t.Fatalf("invalid lifetime matched: %+v", window)
		}
	}
	if _, _, ok := LookupDNATTuple(key.SrcIP, key.DstIP, uint32(key.SrcPort), uint32(key.DstPort), key.NetNS, 0); ok {
		t.Fatal("packet alias leaked into original socket DNAT lookup")
	}
	// A new owner or namespace/zone conflict must invalidate an already cached alias.
	revisions.values[key] = natRevision{Epoch: 10, Version: 4, Members: 2}
	if _, ok := lookup(key.NetNS, ObservationWindow{Birth: 90, At: 210}); ok {
		t.Fatal("cached alias survived ownership ambiguity")
	}
	revisions.values[key] = natRevision{Epoch: 10, Version: 6, Members: 1}
	record.SourceNS = 8
	record.FirstSeen = 220
	record.LastSeen = 240
	owners.values[uint64(9)] = record
	index.values[key] = replyTupleValue{Owner: 9, Birth: 220, Target: record.Target, Port: record.Port, NatNS: record.Origin.NetNS}
	if _, ok := lookup(key.NetNS, ObservationWindow{Birth: 90, At: 210}); ok {
		t.Fatal("reused packet tuple attributed an earlier connection")
	}
	got, ok = lookup(key.NetNS, ObservationWindow{Birth: 219, At: 241})
	if !ok || got.NetNS != 8 {
		t.Fatal("new unique lifetime did not recover")
	}
	delete(owners.values, uint64(9))
	delete(revisions.values, key)
	if _, ok := lookup(key.NetNS, ObservationWindow{Birth: 219, At: 241}); ok {
		t.Fatal("destroyed alias remained cached")
	}
}

func TestAliasAndOriginalMembershipAreIndependent(t *testing.T) {
	maps, key, record, index, owners, revisions := testNATState()
	alias := record
	alias.Kind = 1
	alias.PacketSource = [4]uint32{0, 0, 0, 4}
	alias.PacketPort = 2967
	aliasKey := ownerKey(alias)
	owners.values[uint64(9)] = alias
	revisions.values[aliasKey] = natRevision{Epoch: 10, Version: 2, Members: 2}
	index.values[aliasKey] = replyTupleValue{Owner: 9, Birth: 100, Blocked: 1}
	if _, ok := maps.lookup(aliasKey, ObservationWindow{}); ok {
		t.Fatal("ambiguous packet alias matched")
	}
	if _, ok := maps.lookup(key, ObservationWindow{}); !ok {
		t.Fatal("alias conflict disabled an independent original DNAT mapping")
	}
	refs := map[originTupleKey]natRevision{key: {Epoch: 10, Members: 1}, aliasKey: {Epoch: 10, Members: 2}}
	groups := groupOwners(refs, []ownerSnapshot{{7, record}, {9, alias}})
	if groups[key].count != 1 || groups[aliasKey].count != 1 {
		t.Fatal("packet aliases shared original membership")
	}
}

func TestCalibrationRetainsSNATPacketIdentities(t *testing.T) {
	data := []byte{unix.AF_INET, 0, 0, 0}
	data = append(data, nla(1, ctTupleData([]byte{10, 23, 0, 2}, []byte{10, 0, 2, 2}, 12000, 45000))...)
	data = append(data, nla(2, ctTupleData([]byte{10, 0, 2, 2}, []byte{10, 0, 2, 15}, 45000, 2967))...)
	identities, relevant, err := parseConntrackIdentities(data, 9)
	if err != nil || relevant[0] || !relevant[1] {
		t.Fatalf("SNAT calibration lost its packet identity: %+v %v", relevant, err)
	}
	key := identities[1].Origin
	if key.Pad != 1 || key.NetNS != 9 || key.SrcPort != 2967 || key.DstPort != 45000 || identities[1].Port != 45000 {
		t.Fatalf("wrong packet alias: %+v", identities[1])
	}
	record := natRecord{Origin: identities[0].Origin, Kind: 1, SourceNS: 7, Target: key.DstIP, Port: key.DstPort, PacketSource: key.SrcIP, PacketPort: key.SrcPort}
	if recordIdentity(record) != identities[1] {
		t.Fatal("live SNAT calibration would retire a current alias")
	}
}
