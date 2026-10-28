//go:build linux
// +build linux

// Package conntrack associates socket tuples with observed NAT lifecycles.
package conntrack

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"os"
	"runtime"
	"strconv"
	"strings"

	"github.com/GuanceCloud/cliutils/logger"
	"github.com/cilium/ebpf"
	bpfutil "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
	dkebpf "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/c"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
	"golang.org/x/sys/unix"
)

const (
	componentID                = "conntrack"
	conntrackTupleMapName      = "bpfmap_conntrack_tuple"
	conntrackUpdateFailMapName = "bpfmap_conntrack_update_fail"

	conntrackTupleMapMaxEntriesEnv     = "DK_EBPF_CONNTRACK_TUPLE_MAP_MAX_ENTRIES"
	defaultConntrackTupleMapMaxEntries = 65535
	minConntrackTupleMapMaxEntries     = 1024
	maxConntrackTupleMapMaxEntries     = 1048576
)

var conntrackInsertSymbols = []string{
	"nf_conntrack_hash_check_insert",
	"__nf_conntrack_hash_insert",
}

var log = logger.DefaultSLogger(componentID)

var conntrackConfirmSymbols = []string{
	"__nf_conntrack_confirm",
}

var conntrackDeleteSymbols = []string{
	"nf_ct_delete",
}

type HookSelection struct {
	InsertSymbol  string
	InsertSymbols []string
	DeleteSymbol  string
}

type originTupleKey struct {
	SrcIP    [4]uint32
	DstIP    [4]uint32
	SrcPort  uint16
	DstPort  uint16
	NetNS    uint32
	Family   uint16
	Protocol uint8
	Pad      uint8
}

func uint64ToInt(v uint64) int {
	if v > uint64(math.MaxInt) {
		return math.MaxInt
	}
	return int(v)
}

func conntrackTupleMapMaxEntries() uint32 {
	raw := strings.TrimSpace(os.Getenv(conntrackTupleMapMaxEntriesEnv))
	if raw == "" {
		return defaultConntrackTupleMapMaxEntries
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		log.Warnf("invalid %s=%q, use default %d",
			conntrackTupleMapMaxEntriesEnv, raw, defaultConntrackTupleMapMaxEntries)
		return defaultConntrackTupleMapMaxEntries
	}
	if n < minConntrackTupleMapMaxEntries {
		return minConntrackTupleMapMaxEntries
	}
	if n > maxConntrackTupleMapMaxEntries {
		return maxConntrackTupleMapMaxEntries
	}
	return uint32(n)
}

func makeOriginTupleKey(saddr, daddr [4]uint32, sport, dport, netns, meta uint32) (originTupleKey, bool) {
	family, protocol := uint16(unix.AF_INET), uint8(unix.IPPROTO_TCP)
	switch meta & 0xff {
	case 0:
	case 1:
		family = unix.AF_INET6
	default:
		return originTupleKey{}, false
	}
	switch meta & 0xff00 {
	case 0:
	case 0x0100:
		protocol = unix.IPPROTO_UDP
	default:
		return originTupleKey{}, false
	}
	return originTupleKey{
		SrcIP:   saddr,
		DstIP:   daddr,
		SrcPort: uint16(sport),
		DstPort: uint16(dport),
		NetNS:   netns, Family: family, Protocol: protocol,
	}, true
}

func formatTupleIP(addr [4]uint32) string {
	if addr[0] == 0 && addr[1] == 0 && addr[2] == 0 {
		return formatIPv4(addr[3])
	}
	parts := make([]string, 0, len(addr))
	for _, v := range addr {
		parts = append(parts, strconv.FormatUint(uint64(v), 16))
	}
	return strings.Join(parts, ":")
}

func formatIPv4(v uint32) string {
	return fmt.Sprintf("%d.%d.%d.%d",
		byte(v),
		byte(v>>8),
		byte(v>>16),
		byte(v>>24),
	)
}

func conntrackKprobeInterfaceAvailableAt(paths []string) bool {
	for _, path := range paths {
		if _, err := os.Stat(path); err == nil {
			return true
		}
	}
	return false
}

func conntrackKprobeInterfaceAvailable() bool {
	return conntrackKprobeInterfaceAvailableAt([]string{
		"/sys/bus/event_source/devices/kprobe/type",
		"/sys/kernel/debug/tracing/kprobe_events",
		"/sys/kernel/tracing/kprobe_events",
	})
}

