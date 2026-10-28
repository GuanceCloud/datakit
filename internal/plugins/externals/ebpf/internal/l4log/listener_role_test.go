//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l4log

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"testing"
	"time"
	"unsafe"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netrole"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/procwatch"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/pkg/spanid"
	"golang.org/x/sys/unix"
)

func TestNativeListenerSnapshotAfterConnectionEstablished(t *testing.T) {
	server, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	defer server.Close()
	client, err := net.Dial("tcp4", server.Addr().String())
	require.NoError(t, err)
	defer client.Close()
	accepted, err := server.Accept()
	require.NoError(t, err)
	defer accepted.Close()
	// Both sockets precede the first listener snapshot; no SYN/connect history is supplied.
	var stat unix.Stat_t
	require.NoError(t, unix.Stat("/proc/self/ns/net", &stat))
	namespace := procwatch.NetworkNamespace{ID: uint32(stat.Ino), Path: "/proc/self/ns/net"}
	state := listenerRefresh{namespace: namespace}
	rows, err := state.read()
	require.NoError(t, err)
	var index netrole.Listeners
	index.Update(namespace.ID, rows, time.Now())
	addr := netip.MustParseAddr("127.0.0.1")
	require.True(t, index.Match(namespace.ID, addr, uint32(server.Addr().(*net.TCPAddr).Port)))
	require.False(t, index.Match(namespace.ID, addr, uint32(client.LocalAddr().(*net.TCPAddr).Port)), "absence of a listener supplies no client proof")
	states := map[uint32]*listenerRefresh{namespace.ID: &state}
	refreshListenerNamespaces(context.Background(), nil, states, &index)
	require.Empty(t, states)
	require.False(t, index.Match(namespace.ID, addr, uint32(server.Addr().(*net.TCPAddr).Port)))
	namespace.ID++
	_, err = (&listenerRefresh{namespace: namespace}).read()
	require.Error(t, err, "a reused namespace portal cannot publish listeners")
}

func TestPacketRolePriorityAndListenerWithdrawal(t *testing.T) {
	ports := &portListen{}
	ports.Update("9", []*tcpPortInf{{IP: "0.0.0.0", Port: 45000}})
	conns := NewTCPConns(nil, "", "9", [2]string{}, ports, nil, nil)
	key := PMeta{SrcIP: "10.1.1.1", DstIP: "10.1.1.2", SrcPort: 45000, DstPort: 12000}
	value := &PValue{sMACEQ: true}
	require.Equal(t, "incoming", packetDirection(&key, value, conns))
	require.Equal(t, directionUnknown, value.tcpInfo.direction, "listener inference must not latch")
	ports.Update("9", nil)
	require.Equal(t, "unknown", packetDirection(&key, value, conns))
	value.tcpInfo.observeRole(directionOutgoing, netrole.Protocol)
	ports.Update("9", []*tcpPortInf{{IP: "0.0.0.0", Port: 45000}})
	require.Equal(t, "outgoing", packetDirection(&key, value, conns), "protocol role overrides listener inference")
	value.tcpInfo.observeRole(directionIncoming, netrole.Observed)
	value.tcpInfo.observeRole(directionOutgoing, netrole.Protocol)
	require.Equal(t, "incoming", packetDirection(&key, value, conns), "protocol cannot reverse an observed handshake")
	value.tcpInfo = TCPLog{}
	require.Equal(t, "incoming", packetDirection(&key, value, conns))
	value.sMACEQ = false
	require.Equal(t, "unknown", packetDirection(&key, value, conns), "a transit packet cannot use local listeners")
}

func currentListenerRefresh(t *testing.T) *listenerRefresh {
	t.Helper()
	var stat unix.Stat_t
	require.NoError(t, unix.Stat("/proc/self/ns/net", &stat))
	return &listenerRefresh{namespace: procwatch.NetworkNamespace{ID: uint32(stat.Ino), Path: "/proc/self/ns/net"}}
}

