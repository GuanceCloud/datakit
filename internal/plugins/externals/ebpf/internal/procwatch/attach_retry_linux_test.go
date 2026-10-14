//go:build linux

package procwatch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestAttachRetryBoundedBackoffAndNoFD(t *testing.T) {
	var queue attachRetryQueue
	now := time.Unix(1000, 0)
	req := attachRequest{pid: 1, startTime: 20, procDirFD: 123, urgent: true}
	for _, delay := range []time.Duration{10 * time.Second, 20 * time.Second, 40 * time.Second, time.Minute, time.Minute} {
		if !queue.schedule(req, now) {
			t.Fatal("retry unexpectedly rejected")
		}
		if _, due := queue.popDue(now.Add(delay - time.Nanosecond)); due {
			t.Fatal("busy retry before backoff")
		}
		var ok bool
		req, ok = queue.popDue(now.Add(delay))
		if !ok || req.procDirFD != -1 || req.urgent || req.startTime != 20 {
			t.Fatal("retry retained FD or lost identity", req)
		}
		now = now.Add(delay)
	}
	for pid := 1; pid <= attachRetryLimit; pid++ {
		if !queue.schedule(attachRequest{pid: pid}, now) {
			t.Fatal("budget rejected early")
		}
	}
	if queue.schedule(attachRequest{pid: attachRetryLimit + 1}, now) {
		t.Fatal("retry registry exceeded budget")
	}
	queue.remove(10)
	if len(queue.items) != attachRetryLimit-1 || len(queue.byPID) != attachRetryLimit-1 {
		t.Fatal("heap/index cleanup leaked")
	}
	if !queue.schedule(attachRequest{pid: attachRetryLimit + 1}, now) {
		t.Fatal("released capacity not reused")
	}
}

func TestAttachRetryDropsObsoleteMetadataGeneration(t *testing.T) {
	catalog := NewCatalog(context.Background(), WithTracing(true))
	watcher := &ProbeWatcher{catalog: catalog, attachCh: make(chan attachRequest, 4), pendingAttach: make(map[int]attachRequest)}
	generation := catalog.resolutionGeneration(42)
	req := attachRequest{pid: 42, procDirFD: -1, generationReady: true, generation: [2]uint64{generation.validAfter, generation.metadataEpoch}}
	watcher.pendingAttach[42] = req
	now := time.Unix(1000, 0)
	watcher.finishAttach(req, unix.EIO, now)
	catalog.execMu.Lock()
	catalog.metadataEpoch++
	catalog.execMu.Unlock()
	watcher.enqueueAttachRetries(now.Add(time.Minute))
	if len(watcher.attachCh) != 0 || len(watcher.attachRetries.items) != 0 || len(watcher.pendingAttach) != 0 {
		t.Fatal("old generation retried")
	}
}

func TestAttachCompletionRequeuesExecObservedDuringAnalysis(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOST_PROC", root)
	writeFakeProcStat(t, root, 42, "app", 7)
	catalog := NewCatalog(context.Background(), WithTracing(true))
	watcher := &ProbeWatcher{catalog: catalog, attachCh: make(chan attachRequest, 4), pendingAttach: make(map[int]attachRequest)}
	watcher.enqueueAttach(42)
	old := <-watcher.attachCh
	catalog.execMu.Lock()
	catalog.metadataEpoch++
	catalog.execMu.Unlock()
	watcher.enqueueAttach(42)
	if len(watcher.attachCh) != 0 {
		t.Fatal("duplicate request/FD instead of coalescing pending exec")
	}
	now := time.Unix(1000, 0)
	watcher.finishAttach(old, errors.New("old analysis failed"), now)
	watcher.enqueueAttachRetries(now)
	if len(watcher.attachCh) != 1 {
		t.Fatal("new exec was lost while old analysis was pending")
	}
	latest := <-watcher.attachCh
	if latest.startTime != old.startTime || latest.procDirFD != -1 || latest.generation == old.generation || !watcher.currentAttachGeneration(latest) {
		t.Fatal("retry mixed process generations", latest)
	}
	watcher.finishAttach(latest, nil, now)
	if len(watcher.attachRetries.items) != 0 || len(watcher.pendingAttach) != 0 {
		t.Fatal("successful retry left state")
	}
}

