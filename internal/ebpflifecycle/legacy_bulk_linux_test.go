// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package ebpflifecycle

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func bulkEvents(t *testing.T, count int, kind, symbol string) []Event {
	t.Helper()
	var events []Event
	for i := range count {
		line := fmt.Sprintf("%s:ebpf_%016x/%s %s", kind, i, symbol, symbol)
		event, ok := classify("/trace/kprobe_events", line)
		if !ok {
			t.Fatal(line)
		}
		events = append(events, event)
	}
	return events
}

func TestBulkLegacyThresholdAndHistoricalSignature(t *testing.T) {
	for _, count := range []int{199, 200, 201, 999, 1000, 40000} {
		events := bulkEvents(t, count, "r128", "tcp_recvmsg")
		selected, total := bulkLegacyDefinitions(events, DefaultLegacyProbeThreshold)
		want := 0
		if count >= DefaultLegacyProbeThreshold {
			want = count
		}
		if total != want || len(selected) != want {
			t.Fatalf("count=%d selected=%d total=%d", count, len(selected), total)
		}
		if selected, total := bulkLegacyDefinitions(events, 0); total != 0 || len(selected) != 0 {
			t.Fatal("disabled policy selected ambiguous events")
		}
	}
	for _, line := range []string{
		"p:ebpf_0123456789abcdef/tcp_recvmsg tcp_recvmsg+0",
		"r128:kprobes/r_udp_recvmsg__1 udp_recvmsg+0x0",
		"p:kprobes/p_tcp_close_tcp_close_apiflow_42 tcp_close",
		"p:kprobes/p_sock_commo__42 sock_common_getsockopt",
		"r:kprobes/r_tcp_close_0 tcp_close",
		"p:ebpf_0123456789abcdef/SSL_read /lib/libssl.so:0x123",
		"p:uprobes/p_runtime_execute_hash_42 /proc/123/root/app:0x123",
		"p:uprobes/p_runtime_ex_hash_42 /old/app:0x123",
	} {
		control := "/trace/kprobe_events"
		if strings.Contains(line, " /lib/") || strings.Contains(line, " /proc/") || strings.Contains(line, " /old/") {
			control = "/trace/uprobe_events"
		}
		event, ok := classify(control, line)
		key, _ := probeDefinition(event)
		if !ok || !bulkLegacyCandidate(event, key) {
			t.Fatalf("historical signature lost: %s", line)
		}
	}
}

func TestBulkLegacyTotalPressureDoesNotRequireDuplicateBuckets(t *testing.T) {
	var lowRepeat []Event
	for kind := 1; kind <= 11; kind++ {
		events := bulkEvents(t, 99, fmt.Sprintf("r%d", kind), "tcp_recvmsg")
		for i := range events {
			events[i].Group = fmt.Sprintf("ebpf_%016x", kind*100+i)
		}
		lowRepeat = append(lowRepeat, events...)
	}
	if selected, total := bulkLegacyDefinitions(lowRepeat, 1000); total != 1089 || len(selected) != 1089 {
		t.Fatal("high total spread across definitions did not trigger recovery")
	}
	var unique []Event
	for i := range 1000 {
		line := fmt.Sprintf("p:ebpf_%016x/SSL_read /old/libssl.so:0x%x", i, 4*(i+1))
		event, ok := classify("/trace/uprobe_events", line)
		if !ok {
			t.Fatal(line)
		}
		unique = append(unique, event)
	}
	selected, total := bulkLegacyDefinitions(unique, 1000)
	if total != 1000 || len(selected) != 1000 || SummarizeDefinitions(unique).Extra != 0 {
		t.Fatal("1000 distinct historical definitions must trigger without duplicates")
	}
	for _, mutate := range []func(*Event){
		func(e *Event) { e.Name = "foreign_name" },
		func(e *Event) { e.Definition += " arg=%ax" },
		func(e *Event) { e.Definition = strings.Replace(e.Definition, " tcp_recvmsg", " tcp_recvmsg+8", 1) },
		func(e *Event) { e.Class = Owned },
	} {
		events := bulkEvents(t, 1000, "r128", "tcp_recvmsg")
		for i := range events {
			mutate(&events[i])
		}
		if selected, total := bulkLegacyDefinitions(events, 1000); total != 0 || len(selected) > 0 {
			t.Fatal("SDK name alone authorized deletion")
		}
	}
	events := bulkEvents(t, 1000, "r128", "tcp_recvmsg")
	shared := events[0]
	shared.Group = "ebpf_ffffffffffffffff"
	events = append(events, shared, shared)
	selected, total = bulkLegacyDefinitions(events, 1000)
	if total != 1000 || selected[shared.Control+":"+shared.ID()] {
		t.Fatal("shared event identity counted as independent probe copies")
	}
}

