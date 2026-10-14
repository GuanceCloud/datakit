//go:build linux

package procwatch

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cilium/ebpf"
	"golang.org/x/sys/unix"
)

func waitCatalogCache(t *testing.T, c *Catalog) {
	t.Helper()
	if cache, ok := c.active.(interface{ Wait() }); ok {
		cache.Wait()
	}
	if cache, ok := c.deleted.(interface{ Wait() }); ok {
		cache.Wait()
	}
}
func TestExecEpochKeepsOldSocketOwnerAndInvalidatesCurrentLabels(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := NewCatalog(ctx)
	first := c.create(1, 0, "before", "", nil)
	waitCatalogCache(t, c)
	c.ObserveExec(1, 200)
	next := c.create(1, 0, "after", "", nil)
	waitCatalogCache(t, c)
	var lookup GenerationLookup
	lookup.Reset(c, time.Now())
	old, ok := lookup.LookupBorn(1, 100)
	if !ok || old.Name() != first.Name() {
		t.Fatal("old socket was renamed after exec", old, ok)
	}
	if next.validAfter != 200 {
		t.Fatal("new executable has no exec boundary")
	}
	c.ObserveExec(1, 300)
	waitCatalogCache(t, c)
	if _, ok := c.lookupActive(1); ok {
		t.Fatal("exec retained active metadata")
	}
}
func TestMetadataLossInvalidatesLabelsWithoutMutatingBorrowedInfo(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := NewCatalog(ctx)
	info := c.create(1, 0, "before", "", nil)
	waitCatalogCache(t, c)
	c.invalidateMetadataOnLoss()
	if _, ok := c.lookupActive(1); ok {
		t.Fatal("perf loss retained potentially stale labels")
	}
	if info.Name() != "before" || info.deleted {
		t.Fatal("reader's metadata snapshot was mutated")
	}
	next := c.create(1, 0, "after", "", nil)
	waitCatalogCache(t, c)
	if actual, ok := c.lookupActive(1); !ok || actual != next {
		t.Fatal("metadata did not recover after loss")
	}
}
func TestNativeMetadataExecWatcherShutdown(t *testing.T) {
	if os.Getenv("DK_EBPF_TEST_METADATA_EXEC") != "1" {
		t.Skip("explicit native exec monitor test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := NewCatalog(ctx)
	w, err := NewProbeWatcher(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if w.metadataExec == nil {
		t.Fatal("metadata exec tracepoint unavailable")
	}
	monitor := w.metadataExec
	cancel()
	if err := w.Stop(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-monitor.done:
	default:
		t.Fatal("metadata reader retained after Stop")
	}
	if err := w.Stop(); err != nil {
		t.Fatal("repeated Stop", err)
	}
}

func TestNativeMetadataSameNameExecBoundary(t *testing.T) {
	fixture := os.Getenv("DK_EBPF_TEST_GO_BIN")
	if (os.Getenv("DK_EBPF_TEST_METADATA_EXEC") != "1" && os.Getenv("DK_EBPF_TEST_METADATA_EXEC") != "tracing") || fixture == "" {
		t.Skip("explicit initial PID namespace fixture")
	}
	if os.Geteuid() != 0 {
		t.Skip("native BPF privileges required")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := NewCatalog(ctx)
	tracing := os.Getenv("DK_EBPF_TEST_METADATA_EXEC") == "tracing"
	hotplug := os.Getenv("DK_EBPF_TEST_CPU_HOTPLUG") == "1"
	if hotplug {
		// Explicitly opt in only inside an isolated two-or-more-CPU guest.
		const online = "/sys/devices/system/cpu/cpu1/online"
		initial, err := os.ReadFile(online)
		if err != nil || strings.TrimSpace(string(initial)) != "1" {
			t.Fatal("hotplug guest must start with CPU 1 online", err)
		}
		t.Cleanup(func() {
			if err := os.WriteFile(online, initial, 0600); err != nil {
				t.Error("restore CPU 1", err)
			}
		})
		if err := os.WriteFile(online, []byte("0"), 0600); err != nil {
			t.Fatal("offline CPU 1", err)
		}
	}
	if tracing {
		c.allowTrace = true
		c.nameWhitelist = map[string]struct{}{"app": {}}
	}
	watcher, err := NewProbeWatcher(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := watcher.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer watcher.Stop()
	if (!tracing && watcher.metadataExec == nil) || (tracing && watcher.Runtime == nil) {
		t.Fatal("exec capability unavailable")
	}
	root := t.TempDir()
	before := filepath.Join(root, "before", "app")
	after := filepath.Join(root, "after", "app")
	for _, path := range []string{before, after} {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		input, err := os.Open(fixture)
		if err != nil {
			t.Fatal(err)
		}
		output, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0700)
		if err != nil {
			input.Close()
			t.Fatal(err)
		}
		_, err = io.Copy(output, input)
		input.Close()
		output.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	command := exec.Command(before, "-mode=exec", "-next="+after)
	input, err := command.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	command.Stderr = os.Stderr
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if command.ProcessState == nil {
			command.Process.Kill()
			command.Wait()
		}
	}()
	reader := bufio.NewReader(output)
	ready := func() {
		line, err := reader.ReadString('\n')
		if err != nil || line != "GOID_READY\n" {
			t.Fatal("readiness", line, err)
		}
	}
	ready()
	pid := command.Process.Pid
	epoch := func() uint64 { c.execMu.RLock(); defer c.execMu.RUnlock(); return c.execAt[pid] }
	waitEpoch := func(previous uint64) uint64 {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if at := epoch(); at > previous {
				return at
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("exec event not observed", pid)
		return 0
	}
	firstEpoch := waitEpoch(0)
	_, first, err := c.Resolve(pid)
	if err != nil {
		t.Fatal(err)
	}
	waitCatalogCache(t, c)
	firstStart := first.startTime
	if hotplug {
		c.execMu.RLock()
		previous := c.metadataEpoch
		c.execMu.RUnlock()
		if err := os.WriteFile("/sys/devices/system/cpu/cpu1/online", []byte("1"), 0600); err != nil {
			t.Fatal("online CPU 1", err)
		}
		deadline := time.Now().Add(3 * time.Second)
		covered := false
		for time.Now().Before(deadline) {
			c.execMu.RLock()
			covered = c.metadataEpoch > previous
			c.execMu.RUnlock()
			if covered {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if !covered {
			t.Fatal("CPU online did not refresh exec coverage and invalidate metadata")
		}
		if current, ok := c.lookupActive(pid); ok && current == first {
			t.Fatal("CPU coverage gap retained old metadata")
		}
		tasks, err := os.ReadDir(filepath.Join("/proc", strconv.Itoa(pid), "task"))
		if err != nil {
			t.Fatal(err)
		}
		var affinity unix.CPUSet
		affinity.Set(1)
		for _, task := range tasks {
			tid, err := strconv.Atoi(task.Name())
			if err != nil {
				t.Fatal(err)
			}
			if err := unix.SchedSetaffinity(tid, &affinity); err != nil {
				t.Fatal("pin exec to newly online CPU", err)
			}
		}
	}
	if _, err := input.Write([]byte("exec\n")); err != nil {
		t.Fatal(err)
	}
	ready()
	secondEpoch := waitEpoch(firstEpoch)
	_, second, err := c.Resolve(pid)
	if err != nil {
		t.Fatal(err)
	}
	waitCatalogCache(t, c)
	if second.startTime != firstStart || second.Name() != first.Name() || second.validAfter != secondEpoch {
		t.Fatal("same-name exec did not preserve PID/start while changing epoch")
	}
	old, ok := c.LookupBorn(pid, firstEpoch+1)
	if hotplug && ok {
		t.Fatal("CPU coverage gap fabricated a pre-gap socket owner")
	} else if !hotplug && (!ok || old.validUntil != secondEpoch) {
		t.Fatal("old socket owner crossed exec boundary", ok)
	}
	fresh, ok := c.LookupBorn(pid, secondEpoch+1)
	if !ok || fresh.validAfter != secondEpoch {
		t.Fatal("new socket inherited prior metadata", ok)
	}
	if _, err := input.Write([]byte("run\n")); err != nil {
		t.Fatal(err)
	}
	input.Close()
	if err := command.Wait(); err != nil {
		t.Fatal(err)
	}
	t.Log("same PID, same comm and starttime exec boundary verified; CPU hotplug:", hotplug)
}

func TestExecRetiredMetadataDoesNotSurviveLoss(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := NewCatalog(ctx)
	c.create(1, 0, "before", "", nil)
	waitCatalogCache(t, c)
	c.ObserveExec(1, 200)
	c.create(1, 0, "after", "", nil)
	waitCatalogCache(t, c)
	c.invalidateMetadataOnLoss()
	if _, ok := c.LookupBorn(1, 100); ok {
		t.Fatal("prior exec metadata survived unknown lost event")
	}
	if _, ok := c.Lookup(1); ok {
		t.Fatal("plain metadata lookup survived unknown lost event")
	}
}

func TestResolutionCannotPublishAcrossExec(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := NewCatalog(ctx)
	before := c.resolutionGeneration(1)
	c.ObserveExec(1, 200)
	if info := c.create(1, 0, "stale", "", nil, before); info != nil {
		t.Fatal("stale file reads were published under new exec")
	}
}

func TestDelayedExecEventCannotRewindMetadata(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := NewCatalog(ctx)
	if !c.ObserveExec(1, 300) {
		t.Fatal("new exec rejected")
	}
	if c.ObserveExec(1, 200) || c.ObserveExec(1, 300) {
		t.Fatal("delayed/duplicate exec accepted")
	}
	info := c.create(1, 0, "current", "", nil)
	if info.validAfter != 300 {
		t.Fatal("exec boundary rewound")
	}
}

func TestPlainLookupDoesNotReturnPreExecLabels(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := NewCatalog(ctx)
	c.create(1, 0, "before", "", nil)
	waitCatalogCache(t, c)
	c.ObserveExec(1, 200)
	waitCatalogCache(t, c)
	if _, ok := c.Lookup(1); ok {
		t.Fatal("plain lookup reported old executable after exec")
	}
	if info, ok := c.LookupBorn(1, 100); !ok || info.Name() != "before" {
		t.Fatal("old socket owner lost", ok)
	}
	if _, ok := c.LookupBorn(1, 201); ok {
		t.Fatal("new socket reported old executable")
	}
}

func TestImmediateResolvePreservesQueuedExecHistory(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := NewCatalog(ctx)
	pid := os.Getpid()
	name, ppid, start, err := readProcessStat(pid)
	if err != nil {
		t.Fatal(err)
	}
	c.create(pid, ppid, name, "", nil, processGeneration{startTime: start})
	waitCatalogCache(t, c)
	c.ObserveExec(pid, 200)
	if _, _, err := c.Resolve(pid); err != nil {
		t.Fatal(err)
	}
	waitCatalogCache(t, c)
	if old, ok := c.LookupBorn(pid, 100); !ok || old.validUntil != 200 {
		t.Fatal("queued history removed by immediate metadata refresh", ok)
	}
}

func TestConcurrentResolutionCannotEraseExecOwner(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := NewCatalog(ctx)
	pid := os.Getpid()
	name, ppid, start, err := readProcessStat(pid)
	if err != nil {
		t.Fatal(err)
	}
	c.create(pid, ppid, name, "", nil, processGeneration{startTime: start})
	waitCatalogCache(t, c)
	var workers sync.WaitGroup
	for i := 0; i < 4; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for {
				select {
				case <-ctx.Done():
					return
				default:
					c.Resolve(pid)
				}
			}
		}()
	}
	defer func() { cancel(); workers.Wait() }()
	for i := 0; i < 100; i++ {
		if _, _, err := c.Resolve(pid); err != nil {
			t.Fatal(err)
		}
		waitCatalogCache(t, c)
		at := uint64(i+1) * 100
		c.ObserveExec(pid, at)
		c.Resolve(pid)
		waitCatalogCache(t, c)
		prior, ok := c.LookupBorn(pid, at-1)
		if !ok || prior.validUntil != at {
			t.Fatalf("exec owner lost at iteration %d: found=%v", i, ok)
		}
	}
}

func TestNativeLeaderThreadExitPreservesInjection(t *testing.T) {
	fixture := os.Getenv("DK_EBPF_TEST_LEADER_EXIT_BIN")
	if fixture == "" {
		t.Skip("explicit initial PID namespace pthread fixture")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := NewCatalog(ctx, WithTracing(true), WithNameWhitelist([]string{"leader-exit-amd"}))
	w, err := NewProbeWatcher(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer w.Stop()
	command := exec.Command(fixture)
	input, err := command.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if command.ProcessState == nil {
			command.Process.Kill()
			command.Wait()
		}
	}()
	line, err := bufio.NewReader(output).ReadString('\n')
	if err != nil || line != "WORKER_READY\n" {
		t.Fatal(line, err)
	}
	pid := command.Process.Pid
	if processExitConfirmed(pid) {
		t.Fatal("live worker lost its zombie leader")
	}
	ns, portal, err := NewNamespaceCatalog().processNamespace(HostProc(strconv.Itoa(pid)))
	if err != nil || ns == 0 || !strings.Contains(portal, "/task/") {
		t.Fatal("live worker namespace discovery", ns, portal, err)
	}
	remaining := int64(16 << 20)
	libs, ok := scanLibraryPIDBudget(pid, regexp.MustCompile("leader-exit"), &remaining)
	if !ok || len(libs) == 0 || !strings.Contains(libs[0], "/task/") {
		t.Fatal("live worker maps discovery", libs, ok)
	}

	_, info, err := c.Resolve(pid)
	if err != nil {
		t.Fatal(err)
	}
	waitCatalogCache(t, c)
	mp, err := w.Runtime.LookupMap(mapProcInject)
	if err != nil {
		t.Fatal(err)
	}
	key := uint32(pid)
	injection := [2]uint64{}
	if err := mp.Update(&key, &injection, ebpf.UpdateAny); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if err := mp.Lookup(&key, &injection); err != nil {
		t.Fatal("leader exit discarded live process injection", err)
	}
	if current, ok := c.lookupActive(pid); !ok || current.Name() != info.Name() {
		t.Fatal("leader exit discarded process labels")
	}
	if _, err := input.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	input.Close()
	if err := command.Wait(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if err := mp.Lookup(&key, &injection); err != nil {
			if !errors.Is(err, ebpf.ErrKeyNotExist) {
				t.Fatal(err)
			}
			t.Log("live worker retained owner; final non-leader exit reclaimed injection")
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("last worker exit leaked PID injection")
}

func TestNativeMetadataStreamRecoveryAndIdempotentStart(t *testing.T) {
	if os.Getenv("DK_EBPF_TEST_METADATA_EXEC") != "1" {
		t.Skip("explicit native exec supervisor test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := NewCatalog(ctx)
	w, err := NewProbeWatcher(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer w.Stop()
	w.Lock()
	first := w.metadataExec
	w.Unlock()
	if first == nil {
		t.Fatal("initial stream unavailable")
	}
	if err := w.Start(ctx); err != nil {
		t.Fatal(err)
	}
	w.Lock()
	same := w.metadataExec
	w.Unlock()
	if same != first {
		t.Fatal("repeated Start duplicated metadata stream")
	}
	first.reader.Close()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		w.Lock()
		current := w.metadataExec
		w.Unlock()
		if current != nil && current != first {
			if err := w.Stop(); err != nil {
				t.Fatal(err)
			}
			if err := w.Start(ctx); err != nil {
				t.Fatal(err)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("closed exec stream did not recover")
}

func TestMetadataGapDoesNotPublishConfidentOwners(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := NewCatalog(ctx)
	c.setMetadataObservation(false)
	c.create(1, 0, "during-gap", "", nil)
	waitCatalogCache(t, c)
	if _, ok := c.Lookup(1); ok {
		t.Fatal("owner trusted while exec observation unavailable")
	}
	c.invalidateMetadataOnLoss()
	c.setMetadataObservation(true)
	c.create(1, 0, "recovered", "", nil)
	waitCatalogCache(t, c)
	if _, ok := c.lookupActive(1); !ok {
		t.Fatal("owner did not recover")
	}
	if _, ok := c.LookupBorn(1, 1); ok {
		t.Fatal("pre-gap socket renamed using post-gap executable")
	}
}
