//go:build linux
// +build linux

package procwatch

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/josharian/intern"
	"golang.org/x/sys/unix"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
)

type Catalog struct {
	stop            context.CancelFunc
	done            chan struct{}
	execMu          sync.RWMutex
	execAt          map[int]uint64
	metadataEpoch   uint64
	metadataFloor   uint64
	metadataBlocked bool
	allowTrace      bool
	traceAllProc    bool
	nameBlacklist   map[string]struct{}
	nameWhitelist   map[string]struct{}
	envBlacklist    map[string]struct{}
	envWhitelist    map[string]struct{}
	envKeys         map[string]struct{}
	serviceEnv      []string

	selfPID int
	asyncCh chan int

	active  cacheStore
	deleted cacheStore

	filterMu     sync.RWMutex
	kernelFilter func(int)

	pendingMu  sync.Mutex
	pending    map[int]struct{}
	asyncLimit int

	retryMu    sync.RWMutex
	retry      map[int]resolveRetryState
	retryOrder list.List
}

type cacheStore interface {
	Get(key interface{}) (interface{}, bool)
	Set(key, value interface{}, cost int64) bool
	Del(key interface{})
}

type ProcessInfo struct {
	metadataEpoch uint64
	validAfter    uint64
	validUntil    uint64
	startTime     uint64
	binHash       uint64
	exePath       string
	probeUID      string

	name    string
	service string

	collectable bool
	traceable   bool
	probeRef    bool
	deleted     bool
}

type CatalogOption func(*Catalog)

type resolveRetryState struct {
	element   *list.Element
	failures  uint8
	nextRetry time.Time
	startTime uint64
}

const (
	processCatalogCacheMaxCost  = 512 * 1024
	processCatalogCacheCounters = 20_000
	processInfoBaseCost         = int64(unsafe.Sizeof(ProcessInfo{})) //nolint:gosec
	resolveRetryBaseDelay       = 250 * time.Millisecond
	resolveRetryMaxDelay        = 5 * time.Second
	resolveRetryCapacity        = 4096
	asyncResolveLimitEnv        = "DK_EBPF_PROCWATCH_ASYNC_RESOLVE_LIMIT"
	defaultAsyncResolveLimit    = 4096
	maxAsyncResolveLimit        = 65536
	asyncResolveBatchLimitEnv   = "DK_EBPF_PROCWATCH_ASYNC_RESOLVE_BATCH"
	defaultAsyncResolveBatch    = 256
	maxAsyncResolveBatch        = 4096
)

func (p *ProcessInfo) cacheCost() int64 {
	return processInfoBaseCost + int64(len(p.exePath)+len(p.name)+len(p.service))
}
func (p *ProcessInfo) Name() string { return p.name }
func (p *ProcessInfo) ServiceName() string {
	return p.service
}
func (p *ProcessInfo) ExePath() string   { return p.exePath }
func (p *ProcessInfo) Collectable() bool { return p.collectable }
func (p *ProcessInfo) Traceable() bool   { return p.traceable }
func (p *ProcessInfo) BinHash() uint64   { return p.binHash }
func (p *ProcessInfo) ProbeUID() string  { return p.probeUID }
func toSet(items []string) map[string]struct{} {
	set := make(map[string]struct{}, len(items))
	for _, item := range items {
		set[item] = struct{}{}
	}
	return set
}

func WithSelfPID(pid int) CatalogOption {
	return func(c *Catalog) { c.selfPID = pid }
}

func WithServiceEnv(keys []string) CatalogOption {
	return func(c *Catalog) {
		c.serviceEnv = append([]string(nil), keys...)
	}
}

func WithEnvWhitelist(items []string) CatalogOption {
	return func(c *Catalog) { c.envWhitelist = toSet(items) }
}

func WithEnvBlacklist(items []string) CatalogOption {
	return func(c *Catalog) { c.envBlacklist = toSet(items) }
}

func WithNameWhitelist(items []string) CatalogOption {
	return func(c *Catalog) { c.nameWhitelist = toSet(items) }
}

func WithNameBlacklist(items []string) CatalogOption {
	return func(c *Catalog) { c.nameBlacklist = toSet(items) }
}

