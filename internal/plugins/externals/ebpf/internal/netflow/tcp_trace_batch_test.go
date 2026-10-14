//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package netflow

import (
	"errors"
	"testing"
)

func TestLifecycleBatchPreservesReusedSocketGenerations(t *testing.T) {
	first, _ := testFlow(9, 100, 40000, 80)
	second, _ := testFlow(9, 300, 40001, 80)
	source := &tcpTraceSource{maxEntries: 10, cutoff: 400, history: map[flowKey]tcpTraceEvidence{}, pending: []tcpTraceEvent{
		{Socket: 9, Time: 150, State: 1}, {Socket: 9, Time: 200, Destroy: true}, {Socket: 9, Time: 250, State: 1}, {Socket: 9, Time: 350, State: 8},
	}}
	source.beginDrain()
	source.deferSnapshot(second, flowSnapshot{})
	source.deferSnapshot(first, flowSnapshot{})
	visited := 0
	err := source.finishDrain(func(key flowKey, raw flowSnapshot) error {
		visited++
		got := source.merge(key, raw)
		if key == first && got.Destroy != 200 {
			t.Fatal("old generation not finalized")
		}
		if key == second && (got.Destroy != 0 || got.Diagnostics.State != 8) {
			t.Fatal("new generation inherited old lifecycle")
		}
		return nil
	})
	if err != nil || visited != 2 || len(source.history[first].Events) != 2 || len(source.history[second].Events) != 1 {
		t.Fatal("transition gap crossed generations")
	}
}
func TestLifecycleBatchFailureRetainsEventsAndBusyIdentity(t *testing.T) {
	key, _ := testFlow(9, 100, 40000, 80)
	source := &tcpTraceSource{maxEntries: 10, cutoff: 400, history: map[flowKey]tcpTraceEvidence{}, pending: []tcpTraceEvent{{Socket: 9, Time: 200, Destroy: true}}}
	source.beginDrain()
	source.trackIdentity(key)
	source.releaseSnapshots()
	if len(source.pending) != 1 {
		t.Fatal("failed scan discarded perf evidence")
	}
	source.beginDrain()
	source.trackIdentity(key)
	if err := source.finishDrain(func(flowKey, flowSnapshot) error { t.Fatal("busy row staged"); return nil }); err != nil {
		t.Fatal(err)
	}
	if source.merge(key, flowSnapshot{}).Destroy != 200 {
		t.Fatal("busy writer lost lifecycle evidence")
	}
	source.releaseSnapshots()
	source.pending = []tcpTraceEvent{{Socket: 9, Time: 220, State: 7}}
	source.beginDrain()
	source.deferSnapshot(key, flowSnapshot{})
	if err := source.finishDrain(func(flowKey, flowSnapshot) error { return errors.New("admission") }); err == nil {
		t.Fatal("admission failure hidden")
	}
	if len(source.pending) != 0 {
		t.Fatal("committed evidence would replay after projection failure")
	}
}
