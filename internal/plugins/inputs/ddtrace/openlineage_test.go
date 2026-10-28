// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package ddtrace

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/config"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io/dataway"
)

func setOpenLineageTestDataway(t *testing.T, serverURL string) {
	t.Helper()
	original := config.Cfg.Dataway
	t.Cleanup(func() { config.Cfg.Dataway = original })
	dw := dataway.NewDefaultDataway()
	require.NoError(t, dw.Init(dataway.WithURLs(serverURL+"?token=configured-token")))
	config.Cfg.Dataway = dw
}

func postOpenLineage(ipt *Input, body []byte, contentType, encoding string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, openLineageRoute+"?token=untrusted-token", bytes.NewReader(body))
	r.Header.Set("Content-Type", contentType)
	if encoding != "" {
		r.Header.Set("Content-Encoding", encoding)
	}
	r.Header.Set("Authorization", "Bearer untrusted-token")
	r.Header.Set("X-Token", "untrusted-token")
	r.Header.Set(dataway.HeaderXGlobalTags, "untrusted=yes")
	w := httptest.NewRecorder()
	ipt.handleOpenLineage(w, r)
	return w
}

func TestOpenLineageForwardResponseAndCredentialIsolation(t *testing.T) {
	body := []byte{0x1f, 0x8b, 0x08, 0x00, 0xff}
	received := make(chan []byte, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != datakit.OpenLineage || r.URL.Query().Get("token") != "configured-token" ||
			r.Header.Get("Authorization") != "" || r.Header.Get("X-Token") != "" ||
			r.Header.Get(dataway.HeaderXGlobalTags) != "" || r.Header.Get("Content-Encoding") != "gzip" {
			t.Errorf("unexpected forwarded request: %s %s headers=%v", r.Method, r.URL.Path, r.Header)
		}
		got, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read forwarded body: %v", err)
		}
		received <- got
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"accepted":true}`))
	}))
	defer server.Close()
	setOpenLineageTestDataway(t, server.URL)

	w := postOpenLineage(defaultInput(), body, "application/json", "gzip")
	require.Equal(t, http.StatusAccepted, w.Code)
	require.Equal(t, `{"accepted":true}`, w.Body.String())
	require.Equal(t, "application/json", w.Header().Get("Content-Type"))
	require.Equal(t, body, <-received)
}

func TestOpenLineageValidationDoesNotCallDataway(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()
	setOpenLineageTestDataway(t, server.URL)

	ipt := defaultInput()
	ipt.MaxLineageBodyMB = 1
	cases := []struct {
		name, contentType, encoding string
		body                        []byte
		status                      int
	}{
		{"content type", "text/plain", "", []byte("hello"), http.StatusUnsupportedMediaType},
		{"encoding", "application/json", "br", []byte("hello"), http.StatusUnsupportedMediaType},
		{"empty", "application/json", "", nil, http.StatusBadRequest},
		{"too large", "application/json", "", bytes.Repeat([]byte("a"), 1<<20+1), http.StatusRequestEntityTooLarge},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := postOpenLineage(ipt, tc.body, tc.contentType, tc.encoding)
			require.Equal(t, tc.status, w.Code)
		})
	}
	require.Zero(t, calls.Load())
}

func TestOpenLineagePropagatesDatawayStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "17")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("downstream busy configured-token"))
	}))
	defer server.Close()
	setOpenLineageTestDataway(t, server.URL)

	w := postOpenLineage(defaultInput(), []byte(`{"eventType":"START"}`), "application/json", "")
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	require.Equal(t, "17", w.Header().Get("Retry-After"))
	require.NotContains(t, w.Body.String(), "configured-token")
}

func TestOpenLineageRedirectIsNotFollowedOrReturned(t *testing.T) {
	var targetCalls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetCalls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"?token=secret", http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	setOpenLineageTestDataway(t, server.URL)

	w := postOpenLineage(defaultInput(), []byte(`{"eventType":"START"}`), "application/json", "")
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	require.Zero(t, targetCalls.Load())
	require.Empty(t, w.Header().Get("Location"))
	require.False(t, strings.Contains(w.Body.String(), "secret"))
}

func TestOpenLineageUnavailableWithoutDataway(t *testing.T) {
	original := config.Cfg.Dataway
	config.Cfg.Dataway = nil
	t.Cleanup(func() { config.Cfg.Dataway = original })

	w := postOpenLineage(defaultInput(), []byte(`{"eventType":"START"}`), "application/json", "")
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	require.Equal(t, "1", w.Header().Get("Retry-After"))
	require.NotContains(t, w.Body.String(), "token")
}

func TestOpenLineageTransportFailureIsRetryable(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	}))
	setOpenLineageTestDataway(t, server.URL)
	server.Close()

	w := postOpenLineage(defaultInput(), []byte(`{"eventType":"START"}`), "application/json", "")
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	require.Equal(t, "1", w.Header().Get("Retry-After"))
	require.NotContains(t, w.Body.String(), "configured-token")
}

func TestOpenLineagePreservesDatawayCachedAcknowledgement(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"error_code":"dataway.cached"}`))
	}))
	defer server.Close()
	setOpenLineageTestDataway(t, server.URL)

	w := postOpenLineage(defaultInput(), []byte(`{"eventType":"START"}`), "application/json", "")
	require.Equal(t, http.StatusOK, w.Code)
	require.JSONEq(t, `{"error_code":"dataway.cached"}`, w.Body.String())
}
