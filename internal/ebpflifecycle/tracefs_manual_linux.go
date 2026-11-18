// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package ebpflifecycle

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ErrProbeEnabled preserves events still enabled by a tracefs consumer.
var ErrProbeEnabled = errors.New("tracefs probe is enabled")

// InspectProbes inventories all dynamic kprobes/uprobes, regardless of creator.
// It does not infer ownership or prove that an event is unused.
func InspectProbes(ctx context.Context, roots []string) ([]Event, int, error) {
	if len(roots) == 0 {
		roots = traceRoots()
	}
	found := false
	for _, root := range roots {
		for _, name := range []string{"kprobe_events", "uprobe_events"} {
			if _, err := os.Stat(filepath.Join(root, name)); err == nil {
				found = true
			} else if !errors.Is(err, os.ErrNotExist) {
				return nil, 0, err
			}
		}
	}
	if !found {
		return nil, 0, errors.New("tracefs probe controls not found; mount tracefs or specify --tracefs")
	}
	return inventoryWithParser(ctx, roots, parseProbeEvent)
}

// DeleteProbe requires a fresh, in-process inventory record. The caller must
// select an explicit operator-authorized scope and stop its registering tools.
func DeleteProbe(event Event) error {
	if event.controlInfo == nil || !identifier(event.Group) || !identifier(event.Name) {
		return errors.New("deletion requires a valid probe inventory record")
	}
	return removeEvent(event)
}

// ProbeEnabled checks tracefs enablement only. A disabled event can still have
// perf references; the kernel's delete check is retained as the final guard.
func ProbeEnabled(event Event) (bool, error) {
	if event.controlInfo == nil || !identifier(event.Group) || !identifier(event.Name) {
		return false, errors.New("enablement requires a valid probe inventory record")
	}
	b, err := readText(filepath.Join(filepath.Dir(event.Control), "events", event.Group, event.Name, "enable"), 16)
	if err != nil {
		return false, err
	}
	switch strings.TrimSpace(string(b)) {
	case "0":
		return false, nil
	case "1", "0*", "1*":
		// Triggers can keep a soft-disabled event referenced.
		return true, nil
	default:
		return false, fmt.Errorf("unknown enablement for %s", event.ID())
	}
}

type DefinitionCount struct {
	Type   string `json:"type"`
	Kind   string `json:"kind"`
	Target string `json:"target"`
	Count  int    `json:"count"`
}

type DefinitionStatistics struct {
	Repeated int               `json:"repeated_targets"`
	Extra    int               `json:"extra_definitions"`
	Omitted  int               `json:"omitted_definitions"`
	Top      []DefinitionCount `json:"top"`
}

// SummarizeDefinitions ignores generated group/event names, retaining kind,
// capacity, printed target and fetch arguments. Equal definitions are a clue,
// not proof of an orphan or even an identical inode behind procfs path aliases.
func SummarizeDefinitions(events []Event) DefinitionStatistics {
	const maxDefinitions = 8192
	counts := make(map[definitionKey]int)
	var result DefinitionStatistics
	for _, event := range events {
		key, ok := probeDefinition(event)
		if !ok {
			continue
		}
		if _, known := counts[key]; !known && len(counts) >= maxDefinitions {
			result.Omitted++
			continue
		}
		counts[key]++
	}
	for key, count := range counts {
		if count < 2 {
			continue
		}
		result.Repeated++
		result.Extra += count - 1
		result.Top = append(result.Top, DefinitionCount{key.control, key.kind, key.target, count})
	}
	sort.Slice(result.Top, func(i, j int) bool {
		a, b := result.Top[i], result.Top[j]
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		if a.Type != b.Type {
			return a.Type < b.Type
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Target < b.Target
	})
	if len(result.Top) > 10 {
		result.Top = result.Top[:10]
	}
	return result
}
