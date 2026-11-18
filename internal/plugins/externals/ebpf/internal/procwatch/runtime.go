//go:build linux
// +build linux

//nolint:gosec
package procwatch

//go:generate go run ../c/genlayout -target procwatch

import (
	"bytes"
	"context"
	"debug/buildinfo"
	"debug/dwarf"
	"debug/elf"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/cilium/ebpf"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/hash"
	bpfutil "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
	dkebpf "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/c"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
	"golang.org/x/sys/unix"
)

const schedEventSize = int(unsafe.Sizeof(schedEvent{})) //nolint:gosec

const (
	procwatchAttachBatchSize     = 8
	procwatchAttachInterval      = 50 * time.Millisecond
	procwatchAttachQueueSize     = 1024
	procwatchAttachFuseBacklog   = 512
	procwatchAttachProcFDBudget  = 128
	procwatchAttachFuseCooldown  = 30 * time.Second
	procwatchDetachGracePeriod   = 30 * time.Second
	procwatchDetachSweepPeriod   = 5 * time.Second
	procwatchBinaryCacheMaxCost  = 4096
	procwatchBinaryCacheCounters = 8192
)

const (
	eventFork = 0b1 << iota
	eventExec
	eventExit
)

const (
	mapProcInject = "bmap_procinject"
	mapExecEpoch  = "bmap_exec_epoch"
	mapProcFilter = "bmap_proc_filter"
	mapTidToGoID  = "bmap_tid2goid"
)

const (
	procwatchMapMaxEntriesEnv     = "DK_EBPF_PROCWATCH_MAP_MAX_ENTRIES"
	defaultProcwatchMapMaxEntries = 12800
	minProcwatchMapMaxEntries     = 1024
	maxProcwatchMapMaxEntries     = 1048576
)

var runtimeExecutePrograms = []string{"uprobe__go_runtime_execute"}

type binaryProbeState struct {
	path            string
	uid             string
	inject          *procInjectInfo
	refCnt          int
	pendingDetachAt time.Time
}

type binaryRegistry struct {
	records map[uint64]*binaryProbeState
	limit   int
	mu      sync.RWMutex
}

type binaryResolveResult struct {
	symbol         symbolLocation
	inject         procInjectInfo
	skipReason     string
	symbolSource   string
	goidSource     string
	cacheable      bool
	attachable     bool
	useRegisterABI bool
	pureGo         bool
	staticI386TLS  bool
	taskTLS        bool
}

type ProbeWatcher struct {
	lifeMu       sync.Mutex
	binaryLifeMu sync.Mutex
	started      bool
	metadataExec *metadataExecWatcher
	exitChecks   map[int]uint64
	Runtime      *bpfutil.Runtime

	catalog          *Catalog
	binaries         *binaryRegistry
	binCache         cacheStore
	perfErrCh        chan error
	reconcilePending uint32
	attachCh         chan attachRequest
	selfPID          int

	sync.Mutex
	pendingAttach    map[int]attachRequest
	bindings         map[int]*ProcessInfo
	stopLoop         context.CancelFunc
	goSyscallTried   bool
	goSyscallMode    uint64
	goSyscall        *goSyscallHooks
	goSyscallProgram *ebpf.Program
	forceScheduler   bool
	workers          sync.WaitGroup
	attachFuseUntil  time.Time
	attachRetries    attachRetryQueue
	stopping         bool
}

type attachRequest struct {
	pid             int
	startTime       uint64
	procDirFD       int
	urgent          bool
	retryAttempt    uint8
	generation      [2]uint64
	generationReady bool
}

func newBinaryRegistry() *binaryRegistry {
	return &binaryRegistry{
		records: make(map[uint64]*binaryProbeState),
		limit:   int(procwatchMapMaxEntries()),
	}
}

type binaryIdentity struct {
	path    string
	dev     uint64
	inode   uint64
	size    int64
	mtimeNs int64
	ctimeNs int64
}

func resolveBinaryIdentity(path string) (*binaryIdentity, error) {
	if path == "" {
		return nil, fmt.Errorf("empty binary path")
	}

	var stat unix.Stat_t
	if err := unix.Stat(path, &stat); err != nil {
		return nil, err
	}

	return &binaryIdentity{
		path:    path,
		dev:     stat.Dev,
		inode:   stat.Ino,
		size:    stat.Size,
		mtimeNs: stat.Mtim.Nano(),
		ctimeNs: stat.Ctim.Nano(),
	}, nil
}

func (id *binaryIdentity) Key() uint64 {
	if id == nil {
		return 0
	}

	var scratch [8]byte
	hashKey := func(h uint64, value uint64) uint64 {
		binary.LittleEndian.PutUint64(scratch[:], value)
		return hash.Fnv1aHashAddByte(h, scratch[:])
	}

	h := hash.Fnv1aNew()
	h = hashKey(h, id.dev)
	h = hashKey(h, id.inode)
	h = hashKey(h, uint64(id.size))
	h = hashKey(h, uint64(id.mtimeNs))
	h = hashKey(h, uint64(id.ctimeNs))
	return h
}

func (id *binaryIdentity) UID() string {
	if id == nil {
		return ""
	}
	return shortID(
		fmt.Sprintf("%d", id.dev),
		fmt.Sprintf("%d", id.inode),
		fmt.Sprintf("%d", id.size),
		fmt.Sprintf("%d", id.mtimeNs),
		fmt.Sprintf("%d", id.ctimeNs),
	)
}

func (r *binaryRegistry) checkIdentity(identity *binaryIdentity) (*binaryProbeState, uint64, bool, error) {
	key := identity.Key()
	r.mu.Lock()
	defer r.mu.Unlock()
	if last, ok := r.records[key]; ok {
		return last, key, false, nil
	}
	if len(r.records) >= r.limit && r.limit > 0 {
		return nil, 0, false, errors.New("procwatch binary registry budget full")
	}
	fresh := &binaryProbeState{
		path:            identity.path,
		uid:             identity.UID(),
		pendingDetachAt: time.Now().Add(procwatchDetachGracePeriod),
	}
	r.records[key] = fresh
	return fresh, key, true, nil
}

