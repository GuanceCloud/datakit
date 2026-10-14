//go:build linux

package procwatch

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/link"
)

// Deliberately attach the exec producer without a perf reader. Kernel binding
// validation must work even when every userspace exec notification is lost.
func TestNativeExecEpochRejectsLateOldBinding(t *testing.T) {
	path, object := os.Getenv("DK_EBPF_TEST_GO_BIN"), os.Getenv("DK_EBPF_TEST_THREAD_OBJECT")
	if path == "" || object == "" {
		t.Skip("explicit isolated fixtures required")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	catalog := NewCatalog(ctx, WithSelfPID(os.Getpid()), WithTracing(true), WithTraceAllProc(true))
	watcher, err := NewProbeWatcher(catalog)
	if err != nil {
		t.Fatal(err)
	}
	defer watcher.Stop()
	program, err := watcher.Runtime.LookupProgram("tracepoint__sched_process_exec")
	if err != nil {
		t.Fatal(err)
	}
	hook, err := link.Tracepoint("sched", "sched_process_exec", program, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer hook.Close()
	command := exec.Command(path, "-mode=exec", "-next="+path)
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
		t.Helper()
		line, err := reader.ReadString('\n')
		if err != nil || line != "GOID_READY\n" {
			t.Fatal(line, err)
		}
	}
	ready()
	key := uint32(command.Process.Pid)
	epochs, err := watcher.Runtime.LookupMap(mapExecEpoch)
	if err != nil {
		t.Fatal(err)
	}
	var before uint64
	if err := epochs.Lookup(&key, &before); err != nil || before == 0 {
		t.Fatal("initial kernel exec epoch missing", before, err)
	}
	inject, err := watcher.Runtime.LookupMap(mapProcInject)
	if err != nil {
		t.Fatal(err)
	}
	old := procInjectInfo{offset_go_runtime_g_goid: 80, exec_epoch: before}
	if err := inject.Update(&key, &old, ebpf.UpdateAny); err != nil {
		t.Fatal(err)
	}
	if _, err := input.Write([]byte("exec\n")); err != nil {
		t.Fatal(err)
	}
	ready()
	var after uint64
	if err := epochs.Lookup(&key, &after); err != nil || after <= before {
		t.Fatal("same-PID exec did not advance kernel epoch", before, after, err)
	}
	// Reproduce the narrow race: an older analysis finishes after exec and
	// republishes the old injection. The kernel consumer must reject it.
	if err := inject.Update(&key, &old, ebpf.UpdateAny); err != nil {
		t.Fatal(err)
	}
	tids, err := watcher.Runtime.LookupMap(mapTidToGoID)
	if err != nil {
		t.Fatal(err)
	}
	identity := uint64(key)<<32 | uint64(key)
	goID := uint64(0x123456789)
	if err := tids.Update(&identity, &goID, ebpf.UpdateAny); err != nil {
		t.Fatal(err)
	}
	spec, err := ebpf.LoadCollectionSpec(object)
	if err != nil {
		t.Fatal(err)
	}
	replacements, ok := watcher.SharedMaps()
	if !ok {
		t.Fatal("shared process maps missing")
	}
	collection, err := ebpf.NewCollectionWithOptions(spec, ebpf.CollectionOptions{MapReplacements: replacements})
	if err != nil {
		t.Fatal(err)
	}
	defer collection.Close()
	verify := func(want uint64) {
		t.Helper()
		payload := make([]byte, 512)
		binary.LittleEndian.PutUint64(payload, identity)
		_, raw, err := collection.Programs["epoch_identity"].Test(payload)
		if err != nil {
			t.Fatal(err)
		}
		// netdata_meta.goId offset is stable and independently asserted by
		// l7flow ABI tests; keep this private test independent of that package.
		actual := binary.LittleEndian.Uint64(raw[16:24])
		if actual != want {
			t.Fatalf("epoch binding goID=%d want=%d", actual, want)
		}
	}
	verify(0)
	// Recovery must retire old ownership before reattaching, including a
	// different inode. This manual loss repair runs outside the perf callback.
	watcher.bindings = map[int]*ProcessInfo{int(key): {}}
	watcher.catalog.invalidateMetadataOnLoss()
	watcher.reconcileProcess(int(key))
	select {
	case request := <-watcher.attachCh:
		if request.pid != int(key) {
			t.Fatal("wrong recovery PID", request.pid)
		}
		if err := watcher.attachProcess(request); err != nil {
			request.close()
			t.Fatal("loss recovery reattach", err)
		}
		request.close()
	case <-time.After(time.Second):
		t.Fatal("lost exec was not requeued")
	}
	var recovered [5]uint64
	if err := inject.Lookup(&key, &recovered); err != nil || recovered[2] != after {
		t.Fatal("recovered binding has stale epoch", recovered, err)
	}
	verify(goID)
	old.exec_epoch = after
	if err := inject.Update(&key, &old, ebpf.UpdateAny); err != nil {
		t.Fatal(err)
	}
	verify(goID)
	if _, err := input.Write([]byte("run\n")); err != nil {
		t.Fatal(err)
	}
	input.Close()
	if err := command.Wait(); err != nil {
		t.Fatal(err)
	}
	t.Log("actual same-PID exec, dropped notifications and stale post-exec publication rejected", time.Duration(after-before))
}

func TestNativeProcessPerfRecoveryPreservesSharedMaps(t *testing.T) {
	if os.Getenv("DK_EBPF_TEST_GO_BIN") == "" {
		t.Skip("explicit isolated guest required")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	catalog := NewCatalog(ctx, WithTracing(true), WithTraceAllProc(true))
	watcher, err := NewProbeWatcher(catalog)
	if err != nil {
		t.Fatal(err)
	}
	defer watcher.Stop()
	if err := watcher.Runtime.StartRuntime(); err != nil {
		t.Fatal(err)
	}
	epochs, err := watcher.Runtime.LookupMap(mapExecEpoch)
	if err != nil {
		t.Fatal(err)
	}
	key := uint32(0xffffffff)
	value := uint64(99)
	originalFD := epochs.FD()
	if err := epochs.Update(&key, &value, ebpf.UpdateAny); err != nil {
		t.Fatal(err)
	}
	workerContext, stop := context.WithCancel(ctx)
	watcher.stopLoop = stop
	watcher.workers.Add(1)
	go func() { defer watcher.workers.Done(); watcher.watchPerfErrors(workerContext) }()
	watcher.perfErrCh <- errors.New("injected terminal reader error")
	deadline := time.Now().Add(3 * time.Second)
	recovered := false
	for time.Now().Before(deadline) {
		catalog.execMu.RLock()
		ready := catalog.metadataEpoch >= 2 && !catalog.metadataBlocked
		catalog.execMu.RUnlock()
		if ready && atomic.LoadUint32(&watcher.reconcilePending) != 0 {
			recovered = true
			break
		}
		time.Sleep(time.Millisecond)
	}
	if !recovered {
		t.Fatal("terminal process reader error was not repaired")
	}
	var after uint64
	if epochs.FD() != originalFD || epochs.Lookup(&key, &after) != nil || after != value {
		t.Fatal("restart replaced shared process maps")
	}
}

func TestNativeAttachRetryAfterMapCapacityRecovers(t *testing.T) {
	path := os.Getenv("DK_EBPF_TEST_GO_BIN")
	if path == "" {
		t.Skip("explicit isolated guest required")
	}
	t.Setenv(procwatchMapMaxEntriesEnv, "1024")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	catalog := NewCatalog(ctx, WithSelfPID(os.Getpid()), WithTracing(true), WithTraceAllProc(true))
	watcher, err := NewProbeWatcher(catalog)
	if err != nil {
		t.Fatal(err)
	}
	defer watcher.Stop()
	command := exec.Command(path, "-mode=bench", "-loops=1", "-workers=1")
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
	if line, err := bufio.NewReader(output).ReadString('\n'); err != nil || line != "GOID_READY\n" {
		t.Fatal(line, err)
	}
	inject, err := watcher.Runtime.LookupMap(mapProcInject)
	if err != nil {
		t.Fatal(err)
	}
	info, err := inject.Info()
	if err != nil {
		t.Fatal(err)
	}
	fake := procInjectInfo{}
	for n := uint32(0); n < info.MaxEntries; n++ {
		key := uint32(0xf0000000) + n
		if err := inject.Update(&key, &fake, ebpf.UpdateAny); err != nil {
			t.Fatal("fill private injection map", n, err)
		}
	}
	watcher.enqueueAttach(command.Process.Pid)
	request := <-watcher.attachCh
	if err := watcher.attachProcess(request); err == nil {
		request.close()
		t.Fatal("full map silently accepted binding")
	}
	now := time.Now()
	watcher.finishAttach(request, errors.New("map was full"), now)
	if len(watcher.attachRetries.items) != 1 {
		t.Fatal("failed actual binding was not retained for retry")
	}
	key := uint32(0xf0000000)
	if err := inject.Delete(&key); err != nil {
		t.Fatal(err)
	}
	watcher.enqueueAttachRetries(now.Add(10 * time.Second))
	select {
	case retry := <-watcher.attachCh:
		if retry.pid != command.Process.Pid || retry.startTime != request.startTime || retry.procDirFD != -1 {
			t.Fatal("actual retry changed process identity", retry)
		}
		err := watcher.attachProcess(retry)
		watcher.finishAttach(retry, err, now.Add(10*time.Second))
		if err != nil {
			t.Fatal("same process did not recover after capacity became available", err)
		}
	case <-time.After(time.Second):
		t.Fatal("actual retry was not enqueued")
	}
	key = uint32(command.Process.Pid)
	var recovered [5]uint64
	if err := inject.Lookup(&key, &recovered); err != nil || recovered[0] == 0 {
		t.Fatal("recovered process has no verified Go binding", recovered, err)
	}
	if len(watcher.attachRetries.items) != 0 || len(watcher.pendingAttach) != 0 {
		t.Fatal("successful binding retained retry admission")
	}
	if _, err := input.Write([]byte("run\n")); err != nil {
		t.Fatal(err)
	}
	input.Close()
	if err := command.Wait(); err != nil {
		t.Fatal(err)
	}
	t.Log("real Go process binding retried after private kernel map capacity recovered")
}
