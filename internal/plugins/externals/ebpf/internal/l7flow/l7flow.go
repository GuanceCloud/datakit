//go:build linux
// +build linux

// Package l7flow collects http(s) request flow
package l7flow

//go:generate go run ../c/genlayout -target l7flow

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/GuanceCloud/cliutils/logger"
	"github.com/GuanceCloud/cliutils/point"
	"github.com/cilium/ebpf"
	"golang.org/x/sys/unix"

	bpfutil "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
	dkebpf "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/c"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/protodec"
	dknetflow "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netflow"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/procwatch"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/pkg/cli"
)

const HTTPPayloadMaxsize = 157

const (
	apiflowPerfBufferPagesEnv  = "DK_EBPF_APIFLOW_PERF_PAGES"
	apiflowMinCaptureSizeEnv   = "DK_EBPF_APIFLOW_MIN_CAPTURE_SIZE"
	apiflowPerfLostLogInterval = 10 * time.Second

	apiflowDefaultPerfBufferPages    = 1024
	apiflowDefaultPerfBufferMaxBytes = 128 * 1024 * 1024
	apiflowMinPerfBufferPages        = 64

	apiflowArgMapMaxEntriesEnv            = "DK_EBPF_L7FLOW_ARG_MAP_MAX_ENTRIES"
	apiflowSKMapMaxEntriesEnv             = "DK_EBPF_L7FLOW_SK_MAP_MAX_ENTRIES"
	apiflowProtocolFilterMapMaxEntriesEnv = "DK_EBPF_L7FLOW_PROTOCOL_FILTER_MAP_MAX_ENTRIES"
	defaultApiflowArgMapMaxEntries        = 16384
	defaultApiflowSKMapMaxEntries         = 65536
	defaultApiflowProtocolFilterEntries   = 65536
	minApiflowArgMapMaxEntries            = 128
	minApiflowStateMapMaxEntries          = 1024
	maxApiflowMapMaxEntries               = 1048576
)

const (
	mapAPIFlowSyscallRWArg       = "mp_syscall_rw_arg"
	mapAPIFlowSyscallRWVArg      = "mp_syscall_rw_v_arg"
	mapAPIFlowSKInfo             = "mp_sk_inf"
	mapAPIFlowSSLReadArgs        = "bpfmap_ssl_read_args"
	mapAPIFlowSSLSetFDArgs       = "bpfmap_ssl_set_fd_args"
	mapAPIFlowBIONewSocketArgs   = "bpfmap_bio_new_socket_args"
	mapAPIFlowSSLContextSockFD   = "bpfmap_ssl_ctx_sockfd"
	mapAPIFlowSSLBIOFD           = "bpfmap_ssl_bio_fd"
	mapAPIFlowSyscallSendfileArg = "bpfmap_syscall_sendfile_arg"
	mapAPIFlowProtocolFilter     = "mp_protocol_filter"
)

// const srcNameM = "httpflow"

const (
	NoValue           = "N/A"
	DirectionOutgoing = "outgoing"
	DirectionIncoming = "incoming"
)

const (
	ConnL3Mask uint32 = dknetflow.ConnL3Mask
	ConnL3IPv4 uint32 = dknetflow.ConnL3IPv4
	ConnL3IPv6 uint32 = dknetflow.ConnL3IPv6

	ConnL4Mask uint32 = dknetflow.ConnL4Mask
	ConnL4TCP  uint32 = dknetflow.ConnL4TCP
	ConnL4UDP  uint32 = dknetflow.ConnL4UDP

	L7BufferShift     = 12
	PayloadBufSize    = 1 << L7BufferShift
	KernelTaskCommLen = 16

	inputHTTPFlow = "ebpf-net/httpflow"
	inputTracing  = "ebpf-net/bpftracing"
)

var (
	// libssl.
	RegexpLibSSL    = regexp.MustCompile(`libssl.so`)
	RegexpLibCrypto = regexp.MustCompile(`libcrypto.so`)

	// TODO: guntls.
)

type (
	HTTPStats struct {
		Direction string

		ReqMethod uint8

		Path     string
		RespCode uint32

		HTTPVersion uint32

		// PidTid uint64

		Recv int
		Send int

		ReqSeq  int64
		RespSeq int64

		ReqTS  uint64
		RespTS uint64
	}

	HTTPReqFinishedInfo struct {
		ConnInfo  comm.ConnectionInfo
		HTTPStats HTTPStats
	}
)

