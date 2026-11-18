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
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func writeFixture(t *testing.T, path, value string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(value), 0o600); err != nil {
		t.Fatal(err)
	}
}

func fixtureProcess(t *testing.T, root string, visible, local uint32, start uint64, nsFile, comm string) Owner {
	t.Helper()
	if visible != 1 {
		if _, err := os.Stat(filepath.Join(root, "1/stat")); os.IsNotExist(err) {
			fixtureProcess(t, root, 1, 1, 1, nsFile, "init")
		}
	}
	base := filepath.Join(root, strconv.FormatUint(uint64(visible), 10))
	fields := make([]string, 20)
	for i := range fields {
		fields[i] = "0"
	}
	fields[0], fields[19] = "S", strconv.FormatUint(start, 10)
	writeFixture(t, filepath.Join(base, "stat"), fmt.Sprintf("%d (a tricky ) process) %s\n", visible, strings.Join(fields, " ")))
	writeFixture(t, filepath.Join(base, "status"), fmt.Sprintf("Name:\t%s\nNSpid:\t%d %d\n", comm, visible, local))
	writeFixture(t, filepath.Join(base, "comm"), comm+"\n")
	writeFixture(t, filepath.Join(base, "cmdline"), "/usr/bin/"+comm+"\x00run\x00")
	if err := os.MkdirAll(filepath.Join(base, "ns"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(nsFile, filepath.Join(base, "ns/pid")); err != nil {
		t.Fatal(err)
	}
	ns, err := namespace(nsFile)
	if err != nil {
		t.Fatal(err)
	}
	return Owner{ns, local, start}
}

func fixtureProc(t *testing.T) (string, uint64) {
	t.Helper()
	root := t.TempDir()
	ns := filepath.Join(t.TempDir(), "namespace")
	writeFixture(t, ns, "namespace")
	owner := fixtureProcess(t, root, 1, 1, 1, ns, "init")
	return root, owner.Namespace
}

func ownerEvent(t *testing.T, owner Owner, component string, i int) string {
	t.Helper()
	prefix, err := owner.Prefix(component)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("r4096:%s_%016x/tcp_recvmsg tcp_recvmsg\n", prefix, i)
}

func TestOwnerRoundTripAndMaximumName(t *testing.T) {
	for _, owner := range []Owner{{123, 1, 9}, {math.MaxUint64, math.MaxUint32, math.MaxUint64}} {
		prefix, err := owner.Prefix("dknf")
		if err != nil {
			t.Fatal(err)
		}
		group := prefix + "_0123456789abcdef"
		if len(group) > 63 {
			t.Fatalf("kernel name limit: %d", len(group))
		}
		got, ok := parseOwner(group)
		if !ok || got != owner {
			t.Fatalf("round trip: %+v %v", got, ok)
		}
	}
	if got, ok := parseOwner("dk1_1_2_3_api_z_0123456789abcdef"); !ok || got != (Owner{1, 2, 3}) {
		t.Fatalf("attachment sequence changed owner: %+v %v", got, ok)
	}
	for _, bad := range []string{
		"dk1_1_1_1_api_123", "dk1_1_0_1_api_0123456789abcdef", "dk1_1_1_0_api_0123456789abcdef",
		"dk1_01_1_1_api_0123456789abcdef", "dk1_1_1_1_api_0_0123456789abcdef", "dk1_1_1_1_api_01_0123456789abcdef",
	} {
		if _, ok := parseOwner(bad); ok {
			t.Fatalf("accepted invalid owner %s", bad)
		}
	}
	if _, err := (Owner{1, 1, 1}).Prefix("api_bad"); err == nil {
		t.Fatal("ambiguous component")
	}
}

func TestReadOwnerAndPIDReuse(t *testing.T) {
	root := t.TempDir()
	nsFile := filepath.Join(t.TempDir(), "ns")
	writeFixture(t, nsFile, "namespace")
	owner := fixtureProcess(t, root, 42, 42, 123, nsFile, "datakit-ebpf")
	actual, err := readOwner(root, "42")
	if err != nil || actual != owner {
		t.Fatalf("read: %+v %v", actual, err)
	}
	v := &processView{local: root, self: owner, localNamespace: owner.Namespace}
	if v.state(owner) != ownerLive {
		t.Fatal("live owner lost")
	}
	old := owner
	old.StartTime--
	if v.state(old) != ownerDead {
		t.Fatal("PID reuse inherited old probes")
	}
	missing := owner
	missing.PID++
	if v.state(missing) != ownerDead {
		t.Fatal("missing owner not dead")
	}
	v.checkProc = func(string) error { return errors.New("restricted process visibility") }
	if v.state(missing) != ownerUnknown || legacyState(v, Event{Class: LegacyDK, Owner: missing}) != ownerUnknown {
		t.Fatal("hidden PID treated as dead")
	}
	if err := os.Remove(filepath.Join(root, "42/stat")); err != nil {
		t.Fatal(err)
	}
	if v.state(owner) != ownerUnknown {
		t.Fatal("incomplete process view treated as dead")
	}
}

func TestCrossNamespaceRecoveryRequiresCompleteHostView(t *testing.T) {
	local, host := t.TempDir(), t.TempDir()
	ns1, ns2 := filepath.Join(t.TempDir(), "ns1"), filepath.Join(t.TempDir(), "ns2")
	writeFixture(t, ns1, "one")
	writeFixture(t, ns2, "two")
	self := fixtureProcess(t, local, 5, 5, 10, ns2, "datakit-ebpf")
	fixtureProcess(t, host, 1, 1, 1, ns1, "init")
	fixtureProcess(t, host, 900, 1, 20, ns2, "datakit-ebpf")
	foreign, err := readScopedOwner(host, "900")
	if err != nil {
		t.Fatal(err)
	}
	v := &processView{local: local, host: host, self: self, localNamespace: self.Namespace}
	if v.state(foreign) != ownerLive {
		t.Fatal("another container's PID 1 was deleted")
	}
	old := foreign
	old.StartTime--
	if v.state(old) != ownerDead {
		t.Fatal("foreign PID reuse not detected")
	}
	v = &processView{local: local, self: self, localNamespace: self.Namespace}
	if v.state(old) != ownerUnknown {
		t.Fatal("cross-namespace absence guessed")
	}
	if err := os.Remove(filepath.Join(host, "900/stat")); err != nil {
		t.Fatal(err)
	}
	v = &processView{local: local, host: host, self: self, localNamespace: self.Namespace}
	if v.state(old) != ownerUnknown {
		t.Fatal("incomplete host scan treated as proof")
	}
}

func TestClassificationCoversLegacyFamiliesAndPreservesOtherTools(t *testing.T) {
	tests := []struct {
		line  string
		class Class
	}{
		{"r4096:dknf_12_0123456789abcdef/tcp_recvmsg tcp_recvmsg", LegacyDK},
		{"r128:dknf_12_n123_0123456789abcdef/tcp_recvmsg tcp_recvmsg", LegacyDK},
		{"r4096:datakit_api_order_0123456789abcdef/tcp_recvmsg tcp_recvmsg", LegacyDK},
		{"r128:ebpf_0123456789abcdef/udp_recvmsg udp_recvmsg", LegacyGeneric},
		{"p:ebpf_0123456789abcdef/tcp_sendmsg tcp_sendmsg", LegacyGeneric},
		{"r:ebpf_0123456789abcdef/readline /bin/bash:0x123", LegacyGeneric},
		{"r:kprobes/r_udp_recvmsg__1 udp_recvmsg", LegacyGeneric},
		{"p:kprobes/p_tcp_close_tcp_close_apiflow_42 tcp_close", LegacyGeneric},
		{"r:kprobes/r_udp_recvmsg_0 udp_recvmsg", LegacyGeneric},
		{"p:uprobes/p_readline__123 /bin/bash:0x123", LegacyGeneric},
		{"p:uprobes/p_SSL_write_2r0hspz0u4u21_42 /lib/libssl.so:0x123", LegacyGeneric},
		{"r:uprobes/r_SSL_read_2r0hspz0u4u21_42 /lib/libssl.so:0x123", LegacyGeneric},
		{"p:uprobes/p_runtime_execute_3a74n6j2l_1 /app/server:0x123", LegacyGeneric},
		{"p:uprobes/p_SSL_write_hash_bad /lib/libssl.so:0x123", ""},
		{"p:uprobes/p_readline_123 /bin/bash:0x123", ""},
		{"r:other/readline /bin/bash:0x123", ""},
		{"r:ebpf_not-a-random-value/tcp_recvmsg tcp_recvmsg", ""},
		{"r4096:dknf_0_0123456789abcdef/tcp_recvmsg tcp_recvmsg", ""},
		{"r:ebpf_0123456789abcdef/../bad tcp_recvmsg", ""},
		{"rBAD:ebpf_0123456789abcdef/tcp_recvmsg tcp_recvmsg", ""},
	}
	for _, tc := range tests {
		event, ok := classify("kprobe_events", tc.line)
		if ok != (tc.class != "") || event.Class != tc.class {
			t.Errorf("%s: %+v %v", tc.line, event, ok)
		}
	}
}

func TestLegacyUIDAndCompatibilityRemnantsRequireExplicitMigration(t *testing.T) {
	root := t.TempDir()
	proc, ns := fixtureProc(t)
	writeFixture(t, filepath.Join(root, "kprobe_events"),
		"p:kprobes/p_tcp_close_tcp_close_apiflow_42 tcp_close\n"+
			"r:kprobes/r_udp_recvmsg_0 udp_recvmsg\n")
	writeFixture(t, filepath.Join(root, "uprobe_events"),
		"p:uprobes/p_SSL_write_2r0hspz0u4u21_42 /lib/libssl.so:0x123\n"+
			"r:uprobes/r_SSL_read_2r0hspz0u4u21_42 /lib/libssl.so:0x123\n"+
			"p:uprobes/p_runtime_execute_3a74n6j2l_1 /app/server:0x123\n")
	for _, migrate := range []bool{false, true} {
		report, err := recoverEvents(context.Background(), Options{Apply: true, LegacyGeneric: migrate},
			&processView{local: proc, host: proc, localNamespace: ns, self: Owner{ns, 10, 1}}, []string{root},
			func(Event) error { return nil })
		if err != nil || !migrate && (report.Removed != 0 || report.Ambiguous != 5) || migrate && report.Removed != 5 {
			t.Fatalf("migrate=%v: %s %v", migrate, report, err)
		}
	}
}

func TestRecoveryLegacyPolicyAndBusySafeguard(t *testing.T) {
	root := t.TempDir()
	proc, ns := fixtureProc(t)
	self := Owner{ns, 10, 10}
	dead := Owner{ns, 20, 20}
	definitions := ownerEvent(t, dead, "api", 1) +
		"r4096:datakit_api_order_0123456789abcdef/tcp_recvmsg tcp_recvmsg\n" +
		"r128:ebpf_0123456789abcdef/udp_recvmsg udp_recvmsg\n" +
		"r:kprobes/r_udp_recvmsg__1 udp_recvmsg\n" +
		"p:control/keep tcp_sendmsg\n"
	writeFixture(t, filepath.Join(root, "kprobe_events"), definitions)
	for _, generic := range []bool{false, true} {
		var removed []Event
		report, err := recoverEvents(context.Background(), Options{Apply: true, LegacyGeneric: generic}, &processView{local: proc, host: proc, self: self, localNamespace: self.Namespace}, []string{root}, func(e Event) error { removed = append(removed, e); return nil })
		want := 2
		if generic {
			want = 4
		}
		if err != nil || report.Removed != want || len(removed) != want {
			t.Fatalf("generic=%v %+v %v", generic, report, err)
		}
	}
	report, err := recoverEvents(context.Background(), Options{Apply: true}, &processView{local: proc, host: proc, self: self, localNamespace: self.Namespace}, []string{root}, func(Event) error { return unix.EBUSY })
	if !errors.Is(err, ErrUnresolved) || report.Busy != 2 || report.Removed != 0 {
		t.Fatalf("busy: %+v %v", report, err)
	}
	report, err = recoverEvents(context.Background(), Options{Apply: true}, &processView{local: proc, self: self, localNamespace: self.Namespace}, []string{root}, func(Event) error { return nil })
	if !errors.Is(err, ErrUnresolved) || report.Unknown != 1 || report.Removed != 1 {
		t.Fatalf("unknown legacy namespace: %+v %v", report, err)
	}
}

func TestLegacyMigrationPreservesAnotherCollector(t *testing.T) {
	proc, root := t.TempDir(), t.TempDir()
	ns := filepath.Join(t.TempDir(), "ns")
	writeFixture(t, ns, "ns")
	other := fixtureProcess(t, proc, 100, 1, 10, ns, "datakit-ebpf")
	self := other
	self.PID = 2
	writeFixture(t, filepath.Join(root, "uprobe_events"), "r:ebpf_0123456789abcdef/readline /bin/bash:0x10\n")
	report, err := recoverEvents(context.Background(), Options{Apply: true, LegacyGeneric: true}, &processView{local: proc, host: proc, self: self, localNamespace: self.Namespace}, []string{root}, func(Event) error { t.Fatal("deleted another collector's probe"); return nil })
	if !errors.Is(err, ErrUnresolved) || report.Live != 1 {
		t.Fatalf("live legacy: %+v %v", report, err)
	}
}

func TestRecoveryPreservesEnabledAndUnreadableLegacyProbes(t *testing.T) {
	for _, tc := range []struct {
		name      string
		removeErr error
		enabled   int
		failed    int
		absent    int
	}{
		{"enabled", ErrProbeEnabled, 1, 0, 0},
		{"unreadable", &os.PathError{Op: "open", Path: "/events/old/probe/enable", Err: unix.EACCES}, 0, 1, 0},
		{"disappeared", &os.PathError{Op: "open", Path: "/events/old/probe/enable", Err: unix.ENOENT}, 0, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			proc, ns := fixtureProc(t)
			writeFixture(t, filepath.Join(root, "uprobe_events"), "r:uprobes/r_readline__4194304 /bin/bash:0x123\n")
			report, err := recoverEvents(context.Background(), Options{Apply: true, LegacyGeneric: true},
				&processView{local: proc, host: proc, localNamespace: ns, self: Owner{ns, 10, 1}}, []string{root},
				func(Event) error { return tc.removeErr })
			if errors.Is(err, ErrUnresolved) != (tc.enabled+tc.failed > 0) || report.Removed != 0 ||
				report.Enabled != tc.enabled || report.Failed != tc.failed || report.Absent != tc.absent || report.Pending != 0 {
				t.Fatalf("preservation result: %s %v", report, err)
			}
		})
	}
}

func TestRecoveryDistinguishesExitedCollectorFromLiveThreadGroup(t *testing.T) {
	for _, tc := range []struct {
		name, state, threads string
		removed              int
	}{
		{"running", "S", "1", 0},
		{"exited", "Z", "1", 6},
		{"leader-exited-workers-alive", "Z", "2", 0},
		{"thread-count-unavailable", "Z", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proc, ns := fixtureProc(t)
			nsFile := filepath.Join(proc, "1/ns/pid")
			owner := fixtureProcess(t, proc, 100, 100, 10, nsFile, "datakit-ebpf")
			statPath := filepath.Join(proc, "100/stat")
			stat, err := os.ReadFile(statPath)
			if err != nil {
				t.Fatal(err)
			}
			writeFixture(t, statPath, strings.Replace(string(stat), ") S ", ") "+tc.state+" ", 1))
			status := "Name:\tdatakit-ebpf\nNSpid:\t100\n"
			if tc.threads != "" {
				status += "Threads:\t" + tc.threads + "\n"
			}
			writeFixture(t, filepath.Join(proc, "100/status"), status)
			root := t.TempDir()
			writeFixture(t, filepath.Join(root, "kprobe_events"), ownerEvent(t, owner, "api", 1)+
				fmt.Sprintf("r128:dknf_100_n%d_0123456789abcdef/tcp_recvmsg tcp_recvmsg\n", ns)+
				"r4096:dknf_100_0123456789abcdef/tcp_recvmsg tcp_recvmsg\n"+
				"r:datakit_api_order_0123456789abcdef/tcp_recvmsg tcp_recvmsg\n"+
				"r128:ebpf_0123456789abcdef/udp_recvmsg udp_recvmsg\n")
			writeFixture(t, filepath.Join(root, "uprobe_events"), "p:ebpf_fedcba9876543210/readline /bin/bash:0x10\n")
			removed := 0
			report, err := recoverEvents(context.Background(), Options{Apply: true, LegacyGeneric: true},
				&processView{local: proc, host: proc, localNamespace: ns, self: Owner{ns, 10, 1}}, []string{root},
				func(Event) error { removed++; return nil })
			if report.Removed != tc.removed || removed != tc.removed {
				t.Fatalf("removed=%d: %s %v", removed, report, err)
			}
			if tc.removed > 0 && err != nil || tc.removed == 0 && !errors.Is(err, ErrUnresolved) {
				t.Fatalf("unexpected recovery result: %s %v", report, err)
			}
		})
	}
}

