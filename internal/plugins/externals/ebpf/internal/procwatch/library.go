//go:build linux
// +build linux

package procwatch

import (
	"context"
	"debug/elf"
	"errors"
	"fmt"
	"regexp"
	goruntime "runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"

	bpfutil "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
)

const (
	defaultLibraryScanInterval = time.Second * 5
	maxLibraryScanInterval     = time.Second * 5
)

type HookRule struct {
	Re     *regexp.Regexp
	Attach func(LibraryTarget) error
	Detach func(LibraryTarget) error
}

// Path is a currently usable alias; UID identifies a file generation and rule.
// Attachments retain their original target until the last alias disappears.
type LibraryTarget struct {
	Path     string
	UID      string
	identity uint64
}

type libraryKey struct {
	identity uint64
	rule     int
}
type libraryBinding struct {
	target          LibraryTarget
	rule            int
	pendingDetachAt time.Time
}
type libraryRetry struct {
	attempts uint8
	next     time.Time
}

func resolveLibraryTarget(path string) (LibraryTarget, error) {
	identity, err := resolveBinaryIdentity(path)
	if err != nil {
		return LibraryTarget{}, err
	}
	identity.ctimeNs = 0 // link/unlink and chmod do not change probe offsets
	return LibraryTarget{Path: path, UID: strconv.FormatUint(identity.Key(), 36), identity: identity.Key()}, nil
}

type BinaryHook struct {
	AttachDynamicLib bool
	LibraryPattern   *regexp.Regexp

	Function string
	Program  string
}

type BinaryHookBinder struct {
	Runtime          *bpfutil.Runtime
	ProcessHooks     []BinaryHook
	SharedLibHooks   []BinaryHook
	ProbePrefixParts []string
}

type LibraryTracker struct {
	rules []HookRule
	re    *regexp.Regexp

	scanFn func(*regexp.Regexp) map[string]struct{}

	bindings map[libraryKey]libraryBinding
	retries  map[libraryKey]libraryRetry
	targetFn func(string) (LibraryTarget, error)
	now      func() time.Time
	running  int32
	done     chan struct{}
	mu       sync.Mutex
}

func NewBinaryHookBinder(runtime *bpfutil.Runtime, processHooks []BinaryHook, sharedLibHooks []BinaryHook, prefix ...string) *BinaryHookBinder {
	return &BinaryHookBinder{
		Runtime:          runtime,
		ProcessHooks:     processHooks,
		SharedLibHooks:   sharedLibHooks,
		ProbePrefixParts: append([]string(nil), prefix...),
	}
}

func (b *BinaryHookBinder) Attach(path string, sharedLibrary bool) error {
	if b.Runtime == nil || path == "" {
		return nil
	}

	configs := b.ProcessHooks
	if sharedLibrary {
		configs = b.SharedLibHooks
	}

	args, err := buildAttachArgs(path, configs)
	if err != nil {
		return err
	}

	for _, arg := range args {
		uid := shortID(append(b.ProbePrefixParts, arg.path)...)
		hookID := bpfutil.HookID{UID: uid, Program: arg.program}
		_ = b.Runtime.DetachHookSpec(hookID)
		if err := b.Runtime.AttachHook(bpfutil.HookSpec{
			ID:           hookID,
			UprobeOffset: arg.offset,
			BinaryPath:   arg.path,
		}); err != nil {
			return err
		}
	}

	return nil
}

type attachArg struct {
	path    string
	offset  uint64
	program string
}

func buildAttachArgs(path string, configs []BinaryHook) ([]attachArg, error) {
	if path == "" || len(configs) == 0 {
		return nil, nil
	}

	pinned, err := bpfutil.OpenRegularFile(path)
	if err != nil {
		return nil, err
	}
	defer pinned.Close() //nolint:errcheck
	file, err := bpfutil.NewELFFile(pinned)
	if err != nil {
		return nil, err
	}

	var args []attachArg
	for _, cfg := range configs {
		if cfg.AttachDynamicLib && cfg.LibraryPattern != nil && !cfg.LibraryPattern.MatchString(path) {
			continue
		}
		symbols, err := findSymbol(file, cfg.Function)
		if err != nil {
			log.Debug(err)
			continue
		}
		for _, symbol := range symbols {
			if symbol.Section != elf.SHN_UNDEF {
				args = append(args, attachArg{
					path:    path,
					offset:  symbol.Value,
					program: cfg.Program,
				})
			}
		}
	}

	return args, nil
}