func TestBulkLegacyKernelPolicy(t *testing.T) {
	for _, release := range []string{
		"3.10.0", "3.10.9", "2.6.32-754.el6.x86_64", "3.9.99", "unknown", "4.bad.0", "4.4", "4.4.0.bad",
		"3.10.9.10", "3.10.0.1-123.el7.x86_64", "6.18.54.1.2", "6.18.54.1-rc2",
		"3.11.0-rc1", "3.10.10-rc1", "6.9.0-next-20261118", "3.10.0-custom",
		"3.10.0-122.el7.x86_64", "3.10.0-123.el70.x86_64", "3.10.0-1160.rt56.1.el7.x86_64",
		"3.10.0-1160.el7.custom.x86_64", "3.10.0-1160.el7.aarch64", "3.10.0-999999999999999999.el7.x86_64",
	} {
		if bulkLegacyKernelSupported(release) {
			t.Fatalf("old/unknown deletion semantics accepted: %s", release)
		}
	}
	for _, release := range []string{
		"3.10.10", "3.10.10-dk-recovery-lab", "3.10.108", "3.11.0", "3.16.0", "4.3.99", "4.4.0-040400-generic",
		"4.4.0.1", "4.14.0", "4.18.0", "4.19.0", "5.3.99", "5.4.0", "5.4.250-0504250-generic", "6.8.0-147-generic",
		"6.18.54.1-microsoft-standard-WSL2", "7.0.0",
		"3.10.0-123.el7.x86_64", "3.10.0-327.22.2.el7.x86_64", "3.10.0-957.21.3.el7.x86_64",
		"3.10.0-1160.el7.x86_64", "3.10.0-1160.119.1.el7.x86_64", "3.10.0-1160.119.1.el7_9.x86_64",
	} {
		if !bulkLegacyKernelSupported(release) {
			t.Fatalf("supported kernel rejected: %s", release)
		}
	}
}

func TestBulkLegacyRecoveryStillRequiresCompleteIdleHost(t *testing.T) {
	root := t.TempDir()
	proc, ns := fixtureProc(t)
	var definitions strings.Builder
	for _, event := range bulkEvents(t, 1000, "r128", "tcp_recvmsg") {
		definitions.WriteString(event.Definition + "\n")
	}
	writeFixture(t, filepath.Join(root, "kprobe_events"), definitions.String())
	for _, host := range []string{"", proc} {
		removed := 0
		report, err := recoverEvents(context.Background(), Options{Apply: true, Startup: true, LegacyProbeThreshold: 1000},
			&processView{local: proc, host: host, localNamespace: ns, self: Owner{ns, 10, 1}}, []string{root},
			func(Event) error { removed++; return nil })
		if host == "" && (err != nil || removed != 0 || report.Unknown != 1000) {
			t.Fatalf("incomplete host: %s %v", report, err)
		}
		if host != "" && (err != nil || removed != 1000 || report.AutoLegacy != 1000) {
			t.Fatalf("idle host: %s %v", report, err)
		}
	}
	nsFile := filepath.Join(t.TempDir(), "ns")
	writeFixture(t, nsFile, "namespace")
	fixtureProcess(t, proc, 20, 20, 2, nsFile, "datakit-ebpf")
	report, err := recoverEvents(context.Background(), Options{Apply: true, Startup: true, LegacyProbeThreshold: 1000},
		&processView{local: proc, host: proc, localNamespace: ns, self: Owner{ns, 10, 1}}, []string{root},
		func(Event) error { t.Fatal("another DK collector's candidates removed"); return nil })
	if err != nil || report.Live != 1000 {
		t.Fatalf("live collector: %s %v", report, err)
	}
}