// Acquire under the same binary lifecycle lock as expiry and detachment. The
// temporary reference covers slow file analysis and publication without holding
// that lock over ELF/DWARF reads. Successful PID bindings take their own refs.
func (w *ProbeWatcher) acquireBinary(path string) (*binaryProbeState, uint64, bool, error) {
	identity, err := resolveBinaryIdentity(path)
	if err != nil {
		return nil, 0, false, err
	}
	w.binaryLifeMu.Lock()
	defer w.binaryLifeMu.Unlock()
	state, key, refresh, err := w.binaries.checkIdentity(identity)
	if err == nil {
		w.binaries.AddRef(key)
	}
	return state, key, refresh, err
}

func (r *binaryRegistry) Inject(hash uint64, inject *procInjectInfo) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if state, ok := r.records[hash]; ok {
		state.inject = inject
	}
}

func (r *binaryRegistry) ClearInject(hash uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if state, ok := r.records[hash]; ok {
		state.inject = nil
	}
}

func (r *binaryRegistry) AddRef(hash uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if state, ok := r.records[hash]; ok {
		state.refCnt++
		state.pendingDetachAt = time.Time{}
	}
}

func (r *binaryRegistry) Release(hash uint64, now time.Time, grace time.Duration) (*binaryProbeState, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	state, ok := r.records[hash]
	if !ok {
		return nil, false
	}

	if state.refCnt > 0 {
		state.refCnt--
	}
	if state.refCnt <= 0 {
		if grace <= 0 {
			delete(r.records, hash)
			return state, true
		}
		if state.pendingDetachAt.IsZero() {
			state.pendingDetachAt = now.Add(grace)
		}
		return nil, false
	}

	return nil, false
}

func (r *binaryRegistry) CollectExpired(now time.Time) []*binaryProbeState {
	r.mu.Lock()
	defer r.mu.Unlock()

	expired := make([]*binaryProbeState, 0)
	for hash, state := range r.records {
		if state == nil || state.refCnt > 0 || state.pendingDetachAt.IsZero() || now.Before(state.pendingDetachAt) {
			continue
		}
		expired = append(expired, state)
		delete(r.records, hash)
	}
	return expired
}

func (r *binaryRegistry) Reset() {
	r.mu.Lock()
	r.records = make(map[uint64]*binaryProbeState)
	r.mu.Unlock()
}

func NewProbeWatcher(catalog *Catalog) (*ProbeWatcher, error) {
	watcher := &ProbeWatcher{
		catalog:       catalog,
		binaries:      newBinaryRegistry(),
		binCache:      newManagedCache(procwatchBinaryCacheMaxCost, procwatchBinaryCacheCounters),
		perfErrCh:     make(chan error, 8),
		attachCh:      make(chan attachRequest, procwatchAttachQueueSize),
		pendingAttach: make(map[int]attachRequest),
	}

	if catalog == nil || !catalog.allowTrace || !catalog.traceTargetConfigured() {
		return watcher, nil
	}

	perfRingBufferSize := bpfutil.SmallPerfRingBufferSize()
	runtime := &bpfutil.Runtime{
		Probes: []*bpfutil.HookSpec{
			{ID: bpfutil.HookID{Program: "tracepoint__sched_process_exec"}},
			{ID: bpfutil.HookID{Program: "tracepoint__sched_process_exit"}},
		},
		Streams: []*bpfutil.PerfStream{
			{
				Map: bpfutil.Map{Name: "process_sched_event"},
				PerfStreamOptions: bpfutil.PerfStreamOptions{
					PerfRingBufferSize: perfRingBufferSize,
					Watermark:          bpfutil.PerfWatermark(perfRingBufferSize),
					PerfErrChan:        watcher.perfErrCh,
					CPUChangeHandler: func() {
						catalog.invalidateMetadataOnLoss()
						atomic.StoreUint32(&watcher.reconcilePending, 1)
					},
					LostHandler: func(cpu int, count uint64, stream *bpfutil.PerfStream, runtime *bpfutil.Runtime) {
						exporter.AddPerfLost("procwatch", stream.Name, count)
						catalog.invalidateMetadataOnLoss()
						atomic.StoreUint32(&watcher.reconcilePending, 1)
					},
					DataHandler: watcher.handleEvent,
				},
			},
		},
	}

	loadSpec := bpfutil.LoadSpec{
		RLimit:        &unix.Rlimit{Cur: math.MaxUint64, Max: math.MaxUint64},
		MapMaxEntries: procwatchMapMaxEntriesOverride(),
	}
	buf, err := dkebpf.ProcessSchedBin()
	if err != nil {
		return nil, fmt.Errorf("process_sched.o: %w", err)
	}
	if err := runtime.LoadFromReader(bytes.NewReader(buf), loadSpec); err != nil {
		return nil, fmt.Errorf("load procwatch runtime: %w", err)
	}

	watcher.Runtime = runtime
	return watcher, nil
}

func procwatchMapMaxEntriesOverride() map[string]uint32 {
	entries := procwatchMapMaxEntries()
	return map[string]uint32{
		mapProcInject: entries,
		mapExecEpoch:  entries,
		mapProcFilter: entries,
		mapTidToGoID:  entries,
	}
}

func procwatchMapMaxEntries() uint32 {
	raw := strings.TrimSpace(os.Getenv(procwatchMapMaxEntriesEnv))
	if raw == "" {
		return defaultProcwatchMapMaxEntries
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		log.Warnf("invalid %s=%q, use default %d",
			procwatchMapMaxEntriesEnv, raw, defaultProcwatchMapMaxEntries)
		return defaultProcwatchMapMaxEntries
	}
	if n < minProcwatchMapMaxEntries {
		return minProcwatchMapMaxEntries
	}
	if n > maxProcwatchMapMaxEntries {
		return maxProcwatchMapMaxEntries
	}
	return uint32(n)
}

