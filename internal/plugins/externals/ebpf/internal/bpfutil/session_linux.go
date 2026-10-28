//go:build linux
// +build linux

package bpfutil

import (
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/link"
	"github.com/cilium/ebpf/perf"
	"golang.org/x/sys/unix"
)

type Constant struct {
	Name  string
	Value interface{}
}

type ConstantPatch = Constant

type ProbeID struct {
	UID          string
	Program      string
	EBPFFuncName string
}

type HookID = ProbeID

type ProbeSpec struct {
	ID              ProbeID
	KProbeMaxActive int
	TraceFSPrefix   string
	KernelSymbol    string
	UprobeOffset    uint64
	BinaryPath      string
	SocketFD        int
}

type HookSpec = ProbeSpec

type PerfHandler func(cpu int, data []byte, reader *PerfStream, runtime *Runtime)

type PerfLostHandler func(cpu int, count uint64, reader *PerfStream, runtime *Runtime)

type PerfErrorHandler func(err error, reader *PerfStream, runtime *Runtime)

type PerfReaderSpec struct {
	MapName          string
	BufferSize       int
	Watermark        int
	DataHandler      PerfHandler
	LostHandler      PerfLostHandler
	ErrorHandler     PerfErrorHandler
	CPUChangeHandler func()
	// DrainHandler returns true after consuming backup records so the next
	// idle wait is shortened; producers may have appended during that snapshot.
	DrainHandler func(*PerfStream, *Runtime, bool) (bool, error)
	PollInterval time.Duration
	PerfErrChan  chan error
}

type PerfStreamSpec = PerfReaderSpec

type LoadOptions struct {
	Constants        []Constant
	LegacyConstants  bool
	DisabledPrograms []string
	MapReplacements  map[string]*ebpf.Map
	MapMaxEntries    map[string]uint32
	RLimit           *unix.Rlimit
	VerifierOptions  ebpf.CollectionOptions
}

type LoadSpec = LoadOptions

type attachedProbe struct {
	mu             sync.Mutex
	detached       bool
	socketOwned    bool
	socketAttached bool
	socketFD       int
	ProbeSpec
	program     *ebpf.Program
	sectionName string
	link        link.Link
}

type PerfStream struct {
	Map
	PerfStreamOptions

	spec    PerfReaderSpec
	reader  *perf.Reader
	wg      sync.WaitGroup
	closing atomic.Bool
}

type PerfStreamOptions struct {
	PerfRingBufferSize int
	Watermark          int
	PerfErrChan        chan error
	DataHandler        PerfHandler
	LostHandler        PerfLostHandler
	ErrorHandler       PerfErrorHandler
	CPUChangeHandler   func()
	DrainHandler       func(*PerfStream, *Runtime, bool) (bool, error)
	PollInterval       time.Duration
}

const (
	smallPerfDefaultPages    = 32
	smallPerfDefaultMaxBytes = 16 * 1024 * 1024
	smallPerfMinPages        = 4
)

func PerfRingBufferSize(defaultPages, maxBytes, minPages int) int {
	pageSize := os.Getpagesize()
	numCPU, err := PossibleCPUCount()
	if err != nil {
		numCPU = runtime.NumCPU()
	}
	pages := perfRingBufferPages(defaultPages, maxBytes, minPages, pageSize, numCPU)
	return pages * pageSize
}

func perfRingBufferPages(defaultPages, maxBytes, minPages, pageSize, numCPU int) int {
	if defaultPages <= 0 {
		defaultPages = 1
	}
	if minPages <= 0 {
		minPages = 1
	}

	pages := defaultPages
	if maxBytes > 0 && pageSize > 0 && numCPU > 0 {
		maxPages := PerfRingBufferPageLimit(maxBytes, pageSize, numCPU)
		if pages > maxPages {
			pages = maxPages
		}
		if pages < minPages && maxPages >= minPages {
			pages = minPages
		}
		return pages
	}
	if pages < minPages {
		return minPages
	}
	return pages
}

