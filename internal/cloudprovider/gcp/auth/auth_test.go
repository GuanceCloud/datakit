// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package auth

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClientDoesNotForwardTokenOnRedirect(t *testing.T) {
	var destinationCalls atomic.Int64
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { destinationCalls.Add(1) }))
	defer destination.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = io.WriteString(w, `{"access_token":"test-secret","expires_in":3600}`)
			return
		}
		http.Redirect(w, r, destination.URL, http.StatusFound)
	}))
	defer source.Close()
	client := NewHTTPClient()
	client.Transport = NewMetadataTokenTransport(source.Client().Transport, source.URL+"/token", time.Now)
	resp, err := client.Get(source.URL + "/api")
	require.NoError(t, err)
	defer resp.Body.Close() //nolint:errcheck
	require.Equal(t, http.StatusFound, resp.StatusCode)
	require.Zero(t, destinationCalls.Load())
}

func TestTokenResponseSafety(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		code       int
	}{
		{"error", "sensitive-response-value", 503},
		{"oversize", `{"access_token":"` + strings.Repeat("x", 64*1024) + `","expires_in":3600}`, 200},
		{"malformed", `{"expires_in":"sensitive-response-value"}`, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.code)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			tr := NewMetadataTokenTransport(srv.Client().Transport, srv.URL, time.Now)
			_, err := tr.token(context.Background())
			require.Error(t, err)
			require.NotContains(t, err.Error(), "sensitive-response-value")
		})
	}
}

func TestTokenRefreshWaitCanBeCanceled(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-release
		_, _ = io.WriteString(w, `{"access_token":"test","expires_in":3600}`)
	}))
	defer srv.Close()
	tr := NewMetadataTokenTransport(srv.Client().Transport, srv.URL, time.Now)
	firstDone := make(chan error, 1)
	defer func() { close(release); require.NoError(t, <-firstDone) }()
	go func() { _, err := tr.token(context.Background()); firstDone <- err }()
	<-entered
	ctx, cancel := context.WithCancel(context.Background())
	waiting := make(chan error, 1)
	go func() { _, err := tr.token(ctx); waiting <- err }()
	cancel()
	select {
	case err := <-waiting:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("canceled token waiter remained blocked")
	}
	// Cleanup releases the original request before closing the server.
}

func TestGCPMetadataTokenTransportCachesToken(t *testing.T) {
	var tokenRequests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			tokenRequests.Add(1)
			assert.Equal(t, "Google", r.Header.Get("Metadata-Flavor"))
			_, _ = io.WriteString(w, `{"access_token":"token-1","expires_in":3600,"token_type":"Bearer"}`)
		case "/api":
			assert.Equal(t, "Bearer token-1", r.Header.Get("Authorization"))
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	transport := NewMetadataTokenTransport(server.Client().Transport, server.URL+"/token", time.Now)
	client := &http.Client{Transport: transport}
	for i := 0; i < 2; i++ {
		resp, err := client.Get(server.URL + "/api")
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		assert.Equal(t, http.StatusNoContent, resp.StatusCode)
	}
	assert.Equal(t, int64(1), tokenRequests.Load())
}