func TestAttachRetryClosesFDAndCancellationClearsState(t *testing.T) {
	watcher := &ProbeWatcher{attachCh: make(chan attachRequest, 1), pendingAttach: make(map[int]attachRequest)}
	fd := testPipeFD(t)
	req := attachRequest{pid: 42, procDirFD: fd}
	watcher.pendingAttach[42] = attachRequest{pid: 42, procDirFD: -1}
	now := time.Unix(1000, 0)
	watcher.finishAttach(req, unix.EIO, now)
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); !errors.Is(err, unix.EBADF) {
		t.Fatal("retry retained opened process descriptor", err)
	}
	watcher.setStopping(true)
	watcher.enqueueAttachRetries(now.Add(time.Minute))
	if len(watcher.attachRetries.items) != 0 || len(watcher.attachCh) != 0 {
		t.Fatal("cancel left delayed work")
	}
}

func TestAttachRetryRevalidatesPIDStartTime(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOST_PROC", root)
	writeFakeProcStat(t, root, 42, "replacement", 9)
	watcher := &ProbeWatcher{attachCh: make(chan attachRequest, 1), pendingAttach: make(map[int]attachRequest)}
	start, err := readProcessStartTime(42)
	if err != nil {
		t.Fatal(err)
	}
	req := attachRequest{pid: 42, startTime: start, procDirFD: -1}
	statPath := filepath.Join(root, "42", "stat")
	stat, err := os.ReadFile(statPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statPath, []byte(strings.Replace(string(stat), "12345", "12346", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1000, 0)
	watcher.pendingAttach[42] = req
	watcher.finishAttach(req, unix.EIO, now)
	watcher.enqueueAttachRetries(now.Add(time.Minute))
	due := <-watcher.attachCh
	if err := watcher.attachProcess(due); err != nil {
		t.Fatal("old PID should retire rather than read replacement binary", err)
	}
	watcher.finishAttach(due, nil, now.Add(time.Minute))
	if len(watcher.attachRetries.items) != 0 {
		t.Fatal("PID replacement kept retrying")
	}
}

func BenchmarkAttachRetryIdleFullQueue(b *testing.B) {
	watcher := &ProbeWatcher{attachCh: make(chan attachRequest, attachRetryBatch), pendingAttach: make(map[int]attachRequest)}
	now := time.Unix(1000, 0)
	for pid := 1; pid <= attachRetryLimit; pid++ {
		watcher.attachRetries.schedule(attachRequest{pid: pid}, now)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		watcher.enqueueAttachRetries(now)
	}
}

func TestAttachRetryQueuePressureKeepsDueRequest(t *testing.T) {
	watcher := &ProbeWatcher{attachCh: make(chan attachRequest, 1), pendingAttach: make(map[int]attachRequest)}
	watcher.attachCh <- attachRequest{pid: 99, procDirFD: -1}
	now := time.Unix(1000, 0)
	watcher.attachRetries.schedule(attachRequest{pid: 42, startTime: 7}, now)
	watcher.enqueueAttachRetries(now.Add(10 * time.Second))
	if len(watcher.pendingAttach) != 0 || len(watcher.attachRetries.items) != 1 {
		t.Fatal("full channel dropped due retry or leaked pending admission")
	}
	<-watcher.attachCh
	watcher.enqueueAttachRetries(now.Add(time.Minute))
	if len(watcher.attachCh) != 1 || len(watcher.attachRetries.items) != 0 {
		t.Fatal("retry did not recover after channel drained")
	}
	due := <-watcher.attachCh
	if due.pid != 42 || due.startTime != 7 || due.procDirFD != -1 {
		t.Fatal("queue pressure changed retry identity", due)
	}
}

func TestAttachFuseRetainsTargetUntilCooldown(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOST_PROC", root)
	writeFakeProcStat(t, root, 42, "app", 1)
	watcher := &ProbeWatcher{attachCh: make(chan attachRequest, 2), pendingAttach: make(map[int]attachRequest)}
	now := time.Now()
	watcher.attachFuseUntil = now.Add(30 * time.Second)
	watcher.enqueueAttach(42)
	if len(watcher.attachRetries.items) != 1 || len(watcher.attachCh) != 0 {
		t.Fatal("fuse permanently lost target or bypassed admission")
	}
	watcher.enqueueAttachRetries(now.Add(20 * time.Second))
	if len(watcher.attachCh) != 0 {
		t.Fatal("retry bypassed cooldown")
	}
	watcher.enqueueAttachRetries(now.Add(time.Minute))
	if len(watcher.attachCh) != 1 {
		t.Fatal("fuse did not recover pending target")
	}
}
