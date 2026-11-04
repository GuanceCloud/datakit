// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	dt "github.com/GuanceCloud/cliutils/dialtesting"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/dns/dnsmessage"
)

func TestDNSDebugUsesActualAddressPolicy(t *testing.T) {
	prevMock, prevBlock := defDialtestingMock, DialtestingDisableInternalNetworkTask
	defDialtestingMock = &prodDialtestingMock{}
	DialtestingDisableInternalNetworkTask = true
	t.Cleanup(func() { defDialtestingMock = prevMock; DialtestingDisableInternalNetworkTask = prevBlock })
	request := &dialtestingDebugRequest{TaskType: "dns", Task: map[string]any{
		"status": "OK", "domain": "example.com", "dns_server": "resolver.invalid", "server_ip": "127.0.0.1",
		"timeout": "100ms", "success_when": []any{map[string]any{"response_time": "1s"}},
	}}
	prepared, err := prepareDialtestingDebug(context.Background(), request, "dns-debug")
	require.NoError(t, err)
	require.IsType(t, &dt.DNSTask{}, prepared.task)
	result, err := executeDialtestingDebug(prepared, "dns-debug")
	require.NoError(t, err)
	require.Equal(t, "fail", result.Status)
	require.Equal(t, "address_denied", result.Fields["error_code"])
	require.Equal(t, int64(-1), result.Fields["success"])
	require.NotEmpty(t, result.ErrorMessage)
	require.Empty(t, result.Traceroute)
}

func TestDNSDebugParseErrorRedactsSecrets(t *testing.T) {
	_, err := prepareDialtestingDebug(context.Background(), &dialtestingDebugRequest{
		TaskType: "dns", Task: map[string]any{"access_key": "ak-secret", "doh": "invalid-secret"},
	}, "dns-debug")
	require.Error(t, err)
	require.NotContains(t, err.Error(), "secret")
}

func newDNSDebugUDPRequest(t *testing.T) (net.PacketConn, *http.Request) {
	t.Helper()
	prevMock, prevBlock := defDialtestingMock, DialtestingDisableInternalNetworkTask
	defDialtestingMock = &prodDialtestingMock{}
	DialtestingDisableInternalNetworkTask = false
	t.Cleanup(func() { defDialtestingMock = prevMock; DialtestingDisableInternalNetworkTask = prevBlock })
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(3*time.Second)))
	_, port, err := net.SplitHostPort(conn.LocalAddr().String())
	require.NoError(t, err)
	body, err := json.Marshal(&dialtestingDebugRequest{
		RequestID: "f885f759-6886-4267-85a4-6376acecd485",
		TaskType:  "dns",
		Task: map[string]any{
			"status": "OK", "domain": "example.com", "dns_server": "127.0.0.1",
			"port": port, "protocol": "udp", "timeout": "2s",
			"success_when": []any{map[string]any{"response_time": "2s"}},
		},
	})
	require.NoError(t, err)
	return conn, httptest.NewRequest(http.MethodPost, "/v1/dialtesting/debug", bytes.NewReader(body))
}

func TestDNSDebugCanceledRequestDoesNotSendQuery(t *testing.T) {
	conn, req := newDNSDebugUDPRequest(t)
	ctx, cancel := context.WithCancel(req.Context())
	cancel()
	result, err := apiDebugDialtestingHandler(nil, req.WithContext(ctx))
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, result)
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(50*time.Millisecond)))
	_, _, err = conn.ReadFrom(make([]byte, 4096))
	var netErr net.Error
	require.ErrorAs(t, err, &netErr)
	require.True(t, netErr.Timeout(), "a canceled request must not send a DNS query")
}

func TestDNSDebugCancellationStopsInFlightQuery(t *testing.T) {
	conn, req := newDNSDebugUDPRequest(t)
	ctx, cancel := context.WithCancel(req.Context())
	defer cancel()
	type outcome struct {
		result interface{}
		err    error
	}
	done := make(chan outcome, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		result, err := apiDebugDialtestingHandler(nil, req.WithContext(ctx))
		done <- outcome{result, err}
	}()
	t.Cleanup(func() { cancel(); <-finished })
	_, _, err := conn.ReadFrom(make([]byte, 4096))
	require.NoError(t, err)
	// Keep the UDP server silent so only cancellation can end the pending read promptly.
	cancel()
	select {
	case got := <-done:
		require.NoError(t, got.err)
		result := got.result.(*dialtestingDebugResponse)
		require.Equal(t, "fail", result.Status)
		require.Equal(t, "canceled", result.Fields["error_code"])
	case <-time.After(time.Second):
		t.Fatal("DNS debug did not stop after the request was canceled")
	}
}

func replyDNSDebugQuery(t *testing.T, conn net.PacketConn) {
	t.Helper()
	buf := make([]byte, 4096)
	n, peer, err := conn.ReadFrom(buf)
	require.NoError(t, err)
	var msg dnsmessage.Message
	require.NoError(t, msg.Unpack(buf[:n]))
	msg.Response = true
	msg.Additionals = nil
	msg.Answers = []dnsmessage.Resource{{
		Header: dnsmessage.ResourceHeader{Name: msg.Questions[0].Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 60},
		Body:   &dnsmessage.AResource{A: [4]byte{203, 0, 113, 10}},
	}}
	data, err := msg.Pack()
	require.NoError(t, err)
	_, err = conn.WriteTo(data, peer)
	require.NoError(t, err)
}

func TestDNSDebugRequestCompletesNormally(t *testing.T) {
	conn, req := newDNSDebugUDPRequest(t)
	ctx, cancel := context.WithCancel(req.Context())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		replyDNSDebugQuery(t, conn)
	}()
	result, err := apiDebugDialtestingHandler(nil, req.WithContext(ctx))
	<-done
	require.NoError(t, err)
	require.Equal(t, "success", result.(*dialtestingDebugResponse).Status)
	cancel()
}

func TestDNSAsyncDebugSurvivesSubmittingRequestCancellation(t *testing.T) {
	conn, req := newDNSDebugUDPRequest(t)
	manager := newDialtestingDebugManager(testDialtestingDebugConfig())
	prevManager := defaultDialtestingDebugManager
	defaultDialtestingDebugManager = manager
	t.Cleanup(func() { manager.close(); defaultDialtestingDebugManager = prevManager })
	ctx, cancel := context.WithCancel(req.Context())
	defer cancel()
	req = req.WithContext(ctx)
	req.Header.Set(dialtestingDebugOwnerHeader, "dns-owner")
	created, err := apiCreateDialtestingDebugRun(nil, req)
	require.NoError(t, err)
	// The submitting handler has returned, just as it does before net/http cancels its context.
	cancel()
	replyDNSDebugQuery(t, conn)
	result := waitForDialtestingDebugStatus(t, manager, "dns-owner",
		created.(*dialtestingDebugRunResponse).RunID, dialtestingDebugStatusCompleted)
	require.NotNil(t, result.Result)
	require.Equal(t, "success", result.Result.Status)
}
