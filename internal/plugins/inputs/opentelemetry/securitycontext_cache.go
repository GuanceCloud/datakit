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
	"sync"
	"time"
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

type securityContextInventoryPartData struct {
	canonical []byte
	eventID   string
}

type securityContextAssembly struct {
	partCount    int
	partData     map[int]securityContextInventoryPartData
	bytes        int
	firstSeen    time.Time
	lastSeen     time.Time
	mergedDigest [sha256.Size]byte
	observedAt   time.Time
}

type securityContextProcessor struct {
	mu sync.Mutex

	feeding      map[string]chan struct{}
	assemblies   map[securityContextInventoryKey]*securityContextAssembly
	objects      map[string]*securityContextObjectState
	assemblySize int
	objectSize   int
	limits       securityContextLimits
	now          func() time.Time
}

func newSecurityContextProcessor() *securityContextProcessor {
	return &securityContextProcessor{
		feeding:    make(map[string]chan struct{}),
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

// addInventoryPart reassembles multipart inventory records. It returns the
// merged record and its cache key once all parts have arrived, or nil when the
// part was buffered, duplicated, stale, or already delivered.
func (p *securityContextProcessor) addInventoryPart(record *securityContextRecord, objectKey string) (*securityContextRecord, *securityContextInventoryKey, error) {
	envelope := record.envelope
	partIndex, partCount := 0, 1
	if envelope.PartIndex != nil {
		partIndex, partCount = *envelope.PartIndex, *envelope.PartCount
	}
	if partCount > p.limits.maxParts {
		return nil, nil, fmt.Errorf("%w: inventory exceeds part limit", errSecurityContextInvalidInventory)
	}
	if len(record.canonical) > p.limits.maxInventorySize {
		return nil, nil, fmt.Errorf("%w: inventory part exceeds byte limit", errSecurityContextInvalidInventory)
	}

	partBytes := len(record.canonical) + len(record.eventID)
	key := securityContextInventoryKey{objectKey: objectKey, observedKey: record.timestamp.Format(time.RFC3339Nano)}
	now := p.now()
	p.pruneLocked(now)
	if state := p.objects[objectKey]; state != nil && state.deliveredInventory && record.timestamp.Before(state.observedAt) {
		securityContextCacheEvents.WithLabelValues("stale").Inc()
		return nil, nil, nil
	}

	assembly := p.assemblies[key]
	if assembly == nil {
		if !p.ensureAssemblyCapacityLocked(partBytes, nil, true) {
			return nil, nil, fmt.Errorf("%w: cache capacity exhausted", errSecurityContextInvalidInventory)
		}
		assembly = &securityContextAssembly{
			partCount:  partCount,
			partData:   make(map[int]securityContextInventoryPartData),
			firstSeen:  now,
			observedAt: record.timestamp,
		}
		p.assemblies[key] = assembly
		securityContextCacheEvents.WithLabelValues("created").Inc()
	}
	if assembly.partCount != partCount || !assembly.observedAt.Equal(record.timestamp) {
		p.removeAssemblyLocked(key, "conflict")
		return nil, nil, fmt.Errorf("%w: inventory metadata conflict", errSecurityContextInvalidInventory)
	}
	if previous, exists := assembly.partData[partIndex]; exists {
		if previous.eventID != record.eventID || !bytes.Equal(previous.canonical, record.canonical) {
			p.removeAssemblyLocked(key, "conflict")
			return nil, nil, fmt.Errorf("%w: conflicting duplicate part %d", errSecurityContextInvalidInventory, partIndex)
		}
		securityContextCacheEvents.WithLabelValues("duplicate").Inc()
	} else {
		if assembly.bytes+partBytes > p.limits.maxInventorySize {
			p.removeAssemblyLocked(key, "inventory_too_large")
			return nil, nil, fmt.Errorf("%w: inventory exceeds byte limit", errSecurityContextInvalidInventory)
		}
		if !p.ensureAssemblyCapacityLocked(partBytes, &key, false) {
			p.removeAssemblyLocked(key, "capacity")
			return nil, nil, fmt.Errorf("%w: cache capacity exhausted", errSecurityContextInvalidInventory)
		}
		assembly.partData[partIndex] = securityContextInventoryPartData{canonical: record.canonical, eventID: record.eventID}
		assembly.bytes += partBytes
		p.assemblySize += partBytes
	}
	assembly.lastSeen = now
	if len(assembly.partData) != assembly.partCount {
		p.updateCacheMetricsLocked()
		return nil, nil, nil
	}

	var base map[string]any
	allDependencies := make([]any, 0)
	ids := make([]string, assembly.partCount)
	for index := 0; index < assembly.partCount; index++ {
		ids[index] = assembly.partData[index].eventID
		part := record.document
		if index != partIndex {
			var err error
			part, err = decodeSecurityContextDocument(string(assembly.partData[index].canonical))
			if err != nil {
				p.removeAssemblyLocked(key, "invalid_part")
				return nil, nil, err
			}
		}
		if index == 0 {
			base = cloneSecurityContextDocument(part)
		}
		partDependencies, partOK := part["dependencies"].([]any)
		if !partOK {
			p.removeAssemblyLocked(key, "invalid_part")
			return nil, nil, fmt.Errorf("%w: dependencies missing from part %d", errSecurityContextInvalidInventory, index)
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
				return nil, nil, fmt.Errorf("%w: inconsistent inventory metadata", errSecurityContextInvalidInventory)
			}
		}
	}
	base["dependencies"] = allDependencies
	delete(base, "part_index")
	delete(base, "part_count")
	canonical, err := json.Marshal(base)
	if err != nil {
		p.removeAssemblyLocked(key, "marshal_failed")
		return nil, nil, fmt.Errorf("%w: merge inventory: %v", errSecurityContextInvalidInventory, err)
	}
	if len(canonical) > p.limits.maxInventorySize {
		p.removeAssemblyLocked(key, "inventory_too_large")
		return nil, nil, fmt.Errorf("%w: merged inventory exceeds byte limit", errSecurityContextInvalidInventory)
	}
	encodedIDs, err := json.Marshal(ids)
	if err != nil {
		p.removeAssemblyLocked(key, "marshal_failed")
		return nil, nil, err
	}
	digest := sha256.Sum256(append(append([]byte(nil), canonical...), encodedIDs...))
	if state := p.objects[objectKey]; state != nil && state.deliveredInventory && state.observedAt.Equal(record.timestamp) {
		p.removeAssemblyLocked(key, "duplicate_delivered")
		if state.deliveredDigest != digest {
			return nil, nil, fmt.Errorf("%w: delivered inventory has different content", errSecurityContextInvalidInventory)
		}
		return nil, nil, nil
	}

	assembly.mergedDigest = digest
	securityContextCacheEvents.WithLabelValues("completed").Inc()
	p.updateCacheMetricsLocked()
	merged := *record
	merged.document = base
	merged.canonical = canonical
	merged.inventoryIDs = string(encodedIDs)
	merged.envelope.PartIndex = nil
	merged.envelope.PartCount = nil
	return &merged, &key, nil
}

func cloneSecurityContextDocument(input map[string]any) map[string]any {
	result := make(map[string]any, len(input))
	for key, value := range input {
		result[key] = value
	}
	return result
}

// Confirm the delivered timestamp and digest even if the parts expired during Feed.
func (p *securityContextProcessor) ackInventoryLocked(key securityContextInventoryKey, observedAt time.Time, digest [sha256.Size]byte) {
	state := p.objects[key.objectKey]
	if state == nil {
		state = &securityContextObjectState{}
		p.objects[key.objectKey] = state
	}
	state.observedAt = observedAt
	state.observedKey = key.observedKey
	state.deliveredDigest = digest
	state.deliveredInventory = true
	state.lastUpdate = p.now()
	p.recalculateObjectSizeLocked(state)
	p.removeAssemblyLocked(key, "acknowledged")
	p.enforceObjectLimitsLocked(key.objectKey)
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
		if now.Sub(assembly.lastSeen) > p.limits.cacheTTL {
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
			key, ok := p.oldestAssemblyLocked(nil)
			if !ok {
				return false
			}
			p.removeAssemblyLocked(key, "capacity")
		}
	}

	for p.assemblySize+p.objectSize+incoming > p.limits.maxCacheSize {
		key, ok := p.oldestAssemblyLocked(preserveKey)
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

func (p *securityContextProcessor) oldestAssemblyLocked(excludeKey *securityContextInventoryKey) (securityContextInventoryKey, bool) {
	var oldestKey securityContextInventoryKey
	var oldest time.Time
	found := false
	for key, assembly := range p.assemblies {
		if excludeKey != nil && key == *excludeKey {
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
		p.assemblySize -= assembly.bytes
		delete(p.assemblies, key)
		securityContextCacheEvents.WithLabelValues(reason).Inc()
		if reason == "acknowledged" || reason == "duplicate_delivered" {
			log.Debugf("remove delivered Beacon security inventory: reason=%s observed_at=%s parts=%d bytes=%d", reason, key.observedKey, assembly.partCount, assembly.bytes)
		} else {
			log.Warnf("remove Beacon security inventory: reason=%s observed_at=%s parts=%d bytes=%d", reason, key.observedKey, assembly.partCount, assembly.bytes)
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
	case "source", "schema_version", "event_name", "instance_id", "started_at", "uptime_ms":
		return true
	default:
		return false
	}
}