// PerfRingBufferPageLimit accounts for the reader rounding data pages up to a
// power of two. Metadata pages are separate. At least one data page is required
// per CPU, even when the topology cannot fit in the requested data budget.
func PerfRingBufferPageLimit(maxBytes, pageSize, numCPU int) int {
	if maxBytes <= 0 || pageSize <= 0 || numCPU <= 0 {
		return 1
	}
	pages := maxBytes / pageSize / numCPU
	if pages < 1 {
		return 1
	}
	return 1 << (bits.Len(uint(pages)) - 1)
}

func SmallPerfRingBufferSize() int {
	return PerfRingBufferSize(smallPerfDefaultPages, smallPerfDefaultMaxBytes, smallPerfMinPages)
}

func PerfWatermark(bufferSize int) int {
	// This version of the perf reader only drains rings notified by epoll.
	// A byte watermark can strand the last few short connections indefinitely
	// on an otherwise idle CPU. Event notification still drains a batch at once.
	return 0
}

type Runtime struct {
	collection *ebpf.Collection
	spec       *ebpf.CollectionSpec
	maps       map[string]*ebpf.Map

	staticProbes  []*attachedProbe
	dynamicProbes map[string]*attachedProbe
	perfReaders   []*PerfStream

	closeMu       sync.Mutex
	started       bool
	starting      bool
	closed        bool
	probesStopped bool
	hookEpoch     uint64
	pendingHooks  map[string]*hookOperation
	mu            sync.RWMutex

	Probes  []*HookSpec
	Streams []*PerfStream
}

type Map struct {
	Name string
}

func LoadRuntimeFromReader(reader io.ReaderAt, opts LoadOptions, probes []ProbeSpec, perfSpecs []PerfReaderSpec) (*Runtime, error) {
	if opts.RLimit != nil {
		if err := unix.Setrlimit(unix.RLIMIT_MEMLOCK, opts.RLimit); err != nil {
			return nil, fmt.Errorf("setrlimit memlock: %w", err)
		}
	}

	spec, err := ebpf.LoadCollectionSpecFromReader(reader)
	if err != nil {
		return nil, fmt.Errorf("load collection spec: %w", err)
	}

	if runtime.GOARCH == "386" {
		version, err := CurrentKernelVersion()
		if err != nil {
			return nil, fmt.Errorf("detect i386 kernel stack ABI: %w", err)
		}
		legacyFrame := uint64(0)
		if version < 0x0005000300000000 {
			legacyFrame = 1
		}
		if err := rewriteLegacyConstants(spec, []Constant{{Name: "dk_kernel_stack_legacy", Value: legacyFrame}}); err != nil {
			return nil, fmt.Errorf("patch i386 kernel stack ABI: %w", err)
		}
	}

	constants := opts.Constants
	if len(constants) > 0 {
		if opts.LegacyConstants {
			if err := rewriteLegacyConstants(spec, constants); err != nil {
				return nil, fmt.Errorf("rewrite legacy constants: %w", err)
			}
		} else {
			consts := make(map[string]interface{}, len(constants))
			for _, constant := range constants {
				consts[constant.Name] = constant.Value
			}
			if err := spec.RewriteConstants(consts); err != nil {
				return nil, fmt.Errorf("rewrite constants: %w", err)
			}
		}
	}

	if len(opts.DisabledPrograms) > 0 {
		for _, name := range opts.DisabledPrograms {
			delete(spec.Programs, name)
		}
	}
	for name, maxEntries := range opts.MapMaxEntries {
		if maxEntries == 0 {
			continue
		}
		if mp, ok := spec.Maps[name]; ok {
			mp.MaxEntries = maxEntries
		}
	}

	collOpts := opts.VerifierOptions
	mapReplacements := opts.MapReplacements
	if len(mapReplacements) > 0 {
		if collOpts.MapReplacements == nil {
			collOpts.MapReplacements = make(map[string]*ebpf.Map, len(mapReplacements))
		}
		for name, mp := range mapReplacements {
			collOpts.MapReplacements[name] = mp
		}
	}

	coll, err := ebpf.NewCollectionWithOptions(spec, collOpts)
	if err != nil {
		var verifierErr *ebpf.VerifierError
		if errors.As(err, &verifierErr) {
			return nil, fmt.Errorf("load collection: %w\nverifier log:\n%s", err, verifierErr)
		}
		return nil, fmt.Errorf("load collection: %w", err)
	}

	rt := &Runtime{
		collection:    coll,
		spec:          spec,
		maps:          make(map[string]*ebpf.Map, len(coll.Maps)),
		dynamicProbes: make(map[string]*attachedProbe),
	}

	for name, mp := range coll.Maps {
		rt.maps[name] = mp
	}

	for _, probe := range probes {
		ap, err := rt.prepareProbe(probe)
		if err != nil {
			coll.Close()
			return nil, err
		}
		rt.staticProbes = append(rt.staticProbes, ap)
	}

	for _, perfSpec := range perfSpecs {
		rt.perfReaders = append(rt.perfReaders, &PerfStream{spec: perfSpec})
	}

	return rt, nil
}

