//go:build linux

package netflow

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/networkdiag"

	"github.com/cilium/ebpf"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
)

type FailedConnect struct {
	Start       uint64 `json:"start_monotonic_ns"`
	End         uint64 `json:"end_monotonic_ns"`
	PID         uint32 `json:"pid"`
	NetNS       uint32 `json:"netns"`
	Destination string `json:"destination"`
	Port        uint32 `json:"port"`
	Errno       int32  `json:"errno"`
	Error       string `json:"error"`
}
type NetworkEvidence struct {
	NamespaceCountersUpdatedAt time.Time                    `json:"namespace_counters_updated_at"`
	Observations               map[string]uint64            `json:"observations"`
	ConnectFailures            []FailedConnect              `json:"connect_failures"`
	NamespaceCounters          map[string]map[string]uint64 `json:"namespace_counters"`
	Hooks                      map[string]bool              `json:"hooks"`
	NamespacesExpected         int                          `json:"namespaces_expected"`
	NamespacesSampled          int                          `json:"namespaces_sampled"`
	InterfaceNamespacesSampled int                          `json:"interface_namespaces_sampled"`
	InterfacesExpected         int                          `json:"interfaces_expected"`
	InterfacesSampled          int                          `json:"interfaces_sampled"`
	CounterReadBytes           int64                        `json:"counter_read_bytes"`
	CounterReadFiles           int                          `json:"counter_read_files"`
	CounterReadErrors          int                          `json:"counter_read_errors"`
	CounterReadBudgetExceeded  int                          `json:"counter_read_budget_exceeded"`
	UDP6CountersAvailable      bool                         `json:"udp6_counters_available"`
}

func (tracer *NetFlowTracer) observeNetworkEvidence(state coreState) {
	runtime := tracer.runtime
	if runtime == nil {
		return
	}
	result := NetworkEvidence{Observations: map[string]uint64{}, NamespaceCounters: map[string]map[string]uint64{}, Hooks: map[string]bool{}}
	for _, spec := range runtime.Probes {
		if spec != nil && (strings.Contains(spec.ID.Program, "conn_request") || strings.Contains(spec.ID.Program, "syn_recv_sock") || strings.Contains(spec.ID.Program, "_connect") || strings.Contains(spec.ID.Program, "append_data")) {
			result.Hooks[spec.ID.Program] = true
		}
	}
	names := []string{"udp_errqueue_reads", "udp_unbound_io_errors", "listener_syn_requests", "listener_child_failures", "early_connect_failures"}
	for _, class := range errorClasses {
		names = append(names, "udp_errors_"+class)
	}
	if mp, err := runtime.LookupMap("bpfmap_net_observations"); err == nil {
		for i, name := range names {
			key := uint32(i)
			var n uint64
			if mp.Lookup(&key, &n) == nil {
				result.Observations[name] = n
			}
		}
	}
	diagnosticCache.RLock()
	result.ConnectFailures = append(result.ConnectFailures, diagnosticCache.State.Evidence.ConnectFailures...)
	result.NamespaceCounters = diagnosticCache.State.Evidence.NamespaceCounters
	result.NamespaceCountersUpdatedAt = diagnosticCache.State.Evidence.NamespaceCountersUpdatedAt
	result.NamespacesExpected = diagnosticCache.State.Evidence.NamespacesExpected
	result.NamespacesSampled = diagnosticCache.State.Evidence.NamespacesSampled
	result.UDP6CountersAvailable = diagnosticCache.State.Evidence.UDP6CountersAvailable
	result.InterfaceNamespacesSampled = diagnosticCache.State.Evidence.InterfaceNamespacesSampled
	result.InterfacesExpected = diagnosticCache.State.Evidence.InterfacesExpected
	result.InterfacesSampled = diagnosticCache.State.Evidence.InterfacesSampled
	result.CounterReadBytes = diagnosticCache.State.Evidence.CounterReadBytes
	result.CounterReadFiles = diagnosticCache.State.Evidence.CounterReadFiles
	result.CounterReadErrors = diagnosticCache.State.Evidence.CounterReadErrors
	result.CounterReadBudgetExceeded = diagnosticCache.State.Evidence.CounterReadBudgetExceeded
	diagnosticCache.RUnlock()
	for _, name := range []string{"bpfmap_connect_failures", "bpfmap_udp_errors"} {
		mp, err := runtime.LookupMap(name)
		if err != nil {
			continue
		}
		var key uint64
		var value failedConnectC
		iter := mp.Iterate()
		events := make(map[uint64]failedConnectC)
		for iter.Next(&key, unsafe.Pointer(&value)) {
			events[key] = value
			if len(events) >= int(mp.MaxEntries()) {
				break
			}
		}
		// Immutable events are delivered only after successful removal. A failed
		// delete leaves the event available for retry without duplicate reporting.
		for key, value := range events {
			if err := mp.Delete(&key); err != nil {
				if err != ebpf.ErrKeyNotExist {
					exporter.IncBPFMapObserveError(componentID, name, "delete")
				}
				continue
			}
			if name == "bpfmap_connect_failures" {
				info := ReadConnInfo(&value.Conn, [4]uint32{}, 0)
				result.ConnectFailures = append(result.ConnectFailures, FailedConnect{value.Start, value.End, info.Pid, info.Netns, U32BEToIP(info.Daddr, !ConnAddrIsIPv4(info.Meta)).String(), info.Dport, value.Errno, syscall.Errno(-value.Errno).Error()})
			}
			tracer.observeSocketFailure(value, name == "bpfmap_udp_errors")
		}
		if iter.Err() != nil {
			exporter.IncBPFMapObserveError(componentID, name, "iterate")
		}
	}
	if len(result.ConnectFailures) > 1024 {
		result.ConnectFailures = append([]FailedConnect(nil), result.ConnectFailures[len(result.ConnectFailures)-1024:]...)
	}
	if result.NamespaceCountersUpdatedAt.IsZero() || time.Since(result.NamespaceCountersUpdatedAt) >= 10*time.Second {
		tracer.sampleNamespaceCounters(state, &result)
	}
	diagnosticCache.Lock()
	diagnosticCache.State.Evidence = result
	diagnosticCache.Unlock()
	tracer.observeListenerEvidence()
	tracer.reportNetworkHealth(state, result)
}