func readMeta(buf *CNetEventComm, dst *comm.ConnectionInfo) {
	conn := buf.meta.sk_inf.conn

	// 暂时屏蔽 uds，其 ip port 为 0； ebpf 暂时不采集此类 socket
	dst.Saddr = (*(*[4]uint32)(unsafe.Pointer(&conn.saddr))) //nolint:gosec
	dst.Daddr = (*(*[4]uint32)(unsafe.Pointer(&conn.daddr))) //nolint:gosec
	dst.Sport = uint32(conn.sport)
	dst.Dport = uint32(conn.dport)
	dst.Pid = conn.pid
	dst.Netns = conn.netns
	dst.Meta = conn.meta
	dst.TaskName = taskCommString((*[KernelTaskCommLen]byte)(unsafe.Pointer(&buf.meta.comm))) //nolint:gosec
	dst.BirthMonoNS = buf.meta.sk_inf.uni_id.ktime
	dst.ObservedMonoNS = buf.meta.ts
	dst.NATDaddr, dst.NATDport, dst.NATState = [4]uint32{}, 0, buf.meta.nat_state
	if dst.NATState == comm.NATProven {
		dst.NATDaddr, dst.NATDport = buf.meta.nat_daddr, uint32(buf.meta.nat_dport)
	}
}

func taskCommString(comm *[KernelTaskCommLen]byte) string {
	if comm == nil {
		return ""
	}

	start := 0
	for start < len(comm) {
		switch comm[start] {
		case 0, ' ', '\t', '\n', '\r', '\v', '\f':
			start++
		default:
			goto trimRight
		}
	}

	return ""

trimRight:
	end := len(comm)
	for end > start {
		switch comm[end-1] {
		case 0, ' ', '\t', '\n', '\r', '\v', '\f':
			end--
		default:
			return string(comm[start:end])
		}
	}

	return ""
}

var log = logger.DefaultSLogger("ebpf")

func Init(nl *logger.Logger) {
	log = nl
	comm.Init(nl)
	protodec.Init()
}

var (
	libSSLRequired   = []string{"uprobe__SSL_read", "uretprobe__SSL_read", "uprobe__SSL_write", "uretprobe__SSL_write", "uprobe__SSL_free"}
	libSSLOptional   = []string{"uprobe__SSL_read_ex", "uretprobe__SSL_read_ex", "uprobe__SSL_write_ex", "uretprobe__SSL_write_ex", "uprobe__SSL_set_fd", "uretprobe__SSL_set_fd", "uprobe__SSL_set_bio", "uretprobe__SSL_new"}
	libSSLSection    = append(append([]string(nil), libSSLRequired...), libSSLOptional...)
	libcryptoSection = []string{"uprobe__BIO_new_socket", "uretprobe__BIO_new_socket", "uprobe__BIO_free"}
)

type perferEventHandle = bpfutil.PerfHandler

type perfLostWarningLimiter struct {
	mu         sync.Mutex
	lastLogAt  time.Time
	suppressed uint64
	now        func() time.Time
}

func newPerfLostWarningLimiter(now func() time.Time) *perfLostWarningLimiter {
	if now == nil {
		now = time.Now
	}
	return &perfLostWarningLimiter{now: now}
}

func (l *perfLostWarningLimiter) format(cpu int, count uint64) string {
	if l == nil || count == 0 {
		return ""
	}

	now := l.now()

	l.mu.Lock()
	defer l.mu.Unlock()

	if l.lastLogAt.IsZero() || now.Sub(l.lastLogAt) >= apiflowPerfLostLogInterval {
		suppressed := l.suppressed
		l.suppressed = 0
		l.lastLogAt = now
		if suppressed == 0 {
			return fmt.Sprintf("lost %d events on cpu %d", count, cpu)
		}
		return fmt.Sprintf("lost %d events on cpu %d (aggregated %d additional lost events over %s)",
			count, cpu, suppressed, apiflowPerfLostLogInterval)
	}

	l.suppressed += count
	return ""
}

func apiflowPerfRingBufferSize() int {
	numCPU, err := bpfutil.PossibleCPUCount()
	if err != nil {
		numCPU = goruntime.NumCPU()
	}
	return apiflowPerfRingBufferPages(numCPU, os.Getpagesize()) * os.Getpagesize()
}