func libraryProbeUID(key libraryKey) string {
	return shortID(strconv.FormatUint(key.identity, 36), "/", strconv.Itoa(key.rule))
}

func NewLibraryTracker(rules []HookRule) (*LibraryTracker, error) {
	if len(rules) == 0 {
		return nil, fmt.Errorf("len(rules) == 0")
	}

	patterns := make([]string, 0, len(rules))
	for _, rule := range rules {
		if rule.Re == nil || rule.Attach == nil {
			return nil, fmt.Errorf("%#v", rule)
		}
		patterns = append(patterns, fmt.Sprintf("(%s)", rule.Re.String()))
	}

	re, err := regexp.Compile(strings.Join(patterns, "|"))
	if err != nil {
		return nil, err
	}

	inventory := &libraryInventory{}
	return &LibraryTracker{
		rules:    append([]HookRule(nil), rules...),
		re:       re,
		scanFn:   inventory.Scan,
		targetFn: inventory.target,
	}, nil
}

func (t *LibraryTracker) Scan() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	if t.now != nil {
		now = t.now()
	}
	current := make(map[libraryKey]LibraryTarget)
	paths := t.scanLibraries()
	// Stable alias selection makes failures and replacement predictable.
	ordered := make([]string, 0, len(paths))
	for path := range paths {
		ordered = append(ordered, path)
	}
	sort.Strings(ordered)
	resolve := t.targetFn
	if resolve == nil {
		resolve = resolveLibraryTarget
	}
	for _, path := range ordered {
		target, err := resolve(path)
		if err != nil {
			continue
		}
		for index, rule := range t.rules {
			if !rule.Re.MatchString(path) {
				continue
			}
			key := libraryKey{target.identity, index}
			if _, exists := current[key]; exists {
				continue
			}
			target.UID = libraryProbeUID(key)
			current[key] = target
		}
	}
	if t.bindings == nil {
		t.bindings = make(map[libraryKey]libraryBinding)
	}
	if t.retries == nil {
		t.retries = make(map[libraryKey]libraryRetry)
	}
	// Reserve room for the complete newly discovered set before deciding
	// which idle bindings may keep their restart grace.
	newTargets, liveRetries := 0, 0
	for key := range current {
		if _, bound := t.bindings[key]; bound {
			continue
		}
		if _, retry := t.retries[key]; retry {
			liveRetries++
		} else {
			newTargets++
		}
	}
	changed := false
	for key, binding := range t.bindings {
		if _, exists := current[key]; exists {
			if !binding.pendingDetachAt.IsZero() {
				binding.pendingDetachAt = time.Time{}
				t.bindings[key] = binding
			}
			continue
		}
		// Keep inode-scoped hooks through short restart gaps, avoiding repeated
		// ELF reads and kernel breakpoint registration. Idle hooks yield to
		// new targets when the existing registry allowance is full.
		if binding.pendingDetachAt.IsZero() {
			binding.pendingDetachAt = now.Add(procwatchDetachGracePeriod)
			t.bindings[key] = binding
		}
		if now.Before(binding.pendingDetachAt) && len(t.bindings)+liveRetries+newTargets <= libraryInventoryLimit {
			continue
		}
		if t.detachBinding(key, binding) {
			changed = true
		}
	}
	for key := range t.retries {
		if _, exists := current[key]; !exists {
			delete(t.retries, key)
			if _, bound := t.bindings[key]; !bound {
				exporter.RemoveLibraryProbeStatus(libraryProbeUID(key))
			}
		}
	}
	for key, target := range current {
		if _, exists := t.bindings[key]; exists {
			continue
		}
		retry := t.retries[key]
		if now.Before(retry.next) {
			continue
		}
		if len(t.bindings)+len(t.retries) >= libraryInventoryLimit && retry.attempts == 0 {
			exporter.IncBPFEventDrop("procwatch", "library_attach", "registry_budget")
			continue
		}
		changed = true
		err := t.rules[key.rule].Attach(target)
		if err != nil && (errors.Is(err, unix.EMFILE) || errors.Is(err, unix.ENFILE) || errors.Is(err, unix.ENOMEM) || errors.Is(err, unix.ENOSPC)) {
			// Grace is reuse, not ownership by a live process. Yield those
			// hooks immediately if kernel/FD resources are needed for a target.
			reclaimed := false
			for idleKey, binding := range t.bindings {
				if _, live := current[idleKey]; live {
					continue
				}
				if t.detachBinding(idleKey, binding) {
					reclaimed = true
				}
			}
			if reclaimed {
				err = t.rules[key.rule].Attach(target)
			}
		}
		if err != nil {
			if retry.attempts < 8 {
				retry.attempts++
			}
			retry.next = now.Add(min(30*time.Second, (250*time.Millisecond)<<min(retry.attempts-1, 7)))
			t.retries[key] = retry
			exporter.RecordLibraryProbeStatus(target.UID, target.Path, "attach_failed", err.Error())
			log.Error(err)
			continue
		}
		t.bindings[key] = libraryBinding{target: target, rule: key.rule}
		delete(t.retries, key)
		exporter.RecordLibraryProbeStatus(target.UID, target.Path, "ok", "")
	}
	return changed
}

