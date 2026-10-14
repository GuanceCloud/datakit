//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package conntrack

import "testing"

func TestEndpointCacheRetainsConcurrentValidation(t *testing.T) {
	maps, key, record, index, owners, revisions := testNATState()
	var cache natEndpointCache
	var indexReads, ownerReads, revisionReads int
	index.before = func() { indexReads++ }
	owners.before = func() { ownerReads++ }
	revisions.before = func() { revisionReads++ }
	window := ObservationWindow{Birth: 90, At: 210}
	if _, ok := cache.lookup(maps, key, window, 1); !ok {
		t.Fatal("cold lookup failed")
	}
	if indexReads != 1 || ownerReads != 2 || revisionReads != 2 {
		t.Fatal("cold validation changed")
	}
	indexReads, ownerReads, revisionReads = 0, 0, 0
	if _, ok := cache.lookup(maps, key, window, 1); !ok {
		t.Fatal("warm lookup failed")
	}
	if indexReads != 0 || ownerReads != 0 || revisionReads != 2 {
		t.Fatal("warm lookup skipped revision validation or reread owner")
	}
	// Packet freshness can advance without a membership revision. A new socket
	// must fetch the owner when the old cached LastSeen predates its birth.
	record.LastSeen = 300
	owners.values[uint64(7)] = record
	if _, ok := cache.lookup(maps, key, ObservationWindow{Birth: 250, At: 300}, 1); !ok || ownerReads != 2 {
		t.Fatal("new socket used stale freshness")
	}
	// A concurrent insertion after the first revision read invalidates the hit.
	revisionReads = 0
	revisions.before = func() {
		revisionReads++
		if revisionReads == 2 {
			revision := revisions.values[key].(natRevision)
			revision.Version++
			revision.Members = 2
			revisions.values[key] = revision
		}
	}
	if _, ok := cache.lookup(maps, key, window, 1); ok {
		t.Fatal("ambiguous membership accepted from cache")
	}
}
func TestEndpointCacheMapReplacementAndBound(t *testing.T) {
	maps, key, record, _, owners, _ := testNATState()
	var cache natEndpointCache
	if _, ok := cache.lookup(maps, key, ObservationWindow{}, 1); !ok {
		t.Fatal("initial lookup failed")
	}
	record.Target = [4]uint32{9}
	owners.values[uint64(7)] = record
	got, ok := cache.lookup(maps, key, ObservationWindow{}, 2)
	if !ok || got.Target != record.Target {
		t.Fatal("map replacement reused old endpoint")
	}
	if len(cache.entries) != 1 {
		t.Fatal("map replacement retained old entries")
	}
}

func TestEndpointCacheDoesNotGrowPastBudget(t *testing.T) {
	maps, key, record, index, owners, revisions := testNATState()
	var cache natEndpointCache
	for i := 0; i < endpointCacheLimit+1; i++ {
		candidate := key
		candidate.SrcPort = uint16(i + 1)
		current := record
		current.Origin = candidate
		index.values[candidate] = index.values[key]
		owners.values[uint64(7)] = current
		revisions.values[candidate] = natRevision{Epoch: 10, Version: 2, Members: 1}
		if _, ok := cache.lookup(maps, candidate, ObservationWindow{}, 1); !ok {
			t.Fatal("candidate rejected")
		}
	}
	if len(cache.entries) != endpointCacheLimit {
		t.Fatal("cache exceeded its memory budget")
	}
}

func TestEndpointCacheCloseRejectsOlderInflightPublication(t *testing.T) {
	maps, key, record, index, owners, revisions := testNATState()
	var cache natEndpointCache
	if _, ok := cache.lookup(maps, key, ObservationWindow{}, 1); !ok {
		t.Fatal("initial lookup")
	}
	cache.reset(2)
	indexReads, ownerReads, revisionReads := 0, 0, 0
	index.before = func() { indexReads++ }
	owners.before = func() { ownerReads++ }
	revisions.before = func() { revisionReads++ }
	if got, ok := cache.lookup(maps, key, ObservationWindow{}, 1); !ok || got != record {
		t.Fatal("inflight lookup lost its captured map")
	}
	if indexReads != 1 || ownerReads != 2 || revisionReads != 2 {
		t.Fatal("closed cache bypassed stable validation")
	}
	if len(cache.entries) != 0 || cache.generation != 2 {
		t.Fatal("older lookup repopulated closed runtime cache")
	}
}

