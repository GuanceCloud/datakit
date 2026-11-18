// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

// Package lifecycle provides resource assertions for disposable-kernel tests.
package lifecycle

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

type Resources struct {
	Events string
	FDs    map[string]int
}

// Prepare must only be used in a disposable VM: PMU mounts are hidden to test
// the persistent tracefs backend, including uprobes on real collector programs.
func Prepare(t *testing.T) {
	t.Helper()
	if os.Getenv("DK_EBPF_NATIVE_COLLECTORS") != "1" {
		t.Skip("explicit disposable native collector VM required")
	}
	if os.Geteuid() != 0 {
		t.Fatal("native collector test requires root")
	}
	for _, kind := range []string{"kprobe", "uprobe"} {
		path := "/sys/bus/event_source/devices/" + kind
		if err := unix.Mount(t.TempDir(), path, "", unix.MS_BIND, ""); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := unix.Unmount(path, 0); err != nil {
				t.Error(err)
			}
		})
	}
}

func Snapshot(t *testing.T) Resources {
	t.Helper()
	result := Resources{FDs: map[string]int{}}
	for _, name := range []string{"kprobe_events", "uprobe_events"} {
		data, err := os.ReadFile(filepath.Join("/sys/kernel/tracing", name))
		if err != nil {
			t.Fatal(err)
		}
		result.Events += name + "\n" + string(data)
	}
	files, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		target, err := os.Readlink(filepath.Join("/proc/self/fd", file.Name()))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(target, "perf_event") || strings.Contains(target, "bpf-") {
			result.FDs[target]++
		}
	}
	return result
}

func AssertRestored(t *testing.T, before Resources) {
	t.Helper()
	after := Snapshot(t)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("kernel resources retained: before=%+v after=%+v", before, after)
	}
}
