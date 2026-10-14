// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package exporter

import "sync"

// StateMetrics owns one instance's contribution to existing aggregate gauges.
// Close releases it when an interface/namespace worker disappears.
type StateMetrics struct {
	mu         sync.Mutex
	caches     map[[2]string]int
	aggregates map[string]int
	closed     bool
}

func NewStateMetrics() *StateMetrics {
	return &StateMetrics{caches: make(map[[2]string]int), aggregates: make(map[string]int)}
}

func (m *StateMetrics) Cache(component, cache string, entries int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	key := [2]string{component, cache}
	entries = max(0, entries)
	eCacheEntriesVec.WithLabelValues(component, cache).Add(float64(entries - m.caches[key]))
	m.caches[key] = entries
}

func (m *StateMetrics) Aggregate(component string, entries int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	entries = max(0, entries)
	eAggEntriesVec.WithLabelValues(component).Add(float64(entries - m.aggregates[component]))
	m.aggregates[component] = entries
}

func (m *StateMetrics) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	m.closed = true
	for key, entries := range m.caches {
		eCacheEntriesVec.WithLabelValues(key[0], key[1]).Add(-float64(entries))
	}
	for component, entries := range m.aggregates {
		eAggEntriesVec.WithLabelValues(component).Add(-float64(entries))
	}
	m.caches, m.aggregates = nil, nil
}