func apiflowPerfRingBufferPages(numCPU, pageSize int) int {
	pages := defaultApiflowPerfBufferPages(numCPU, pageSize)
	if raw := strings.TrimSpace(os.Getenv(apiflowPerfBufferPagesEnv)); raw != "" {
		switch v, err := strconv.Atoi(raw); {
		case err != nil:
			log.Warnf("invalid %s=%q: %v", apiflowPerfBufferPagesEnv, raw, err)
		case v <= 0:
			log.Warnf("invalid %s=%q: must be > 0", apiflowPerfBufferPagesEnv, raw)
		default:
			pages = v
		}
	}
	if maxPages := maxApiflowPerfBufferPages(numCPU, pageSize); pages > maxPages {
		pages = maxPages
	}
	return pages
}

func defaultApiflowPerfBufferPages(numCPU, pageSize int) int {
	pages := apiflowDefaultPerfBufferPages
	if numCPU > 0 && pageSize > 0 {
		maxPages := maxApiflowPerfBufferPages(numCPU, pageSize)
		if maxPages < pages {
			pages = maxPages
		}
		if pages < apiflowMinPerfBufferPages && maxPages >= apiflowMinPerfBufferPages {
			pages = apiflowMinPerfBufferPages
		}
	}
	if pages < 1 {
		return 1
	}
	if pages < apiflowMinPerfBufferPages &&
		(numCPU <= 0 || pageSize <= 0) {
		return apiflowMinPerfBufferPages
	}
	return pages
}

func maxApiflowPerfBufferPages(numCPU, pageSize int) int {
	if numCPU <= 0 || pageSize <= 0 {
		return apiflowDefaultPerfBufferPages
	}
	return bpfutil.PerfRingBufferPageLimit(apiflowDefaultPerfBufferMaxBytes, pageSize, numCPU)
}

func apiflowPerfWatermark(int) int {
	// Sparse traffic must wake the reader, including the final TLS or close event.
	return 0
}

func apiflowMinCaptureSizePatch() (bpfutil.ConstantPatch, bool) {
	patch := bpfutil.ConstantPatch{
		Name:  "apiflow_min_capture_size",
		Value: uint64(0),
	}

	raw := strings.TrimSpace(os.Getenv(apiflowMinCaptureSizeEnv))
	if raw == "" {
		return patch, true
	}

	v, err := strconv.Atoi(raw)
	if err != nil {
		log.Warnf("invalid %s=%q: %v", apiflowMinCaptureSizeEnv, raw, err)
		return patch, true
	}
	if v < 0 {
		log.Warnf("invalid %s=%q: must be >= 0", apiflowMinCaptureSizeEnv, raw)
		return patch, true
	}

	log.Infof("apiflow minimum capture size: %d", v)
	patch.Value = uint64(v)
	return patch, true
}

func apiflowMapMaxEntriesOverride() map[string]uint32 {
	argEntries := apiflowMapMaxEntriesFromEnv(
		apiflowArgMapMaxEntriesEnv,
		defaultApiflowArgMapMaxEntries,
		minApiflowArgMapMaxEntries,
		maxApiflowMapMaxEntries,
	)
	skEntries := apiflowMapMaxEntriesFromEnv(
		apiflowSKMapMaxEntriesEnv,
		defaultApiflowSKMapMaxEntries,
		minApiflowStateMapMaxEntries,
		maxApiflowMapMaxEntries,
	)
	protocolFilterEntries := apiflowMapMaxEntriesFromEnv(
		apiflowProtocolFilterMapMaxEntriesEnv,
		defaultApiflowProtocolFilterEntries,
		minApiflowStateMapMaxEntries,
		maxApiflowMapMaxEntries,
	)

	cpus, err := bpfutil.PossibleCPUCount()
	if err != nil {
		cpus = goruntime.NumCPU()
	}
	return map[string]uint32{
		"mp_apiflow_recovery_ack":    uint32(cpus),
		"mp_socket_io_order":         argEntries,
		"mp_connect_sk":              argEntries,
		mapAPIFlowSyscallRWArg:       argEntries,
		mapAPIFlowSyscallRWVArg:      argEntries,
		mapAPIFlowSSLReadArgs:        argEntries,
		mapAPIFlowSSLSetFDArgs:       argEntries,
		mapAPIFlowBIONewSocketArgs:   argEntries,
		mapAPIFlowSSLContextSockFD:   skEntries,
		mapAPIFlowSSLBIOFD:           skEntries,
		mapAPIFlowSyscallSendfileArg: argEntries,
		mapAPIFlowSKInfo:             skEntries,
		mapAPIFlowProtocolFilter:     protocolFilterEntries,
	}
}