func TestAncestorProcMountNeverTurnsNamespacePIDIntoHostPID(t *testing.T) {
	root := t.TempDir()
	self := Owner{123, 1, 10}
	// /proc belongs to an ancestor namespace. Its PID 1 is not our PID 1.
	v := &processView{local: root, localNamespace: 456, self: self}
	if v.state(self) != ownerUnknown {
		t.Fatal("ancestor procfs caused live-owner deletion")
	}
	legacy := Event{Class: LegacyDK, Owner: Owner{Namespace: 123, PID: 1}}
	if legacyState(v, legacy) != ownerUnknown {
		t.Fatal("legacy namespace PID interpreted in ancestor procfs")
	}
}

func TestLargeInventoryAliasesAndCancellation(t *testing.T) {
	root, alias := t.TempDir(), t.TempDir()
	proc, ns := fixtureProc(t)
	self, dead := Owner{ns, 10, 1}, Owner{ns, 20, 2}
	var definitions strings.Builder
	for i := range 40000 {
		definitions.WriteString(ownerEvent(t, dead, "dknf", i))
	}
	if definitions.Len() <= 1<<20 {
		t.Fatal("fixture does not exercise old read limit")
	}
	path := filepath.Join(root, "kprobe_events")
	writeFixture(t, path, definitions.String())
	if err := os.Link(path, filepath.Join(alias, "kprobe_events")); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(root, "uprobe_events"), strings.Replace(ownerEvent(t, dead, "bpf", 50000), "tcp_recvmsg tcp_recvmsg", "readline /bin/bash:0x10", 1))
	ctx, cancel := context.WithCancel(context.Background())
	removed := 0
	report, err := recoverEvents(ctx, Options{Apply: true}, &processView{local: proc, self: self, localNamespace: self.Namespace}, []string{root, alias}, func(Event) error {
		removed++
		if removed == 7 {
			cancel()
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) || report.Scanned != 40001 || report.Selected != 40001 || report.Removed != 7 || report.Pending != 39994 {
		t.Fatalf("partial: %+v %v", report, err)
	}
	report, err = recoverEvents(context.Background(), Options{}, &processView{local: proc, self: self, localNamespace: self.Namespace}, []string{root, alias}, func(Event) error { t.Fatal("dry run mutated tracefs"); return nil })
	if err != nil || report.Scanned != 40001 || report.Selected != 40001 || report.Removed != 0 {
		t.Fatalf("plan: %+v %v", report, err)
	}
}

func TestInventoryErrorDoesNotPartiallyDelete(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, filepath.Join(root, "kprobe_events"), ownerEvent(t, Owner{1, 2, 3}, "api", 1)+strings.Repeat("x", maxEventLine+1))
	_, err := recoverEvents(context.Background(), Options{Apply: true}, &processView{local: t.TempDir(), self: Owner{1, 1, 1}, localNamespace: 1}, []string{root}, func(Event) error { t.Fatal("partial inventory used for deletion"); return nil })
	if err == nil {
		t.Fatal("oversized line accepted")
	}
}

