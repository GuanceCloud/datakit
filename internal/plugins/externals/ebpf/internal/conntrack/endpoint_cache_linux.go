//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package conntrack

import "sync"

const endpointCacheLimit = 16384

type cachedEndpoint struct {
	revision   natRevision
	record     natRecord
	generation uint64
}
type natEndpointCache struct {
	mu         sync.Mutex
	entries    map[originTupleKey]cachedEndpoint
	generation uint64
}

var endpointCache natEndpointCache

// The cache never suppresses a live kernel revision lookup. Membership changes,
// owner invalidation, cleanup and tuple reuse all invalidate that revision.
// Fast packet freshness updates may leave it unchanged: a birth newer than the
// retained LastSeen therefore requires a fresh, stable owner read.
func (c *natEndpointCache) lookup(m natMaps, key originTupleKey, window ObservationWindow, generation uint64) (natRecord, bool) {
	if m.index == nil || m.owners == nil || m.revisions == nil {
		return natRecord{}, false
	}
	return c.lookupAvailable(m, key, window, generation)
}

func (c *natEndpointCache) lookupAvailable(m natMaps, key originTupleKey, window ObservationWindow, generation uint64) (natRecord, bool) {
	scratch := endpointScratchPool.Get().(*endpointLookupScratch)
	defer endpointScratchPool.Put(scratch)
	scratch.key = key
	for attempt := 0; attempt < 3; attempt++ {
		if lookupEndpointRevision(m.revisions, &scratch.key, &scratch.revision) != nil {
			return natRecord{}, false
		}
		revision := scratch.revision
		if revision.Writers != 0 {
			continue
		}
		if revision.Members != 1 || revision.Epoch == 0 {
			return natRecord{}, false
		}
		c.mu.Lock()
		cached, found := c.entries[key]
		c.mu.Unlock()
		if found && cached.generation == generation && cached.revision == revision && windowContains(cached.record, window) {
			if lookupEndpointRevision(m.revisions, &scratch.key, &scratch.after) != nil {
				return natRecord{}, false
			}
			if scratch.after != revision {
				continue
			}
			return cached.record, true
		}
		record, ok, retry := m.lookupRevision(key, window, revision)
		if ok {
			c.mu.Lock()
			if generation >= c.generation {
				if c.entries == nil || c.generation != generation {
					c.entries = make(map[originTupleKey]cachedEndpoint)
					c.generation = generation
				}
				if _, exists := c.entries[key]; !exists && len(c.entries) >= endpointCacheLimit {
					for old := range c.entries {
						delete(c.entries, old)
						break
					}
				}
				c.entries[key] = cachedEndpoint{revision, record, generation}
			}
			c.mu.Unlock()
			return record, true
		}
		if !retry {
			return natRecord{}, false
		}
	}
	return natRecord{}, false
}
func windowContains(record natRecord, window ObservationWindow) bool {
	return window.Birth == 0 || record.LastSeen >= window.Birth && (window.At == 0 || record.FirstSeen <= window.At)
}

func (c *natEndpointCache) reset(generation uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = nil
	c.generation = generation
}
