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
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/diskcache"
	uhttp "github.com/GuanceCloud/cliutils/network/http"
	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io/compact"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io/endpoint"
)

// Observe an empty read so wakeup checks do not depend on startup timing.
type emptyObservedCache struct {
	Cache
	empty chan struct{}
	once  sync.Once
}

func (c *emptyObservedCache) BufCallbackGet(bfn diskcache.BufFunc, fn diskcache.Fn) error {
	err := c.Cache.BufCallbackGet(bfn, fn)
	if errors.Is(err, diskcache.ErrNoData) {
		c.once.Do(func() { close(c.empty) })
	}
	return err
}

func TestFlushWakeup(t *testing.T) {
	for _, mode := range []string{"memory", "disk", "backlog", "unrotated"} {
		t.Run(mode, func(t *testing.T) {
			t.Cleanup(metricsReset)
			t.Cleanup(compact.MetricsReset)
			received, release := make(chan struct{}, 2), make(chan struct{})
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if _, err := io.Copy(io.Discard, r.Body); err != nil {
					t.Error(err)
				}
				received <- struct{}{}
				<-release
				w.WriteHeader(http.StatusOK)
			}))
			defer ts.Close()
			dw := NewDefaultDataway()
			dw.WAL.Workers = 2
			dw.WAL.FailCacheCleanInterval = time.Hour
			if mode != "memory" {
				dw.WAL.MemCap = -1
			}
			setFlushTestEndpoint(t, dw, ts.URL+"?token=test-wakeup")
			path := t.TempDir()
			opts := []diskcache.CacheOption{diskcache.WithPath(path), diskcache.WithNoSync(true)}
			if mode == "unrotated" {
				opts = append(opts, diskcache.WithWakeup(100*time.Millisecond))
			} else {
				opts = append(opts, diskcache.WithBatchSize(1))
			}
			dc, err := diskcache.Open(opts...)
			require.NoError(t, err)
			dw.walq[point.Metric] = NewWAL(dw, dc)
			write := func() {
				pt := point.NewPoint("wakeup", point.NewKVs(map[string]any{"value": 42}))
				require.NoError(t, dw.Write(compact.WithCategory(point.Metric), compact.WithPoints([]*point.Point{pt})))
			}
			count := 1
			if mode == "backlog" {
				count = 2
				write()
				write()
				require.NoError(t, dc.Close())
				dc, err = diskcache.Open(opts...)
				require.NoError(t, err)
			}
			cache := &emptyObservedCache{Cache: dc, empty: make(chan struct{})}
			dw.walq[point.Metric] = NewWAL(dw, cache)
			exit := make(chan interface{})
			var workers sync.WaitGroup
			for i := 0; i < dw.WAL.Workers; i++ {
				f := dw.newFlusher(point.Metric)
				f.exit = exit
				workers.Go(f.start)
			}
			defer func() { close(release); close(exit); workers.Wait(); require.NoError(t, dc.Close()) }()
			if mode != "backlog" {
				select {
				case <-cache.empty:
				case <-time.After(3 * time.Second):
					t.Fatal("flusher never observed the empty queue")
				}
				write()
			}
			timeout := 500 * time.Millisecond
			if mode == "unrotated" {
				timeout = 2500 * time.Millisecond
			}
			// Backlog must wake both consumers before either request is allowed to finish.
			for i := 0; i < count; i++ {
				select {
				case <-received:
				case <-time.After(timeout):
					t.Fatal("queued body was not sent in time")
				}
			}
		})
	}
}

func TestFlushLazyBufferFailCache(t *testing.T) {
	for _, cat := range []point.Category{point.Metric, point.KeyEvent, point.SecurityLogging} {
		t.Run(cat.String(), func(t *testing.T) { testFlushFailCache(t, cat) })
	}
}

func testFlushFailCache(t *testing.T, cat point.Category) {
	t.Helper()
	t.Cleanup(metricsReset)
	t.Cleanup(compact.MetricsReset)
	var fail int32 = 1
	wantHeader := "host=application,category=" + cat.String()
	if cat == point.SecurityLogging {
		wantHeader = "host=application,source=beacon_security,category=security_logging"
	}
	received := make(chan []byte, 1)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != cat.URL() {
			t.Errorf("got upload path %q, want %q", r.URL.Path, cat.URL())
		}
		if atomic.LoadInt32(&fail) != 0 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		if r.Header.Get("Content-Encoding") == "gzip" {
			body, err = uhttp.Unzip(body)
			if err != nil {
				t.Error(err)
			}
		}
		if r.URL.Query().Get("token") != "test-replay" || r.Header.Get(HeaderXGlobalTags) != wantHeader {
			t.Error("cache replay changed the token or sink header")
		}
		received <- body
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()
	dw := NewDefaultDataway(WithGlobalTags(map[string]string{"host": "node"}))
	dw.EnableSinker = true
	dw.GlobalCustomerKeys = []string{"category"}
	if cat == point.SecurityLogging {
		dw.GlobalCustomerKeys = append(dw.GlobalCustomerKeys, "source")
	}
	setFlushTestEndpoint(t, dw, ts.URL+"?token=test-replay")
	dc, err := diskcache.Open(diskcache.WithPath(t.TempDir()), diskcache.WithBatchSize(1), diskcache.WithNoSync(true))
	require.NoError(t, err)
	defer func() { require.NoError(t, dc.Close()) }()
	dw.walFail = NewWAL(dw, dc)
	f := dw.newFlusher(cat)
	pt := point.NewPoint("replay", point.NewKVs(map[string]any{"value": 42}).AddTag("host", "application"), point.WithTimestamp(123))
	if cat == point.SecurityLogging {
		pt = point.NewPoint("beacon_security", point.KVs{}.AddTag("host", "application").AddTag("source", "beacon_security").
			AddTag("rule", "sql_injection").
			Add("sink", `{"function":"lookup"}`).
			Add("message", " \n"+`{"rule":"sql\u005finjection","sink":{"function":"lookup"}}`+"\t"))
	}
	require.NoError(t, dw.Write(compact.WithCategory(cat), compact.WithPoints([]*point.Point{pt}),
		compact.WithBodyCallback(func(_ *compact.Writer, b *compact.Body) error { return f.do(b) })))
	require.Greater(t, dc.Size(), int64(0), "failed sends must still enter the failure cache")
	atomic.StoreInt32(&fail, 0)
	require.NoError(t, f.cleanFailCache())
	select {
	case body := <-received:
		dec := point.GetDecoder(point.WithDecEncoding(point.Protobuf))
		defer point.PutDecoder(dec)
		pts, err := dec.Decode(body)
		require.NoError(t, err)
		require.Len(t, pts, 1)
		require.Equal(t, pt.LineProto(), pts[0].LineProto())
		if cat == point.SecurityLogging {
			require.Equal(t, pt.Get("message"), pts[0].Get("message"))
		}
	case <-time.After(time.Second):
		t.Fatal("failed body was not replayed")
	}
}

// The WAL tests need a real HTTP endpoint without process-wide DNS watchers.
func setFlushTestEndpoint(t *testing.T, dw *Dataway, url string) {
	t.Helper()
	ep, err := endpoint.NewEndpoint(url, endpoint.WithAPIs(datawayAPIs),
		endpoint.WithMaxRetryCount(1), endpoint.WithRetryDelay(time.Millisecond))
	require.NoError(t, err)
	t.Cleanup(ep.CloseIdleConnections)
	dw.eps = []*endpoint.EndPoint{ep}
	dw.contentEncoding = point.Protobuf
	require.NoError(t, dw.initCompression())
}