func apiflowMapMaxEntries(enableTLS bool) map[string]uint32 {
	entries := apiflowMapMaxEntriesOverride()
	if !enableTLS {
		// Generic syscall programs still reference these maps, but their only
		// producers are the disabled OpenSSL uprobes. Keep valid empty maps
		// without preallocating the normal TLS connection/argument capacity.
		for _, name := range []string{mapAPIFlowSSLReadArgs, mapAPIFlowSSLSetFDArgs,
			mapAPIFlowBIONewSocketArgs, mapAPIFlowSSLContextSockFD, mapAPIFlowSSLBIOFD} {
			entries[name] = 1
		}
	}
	return entries
}

func apiflowMapMaxEntriesFromEnv(key string, fallback, min, max uint32) uint32 {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	n, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || n == 0 {
		log.Warnf("invalid %s=%q, use default %d", key, raw, fallback)
		return fallback
	}
	if n < uint64(min) {
		return min
	}
	if n > uint64(max) {
		return max
	}
	return uint32(n)
}

func filterUnavailableAPIFlowKernelProbes(probes []*bpfutil.HookSpec) []*bpfutil.HookSpec {
	return filterUnavailableAPIFlowKernelProbesWithLookup(probes, bpfutil.HasKernelSymbol)
}

func filterUnavailableAPIFlowKernelProbesWithLookup(
	probes []*bpfutil.HookSpec,
	hasSymbol func(string) (bool, error),
) []*bpfutil.HookSpec {
	if len(probes) == 0 || hasSymbol == nil {
		return probes
	}

	filtered := make([]*bpfutil.HookSpec, 0, len(probes))
	for _, probe := range probes {
		if probe == nil {
			continue
		}
		symbol, ok := bpfutil.KernelProbeSymbol(*probe)
		if !ok {
			filtered = append(filtered, probe)
			continue
		}
		found, err := hasSymbol(symbol)
		if err != nil {
			exporter.RecordKernelFunctionStatus("l7flow", probe.ID.Program, symbol, "unknown", err.Error())
			log.Warnf("detect kernel symbol %q for l7flow probe %q failed: %v",
				symbol, probe.ID.Program, err)
			filtered = append(filtered, probe)
			continue
		}
		if !found {
			exporter.RecordKernelFunctionStatus("l7flow", probe.ID.Program, symbol, "missing", "kernel symbol not found")
			log.Warnf("skip l7flow optional probe %q: kernel symbol %q not found",
				probe.ID.Program, symbol)
			continue
		}
		exporter.RecordKernelFunctionStatus("l7flow", probe.ID.Program, symbol, "available", "")
		filtered = append(filtered, probe)
	}
	return filtered
}

func filterUnavailableAPIFlowTracepoints(probes []*bpfutil.HookSpec) []*bpfutil.HookSpec {
	return filterUnavailableAPIFlowTracepointsWithLookup(probes, tracepointEventExists)
}

func filterUnavailableAPIFlowTracepointsWithLookup(
	probes []*bpfutil.HookSpec,
	hasTracepoint func(group, event string) (bool, error),
) []*bpfutil.HookSpec {
	if len(probes) == 0 || hasTracepoint == nil {
		return probes
	}

	filtered := make([]*bpfutil.HookSpec, 0, len(probes))
	for _, probe := range probes {
		group, event, ok := apiFlowTracepointEvent(probe)
		if !ok {
			filtered = append(filtered, probe)
			continue
		}

		found, err := hasTracepoint(group, event)
		eventName := group + "/" + event
		if err != nil {
			exporter.RecordKernelFunctionStatus("l7flow", probe.ID.Program, eventName, "unknown", err.Error())
			log.Warnf("detect tracepoint %q for l7flow probe %q failed: %v",
				eventName, probe.ID.Program, err)
			filtered = append(filtered, probe)
			continue
		}
		if !found {
			exporter.RecordKernelFunctionStatus("l7flow", probe.ID.Program, eventName, "missing", "tracepoint event not found")
			log.Warnf("skip l7flow optional tracepoint probe %q: event %q not found",
				probe.ID.Program, eventName)
			continue
		}
		exporter.RecordKernelFunctionStatus("l7flow", probe.ID.Program, eventName, "available", "")
		filtered = append(filtered, probe)
	}
	return filtered
}

func apiFlowTracepointEvent(probe *bpfutil.HookSpec) (string, string, bool) {
	if probe == nil {
		return "", "", false
	}
	if strings.HasPrefix(probe.ID.Program, "tracepoint__socketcall_") {
		return "syscalls", "sys_exit_socketcall", true
	}
	if probe.ID.Program == "tracepoint__sched_process_exit" {
		return "sched", "sched_process_exit", true
	}
	const tracepointProgramPrefix = "tracepoint__sys_"
	if !strings.HasPrefix(probe.ID.Program, tracepointProgramPrefix) {
		return "", "", false
	}
	return "syscalls", strings.TrimPrefix(probe.ID.Program, "tracepoint__"), true
}