func (r *Runtime) LoadCollection(reader io.ReaderAt, opts LoadOptions) error {
	probes := make([]ProbeSpec, 0, len(r.Probes))
	for _, probe := range r.Probes {
		if probe == nil {
			continue
		}
		probes = append(probes, *probe)
	}

	perfSpecs := make([]PerfReaderSpec, 0, len(r.Streams))
	for _, stream := range r.Streams {
		if stream == nil {
			continue
		}
		perfSpecs = append(perfSpecs, PerfReaderSpec{
			MapName:          stream.Map.Name,
			BufferSize:       stream.PerfStreamOptions.PerfRingBufferSize,
			Watermark:        stream.PerfStreamOptions.Watermark,
			PerfErrChan:      stream.PerfStreamOptions.PerfErrChan,
			DataHandler:      stream.PerfStreamOptions.DataHandler,
			LostHandler:      stream.PerfStreamOptions.LostHandler,
			ErrorHandler:     stream.PerfStreamOptions.ErrorHandler,
			CPUChangeHandler: stream.PerfStreamOptions.CPUChangeHandler,
			DrainHandler:     stream.PerfStreamOptions.DrainHandler,
			PollInterval:     stream.PerfStreamOptions.PollInterval,
		})
	}

	loaded, err := LoadRuntimeFromReader(reader, opts, probes, perfSpecs)
	if err != nil {
		return err
	}

	r.closeMu.Lock()
	defer r.closeMu.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.collection != nil || r.starting || len(r.pendingHooks) != 0 {
		loaded.collection.Close()
		return errors.New("runtime collection already loaded or hook attachment pending")
	}
	r.collection = loaded.collection
	r.spec = loaded.spec
	r.maps = loaded.maps
	r.staticProbes = loaded.staticProbes
	r.dynamicProbes = loaded.dynamicProbes
	r.perfReaders = loaded.perfReaders
	r.started = false
	r.closed = false
	r.probesStopped = false
	return nil
}

func (r *Runtime) LoadFromReader(reader io.ReaderAt, spec LoadSpec) error {
	return r.LoadCollection(reader, spec)
}

func (r *Runtime) prepareProbe(spec ProbeSpec) (*attachedProbe, error) {
	spec = normalizeProbeSpec(spec)
	if spec.ID.Program == "" {
		return nil, fmt.Errorf("empty program name")
	}

	prog, ok := r.collection.Programs[spec.ID.Program]
	if !ok {
		return nil, fmt.Errorf("program %q not found", spec.ID.Program)
	}

	ap := &attachedProbe{
		ProbeSpec: spec,
		program:   prog,
	}

	if ps, ok := r.spec.Programs[spec.ID.Program]; ok {
		ap.sectionName = ps.SectionName
	}
	if ap.sectionName == "" {
		ap.sectionName = spec.ID.Program
	}

	return ap, nil
}

func normalizeProbeSpec(spec ProbeSpec) ProbeSpec {
	if spec.ID.Program == "" {
		spec.ID.Program = spec.ID.EBPFFuncName
	}
	return spec
}

func probeKey(id ProbeID) string {
	return id.UID + "\x00" + id.Program
}

