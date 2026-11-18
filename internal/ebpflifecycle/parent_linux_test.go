// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package ebpflifecycle

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestParentPipeEOFStopsChild(t *testing.T) {
	for _, early := range []bool{false, true} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestParentPipeChild$")
		cmd.Env = append(os.Environ(), "DK_LIFELINE_TEST=1")
		parent, child, err := ParentPipe(cmd)
		if err != nil {
			t.Fatal(err)
		}
		if early {
			if err := parent.Close(); err != nil {
				t.Fatal(err)
			}
		}
		if err := cmd.Start(); err != nil {
			child.Close()
			if !early {
				parent.Close()
			}
			t.Fatal(err)
		} //nolint:errcheck
		child.Close() //nolint:errcheck
		if !early {
			if err := parent.Close(); err != nil {
				t.Fatal(err)
			}
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			cmd.Process.Kill()
			<-done
			t.Fatal("orphan child did not stop")
		} //nolint:errcheck
	}
}

func TestParentPipeChild(t *testing.T) {
	if os.Getenv("DK_LIFELINE_TEST") != "1" {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop, err := WatchParent(ctx, cancel)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	select {
	case <-ctx.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("no EOF cancellation")
	}
}

func TestParentWatcherStopsWithoutLeaking(t *testing.T) {
	child, parent, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close() //nolint:errcheck
	defer child.Close()  //nolint:errcheck
	fd, err := unix.Dup(int(child.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(ParentFDEnv, strconv.Itoa(fd))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop, err := WatchParent(ctx, cancel)
	if err != nil {
		unix.Close(fd)
		t.Fatal(err)
	} //nolint:errcheck
	done := make(chan struct{})
	go func() { stop(); stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("stop blocked while parent pipe remained open")
	}
	t.Setenv(ParentFDEnv, "invalid")
	if _, err := WatchParent(context.Background(), func() {}); err == nil {
		t.Fatal("invalid descriptor accepted")
	}
}