func hasAPIFlowSyscallTracepoint(probes []*bpfutil.HookSpec) bool {
	for _, probe := range probes {
		if _, _, ok := apiFlowTracepointEvent(probe); ok {
			return true
		}
	}
	return false
}

func tracepointEventExists(group, event string) (bool, error) {
	return tracepointEventExistsInRoots([]string{
		"/sys/kernel/tracing/events",
		"/sys/kernel/debug/tracing/events",
	}, group, event)
}

func tracepointEventExistsInRoots(roots []string, group, event string) (bool, error) {
	rootAvailable := false
	for _, root := range roots {
		info, err := os.Stat(root)
		switch {
		case err == nil && info.IsDir():
			rootAvailable = true
		case err == nil:
			continue
		case os.IsNotExist(err):
			continue
		default:
			return false, err
		}

		_, err = os.Stat(filepath.Join(root, group, event))
		switch {
		case err == nil:
			return true, nil
		case os.IsNotExist(err):
			continue
		default:
			return false, err
		}
	}
	if !rootAvailable {
		return false, fmt.Errorf("tracepoint events root not found")
	}
	return false, nil
}

func NewHTTPFlowRuntime(patches []bpfutil.ConstantPatch, bmaps map[string]*ebpf.Map,
	bufHandler perferEventHandle, enableTLS bool, onLost ...func(),
) (*bpfutil.Runtime, *procwatch.LibraryTracker, error) {
	lostWarnLimiter := newPerfLostWarningLimiter(nil)
	recovery := newAPIEventRecovery(bufHandler)
	recovery.onGap = func() {
		for _, fn := range onLost {
			if fn != nil {
				fn()
			}
		}
	}
	if patch, ok := apiflowMinCaptureSizePatch(); ok {
		patches = append(patches, patch)
	}
	useLegacyConsts, kernelVersion, err := bpfutil.UseLegacyConstObjects()
	if err != nil {
		log.Warnf("detect kernel version for legacy eBPF constants failed: %v", err)
	}
	perfRingBufferSize := apiflowPerfRingBufferSize()

	runtime := &bpfutil.Runtime{
		Streams: []*bpfutil.PerfStream{
			{
				Map: bpfutil.Map{
					Name: "mp_upload_netwrk_events",
				},
				PerfStreamOptions: bpfutil.PerfStreamOptions{
					PerfRingBufferSize: perfRingBufferSize,
					Watermark:          apiflowPerfWatermark(perfRingBufferSize),
					DataHandler:        recovery.handle,
					DrainHandler:       recovery.drain,
					PollInterval:       apiRecoveryPollInterval,
					LostHandler: func(CPU int, count uint64, stream *bpfutil.PerfStream, runtime *bpfutil.Runtime) {
						exporter.AddPerfLost("l7flow", stream.Name, count)
						// Recovery may already have delivered this transport loss.
						// Its source-sequence check signals only unrecovered gaps.
						if msg := lostWarnLimiter.format(CPU, count); msg != "" {
							log.Warn(msg)
						}
					},
					ErrorHandler: func(err error, stream *bpfutil.PerfStream, runtime *bpfutil.Runtime) {
						exporter.IncPerfReadError("l7flow", stream.Name)
						log.Warnf("l7flow perf stream stopped: %v", err)
					},
				},
			},
		},
	}
	loadRuntime := func(legacy bool) error {
		loadSpec := bpfutil.LoadSpec{
			RLimit: &unix.Rlimit{
				Cur: math.MaxUint64,
				Max: math.MaxUint64,
			},
			Constants:       patches,
			LegacyConstants: legacy,
			MapMaxEntries:   apiflowMapMaxEntries(enableTLS),
		}
		if bmaps != nil {
			loadSpec.MapReplacements = bmaps
			for _, name := range []string{"bpfmap_sockets", "bpfmap_flows"} {
				if mp := bmaps[name]; mp != nil {
					loadSpec.MapMaxEntries[name] = mp.MaxEntries()
				}
			}
		}

		runtime.Probes = append(runtime.Probes[:0], []*bpfutil.HookSpec{
			{
				ID: bpfutil.HookID{
					Program: "tracepoint__sys_enter_read",
				},
			},
			{
				ID: bpfutil.HookID{Program: "tracepoint__sys_exit_read"},
			},
			{
				ID: bpfutil.HookID{Program: "tracepoint__sys_enter_write"},
			},
			{
				ID: bpfutil.HookID{Program: "tracepoint__sys_exit_write"},
			},
			{
				ID: bpfutil.HookID{Program: "tracepoint__sys_enter_recvfrom"},
			},
			{
				ID: bpfutil.HookID{Program: "tracepoint__sys_exit_recvfrom"},
			},
			{
				ID: bpfutil.HookID{Program: "tracepoint__sys_enter_sendto"},
			},
			{
				ID: bpfutil.HookID{Program: "tracepoint__sys_exit_sendto"},
			},
			{
				ID: bpfutil.HookID{Program: "tracepoint__sys_enter_writev"},
			},
			{
				ID: bpfutil.HookID{Program: "tracepoint__sys_exit_writev"},
			},
			{
				ID: bpfutil.HookID{Program: "tracepoint__sys_enter_readv"},
			},
			{
				ID: bpfutil.HookID{Program: "tracepoint__sys_exit_readv"},
			},
			{
				ID: bpfutil.HookID{
					Program: "kprobe__tcp_close",
					UID:     "tcp_close_apiflow",
				},
			},
			{
				ID: bpfutil.HookID{Program: "tracepoint__sys_enter_sendfile64"},
			},
			{
				ID: bpfutil.HookID{Program: "tracepoint__sys_exit_sendfile64"},
			},
		}...)

		binName := "apiflow.o"
		binLoader := dkebpf.APIFlowBin
		if legacy {
			log.Infof("kernel %#x uses legacy constant encoding for apiflow", kernelVersion)
			binName = "apiflow_legacy.o"
			binLoader = dkebpf.APIFlowLegacyBin
			log.Infof("kernel %#x loading legacy apiflow object", kernelVersion)
		}
		for _, name := range []string{"sendmsg", "recvmsg", "splice"} {
			for _, phase := range []string{"enter", "exit"} {
				runtime.Probes = append(runtime.Probes, &bpfutil.HookSpec{ID: bpfutil.HookID{Program: "tracepoint__sys_" + phase + "_" + name}})
			}
		}
		if goruntime.GOARCH == "386" {
			runtime.Probes = append(runtime.Probes, &bpfutil.HookSpec{ID: bpfutil.HookID{Program: "tracepoint__sys_enter_socketcall"}})
			for _, operation := range []string{"read", "write", "readv", "writev"} {
				runtime.Probes = append(runtime.Probes, &bpfutil.HookSpec{ID: bpfutil.HookID{Program: "tracepoint__socketcall_" + operation}})
			}
		}
		runtime.Probes = append(runtime.Probes, &bpfutil.HookSpec{ID: bpfutil.HookID{Program: "tracepoint__sched_process_exit", UID: "sched_process_exit_apiflow"}})
		for _, name := range []string{"kprobe__tcp_v4_connect", "kretprobe__tcp_v4_connect", "kprobe__tcp_v6_connect", "kretprobe__tcp_v6_connect", "kretprobe__inet_csk_accept", "kprobe__tcp_finish_connect", "kprobe__sk_destruct", "kprobe__tcp_sendmsg_locked", "kretprobe__tcp_sendmsg_locked", "kprobe__tcp_recvmsg", "kretprobe__tcp_recvmsg", "kprobe__tcp_cleanup_rbuf", "kprobe__tcp_sendpage", "kretprobe__tcp_sendpage", "kprobe__tcp_sendpage_locked", "kretprobe__tcp_sendpage_locked", "kprobe__tcp_read_sock", "kretprobe__tcp_read_sock", "kprobe__tcp_splice_read", "kretprobe__tcp_splice_read", "kprobe__do_tcp_sendpages", "kretprobe__do_tcp_sendpages"} {
			hook := &bpfutil.HookSpec{ID: bpfutil.HookID{Program: name}, TraceFSPrefix: bpfutil.TraceFSOwnerPrefix("api")}
			if strings.HasPrefix(name, "kretprobe__") {
				caps := bpfutil.DetectKprobeCapability()
				if caps.TraceFSKprobeEvents != "" || caps.DebugFSKprobeEvents != "" {
					hook.KProbeMaxActive = 4096
				}
			}
			runtime.Probes = append(runtime.Probes, hook)
		}
		runtime.Probes = filterUnavailableAPIFlowKernelProbes(runtime.Probes)
		runtime.Probes = filterUnavailableAPIFlowTracepoints(runtime.Probes)
		for _, required := range []string{"kprobe__tcp_v4_connect", "kretprobe__tcp_v4_connect", "kprobe__tcp_v6_connect", "kretprobe__tcp_v6_connect", "kretprobe__inet_csk_accept", "kprobe__tcp_finish_connect", "kprobe__sk_destruct", "kprobe__tcp_sendmsg_locked", "kretprobe__tcp_sendmsg_locked", "kprobe__tcp_recvmsg", "kretprobe__tcp_recvmsg", "kprobe__tcp_cleanup_rbuf", "kprobe__tcp_splice_read", "kretprobe__tcp_splice_read", "kprobe__tcp_close", "tracepoint__sys_enter_read", "tracepoint__sys_exit_read", "tracepoint__sys_enter_write", "tracepoint__sys_exit_write"} {
			if !hasAPIFlowProgram(runtime.Probes, required) {
				return fmt.Errorf("required apiflow hook %s unavailable", required)
			}
		}

		buf, err := binLoader()
		if err != nil {
			return fmt.Errorf("%s: %w", binName, err)
		}
		return runtime.LoadFromReader(bytes.NewReader(buf), loadSpec)
	}

	if err := loadRuntime(useLegacyConsts); err != nil {
		if useLegacyConsts {
			return nil, nil, err
		}
		log.Warnf("load modern apiflow object failed, fallback to legacy minimal object: %v", err)
		if err := loadRuntime(true); err != nil {
			return nil, nil, err
		}
	}

	var r *procwatch.LibraryTracker
	if enableTLS {
		opensslRules := []procwatch.HookRule{
			{
				Re:     RegexpLibSSL,
				Attach: procwatch.NewLibraryAttachFunc(runtime, libSSLRequired, libSSLOptional),
				Detach: procwatch.NewDetachFunc(runtime, libSSLSection),
			},
			{
				Re:     RegexpLibCrypto,
				Attach: procwatch.NewLibraryAttachFunc(runtime, libcryptoSection, nil),
				Detach: procwatch.NewDetachFunc(runtime, libcryptoSection),
			},
		}

		var err error
		r, err = procwatch.NewLibraryTracker(opensslRules)
		if err != nil {
			_ = runtime.Shutdown()
			return nil, nil, err
		}
	}

	return runtime, r, nil
}

