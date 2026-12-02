// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

// Tests run the real dockerClient.WatchContainerStarts against a fake docker
// daemon over HTTP.

package runtime

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type fakeDaemon struct {
	conns      atomic.Int32
	failEvents atomic.Bool
	sendNext   chan struct{}
	disconnect chan struct{}
}

func (f *fakeDaemon) handler(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/_ping":
		w.Header().Set("API-Version", "1.43")
		return
	case "/v1.43/info":
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ServerVersion":"20.10.0"}`)
		return
	case "/v1.43/events":
		filter := r.URL.Query().Get("filters")
		if !strings.Contains(filter, "container") || !strings.Contains(filter, "start") {
			http.Error(w, "missing start filter", http.StatusBadRequest)
			return
		}
	default:
		http.NotFound(w, r)
		return
	}
	f.conns.Add(1)
	if f.failEvents.Load() {
		http.Error(w, `{"message":"boom"}`, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = http.NewResponseController(w).Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-f.disconnect:
			return
		case <-f.sendNext:
			_ = json.NewEncoder(w).Encode(map[string]string{"Type": "container", "Action": "start"})
			_ = http.NewResponseController(w).Flush()
		}
	}
}

func newFake(t *testing.T) (*fakeDaemon, *dockerClient) {
	t.Helper()
	f := &fakeDaemon{sendNext: make(chan struct{}, 1), disconnect: make(chan struct{}, 1)}
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	t.Cleanup(srv.Close)
	rt, err := NewDockerRuntime("tcp://"+srv.Listener.Addr().String(), "")
	require.NoError(t, err)
	d, ok := rt.(*dockerClient)
	require.True(t, ok)
	t.Cleanup(func() { require.NoError(t, d.Close()) })
	return f, d
}

func recv(ch <-chan struct{}, d time.Duration) bool {
	select {
	case _, ok := <-ch:
		return ok
	case <-time.After(d):
		return false
	}
}

func TestDockerWatchReconnects(t *testing.T) {
	f, d := newFake(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	out := d.WatchContainerStarts(ctx)

	require.True(t, recv(out, 2*time.Second), "initial subscription must request a scan without an event")
	f.disconnect <- struct{}{}
	require.True(t, recv(out, 8*time.Second), "reconnect must request a scan without an event")
	require.EqualValues(t, 2, f.conns.Load())
	f.sendNext <- struct{}{}
	require.True(t, recv(out, time.Second), "event on the new stream")

	cancel()
	select {
	case _, ok := <-out:
		require.False(t, ok)
	case <-time.After(2 * time.Second):
		t.Fatal("watcher did not finish on cancel")
	}
}

func TestDockerStartAfterIdle(t *testing.T) {
	f, d := newFake(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	out := d.WatchContainerStarts(ctx)
	require.True(t, recv(out, 2*time.Second))
	require.False(t, recv(out, dockerRequestTimeout+time.Second), "idle subscription must stay quiet")
	f.sendNext <- struct{}{}
	require.True(t, recv(out, time.Second), "start after the ordinary HTTP timeout")
	require.EqualValues(t, 1, f.conns.Load(), "healthy stream must stay connected")
	require.Equal(t, dockerRequestTimeout, d.client.HTTPClient().Timeout)
}

func TestDockerWatchNoBusyLoopOnError(t *testing.T) {
	f, d := newFake(t)
	f.failEvents.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	out := d.WatchContainerStarts(ctx)
	require.False(t, recv(out, 6*time.Second), "failed subscriptions must not request scans")
	require.EqualValues(t, 2, f.conns.Load(), "one retry after 5 s")
}
