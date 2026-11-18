// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package ebpflifecycle

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStatisticsIgnoreNamesButPreserveProbeSemantics(t *testing.T) {
	var events []Event
	for _, row := range []struct{ file, line string }{
		{"kprobe_events", "r128:dknf_1_0123456789abcdef/a tcp_recvmsg"},
		{"kprobe_events", "r128:foreign_profiler/a tcp_recvmsg"},
		{"kprobe_events", "r128:ebpf_0123456789abcdef/b tcp_recvmsg"},
		{"kprobe_events", "r4096:foreign_profiler/c tcp_recvmsg"},
		{"kprobe_events", "p:foreign_profiler/d tcp_recvmsg"},
		{"uprobe_events", "p:foreign_profiler/e /lib/libssl.so:0x100"},
		{"uprobe_events", "p:other_profiler/f /lib/libssl.so:0x100"},
		{"uprobe_events", "p:other_profiler/g /lib/libssl.so:0x200"},
	} {
		event, ok := parseProbeEvent(row.file, row.line)
		if !ok {
			t.Fatal(row)
		}
		events = append(events, event)
	}
	stats := SummarizeDefinitions(events)
	if stats.Repeated != 2 || stats.Extra != 3 || stats.Omitted != 0 || len(stats.Top) != 2 || stats.Top[0].Count != 3 {
		t.Fatalf("grouping changed probe semantics: %+v", stats)
	}
}

func TestStatisticsBoundedForManyUniqueDefinitions(t *testing.T) {
	var events []Event
	for i := range 40000 {
		events = append(events, Event{Control: "kprobe_events", Definition: fmt.Sprintf("p:foreign_tool/a symbol_%d", i)})
	}
	stats := SummarizeDefinitions(events)
	if stats.Omitted != 40000-8192 || stats.Extra != 0 || stats.Repeated != 0 {
		t.Fatal(stats)
	}
}

func TestGenericInventoryDoesNotExpandAutomaticDKOwnership(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "kprobe_events"), []byte("p:foreign_tool/probe tcp_recvmsg\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	all, _, err := InspectProbes(context.Background(), []string{root, root})
	if err != nil || len(all) != 1 {
		t.Fatal(all, err)
	}
	dk, _, err := inventory(context.Background(), []string{root})
	if err != nil || len(dk) != 0 {
		t.Fatal("generic inventory expanded automatic cleanup", dk, err)
	}
	if err := DeleteProbe(Event{Control: all[0].Control, Group: "foreign_tool", Name: "bad\n-:other/probe"}); err == nil {
		t.Fatal("forged/injected deletion accepted")
	}
}

func TestProbeEnablementPreservesTriggerReferences(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, filepath.Join(root, "kprobe_events"), "p:foreign_tool/probe tcp_recvmsg\n")
	events, _, err := InspectProbes(context.Background(), []string{root})
	if err != nil || len(events) != 1 {
		t.Fatal(events, err)
	}
	for _, state := range []string{"0", "0*", "1", "1*"} {
		writeFixture(t, filepath.Join(root, "events/foreign_tool/probe/enable"), state+"\n")
		protected, err := ProbeEnabled(events[0])
		if err != nil || protected != (state != "0") {
			t.Fatalf("enable=%s: protected=%v error=%v", state, protected, err)
		}
	}
}

func TestLargeDuplicateCountNeverAuthorizesGenericDeletion(t *testing.T) {
	root := t.TempDir()
	var definitions strings.Builder
	for i := range 4096 {
		fmt.Fprintf(&definitions, "p:ebpf_%016x/probe tcp_recvmsg\n", i)
	}
	writeFixture(t, filepath.Join(root, "kprobe_events"), definitions.String())
	report, err := recoverEvents(context.Background(), Options{Apply: true}, &processView{}, []string{root}, func(Event) error { t.Fatal("duplicate count authorized deletion"); return nil })
	if err != nil || report.Ambiguous != 4096 || report.Extra != 4095 || report.Selected != 0 {
		t.Fatal(report, err)
	}
}