func TestDisappearingControlIsNotReportedAsAbsentEvent(t *testing.T) {
	root := t.TempDir()
	proc, ns := fixtureProc(t)
	self, dead := Owner{ns, 10, 1}, Owner{ns, 20, 2}
	writeFixture(t, filepath.Join(root, "kprobe_events"), ownerEvent(t, dead, "api", 1)+ownerEvent(t, dead, "api", 2))
	report, err := recoverEvents(context.Background(), Options{Apply: true}, &processView{local: proc, localNamespace: ns, self: self}, []string{root}, func(e Event) error { return &os.PathError{Op: "open", Path: e.Control, Err: unix.ENOENT} })
	if !errors.Is(err, ErrUnresolved) || report.Failed != 1 || report.Absent != 0 || report.Pending != 1 {
		t.Fatalf("missing interface mistaken for cleanup success: %s %v", report, err)
	}
}

func TestRemovalRejectsRegularControlFileWithoutWriting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kprobe_events")
	writeFixture(t, path, "unchanged")
	err := removeEvent(Event{Control: path, Group: "dk_test", Name: "event"})
	var operation *os.PathError
	if !errors.As(err, &operation) || operation.Op != "verify" {
		t.Fatalf("non-tracefs accepted: %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "unchanged" {
		t.Fatal("regular file was modified")
	}
}

