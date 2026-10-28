//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package netflow

import (
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/networkdiag"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/offset"
)

func TestRetransmitSelectionRequiresNativeSocketLayout(t *testing.T) {
	for _, tc := range []struct {
		name   string
		format []byte
		want   string
	}{
		{"available", retransmitFormat(strconv.IntSize / 8), "kprobe____tcp_retransmit_skb"},
		{"missing", nil, "tracepoint__tcp_retransmit_skb"},
		{"foreign ABI", retransmitFormat(12 - strconv.IntSize/8), "tracepoint__tcp_retransmit_skb"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, []string{tc.want}, retransmitDisabledPrograms(func(string, string) []byte { return tc.format }))
		})
	}
}

func TestRetransmitWatermarkHandlesUnsignedWrapAndOlderSamples(t *testing.T) {
	c := newFlowCore(16)
	key := projectionFlow(1, 40000, 80)
	tracer := NewNetFlowTracer(nil)
	for _, value := range []uint32{0x7fffffff, 0x80000001, 0xfffffffe, 2, 0xffffffff, 2, 3} {
		raw := flowSnapshot{TCP: ConnectionTCPStatsC{retransmits: value}}
		require.NoError(t, c.observe(&c.state, key, raw, tracer.flowInfo(key, raw), false))
	}
	require.Equal(t, int64(1<<32)+3, c.state.Flows[key].Last.TCPStats.Retransmits)
	for _, frame := range c.state.Frames {
		require.Equal(t, int64(1<<32)+3, frame.Stats.TCPStats.Retransmits)
	}
	// A different socket generation starts at its own zero, not the old watermark.
	key.Birth++
	raw := flowSnapshot{TCP: ConnectionTCPStatsC{retransmits: 1}}
	require.NoError(t, c.observe(&c.state, key, raw, tracer.flowInfo(key, raw), false))
	require.Equal(t, int64(1), c.state.Flows[key].Last.TCPStats.Retransmits)
}

