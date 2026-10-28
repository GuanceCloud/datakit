// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package opentelemetry

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"sync"
	"time"

	"github.com/GuanceCloud/cliutils/point"
)

type securityContextLimits struct {
	cacheTTL         time.Duration
	objectTTL        time.Duration
	maxAssemblies    int
	maxObjects       int
	maxParts         int
	maxInventorySize int
	maxCacheSize     int
}

func newSecurityContextLimits() securityContextLimits {
	return securityContextLimits{
		cacheTTL:         securityContextCacheTTL,
		objectTTL:        securityContextObjectTTL,
		maxAssemblies:    securityContextMaxAssemblies,
		maxObjects:       securityContextMaxObjects,
		maxParts:         securityContextMaxParts,
		maxInventorySize: securityContextMaxInventorySize,
		maxCacheSize:     securityContextMaxCacheSize,
	}
}

type securityContextInventoryKey struct {
	objectKey   string
	observedKey string
}

type securityContextAssembly struct {
	partCount    int
	parts        map[int]map[string]any
	canonical    map[int][]byte
	bytes        int
	pendingBytes int
	firstSeen    time.Time
	lastSeen     time.Time
	completed    bool
	pendingPoint *point.Point
	mergedDigest [sha256.Size]byte
	inFlight     bool
	observedAt   time.Time
}

type securityContextProcessor struct {
	mu sync.Mutex

	assemblies   map[securityContextInventoryKey]*securityContextAssembly
	objects      map[string]*securityContextObjectState
	assemblySize int
	objectSize   int
	limits       securityContextLimits
	now          func() time.Time
}

func newSecurityContextProcessor() *securityContextProcessor {
	return &securityContextProcessor{
		assemblies: make(map[securityContextInventoryKey]*securityContextAssembly),
		objects:    make(map[string]*securityContextObjectState),
		limits:     newSecurityContextLimits(),
		now:        time.Now,
	}
}

func (ipt *Input) securityContextProcessor() *securityContextProcessor {
	if ipt.securityContext == nil {
		ipt.securityContext = newSecurityContextProcessor()
	}
	return ipt.securityContext
}