func kernelSymbolsAvailable(symbolsText string, names []string) bool {
	return firstAvailableKernelSymbol(symbolsText, names) != ""
}

func firstAvailableKernelSymbol(symbolsText string, names []string) string {
	symbols := availableKernelSymbolsOrdered(symbolsText, names)
	if len(symbols) == 0 {
		return ""
	}
	return symbols[0]
}

func availableKernelSymbolsOrdered(symbolsText string, names []string) []string {
	want := make(map[string]struct{}, len(names))
	for _, name := range names {
		want[name] = struct{}{}
	}
	found := make(map[string]struct{}, len(names))

	for _, line := range strings.Split(symbolsText, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		if _, ok := want[fields[2]]; ok {
			found[fields[2]] = struct{}{}
		}
	}

	ordered := make([]string, 0, len(names))
	for _, name := range names {
		if _, ok := found[name]; ok {
			ordered = append(ordered, name)
		}
	}
	return ordered
}

func resolveInsertSymbols(symbolsText string, kernelVersion uint64) []string {
	insertNames := conntrackInsertSymbols
	if kernelSymbolsAvailable(symbolsText, conntrackConfirmSymbols) {
		insertNames = append(append([]string{}, conntrackConfirmSymbols...), insertNames...)
	}

	return availableKernelSymbolsOrdered(symbolsText, insertNames)
}

func resolveHookSelectionWithKernelVersion(symbolsText string, kernelVersion uint64) HookSelection {
	insertSymbols := resolveInsertSymbols(symbolsText, kernelVersion)
	insertSymbol := ""
	if len(insertSymbols) > 0 {
		insertSymbol = insertSymbols[0]
	}
	recordConntrackKernelFunctions(insertSymbols, firstAvailableKernelSymbol(symbolsText, conntrackDeleteSymbols))

	return HookSelection{
		InsertSymbol:  insertSymbol,
		InsertSymbols: insertSymbols,
		DeleteSymbol:  firstAvailableKernelSymbol(symbolsText, conntrackDeleteSymbols),
	}
}

func recordConntrackKernelFunctions(insertSymbols []string, deleteSymbol string) {
	found := make(map[string]struct{}, len(insertSymbols)+1)
	for _, symbol := range insertSymbols {
		found[symbol] = struct{}{}
	}
	if deleteSymbol != "" {
		found[deleteSymbol] = struct{}{}
	}

	candidates := append(append(append([]string{}, conntrackConfirmSymbols...), conntrackInsertSymbols...), conntrackDeleteSymbols...)
	for _, symbol := range candidates {
		status := "missing"
		reason := "kernel symbol not found"
		if _, ok := found[symbol]; ok {
			status = "available"
			reason = ""
		}
		exporter.RecordKernelFunctionStatus("conntrack", conntrackProgramName(symbol), symbol, status, reason)
	}
}

func resolveHookSelection(symbolsText string) HookSelection {
	kernelVersion, err := bpfutil.CurrentKernelVersion()
	if err != nil {
		kernelVersion = 0
	}

	return resolveHookSelectionWithKernelVersion(symbolsText, kernelVersion)
}

func ResolveConntrackHookSelection() (HookSelection, error) {
	if !conntrackKprobeInterfaceAvailable() {
		return HookSelection{}, nil
	}

	// Share the kernel symbol inventory with the other plugins instead of
	// reading and splitting all of kallsyms again for four conntrack functions.
	var symbols strings.Builder
	for _, name := range append(append(append([]string{}, conntrackConfirmSymbols...), conntrackInsertSymbols...), conntrackDeleteSymbols...) {
		available, err := bpfutil.HasKernelSymbol(name)
		if err != nil {
			exporter.RecordKernelFunctionStatus("conntrack", conntrackProgramName(name), name, "detect_error", err.Error())
			return HookSelection{}, fmt.Errorf("read /proc/kallsyms: %w", err)
		}
		if available {
			fmt.Fprintf(&symbols, "0 T %s\n", name)
		}
	}
	return nativeConntrackHooks(resolveHookSelection(symbols.String()), runtime.GOARCH), nil
}

const (
	conntrackConfirmSymbol         = "__nf_conntrack_confirm"
	conntrackHashCheckInsertSymbol = "nf_conntrack_hash_check_insert"
	conntrackHashInsertSymbol      = "__nf_conntrack_hash_insert"
)