func WithTracing(enabled bool) CatalogOption {
	return func(c *Catalog) { c.allowTrace = enabled }
}

func WithTraceAllProc(enabled bool) CatalogOption {
	return func(c *Catalog) { c.traceAllProc = enabled }
}

func NewCatalog(ctx context.Context, opts ...CatalogOption) *Catalog {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithCancel(ctx)
	catalog := &Catalog{
		stop:       cancel,
		done:       make(chan struct{}),
		active:     newManagedCache(processCatalogCacheMaxCost, processCatalogCacheCounters),
		deleted:    newManagedCache(processCatalogCacheMaxCost, processCatalogCacheCounters),
		pending:    make(map[int]struct{}),
		asyncLimit: asyncResolveLimit(),
		retry:      make(map[int]resolveRetryState),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(catalog)
		}
	}

	catalog.envKeys = buildEnvKeySet(catalog.serviceEnv, catalog.envWhitelist, catalog.envBlacklist)
	catalog.asyncCh = make(chan int, 64)
	go func() {
		defer close(catalog.done)
		catalog.resolveLoop(ctx)
		if cache, ok := catalog.active.(interface{ Close() }); ok {
			cache.Close()
		}
		if cache, ok := catalog.deleted.(interface{ Close() }); ok {
			cache.Close()
		}
	}()
	return catalog
}

// Close joins metadata resolution and cache shutdown. The owning collector
// retains the catalog until consumers have drained their final batches.
func (c *Catalog) Close() {
	if c == nil || c.stop == nil {
		return
	}
	c.stop()
	<-c.done
}