func (p *securityContextProcessor) addInventoryPart(record *securityContextRecord, objectKey string) (*securityContextRecord, *securityContextInventoryKey, *point.Point, error) {
	envelope := record.envelope
	partIndex, partCount := 0, 1
	if envelope.PartIndex != nil {
		partIndex, partCount = *envelope.PartIndex, *envelope.PartCount
	}
	if partCount > p.limits.maxParts {
		return nil, nil, nil, fmt.Errorf("%w: inventory exceeds part limit", errSecurityContextInvalidInventory)
	}
	if len(record.canonical) > p.limits.maxInventorySize {
		return nil, nil, nil, fmt.Errorf("%w: inventory part exceeds byte limit", errSecurityContextInvalidInventory)
	}

	key := securityContextInventoryKey{objectKey: objectKey, observedKey: envelope.ObservedAt}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	p.pruneLocked(now)
	if state := p.objects[objectKey]; state != nil && state.deliveredInventory && record.observed.Before(state.observedAt) {
		securityContextCacheEvents.WithLabelValues("stale").Inc()
		return nil, nil, nil, nil
	}

	assembly := p.assemblies[key]
	if assembly == nil {
		if !p.ensureAssemblyCapacityLocked(len(record.canonical), nil, true) {
			return nil, nil, nil, fmt.Errorf("%w: cache capacity exhausted", errSecurityContextInvalidInventory)
		}
		assembly = &securityContextAssembly{
			partCount:  partCount,
			parts:      make(map[int]map[string]any),
			canonical:  make(map[int][]byte),
			firstSeen:  now,
			observedAt: record.observed,
		}
		p.assemblies[key] = assembly
		securityContextCacheEvents.WithLabelValues("created").Inc()
	}
	if assembly.partCount != partCount || !assembly.observedAt.Equal(record.observed) {
		p.removeAssemblyLocked(key, "conflict")
		return nil, nil, nil, fmt.Errorf("%w: inventory metadata conflict", errSecurityContextInvalidInventory)
	}
	if previous, exists := assembly.canonical[partIndex]; exists {
		if !bytes.Equal(previous, record.canonical) {
			p.removeAssemblyLocked(key, "conflict")
			return nil, nil, nil, fmt.Errorf("%w: conflicting duplicate part %d", errSecurityContextInvalidInventory, partIndex)
		}
		securityContextCacheEvents.WithLabelValues("duplicate").Inc()
		assembly.lastSeen = now
		if assembly.completed {
			if assembly.pendingPoint != nil && !assembly.inFlight {
				return nil, &key, assembly.pendingPoint, nil
			}
			return nil, nil, nil, nil
		}
	} else {
		if assembly.bytes+len(record.canonical) > p.limits.maxInventorySize {
			p.removeAssemblyLocked(key, "inventory_too_large")
			return nil, nil, nil, fmt.Errorf("%w: inventory exceeds byte limit", errSecurityContextInvalidInventory)
		}
		if !p.ensureAssemblyCapacityLocked(len(record.canonical), &key, false) {
			p.removeAssemblyLocked(key, "capacity")
			return nil, nil, nil, fmt.Errorf("%w: cache capacity exhausted", errSecurityContextInvalidInventory)
		}
		assembly.parts[partIndex] = record.document
		assembly.canonical[partIndex] = record.canonical
		assembly.bytes += len(record.canonical)
		p.assemblySize += len(record.canonical)
	}
	assembly.lastSeen = now
	if len(assembly.parts) != assembly.partCount {
		p.updateCacheMetricsLocked()
		return nil, nil, nil, nil
	}

	base := cloneSecurityContextDocument(assembly.parts[0])
	allDependencies := make([]any, 0)
	for index := 0; index < assembly.partCount; index++ {
		part := assembly.parts[index]
		partDependencies, partOK := part["dependencies"].([]any)
		if !partOK {
			p.removeAssemblyLocked(key, "invalid_part")
			return nil, nil, nil, fmt.Errorf("%w: dependencies missing from part %d", errSecurityContextInvalidInventory, index)
		}
		allDependencies = append(allDependencies, partDependencies...)
		for field, value := range part {
			switch field {
			case "dependencies", "part_index", "part_count":
				continue
			}
			previous, exists := base[field]
			if !exists {
				base[field] = value
				continue
			}
			if securityContextInventoryMetadataField(field) && !reflect.DeepEqual(previous, value) {
				p.removeAssemblyLocked(key, "conflict")
				return nil, nil, nil, fmt.Errorf("%w: inconsistent inventory metadata", errSecurityContextInvalidInventory)
			}
		}
	}
	base["dependencies"] = allDependencies
	delete(base, "part_index")
	delete(base, "part_count")
	canonical, err := json.Marshal(base)
	if err != nil {
		p.removeAssemblyLocked(key, "marshal_failed")
		return nil, nil, nil, fmt.Errorf("%w: merge inventory: %v", errSecurityContextInvalidInventory, err)
	}
	if len(canonical) > p.limits.maxInventorySize {
		p.removeAssemblyLocked(key, "inventory_too_large")
		return nil, nil, nil, fmt.Errorf("%w: merged inventory exceeds byte limit", errSecurityContextInvalidInventory)
	}
	digest := sha256.Sum256(canonical)
	if state := p.objects[objectKey]; state != nil && state.deliveredInventory && state.observedAt.Equal(record.observed) {
		p.removeAssemblyLocked(key, "duplicate_delivered")
		if state.deliveredDigest != digest {
			return nil, nil, nil, fmt.Errorf("%w: delivered inventory has different content", errSecurityContextInvalidInventory)
		}
		return nil, nil, nil, nil
	}

	assembly.completed = true
	assembly.mergedDigest = digest
	securityContextCacheEvents.WithLabelValues("completed").Inc()
	p.updateCacheMetricsLocked()
	merged := *record
	merged.document = base
	merged.canonical = canonical
	merged.envelope.PartIndex = nil
	merged.envelope.PartCount = nil
	return &merged, &key, nil, nil
}

func cloneSecurityContextDocument(input map[string]any) map[string]any {
	result := make(map[string]any, len(input))
	for key, value := range input {
		result[key] = value
	}
	return result
}

func (p *securityContextProcessor) ackInventories(keys []securityContextInventoryKey) {
	if len(keys) == 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, key := range keys {
		assembly := p.assemblies[key]
		if assembly == nil || !assembly.completed {
			continue
		}
		state := p.objects[key.objectKey]
		if state == nil {
			state = &securityContextObjectState{
				lastUpdate: p.now(),
			}
			p.objects[key.objectKey] = state
		}
		state.observedAt = assembly.observedAt
		state.observedKey = key.observedKey
		state.deliveredDigest = assembly.mergedDigest
		state.deliveredInventory = true
		state.lastUpdate = p.now()
		p.recalculateObjectSizeLocked(state)
		p.removeAssemblyLocked(key, "acknowledged")
		for oldKey := range p.assemblies {
			if oldKey.objectKey == key.objectKey && p.assemblies[oldKey].observedAt.Before(assembly.observedAt) {
				p.removeAssemblyLocked(oldKey, "superseded")
			}
		}
		p.enforceObjectLimitsLocked(key.objectKey)
	}
	p.updateCacheMetricsLocked()
}