func insertProgramName(symbol string) string {
	switch symbol {
	case conntrackConfirmSymbol:
		return "kprobe___nf_conntrack_confirm"
	case conntrackHashCheckInsertSymbol:
		return "kprobe__nf_conntrack_hash_check_insert"
	case conntrackHashInsertSymbol:
		return "kprobe___nf_conntrack_hash_insert"
	default:
		return ""
	}
}

func conntrackProgramName(symbol string) string {
	if program := insertProgramName(symbol); program != "" {
		return program
	}
	switch symbol {
	case "nf_ct_delete":
		return "kprobe__nf_ct_delete"
	default:
		return ""
	}
}

func ConntrackInsertProgramNames(symbols []string) []string {
	programs := make([]string, 0, len(symbols))
	seen := make(map[string]struct{}, len(symbols))

	for _, symbol := range symbols {
		program := insertProgramName(symbol)
		if program == "" {
			continue
		}
		if _, ok := seen[program]; ok {
			continue
		}
		seen[program] = struct{}{}
		programs = append(programs, program)
	}

	return programs
}

func ConntrackHooksAvailable() (bool, string, error) {
	if !conntrackKprobeInterfaceAvailable() {
		return false, "kprobe interface unavailable", nil
	}

	symbols, err := ResolveConntrackHookSelection()
	if err != nil {
		return false, "", err
	}
	if symbols.InsertSymbol == "" {
		return false, "conntrack insert kernel symbols unavailable", nil
	}
	return true, "", nil
}

func localOutputProbes(available func(string) (bool, error)) []*bpfutil.HookSpec {
	var probes []*bpfutil.HookSpec
	for _, hook := range []struct{ symbol, program string }{
		{"__ip_local_out", "kprobe___ip_local_out"},
		{"__ip6_local_out", "kprobe___ip6_local_out"},
		{"ip6_xmit", "kprobe__ip6_xmit"},
	} {
		if ok, err := available(hook.symbol); err == nil && ok {
			probes = append(probes, &bpfutil.HookSpec{ID: bpfutil.HookID{Program: hook.program}})
		}
	}
	return probes
}

func NewConntrackRuntime(patches []bpfutil.ConstantPatch, shared ...map[string]*ebpf.Map) (*bpfutil.Runtime, error) {
	natHook := "nf_nat_packet"
	if available, err := bpfutil.HasKernelSymbol("nf_nat_manip_pkt"); err == nil && available {
		natHook = "nf_nat_manip_pkt"
	}
	for _, symbol := range []string{natHook, "nf_ct_delete"} {
		if available, err := bpfutil.HasKernelSymbol(symbol); err != nil || !available {
			return nil, fmt.Errorf("NAT lifecycle hook %s unavailable: %v", symbol, err)
		}
	}
	useLegacyConsts, _, err := bpfutil.UseLegacyConstObjects()
	if err != nil {
		return nil, err
	}
	probes := []*bpfutil.HookSpec{
		{ID: bpfutil.HookID{Program: "kprobe__" + natHook}},
		{ID: bpfutil.HookID{Program: "kprobe__nf_ct_delete"}},
	}
	probes = append(probes, localOutputProbes(bpfutil.HasKernelSymbol)...)
	if available, err := bpfutil.HasKernelSymbol("nf_conntrack_free"); err == nil && available {
		probes = append(probes, &bpfutil.HookSpec{ID: bpfutil.HookID{Program: "kprobe__nf_conntrack_free"}})
	}
	if available, err := bpfutil.HasKernelSymbol("__kfree_skb"); err == nil && available {
		probes = append(probes, &bpfutil.HookSpec{ID: bpfutil.HookID{Program: "kprobe___kfree_skb"}})
	}
	disabled := []string{}
	if rxPatches, err := receiveTracepointPatches(); err == nil {
		patches = append(append([]bpfutil.ConstantPatch{}, patches...), rxPatches...)
		probes = append(probes, &bpfutil.HookSpec{ID: bpfutil.HookID{Program: "tracepoint__netif_receive_skb"}})
	} else {
		disabled = append(disabled, "tracepoint__netif_receive_skb")
		log.Warnf("NAT ingress evidence unavailable: %v", err)
	}
	runtime := &bpfutil.Runtime{
		Probes: probes,
	}
	loadSpec := bpfutil.LoadSpec{
		RLimit: &unix.Rlimit{
			Cur: math.MaxUint64,
			Max: math.MaxUint64,
		},
		Constants:        patches,
		DisabledPrograms: disabled,
		LegacyConstants:  useLegacyConsts,
		MapMaxEntries: map[string]uint32{
			conntrackTupleMapName: conntrackTupleMapMaxEntries(),
			ownerMapName:          conntrackTupleMapMaxEntries(),
			revisionMapName:       conntrackTupleMapMaxEntries(),
			"bpfmap_sockets":      1,
			"bpfmap_flows":        1,
		},
	}

	if len(shared) > 0 {
		loadSpec.MapReplacements = shared[0]
		for _, name := range []string{"bpfmap_sockets", "bpfmap_flows"} {
			if mp := shared[0][name]; mp != nil {
				loadSpec.MapMaxEntries[name] = mp.MaxEntries()
			}
		}
	}

	bufLoader := dkebpf.ConntrackBin
	binName := "conntrack.o"
	if useLegacyConsts {
		bufLoader = dkebpf.ConntrackLegacyBin
		binName = "conntrack_legacy.o"
	}

	loadRuntime := func(name string, loader func() ([]byte, error), legacyConstants bool) error {
		loadSpec.LegacyConstants = legacyConstants
		buf, err := loader()
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if err := runtime.LoadFromReader((bytes.NewReader(buf)), loadSpec); err != nil {
			return fmt.Errorf("init conntrack tracer: %w", err)
		}
		return nil
	}
	if err := loadRuntime(binName, bufLoader, useLegacyConsts); err != nil {
		if useLegacyConsts {
			return nil, err
		}
		log.Warnf("load modern conntrack object failed, fallback to legacy object without LRU hash maps: %v", err)
		if err := loadRuntime("conntrack_legacy.o", dkebpf.ConntrackLegacyBin, true); err != nil {
			return nil, err
		}
	}
	if peers, err := runtime.LookupMap("bpfmap_conntrack_peers"); err == nil {
		if err := refreshPeers(context.Background(), peers); err != nil {
			log.Debugf("initial NAT topology: %v", err)
		}
	}
	return runtime, nil
}

