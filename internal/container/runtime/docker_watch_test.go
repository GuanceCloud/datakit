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
	"net/http"
	"net/http/httptest"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	docker "github.com/docker/docker/client"
	"github.com/stretchr/testify/require"
)

type fakeDaemon struct {
	conns    atomic.Int32
	mode     atomic.Int32 // 0: stream (first conn sends 1 event then closes), 1: always 500
	sendNext chan struct{}
}

func (f *fakeDaemon) handler(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/_ping" {
		w.Header().Set("API-Version", "1.43")
		w.WriteHeader(http.StatusOK)
		return
	}
	n := f.conns.Add(1)
	if f.mode.Load() == 1 {
		http.Error(w, `{"message":"boom"}`, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	w.(http.Flusher).Flush()
	ev := map[string]any{"Type": "container", "Action": "start", "id": "c1"}
	if n == 1 {
		_ = json.NewEncoder(w).Encode(ev)
		w.(http.Flusher).Flush()
		return // daemon "restarts": stream ends with EOF
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case <-f.sendNext:
			_ = json.NewEncoder(w).Encode(ev)
			w.(http.Flusher).Flush()
		}
	}
}

func newFake(t *testing.T) (*fakeDaemon, *dockerClient) {
	t.Helper()
	f := &fakeDaemon{sendNext: make(chan struct{})}
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	t.Cleanup(srv.Close)
	cli, err := docker.NewClientWithOpts(docker.WithHost("tcp://"+srv.Listener.Addr().String()), docker.WithVersion("1.43"))
	require.NoError(t, err)
	return f, &dockerClient{client: cli}
}

func recv(ch <-chan struct{}, d time.Duration) bool {
	select {
	case _, ok := <-ch:
		return ok
	case <-time.After(d):
		return false
	}
}

// Event -> signal; stream EOF -> reconnect; event on the new stream -> signal;
// cancel -> channel closed, no goroutine left behind.
func TestDockerWatchReconnects(t *testing.T) {
	f, d := newFake(t)
	before := runtime.NumGoroutine()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel) // runs before srv.Close, which waits for open streams
	out := d.WatchContainerStarts(ctx)

	require.True(t, recv(out, 2*time.Second), "first event must signal")
	require.Eventually(t, func() bool { return f.conns.Load() == 2 }, 7*time.Second, 20*time.Millisecond, "reconnect")
	require.True(t, recv(out, time.Second), "reconnect signal")
	select {
	case f.sendNext <- struct{}{}:
	case <-time.After(2 * time.Second):
		t.Fatal("second stream not reading")
	}
	require.True(t, recv(out, 2*time.Second), "event after reconnect must signal")

	cancel()
	require.Eventually(t, func() bool {
		select {
		case _, ok := <-out:
			return !ok
		default:
			return false
		}
	}, 2*time.Second, 10*time.Millisecond, "channel closes on cancel")
	require.Eventually(t, func() bool { return runtime.NumGoroutine() <= before+2 }, 3*time.Second, 50*time.Millisecond,
		"goroutines leaked: before=%d now=%d", before, runtime.NumGoroutine())
}

// A container started while the stream was down (dockerd restart) has no event on
// the new stream, so the reopen itself must request a scan.
func TestDockerReconnectRequestsScan(t *testing.T) {
	f, d := newFake(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel) // runs before srv.Close, which waits for open streams
	out := d.WatchContainerStarts(ctx)
	require.True(t, recv(out, 2*time.Second))
	require.Eventually(t, func() bool { return f.conns.Load() == 2 }, 7*time.Second, 20*time.Millisecond)
	require.True(t, recv(out, 1*time.Second), "reconnect after an outage must request a scan (containers restarted by the daemon emit no event on the new stream)")
}

// /events failing hard must not busy-loop (one retry per 5 s).
func TestDockerWatchNoBusyLoopOnError(t *testing.T) {
	f, d := newFake(t)
	f.mode.Store(1)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel) // runs before srv.Close, which waits for open streams
	_ = d.WatchContainerStarts(ctx)
	time.Sleep(6 * time.Second)
	cancel()
	n := f.conns.Load()
	t.Logf("/events requests in 6 s with a 500 response: %d", n)
	require.LessOrEqual(t, n, int32(3))
}
