// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package profile

import (
	"bytes"
	"compress/gzip"
	"container/list"
	"fmt"
	"io"
	"sync"

	pprofile "github.com/google/pprof/profile"
	"google.golang.org/protobuf/encoding/protowire"
)

const (
	maxKubernetesProfileDecodedSize = 8 * MiB
	defaultKubernetesProfileFields  = 1000000
	maxKubernetesProfileMemory      = 64 * MiB
	defaultKubernetesDeltaCacheMB   = 32
	profileDeltaEntryOverhead       = 256

	// Conservative 64-bit allocation weights, including container growth and
	// decoder lookup tables. Keep these aligned with the vendored decoder.
	profileSampleMemory    = 192
	profileSymbolMemory    = 256
	profileMappingMemory   = 320
	profileValueTypeMemory = 64
	profileStringMemory    = 64
	profileLineMemory      = 48
	profileLabelMemory     = 1024
	profileValueMemory     = 16
	profileReferenceMemory = 24
	profileCommentMemory   = 48
	profileBaseMemory      = 1024
)

type profileDeltaKey struct {
	owner *GoProfiler
	kind  string
}

type profileDeltaEntry struct {
	key  profileDeltaKey
	data []byte
}

type profileDeltaCache struct {
	mu      sync.Mutex
	limit   int64
	used    int64
	entries map[profileDeltaKey]*list.Element
	order   *list.List
}

func newProfileDeltaCache(limit int64) *profileDeltaCache {
	return &profileDeltaCache{limit: limit, entries: make(map[profileDeltaKey]*list.Element), order: list.New()}
}

func (cache *profileDeltaCache) remove(element *list.Element) []byte {
	entry := element.Value.(profileDeltaEntry)
	delete(cache.entries, entry.key)
	cache.order.Remove(element)
	cache.used -= int64(cap(entry.data)) + profileDeltaEntryOverhead
	return entry.data
}

// exchange takes ownership of data; callers must not modify its backing array.
func (cache *profileDeltaCache) exchange(owner *GoProfiler, kind string, data []byte) []byte {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if owner.deltaClosed {
		return nil
	}
	key := profileDeltaKey{owner: owner, kind: kind}
	var previous []byte
	if element := cache.entries[key]; element != nil {
		previous = cache.remove(element)
	}
	size := int64(cap(data)) + profileDeltaEntryOverhead
	if size > cache.limit {
		observeKubernetesProfileSkipped("delta_cache_limit")
		return nil
	}
	for cache.used+size > cache.limit {
		cache.remove(cache.order.Front())
		observeKubernetesProfileSkipped("delta_cache_evicted")
	}
	cache.entries[key] = cache.order.PushBack(profileDeltaEntry{key: key, data: data})
	cache.used += size
	return previous
}

func (cache *profileDeltaCache) release(owner *GoProfiler) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	owner.deltaClosed = true
	for kind := range profileConfigMap {
		if element := cache.entries[profileDeltaKey{owner: owner, kind: kind}]; element != nil {
			cache.remove(element)
		}
	}
}

func parseBoundedProfile(data []byte, bodyLimit int64, fieldLimit int) (*pprofile.Profile, []byte, error) {
	if fieldLimit == 0 {
		fieldLimit = defaultKubernetesProfileFields
	}
	if fieldLimit < 1 || fieldLimit > maxKubernetesProfileDecodedSize {
		return nil, nil, fmt.Errorf("max_profile_fields must be between 1 and %d", maxKubernetesProfileDecodedSize)
	}
	limit := int64(maxKubernetesProfileDecodedSize)
	if bodyLimit < limit {
		limit = bodyLimit
	}
	if len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b {
		reader, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, nil, fmt.Errorf("invalid gzip profile")
		}
		decoded, readErr := io.ReadAll(io.LimitReader(reader, limit+1))
		closeErr := reader.Close()
		if readErr != nil || closeErr != nil {
			return nil, nil, fmt.Errorf("cannot decompress profile")
		}
		data = decoded
	}
	if int64(len(data)) > limit {
		return nil, nil, fmt.Errorf("decompressed profile exceeds %d bytes", limit)
	}
	budget := profileWireBudget{fields: fieldLimit, memory: maxKubernetesProfileMemory - int64(len(data)) - profileBaseMemory}
	if err := budget.check(data, "profile"); err != nil {
		return nil, nil, fmt.Errorf("%w (limit=%d consumed=%d decoded_bytes=%d memory_limit=%d estimated_bytes=%d)",
			err, fieldLimit, fieldLimit-budget.fields, len(data), maxKubernetesProfileMemory, maxKubernetesProfileMemory-budget.memory)
	}
	parsed, err := pprofile.ParseUncompressed(data)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid protobuf profile")
	}
	if err := parsed.CheckValid(); err != nil || len(parsed.SampleType) == 0 {
		return nil, nil, fmt.Errorf("invalid profile structure")
	}
	if !profileExpansionWithinLimit(parsed, len(data), maxKubernetesProfileMemory) {
		return nil, nil, fmt.Errorf("profile exceeds expanded sample budget (limit_bytes=%d field_limit=%d consumed=%d decoded_bytes=%d estimated_parse_bytes=%d)",
			maxKubernetesProfileMemory, fieldLimit, fieldLimit-budget.fields, len(data), maxKubernetesProfileMemory-budget.memory)
	}
	log.Debugf("Kubernetes profile parsed: limit=%d consumed=%d decoded_bytes=%d estimated_bytes=%d",
		fieldLimit, fieldLimit-budget.fields, len(data), maxKubernetesProfileMemory-budget.memory)
	return parsed, data, nil
}