func (r *Runtime) Start() error {
	r.mu.Lock()
	if r.closed || r.probesStopped {
		r.mu.Unlock()
		return errHookCanceled
	}
	if r.started {
		r.mu.Unlock()
		return nil
	}
	if r.starting {
		r.mu.Unlock()
		return errHookBusy
	}
	r.starting = true
	defer func() { r.mu.Lock(); r.starting = false; r.mu.Unlock() }()
	epoch := r.hookEpoch
	staticProbes := append([]*attachedProbe(nil), r.staticProbes...)
	perfReaders := append([]*PerfStream(nil), r.perfReaders...)
	r.mu.Unlock()

	for _, reader := range perfReaders {
		if err := reader.start(r); err != nil {
			_ = r.Close()
			return fmt.Errorf("start perf reader %q: %w", reader.spec.MapName, err)
		}
	}

	for _, probe := range staticProbes {
		if err := attachProbe(probe); err != nil {
			_ = r.Close()
			return fmt.Errorf("attach probe %q (%s): %w", probe.ID.Program, probe.sectionName, err)
		}
	}

	r.mu.Lock()
	if r.closed || r.probesStopped || r.hookEpoch != epoch {
		r.mu.Unlock()
		_ = r.DetachProbes()
		return errHookCanceled
	}
	r.started = true
	r.mu.Unlock()
	return nil
}

func (r *Runtime) StartRuntime() error {
	return r.Start()
}