func (w *ProbeWatcher) Start(ctx context.Context) (result error) {
	if w == nil {
		return nil
	}
	w.lifeMu.Lock()
	defer func() {
		if result != nil {
			result = errors.Join(result, w.stopLocked())
		}
		w.lifeMu.Unlock()
	}()
	if w.started {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	w.selfPID = os.Getpid()
	// A zero-value catalog cannot consume exec events. Avoid starting a kernel
	// reader or its retry supervisor before both metadata caches exist.
	if w.catalog == nil || w.catalog.active == nil || w.catalog.deleted == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	w.setStopping(false)
	ctx, cancel := context.WithCancel(ctx)
	w.Lock()
	w.stopLoop = cancel
	w.Unlock()
	if w.Runtime == nil {
		watcher, err := startMetadataExecWatcher(w.catalog)
		if err != nil {
			w.catalog.setMetadataObservation(false)
			exporter.RecordKernelFunctionStatus("procwatch", "metadata_exec", "sched_process_exec", "unavailable", err.Error())
		} else {
			w.Lock()
			w.metadataExec = watcher
			w.Unlock()
			w.catalog.setMetadataObservation(true)
			exporter.RecordKernelFunctionStatus("procwatch", "metadata_exec", "sched_process_exec", "available", "")
		}
		w.workers.Add(1)
		go func() { defer w.workers.Done(); w.watchMetadataExec(ctx) }()
		w.started = true
		return nil
	}

	processes, err := listProcessIDs()
	if err != nil {
		return fmt.Errorf("enumerate processes before starting probes: %w", err)
	}

	if err := w.Runtime.StartRuntime(); err != nil {
		return err
	}

	w.workers.Add(4)
	go func() { defer w.workers.Done(); w.watchPerfErrors(ctx) }()
	go func() { defer w.workers.Done(); w.reconcileProcesses(ctx) }()
	go func() { defer w.workers.Done(); w.attachLoop(ctx) }()
	go func() { defer w.workers.Done(); w.detachUnusedBinaries(ctx) }()

	filter := func() func(int) {
		mp, err := w.Runtime.LookupMap(mapProcFilter)
		if err != nil {
			return func(int) {}
		}
		return func(pid int) {
			key := uint32(pid)
			value := procFilterInfo{disable: 1}
			if err := mp.Update(&key, &value, ebpf.UpdateAny); err != nil {
				log.Info(err)
			}
		}
	}()
	w.catalog.SetKernelFilter(filter)

	w.bootstrapExistingProcesses(processes)
	w.started = true
	return nil
}

func (w *ProbeWatcher) Stop() error {
	if w == nil {
		return nil
	}
	w.lifeMu.Lock()
	defer w.lifeMu.Unlock()
	return w.stopLocked()
}

func (w *ProbeWatcher) stopLocked() error {
	w.started = false
	w.setStopping(true)
	w.Lock()
	cancel := w.stopLoop
	w.stopLoop = nil
	w.Unlock()
	if cancel != nil {
		cancel()
	}
	w.Lock()
	metadata := w.metadataExec
	w.metadataExec = nil
	w.Unlock()
	metadata.close()
	w.workers.Wait()
	w.dropAttachBacklog(nil)
	if cache, ok := w.binCache.(interface{ Close() }); ok {
		cache.Close()
	}
	if w.Runtime == nil {
		return nil
	}
	w.Lock()
	clear(w.bindings)
	clear(w.exitChecks)
	w.Unlock()
	if w.binaries != nil {
		w.binaries.Reset()
	}
	return errors.Join(w.closeGoSyscallTracking(), w.Runtime.Shutdown())
}

func (w *ProbeWatcher) SharedMaps() (map[string]*ebpf.Map, bool) {
	if w == nil || w.Runtime == nil {
		return nil, false
	}

	result := make(map[string]*ebpf.Map, 4)
	tid2goid, err := w.Runtime.LookupMap(mapTidToGoID)
	if err != nil {
		return nil, false
	}
	procFilter, err := w.Runtime.LookupMap(mapProcFilter)
	if err != nil {
		return nil, false
	}

	inject, err := w.Runtime.LookupMap(mapProcInject)
	if err != nil {
		return nil, false
	}
	epoch, err := w.Runtime.LookupMap(mapExecEpoch)
	if err != nil {
		return nil, false
	}
	result[mapExecEpoch] = epoch
	result[mapProcInject] = inject
	result[mapTidToGoID] = tid2goid
	result[mapProcFilter] = procFilter
	return result, true
}

func (w *ProbeWatcher) watchPerfErrors(ctx context.Context) {
	for {
		select {
		case err, ok := <-w.perfErrCh:
			if !ok {
				return
			}
			if err == nil {
				continue
			}
			w.catalog.setMetadataObservation(false)
			exporter.IncPerfReadError("procwatch", "process_sched_event")
			log.Warnf("procwatch perf stream stopped: %v", err)
			for ctx.Err() == nil {
				err = w.Runtime.RestartPerfStream("process_sched_event")
				if err == nil {
					w.catalog.invalidateMetadataOnLoss()
					w.catalog.setMetadataObservation(true)
					atomic.StoreUint32(&w.reconcilePending, 1)
					exporter.RecordKernelFunctionStatus("procwatch", "process_sched_event", "sched_process_exec", "available", "")
					break
				}
				exporter.RecordKernelFunctionStatus("procwatch", "process_sched_event", "sched_process_exec", "unavailable", err.Error())
				timer := time.NewTimer(time.Second)
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
			}
		case <-ctx.Done():
			return
		}
	}
}

// Repair missed exec/exit notifications outside the perf callback. Loss is
// exceptional; ordinary operation does not add a periodic executable scan.
func (w *ProbeWatcher) reconcileProcesses(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var remaining []int
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if len(remaining) == 0 && atomic.SwapUint32(&w.reconcilePending, 0) != 0 {
				pids, err := listProcessIDs()
				if err != nil {
					atomic.StoreUint32(&w.reconcilePending, 1)
					continue
				}
				w.Lock()
				remaining = make([]int, 0, len(pids)+len(w.bindings))
				for pid := range w.bindings {
					remaining = append(remaining, pid)
				}
				w.Unlock()
				remaining = append(remaining, pids...)
			}
			count := min(256, len(remaining))
			for _, pid := range remaining[:count] {
				if ctx.Err() != nil {
					return
				}
				w.reconcileProcess(pid)
			}
			remaining = remaining[count:]
			if len(remaining) == 0 {
				remaining = nil
			}
		}
	}
}

func (w *ProbeWatcher) reconcileProcess(pid int) {
	if pid <= 0 || pid == w.selfPID || w.Runtime == nil {
		return
	}
	if processExitConfirmed(pid) {
		w.releaseProcess(pid)
		return
	}
	if w.retireStaleBinding(pid) {
		w.enqueueAttach(pid)
	}
}

