// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package run

import (
	"context"
	"debug/elf"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/ebpflifecycle"
)

func TestStartupLegacyThresholdConfiguration(t *testing.T) {
	cmd := NewRunCmd()
	threshold, err := cmd.Flags().GetInt("legacy-probe-cleanup-threshold")
	if err != nil || threshold != 200 {
		t.Fatalf("default threshold lost: %d %v", threshold, err)
	}
	if err := cmd.ParseFlags([]string{"--legacy-probe-cleanup-threshold=0"}); err != nil {
		t.Fatal(err)
	}
	threshold, err = cmd.Flags().GetInt("legacy-probe-cleanup-threshold")
	if err != nil || threshold != 0 {
		t.Fatalf("disable flag lost: %d %v", threshold, err)
	}
	path := filepath.Join(t.TempDir(), "ebpf.toml")
	for _, tc := range []struct {
		data string
		want int
	}{{"legacy_probe_cleanup_threshold = 2000\n", 2000}, {"enabled = ['ebpf-net']\n", 200}} {
		if err := os.WriteFile(path, []byte(tc.data), 0o600); err != nil {
			t.Fatal(err)
		}
		fl, err := mergeOption(&path, &Flag{})
		if err != nil || fl.LegacyProbeCleanupThreshold != tc.want {
			t.Fatalf("TOML threshold/default lost: %+v %v", fl, err)
		}
	}
	for _, threshold := range []int{-1, 500001} {
		if err := recoverStartupProbes(context.Background(), threshold); err == nil {
			t.Fatal("invalid threshold accepted")
		}
	}
}

func TestNativeStartupLegacyMigrationPreservesConsumers(t *testing.T) {
	if os.Getenv("DK_EBPF_NATIVE_LIFECYCLE") != "1" {
		t.Skip("explicit disposable native kernel required")
	}
	t.Setenv("HOST_PROC", "")
	root := "/sys/kernel/tracing"
	if _, err := os.Stat(filepath.Join(root, "kprobe_events")); os.IsNotExist(err) {
		root = "/sys/kernel/debug/tracing"
	}
	write := func(path, value string) {
		t.Helper()
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, writeErr := file.WriteString(value + "\n")
		closeErr := file.Close()
		if writeErr != nil || closeErr != nil {
			t.Fatal(writeErr, closeErr)
		}
	}
	path := os.Getenv("DK_EBPF_NATIVE_UPROBE_FILE")
	if path == "" {
		path = "/bin/busybox"
	}
	file, err := elf.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	section := file.Section(".text")
	if section == nil {
		t.Fatal("busybox .text missing")
	}
	target := fmt.Sprintf("%s:0x%x", path, section.Offset)
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	type probe struct{ control, id, kind, target string }
	var probes []probe
	for i := range 100 {
		probes = append(probes, probe{"kprobe_events", fmt.Sprintf("ebpf_%016x/tcp_recvmsg", i+1), "r", "tcp_recvmsg"})
	}
	for i := range 100 {
		probes = append(probes, probe{"uprobe_events", fmt.Sprintf("uprobes/p_SSL_read_hash_%d", 4194000+i), "p", target})
	}
	probes = append(probes, probe{"kprobe_events", "ebpf_fffffffffffffffe/tcp_close", "p", "tcp_close"},
		probe{"kprobe_events", "foreign_tool/keep", "p", "tcp_sendmsg"})
	register := func(candidate probe) {
		write(filepath.Join(root, candidate.control), candidate.kind+":"+candidate.id+" "+candidate.target)
		t.Cleanup(func() {
			enable := filepath.Join(root, "events", candidate.id, "enable")
			if _, err := os.Stat(enable); err == nil {
				write(enable, "0")
				write(filepath.Join(root, candidate.control), "-:"+candidate.id)
			} else if !os.IsNotExist(err) {
				t.Error(err)
			}
		})
	}
	for _, candidate := range probes[:199] {
		register(candidate)
	}
	register(probes[201])
	assertCount := func(want int) {
		t.Helper()
		count := 0
		for _, name := range []string{"kprobe_events", "uprobe_events"} {
			data, err := os.ReadFile(filepath.Join(root, name))
			if err != nil {
				t.Fatal(err)
			}
			count += strings.Count(string(data), "\n")
		}
		if count != want {
			t.Fatalf("unexpected inventory: want=%d actual=%d", want, count)
		}
	}
	threshold := ebpflifecycle.DefaultLegacyProbeThreshold
	if err := recoverStartupProbes(context.Background(), threshold); err != nil {
		t.Fatal(err)
	}
	assertCount(200)
	register(probes[199])
	register(probes[200])
	assertCount(202)
	write(filepath.Join(root, "events", probes[100].id, "enable"), "1")
	var heldFDs []int
	t.Cleanup(func() {
		for _, fd := range heldFDs {
			if err := unix.Close(fd); err != nil {
				t.Error(err)
			}
		}
	})
	for _, index := range []int{0, 101} {
		b, err := os.ReadFile(filepath.Join(root, "events", probes[index].id, "id"))
		if err != nil {
			t.Fatal(err)
		}
		id, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		attr := unix.PerfEventAttr{Type: unix.PERF_TYPE_TRACEPOINT, Size: unix.PERF_ATTR_SIZE_VER1, Config: id, Bits: unix.PerfBitDisabled}
		// The oldest supported recovery kernels predate PERF_FLAG_FD_CLOEXEC.
		fd, err := unix.PerfEventOpen(&attr, -1, 0, -1, 0)
		if err != nil {
			t.Fatal(err)
		}
		unix.CloseOnExec(fd)
		heldFDs = append(heldFDs, fd)
	}
	if err := recoverStartupProbes(context.Background(), threshold); err != nil {
		t.Fatalf("protected historical probes blocked startup: %v", err)
	}
	assertCount(4)
	write(filepath.Join(root, "events", probes[100].id, "enable"), "0")
	for _, fd := range heldFDs {
		if err := unix.Close(fd); err != nil {
			t.Fatal(err)
		}
	}
	heldFDs = nil
	if err := recoverStartupProbes(context.Background(), threshold); err != nil {
		t.Fatal(err)
	}
	assertCount(4)
	for _, index := range []int{0, 100, 101, 201} {
		if _, err := os.Stat(filepath.Join(root, "events", probes[index].id, "enable")); err != nil {
			t.Fatal("protected or low-repeat event disappeared", probes[index].id, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "events", probes[200].id, "enable")); !os.IsNotExist(err) {
		t.Fatal("a unique historical candidate was omitted despite high total pressure", err)
	}
	t.Log("199 compatible candidates plus a foreign event are kept; 201 compatible candidates trigger default recovery and remove 198; enabled, referenced and foreign events are retained")
}