func (p *securityContextProcessor) releaseInventories(keys []securityContextInventoryKey) {
	if len(keys) == 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, key := range keys {
		if assembly := p.assemblies[key]; assembly != nil && assembly.completed {
			assembly.inFlight = false
		}
	}
}

func (p *securityContextProcessor) storePendingInventory(
	key securityContextInventoryKey,
	pt *point.Point,
	payloadBytes int,
) (*point.Point, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	assembly := p.assemblies[key]
	if assembly == nil || !assembly.completed {
		return nil, fmt.Errorf("%w: completed inventory state is missing", errSecurityContextInvalidInventory)
	}
	if !p.ensureAssemblyCapacityLocked(payloadBytes, &key, false) {
		p.removeAssemblyLocked(key, "capacity")
		p.updateCacheMetricsLocked()
		return nil, fmt.Errorf("%w: cache capacity exhausted", errSecurityContextInvalidInventory)
	}

	assembly.pendingPoint = pt
	assembly.pendingBytes = payloadBytes
	p.assemblySize += payloadBytes
	// Completed assemblies only need the canonical parts for duplicate detection.
	// Release the decoded documents so the retry state does not retain another
	// full object graph in addition to the point payload.
	assembly.parts = nil
	claimed := p.claimInventoryLocked(key)
	p.updateCacheMetricsLocked()
	return claimed, nil
}

func (p *securityContextProcessor) claimInventory(key securityContextInventoryKey) *point.Point {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.claimInventoryLocked(key)
}

func (p *securityContextProcessor) claimInventoryLocked(key securityContextInventoryKey) *point.Point {
	assembly := p.assemblies[key]
	if assembly == nil || !assembly.completed || assembly.pendingPoint == nil || assembly.inFlight {
		return nil
	}
	for otherKey, other := range p.assemblies {
		if otherKey == key || otherKey.objectKey != key.objectKey || !other.completed || other.pendingPoint == nil {
			continue
		}
		if other.inFlight || other.observedAt.Before(assembly.observedAt) {
			return nil
		}
	}
	assembly.inFlight = true
	return assembly.pendingPoint
}

func (p *securityContextProcessor) claimPendingInventories() ([]securityContextInventoryKey, []*point.Point) {
	p.mu.Lock()
	defer p.mu.Unlock()
	type pendingInventory struct {
		key        securityContextInventoryKey
		observedAt time.Time
	}
	pending := make([]pendingInventory, 0)
	for key, assembly := range p.assemblies {
		if !assembly.completed || assembly.pendingPoint == nil || assembly.inFlight {
			continue
		}
		pending = append(pending, pendingInventory{key: key, observedAt: assembly.observedAt})
	}
	sort.Slice(pending, func(first, second int) bool {
		if pending[first].key.objectKey != pending[second].key.objectKey {
			return pending[first].key.objectKey < pending[second].key.objectKey
		}
		if !pending[first].observedAt.Equal(pending[second].observedAt) {
			return pending[first].observedAt.Before(pending[second].observedAt)
		}
		return pending[first].key.observedKey < pending[second].key.observedKey
	})
	keys := make([]securityContextInventoryKey, 0, len(pending))
	points := make([]*point.Point, 0, len(pending))
	for _, inventory := range pending {
		pt := p.claimInventoryLocked(inventory.key)
		if pt == nil {
			continue
		}
		keys = append(keys, inventory.key)
		points = append(points, pt)
	}
	return keys, points
}

func (p *securityContextProcessor) prune() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pruneLocked(p.now())
}

func (p *securityContextProcessor) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	assemblyCount := len(p.assemblies)
	objectCount := len(p.objects)
	p.assemblies = make(map[securityContextInventoryKey]*securityContextAssembly)
	p.objects = make(map[string]*securityContextObjectState)
	p.assemblySize = 0
	p.objectSize = 0
	p.updateCacheMetricsLocked()
	if assemblyCount > 0 || objectCount > 0 {
		log.Infof("clear Beacon security cache on shutdown: assemblies=%d objects=%d", assemblyCount, objectCount)
	}
}