func asyncResolveLimit() int {
	raw := strings.TrimSpace(os.Getenv(asyncResolveLimitEnv))
	if raw == "" {
		return defaultAsyncResolveLimit
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit <= 0 {
		log.Warnf("invalid %s=%q, use default %d", asyncResolveLimitEnv, raw, defaultAsyncResolveLimit)
		return defaultAsyncResolveLimit
	}
	if limit > maxAsyncResolveLimit {
		return maxAsyncResolveLimit
	}
	return limit
}

func asyncResolveBatchLimit() int {
	raw := strings.TrimSpace(os.Getenv(asyncResolveBatchLimitEnv))
	if raw == "" {
		return defaultAsyncResolveBatch
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit <= 0 {
		log.Warnf("invalid %s=%q, use default %d", asyncResolveBatchLimitEnv, raw, defaultAsyncResolveBatch)
		return defaultAsyncResolveBatch
	}
	if limit > maxAsyncResolveBatch {
		return maxAsyncResolveBatch
	}
	return limit
}

func (c *Catalog) SetKernelFilter(fn func(int)) {
	c.filterMu.Lock()
	c.kernelFilter = fn
	c.filterMu.Unlock()
}

func (c *Catalog) resolveLoop(ctx context.Context) {
	pids := make([]int, 0, 128)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	batchLimit := asyncResolveBatchLimit()

	for {
		if ctx.Err() != nil {
			return
		}
		select {
		case pid := <-c.asyncCh:
			pids = append(pids, pid)
		case <-ticker.C:
			limit := batchLimit
			if limit > len(pids) {
				limit = len(pids)
			}
			for _, pid := range pids[:limit] {
				if ctx.Err() != nil {
					return
				}
				if _, _, err := c.Resolve(pid); err != nil {
					if shouldLogResolveError(err) {
						log.Errorf("resolve pid %d: %s", pid, err.Error())
					} else {
						log.Debugf("skip pid %d resolve noise: %s", pid, err.Error())
					}
				}
				c.clearPending(pid)
			}
			pids = append(pids[:0], pids[limit:]...)
		case <-ctx.Done():
			return
		}
	}
}

type processGeneration struct {
	startTime                 uint64
	service                   string
	validAfter, metadataEpoch uint64
	guarded                   bool
}

func (c *Catalog) create(pid, ppid int, procName, binPath string, env map[string]string, generation ...processGeneration) *ProcessInfo {
	collectable := true
	hardDeny := false

	if pid == c.selfPID || strings.HasPrefix(procName, "datakit") {
		collectable = false
		hardDeny = true
	}

	if c.allowTrace {
		switch {
		case !collectable:
		case len(c.nameWhitelist) > 0:
			_, collectable = c.nameWhitelist[procName]
		case len(c.envWhitelist) > 0:
			collectable = false
			for key := range c.envWhitelist {
				if _, ok := env[key]; ok {
					collectable = true
					break
				}
			}
		case len(c.nameBlacklist) > 0:
			if _, ok := c.nameBlacklist[procName]; ok {
				collectable = false
				hardDeny = true
			}
		case len(c.envBlacklist) > 0:
			for key := range c.envBlacklist {
				if _, ok := env[key]; ok {
					collectable = false
					hardDeny = true
					break
				}
			}
		}
	}

	serviceName := detectServiceName(procName, c.serviceEnv, env, nil)
	var startTime uint64
	if len(generation) > 0 {
		startTime = generation[0].startTime
		if generation[0].service != "" {
			serviceName = generation[0].service
		}
	}
	traceable := c.allowTrace && c.traceTargetConfigured() && collectable && binPath != ""

	if !collectable && !hardDeny && ppid != 0 {
		if parent, ok := c.Lookup(ppid); ok {
			collectable = parent.collectable
		}
	}
	if !collectable {
		c.filterMu.RLock()
		filter := c.kernelFilter
		c.filterMu.RUnlock()
		if filter != nil {
			filter(pid)
		}
	}

	info := &ProcessInfo{
		startTime:   startTime,
		name:        intern.String(procName),
		service:     intern.String(serviceName),
		exePath:     intern.String(binPath),
		collectable: collectable,
		traceable:   traceable,
	}
	c.execMu.RLock()
	info.validAfter = max(c.execAt[pid], c.metadataFloor)
	info.metadataEpoch = c.metadataEpoch
	if len(generation) > 0 && generation[0].guarded && (info.validAfter != generation[0].validAfter || info.metadataEpoch != generation[0].metadataEpoch) {
		c.execMu.RUnlock()
		return nil
	}
	c.active.Set(pid, info, info.cacheCost())
	c.execMu.RUnlock()
	hintLibraryProcess(pid)
	return info
}

func (c *Catalog) Delete(pid int) {
	if value, ok := c.active.Get(pid); ok {
		if info, ok := value.(*ProcessInfo); ok && info != nil {
			copyInfo := *info
			copyInfo.deleted = true
			c.deleted.Set(pid, &copyInfo, copyInfo.cacheCost())
		}
		c.active.Del(pid)
	}
	c.clearRetry(pid)
}

func (c *Catalog) lookupActive(pid int) (*ProcessInfo, bool) {
	if value, ok := c.active.Get(pid); ok {
		if info, ok := value.(*ProcessInfo); ok && info != nil && !info.deleted {
			c.execMu.RLock()
			fresh := !c.metadataBlocked && info.metadataEpoch == c.metadataEpoch && info.validAfter == max(c.execAt[pid], c.metadataFloor)
			c.execMu.RUnlock()
			if !fresh {
				return nil, false
			}
			return info, true
		}
	}
	return nil, false
}

func (c *Catalog) metadataFresh(info *ProcessInfo) bool {
	if info == nil {
		return false
	}
	c.execMu.RLock()
	defer c.execMu.RUnlock()
	return !c.metadataBlocked && info.metadataEpoch == c.metadataEpoch
}

func (c *Catalog) Lookup(pid int) (*ProcessInfo, bool) {
	if info, ok := c.lookupActive(pid); ok {
		return info, true
	}
	if value, ok := c.deleted.Get(pid); ok {
		if info, ok := value.(*ProcessInfo); ok && c.metadataFresh(info) && info.validUntil == 0 {
			return info, true
		}
	}
	return nil, false
}

func (c *Catalog) LookupOrResolve(pid int) (*ProcessInfo, bool) {
	if info, ok := c.Lookup(pid); ok {
		return info, true
	}
	_, info, err := c.Resolve(pid)
	if err != nil || info == nil {
		return nil, false
	}
	return info, true
}

func (c *Catalog) resolutionGeneration(pid int) processGeneration {
	c.execMu.RLock()
	defer c.execMu.RUnlock()
	return processGeneration{validAfter: max(c.execAt[pid], c.metadataFloor), metadataEpoch: c.metadataEpoch, guarded: true}
}

func (c *Catalog) Resolve(pid int) (string, *ProcessInfo, error) {
	generation := c.resolutionGeneration(pid)
	name, ppid, startTime, err := readProcessStat(pid)
	if err != nil {
		c.markResolveFailure(pid, 0)
		return "", nil, err
	}
	if info, ok := c.lookupActive(pid); ok {
		if info.Name() == name && (info.startTime == 0 || info.startTime == startTime) {
			c.clearRetry(pid)
			return info.ExePath(), info, nil
		}
		// Invalidate an observed identity mismatch, never a cache miss.
		c.active.Del(pid)
	}

	var envMap map[string]string
	if c.needProcessEnv() {
		envMap = readProcessEnvironMapForKeys(pid, c.envKeys)
	}

	var hostPath string
	if c.shouldResolveBinary(name, envMap) {
		exePath, err := readProcessExePath(pid)
		if err != nil && isProcessGoneError(err) {
			if portal := liveThreadExecutablePortal(pid); portal != "" {
				hostPath = portal
				err = nil
			}
		}
		if err != nil {
			if isNonRegularExecutablePathError(err) {
				exePath = ""
			} else {
				log.Debugf("get exe failed for pid %d (%s): %v", pid, name, err)
				c.markResolveFailure(pid, startTime)
				return "", nil, err
			}
		}

		if hostPath == "" {
			hostPath = resolveHostBinaryPath(pid, exePath)
		}
		if hostPath != "" {
			hostPath = processBinaryPath(hostPath)
		}
	}

	var cmdline []string
	if needCmdlineDiscovery(name) {
		cmdline = readProcessCmdline(pid)
	}
	service := detectServiceName(name, c.serviceEnv, envMap, cmdline)
	generation.startTime, generation.service = startTime, service
	info := c.create(pid, ppid, name, hostPath, envMap, generation)
	if info == nil {
		return "", nil, fmt.Errorf("process %d executed during metadata resolution", pid)
	}

	c.clearRetry(pid)
	return hostPath, info, nil
}

func (c *Catalog) ResolveWithProcFD(pid int, procDirFD int) (string, *ProcessInfo, error) {
	generation := c.resolutionGeneration(pid)
	name, ppid, startTime, err := readProcessStatFromProcFD(procDirFD, pid)
	if err != nil {
		c.markResolveFailure(pid, 0)
		return "", nil, err
	}
	if info, ok := c.lookupActive(pid); ok {
		if info.Name() == name && (info.startTime == 0 || info.startTime == startTime) {
			c.clearRetry(pid)
			return info.ExePath(), info, nil
		}
		// Invalidate an observed identity mismatch, never a cache miss.
		c.active.Del(pid)
	}

	var envMap map[string]string
	if c.needProcessEnv() {
		envMap = readProcessEnvironMapForKeysFromProcFD(procDirFD, c.envKeys)
	}

	var hostPath string
	if c.shouldResolveBinary(name, envMap) {
		exePath, err := readProcessExePathFromProcFD(procDirFD, pid)
		if err != nil && isProcessGoneError(err) {
			if portal := liveThreadExecutablePortal(pid); portal != "" {
				hostPath = portal
				err = nil
			}
		}
		if err != nil {
			if isNonRegularExecutablePathError(err) {
				exePath = ""
			} else {
				log.Debugf("get exe failed for pid %d (%s) via procfd: %v", pid, name, err)
				c.markResolveFailure(pid, startTime)
				return "", nil, err
			}
		}

		if hostPath == "" {
			hostPath = resolveHostBinaryPathFromProcFD(procDirFD, pid, exePath)
		}
		if hostPath != "" {
			hostPath = processBinaryPath(hostPath)
		}
	}

	var cmdline []string
	if needCmdlineDiscovery(name) {
		cmdline = readProcessCmdlineFromProcFD(procDirFD)
	}
	service := detectServiceName(name, c.serviceEnv, envMap, cmdline)
	generation.startTime, generation.service = startTime, service
	info := c.create(pid, ppid, name, hostPath, envMap, generation)
	if info == nil {
		return "", nil, fmt.Errorf("process %d executed during metadata resolution", pid)
	}

	c.clearRetry(pid)
	return hostPath, info, nil
}

func (c *Catalog) ResolveLater(pid int) {
	if pid <= 0 {
		return
	}
	if _, ok := c.lookupActive(pid); ok {
		return
	}
	if !c.allowResolveRetry(pid, time.Now()) {
		return
	}
	if !c.markPending(pid) {
		return
	}
	select {
	case c.asyncCh <- pid:
	default:
		c.clearPending(pid)
		exporter.IncBPFEventDrop("procwatch", "pid_resolve", "queue_full")
		log.Debugf("drop async pid resolve: queue full, pid=%d", pid)
	}
}

func (c *Catalog) needProcessEnv() bool {
	return len(c.envKeys) > 0
}

func (c *Catalog) traceTargetConfigured() bool {
	if c == nil || !c.allowTrace {
		return false
	}
	if c.traceAllProc {
		return true
	}
	return len(c.nameWhitelist) > 0 || len(c.envWhitelist) > 0
}

func (c *Catalog) shouldResolveBinary(procName string, env map[string]string) bool {
	if c == nil || !c.allowTrace || !c.traceTargetConfigured() {
		return false
	}
	if c.traceAllProc {
		return true
	}
	if len(c.nameWhitelist) > 0 {
		_, ok := c.nameWhitelist[procName]
		return ok
	}
	if len(c.envWhitelist) > 0 {
		for key := range c.envWhitelist {
			if _, ok := env[key]; ok {
				return true
			}
		}
	}
	return false
}

func (c *Catalog) shouldPrioritizeAttachByName(procName string) bool {
	if c == nil || !c.allowTrace || procName == "" {
		return false
	}
	if len(c.nameWhitelist) == 0 {
		return false
	}
	_, ok := c.nameWhitelist[procName]
	return ok
}

func needCmdlineDiscovery(procName string) bool {
	switch procName {
	case "java", "python", "python2", "python3", "node", "nodejs", "ruby", "perl", "php", "bash", "sh":
		return true
	default:
		return false
	}
}

func shouldLogResolveError(err error) bool {
	if err == nil {
		return false
	}
	return !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) &&
		!isProcessGoneError(err) && !isNonRegularExecutablePathError(err)
}

func (c *Catalog) markPending(pid int) bool {
	c.pendingMu.Lock()
	defer c.pendingMu.Unlock()
	if _, ok := c.pending[pid]; ok {
		return false
	}
	if c.asyncLimit <= 0 {
		c.asyncLimit = defaultAsyncResolveLimit
	}
	if len(c.pending) >= c.asyncLimit {
		exporter.IncBPFEventDrop("procwatch", "pid_resolve", "pending_limit")
		return false
	}
	c.pending[pid] = struct{}{}
	return true
}

func (c *Catalog) clearPending(pid int) {
	c.pendingMu.Lock()
	delete(c.pending, pid)
	c.pendingMu.Unlock()
}

func buildEnvKeySet(serviceEnv []string, envWhitelist, envBlacklist map[string]struct{}) map[string]struct{} {
	total := len(serviceEnv) + len(envWhitelist) + len(envBlacklist)
	if total == 0 {
		return nil
	}

	keys := make(map[string]struct{}, total)
	for _, key := range serviceEnv {
		if key != "" {
			keys[key] = struct{}{}
		}
	}
	for key := range envWhitelist {
		if key != "" {
			keys[key] = struct{}{}
		}
	}
	for key := range envBlacklist {
		if key != "" {
			keys[key] = struct{}{}
		}
	}
	if len(keys) == 0 {
		return nil
	}
	return keys
}

func (c *Catalog) markResolveFailure(pid int, startTime uint64) {
	if c == nil || pid <= 0 {
		return
	}

	c.retryMu.Lock()
	defer c.retryMu.Unlock()

	if c.retry == nil {
		c.retry = make(map[int]resolveRetryState)
	}
	state, exists := c.retry[pid]
	if !exists && len(c.retry) >= resolveRetryCapacity {
		if oldest := c.retryOrder.Front(); oldest != nil {
			delete(c.retry, oldest.Value.(int))
			c.retryOrder.Remove(oldest)
		} else {
			// Also support catalogs initialized with preexisting retry states.
			for oldPID := range c.retry {
				delete(c.retry, oldPID)
				break
			}
		}
		exporter.IncBPFEventDrop("procwatch", "pid_resolve", "retry_cache_evicted")
	}
	if state.element == nil {
		state.element = c.retryOrder.PushBack(pid)
	} else {
		c.retryOrder.MoveToBack(state.element)
	}
	if startTime != 0 && state.startTime != 0 && state.startTime != startTime {
		state = resolveRetryState{element: state.element}
	}
	if startTime != 0 {
		state.startTime = startTime
	}
	if state.failures < ^uint8(0) {
		state.failures++
	}

	delay := resolveRetryBaseDelay
	if state.failures > 1 {
		delay <<= min(state.failures-1, 5)
	}
	if delay > resolveRetryMaxDelay {
		delay = resolveRetryMaxDelay
	}
	state.nextRetry = time.Now().Add(delay)
	c.retry[pid] = state
}

func (c *Catalog) allowResolveRetry(pid int, now time.Time) bool {
	if c == nil || pid <= 0 {
		return false
	}

	c.retryMu.RLock()
	state, ok := c.retry[pid]
	c.retryMu.RUnlock()
	if !ok {
		return true
	}
	return !now.Before(state.nextRetry)
}

func (c *Catalog) clearRetry(pid int) {
	if c == nil || pid <= 0 {
		return
	}
	c.retryMu.Lock()
	if state, exists := c.retry[pid]; exists && state.element != nil {
		c.retryOrder.Remove(state.element)
	}
	delete(c.retry, pid)
	c.retryMu.Unlock()
}

// LookupBorn validates the current process generation against the socket's
// monotonic birth. A reused PID must not rename an older live socket.
func (c *Catalog) LookupBorn(pid int, birth uint64) (*ProcessInfo, bool) {
	if c == nil {
		return nil, false
	}
	var lookup GenerationLookup
	lookup.Reset(c, time.Now())
	return lookup.LookupBorn(pid, birth)
}

func (c *Catalog) ObserveExec(pid int, at uint64) bool {
	if c == nil || pid <= 0 {
		return false
	}
	c.execMu.Lock()
	if previous := c.execAt[pid]; previous != 0 && at <= previous {
		c.execMu.Unlock()
		return false
	}
	if c.execAt == nil {
		c.execAt = make(map[int]uint64)
	}
	if len(c.execAt) >= 12800 {
		c.execAt = make(map[int]uint64)
		c.metadataEpoch++
	}
	c.execAt[pid] = at
	value, ok := c.active.Get(pid)
	if !ok {
		value, ok = c.deleted.Get(pid)
	}
	if ok {
		if info, ok := value.(*ProcessInfo); ok && info != nil {
			copy := *info
			copy.deleted = true
			copy.validUntil = at
			c.deleted.Set(pid, &copy, copy.cacheCost())
		}
	}
	c.active.Del(pid)
	c.execMu.Unlock()
	c.clearRetry(pid)
	hintLibraryProcess(pid)
	if ok {
		c.ResolveLater(pid)
	}
	return true
}
func (c *Catalog) invalidateMetadataOnLoss() {
	var clock unix.Timespec
	unix.ClockGettime(unix.CLOCK_MONOTONIC, &clock) // best effort; epoch still invalidates
	c.execMu.Lock()
	c.metadataEpoch++
	c.metadataFloor = max(c.metadataFloor, uint64(clock.Nano()))
	c.execMu.Unlock()
}

func (c *Catalog) setMetadataObservation(available bool) {
	if !available {
		c.invalidateMetadataOnLoss()
	}
	c.execMu.Lock()
	c.metadataBlocked = !available
	c.execMu.Unlock()
}