type APIFlowTracer struct {
	ctx    context.Context
	done   chan struct{}
	tracer *Tracer
	cfg    *apiTracerConfig
	cancel context.CancelFunc
}

type APITracerOpt func(*apiTracerConfig)

type apiTracerConfig struct {
	tags        map[string]string
	conv2dd     bool
	enableTrace bool
	catalog     *procwatch.Catalog
	protos      map[protodec.L7Protocol]struct{}
	traceProtos map[protodec.L7Protocol]struct{}
	k8sNetInfo  *cli.K8sInfo
	selfPid     int
}

func WithSelfPid(pid int) APITracerOpt {
	return func(cfg *apiTracerConfig) {
		cfg.selfPid = pid
	}
}

func WithTags(tags map[string]string) APITracerOpt {
	return func(cfg *apiTracerConfig) {
		cfg.tags = tags
	}
}

func WithConv2dd(conv2dd bool) APITracerOpt {
	return func(cfg *apiTracerConfig) {
		cfg.conv2dd = conv2dd
	}
}

func WithEnableTrace(enableTrace bool) APITracerOpt {
	return func(cfg *apiTracerConfig) {
		cfg.enableTrace = enableTrace
	}
}

func WithCatalog(catalog *procwatch.Catalog) APITracerOpt {
	return func(cfg *apiTracerConfig) {
		cfg.catalog = catalog
	}
}