// Run only in an isolated privileged VM: real tracing hooks and private TCP
// sockets are used. The normal unit-test run never attaches these probes.
func TestNativeRetransmitMatchesTCPInfo(t *testing.T) {
	if os.Getenv("DK_EBPF_NATIVE_RETRANSMIT_TESTS") != "1" {
		t.Skip("requires an isolated privileged VM")
	}
	t.Setenv("DK_EBPF_NETFLOW_MAP_MAX_ENTRIES", "1024")
	kernel, err := offset.ResolveKernelOffsets(nil, false, true)
	require.NoError(t, err)
	fullDiagnostics := os.Getenv("DK_EBPF_TEST_DIAGNOSTICS_DISABLED") != "1"
	patches := append(kernel.Patches, offset.NetflowOffsetPatches(kernel.Patches, fullDiagnostics)...)
	var retransmitOffset uint64
	for _, p := range patches {
		if p.Name == "offset_tcp_total_retrans" {
			retransmitOffset, _ = p.Value.(uint64)
		}
	}
	require.NotZero(t, retransmitOffset, "no BTF-less inference fallback is allowed to silently skip this check")
	rt, err := NewNetFlowRuntime(patches, nil, nil, true)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, rt.Close()) })
	selected := map[string]bool{
		"kprobe__tcp_connect": true, "kretprobe__inet_csk_accept": true,
		"kprobe__tcp_sendmsg": true, "kretprobe__tcp_sendmsg": true,
		"kprobe__tcp_recvmsg": true, "kretprobe__tcp_recvmsg": true,
		"kprobe__tcp_close": true, "kprobe__tcp_v4_destroy_sock": true,
		"tracepoint__tcp_retransmit_skb": true, "kprobe____tcp_retransmit_skb": true,
		"kprobe__tcp_retransmit_timer": true, "kprobe__tcp_done": true,
		"kprobe__tcp_set_state": true, "tracepoint__tcp_set_state": true, "tracepoint__inet_sock_set_state": true,
	}
	probes := make([]*bpfutil.HookSpec, 0, len(selected))
	successTracepoint := false
	for _, p := range rt.Probes {
		if selected[p.ID.Program] {
			probes = append(probes, p)
		}
		successTracepoint = successTracepoint || p.ID.Program == "tracepoint__tcp_retransmit_skb"
	}
	require.True(t, successTracepoint, "the native validation kernels must expose the success tracepoint")
	rt.Probes = probes
	require.NoError(t, rt.Start())
	mp, err := rt.LookupMap("bpfmap_flows")
	require.NoError(t, err)
	faults, err := rt.LookupMap("bpfmap_flow_faults")
	require.NoError(t, err)
	store := kernelFlowStore{mp: mp, faults: faults}
	observedTLP, observedRTO := false, false
	for _, config := range []struct{ size, linger int }{{337, -1}, {337, 0}, {65536, -1}, {65536, 0}} {
		size := config.size
		t.Run(fmt.Sprintf("%d/linger_%d", size, config.linger), func(t *testing.T) {
			listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			require.NoError(t, err)
			defer listener.Close() //nolint:errcheck
			client, err := net.DialTCP("tcp4", nil, listener.Addr().(*net.TCPAddr))
			require.NoError(t, err)
			defer client.Close() //nolint:errcheck
			require.NoError(t, client.SetLinger(0))
			server, err := listener.AcceptTCP()
			require.NoError(t, err)
			defer server.Close() //nolint:errcheck
			require.NoError(t, client.SetDeadline(time.Now().Add(5*time.Second)))
			require.NoError(t, server.SetDeadline(time.Now().Add(5*time.Second)))
			raw, err := client.SyscallConn()
			require.NoError(t, err)
			fd := -1
			require.NoError(t, raw.Control(func(value uintptr) { fd = int(value) }))
			port := uint16(client.LocalAddr().(*net.TCPAddr).Port)
			snapshot := func() flowSnapshot {
				var sample flowSnapshot
				found := false
				_, err := store.scan(func(key flowKey, value flowSnapshot) error {
					if key.Conn.sport == port && key.Conn.pid == uint32(os.Getpid()) {
						sample = value
						found = true
					}
					return nil
				})
				require.NoError(t, err)
				require.True(t, found)
				return sample
			}
			getInfo := func() *unix.TCPInfo {
				info, err := unix.GetsockoptTCPInfo(fd, unix.SOL_TCP, unix.TCP_INFO)
				require.NoError(t, err)
				return info
			}
			require.Zero(t, snapshot().TCP.retransmits)
			filter := unix.SockFilter{Code: unix.BPF_RET | unix.BPF_K, K: 0}
			for round := 0; round < 2; round++ {
				before := getInfo().Total_retrans
				require.NoError(t, unix.SetsockoptSockFprog(fd, unix.SOL_SOCKET, unix.SO_ATTACH_FILTER, &unix.SockFprog{Len: 1, Filter: &filter}))
				start := monotonicNS()
				n, err := client.Write(make([]byte, size))
				require.NoError(t, err)
				require.Equal(t, size, n)
				// A second outstanding write enables the tail-loss probe path.
				n, err = client.Write([]byte{1})
				require.NoError(t, err)
				require.Equal(t, 1, n)
				require.Eventually(t, func() bool { return getInfo().Total_retrans > before }, 2*time.Second, 5*time.Millisecond)
				var sample flowSnapshot
				require.Eventually(t, func() bool {
					info := getInfo()
					sample = snapshot()
					return sample.TCP.retransmits == info.Total_retrans && sample.Faults.SampledAt >= start && (!fullDiagnostics || sample.Faults.UnackedBytes > 0)
				}, time.Second, 5*time.Millisecond)
				observedTLP = observedTLP || sample.Diagnostics.RTOFires == 0
				observedRTO = observedRTO || sample.Diagnostics.RTOFires > 0
				total := getInfo().Total_retrans
				t.Logf("bytes=%d round=%d TCP_INFO=%d collector=%d rto=%d unacked=%d snapshot_delay_us=%d", size, round, total, sample.TCP.retransmits, sample.Diagnostics.RTOFires, sample.Faults.UnackedBytes, (monotonicNS()-sample.Faults.SampledAt)/1000)
				require.NoError(t, unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_DETACH_FILTER, 0))
				_, err = io.CopyN(io.Discard, server, int64(size+1))
				require.NoError(t, err)
				_, err = server.Write([]byte{1})
				require.NoError(t, err)
				_, err = io.ReadFull(client, make([]byte, 1))
				require.NoError(t, err)
				require.Equal(t, getInfo().Total_retrans, snapshot().TCP.retransmits)
			}
			// Re-adopt an established socket through I/O, as when tracing starts
			// after the application. Its previous retransmissions are a baseline.
			baseline := getInfo().Total_retrans
			sockets, err := rt.LookupMap("bpfmap_sockets")
			require.NoError(t, err)
			var previousKey flowKey
			_, err = store.scan(func(key flowKey, _ flowSnapshot) error {
				if key.Conn.sport == port && key.Conn.pid == uint32(os.Getpid()) {
					previousKey = key
				}
				return nil
			})
			require.NoError(t, err)
			require.NoError(t, store.remove(previousKey))
			require.NoError(t, sockets.Delete(previousKey.Socket))
			_, err = client.Write([]byte{1})
			require.NoError(t, err)
			_, err = io.CopyN(io.Discard, server, 1)
			require.NoError(t, err)
			require.Zero(t, snapshot().TCP.retransmits, "pre-attachment retransmissions cannot enter a new collector window")
			require.NoError(t, unix.SetsockoptSockFprog(fd, unix.SOL_SOCKET, unix.SO_ATTACH_FILTER, &unix.SockFprog{Len: 1, Filter: &filter}))
			_, err = client.Write([]byte{1})
			require.NoError(t, err)
			require.Eventually(t, func() bool { return getInfo().Total_retrans > baseline }, 2*time.Second, 5*time.Millisecond)
			require.Eventually(t, func() bool { return snapshot().TCP.retransmits == getInfo().Total_retrans-baseline }, time.Second, 5*time.Millisecond)
			require.NoError(t, unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_DETACH_FILTER, 0))
			_, err = io.CopyN(io.Discard, server, 1)
			require.NoError(t, err)
			_, err = server.Write([]byte{1})
			require.NoError(t, err)
			_, err = io.ReadFull(client, make([]byte, 1))
			require.NoError(t, err)
			total := getInfo().Total_retrans - baseline
			beforeClose := snapshot()
			require.NoError(t, client.SetLinger(config.linger))
			require.NoError(t, client.Close())
			final := snapshot()
			require.Equal(t, total, final.TCP.retransmits, "close/reset cannot turn a baseline into a modulo wrap")
			require.GreaterOrEqual(t, final.Stats.sent_packets, beforeClose.Stats.sent_packets)
			require.LessOrEqual(t, final.Stats.sent_packets, beforeClose.Stats.sent_packets+2)
			require.GreaterOrEqual(t, final.Stats.recv_packets, beforeClose.Stats.recv_packets)
			require.LessOrEqual(t, final.Stats.recv_packets, beforeClose.Stats.recv_packets+2)
		})
	}
	if fullDiagnostics {
		t.Run("established_silent_timeout", func(t *testing.T) { testNativeSilentTimeout(t, store) })
		t.Run("acked_request_missing_response", func(t *testing.T) { testNativeAcknowledgedRequestNoResponse(t, store) })
	}
	if os.Getenv("DK_EBPF_TEST_RETRANSMIT_MODE") == "tlp" {
		require.True(t, observedTLP, "private ACK filter prevents fast retransmit; a retransmit before RTO is TLP")
	}
	if os.Getenv("DK_EBPF_TEST_RETRANSMIT_MODE") == "rto" {
		require.True(t, observedRTO)
	}
}

