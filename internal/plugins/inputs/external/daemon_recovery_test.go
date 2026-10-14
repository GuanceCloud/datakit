// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package external

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestDaemonReapsKilledChildAndRestarts(t *testing.T) {
	ipt := NewInput()
	ipt.Name, ipt.Daemon, ipt.Election = "recovery-test", true, false
	pids := filepath.Join(t.TempDir(), "pids")
	ipt.Cmd, ipt.Args = "/bin/sh", []string{"-c", `echo $$ >> "$1"; exec sleep 600`, "child", pids}
	done := make(chan struct{})
	go func() { defer close(done); ipt.Run() }()
	defer func() {
		ipt.Terminate()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("daemon shutdown blocked")
		}
	}()
	awaitPID := func(count int) int {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			content, err := os.ReadFile(pids)
			if err == nil {
				values := strings.Fields(string(content))
				if len(values) >= count {
					pid, parseErr := strconv.Atoi(values[count-1])
					if parseErr != nil {
						t.Fatal(parseErr)
					}
					return pid
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("child %d not started", count)
		return 0
	}
	first := awaitPID(1)
	if err := syscall.Kill(first, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	second := awaitPID(2)
	if first == second {
		t.Fatal("child was not replaced")
	}
	if _, err := os.Stat(filepath.Join("/proc", strconv.Itoa(first))); !os.IsNotExist(err) {
		t.Fatalf("dead child not reaped: %v", err)
	}
	if err := ipt.Pause(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(filepath.Join("/proc", strconv.Itoa(second))); os.IsNotExist(err) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := os.Stat(filepath.Join("/proc", strconv.Itoa(second))); !os.IsNotExist(err) {
		t.Fatal("pause did not reap child")
	}
	if err := ipt.Resume(); err != nil {
		t.Fatal(err)
	}
	awaitPID(3)
}

func TestDaemonFailedStartCanTerminate(t *testing.T) {
	ipt := NewInput()
	ipt.Name, ipt.Daemon, ipt.Election, ipt.Cmd = "failed-start-test", true, false, "/no/such/collector"
	done := make(chan struct{})
	go func() { defer close(done); ipt.Run() }()
	time.Sleep(50 * time.Millisecond)
	ipt.Terminate()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("failed start ignored shutdown")
	}
}
