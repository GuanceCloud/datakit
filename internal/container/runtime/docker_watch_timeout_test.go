// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package runtime

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The runtime client has a whole-request timeout (dockerRequestTimeout), which
// for a streaming response also bounds reading the body. The start event
// stream is long-lived and may be idle for minutes, so it must not be cut at
// that timeout: an idle stream stays one connection.
func TestDockerWatchIdleStreamOutlivesRequestTimeout(t *testing.T) {
	var events atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/_ping":
			w.Header().Set("API-Version", "1.43")
			w.WriteHeader(http.StatusOK)
		case "/v1.43/info":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ServerVersion":"24.0.0"}`))
		case "/v1.43/events":
			events.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			<-r.Context().Done() // idle: no events
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	rt, err := NewDockerRuntime("tcp://"+srv.Listener.Addr().String(), "")
	require.NoError(t, err)
	d := rt.(*dockerClient)
	t.Cleanup(func() { _ = d.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel) // runs before srv.Close, which waits for open streams
	out := d.WatchContainerStarts(ctx)

	// A cut stream is reopened 5 s later, so wait past timeout + retry delay.
	time.Sleep(dockerRequestTimeout + 7*time.Second)
	require.Equal(t, int32(1), events.Load(), "idle event stream was reopened (cut by the request timeout)")
	select {
	case <-out:
		t.Fatal("an idle stream must not signal")
	default:
	}
}