// Return true for an unbound/missed-exec PID. Ownership and the map checks
// share the lock with final publication; queuing happens after unlocking.
func (w *ProbeWatcher) retireStaleBinding(pid int) bool {
	w.Lock()
	defer w.Unlock()
	_, bound := w.bindings[pid]
	if bound {
		injectMap, err := w.Runtime.LookupMap(mapProcInject)
		if err != nil {
			return false
		}
		epochMap, err := w.Runtime.LookupMap(mapExecEpoch)
		if err != nil {
			return false
		}
		key := uint32(pid)
		var injected procInjectInfo
		var epoch uint64
		injectErr := injectMap.Lookup(unsafe.Pointer(&key), unsafe.Pointer(&injected))
		epochErr := epochMap.Lookup(&key, &epoch)
		if injectErr == nil && epochErr == nil && injected.exec_epoch == epoch {
			return false
		}
		// A missed exec may change the actual inode. Drop its old ownership
		// before reattachment, otherwise the old PID binding blocks publication.
		w.releaseProcessBindingLocked(pid)
	}
	return true
}

func (w *ProbeWatcher) handleEvent(cpu int, data []byte, _ *bpfutil.PerfStream, _ *bpfutil.Runtime) {
	if len(data) < schedEventSize {
		log.Debugf("drop short process sched event: got %d want >= %d", len(data), schedEventSize)
		return
	}

	event := (*schedEvent)(unsafe.Pointer(&data[0]))

	switch event.status {
	case eventFork:
		if w.catalog != nil && !w.catalog.allowTrace {
			w.catalog.ResolveLater(int(event.nxt_pid))
			return
		}
		w.enqueueAttach(int(event.nxt_pid))
	case eventExec:
		procName := schedEventCommString(event)
		log.Debugf("procwatch exec event pid=%d name=%s", int(event.nxt_pid), procName)
		if w.catalog != nil && !w.catalog.ObserveExec(int(event.nxt_pid), event.timestamp) {
			return
		}
		w.releaseProcessBinding(int(event.nxt_pid))
		if w.catalog != nil && !w.catalog.allowTrace {
			w.catalog.ResolveLater(int(event.nxt_pid))
			return
		}
		w.enqueueAttachWithPriority(int(event.nxt_pid), w.catalog.shouldPrioritizeAttachByName(procName))
	case eventExit:
		w.observeThreadExit(int(event.nxt_pid), event.timestamp)
	}
}

func schedEventCommString(event *schedEvent) string {
	if event == nil {
		return ""
	}
	var comm [16]byte
	for i := range comm {
		comm[i] = event.comm[i]
	}
	return schedCommString(comm[:])
}

func schedCommString(comm []byte) string {
	if idx := bytes.IndexByte(comm, 0); idx >= 0 {
		comm = comm[:idx]
	}
	return string(comm)
}

func (w *ProbeWatcher) detachBinary(state *binaryProbeState, processName string) {
	if w.Runtime == nil || state == nil || state.uid == "" {
		return
	}
	uid := state.uid
	for _, program := range runtimeExecutePrograms {
		if _, exists := w.Runtime.LookupHook(bpfutil.HookID{UID: uid, Program: program}); !exists {
			continue
		}
		if err := w.Runtime.DetachHookSpec(bpfutil.HookID{UID: uid, Program: program}); err != nil {
			log.Warn(err)
		} else {
			log.Infof("DetachHook: %s, ShortID: %s, name: %s", state.path, uid, processName)
		}
	}
}

func (w *ProbeWatcher) releaseProcess(pid int) {
	w.Lock()
	w.attachRetries.remove(pid)
	w.Unlock()
	w.releaseProcessBinding(pid)
	if w.Runtime != nil {
		if epochs, err := w.Runtime.LookupMap(mapExecEpoch); err == nil {
			key := uint32(pid)
			_ = epochs.Delete(&key)
		}
	}
	if w.catalog != nil {
		w.catalog.Delete(pid)
		if w.Runtime != nil {
			if filter, err := w.Runtime.LookupMap(mapProcFilter); err == nil {
				key := uint32(pid)
				_ = filter.Delete(&key)
			}
		}
	}
}
func (w *ProbeWatcher) releaseProcessBinding(pid int) {
	if w.catalog == nil {
		return
	}

	w.Lock()
	defer w.Unlock()
	w.releaseProcessBindingLocked(pid)
}

func (w *ProbeWatcher) releaseProcessBindingLocked(pid int) {
	w.deleteProcInject(pid)
	info := w.bindings[pid]
	delete(w.bindings, pid)
	if info != nil && info.probeRef && info.BinHash() != 0 && w.binaries != nil {
		if state, detach := w.binaries.Release(info.BinHash(), time.Now(), procwatchDetachGracePeriod); detach {
			w.detachBinary(state, info.Name())
		}
		info.probeRef = false
		info.binHash = 0
		info.probeUID = ""
	}
}

func (w *ProbeWatcher) deleteProcInject(pid int) {
	if pid <= 0 || w.Runtime == nil {
		return
	}

	mp, err := w.Runtime.LookupMap(mapProcInject)
	if err != nil {
		log.Debugf("lookup proc inject map failed for pid %d: %v", pid, err)
		return
	}

	pid32 := uint32(pid)
	if err := mp.Delete(unsafe.Pointer(&pid32)); err != nil && !errors.Is(err, ebpf.ErrKeyNotExist) {
		log.Debugf("delete proc inject failed for pid %d: %v", pid, err)
	}
}

