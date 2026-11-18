// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package procwatch

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/testuitls/lifecycle"
)

func TestNativeGoDynamicProbeExitAndCancellation(t *testing.T) {
	lifecycle.Prepare(t)
	path := os.Getenv("DK_EBPF_TEST_GO_BIN")
	if path == "" {
		t.Fatal("explicit isolated Go fixture path required")
	}
	t.Setenv("HOST_PROC", "/proc")
	before := lifecycle.Snapshot(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	// Native lab machines may have unrelated Go agents. Only trace our fixture.
	catalog := NewCatalog(context.WithoutCancel(ctx), WithSelfPID(os.Getpid()), WithTracing(true), WithNameWhitelist([]string{"goid-fixture"}))
	t.Cleanup(catalog.Close)
	watcher, err := NewProbeWatcher(catalog)
	if err != nil {
		t.Fatal(err)
	}
	// Cover the dynamic uprobe fallback even on machines using direct Go TLS.
	watcher.forceScheduler = true
	t.Cleanup(func() {
		if err := watcher.Stop(); err != nil {
			t.Error(err)
		}
	})
	if err := watcher.Start(ctx); err != nil {
		t.Fatal(err)
	}
	started := lifecycle.Snapshot(t)
	for iteration := range 2 {
		workCtx, stopWork := context.WithTimeout(context.Background(), 15*time.Second)
		t.Cleanup(stopWork)
		cmd := exec.CommandContext(workCtx, path, "-mode=bench", "-loops=128", "-workers=4")
		input, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		output, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = input.Close()
			if cmd.ProcessState == nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}
		})
		if line, err := bufio.NewReader(output).ReadString('\n'); err != nil || line != "GOID_READY\n" {
			t.Fatalf("Go fixture readiness: %q %v", line, err)
		}
		deadline := time.Now().Add(10 * time.Second)
		for {
			watcher.Lock()
			bound := watcher.bindings[cmd.Process.Pid] != nil
			watcher.Unlock()
			if bound {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("exec discovery did not attach the Go fixture")
			}
			time.Sleep(10 * time.Millisecond)
		}
		if !strings.Contains(lifecycle.Snapshot(t).Events, "/runtime_execute ") {
			t.Fatal("dynamic Go scheduler uprobe was not registered")
		}
		if iteration == 0 {
			if _, err := input.Write([]byte("run\n")); err != nil {
				t.Fatal(err)
			}
			if err := input.Close(); err != nil {
				t.Fatal(err)
			}
			if err := cmd.Wait(); err != nil {
				t.Fatal(err)
			}
			watcher.releaseProcess(cmd.Process.Pid)
			// Advance the grace clock without a slow wall-clock soak. Use the
			// same ownership lock as background binary retirement/registration.
			watcher.binaryLifeMu.Lock()
			for _, state := range watcher.binaries.CollectExpired(time.Now().Add(time.Hour)) {
				watcher.detachBinary(state, "exited native fixture")
			}
			watcher.binaryLifeMu.Unlock()
			lifecycle.AssertRestored(t, started)
		} else {
			cancel() // Close must also release a probe whose target is alive.
			if err := watcher.Stop(); err != nil {
				t.Fatal(err)
			}
			if err := cmd.Process.Signal(syscall.Signal(0)); err != nil {
				t.Fatalf("collector cancellation also terminated its target: %v", err)
			}
			if err := cmd.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			_ = cmd.Wait()
		}
	}
	catalog.Close()
	lifecycle.AssertRestored(t, before)
	t.Log("real Go exec discovered twice; process retirement and collector cancellation restored tracefs/perf/BPF baseline")
}