func (t *LibraryTracker) detachBinding(key libraryKey, binding libraryBinding) bool {
	if detach := t.rules[binding.rule].Detach; detach != nil {
		if err := detach(binding.target); err != nil {
			log.Error(err)
			return false
		}
	}
	delete(t.bindings, key)
	exporter.RemoveLibraryProbeStatus(binding.target.UID)
	return true
}

func (t *LibraryTracker) Clean() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for key, binding := range t.bindings {
		if detach := t.rules[binding.rule].Detach; detach != nil {
			if err := detach(binding.target); err != nil {
				log.Debug(err)
				continue
			}
		}
		delete(t.bindings, key)
		exporter.RemoveLibraryProbeStatus(binding.target.UID)
	}
	for key := range t.retries {
		if _, bound := t.bindings[key]; !bound {
			exporter.RemoveLibraryProbeStatus(libraryProbeUID(key))
		}
	}
	clear(t.retries)
}

func (t *LibraryTracker) Run(ctx context.Context, interval time.Duration) {
	if t == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if atomic.SwapInt32(&t.running, 1) == 1 {
		log.Warn(".so monitor started")
		return
	}

	runDone := make(chan struct{})
	t.mu.Lock()
	t.done = runDone
	t.mu.Unlock()
	baseInterval := libraryScanInterval(interval) / 5

	timer := time.NewTimer(0)
	go func() {
		defer close(runDone)
		defer timer.Stop()
		defer atomic.StoreInt32(&t.running, 0)
		for {
			select {
			case <-timer.C:
				t.Scan()
				timer.Reset(baseInterval)
			case <-ctx.Done():
				t.Clean()
				return
			}
		}
	}()
}

func (t *LibraryTracker) scanLibraries() map[string]struct{} {
	if t == nil || t.scanFn == nil {
		return nil
	}
	return t.scanFn(t.re)
}

// Join discovery and detachment before the owning runtime closes its programs.
func (t *LibraryTracker) Wait() {
	if t == nil {
		return
	}
	t.mu.Lock()
	done := t.done
	t.mu.Unlock()
	if done != nil {
		<-done
	}
}

// Idle periods must not extend the discovery window for a new TLS process.
func libraryScanInterval(interval time.Duration) time.Duration {
	if interval <= 0 {
		return defaultLibraryScanInterval
	}
	if interval > maxLibraryScanInterval {
		return maxLibraryScanInterval
	}
	return interval
}

func NewAttachFunc(runtime *bpfutil.Runtime, programs []string) func(string) error {
	return func(path string) error { return attachLibraryPrograms(runtime, path, programs) }
}