func (w *ProbeWatcher) attachProcess(req attachRequest) error {
	if req.pid <= 0 {
		return fmt.Errorf("pid <= 0")
	}

	if !w.currentAttachGeneration(req) {
		return nil
	}
	if req.startTime != 0 {
		var (
			currentStartTime uint64
			err              error
		)
		if req.procDirFD >= 0 {
			currentStartTime, err = readProcessStartTimeFromProcFD(req.procDirFD, req.pid)
		} else {
			currentStartTime, err = readProcessStartTime(req.pid)
		}
		if err != nil {
			if shouldLogResolveError(err) {
				log.Debugf("skip stale procwatch attach for pid %d: %v", req.pid, err)
			}
			if isProcessGoneError(err) || errors.Is(err, unix.ENOTDIR) || errors.Is(err, unix.ESRCH) {
				return nil
			}
			return fmt.Errorf("validate queued process: %w", err)
		}
		if currentStartTime != req.startTime {
			log.Debugf("skip stale procwatch attach for pid %d: queued start=%d current=%d",
				req.pid, req.startTime, currentStartTime)
			return nil
		}
	}

	var (
		binPath string
		info    *ProcessInfo
		err     error
	)
	if req.procDirFD >= 0 {
		binPath, info, err = w.catalog.ResolveWithProcFD(req.pid, req.procDirFD)
	} else {
		binPath, info, err = w.catalog.Resolve(req.pid)
	}
	if err != nil {
		return err
	}
	if info == nil {
		log.Debugf("skip procwatch attach for pid %d: resolved no process info", req.pid)
		return nil
	}
	if info.deleted {
		log.Debugf("skip procwatch attach for pid %d (%s): process already marked deleted", req.pid, info.Name())
		return nil
	}
	if w.Runtime == nil {
		log.Debugf("skip procwatch attach for pid %d (%s): runtime unavailable", req.pid, info.Name())
		return nil
	}
	if !info.Traceable() || binPath == "" {
		log.Debugf("skip procwatch attach for pid %d (%s): traceable=%v bin=%q collectable=%v",
			req.pid, info.Name(), info.Traceable(), binPath, info.Collectable())
		return nil
	}

	// Pin the resolved namespace file through analysis and attachment. Reopening
	// its original path after an exec/rename could otherwise attach another inode.
	binaryFile, err := openProcessExecutable(req.pid, req.procDirFD)
	if err != nil {
		return err
	}
	defer func() {
		if err := binaryFile.Close(); err != nil {
			log.Debugf("close binary: %v", err)
		}
	}()
	stablePath := fmt.Sprintf("/proc/self/fd/%d", binaryFile.Fd())
	state, binKey, refresh, err := w.acquireBinary(stablePath)
	if err != nil {
		return err
	}
	// Keep ownership on every return, including failed analysis, stale exec and
	// publication errors. Only idle records enter the normal restart grace.
	defer func() { w.binaries.Release(binKey, time.Now(), procwatchDetachGracePeriod) }()

	if !refresh && state.inject == nil {
		refresh = true
	}
	if !refresh {
		w.Lock()
		defer w.Unlock()
		epoch, err := w.prepareBindingEpoch(req.pid)
		if err != nil {
			return err
		}
		if err := w.validateAttach(req, info, binKey); err != nil {
			return err
		}
		if state.inject != nil {
			mp, err := w.Runtime.LookupMap(mapProcInject)
			if err != nil {
				return fmt.Errorf("get bpf map %s failed: %w", mapProcInject, err)
			}
			pidInjection := *state.inject
			pidInjection.exec_epoch = epoch
			pid32 := uint32(req.pid)
			if err := mp.Update(unsafe.Pointer(&pid32), unsafe.Pointer(&pidInjection), ebpf.UpdateAny); err != nil {
				return err
			}
			if _, owned := w.bindings[req.pid]; !owned {
				w.binaries.AddRef(binKey)
				ownedInfo := *info
				ownedInfo.probeRef = true
				ownedInfo.binHash = binKey
				ownedInfo.probeUID = state.uid
				if w.bindings == nil {
					w.bindings = make(map[int]*ProcessInfo)
				}
				w.bindings[req.pid] = &ownedInfo
			}
		}
		return nil
	}

	resolved, err := w.resolveBinaryAttachInfo(binKey, stablePath)
	if err != nil {
		return err
	}
	if !resolved.attachable {
		if resolved.skipReason != "" {
			log.Debugf("skip procwatch uprobe attach for %s: %s", binPath, resolved.skipReason)
		}
		return nil
	}
	direct := (resolved.pureGo && (resolved.useRegisterABI || resolved.staticI386TLS) || resolved.taskTLS) && !w.forceScheduler && w.ensureGoSyscallTracking()
	if direct && !resolved.pureGo && w.goSyscallMode == 2 {
		direct = false
	}
	injection := resolved.inject
	if direct {
		injection.go_use_register = w.goSyscallMode
	}
	if resolved.goidSource == "fallback" {
		log.Warnf("procwatch using fallback runtime.g.goid offset for %s; binary DWARF unavailable", binPath)
	}
	if resolved.symbolSource != "" && resolved.symbolSource != "gopclntab" {
		log.Infof("procwatch using %s to resolve runtime.execute for %s", resolved.symbolSource, binPath)
	}

	uid := state.uid
	attached := direct
	attachedPrograms := make([]string, 0, len(runtimeExecutePrograms))
	for _, program := range runtimeExecutePrograms {
		if direct {
			break
		}
		err := w.Runtime.AttachHook(bpfutil.HookSpec{
			ID:           bpfutil.HookID{UID: uid, Program: program},
			UprobeOffset: resolved.symbol.Start,
			BinaryPath:   stablePath,
		})
		if err != nil {
			log.Warn(err)
			continue
		}
		attached = true
		attachedPrograms = append(attachedPrograms, program)
		log.Infof("AddHooK: %s, ShortID: %s, name: %s, pid: %d", binPath, uid, info.Name(), req.pid)
	}
	if !attached {
		return fmt.Errorf("no runtime.execute hook attached for %s", binPath)
	}
	w.Lock()
	defer w.Unlock()
	epoch, err := w.prepareBindingEpoch(req.pid)
	if err != nil {
		return err
	}
	injection.exec_epoch = epoch
	if err := w.validateAttach(req, info, binKey); err != nil {
		return err
	}
	if _, owned := w.bindings[req.pid]; !owned {
		mp, err := w.Runtime.LookupMap(mapProcInject)
		if err != nil {
			for _, program := range attachedPrograms {
				if err := w.Runtime.DetachHookSpec(bpfutil.HookID{UID: uid, Program: program}); err != nil {
					log.Warn(err)
				}
			}
			return fmt.Errorf("get bpf map %s failed: %w", mapProcInject, err)
		}
		pid32 := uint32(req.pid)
		if err := mp.Update(unsafe.Pointer(&pid32), unsafe.Pointer(&injection), ebpf.UpdateAny); err != nil {
			for _, program := range attachedPrograms {
				if err := w.Runtime.DetachHookSpec(bpfutil.HookID{UID: uid, Program: program}); err != nil {
					log.Warn(err)
				}
			}
			w.binaries.ClearInject(binKey)
			state.inject = nil
			return err
		}
		inject := injection
		w.binaries.Inject(binKey, &inject)
		w.binaries.AddRef(binKey)
		ownedInfo := *info
		ownedInfo.binHash = binKey
		ownedInfo.probeUID = uid
		ownedInfo.probeRef = true
		if w.bindings == nil {
			w.bindings = make(map[int]*ProcessInfo)
		}
		w.bindings[req.pid] = &ownedInfo
	}

	return nil
}

