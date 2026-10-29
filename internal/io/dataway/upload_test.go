// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package dataway

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils"
	"github.com/GuanceCloud/cliutils/diskcache"
	"github.com/GuanceCloud/cliutils/point"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io/compact"
)

func TestUploadFailCache(t *testing.T) {
	for _, scenario := range []string{"html", "429", "408", "307", "truncated", "body_timeout", "disconnect", "503_then_html", "503_then_429"} {
		for _, cat := range []point.Category{point.Logging, point.Metric, point.Tracing, point.CustomObject} {
			t.Run(scenario+"/"+cat.String(), func(t *testing.T) {
				var mu sync.Mutex
				recovered := false
				var bodies [][]byte
				var ids []string
				delivered := 0
				ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					body, err := io.ReadAll(r.Body)
					assert.NoError(t, err)
					mu.Lock()
					defer mu.Unlock()
					bodies = append(bodies, body)
					ids = append(ids, r.Header.Get("X-Pkg-Id"))
					if recovered {
						delivered += 25
						return
					}
					if strings.HasPrefix(scenario, "503_then_") && len(bodies) == 1 {
						w.WriteHeader(503)
						return
					}
					switch scenario {
					case "html", "503_then_html":
						w.Header().Set("Content-Type", "text/html")
						_, _ = io.WriteString(w, "<html>blocked</html>")
					case "429", "503_then_429":
						w.WriteHeader(429)
					case "408":
						w.WriteHeader(408)
					case "307":
						w.WriteHeader(307)
					case "truncated":
						w.Header().Set("Content-Length", "100")
						_, _ = io.WriteString(w, "x")
					case "body_timeout":
						w.Header().Set("Content-Length", "100")
						w.WriteHeader(200)
						w.(http.Flusher).Flush()
						<-r.Context().Done()
					case "disconnect":
						conn, _, err := w.(http.Hijacker).Hijack()
						assert.NoError(t, err)
						_ = conn.Close()
					}
				}))
				defer ts.Close()
				dw := newUploadTestDataway(t, ts.URL)
				require.NoError(t, dw.Write(compact.WithCategory(cat), compact.WithPoints(point.RandPoints(25))))
				f := dw.newFlusher(cat)
				b, err := f.wal.Get(compact.WithNewBuffer(dw.MaxRawBodySize))
				require.NoError(t, err)
				require.NotNil(t, b)
				require.NoError(t, f.do(b))
				dc := dw.walFail.disk.(*diskcache.DiskCache)
				require.NoError(t, dc.Rotate())
				keep := errors.New("keep FC record")
				inspect := func() {
					t.Helper()
					require.ErrorIs(t, dc.BufGet(nil, func([]byte) error { return keep }), keep)
				}
				inspect()
				for i := 0; i < 2; i++ {
					require.Error(t, f.cleanFailCache())
					inspect()
				}
				mu.Lock()
				recovered = true
				mu.Unlock()
				require.NoError(t, f.cleanFailCache())
				require.ErrorIs(t, dc.BufGet(nil, func([]byte) error { return nil }), diskcache.ErrNoData)
				mu.Lock()
				defer mu.Unlock()
				assert.Equal(t, 25, delivered)
				require.Len(t, bodies, 4)
				assert.NotEmpty(t, ids[0])
				for i := 1; i < len(bodies); i++ {
					assert.Equal(t, bodies[0], bodies[i])
					assert.Equal(t, ids[0], ids[i])
				}
			})
		}
	}
}

func newUploadTestDataway(t *testing.T, url string) *Dataway {
	t.Helper()
	dw := NewDefaultDataway()
	dw.WAL.Path = t.TempDir()
	dw.MaxRetryCount = 1
	dw.RetryDelay = 0
	dw.HTTPTimeout = 100 * time.Millisecond
	require.NoError(t, dw.Init(WithURLs(url)))
	require.NoError(t, dw.setupWAL())
	t.Cleanup(func() {
		for _, q := range dw.walq {
			require.NoError(t, q.disk.Close())
		}
		require.NoError(t, dw.walFail.disk.Close())
		for _, ep := range dw.eps {
			ep.CloseIdleConnections()
		}
		metricsReset()
		diskcache.ResetMetrics()
	})
	return dw
}

