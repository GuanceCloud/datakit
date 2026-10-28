//go:build linux

// Package netflow collects eBPF-network netflow metrics.
package netflow

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/cilium/ebpf"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
	dkct "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/conntrack"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netpath"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/networkdiag"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/procwatch"
)

const (
	srcNameM             = "netflow"
	transportTCP         = "tcp"
	transportUDP         = "udp"
	inputName            = "ebpf-net/netflow"
	componentID          = "netflow"
	mapNetflowUpdateFail = "bpfmap_netflow_update_fail"
)

var enableUDP bool

func SetEnableUDP(on bool) { enableUDP = on }

type NetFlowTracer struct {
	diagnostics           *networkdiag.Monitor
	retransmitOffset      bool
	queueOffsets          bool
	socketErrorOffset     bool
	listenerQueueOffsets  bool
	listenerWatermarks    map[ConnectionInfoC]uint64
	listenerIdleEvictions uint64
	scanErrors            uint64
	scanDeferred          uint64
	flowBatch             *kernelFlowBatch
	namespaceCursor       int
	lastHealth            map[string]uint64
	lifecycle             *tcpTraceSource
	socketFailures        *socketFailureSource
	processLookup         procwatch.GenerationLookup
	mapUsageAt            time.Time
	mapCounters           map[string]*bpfutil.MapEntryCounter
	runtime               *bpfutil.Runtime
	wakeup                chan struct{}
	done                  chan struct{}
	cancel                context.CancelFunc
	quiesce               func() error
	natRuntime            *bpfutil.Runtime
	stopNAT               func()
	catalog               *procwatch.Catalog
	pathScheduler         PathScheduler
}
type PathScheduler interface{ Schedule(netpath.Candidate) bool }

func NewNetFlowTracer(catalog *procwatch.Catalog) *NetFlowTracer {
	return &NetFlowTracer{wakeup: make(chan struct{}, 1), catalog: catalog, lastHealth: map[string]uint64{}}
}
func (tracer *NetFlowTracer) SetDiagnostics(m *networkdiag.Monitor) { tracer.diagnostics = m }

func (tracer *NetFlowTracer) SetPathScheduler(scheduler PathScheduler) {
	if tracer != nil {
		tracer.pathScheduler = scheduler
	}
}
func fillConntrackNATFallback(conn *ConnectionInfo, windows ...dkct.ObservationWindow) {
	if conn == nil {
		return
	}
	conn.NATDaddr, conn.NATDport = [4]uint32{}, 0
	if addr, port, ok := dkct.LookupDNATTuple(conn.Saddr, conn.Daddr, conn.Sport, conn.Dport, conn.Netns, conn.Meta, windows...); ok {
		conn.NATDaddr, conn.NATDport = addr, port
	}
}

// Start the native lifecycle consumers before data probes can create a flow.
// Attach retries stop their own consumer before discarding the associated maps.
func (tracer *NetFlowTracer) StartRuntime(patches []bpfutil.ConstantPatch, ctMap map[string]*ebpf.Map, ipv6Disabled bool, prepareNAT ...func(*bpfutil.Runtime) (*bpfutil.Runtime, func(), error)) (*bpfutil.Runtime, error) {
	available := map[string]bool{}
	for _, patch := range patches {
		if value, ok := patch.Value.(uint64); ok && value > 0 {
			available[patch.Name] = true
		}
	}
	tracer.listenerQueueOffsets = available["offset_sk_ack_backlog"] && available["offset_sk_max_ack_backlog"]
	tracer.socketErrorOffset = available["offset_sk_err"]
	tracer.retransmitOffset = available["offset_tcp_total_retrans"]
	tracer.queueOffsets = available["offset_tcp_snd_una"] && available["offset_tcp_snd_nxt"] && available["offset_tcp_rcv_nxt"] && available["offset_tcp_snd_wnd"] && available["offset_copied_seq"] && available["offset_write_seq"]
	return startNetFlowRuntime(patches, ctMap, tracer.ClosedEventHandler, ipv6Disabled,
		func(runtime *bpfutil.Runtime) (func(), error) {
			sockets, err := runtime.LookupMap("bpfmap_sockets")
			if err != nil {
				return nil, err
			}
			source, err := newTCPTraceSource(sockets)
			if err != nil {
				return nil, fmt.Errorf("start TCP lifecycle source: %w", err)
			}
			tracer.lifecycle = source
			tracer.socketFailures = nil
			if err := tracer.startSocketFailures(runtime); err != nil {
				source.Close()
				return nil, err
			}
			failures := tracer.socketFailures
			var stopNAT func()
			if len(prepareNAT) > 0 && prepareNAT[0] != nil {
				var nat *bpfutil.Runtime
				nat, stopNAT, err = prepareNAT[0](runtime)
				if err != nil {
					failures.Close()
					source.Close()
					return nil, err
				}
				if stopNAT != nil {
					stopNAT = sync.OnceFunc(stopNAT)
				}
				tracer.natRuntime, tracer.stopNAT = nat, stopNAT
			}
			return func() {
				if stopNAT != nil {
					stopNAT()
				}
				failures.Close()
				source.Close()
			}, nil
		})
}