func BenchmarkPacketRoleListener(b *testing.B) {
	ports := &portListen{}
	ports.Update("9", []*tcpPortInf{{IP: "0.0.0.0", Port: 45000}})
	conns := NewTCPConns(nil, "", "9", [2]string{}, ports, nil, nil)
	key := PMeta{SrcIP: "10.1.1.1", DstIP: "10.1.1.2", SrcPort: 45000, DstPort: 12000}
	value := &PValue{sMACEQ: true}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if packetDirection(&key, value, conns) != "incoming" {
			b.Fatal("missing listener")
		}
	}
}

func TestPacketRoleStateMemory(t *testing.T) {
	type oldPValue struct {
		connTraceID                                  *spanid.ID128
		reuseByNxt, sMACEQ, v6                       bool
		tcpInfo                                      TCPLog
		httpInfo                                     HTTPLog
		http2Info                                    HTTP2Log
		tlsSNI                                       tlsClientHelloState
		firstSeenTS, lastGetTS, directionLastProbeTS int64
		directionProbeMisses                         uint8
		baseKVsCache                                 point.KVs
		baseTagsCacheTS                              int64
		baseTagsCacheDir                             string
	}
	before, after := unsafe.Sizeof(oldPValue{}), unsafe.Sizeof(PValue{})
	require.Less(t, after, before)
	t.Logf("packet state per connection: %d -> %d bytes", before, after)
}

func TestNativeSharedListenerNamespaces(t *testing.T) {
	if os.Getenv("DK_EBPF_NATIVE_NETNS_TESTS") != "1" {
		t.Skip("isolated privileged namespace test")
	}
	var index netrole.Listeners
	var namespaces []procwatch.NetworkNamespace
	for i := 0; i < 3; i++ {
		ns := resourceNamespace(t)
		if i < 2 {
			var server net.Listener
			var listenErr error
			require.NoError(t, CallWithNetNS(ns, func() { server, listenErr = net.Listen("tcp4", "0.0.0.0:45000") }))
			require.NoError(t, listenErr)
			t.Cleanup(func() { require.NoError(t, server.Close()) })
		}
		var stat unix.Stat_t
		require.NoError(t, unix.Fstat(int(ns), &stat))
		namespaces = append(namespaces, procwatch.NetworkNamespace{ID: uint32(stat.Ino), Path: fmt.Sprintf("/proc/self/fd/%d", ns)})
	}
	states := make(map[uint32]*listenerRefresh)
	refreshListenerNamespaces(context.Background(), namespaces, states, &index)
	addr := netip.MustParseAddr("10.23.0.1")
	for i, ns := range namespaces {
		require.Equal(t, i < 2, index.Match(ns.ID, addr, 45000), "namespace %d", i)
	}
	// A failed refresh retains the last complete snapshot instead of publishing emptiness.
	broken := append([]procwatch.NetworkNamespace(nil), namespaces...)
	broken[0].Path = "/no-such-namespace"
	refreshListenerNamespaces(context.Background(), broken, states, &index)
	require.True(t, index.Match(namespaces[0].ID, addr, 45000))
	refreshListenerNamespaces(context.Background(), namespaces[1:], states, &index)
	require.False(t, index.Match(namespaces[0].ID, addr, 45000))
	require.True(t, index.Match(namespaces[1].ID, addr, 45000))
}

func refreshListenerNamespaces(ctx context.Context, namespaces []procwatch.NetworkNamespace, states map[uint32]*listenerRefresh, listeners *netrole.Listeners) {
	active := make(map[uint32]struct{}, len(namespaces))
	for _, ns := range namespaces {
		if ctx.Err() != nil {
			return
		}
		active[ns.ID] = struct{}{}
		state := states[ns.ID]
		if state == nil {
			state = &listenerRefresh{}
			states[ns.ID] = state
		}
		state.namespace = ns
		if rows, err := state.read(); err == nil {
			listeners.Update(ns.ID, rows, time.Now())
		}
	}
	for id := range states {
		if _, ok := active[id]; !ok {
			delete(states, id)
		}
	}
	listeners.Retain(active)
}