type binaryResolveFailure struct {
	err   error
	until time.Time
}

func (w *ProbeWatcher) resolveBinaryAttachInfo(binKey uint64, binPath string) (*binaryResolveResult, error) {
	if w != nil && w.binCache != nil {
		if cached, ok := w.binCache.Get(binKey); ok {
			if result, ok := cached.(*binaryResolveResult); ok && result != nil {
				return result, nil
			}
			if failure, ok := cached.(*binaryResolveFailure); ok && time.Now().Before(failure.until) {
				return nil, failure.err
			}
		}
	}

	var cache cacheStore
	if w != nil {
		cache = w.binCache
	}
	result, err := buildBinaryResolveResultCached(binPath, cache)
	if err != nil {
		// Inode/mtime/ctime identify this analysis generation. A short negative
		// cache coalesces failures across processes without hiding recovery.
		if cache != nil {
			cache.Set(binKey, &binaryResolveFailure{err: err, until: time.Now().Add(10 * time.Second)}, 1)
			if waiter, ok := cache.(interface{ Wait() }); ok {
				waiter.Wait()
			}
		}
		return nil, err
	}

	if result != nil && result.cacheable && w != nil && w.binCache != nil {
		w.binCache.Set(binKey, result, 1)
		if cache, ok := w.binCache.(interface{ Wait() }); ok {
			cache.Wait()
		}
	}
	return result, nil
}

func buildBinaryResolveResult(binPath string) (*binaryResolveResult, error) {
	return buildBinaryResolveResultCached(binPath, nil)
}

func buildBinaryResolveResultCached(binPath string, cache cacheStore) (result *binaryResolveResult, err error) {
	file, err := bpfutil.OpenRegularFile(binPath)
	if err != nil {
		return nil, err
	}
	defer file.Close() //nolint:errcheck
	reader := bpfutil.NewReadBudgetReader(file, 128<<20)
	defer func() {
		reason := ""
		if err != nil {
			reason = "read"
		}
		if reader.Exceeded() || errors.Is(err, bpfutil.ErrFileReadBudget) {
			reason = "budget"
		}
		exporter.ObserveFileRead("procwatch", "binary", reader.BytesRead(), reason)
	}()
	return analyzeBinaryResolve(reader, cache)
}

// Parsing is separate from file ownership. Faulted readers use the same
// analysis, which returns immutable offsets without publishing process bindings.
func analyzeBinaryResolve(reader *bpfutil.ReadBudgetReader, cache cacheStore) (result *binaryResolveResult, err error) {
	elfFile, err := bpfutil.NewELFFile(reader)
	if err != nil {
		return nil, fmt.Errorf("read ELF: %w", err)
	}
	key := binaryAnalysisKey(elfFile)
	if cache != nil && key != "" {
		if value, ok := cache.Get(key); ok {
			if result, ok := value.(*binaryResolveResult); ok {
				return result, nil
			}
		}
	}
	result = &binaryResolveResult{cacheable: true}
	if elfFile.Class == elf.ELFCLASS32 && elfFile.Machine == elf.EM_386 && elfFile.Type == elf.ET_EXEC {
		result.staticI386TLS = true
		for _, program := range elfFile.Progs {
			if program.Type == elf.PT_INTERP {
				result.staticI386TLS = false
				break
			}
		}
	}

	defer func() {
		if result != nil && !result.attachable {
			if cause := reader.ReadError(); cause != nil {
				result, err = nil, fmt.Errorf("binary analysis read: %w", cause)
			} else if reader.Exceeded() {
				result, err = nil, bpfutil.ErrFileReadBudget
			}
		}
		// Unsupported representations may differ across copies of a build
		// (stripped, damaged or incomplete DWARF). Share only verified results;
		// the outer inode cache can still remember an unchanged unsupported file.
		if err == nil && result != nil && result.attachable && result.cacheable && cache != nil && key != "" {
			cache.Set(key, result, 1)
		}
	}()
	var goVersion [2]int
	versionKnown := false
	linuxTarget := false
	buildReader := bpfutil.NewReadBudgetReader(reader, 4<<20)
	if info, err := buildinfo.Read(buildReader); err == nil {
		goVersion, versionKnown = parseGoVersion(info.GoVersion)
		for _, setting := range info.Settings {
			linuxTarget = linuxTarget || (setting.Key == "GOOS" && setting.Value == "linux")
			if setting.Key == "CGO_ENABLED" && setting.Value == "0" {
				result.pureGo = true
			}
		}
	}
	if buildReader.Exceeded() {
		return nil, bpfutil.ErrFileReadBudget
	}
	result.staticI386TLS = result.staticI386TLS && linuxTarget
	var dwarfData *dwarf.Data
	var dwarfErr error
	dwarfLoaded := false
	loadDWARF := func() (*dwarf.Data, error) {
		if !dwarfLoaded {
			dwarfData, dwarfErr = boundedDWARF(elfFile)
			dwarfLoaded = true
		}
		return dwarfData, dwarfErr
	}
	if !versionKnown {
		if data, err := loadDWARF(); err == nil {
			goVersion, versionKnown = resolveGoVersionFromDWARF(data)
		}
	}
	useRegisterABI, err := resolveGoRuntimeRegisterABI(goVersion, versionKnown, runtime.GOARCH)
	if err != nil {
		result.skipReason = err.Error()
		return result, nil
	}
	if (elfFile.Class == elf.ELFCLASS32) != (runtime.GOARCH == "386") {
		result.skipReason = "different Go userspace ABI"
		return result, nil
	}
	symbol, symbolSource, err := findGoRuntimeExecuteWithSource(elfFile, "runtime.execute")
	if err != nil {
		result.skipReason = fmt.Sprintf("resolve runtime.execute: %v", err)
		return result, nil
	}
	goidOffset, known := knownRuntimeGoidOffset(goVersion, runtime.GOARCH)
	goidSource := "version_layout"
	if !known {
		result.pureGo = false
	}
	if !known {
		data, loadErr := loadDWARF()
		err = loadErr
		if err == nil {
			goidOffset, err = getStructFieldOffsetFromDWARF(data, []string{"runtime.g", "g"}, "goid")
		}
		goidSource = "dwarf"
		if err != nil {
			result.skipReason = fmt.Sprintf("unverified GoID layout: %v", err)
			return result, nil
		}
	}
	result.symbol = *symbol
	result.symbolSource = symbolSource
	result.goidSource = goidSource
	result.useRegisterABI = useRegisterABI
	result.attachable = true
	result.inject = procInjectInfo{offset_go_runtime_g_goid: goidOffset}
	// x86 TLS variant II places the sole pointer-sized main-module TLS object
	// at TP-pointerSize. Larger TLS blocks need real symbol/relocation analysis;
	// do not guess the Go slot for those binaries.
	if known && linuxTarget && (runtime.GOARCH == "amd64" || runtime.GOARCH == "386") {
		width := uint64(8)
		if runtime.GOARCH == "386" {
			width = 4
		}
		for _, program := range elfFile.Progs {
			if program.Type == elf.PT_TLS && program.Memsz == width && program.Align <= width {
				result.taskTLS = true
				gm, curg, verified := knownRuntimeMachineLayout(goVersion, runtime.GOARCH)
				result.taskTLS = verified
				result.inject.offset_go_runtime_g_m = gm
				result.inject.offset_go_runtime_m_curg = curg
				break
			}
		}
	}
	if useRegisterABI {
		result.inject.go_use_register = 1
	}
	return result, nil
}