func (tracer *NetFlowTracer) observeSocketFailure(value failedConnectC, udp bool) {
	if tracer.diagnostics == nil {
		return
	}
	info := ReadConnInfo(&value.Conn, [4]uint32{}, 0)
	if !udp && !includeConnectFailure(info, value.Birth) {
		return
	}
	if tracer.catalog != nil {
		if p, ok := tracer.catalog.LookupBorn(int(info.Pid), value.Start); ok {
			info.ProcessName = p.Name()
			info.ServiceName = p.ServiceName()
		}
	}
	mono, now := monotonicNS(), time.Now()
	entity := networkdiag.Entity{Scope: "connection", NetNS: strconv.FormatUint(uint64(info.Netns), 10), PID: info.Pid, Process: info.ProcessName, Service: info.ServiceName, Protocol: "tcp", Role: "client", RoleSource: "connect", RemoteIP: U32BEToIP(info.Daddr, !ConnAddrIsIPv4(info.Meta)).String(), ServicePort: info.Dport}
	sample := networkdiag.Sample{AtNS: now.UnixNano() + int64(value.End) - int64(mono), Stage: "connect", LastActor: value.Actor, Errno: value.Errno, Final: true, Detail: "connect failed before a complete local flow tuple was available"}
	sum := sha256.Sum256([]byte(strconv.FormatUint(value.Start, 10) + "/" + strconv.FormatUint(value.Socket, 10)))
	sample.ID = hex.EncodeToString(sum[:12])
	typ := "connect_" + errnoClass(value.Errno)
	if udp {
		entity.Scope, entity.Protocol, entity.Role, entity.RoleSource = "socket", "udp", "unknown", "unknown"
		entity.RemoteIP, entity.ServicePort = "", 0
		sample.Stage = "send"
		if value.Pad != 0 {
			sample.Stage = "receive"
		}
		sample.Detail = "UDP I/O error; original datagram destination unavailable, peer attribution omitted"
		typ = "io_" + ioErrorClass(value.Errno)
	} else {
		_, sample.Local, sample.Remote, _ = diagnosticEndpoints(info)
	}
	tracer.diagnostics.Observe(networkdiag.Observation{Entity: entity, Type: typ, Level: "warn", Count: 1, Sample: sample, Partial: udp})
}

