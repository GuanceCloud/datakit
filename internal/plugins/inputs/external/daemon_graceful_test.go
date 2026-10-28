// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package external

import (
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"
)

func TestDaemonShutdownGraceRunsCleanupAndReaps(t *testing.T) {
	for _, mode := range []string{"cleanup", "ignore"} {
		t.Run(mode, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "state")
			cmd := exec.Command(os.Args[0], "-test.run=^TestDaemonShutdownGraceHelper$")
			cmd.Env = append(os.Environ(), "DK_TEST_SHUTDOWN_MODE="+mode, "DK_TEST_SHUTDOWN_STATE="+path)
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			waited := make(chan error, 1)
			go func() { waited <- cmd.Wait() }()
			reaped := false
			defer func() {
				if !reaped {
					if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
						t.Error(err)
					}
					<-waited
				}
			}()
			deadline := time.Now().Add(5 * time.Second)
			for {
				if data, err := os.ReadFile(path); err == nil && string(data) == "ready" {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("child did not become ready")
				}
				time.Sleep(time.Millisecond)
			}
			ipt := &Input{ShutdownGrace: 2 * time.Second}
			if mode == "ignore" {
				ipt.ShutdownGrace = 20 * time.Millisecond
			}
			start := time.Now()
			err := ipt.stopProcess(cmd.Process, waited)
			reaped = true
			data, readErr := os.ReadFile(path)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if mode == "cleanup" {
				if err != nil || string(data) != "closed" {
					t.Fatalf("cooperative cleanup skipped: %v %s", err, data)
				}
			} else {
				var exit *exec.ExitError
				if !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL || time.Since(start) > time.Second {
					t.Fatalf("unresponsive child was not bounded and reaped: %v", err)
				}
			}
			if _, err := os.Stat(filepath.Join("/proc", strconv.Itoa(cmd.Process.Pid))); !os.IsNotExist(err) {
				t.Fatalf("child remains after Wait: %v", err)
			}
		})
	}
}

func TestDaemonShutdownGraceHelper(t *testing.T) {
	mode := os.Getenv("DK_TEST_SHUTDOWN_MODE")
	if mode == "" {
		return
	}
	var stopped chan os.Signal
	if mode == "ignore" {
		signal.Ignore(os.Interrupt)
	} else {
		stopped = make(chan os.Signal, 1)
		signal.Notify(stopped, os.Interrupt)
		defer signal.Stop(stopped)
	}
	path := os.Getenv("DK_TEST_SHUTDOWN_STATE")
	if err := os.WriteFile(path, []byte("ready"), 0o600); err != nil {
		t.Fatal(err)
	}
	if mode == "ignore" {
		for {
			time.Sleep(time.Hour)
		}
	}
	<-stopped
	if err := os.WriteFile(path, []byte("closed"), 0o600); err != nil {
		t.Fatal(err)
	}
}