func (p *securityContextProcessor) pruneLocked(now time.Time) {
	for key, assembly := range p.assemblies {
		if !assembly.completed && now.Sub(assembly.lastSeen) > p.limits.cacheTTL {
			p.removeAssemblyLocked(key, "expired")
		}
	}
	for key, state := range p.objects {
		if now.Sub(state.lastUpdate) > p.limits.objectTTL {
			p.removeObjectLocked(key, "object_expired")
		}
	}
	p.updateCacheMetricsLocked()
}

func (p *securityContextProcessor) ensureAssemblyCapacityLocked(incoming int, preserveKey *securityContextInventoryKey, creating bool) bool {
	if creating {
		for len(p.assemblies) >= p.limits.maxAssemblies {
			key, ok := p.oldestIncompleteAssemblyLocked(nil)
			if !ok {
				return false
			}
			p.removeAssemblyLocked(key, "capacity")
		}
	}

	for p.assemblySize+p.objectSize+incoming > p.limits.maxCacheSize {
		key, ok := p.oldestIncompleteAssemblyLocked(preserveKey)
		if !ok {
			objectKey := p.oldestObjectLocked("")
			if objectKey == "" {
				return false
			}
			p.removeObjectLocked(objectKey, "object_capacity")
			continue
		}
		p.removeAssemblyLocked(key, "capacity")
	}
	return true
}

func (p *securityContextProcessor) enforceObjectLimitsLocked(preserveKey string) {
	for len(p.objects) > p.limits.maxObjects || p.assemblySize+p.objectSize > p.limits.maxCacheSize {
		key := p.oldestObjectLocked(preserveKey)
		if key == "" {
			break
		}
		p.removeObjectLocked(key, "object_capacity")
	}
	p.updateCacheMetricsLocked()
}

func (p *securityContextProcessor) oldestIncompleteAssemblyLocked(excludeKey *securityContextInventoryKey) (securityContextInventoryKey, bool) {
	var oldestKey securityContextInventoryKey
	var oldest time.Time
	found := false
	for key, assembly := range p.assemblies {
		if excludeKey != nil && key == *excludeKey {
			continue
		}
		if assembly.completed {
			continue
		}
		if !found || assembly.firstSeen.Before(oldest) {
			oldestKey = key
			oldest = assembly.firstSeen
			found = true
		}
	}
	return oldestKey, found
}

func (p *securityContextProcessor) oldestObjectLocked(excludeKey string) string {
	oldestKey := ""
	var oldest time.Time
	for key, state := range p.objects {
		if key == excludeKey {
			continue
		}
		if oldestKey == "" || state.lastUpdate.Before(oldest) {
			oldestKey = key
			oldest = state.lastUpdate
		}
	}
	return oldestKey
}

func (p *securityContextProcessor) removeAssemblyLocked(key securityContextInventoryKey, reason string) {
	if assembly := p.assemblies[key]; assembly != nil {
		totalBytes := assembly.bytes + assembly.pendingBytes
		p.assemblySize -= totalBytes
		delete(p.assemblies, key)
		securityContextCacheEvents.WithLabelValues(reason).Inc()
		if reason == "acknowledged" || reason == "duplicate_delivered" {
			log.Debugf("remove delivered Beacon security inventory: reason=%s observed_at=%s parts=%d bytes=%d", reason, key.observedKey, assembly.partCount, totalBytes)
		} else {
			log.Warnf("remove Beacon security inventory: reason=%s observed_at=%s parts=%d bytes=%d", reason, key.observedKey, assembly.partCount, totalBytes)
		}
	}
}

func (p *securityContextProcessor) removeObjectLocked(key, reason string) {
	if state := p.objects[key]; state != nil {
		p.objectSize -= state.bytes
		delete(p.objects, key)
		securityContextCacheEvents.WithLabelValues(reason).Inc()
		if reason == "object_capacity" {
			log.Warnf("remove Beacon security object state: reason=%s bytes=%d", reason, state.bytes)
		} else {
			log.Infof("remove Beacon security object state: reason=%s bytes=%d", reason, state.bytes)
		}
	}
}

func (p *securityContextProcessor) updateCacheMetricsLocked() {
	securityContextCacheEntries.WithLabelValues("assembly").Set(float64(len(p.assemblies)))
	securityContextCacheEntries.WithLabelValues("object").Set(float64(len(p.objects)))
	securityContextCacheBytes.WithLabelValues("assembly").Set(float64(p.assemblySize))
	securityContextCacheBytes.WithLabelValues("object").Set(float64(p.objectSize))
}

func securityContextInventoryMetadataField(field string) bool {
	switch field {
	case "source", "schema_version", "event_name", "instance_id", "observed_at", "started_at", "uptime_ms":
		return true
	default:
		return false
	}
}