func TestOwnedOnlyAndFinalRecoveryAreScoped(t *testing.T) {
	root := t.TempDir()
	proc, ns := fixtureProc(t)
	self, child, sibling := Owner{ns, 10, 1}, Owner{ns, 20, 2}, Owner{ns, 30, 3}
	writeFixture(t, filepath.Join(root, "kprobe_events"), ownerEvent(t, self, "api", 1)+ownerEvent(t, child, "api", 2)+ownerEvent(t, sibling, "bpf", 3)+"r:datakit_api_order_0123456789abcdef/tcp_recvmsg tcp_recvmsg\n")
	for _, opt := range []Options{{Apply: true, OwnedOnly: true}, {Apply: true, Self: true}, {Apply: true, Owner: &child}} {
		report, err := recoverEvents(context.Background(), opt, &processView{local: proc, self: self, localNamespace: self.Namespace}, []string{root}, func(e Event) error {
			if opt.OwnedOnly && e.Class != Owned || opt.Self && e.Owner != self || opt.Owner != nil && e.Owner != *opt.Owner {
				t.Fatalf("wrong owner: %+v", e)
			}
			return nil
		})
		want := 1
		if opt.OwnedOnly {
			want = 3
		}
		if err != nil || report.Removed != want {
			t.Fatalf("scope: %+v %v", report, err)
		}
	}
}
