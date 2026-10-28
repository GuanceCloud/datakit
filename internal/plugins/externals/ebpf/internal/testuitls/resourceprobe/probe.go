//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package resourceprobe

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func Require(t *testing.T) {
	t.Helper()
	if os.Getenv("DK_EBPF_RESOURCE_INTEGRATION") != "1" {
		t.Skip("requires an explicit isolated resource measurement")
	}
}

// Run lets the external sampler attach after fixture construction and stop
// before cleanup. Traced runs establish syscall counts; separate untraced runs
// establish CPU and elapsed time.
func Run(t *testing.T, work func() any) {
	t.Helper()
	directory := os.Getenv("DK_EBPF_RESOURCE_GATE")
	if directory == "" {
		t.Fatal("missing DK_EBPF_RESOURCE_GATE")
	}
	wait := func(name string) {
		t.Helper()
		deadline := time.Now().Add(120 * time.Second)
		for {
			if _, err := os.Stat(filepath.Join(directory, name)); err == nil {
				return
			} else if !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if time.Now().After(deadline) {
				t.Fatalf("resource sampler did not provide %s", name)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(directory, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	runtime.GC()
	write("ready", []byte("ready"))
	wait("start")
	var profile *os.File
	if os.Getenv("DK_EBPF_RESOURCE_PROFILE") == "1" {
		var err error
		profile, err = os.Create(filepath.Join(directory, "cpu.pprof"))
		if err != nil {
			t.Fatal(err)
		}
		if err = pprof.StartCPUProfile(profile); err != nil {
			t.Fatal(err)
		}
	}
	var before, after unix.Rusage
	if err := unix.Getrusage(unix.RUSAGE_SELF, &before); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	result := work()
	elapsed := time.Since(start)
	if err := unix.Getrusage(unix.RUSAGE_SELF, &after); err != nil {
		t.Fatal(err)
	}
	if profile != nil {
		pprof.StopCPUProfile()
		if err := profile.Close(); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := json.Marshal(map[string]any{
		"elapsed_ns":                   elapsed.Nanoseconds(),
		"cpu_user_ns":                  after.Utime.Nano() - before.Utime.Nano(),
		"cpu_system_ns":                after.Stime.Nano() - before.Stime.Nano(),
		"minor_faults":                 after.Minflt - before.Minflt,
		"major_faults":                 after.Majflt - before.Majflt,
		"voluntary_context_switches":   after.Nvcsw - before.Nvcsw,
		"involuntary_context_switches": after.Nivcsw - before.Nivcsw,
		"work":                         result,
	})
	if err != nil {
		t.Fatal(err)
	}
	write("result.json", raw)
	write("done", []byte("done"))
	wait("release")
}
