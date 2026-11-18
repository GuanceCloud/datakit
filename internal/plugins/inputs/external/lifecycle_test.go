// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package external

import (
	"testing"
	"time"
)

func TestAfterExitFinishesBeforeDaemonRetry(t *testing.T) {
	ipt := NewInput()
	ipt.Name, ipt.Daemon, ipt.ParentLifeline = "lifecycle-test", true, true
	ipt.Cmd, ipt.Args = "/bin/sh", []string{"-c", "exit 1"}
	entered, release := make(chan struct{}), make(chan struct{})
	ipt.FailedExitCleanup = func(pid int) func() error {
		if pid <= 0 {
			t.Error("invalid child PID")
		}
		return func() error {
			close(entered)
			<-release
			return nil
		}
	}
	ipt.daemonRun()
	if !ipt.daemonStarted {
		t.Fatal("daemon not started")
	}
	reply := ipt.procExitReply
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("after-exit recovery not called")
	}
	select {
	case <-reply:
		t.Fatal("retry published before recovery completed")
	default:
	}
	close(release)
	select {
	case <-reply:
	case <-time.After(time.Second):
		t.Fatal("recovery blocked exit")
	}
	ipt.stopDaemon()
	if _, err := ipt.parentPipe.Stat(); err == nil {
		t.Fatal("parent lifeline FD leaked after child exit")
	}
}

func TestFailedChildStartClosesLifeline(t *testing.T) {
	ipt := NewInput()
	ipt.Daemon, ipt.ParentLifeline, ipt.Cmd = true, true, "/nonexistent-dk-lifecycle-test"
	if err := ipt.start(); err == nil {
		t.Fatal("missing executable started")
	}
	if ipt.parentPipe != nil {
		t.Fatal("failed child start retained parent pipe")
	}
	for _, file := range ipt.cmd.ExtraFiles {
		if _, err := file.Stat(); err == nil {
			t.Fatal("failed child start retained inherited pipe")
		}
	}
}