func (w *ProbeWatcher) bootstrapExistingProcesses(pids []int) {
	for _, pid := range pids {
		w.enqueueAttach(pid)
	}
}

func (w *ProbeWatcher) enqueueAttach(pid int) {
	w.enqueueAttachWithPriority(pid, false)
}

func (w *ProbeWatcher) enqueueAttachWithPriority(pid int, urgent bool) {
	if w == nil || pid <= 0 {
		return
	}
	req := attachRequest{pid: pid, urgent: urgent, procDirFD: -1}
	if w.catalog != nil {
		generation := w.catalog.resolutionGeneration(pid)
		req.generation, req.generationReady = [2]uint64{generation.validAfter, generation.metadataEpoch}, true
	}
	if start, err := readProcessStartTime(pid); err == nil {
		req.startTime = start
	}
	w.Lock()
	now := time.Now()
	if w.stopping {
		w.Unlock()
		return
	}
	if previous, pending := w.pendingAttach[pid]; pending {
		// Coalesce notifications while retaining the newest exec/PID identity.
		// The old request's completion will enqueue this replacement once.
		if previous.generation != req.generation || previous.startTime != req.startTime {
			w.pendingAttach[pid] = req
		}
		w.Unlock()
		return
	}
	if now.Before(w.attachFuseUntil) || len(w.pendingAttach) >= procwatchAttachFuseBacklog {
		if !now.Before(w.attachFuseUntil) {
			w.tripAttachFuseLocked(now, "attach_backlog")
		}
		if !w.attachRetries.schedule(req, now) {
			exporter.IncBPFEventDrop("procwatch", "binary_attach", "retry_budget")
		}
		w.Unlock()
		return
	}
	if w.pendingAttach == nil {
		w.pendingAttach = make(map[int]attachRequest)
	}
	w.pendingAttach[pid] = req // Keep metadata only; FD belongs to the queued request.
	w.attachRetries.remove(pid)
	pendingLen := len(w.pendingAttach)
	w.Unlock()
	if pendingLen <= procwatchAttachProcFDBudget {
		if fd, err := openProcessDir(pid); err == nil {
			req.procDirFD = fd
		}
	}
	w.Lock()
	if w.stopping {
		delete(w.pendingAttach, pid)
		w.Unlock()
		req.close()
		return
	}
	w.Unlock()
	select {
	case w.attachCh <- req:
	default:
		req.close()
		w.finishAttach(req, fmt.Errorf("attach queue full"), time.Now())
	}
}

func (w *ProbeWatcher) attachLoop(ctx context.Context) {
	if w == nil {
		return
	}

	ticker := time.NewTicker(procwatchAttachInterval)
	defer ticker.Stop()

	batch := make([]attachRequest, 0, procwatchAttachBatchSize)
	drain := func() {
		if len(batch) == 0 {
			return
		}
		for _, req := range batch {
			err := w.attachProcess(req)
			if err != nil {
				log.Debug(err)
			}
			w.finishAttach(req, err, time.Now())
		}
		batch = batch[:0]
	}

	for {
		select {
		case <-ctx.Done():
			w.setStopping(true)
			batch = w.dropAttachBacklog(batch)
			return
		case req, ok := <-w.attachCh:
			if !ok {
				drain()
				return
			}
			batch = append(batch, req)
			if req.urgent && !w.attachFuseActive() {
				drain()
			} else if len(batch) >= procwatchAttachBatchSize {
				if w.attachFuseActive() {
					batch = w.dropAttachBatch(batch)
				} else {
					drain()
				}
			}
		case now := <-ticker.C:
			w.enqueueAttachRetries(now)
			if w.attachFuseActive() {
				batch = w.dropAttachBatch(batch)
			} else {
				drain()
			}
			w.closeIdleGoSyscallTracking()
		}
	}
}

func (w *ProbeWatcher) dropAttachBatch(batch []attachRequest) []attachRequest {
	if len(batch) == 0 {
		return batch[:0]
	}
	for _, req := range batch {
		w.finishAttach(req, fmt.Errorf("attach admission cooling down"), time.Now())
	}
	return batch[:0]
}

func (w *ProbeWatcher) setStopping(stopping bool) {
	if w == nil {
		return
	}
	w.Lock()
	w.stopping = stopping
	if stopping {
		w.attachRetries = attachRetryQueue{}
	}
	w.Unlock()
}

func (w *ProbeWatcher) dropAttachBacklog(batch []attachRequest) []attachRequest {
	if w == nil {
		return batch[:0]
	}
	batch = w.dropAttachBatch(batch)
	for {
		select {
		case req, ok := <-w.attachCh:
			if !ok {
				return batch[:0]
			}
			w.Lock()
			delete(w.pendingAttach, req.pid)
			w.Unlock()
			req.close()
		default:
			return batch[:0]
		}
	}
}

func (r *attachRequest) close() {
	if r == nil || r.procDirFD < 0 {
		return
	}
	_ = unix.Close(r.procDirFD)
	r.procDirFD = -1
}

