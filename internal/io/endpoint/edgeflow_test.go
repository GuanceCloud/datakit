// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package endpoint

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/metrics"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
)

func TestEdgeFlowHash(t *testing.T) {
	for _, tc := range []struct {
		key        string
		hash, slot uint64
	}{
		{"", 0xcbf29ce484222325, 805}, {"a", 0xaf63dc4c8601ec8c, 140}, {"foobar", 0x85944171f73967e8, 1000},
	} {
		h := edgeFlowHash(tc.key)
		require.Equal(t, tc.hash, h)
		require.Equal(t, tc.slot, h%1024)
	}
}

func TestEdgeFlowDelivery(t *testing.T) {
	const writePath = "/v1/write/logging"
	var disconnect atomic.Bool
	var shortResponse atomic.Bool
	var directWrites atomic.Int32
	var seedWrites atomic.Int32
	var revision atomic.Int32
	revision.Store(1)
	var conditional atomic.Int32
	var directID, seedID atomic.Value
	owner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/node/healthz" {
			assert.Empty(t, req.URL.RawQuery)
			return
		}
		directWrites.Add(1)
		directID.Store(req.Header.Get("X-Pkg-Id"))
		assert.Equal(t, "token=test&x=1", req.URL.RawQuery)
		data, err := io.ReadAll(req.Body)
		assert.NoError(t, err)
		assert.Equal(t, "payload", string(data))
		assert.Equal(t, "1", req.Header.Get(epochHeader))
		if shortResponse.Load() {
			w.Header().Set("Content-Length", "20")
			_, _ = io.WriteString(w, "{")
			return
		}
		if disconnect.Load() {
			conn, _, err := w.(http.Hijacker).Hijack()
			if assert.NoError(t, err) {
				_ = conn.Close()
			}
			return
		}
		if req.URL.Path == datakit.TailSampling {
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer owner.Close()
	seed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		assert.Equal(t, "test", req.URL.Query().Get("token"))
		if req.URL.Path == topologyPath {
			rev := revision.Load()
			etag := fmt.Sprintf("\"%d\"", rev)
			w.Header().Set("ETag", etag)
			if req.Header.Get("If-None-Match") == etag {
				conditional.Add(1)
				w.WriteHeader(http.StatusNotModified)
				return
			}
			if rev == 2 {
				_, _ = io.WriteString(w, `{"cluster_enabled":false,"epoch":2}`)
			} else {
				_, _ = fmt.Fprintf(w, `{"cluster_enabled":true,"epoch":1,"slots":2,"slot_hash":"fnv1a64","nodes":[{"advertise_url":%q},{"advertise_url":"http://127.0.0.1:0"}],"slot_owners":[0,1]}`, owner.URL+"/node/")
			}
			return
		}
		w.Header().Set(epochHeader, fmt.Sprint(revision.Load()))
		if req.URL.Path == datakit.DatakitPull {
			w.Header().Set("X-EdgeFlow-Topology-Stale", "true")
		}
		data, err := io.ReadAll(req.Body)
		assert.NoError(t, err)
		if req.Method == http.MethodPost {
			assert.Equal(t, "payload", string(data))
		}
		seedID.Store(req.Header.Get("X-Pkg-Id"))
		seedWrites.Add(1)
	}))
	defer seed.Close()

	ep, err := NewEndpoint(seed.URL+"?token=test&x=1", WithAPIs([]string{writePath, datakit.DatakitPull, datakit.TailSampling, datakit.TailSamplingV2, datakit.TailSamplingConfig}))
	require.NoError(t, err)
	WithEdgeFlowRouting(true, time.Hour, time.Second)(ep)
	r := ep.edgeflow
	// Exercise discovery and probing deterministically before starting the periodic worker.
	topologyURL := seed.URL + topologyPath + "?token=test&x=1"
	r.refresh(t.Context(), topologyURL, ep.SendReqNoRedirect)
	write := func(path, header, key string) error {
		_, _, err := ep.WriteAggrData(&AggrData{API: path, Body: []byte("payload"), Headers: map[string]string{header: key}})
		return err
	}
	require.NoError(t, write(writePath, "Guance-Pick-Key", "a"))
	r.probe(t.Context(), ep.SendReqNoRedirect)
	require.Eventually(t, func() bool { node, _ := r.target("a"); return node != nil }, 2*time.Second, 5*time.Millisecond)
	require.NoError(t, write(writePath, "X-EdgeFlow-Pick-Key", "  a  "))
	require.NoError(t, write(datakit.TailSamplingV2, "Guance-Pick-Key", "a"))
	logs := captureUploadLogs(t)
	require.ErrorIs(t, write(datakit.TailSampling, "Guance-Pick-Key", "a"), ErrWritePoints4XX)
	assert.Contains(t, logs.String(), owner.Listener.Addr().String())
	require.EqualValues(t, 3, directWrites.Load())
	require.EqualValues(t, 1, seedWrites.Load())
	require.NoError(t, write(writePath, "Guance-Pick-Key", ""))
	require.NoError(t, write(writePath, "Guance-Pick-Key", "b")) // slot 1 has an unreachable owner
	require.NoError(t, write(datakit.TailSamplingConfig, "Guance-Pick-Key", "a"))
	require.EqualValues(t, 4, seedWrites.Load())

	MetricsReset()
	t.Cleanup(MetricsReset)
	disconnect.Store(true)
	for i := range 3 {
		shortResponse.Store(i == 0)
		require.NoError(t, write(writePath, "Guance-Pick-Key", "a"))
		require.Equal(t, directID.Load(), seedID.Load())
	}
	require.EqualValues(t, 6, directWrites.Load())
	require.EqualValues(t, 7, seedWrites.Load())
	registry := prometheus.NewRegistry()
	registry.MustRegister(uploadRequests, httpRetry)
	families, err := registry.Gather()
	require.NoError(t, err)
	for result, want := range map[string]float64{"read_error": 1, "network_error": 2, "accepted": 3} {
		got := metrics.GetMetricOnLabels(families, "datakit_io_upload_requests_total", result)
		assert.Equal(t, want, got.GetCounter().GetValue(), result)
	}
	retries := metrics.GetMetricOnLabels(families, "datakit_io_http_retry_total", writePath, ep.owner, "upload")
	assert.EqualValues(t, 3, retries.GetCounter().GetValue())
	require.NoError(t, write(writePath, "Guance-Pick-Key", "a"))
	require.EqualValues(t, 6, directWrites.Load())

	exit := make(chan any)
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.run(topologyURL, ep.SendReqNoRedirect, exit)
	}()
	defer func() {
		close(exit)
		<-done
	}()
	require.Eventually(t, func() bool { return conditional.Load() > 0 }, 2*time.Second, 5*time.Millisecond)
	revision.Store(2)
	_, err = ep.DatakitPull("test=1")
	require.NoError(t, err)
	require.Eventually(t, func() bool { node, epoch := r.target("a"); return node == nil && epoch == 2 }, 2*time.Second, 5*time.Millisecond)
	require.NoError(t, write(datakit.TailSamplingV2, "Guance-Pick-Key", "a"))
	require.EqualValues(t, 6, directWrites.Load())
}

