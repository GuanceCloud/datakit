// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package dataway

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
)

func TestForwardOpenLineageRawBodyAndConfiguredToken(t *testing.T) {
	body := []byte{0x1f, 0x8b, 0x08, 0x00, 0xff}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, datakit.OpenLineage, r.URL.Path)
		assert.Equal(t, "configured-token", r.URL.Query().Get("token"))
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
		assert.Equal(t, "gzip", r.Header.Get("Content-Encoding"))
		assert.Empty(t, r.Header.Get("Authorization"))
		assert.Empty(t, r.Header.Get("X-Token"))
		got, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.True(t, bytes.Equal(body, got))
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()

	dw := NewDefaultDataway()
	require.NoError(t, dw.Init(WithURLs(server.URL+"?token=configured-token")))
	resp, err := dw.ForwardOpenLineage(context.Background(), body, "application/json", "gzip")
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusAccepted, resp.StatusCode)
	require.EqualValues(t, 1, calls.Load())
}

func TestForwardOpenLineageDoesNotFollowRedirect(t *testing.T) {
	var targetCalls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetCalls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer server.Close()

	dw := NewDefaultDataway()
	require.NoError(t, dw.Init(WithURLs(server.URL+"?token=configured-token")))
	resp, err := dw.ForwardOpenLineage(context.Background(), []byte(`{"eventType":"START"}`), "application/json", "")
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusTemporaryRedirect, resp.StatusCode)
	require.Zero(t, targetCalls.Load())
}

func TestForwardOpenLineageUsesFirstConfiguredEndpoint(t *testing.T) {
	var firstCalls, secondCalls atomic.Int32
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		firstCalls.Add(1)
		assert.Equal(t, "first-token", r.URL.Query().Get("token"))
		w.WriteHeader(http.StatusAccepted)
	}))
	defer first.Close()
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		secondCalls.Add(1)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer second.Close()

	dw := NewDefaultDataway()
	require.NoError(t, dw.Init(WithURLs(first.URL+"?token=first-token", second.URL+"?token=second-token")))
	resp, err := dw.ForwardOpenLineage(context.Background(), []byte(`{"eventType":"START"}`), "application/json", "")
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusAccepted, resp.StatusCode)
	require.EqualValues(t, 1, firstCalls.Load())
	require.Zero(t, secondCalls.Load())
}