func TestUploadCacheDropMetrics(t *testing.T) {
	for _, reason := range []string{"fail_cache_full", "fail_cache_write", "expired", "write point 4xx"} {
		t.Run(reason, func(t *testing.T) {
			requests := 0
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests++
				if reason == "write point 4xx" {
					w.WriteHeader(400)
				} else {
					w.WriteHeader(503)
				}
			}))
			defer ts.Close()
			dw := newUploadTestDataway(t, ts.URL)
			if reason == "fail_cache_full" {
				require.NoError(t, dw.walFail.disk.Close())
				dc, err := diskcache.Open(diskcache.WithPath(t.TempDir()), diskcache.WithCapacity(1), diskcache.WithFILODrop(true))
				require.NoError(t, err)
				dw.walFail.disk = dc
			} else if reason == "fail_cache_write" {
				dw.walFail.disk = &failingUploadCache{Cache: dw.walFail.disk}
			}
			b := compact.GetNewBufferBody(compact.WithNewBuffer(dw.MaxRawBodySize))
			b.CacheData = compact.CacheData{Category: int32(point.Logging), PayloadType: int32(point.LineProtocol), Payload: []byte("test value=1i"), Pts: 25, PkgTime: uint32(time.Now().Unix())}
			if reason == "expired" {
				b.PkgTime = uint32(time.Now().Add(-24 * time.Hour).Unix())
			}
			require.NoError(t, dw.newFlusher(point.Logging).do(b))
			reg := prometheus.NewRegistry()
			reg.MustRegister(writeDropPointsCounterVec)
			families, err := reg.Gather()
			require.NoError(t, err)
			require.Len(t, families, 1)
			require.Len(t, families[0].Metric, 1)
			metric := families[0].Metric[0]
			assert.Equal(t, float64(25), metric.GetCounter().GetValue())
			assert.Equal(t, reason, metric.Label[1].GetValue())
			if reason == "expired" {
				assert.Zero(t, requests)
			}
		})
	}
}

func TestUploadNoWALReturnsFailure(t *testing.T) {
	var requests atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if requests.Add(1) == 1 {
			_, _ = io.WriteString(w, "<html>blocked</html>")
		}
	}))
	defer ts.Close()
	dw := newUploadTestDataway(t, ts.URL)
	dw.EnableSinker = true
	dw.GlobalCustomerKeys = []string{"tenant"}
	pts := []*point.Point{
		point.NewPoint("test", point.NewKVs(nil).SetTag("tenant", "a").Set("value", 1)),
		point.NewPoint("test", point.NewKVs(nil).SetTag("tenant", "b").Set("value", 2)),
	}
	err := dw.Write(compact.WithCategory(point.Logging), compact.WithPoints(pts),
		compact.WithNoWAL(true))
	require.ErrorContains(t, err, "invalid_response", "a later successful part must not hide the first failure")
	assert.EqualValues(t, 2, requests.Load())
	assert.Zero(t, dw.walFail.disk.Size(), "NoWAL retains caller-managed retry semantics")
}

type failingUploadCache struct{ Cache }

func (*failingUploadCache) Put([]byte) error { return errors.New("simulated disk write failure") }

func TestFullWALStopsOnExit(t *testing.T) {
	oldExit := datakit.Exit
	datakit.Exit = cliutils.NewSem()
	t.Cleanup(func() { datakit.Exit = oldExit; metricsReset() })
	dc, err := diskcache.Open(diskcache.WithPath(t.TempDir()), diskcache.WithCapacity(1), diskcache.WithNoDrop(true))
	require.NoError(t, err)
	defer dc.Close()
	q := &WALQueue{disk: dc, noDrop: true}
	// Put returns this buffer to the shared pool. Use the normal upload size so
	// later encoders do not reuse a tiny buffer and discard larger points.
	b := compact.GetNewBufferBody(compact.WithNewBuffer(DefaultMaxRawBodySize))
	b.CacheData = compact.CacheData{Category: int32(point.Logging), Payload: []byte("test"), Pts: 1}
	datakit.Exit.Close()
	require.ErrorIs(t, q.Put(b), diskcache.ErrCacheFull)
}