func (w *ProbeWatcher) attachFuseActive() bool {
	if w == nil {
		return false
	}
	w.Lock()
	defer w.Unlock()
	return time.Now().Before(w.attachFuseUntil)
}

func (w *ProbeWatcher) tripAttachFuseLocked(now time.Time, reason string) {
	if w == nil {
		return
	}
	if now.Before(w.attachFuseUntil) {
		return
	}
	w.attachFuseUntil = now.Add(procwatchAttachFuseCooldown)
	log.Warnf("procwatch attach fuse tripped: reason=%s pending=%d cooldown=%s", reason, len(w.pendingAttach), procwatchAttachFuseCooldown)
}

func (w *ProbeWatcher) detachUnusedBinaries(ctx context.Context) {
	if w == nil || w.binaries == nil {
		return
	}

	ticker := time.NewTicker(procwatchDetachSweepPeriod)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.recheckThreadExits()
			w.collectUnusedBinaries(time.Now())
		}
	}
}

// Collection and detachment are one ownership operation: a new attach must not
// reuse the same inode/UID between removing its registry record and closing hooks.
// The separate lock leaves perf callbacks and active PID bindings free to proceed.
func (w *ProbeWatcher) collectUnusedBinaries(now time.Time) {
	w.binaryLifeMu.Lock()
	defer w.binaryLifeMu.Unlock()
	for _, state := range w.binaries.CollectExpired(now) {
		w.detachBinary(state, "")
	}
}

// Called while the ownership mutex is held, immediately before publishing a
// PID injection. Proc metadata caches may evict labels but never own probe refs.
func (w *ProbeWatcher) validateAttach(req attachRequest, info *ProcessInfo, binaryKey ...uint64) error {
	if w.stopping {
		return errors.New("procwatch stopping")
	}
	if _, exists := w.bindings[req.pid]; !exists && len(w.bindings) >= int(procwatchMapMaxEntries()) {
		return errors.New("procwatch binding budget full")
	}
	var start uint64
	var err error
	if req.procDirFD >= 0 {
		start, err = readProcessStartTimeFromProcFD(req.procDirFD, req.pid)
	} else {
		start, err = readProcessStartTime(req.pid)
	}
	if err != nil {
		return err
	}
	if info.startTime != 0 && start != info.startTime {
		return errors.New("process changed during binary analysis")
	}
	if w.catalog != nil {
		current := w.catalog.resolutionGeneration(req.pid)
		if info.validAfter != current.validAfter || info.metadataEpoch != current.metadataEpoch {
			return errors.New("process executed during binary analysis")
		}
	}

	if len(binaryKey) > 0 {
		file, err := openProcessExecutable(req.pid, req.procDirFD)
		if err != nil {
			return err
		}
		defer file.Close() //nolint:errcheck
		identity, err := resolveBinaryIdentity(fmt.Sprintf("/proc/self/fd/%d", file.Fd()))
		if err != nil {
			return err
		}
		if identity.Key() != binaryKey[0] {
			return errors.New("executable changed during binary analysis")
		}
	}
	return nil
}

func openProcessExecutable(pid, procDirFD int) (*os.File, error) {
	if procDirFD >= 0 {
		file, err := openProcFileAt(procDirFD, "exe")
		if err != nil && isProcessGoneError(err) {
			if portal := liveThreadExecutablePortal(pid); portal != "" {
				return bpfutil.OpenRegularFile(portal)
			}
		}
		return file, err
	}
	file, err := bpfutil.OpenRegularFile(HostProc(strconv.Itoa(pid), "exe"))
	if err != nil && isProcessGoneError(err) {
		if portal := liveThreadExecutablePortal(pid); portal != "" {
			return bpfutil.OpenRegularFile(portal)
		}
	}
	return file, err
}

func (w *ProbeWatcher) exitSuperseded(pid int, at uint64) bool {
	if w.catalog == nil || at == 0 {
		return false
	}
	w.catalog.execMu.RLock()
	defer w.catalog.execMu.RUnlock()
	return w.catalog.execAt[pid] > at
}
func (w *ProbeWatcher) observeThreadExit(pid int, at uint64) {
	if w.exitSuperseded(pid, at) {
		return
	}
	if processExitConfirmed(pid) {
		w.releaseProcess(pid)
		return
	}
	w.Lock()
	defer w.Unlock()
	if w.exitChecks == nil {
		w.exitChecks = make(map[int]uint64)
	}
	if _, exists := w.exitChecks[pid]; !exists && len(w.exitChecks) >= int(procwatchMapMaxEntries()) {
		exporter.IncBPFEventDrop("procwatch", "process_exit", "validation_budget")
		return
	}
	w.exitChecks[pid] = at
}
func (w *ProbeWatcher) recheckThreadExits() {
	w.Lock()
	if len(w.exitChecks) == 0 {
		w.Unlock()
		return
	}
	var candidates [256]struct {
		pid int
		at  uint64
	}
	count := 0
	for pid, at := range w.exitChecks {
		candidates[count].pid, candidates[count].at = pid, at
		delete(w.exitChecks, pid)
		count++
		if count == len(candidates) {
			break
		}
	}
	w.Unlock()
	for _, candidate := range candidates[:count] {
		if !w.exitSuperseded(candidate.pid, candidate.at) && processExitConfirmed(candidate.pid) {
			w.releaseProcess(candidate.pid)
		}
	}
}

// Capture the kernel epoch before final executable validation. If exec occurs
// after validation, the raw I/O hook rejects this older epoch even when perf
// delivery is delayed or lost. Missing epochs never authorize Go attribution.
func (w *ProbeWatcher) prepareBindingEpoch(pid int) (uint64, error) {
	epochs, err := w.Runtime.LookupMap(mapExecEpoch)
	if err != nil {
		return 0, err
	}
	key := uint32(pid)
	var epoch uint64
	if err := epochs.Lookup(&key, &epoch); err == nil {
		return epoch, nil
	} else if !errors.Is(err, ebpf.ErrKeyNotExist) {
		return 0, err
	}
	// This write starts a generation only after removing any orphan injection.
	w.deleteProcInject(pid)
	if err := epochs.Update(&key, &epoch, ebpf.UpdateNoExist); err != nil && !errors.Is(err, ebpf.ErrKeyExist) {
		return 0, err
	}
	if err := epochs.Lookup(&key, &epoch); err != nil {
		return 0, err
	}
	return epoch, nil
}