func TestEdgeFlowRoutesToNewOwnerAfterScaleOut(t *testing.T) {
	var epoch atomic.Int32
	epoch.Store(1)
	newOwner := func(name string) *httptest.Server {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /healthz", func(http.ResponseWriter, *http.Request) {})
		mux.HandleFunc("POST "+datakit.TailSamplingV2, func(w http.ResponseWriter, req *http.Request) {
			assert.Equal(t, "42", req.Header.Get("Guance-Pick-Key"))
			w.Header().Set(epochHeader, fmt.Sprint(epoch.Load()))
			w.Header().Set("X-Test-Owner", name)
		})
		srv := httptest.NewServer(mux)
		t.Cleanup(srv.Close)
		return srv
	}
	a, b := newOwner("A"), newOwner("B")
	seed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != topologyPath {
			http.NotFound(w, req)
			return
		}
		if epoch.Load() == 1 {
			_, _ = fmt.Fprintf(w, `{"cluster_enabled":true,"epoch":1,"slots":2,"slot_hash":"fnv1a64","nodes":[{"advertise_url":%q}],"slot_owners":[0,0]}`, a.URL)
		} else {
			// Pick key "42" belongs to slot 1.
			_, _ = fmt.Fprintf(w, `{"cluster_enabled":true,"epoch":2,"slots":2,"slot_hash":"fnv1a64","nodes":[{"advertise_url":%q},{"advertise_url":%q}],"slot_owners":[0,1]}`, a.URL, b.URL)
		}
	}))
	defer seed.Close()

	ep, err := NewEndpoint(seed.URL, WithAPIs([]string{datakit.TailSamplingV2}))
	require.NoError(t, err)
	defer ep.CloseIdleConnections()
	WithEdgeFlowRouting(true, time.Hour, time.Second)(ep)
	stop, done := make(chan any), make(chan struct{})
	go func() {
		defer close(done)
		ep.edgeflow.run(seed.URL+topologyPath, ep.SendReqNoRedirect, stop)
	}()
	defer func() {
		close(stop)
		<-done
	}()

	waitForOwner := func(address string) {
		require.Eventually(t, func() bool {
			node, _ := ep.edgeflow.target("42")
			return node != nil && node.url.String() == address
		}, 5*time.Second, 10*time.Millisecond)
	}
	write := func() string {
		resp, _, err := ep.WriteAggrData(&AggrData{
			API:     datakit.TailSamplingV2,
			Body:    []byte("payload"),
			Headers: map[string]string{"Guance-Pick-Key": "42"},
		})
		require.NoError(t, err)
		return resp.Header.Get("X-Test-Owner")
	}
	waitForOwner(a.URL)
	epoch.Store(2)
	require.Equal(t, "A", write()) // A's response advertises the new epoch.
	waitForOwner(b.URL)
	require.Equal(t, "B", write())
}

func TestEdgeFlowRejectsMalformedTopology(t *testing.T) {
	for _, tc := range []struct {
		addr  string
		owner int
	}{
		{"https://u@node.test", 0}, {"http://node.test?token=x", 0},
		{"http://node.test/#fragment", 0}, {"file:///node", 0}, {"http://node.test", 1},
	} {
		r := &edgeFlowRouter{epoch: 1}
		r.refresh(t.Context(), "http://seed.test"+topologyPath, func(*http.Request) (*http.Response, error) {
			body := fmt.Sprintf(`{"cluster_enabled":true,"epoch":2,"slots":1,"slot_hash":"fnv1a64","nodes":[{"advertise_url":%q}],"slot_owners":[%d]}`, tc.addr, tc.owner)
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
		})
		node, epoch := r.target("a")
		require.Nil(t, node)
		require.EqualValues(t, 1, epoch)
	}
}
