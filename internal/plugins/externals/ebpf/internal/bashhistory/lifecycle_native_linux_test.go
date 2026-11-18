// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package bashhistory

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/pkg/term/termios"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/testuitls/lifecycle"
)

func TestBashCanceledBeforeRunDoesNotAcquireRuntime(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	tracer := NewBashTracer()
	if err := tracer.Run(ctx, nil, time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled startup acquired resources or lost cause: %v", err)
	}
	if tracer.runtime != nil || tracer.done != nil {
		t.Fatal("canceled startup published a runtime or consumer")
	}
}

func TestNativeBashCancellationDrainsAndReleases(t *testing.T) {
	lifecycle.Prepare(t)
	before := lifecycle.Snapshot(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	tracer := NewBashTracer()
	t.Cleanup(tracer.Close)
	var delivered atomic.Int64
	tracer.feed = func(_ string, _ point.Category, points []*point.Point) error {
		delivered.Add(int64(len(points)))
		return nil
	}
	if err := tracer.Run(ctx, nil, time.Hour); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(lifecycle.Snapshot(t).Events, "/readline ") {
		t.Fatal("Bash did not register its tracefs return probe")
	}
	master, slave, err := termios.Pty()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = master.Close(); _ = slave.Close() })
	workCtx, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	cmd := exec.CommandContext(workCtx, "/bin/bash", "--noprofile", "--norc", "-i")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err := master.WriteString("echo lifecycle-bash\nexit\n"); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	cancel()
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() { defer wg.Done(); tracer.Close() }()
	}
	wg.Wait()
	if delivered.Load() < 2 {
		t.Fatalf("actual readline events lost during final drain: %d", delivered.Load())
	}
	lifecycle.AssertRestored(t, before)
	t.Logf("real Bash events=%d; concurrent Close restored tracefs/perf/BPF baseline", delivered.Load())
}