func retransmitFormat(pointerSize int) []byte {
	return []byte(fmt.Sprintf("field:const void * skbaddr; offset:8; size:%d; signed:0;\nfield:const void * skaddr; offset:%d; size:%d; signed:0;", pointerSize, 8+pointerSize, pointerSize))
}

// Drop only one accepted socket's incoming packets, after a successful exchange.
// Existing and new control connections share the same listener and remain usable.
func testNativeSilentTimeout(t *testing.T, store kernelFlowStore) {
	t.Helper()
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, listener.Close()) })
	pair := func() (*net.TCPConn, *net.TCPConn) {
		client, err := net.DialTCP("tcp4", nil, listener.Addr().(*net.TCPAddr))
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, client.Close()) })
		server, err := listener.AcceptTCP()
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, server.Close()) })
		return client, server
	}
	exchange := func(client, server *net.TCPConn) {
		require.NoError(t, client.SetDeadline(time.Now().Add(time.Second)))
		require.NoError(t, server.SetDeadline(time.Now().Add(time.Second)))
		_, err := client.Write([]byte{1})
		require.NoError(t, err)
		_, err = io.ReadFull(server, make([]byte, 1))
		require.NoError(t, err)
		_, err = server.Write([]byte{2})
		require.NoError(t, err)
		_, err = io.ReadFull(client, make([]byte, 1))
		require.NoError(t, err)
	}
	client, server := pair()
	controlClient, controlServer := pair()
	exchange(client, server)
	exchange(controlClient, controlServer)
	// Establish a valid idle queue sample without advancing the client's send
	// sequence. A later send must not inherit this idle period as an ACK stall.
	time.Sleep(1100 * time.Millisecond)
	require.NoError(t, client.SetDeadline(time.Now().Add(time.Second)))
	require.NoError(t, server.SetDeadline(time.Now().Add(time.Second)))
	_, err = server.Write([]byte{3})
	require.NoError(t, err)
	_, err = io.ReadFull(client, make([]byte, 1))
	require.NoError(t, err)
	time.Sleep(11 * time.Second)
	setSocket := func(conn *net.TCPConn, fn func(int) error) {
		raw, err := conn.SyscallConn()
		require.NoError(t, err)
		var socketErr error
		require.NoError(t, raw.Control(func(fd uintptr) { socketErr = fn(int(fd)) }))
		require.NoError(t, socketErr)
	}
	setSocket(client, func(fd int) error { return unix.SetsockoptInt(fd, unix.IPPROTO_TCP, unix.TCP_USER_TIMEOUT, 18000) })
	filter := unix.SockFilter{Code: unix.BPF_RET | unix.BPF_K, K: 0}
	setSocket(server, func(fd int) error {
		return unix.SetsockoptSockFprog(fd, unix.SOL_SOCKET, unix.SO_ATTACH_FILTER, &unix.SockFprog{Len: 1, Filter: &filter})
	})
	require.NoError(t, client.SetDeadline(time.Now().Add(25*time.Second)))
	start := monotonicNS()
	_, err = client.Write([]byte("request silently lost"))
	require.NoError(t, err)
	port := uint16(client.LocalAddr().(*net.TCPAddr).Port)
	tracer := &NetFlowTracer{diagnostics: networkdiag.New(networkdiag.DefaultConfig(), nil), retransmitOffset: true}
	core := newFlowCore(8)
	var previous flowLedger
	var latest flowSnapshot
	var ledger flowLedger
	var key flowKey
	var sawRetransmit, sawStall, sawTimeout bool
	controls := 0
	deadline := time.Now().Add(22 * time.Second)
	for time.Now().Before(deadline) {
		found := false
		_, err := store.scan(func(k flowKey, value flowSnapshot) error {
			if k.Conn.sport == port && k.Conn.pid == uint32(os.Getpid()) {
				key, latest, found = k, value, true
			}
			return nil
		})
		require.NoError(t, err)
		require.True(t, found)
		require.NoError(t, core.observe(&core.state, key, latest, tracer.flowInfo(key, latest), false))
		ledger = tracer.observeNetworkFlowAt(func() string { return flowID(key) }, previous, core.state.Flows[key], monotonicNS(), time.Now())
		core.state.Flows[key], previous = ledger, ledger
		sawRetransmit = sawRetransmit || latest.TCP.retransmits > 0
		if monotonicNS()-start < uint64(10*time.Second) {
			require.Zero(t, ledger.EvidenceMask&8, "time spent idle cannot become stalled-send duration")
		}
		sawStall = sawStall || ledger.EvidenceMask&8 != 0
		sawTimeout = latest.Faults.SocketError == -int32(unix.ETIMEDOUT)
		if sawTimeout {
			break
		}
		exchange(controlClient, controlServer)
		controls++
		if controls == 2 {
			newClient, newServer := pair()
			exchange(newClient, newServer)
		}
		time.Sleep(100 * time.Millisecond)
	}
	require.True(t, sawRetransmit, "a silent established-flow failure must show retransmissions")
	require.True(t, sawStall, "fresh RTO snapshots must expose the ACK stall before timeout")
	require.True(t, sawTimeout, "observe the kernel timeout before any application read returns")
	require.NotZero(t, ledger.EvidenceMask&connectionIssueClosed, "the severe connection must retain a final observation")
	require.Greater(t, controls, 2)
	sample := networkSample(flowID(key), ledger, monotonicNS(), time.Now(), tracer.retransmitOffset)
	require.True(t, sample.RetransmitCounterAvailable)
	require.Equal(t, uint64(latest.TCP.retransmits), sample.RetransmitsSinceObserved)
	require.Equal(t, uint32(0), latest.Diagnostics.ReceivedResets, "the failure contains no received RST")
	_, err = client.Read(make([]byte, 1))
	require.ErrorIs(t, err, unix.ETIMEDOUT)
	t.Logf("silent_timeout elapsed_ms=%d retransmits=%d rto=%d socket_errno=%d ack_stall=%v received_resets=%d healthy_control_exchanges=%d", (monotonicNS()-start)/uint64(time.Millisecond), latest.TCP.retransmits, latest.Diagnostics.RTOFires, latest.Faults.SocketError, sawStall, latest.Diagnostics.ReceivedResets, controls)
}
