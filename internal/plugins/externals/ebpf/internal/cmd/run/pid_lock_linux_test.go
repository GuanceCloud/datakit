// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package run

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/ebpflifecycle"
)

func TestPIDLeaseRejectsConcurrentOwnerAndRecoversStalePID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "collector.pid")
	if err := os.WriteFile(path, []byte("4194304"), 0o600); err != nil {
		t.Fatal(err)
	}
	release, err := acquirePIDFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if other, err := acquirePIDFile(path); err == nil {
		other()
		t.Fatal("concurrent owner acquired same lease")
	} //nolint:errcheck
	if err := release(); err != nil {
		t.Fatal(err)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("PID file retained: %v", err)
	}
	release, err = acquirePIDFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("different owner"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "different owner" {
		t.Fatal("another owner's PID file removed")
	}
}

func TestPIDLeaseRecoversUnreapedLegacyCollector(t *testing.T) {
	child := exec.Command("/bin/sh", "-c", "printf datakit-ebpf > /proc/self/comm")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Wait() })
	pid := strconv.Itoa(child.Process.Pid)
	deadline := time.Now().Add(5 * time.Second)
	for !ebpflifecycle.ProcessExited("/proc", pid) {
		if time.Now().After(deadline) {
			t.Fatal("child did not become an unreaped exited process")
		}
		time.Sleep(time.Millisecond)
	}
	path := filepath.Join(t.TempDir(), "collector.pid")
	if err := os.WriteFile(path, []byte(pid), 0o600); err != nil {
		t.Fatal(err)
	}
	release, err := acquirePIDFile(path)
	if err != nil {
		t.Fatalf("exited legacy collector blocked restart: %v", err)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
}