func (tracer *NetFlowTracer) sampleNamespaceCounters(state coreState, result *NetworkEvidence) {
	root := os.Getenv("HOST_PROC")
	if root == "" {
		root = "/proc"
	}
	candidates := map[uint32][]int{}
	for _, flow := range state.Flows {
		ns, pid := flow.Info.Netns, int(flow.Info.Pid)
		if pid > 0 && len(candidates[ns]) < 4 && !containsPID(candidates[ns], pid) {
			candidates[ns] = append(candidates[ns], pid)
		}
	}
	if link, err := os.Readlink(filepath.Join(root, "self/ns/net")); err == nil {
		if n, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimPrefix(link, "net:["), "]"), 10, 32); err == nil {
			candidates[uint32(n)] = append([]int{0}, candidates[uint32(n)]...)
		}
	}
	namespaces := make([]uint32, 0, len(candidates))
	for ns := range candidates {
		namespaces = append(namespaces, ns)
	}
	sort.Slice(namespaces, func(i, j int) bool { return namespaces[i] < namespaces[j] })
	result.NamespaceCounters = map[string]map[string]uint64{}
	result.NamespaceCountersUpdatedAt = time.Now()
	result.NamespacesExpected = len(namespaces)
	result.NamespacesSampled = 0
	result.UDP6CountersAvailable = false
	result.InterfaceNamespacesSampled, result.InterfacesExpected, result.InterfacesSampled = 0, 0, 0
	result.CounterReadBytes, result.CounterReadFiles, result.CounterReadErrors, result.CounterReadBudgetExceeded = 0, 0, 0, 0
	readCounters := func(path string, limit int64) ([]byte, error) {
		remaining := int64(8<<20) - result.CounterReadBytes
		if remaining <= 1 {
			result.CounterReadBudgetExceeded++
			return nil, bpfutil.ErrFileReadBudget
		}
		result.CounterReadFiles++
		raw, err := bpfutil.ReadFileLimit(path, min(limit, remaining-1))
		result.CounterReadBytes += int64(len(raw))
		if err != nil {
			result.CounterReadErrors++
			if errors.Is(err, bpfutil.ErrFileReadBudget) {
				result.CounterReadBudgetExceeded++
			}
		}
		return raw, err
	}
	if len(namespaces) == 0 {
		return
	}
	for i := 0; i < min(128, len(namespaces)); i++ {
		ns := namespaces[(tracer.namespaceCursor+i)%len(namespaces)]
		for _, pid := range candidates[ns] {
			process := strconv.Itoa(pid)
			if pid == 0 {
				process = "self"
			}
			dir := filepath.Join(root, process)
			link, err := os.Readlink(filepath.Join(dir, "ns/net"))
			if err != nil {
				continue
			}
			n, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimPrefix(link, "net:["), "]"), 10, 32)
			if err != nil || uint32(n) != ns {
				continue
			}
			counts := map[string]uint64{}
			for _, file := range []string{"netstat", "snmp", "snmp6"} {
				raw, err := readCounters(filepath.Join(dir, "net", file), 128<<10)
				if err != nil {
					continue
				}
				parsed := parseNetworkCounters(string(raw))
				if file == "snmp6" {
					parsed = parseNetworkCounters6(string(raw))
				}
				for name, value := range parsed {
					counts[name] = value
				}
			}
			if len(counts) == 0 {
				continue
			}
			dev, devErr := readCounters(filepath.Join(dir, "net/dev"), 1<<20)
			// A representative can exit or change namespace during these reads. Reject
			// the snapshot before advancing counter baselines or attributing anomalies.
			after, err := os.Readlink(filepath.Join(dir, "ns/net"))
			if err != nil || after != link {
				result.CounterReadErrors++
				continue
			}
			_, udp6Available := counts["Udp6.InErrors"]
			result.UDP6CountersAvailable = result.UDP6CountersAvailable || udp6Available
			name := strconv.FormatUint(uint64(ns), 10)
			result.NamespaceCounters[name] = counts
			result.NamespacesSampled++
			if devErr == nil {
				tracer.observeInterfaces(name, string(dev), result.NamespaceCountersUpdatedAt, result)
			}
			if tracer.diagnostics != nil {
				for counter, value := range counts {
					delta := tracer.diagnostics.Counter(name, counter, value, result.NamespaceCountersUpdatedAt)
					if typ := networkCounterType(counter); delta > 0 && typ != "" {
						tracer.diagnostics.Observe(networkdiag.Observation{Entity: networkdiag.Entity{Scope: "namespace", NetNS: name}, Type: typ, Level: "warn", Count: delta, Sample: networkdiag.Sample{AtNS: result.NamespaceCountersUpdatedAt.UnixNano(), Stage: "network_stack", Detail: counter + " increment; counters may overlap, no per-connection attribution"}})
					}
				}
			}
			break
		}
	}
	tracer.namespaceCursor = (tracer.namespaceCursor + 128) % len(namespaces)
}
func networkCounterType(name string) string {
	switch name {
	case "TcpExt.ListenOverflows":
		return "listener_overflow"
	case "TcpExt.ListenDrops", "TcpExt.TCPReqQFullDrop":
		return "listener_drop"
	case "TcpExt.TCPBacklogDrop", "TcpExt.TCPRcvQDrop":
		return "tcp_receive_drop"
	case "TcpExt.TCPAbortOnMemory":
		return "tcp_memory_abort"
	case "Udp.InErrors", "Udp6.InErrors":
		return "udp_receive_error"
	case "Udp.RcvbufErrors", "Udp6.RcvbufErrors":
		return "udp_receive_buffer"
	case "Udp.SndbufErrors", "Udp6.SndbufErrors":
		return "udp_send_buffer"
	case "Udp.NoPorts", "Udp6.NoPorts":
		return "udp_no_port"
	case "Icmp.InDestUnreachs", "Icmp.OutDestUnreachs", "Icmp6.InDestUnreachs", "Icmp6.OutDestUnreachs":
		return "icmp_unreachable"
	case "Icmp.InTimeExcds", "Icmp6.InTimeExcds":
		return "icmp_time_exceeded"
	case "Icmp6.InPktTooBigs", "Icmp6.OutPktTooBigs":
		return "icmp_packet_too_big"
	case "Ip.InDiscards", "Ip.OutDiscards", "Ip6.InDiscards", "Ip6.OutDiscards":
		return "ip_discard"
	}
	return ""
}
func parseNetworkCounters6(raw string) map[string]uint64 {
	out := map[string]uint64{}
	for _, line := range strings.Split(raw, "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		name := ""
		switch f[0] {
		case "Udp6InErrors":
			name = "Udp6.InErrors"
		case "Udp6RcvbufErrors":
			name = "Udp6.RcvbufErrors"
		case "Udp6SndbufErrors":
			name = "Udp6.SndbufErrors"
		case "Udp6NoPorts":
			name = "Udp6.NoPorts"
		case "Ip6InDiscards":
			name = "Ip6.InDiscards"
		case "Ip6OutDiscards":
			name = "Ip6.OutDiscards"
		case "Icmp6InDestUnreachs", "Icmp6OutDestUnreachs", "Icmp6InTimeExcds", "Icmp6InPktTooBigs", "Icmp6OutPktTooBigs":
			name = "Icmp6." + strings.TrimPrefix(f[0], "Icmp6")
		}
		if name != "" {
			if n, err := strconv.ParseUint(f[1], 10, 64); err == nil {
				out[name] = n
			}
		}
	}
	return out
}