func nativeConntrackHooks(hooks HookSelection, arch string) HookSelection {
	if arch != "386" {
		return hooks
	}
	native := make([]string, 0, len(hooks.InsertSymbols))
	for _, symbol := range hooks.InsertSymbols {
		if symbol != conntrackConfirmSymbol {
			native = append(native, symbol)
		}
	}
	hooks.InsertSymbols = native
	hooks.InsertSymbol = ""
	if len(native) > 0 {
		hooks.InsertSymbol = native[0]
	}
	return hooks
}

// AttachIPVSEvidence adds the complete packet/publication scope as one optional
// group. Partial attachment is removed so ordinary netfilter NAT stays usable.
func AttachIPVSEvidence(rt *bpfutil.Runtime) bool {
	hooks := []bpfutil.HookSpec{
		{ID: bpfutil.HookID{Program: "kprobe__ip_vs_update_conntrack"}, KernelSymbol: "ip_vs_update_conntrack"},
		{ID: bpfutil.HookID{Program: "kretprobe__ip_vs_update_conntrack"}, KernelSymbol: "ip_vs_update_conntrack"},
		{ID: bpfutil.HookID{Program: "kprobe__nf_conntrack_alter_reply"}, KernelSymbol: "nf_conntrack_alter_reply"},
		{ID: bpfutil.HookID{Program: "kprobe__ipvs_nfct_layout"}, KernelSymbol: "nf_conntrack_alter_reply"},
	}
	for _, symbol := range []string{"ip_vs_update_conntrack", "nf_conntrack_alter_reply"} {
		if ok, err := bpfutil.HasKernelSymbol(symbol); err != nil || !ok {
			return false
		}
	}
	attached := []bpfutil.HookID{}
	for _, hook := range hooks {
		if err := rt.AttachHook(hook); err != nil {
			for _, id := range attached {
				if closeErr := rt.DetachHookSpec(id); closeErr != nil {
					log.Warnf("remove partial IPVS hook: %v", closeErr)
				}
			}
			log.Warnf("IPVS conntrack evidence unavailable: %v", err)
			return false
		}
		attached = append(attached, hook.ID)
	}
	log.Info("IPVS packet/reply publication evidence enabled")
	return true
}