func (tracer *NetFlowTracer) Run(ctx context.Context, runtime *bpfutil.Runtime,
	gTags map[string]string, interval time.Duration,
) error {
	if tracer == nil || runtime == nil {
		return errors.New("netflow runtime is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if interval <= 0 {
		interval = time.Minute
	}
	flows, err := runtime.LookupMap("bpfmap_flows")
	if err != nil {
		return err
	}
	core := newFlowCore(2 * int(flows.MaxEntries()))
	failures, _ := runtime.LookupMap(mapNetflowUpdateFail)
	sockets, _ := runtime.LookupMap("bpfmap_sockets")
	if tracer.lifecycle == nil {
		tracer.lifecycle, err = newTCPTraceSource(sockets)
		if err != nil {
			return fmt.Errorf("start TCP lifecycle source: %w", err)
		}
	}
	if err := tracer.startSocketFailures(runtime); err != nil {
		return err
	}
	updateDiagnosticTCPHooks(runtime, tracer.lifecycle)
	ctx, tracer.cancel = context.WithCancel(ctx)
	tracer.done = make(chan struct{})
	tracer.runtime = runtime
	nat := tracer.natRuntime
	tracer.quiesce = func() error {
		var natErr error
		if nat != nil {
			natErr = nat.DetachProbes()
		}
		return errors.Join(natErr, runtime.DetachProbes())
	}
	go tracer.collectFlows(ctx, core, flows, sockets, failures, interval, gTags)
	return nil
}

// Close waits for final collection and a bounded output flush while maps are open.
func (tracer *NetFlowTracer) Close() {
	defer func() {
		if tracer.stopNAT != nil {
			tracer.stopNAT()
		}
	}()
	if tracer.cancel != nil {
		tracer.cancel()
		<-tracer.done
	} else {
		tracer.lifecycle.Close()
	}
	tracer.socketFailures.Close()
}

// The event is only a wakeup hint. Losing or duplicating it cannot change
// accounting; authoritative snapshots are recovered by the periodic scan.
func (tracer *NetFlowTracer) ClosedEventHandler(cpu int, data []byte,
	stream *bpfutil.PerfStream, runtime *bpfutil.Runtime,
) {
	if len(data) < int(unsafe.Sizeof(flowKey{})) {
		exporter.IncBPFEventDrop(componentID, "conn_closed", "short_payload")
		return
	}
	select {
	case tracer.wakeup <- struct{}{}:
	default:
	}
}

func hasAddr(addr [4]uint32) bool {
	return (addr[0] | addr[1] | addr[2] | addr[3]) != 0
}

func (tracer *NetFlowTracer) schedulePathCandidate(info ConnectionInfo, stats ConnFullStats) {
	if tracer == nil || tracer.pathScheduler == nil {
		return
	}
	if !ConnAddrIsIPv4(info.Meta) || !ConnProtocolIsTCP(info.Meta) {
		return
	}
	if ConnDirection2Str(stats.Stats.Direction) != DirectionOutgoing {
		return
	}
	if info.Dport == 0 || info.Dport > 65535 {
		return
	}

	srcIP := U32BEToIP(info.Saddr, false).String()
	dstIP := U32BEToIP(info.Daddr, false).String()
	targetIP := dstIP
	targetPort := info.Dport
	if info.NATDport != 0 && hasAddr(info.NATDaddr) {
		targetIP = U32BEToIP(info.NATDaddr, false).String()
		targetPort = info.NATDport
	}
	if targetPort == 0 || targetPort > 65535 {
		return
	}

	netns := strconv.FormatUint(uint64(info.Netns), 10)
	namespace := ""
	if k8sNetInfo != nil {
		if tag, ok := k8sNetInfo.QueryPodInfo(
			int(info.Pid), srcIP, int(info.Sport), transportTCP,
		); ok && tag != nil {
			namespace = strings.TrimSpace(tag.NS)
		}
	}

	// The hostname identifies the domain observed for this exact destination
	// tuple and network namespace. TargetIP remains the active probe endpoint.
	domain := lookupPeerDomainExact(dstIP, info.Dport, transportTCP, netns)
	if domain == "" && targetIP != dstIP {
		domain = lookupPeerDomainExact(targetIP, targetPort, transportTCP, netns)
	}

	tracer.pathScheduler.Schedule(netpath.Candidate{
		Hostname:  domain,
		TargetIP:  targetIP,
		IP:        targetIP,
		Port:      uint16(targetPort),
		DstIP:     dstIP,
		DstPort:   uint16(info.Dport),
		Protocol:  transportTCP,
		Origin:    "ebpf_netflow",
		Namespace: namespace,
		Source: netpath.Source{
			IP:          srcIP,
			Port:        uint16(info.Sport),
			NetNS:       netns,
			PID:         info.Pid,
			ProcessName: info.ProcessName,
			ServiceName: info.ServiceName,
		},
	})
}