func WithProtos(protos map[protodec.L7Protocol]struct{}) APITracerOpt {
	return func(cfg *apiTracerConfig) {
		cfg.protos = protos
	}
}

// WithTraceProtos separates Span selection from protocol aggregation.
func WithTraceProtos(protos map[protodec.L7Protocol]struct{}) APITracerOpt {
	return func(cfg *apiTracerConfig) { cfg.traceProtos = protos }
}

func WithK8sNetInfo(k8sNetInfo *cli.K8sInfo) APITracerOpt {
	return func(cfg *apiTracerConfig) {
		cfg.k8sNetInfo = k8sNetInfo
	}
}

func NewAPIFlowTracer(ctx context.Context, opts ...APITracerOpt) *APIFlowTracer {
	if ctx == nil {
		ctx = context.Background()
	}

	var cfg apiTracerConfig
	for _, fn := range opts {
		if fn != nil {
			fn(&cfg)
		}
	}

	tracerCtx, cancel := context.WithCancel(ctx)
	return &APIFlowTracer{
		ctx:    tracerCtx,
		cfg:    &cfg,
		cancel: cancel,
	}
}

const bpfMapProtocolFilter = "mp_protocol_filter"

func (tracer *APIFlowTracer) Run(ctx context.Context, patches []bpfutil.ConstantPatch,
	bmaps map[string]*ebpf.Map, enableTLS bool, interval time.Duration,
) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if tracer == nil || tracer.cfg == nil {
		return fmt.Errorf("api flow tracer is not initialized")
	}
	if err := tracer.ctx.Err(); err != nil {
		return err
	}
	if tracer.tracer != nil {
		return fmt.Errorf("api flow tracer has already run")
	}

	// Perf shutdown still delivers events after the caller cancels. Decoders
	// must outlive the producers, then flush once.
	decoderCtx, stopDecoder := context.WithCancel(context.Background())
	tracer.tracer = newTracer(decoderCtx, tracer.cfg)
	started := false
	defer func() {
		if !started {
			stopDecoder()
			tracer.tracer.connWatcher.finish()
			tracer.stop()
		}
	}()

	runtime, r, err := NewHTTPFlowRuntime(patches, bmaps,
		tracer.tracer.PerfEventHandle, enableTLS, tracer.tracer.markLoss)
	if err != nil {
		tracer.stop()
		return err
	}

	// Install before attaching producers. Atomic publication also covers the
	// already running expiry worker. A map read error never declares it dead.
	socketMap, err := runtime.LookupMap(mapAPIFlowSKInfo)
	if err != nil {
		_ = runtime.Shutdown()
		return fmt.Errorf("L7 socket lifetime map: %w", err)
	}
	tracer.tracer.connWatcher.trace.socketLifetimes.Store(newSocketLifetimeReader(socketMap))

	if err := runtime.StartRuntime(); err != nil {
		log.Error(err)
		_ = runtime.Shutdown()
		tracer.stop()
		return err
	}

	tracer.done = make(chan struct{})
	aggregateDone := make(chan struct{})
	go func() { defer close(aggregateDone); tracer.tracer.Start(decoderCtx, interval) }()
	go observeAPIFlowFailures(ctx, runtime, tracer.tracer)

	log.Info("api tracer starting ...")

	var fn func(protocolFilterKey)
	if mp, err := runtime.LookupMap(bpfMapProtocolFilter); err == nil {
		fn = func(key protocolFilterKey) {
			if err := mp.Update(&key.Socket, &key.Identity, ebpf.UpdateExist); err != nil {
				log.Debug(err)
			}
		}
	} else {
		fn = func(protocolFilterKey) {}
	}

	tracer.tracer.protocolFilter.setFn(fn)

	libraryCancel := func() {}
	if r != nil {
		libraryCtx, cancel := context.WithCancel(tracer.ctx)
		libraryCancel = cancel
		r.Run(libraryCtx, 5*time.Second)
	}

	go func() {
		defer close(tracer.done)
		<-tracer.ctx.Done()
		libraryCancel()
		r.Wait()
		if err := runtime.Shutdown(); err != nil {
			log.Warn(err)
		}
		stopDecoder()
		<-aggregateDone
		tracer.tracer.connWatcher.finish()
		tracer.tracer.flushAggregates()
	}()

	started = true
	return nil
}

func (tracer *APIFlowTracer) stop() {
	if tracer == nil || tracer.cancel == nil {
		return
	}
	tracer.cancel()
}

func feed(name string, cat point.Category, data []*point.Point) error {
	if len(data) == 0 {
		return nil
	}
	if err := exporter.FeedPoint(name, cat, data); err != nil {
		return err
	}
	return nil
}

func feedEBPFSpan(name string, cat point.Category, data []*point.Point) error {
	if len(data) == 0 {
		return nil
	}
	if err := exporter.FeedEBPFSpan(name, cat, data); err != nil {
		return err
	}
	return nil
}

func hasAPIFlowProgram(probes []*bpfutil.HookSpec, program string) bool {
	for _, probe := range probes {
		if probe != nil && probe.ID.Program == program {
			return true
		}
	}
	return false
}

func (tracer *APIFlowTracer) Close() {
	if tracer == nil {
		return
	}
	tracer.stop()
	if tracer.done != nil {
		<-tracer.done
	}
}
