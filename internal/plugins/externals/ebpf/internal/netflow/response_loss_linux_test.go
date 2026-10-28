//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package netflow

import (
	"io"
	"net"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/networkdiag"
)

// Called only by the explicitly enabled native VM test. A lost server response
// must not be ruled out just because the client's acknowledged send has no RTO.
func testNativeAcknowledgedRequestNoResponse(t *testing.T, store kernelFlowStore) {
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
	socket := func(conn *net.TCPConn, fn func(int) error) {
		raw, err := conn.SyscallConn()
		require.NoError(t, err)
		var socketErr error
		require.NoError(t, raw.Control(func(fd uintptr) { socketErr = fn(int(fd)) }))
		require.NoError(t, socketErr)
	}
	info := func(conn *net.TCPConn) *unix.TCPInfo {
		var value *unix.TCPInfo
		socket(conn, func(fd int) (err error) {
			value, err = unix.GetsockoptTCPInfo(fd, unix.IPPROTO_TCP, unix.TCP_INFO)
			return err
		})
		return value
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
	require.NoError(t, client.SetKeepAlive(false))
	socket(client, func(fd int) error { return unix.SetsockoptInt(fd, unix.IPPROTO_TCP, unix.TCP_USER_TIMEOUT, 1000) })
	// Deliver the entire request and wait for its TCP ACK before introducing
	// loss. Otherwise this would only repeat the outgoing-blackhole test.
	request := []byte("request reaches server")
	_, err = client.Write(request)
	require.NoError(t, err)
	received := make([]byte, len(request))
	_, err = io.ReadFull(server, received)
	require.NoError(t, err)
	require.Equal(t, request, received)
	require.Eventually(t, func() bool { return info(client).Unacked == 0 }, time.Second, time.Millisecond)
	clientBefore, serverBefore := info(client), info(server)
	filter := unix.SockFilter{Code: unix.BPF_RET | unix.BPF_K, K: 0}
	socket(client, func(fd int) error {
		return unix.SetsockoptSockFprog(fd, unix.SOL_SOCKET, unix.SO_ATTACH_FILTER, &unix.SockFprog{Len: 1, Filter: &filter})
	})
	start := time.Now()
	_, err = server.Write([]byte("response lost on its way back"))
	require.NoError(t, err)
	controls := 0
	for time.Since(start) < 2500*time.Millisecond {
		exchange(controlClient, controlServer)
		controls++
		time.Sleep(100 * time.Millisecond)
	}
	newClient, newServer := pair()
	exchange(newClient, newServer)
	// The user's read deadline is distinct from TCP_USER_TIMEOUT: the latter
	// cannot bound a response wait with no outstanding local data.
	require.NoError(t, client.SetReadDeadline(time.Now().Add(50*time.Millisecond)))
	_, err = client.Read(make([]byte, 1))
	require.ErrorIs(t, err, os.ErrDeadlineExceeded)
	clientAfter, serverAfter := info(client), info(server)
	require.Equal(t, uint8(1), clientAfter.State, "client is still ESTABLISHED after its TCP_USER_TIMEOUT")
	require.Zero(t, clientAfter.Unacked)
	require.Equal(t, clientBefore.Total_retrans, clientAfter.Total_retrans)
	require.Greater(t, serverAfter.Unacked, uint32(0))
	require.Greater(t, serverAfter.Total_retrans, serverBefore.Total_retrans)

	port := uint16(client.LocalAddr().(*net.TCPAddr).Port)
	var key flowKey
	var sample flowSnapshot
	found := false
	_, err = store.scan(func(k flowKey, value flowSnapshot) error {
		if k.Conn.sport == port && k.Conn.pid == uint32(os.Getpid()) {
			key, sample, found = k, value, true
		}
		return nil
	})
	require.NoError(t, err)
	require.True(t, found, "an existing pooled connection remains tracked")
	require.NotZero(t, sample.Faults.SampledAt)
	require.Zero(t, sample.Faults.UnackedBytes)
	require.Zero(t, sample.TCP.retransmits)
	require.Zero(t, sample.Faults.SocketError)
	require.Zero(t, sample.Diagnostics.ReceivedResets)
	core := newFlowCore(8)
	tracer := &NetFlowTracer{diagnostics: networkdiag.New(networkdiag.DefaultConfig(), nil), retransmitOffset: true}
	require.NoError(t, core.observe(&core.state, key, sample, tracer.flowInfo(key, sample), false))
	ledger := tracer.observeNetworkFlowAt(func() string { return flowID(key) }, flowLedger{}, core.state.Flows[key], monotonicNS(), time.Now())
	require.Zero(t, ledger.EvidenceMask&connectionIssueActive, "absence of local TCP faults cannot become a fabricated network diagnosis")
	observation := networkSample(flowID(key), ledger, monotonicNS(), time.Now(), tracer.retransmitOffset)
	require.True(t, observation.RetransmitCounterAvailable, "a measured zero differs from an unavailable counter")
	require.Zero(t, observation.RetransmitsSinceObserved)
	t.Logf("acked_request_missing_response elapsed_ms=%d client_retransmit_delta=%d client_unacked=%d client_socket_errno=%d server_retransmit_delta=%d server_unacked=%d healthy_control_exchanges=%d new_connection=ok",
		time.Since(start).Milliseconds(), clientAfter.Total_retrans-clientBefore.Total_retrans, clientAfter.Unacked,
		sample.Faults.SocketError, serverAfter.Total_retrans-serverBefore.Total_retrans, serverAfter.Unacked, controls)
}