func profileExpansionWithinLimit(parsed *pprofile.Profile, decodedBytes int, limit int64) bool {
	// All symbol string payloads fit within decodedBytes, even when different
	// functions share a filename. Charge metadata once, references and labels
	// per sample: merge keys copy labels but reuse canonical symbol metadata.
	limit -= int64(decodedBytes) + profileBaseMemory
	limit -= int64(len(parsed.Function))*profileSymbolMemory + int64(len(parsed.Mapping))*profileMappingMemory
	for _, location := range parsed.Location {
		limit -= profileSymbolMemory + int64(len(location.Line))*profileLineMemory
		if limit < 0 {
			return false
		}
	}
	for _, sample := range parsed.Sample {
		limit -= profileSampleMemory + int64(len(sample.Value))*profileValueMemory + int64(len(sample.Location))*profileReferenceMemory
		for key, values := range sample.Label {
			for _, value := range values {
				limit -= profileLabelMemory + int64(len(key)+len(value))
				if limit < 0 {
					return false
				}
			}
		}
		for key, values := range sample.NumLabel {
			limit -= (profileLabelMemory + int64(len(key))) * int64(len(values))
			if limit < 0 {
				return false
			}
		}
		for key, values := range sample.NumUnit {
			for _, value := range values {
				limit -= int64(len(key) + len(value))
				if limit < 0 {
					return false
				}
			}
		}
		if limit < 0 {
			return false
		}
	}
	return limit >= 0
}

// Weights conservatively account for 64-bit object headers, slice growth,
// temporary decoder indexes and ID maps. Label records reserve map buckets and
// padding for numeric units. This is a resource estimate, not an RSS cap.
type profileWireBudget struct {
	fields int
	memory int64
}

func (budget *profileWireBudget) check(data []byte, message string) error {
	for len(data) > 0 {
		field, wireType, tagSize := protowire.ConsumeTag(data)
		if tagSize < 0 {
			return fmt.Errorf("invalid profile field")
		}
		data = data[tagSize:]
		if wireType == protowire.StartGroupType || wireType == protowire.EndGroupType {
			return fmt.Errorf("invalid profile wire type")
		}
		fieldSize := protowire.ConsumeFieldValue(field, wireType, data)
		if fieldSize < 0 {
			return fmt.Errorf("invalid profile field value")
		}
		budget.fields--
		var payload []byte
		if wireType == protowire.BytesType {
			var consumed int
			payload, consumed = protowire.ConsumeBytes(data)
			if consumed < 0 {
				return fmt.Errorf("invalid profile field length")
			}
		}
		if err := budget.charge(message, field, wireType, payload); err != nil {
			return err
		}
		if budget.fields < 0 {
			return fmt.Errorf("profile exceeds parsing budget")
		}
		if wireType == protowire.BytesType {
			nested := ""
			switch {
			case message == "profile" && field == 2:
				nested = "sample"
			case message == "profile" && field == 4:
				nested = "location"
			case message == "profile" && (field == 1 || field == 3 || field == 5 || field == 11),
				message == "sample" && field == 3, message == "location" && field == 4:
				nested = "leaf"
			}
			if nested != "" {
				if err := budget.check(payload, nested); err != nil {
					return err
				}
			}
		}
		data = data[fieldSize:]
	}
	return nil
}

func (budget *profileWireBudget) charge(message string, field protowire.Number, wireType protowire.Type, payload []byte) error {
	var cost int64
	switch {
	case message == "profile" && (field == 1 || field == 11):
		cost = profileValueTypeMemory
	case message == "profile" && field == 2:
		cost = profileSampleMemory
	case message == "profile" && field == 3:
		cost = profileMappingMemory
	case message == "profile" && (field == 4 || field == 5):
		cost = profileSymbolMemory
	case message == "profile" && field == 6:
		cost = profileStringMemory + int64(len(payload))
	case message == "sample" && field == 3:
		cost = profileLabelMemory
	case message == "location" && field == 4:
		cost = profileLineMemory
	case message == "sample" && (field == 1 || field == 2), message == "profile" && field == 13:
		count := int64(1)
		if wireType == protowire.BytesType {
			// Preserve the existing byte-based complexity accounting, but count
			// actual elements for the allocation estimate (varints use 1-10 bytes).
			budget.fields -= len(payload)
			if budget.fields < 0 {
				return fmt.Errorf("profile exceeds parsing budget")
			}
			count = 0
			for len(payload) > 0 {
				_, size := protowire.ConsumeVarint(payload)
				if size < 0 {
					return fmt.Errorf("invalid packed profile value")
				}
				payload = payload[size:]
				count++
			}
		}
		cost = count * profileValueMemory
		if message == "sample" && field == 1 {
			cost = count * profileReferenceMemory
		}
		if message == "profile" {
			cost = count * profileCommentMemory // decoded indices and comment string headers
		}
	}
	budget.memory -= cost
	if budget.memory < 0 {
		return fmt.Errorf("profile exceeds parsed memory budget")
	}
	return nil
}