// Optional symbols differ between OpenSSL releases. Required entry/return pairs
// are attached transactionally; a partially attached library is not available.
func NewLibraryAttachFunc(runtime *bpfutil.Runtime, required, optional []string) func(LibraryTarget) error {
	return func(target LibraryTarget) (err error) {
		path := target.Path
		file, err := bpfutil.OpenRegularFile(path)
		if err != nil {
			return err
		}
		defer file.Close() //nolint:errcheck
		pinnedPath := fmt.Sprintf("/proc/self/fd/%d", file.Fd())
		pinned, err := resolveBinaryIdentity(pinnedPath)
		if err != nil {
			return err
		}
		pinned.ctimeNs = 0
		if target.identity != 0 && pinned.Key() != target.identity {
			return fmt.Errorf("library changed before attach: %s", path)
		}
		reader := bpfutil.NewReadBudgetReader(file, 64<<20)
		defer func() {
			reason := ""
			if err != nil {
				reason = "read"
			}
			if reader.Exceeded() || errors.Is(err, bpfutil.ErrFileReadBudget) {
				reason = "budget"
			}
			exporter.ObserveFileRead("procwatch", "library", reader.BytesRead(), reason)
		}()
		f, err := bpfutil.NewELFFile(reader)
		if err != nil {
			return err
		}
		native32 := goruntime.GOARCH == "386"
		if (f.Class == elf.ELFCLASS32) != native32 {
			return fmt.Errorf("TLS library %s has a different userspace ABI", path)
		}
		wanted := make(map[string]struct{}, len(required)+len(optional))
		for _, programs := range [][]string{required, optional} {
			for _, program := range programs {
				_, symbol, _ := strings.Cut(program, "__")
				wanted[symbol] = struct{}{}
			}
		}
		symbols, err := bpfutil.ELFFunctions(f, elf.SHT_DYNSYM, wanted, 16<<20)
		if err != nil {
			return fmt.Errorf("TLS symbols: %w", err)
		}
		available := map[string]bool{}
		addresses := make(map[string]uint64)
		for _, symbol := range symbols {
			if symbol.Section != elf.SHN_UNDEF {
				available[symbol.Name] = true
				addresses[symbol.Name] = symbol.Value
			}
		}
		selected := append([]string(nil), required...)
		for _, program := range required {
			_, symbol, _ := strings.Cut(program, "__")
			if !available[symbol] {
				return fmt.Errorf("TLS required symbol %s unavailable in %s", symbol, path)
			}
		}
		for _, program := range optional {
			_, symbol, _ := strings.Cut(program, "__")
			if available[symbol] {
				selected = append(selected, program)
			}
		}
		return attachLibraryProgramsWithUID(runtime, path, pinnedPath, target.UID, selected, addresses)
	}
}

func attachLibraryPrograms(runtime *bpfutil.Runtime, path string, programs []string) error {
	return attachLibraryProgramsAt(runtime, path, path, programs, nil)
}
func attachLibraryProgramsAt(runtime *bpfutil.Runtime, path, stablePath string, programs []string, addresses map[string]uint64) error {
	return attachLibraryProgramsWithUID(runtime, path, stablePath, shortID(path), programs, addresses)
}
func attachLibraryProgramsWithUID(runtime *bpfutil.Runtime, path, stablePath, uid string, programs []string, addresses map[string]uint64) error {
	if runtime == nil {
		return fmt.Errorf("library runtime is nil")
	}
	if addresses != nil {
		for _, program := range programs {
			_, symbol, _ := strings.Cut(program, "__")
			if addresses[symbol] == 0 {
				return fmt.Errorf("unresolved TLS symbol %s", symbol)
			}
		}
	}
	// One library can have many entry/return hooks. Pin and validate its ELF
	// once for the whole group instead of reopening it for every hook.
	if len(programs) == 0 {
		return nil
	}
	executable, err := bpfutil.OpenUprobeExecutable(stablePath)
	if err != nil {
		return err
	}
	defer executable.Close() //nolint:errcheck
	var attached []bpfutil.HookID
	for _, program := range programs {
		id := bpfutil.HookID{UID: uid, Program: program}
		_, existed := runtime.LookupHook(id)
		_, symbol, _ := strings.Cut(program, "__")
		offset := addresses[symbol]
		if err := runtime.AttachUprobeHook(bpfutil.HookSpec{ID: id, BinaryPath: stablePath, UprobeOffset: offset}, executable); err != nil {
			failures := []error{fmt.Errorf("attach %s to %s: %w", program, path, err)}
			for _, added := range attached {
				if detachErr := runtime.DetachHookSpec(added); detachErr != nil {
					failures = append(failures, detachErr)
				}
			}
			return errors.Join(failures...)
		}
		if !existed {
			attached = append(attached, id)
		}
	}
	log.Infof("attached %d library probes to %s", len(programs), path)
	return nil
}

func NewDetachFunc(runtime *bpfutil.Runtime, programs []string) func(LibraryTarget) error {
	progList := append([]string(nil), programs...)
	return func(target LibraryTarget) error {
		path, uid := target.Path, target.UID
		log.Info("DetachHook: ", path, " ShortID: ", uid)
		for _, program := range progList {
			hookID := bpfutil.HookID{UID: uid, Program: program}
			hook, ok := runtime.LookupHook(hookID)
			if !ok {
				continue
			}
			prog := hook.Program()
			if err := runtime.DetachHookSpec(hookID); err != nil {
				return err
			}
			if prog != nil {
				if err := prog.Close(); err != nil {
					log.Warn(err)
				}
			}
		}
		return nil
	}
}