func TestUnavailableNATLookupDoesNotAllocate(t *testing.T) {
	var cache natEndpointCache
	var key originTupleKey
	if allocations := testing.AllocsPerRun(1000, func() { cache.lookup(natMaps{}, key, ObservationWindow{}, 0) }); allocations != 0 {
		t.Fatal("unavailable NAT metadata allocated per flow", allocations)
	}
}

func TestEndpointCacheRetriesIndexPublishedAfterRevisionRead(t *testing.T) {
	maps, key, record, index, _, revisions := testNATState()
	reads := 0
	index.before = func() {
		reads++
		if reads == 1 {
			rev := revisions.values[key].(natRevision)
			rev.Version++
			revisions.values[key] = rev
			v := index.values[key].(replyTupleValue)
			v.Epoch = rev.Epoch
			v.Version = rev.Version
			index.values[key] = v
		}
	}
	var cache natEndpointCache
	got, ok := cache.lookup(maps, key, ObservationWindow{Birth: 90, At: 210}, 1)
	if !ok || got != record || reads != 2 {
		t.Fatal("stable subsequent revision lost", got, ok, reads)
	}
}

func TestEndpointLookupAllowsFreshnessUpdatesWithoutIdentityChanges(t *testing.T) {
	maps, key, record, _, owners, _ := testNATState()
	reads := 0
	owners.before = func() { reads++; record.Version += 2; record.LastSeen += 10; owners.values[uint64(7)] = record }
	var cache natEndpointCache
	got, ok := cache.lookup(maps, key, ObservationWindow{Birth: 90, At: 210}, 1)
	if !ok || got.Target != record.Target || got.Port != record.Port || reads != 2 {
		t.Fatalf("packet freshness hid stable endpoint: ok=%v reads=%d record=%+v", ok, reads, got)
	}
	if got.LastSeen != 210 {
		t.Fatalf("freshness must use conservative sample: %d", got.LastSeen)
	}
}

func TestEndpointFreshnessDoesNotRelaxIdentityOrWriterChecks(t *testing.T) {
	for _, mode := range []string{"target", "birth", "invalid", "epoch", "writer", "odd_version", "older_version", "stale_birth"} {
		t.Run(mode, func(t *testing.T) {
			maps, key, record, _, owners, _ := testNATState()
			window := ObservationWindow{Birth: 90, At: 210}
			if mode == "stale_birth" {
				window.Birth = 300
			}
			owners.before = func() {
				record.Version += 2
				record.LastSeen++
				switch mode {
				case "target":
					record.Target[0]++
				case "birth":
					record.FirstSeen++
				case "invalid":
					record.Invalid++
				case "epoch":
					record.RevisionEpoch++
				case "writer":
					record.Writers = 1
				case "odd_version":
					record.Version = 1
				case "older_version":
					record.Version = 100 - record.LastSeen
				}
				owners.values[uint64(7)] = record
			}
			var cache natEndpointCache
			if _, ok := cache.lookup(maps, key, window, 1); ok {
				t.Fatal("accepted invalid endpoint", mode)
			}
		})
	}
}

func TestEndpointFreshnessDoesNotChangeCleanupSnapshotChecks(t *testing.T) {
	record := natRecord{LastSeen: 200}
	owners := &fakeLookup{values: map[interface{}]interface{}{uint64(7): record}}
	owners.before = func() { record.Version += 2; record.LastSeen++; owners.values[uint64(7)] = record }
	if _, ok := readStableOwner(owners, 7); ok {
		t.Fatal("cleanup accepted changing freshness")
	}
}