// DetachProbes stops producers while retaining maps for a final collector scan.
func (r *Runtime) DetachProbes() error {
	r.mu.Lock()
	r.hookEpoch++
	r.probesStopped = true
	for _, operation := range r.pendingHooks {
		operation.canceled = true
	}
	probes := make([]*attachedProbe, 0, len(r.dynamicProbes)+len(r.staticProbes))
	for _, probe := range r.dynamicProbes {
		probes = append(probes, probe)
	}
	r.dynamicProbes = make(map[string]*attachedProbe)
	probes = append(probes, r.staticProbes...)
	r.started = false
	r.mu.Unlock()
	var firstErr error
	for _, probe := range probes {
		if err := detachProbe(probe); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (r *Runtime) Close() error {
	r.closeMu.Lock()
	defer r.closeMu.Unlock()
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
	firstErr := r.DetachProbes()
	r.mu.RLock()
	readers := append([]*PerfStream(nil), r.perfReaders...)
	r.mu.RUnlock()
	// Callbacks may look up maps. Waiting for them while holding mu deadlocks.
	for _, reader := range readers {
		if err := reader.close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.collection != nil {
		r.collection.Close()
		r.collection = nil
	}
	return firstErr
}

// RestartPerfStream replaces only the reader/rings. Programs and shared maps
// retain their identity. It is called by an owning supervisor, never a callback.
func (r *Runtime) RestartPerfStream(name string) error {
	if r == nil {
		return errors.New("nil runtime")
	}
	r.closeMu.Lock()
	defer r.closeMu.Unlock()
	r.mu.RLock()
	if r.collection == nil || !r.started {
		r.mu.RUnlock()
		return errors.New("runtime is not running")
	}
	var stream *PerfStream
	for _, candidate := range r.perfReaders {
		if candidate.spec.MapName == name {
			stream = candidate
			break
		}
	}
	r.mu.RUnlock()
	if stream == nil {
		return fmt.Errorf("perf stream %q not found", name)
	}
	// The final old callbacks may look up shared maps: do not hold mu here.
	if err := stream.close(); err != nil && !errors.Is(err, perf.ErrClosed) {
		return err
	}
	return stream.start(r)
}

func (r *Runtime) Shutdown() error {
	return r.Close()
}

func (r *Runtime) LookupMap(name string) (*ebpf.Map, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	mp, ok := r.maps[name]
	if !ok {
		return nil, fmt.Errorf("map %q not found", name)
	}
	return mp, nil
}

// LookupProgram returns a borrowed program owned by the runtime.
func (r *Runtime) LookupProgram(name string) (*ebpf.Program, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.collection == nil {
		return nil, fmt.Errorf("runtime collection unavailable")
	}
	program, ok := r.collection.Programs[name]
	if !ok {
		return nil, fmt.Errorf("program %s unavailable", name)
	}
	return program, nil
}

func (r *Runtime) LookupHook(id HookID) (*HookSpec, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if probe, ok := r.dynamicProbes[probeKey(id)]; ok {
		return &probe.ProbeSpec, true
	}

	for _, probe := range r.staticProbes {
		if probeKey(probe.ID) == probeKey(id) {
			return &probe.ProbeSpec, true
		}
	}

	return nil, false
}

func (r *Runtime) AttachHook(spec HookSpec) error {
	return r.attachHook(spec, r.prepareDynamicProbe, attachProbe, detachProbe)
}

// Called with the runtime lock held: only duplicate kernel FDs here. ELF and
// tracefs work happens after unlocking, and the duplicate survives Close.
func (r *Runtime) prepareDynamicProbe(spec HookSpec) (*attachedProbe, func(), error) {
	if r.collection == nil {
		return nil, nil, errors.New("runtime collection unavailable")
	}
	probe, err := r.prepareProbe(spec)
	if err != nil {
		return nil, nil, err
	}
	program, err := probe.program.Clone()
	if err != nil {
		return nil, nil, err
	}
	probe.program = program
	if probe.SocketFD > 0 {
		fd, err := unix.FcntlInt(uintptr(probe.SocketFD), unix.F_DUPFD_CLOEXEC, 0)
		if err != nil {
			program.Close()
			return nil, nil, err
		} //nolint:errcheck
		probe.socketFD, probe.socketOwned = fd, true
	}
	return probe, func() { program.Close() }, nil //nolint:errcheck
}

func sameProbeSpec(a, b ProbeSpec) bool {
	a = normalizeProbeSpec(a)
	b = normalizeProbeSpec(b)
	return probeKey(a.ID) == probeKey(b.ID) &&
		a.KProbeMaxActive == b.KProbeMaxActive &&
		a.TraceFSPrefix == b.TraceFSPrefix &&
		a.KernelSymbol == b.KernelSymbol &&
		a.UprobeOffset == b.UprobeOffset &&
		a.BinaryPath == b.BinaryPath &&
		a.SocketFD == b.SocketFD
}

func (r *Runtime) DetachHookSpec(id HookID) error {
	r.mu.Lock()
	key := probeKey(id)
	operation := r.pendingHooks[key]
	if operation != nil {
		operation.canceled = true
		r.mu.Unlock()
		return nil
	}
	probe := r.dynamicProbes[key]
	if probe == nil {
		r.mu.Unlock()
		return fmt.Errorf("probe not found: %+v", id)
	}
	delete(r.dynamicProbes, key)
	if r.pendingHooks == nil {
		r.pendingHooks = make(map[string]*hookOperation)
	}
	// Keep this key reserved until the old link/socket has actually detached.
	r.pendingHooks[key] = &hookOperation{epoch: r.hookEpoch, canceled: true}
	r.mu.Unlock()
	err := detachProbe(probe)
	r.mu.Lock()
	delete(r.pendingHooks, key)
	r.mu.Unlock()
	return err
}

func (p *ProbeSpec) Program() *ebpf.Program {
	return nil
}

func attachProbe(probe *attachedProbe) error {
	return attachProbeWithExecutable(probe, nil)
}

func attachProbeWithExecutable(probe *attachedProbe, executable *UprobeExecutable) error {
	probe.mu.Lock()
	defer probe.mu.Unlock()
	probe.detached = false
	if probe.link != nil {
		return nil
	}

	section := probe.sectionName
	if executable != nil && !strings.HasPrefix(section, "uprobe/") && !strings.HasPrefix(section, "uretprobe/") {
		return fmt.Errorf("prepared executable requires a uprobe section: %q", section)
	}
	switch {
	case strings.HasPrefix(section, "kprobe/"):
		symbol := strings.TrimPrefix(section, "kprobe/")
		if probe.KernelSymbol != "" {
			symbol = probe.KernelSymbol
		}
		lnk, err := link.Kprobe(symbol, probe.program, &link.KprobeOptions{TraceFSPrefix: probe.TraceFSPrefix})
		if err != nil {
			return err
		}
		probe.link = lnk
		return nil
	case strings.HasPrefix(section, "kretprobe/"):
		symbol := strings.TrimPrefix(section, "kretprobe/")
		if probe.KernelSymbol != "" {
			symbol = probe.KernelSymbol
		}
		opts := &link.KprobeOptions{TraceFSPrefix: probe.TraceFSPrefix}
		if probe.KProbeMaxActive > 0 {
			if supported, _, err := SupportsRetprobeMaxActiveOverride(); err == nil {
				if supported {
					opts.RetprobeMaxActive = probe.KProbeMaxActive
				}
			} else {
				return fmt.Errorf("detect kretprobe maxactive support: %w", err)
			}
		}
		lnk, err := link.Kretprobe(symbol, probe.program, opts)
		if err != nil {
			return err
		}
		probe.link = lnk
		return nil
	case strings.HasPrefix(section, "tracepoint/"):
		rest := strings.TrimPrefix(section, "tracepoint/")
		parts := strings.SplitN(rest, "/", 2)
		if len(parts) != 2 {
			return fmt.Errorf("invalid tracepoint section %q", section)
		}
		lnk, err := link.Tracepoint(parts[0], parts[1], probe.program, nil)
		if err != nil {
			return err
		}
		probe.link = lnk
		return nil
	case strings.HasPrefix(section, "uprobe/"), strings.HasPrefix(section, "uretprobe/"):
		if probe.BinaryPath == "" {
			return fmt.Errorf("binary path is empty for %q", probe.ID.Program)
		}
		var symbol string
		if strings.HasPrefix(section, "uprobe/") {
			symbol = strings.TrimPrefix(section, "uprobe/")
		} else {
			symbol = strings.TrimPrefix(section, "uretprobe/")
		}
		if executable == nil {
			var err error
			executable, err = OpenUprobeExecutable(probe.BinaryPath)
			if err != nil {
				return err
			}
			defer executable.Close() //nolint:errcheck
		}
		offset, err := executable.resolveOffset(symbol, probe.UprobeOffset)
		if err != nil {
			return err
		}
		ex := executable.executable
		// Keep a stable non-empty symbol name even for offset-based uprobes.
		// On older kernels, cilium/ebpf falls back from perf_uprobe PMU to
		// tracefs and uses the symbol to derive the trace event name.
		// Address-based attachment still works because opts.Address takes
		// precedence over symbol resolution inside link.Executable.
		opts := &link.UprobeOptions{Address: offset}
		if strings.HasPrefix(section, "uretprobe/") {
			lnk, err := ex.Uretprobe(symbol, probe.program, opts)
			if err != nil {
				return err
			}
			probe.link = lnk
			return nil
		}
		lnk, err := ex.Uprobe(symbol, probe.program, opts)
		if err != nil {
			return err
		}
		probe.link = lnk
		return nil
	case strings.HasPrefix(section, "socket"):
		if probe.SocketFD <= 0 {
			return fmt.Errorf("socket fd is empty for %q", probe.ID.Program)
		}
		fd := probe.SocketFD
		if probe.socketOwned {
			fd = probe.socketFD
		}
		err := unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_ATTACH_BPF, probe.program.FD())
		probe.socketAttached = err == nil
		return err
	default:
		return fmt.Errorf("unsupported section %q for %q", section, probe.ID.Program)
	}
}

func detachProbe(probe *attachedProbe) error {
	if probe == nil {
		return nil
	}
	probe.mu.Lock()
	defer probe.mu.Unlock()
	if probe.detached {
		return nil
	}
	probe.detached = true
	if probe.socketOwned {
		defer func() { unix.Close(probe.socketFD); probe.socketOwned = false }() //nolint:errcheck
	}
	if probe.link != nil {
		err := probe.link.Close()
		probe.link = nil
		return err
	}
	if probe.socketAttached {
		fd := probe.SocketFD
		if probe.socketOwned {
			fd = probe.socketFD
		}
		probe.socketAttached = false
		return unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_DETACH_BPF, 0)
	}
	return nil
}

func (s *PerfStream) start(runtime *Runtime) error {
	if s.reader != nil {
		return nil
	}
	mp, err := runtime.LookupMap(s.spec.MapName)
	if err != nil {
		return err
	}
	size := s.spec.BufferSize
	if size == 0 {
		size = os.Getpagesize()
	}
	reader, err := perf.NewReaderWithOptions(mp, size, perf.ReaderOptions{
		Watermark: s.spec.Watermark, CPURefreshInterval: time.Second, CPUChangeHandler: s.spec.CPUChangeHandler,
	})
	if err != nil {
		return err
	}
	// Restart joins the old consumer before installing this reader generation.
	s.closing.Store(false)
	s.reader = reader
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		var records [16]perf.Record
		lastDrain := time.Now()
		drainAgain := false
		for {
			drainInterval := s.spec.PollInterval
			if drainAgain && !s.closing.Load() && drainInterval > time.Millisecond {
				drainInterval = time.Millisecond
			}
			if drainInterval > 0 {
				// Keep a future deadline during close: a past deadline may
				// bypass epoll even while another CPU has unread records.
				deadline := lastDrain.Add(drainInterval)
				if !deadline.After(time.Now()) {
					deadline = time.Now().Add(drainInterval)
				}
				s.reader.SetDeadline(deadline)
			}
			n, err := s.reader.ReadBatch(records[:])
			// A partial batch is still owned and must be delivered before an
			// error or close notification, preserving final-event draining.
			for i := 0; i < n; i++ {
				record := &records[i]
				if record.LostSamples > 0 {
					if s.spec.LostHandler != nil {
						s.spec.LostHandler(record.CPU, record.LostSamples, s, runtime)
					}
				} else if s.spec.DataHandler != nil {
					s.spec.DataHandler(record.CPU, record.RawSample, s, runtime)
				}
				record.LostSamples = 0
				record.RawSample = record.RawSample[:0]
			}
			// Backup producers can stop writing perf while waiting for ACK.
			// Check recovery after each delivered batch, before waiting in epoll:
			// a full idle poll can exhaust the backup during a short burst.
			final := s.closing.Load() && n == 0 && !drainAgain
			if s.spec.DrainHandler != nil && (n > 0 || time.Since(lastDrain) >= drainInterval || final || errors.Is(err, perf.ErrClosed)) {
				lastDrain = time.Now()
				var drainErr error
				drainAgain, drainErr = s.spec.DrainHandler(s, runtime, final)
				if drainErr != nil && s.spec.ErrorHandler != nil {
					s.spec.ErrorHandler(drainErr, s, runtime)
				}
			}
			if final {
				return
			}
			if errors.Is(err, os.ErrDeadlineExceeded) && s.spec.PollInterval > 0 {
				continue
			}
			if err != nil {
				if errors.Is(err, perf.ErrClosed) {
					return
				}
				if s.spec.ErrorHandler != nil {
					s.spec.ErrorHandler(err, s, runtime)
				}
				if s.spec.PerfErrChan != nil {
					select {
					case s.spec.PerfErrChan <- err:
					default:
					}
				}
				time.Sleep(50 * time.Millisecond)
			}
		}
	}()
	return nil
}

func (s *PerfStream) close() error {
	if s.reader == nil {
		return nil
	}
	if s.spec.DrainHandler != nil && s.spec.PollInterval > 0 {
		// Producers are detached before streams close. The bounded reader
		// deadline wakes this consumer to drain perf and recovery before unmap.
		s.closing.Store(true)
		s.wg.Wait()
		err := s.reader.Close()
		s.reader = nil
		return err
	}
	err := s.reader.Close()
	s.wg.Wait()
	s.reader = nil
	return err
}

func SanitizeUprobeAddresses(f *elf.File, syms []elf.Symbol) {
	if f == nil {
		return
	}
	for idx := range syms {
		if f.Type != elf.ET_EXEC && f.Type != elf.ET_DYN {
			continue
		}
		for _, prog := range f.Progs {
			if prog.Type != elf.PT_LOAD {
				continue
			}
			if syms[idx].Value >= prog.Vaddr && syms[idx].Value < prog.Vaddr+prog.Memsz {
				syms[idx].Value = syms[idx].Value - prog.Vaddr + prog.Off
				break
			}
		}
	}
}