func parseNetworkCounters(raw string) map[string]uint64 {
	result := map[string]uint64{}
	scanner := bufio.NewScanner(strings.NewReader(raw))
	wanted := map[string]bool{"ListenOverflows": true, "ListenDrops": true, "SyncookiesSent": true, "SyncookiesFailed": true, "TCPReqQFullDoCookies": true, "TCPReqQFullDrop": true, "TCPBacklogDrop": true, "TCPRcvQDrop": true, "TCPAbortOnMemory": true, "InErrors": true, "RcvbufErrors": true, "SndbufErrors": true, "NoPorts": true, "InDiscards": true, "OutDiscards": true, "TCPOrigDataSent": true, "TCPSynRetrans": true, "TCPRetransFail": true, "TCPSpuriousRtxHostQueues": true, "TCPAbortOnClose": true, "TCPAbortOnData": true, "TCPAbortOnTimeout": true, "RetransSegs": true, "InSegs": true, "OutSegs": true, "InDestUnreachs": true, "OutDestUnreachs": true, "InTimeExcds": true}
	for scanner.Scan() {
		header := strings.Fields(scanner.Text())
		if !scanner.Scan() {
			break
		}
		values := strings.Fields(scanner.Text())
		if len(header) != len(values) || len(header) < 2 || header[0] != values[0] {
			continue
		}
		for i, name := range header[1:] {
			if !wanted[name] {
				continue
			}
			if n, err := strconv.ParseUint(values[i+1], 10, 64); err == nil {
				result[strings.TrimSuffix(header[0], ":")+"."+name] = n
			}
		}
	}
	return result
}

func containsPID(pids []int, pid int) bool {
	for _, p := range pids {
		if p == pid {
			return true
		}
	}
	return false
}

// Early route failures have no local port and cannot use the netflow tuple filter.
// A complete tracked tuple already contributes its result through the ledger.
func includeConnectFailure(info ConnectionInfo, birth uint64) bool {
	if info.Dport == 0 || U32BEToIP(info.Daddr, !ConnAddrIsIPv4(info.Meta)).IsLoopback() || U32BEToIP(info.Saddr, !ConnAddrIsIPv4(info.Meta)).IsLoopback() {
		return false
	}
	return birth == 0 || !IPPortFilterIn(&info)
}
