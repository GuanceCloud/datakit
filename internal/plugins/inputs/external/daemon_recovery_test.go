// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package external

import (
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/config"
)

func TestInputInitiallyPaused(t *testing.T) {
	for _, tc := range []struct {
		name        string
		daemon      bool
		resumePause bool
	}{
		{name: "db2", daemon: true},
		{name: "ibm_i", daemon: true},
		{name: "periodic", daemon: false},
		{name: "daemon-queued-resume-pause", daemon: true, resumePause: true},
		{name: "periodic-queued-resume-pause", daemon: false, resumePause: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ipt := NewInput()
			ipt.Name, ipt.Daemon, ipt.Interval = tc.name, tc.daemon, "10ms"
			ipt.Cmd, ipt.Args = "/bin/sh", []string{"-c", "exit 0"}
			require.NoError(t, ipt.Pause())
			if tc.resumePause {
				require.NoError(t, ipt.Resume())
				require.NoError(t, ipt.Pause())
			}

			done := make(chan struct{})
			go func() { defer close(done); ipt.Run() }()
			t.Cleanup(func() {
				ipt.Terminate()
				select {
				case <-done:
				case <-time.After(3 * time.Second):
					t.Error("paused input shutdown blocked")
				}
			})
			require.Eventually(t, func() bool { return len(ipt.pauseCh) == 0 }, time.Second, time.Millisecond)
			ipt.Terminate()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("paused input shutdown blocked")
			}
			// Inspect only after Run exits; even a child killed before executing
			// its first instruction must count as an unwanted process start.
			if ipt.cmd != nil {
				t.Fatal("initially paused input attempted to start a child")
			}
		})
	}
}

func TestDaemonInitiallyPausedResumes(t *testing.T) {
	enabled := config.Cfg.Election.Enable
	config.Cfg.Election.Enable = true
	t.Cleanup(func() { config.Cfg.Election.Enable = enabled })

	for _, name := range []string{"db2", "ibm_i"} {
		t.Run(name, func(t *testing.T) {
			listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, listener.Close()) })

			ipt := NewInput()
			ipt.Name, ipt.Daemon = name, true
			ipt.Cmd, ipt.Args = os.Args[0], []string{"-test.run=^TestExternalConnectionHelper$", "--"}
			t.Setenv("DK_TEST_EXTERNAL_ADDRESS", listener.Addr().String())
			require.NoError(t, ipt.Pause())
			done := make(chan struct{})
			go func() { defer close(done); ipt.Run() }()
			t.Cleanup(func() {
				ipt.Terminate()
				select {
				case <-done:
				case <-time.After(3 * time.Second):
					t.Error("daemon shutdown blocked")
				}
			})

			require.Eventually(t, func() bool { return len(ipt.pauseCh) == 0 }, time.Second, time.Millisecond)
			require.NoError(t, listener.SetDeadline(time.Now().Add(100*time.Millisecond)))
			conn, err := listener.AcceptTCP()
			if conn != nil {
				require.NoError(t, conn.Close())
				t.Fatal("initially paused daemon connected before Resume")
			}
			var timeout net.Error
			require.ErrorAs(t, err, &timeout)
			require.True(t, timeout.Timeout())

			require.NoError(t, ipt.Resume())
			require.NoError(t, listener.SetDeadline(time.Now().Add(5*time.Second)))
			conn, err = listener.AcceptTCP()
			require.NoError(t, err, "resumed daemon did not connect")
			t.Cleanup(func() { require.NoError(t, conn.Close()) })

			require.NoError(t, ipt.Pause())
			require.NoError(t, conn.SetReadDeadline(time.Now().Add(3*time.Second)))
			_, err = conn.Read(make([]byte, 1))
			require.ErrorIs(t, err, io.EOF, "pausing the daemon did not close its connection")
		})
	}
}

func TestExternalConnectionHelper(t *testing.T) {
	address := os.Getenv("DK_TEST_EXTERNAL_ADDRESS")
	if address == "" {
		return
	}
	require.Contains(t, os.Args, "--election")
	conn, err := net.DialTimeout("tcp", address, time.Second)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	_, err = io.Copy(io.Discard, conn)
	require.NoError(t, err)
}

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
