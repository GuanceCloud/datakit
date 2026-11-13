// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package dataway

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/diskcache"
	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io/compact"
)

type lifecycleCache struct {
	Cache
	panicOnce int32
	closed    int32
	panicked  chan struct{}
}

func (c *lifecycleCache) BufCallbackGet(bfn diskcache.BufFunc, fn diskcache.Fn) error {
	if atomic.CompareAndSwapInt32(&c.panicOnce, 1, 0) {
		close(c.panicked)
		// Fault injection exercises the same panic recovery used by production workers.
		panic(errors.New("test WAL read panic"))
	}
	return c.Cache.BufCallbackGet(bfn, fn)
}

func (c *lifecycleCache) Close() error {
	atomic.AddInt32(&c.closed, 1)
	return c.Cache.Close()
}

func TestFlushWorkerLifecycle(t *testing.T) {
	t.Cleanup(metricsReset)
	t.Cleanup(compact.MetricsReset)
	for _, workers := range []int{1, 2} {
		t.Run(fmt.Sprintf("workers-%d", workers), func(t *testing.T) {
			received, release := make(chan struct{}, 1), make(chan struct{})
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
			dw.WAL.Workers = workers
			dw.WAL.FailCacheCleanInterval = time.Hour
			setFlushTestEndpoint(t, dw, ts.URL+"?token=test-lifecycle")
			dc, err := diskcache.Open(diskcache.WithPath(t.TempDir()), diskcache.WithNoSync(true))
			require.NoError(t, err)
			cache := &lifecycleCache{Cache: dc, panicked: make(chan struct{}), panicOnce: 1}
			dw.walq[point.Metric] = NewWAL(dw, cache)
			exit := make(chan interface{})
			group := dw.startFlushWorkers(point.Metric, workers, exit)
			done := make(chan struct{})
			var waitErr error
			go func() { waitErr = group.Wait(); close(done) }()
			var stopOnce, releaseOnce sync.Once
			stop := func() { stopOnce.Do(func() { close(exit) }) }
			unblock := func() { releaseOnce.Do(func() { close(release) }) }
			defer func() {
				stop()
				unblock()
				select {
				case <-done:
					require.NoError(t, waitErr)
					require.Equal(t, int32(1), atomic.LoadInt32(&cache.closed))
				case <-time.After(3 * time.Second):
					t.Error("worker lifecycle did not finish")
				}
			}()
			select {
			case <-cache.panicked:
			case <-time.After(2 * time.Second):
				t.Fatal("initial WAL read did not exercise recovery")
			}
			pt := point.NewPoint("lifecycle", point.NewKVs(map[string]any{"value": 42}))
			require.NoError(t, dw.Write(compact.WithCategory(point.Metric), compact.WithPoints([]*point.Point{pt})))
			select {
			case <-received:
			case <-time.After(2 * time.Second):
				t.Fatal("worker failed to send after startup or recovery")
			}
			stop()
			select {
			case <-done:
				t.Fatal("queue closed while a worker was still sending")
			case <-time.After(100 * time.Millisecond):
			}
			require.Zero(t, atomic.LoadInt32(&cache.closed), "a recoverable panic must not release queue ownership")
			unblock()
		})
	}
}

func TestWALMemoryOwnership(t *testing.T) {
	t.Cleanup(metricsReset)
	t.Cleanup(compact.MetricsReset)
	dw := NewDefaultDataway()
	dw.WAL.Workers = 1
	q := NewWAL(dw, nil)
	ack := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for b := range q.mem {
			if b.Cat() != point.Metric || b.Npts() != 1 {
				t.Error("body changed before its consumer received it")
			}
			compact.PutBody(b)
			ack <- struct{}{}
		}
	}()
	defer func() { close(q.mem); <-done }()
	for i := 0; i < 1000; i++ {
		b := compact.GetNewBufferBody(compact.WithNewBuffer(128))
		b.Category = int32(point.Metric)
		b.Pts = 1
		require.NoError(t, q.Put(b))
		// Keep the memory queue empty so this test only exercises ownership transfer.
		<-ack
	}
}
