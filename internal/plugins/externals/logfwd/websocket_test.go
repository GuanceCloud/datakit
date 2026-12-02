// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux
// +build linux

package logfwd

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

func TestForwardOutputCategories(t *testing.T) {
	for _, tc := range []struct {
		name       string
		config     string
		categories []string
		wantError  string
	}{
		{name: "default", config: `[{"path":"/var/log/app.log"}]`},
		{
			name:       "security only",
			config:     `[{"path":"/var/log/app.log","output_categories":["security_logging"]}]`,
			categories: []string{"security_logging"},
		},
		{
			name:       "dual output with duplicates",
			config:     `[{"path":"/var/log/app.log","output_categories":["security_logging","logging","logging"]}]`,
			categories: []string{"logging", "security_logging"},
		},
		{
			name:      "empty",
			config:    `[{"path":"/var/log/app.log","output_categories":[]}]`,
			wantError: "output_categories cannot be empty",
		},
		{
			name:      "unknown category",
			config:    `[{"path":"/var/log/app.log","output_categories":["unknown"]}]`,
			wantError: "output_categories accepts only logging and security_logging",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			configs, err := parseLogConfigs(tc.config)
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
				return
			}
			require.NoError(t, err)
			require.Len(t, configs, 1)

			var payload []byte
			forward := forwardFunc(configs[0], func(data []byte) error {
				payload = data
				return nil
			})
			require.NoError(t, forward("/var/log/app.log", "audit record", nil))
			var msg struct {
				OutputCategories []string `json:"output_categories"`
			}
			require.NoError(t, json.Unmarshal(payload, &msg))
			require.Equal(t, tc.categories, msg.OutputCategories)
		})
	}
}

func TestWebsocketQueueBackpressure(t *testing.T) {
	w := newWebsocketClient(&url.URL{}, time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for range cap(w.dataCh) {
		require.NoError(t, w.enqueue(ctx, []byte("x")))
	}
	result := make(chan error, 1)
	go func() { result <- w.enqueue(ctx, []byte("next")) }()
	select {
	case err := <-result:
		t.Fatalf("full queue returned early: %v", err)
	case <-time.After(10 * time.Millisecond):
	}
	<-w.dataCh
	require.NoError(t, <-result)
	cancel()
	require.ErrorIs(t, w.enqueue(ctx, nil), context.Canceled)
	for range cap(w.dataCh) - 1 {
		require.Equal(t, "x", string(<-w.dataCh))
	}
	require.Equal(t, "next", string(<-w.dataCh))
}

func TestWebsocketRetriesCurrentFrame(t *testing.T) {
	var upgrader websocket.Upgrader
	received := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close() //nolint:errcheck
		_, msg, err := conn.ReadMessage()
		if err != nil {
			return
		}
		// Reset the established TCP connection before the next send.
		if string(msg) == "first" {
			tcp, ok := conn.UnderlyingConn().(*net.TCPConn)
			if !ok {
				return
			}
			_ = tcp.SetLinger(0)
			_ = conn.Close()
		}
		received <- string(msg)
	}))
	defer server.Close()
	u, err := url.Parse("ws" + strings.TrimPrefix(server.URL, "http"))
	require.NoError(t, err)
	w := newWebsocketClient(u, time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// Messages accepted before a producer stops still belong to the writer.
	producer, stop := context.WithCancel(ctx)
	require.NoError(t, w.enqueue(producer, []byte("first")))
	stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.start(ctx)
	}()
	defer func() { cancel(); <-done }()
	expect := func(want string) {
		t.Helper()
		select {
		case got := <-received:
			require.Equal(t, want, got)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	expect("first")
	require.NoError(t, w.enqueue(ctx, []byte("second")))
	close(w.dataCh)
	expect("second")
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("writer did not exit after draining the queue")
	}
}

func TestCancelStalledWebsocketUpgrade(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer l.Close() //nolint:errcheck
	w := newWebsocketClient(&url.URL{Scheme: "ws", Host: l.Addr().String()}, time.Minute)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := w.dial(ctx); done <- err }()
	c, err := l.Accept()
	require.NoError(t, err)
	defer c.Close() //nolint:errcheck
	header := make([]byte, 1)
	_ = c.SetReadDeadline(time.Now().Add(time.Second))
	_, err = c.Read(header)
	require.NoError(t, err)
	cancel()
	select {
	case err := <-done:
		require.Error(t, err)
	case <-time.After(time.Second):
		t.Fatal("upgrade did not respond to cancellation")
	}
}
