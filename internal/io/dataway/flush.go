// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package dataway

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/GuanceCloud/cliutils/diskcache"
	"github.com/GuanceCloud/cliutils/point"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/goroutine"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io/compact"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io/endpoint"
)

type flusher struct {
	cat  point.Category
	wal  *WALQueue
	dw   *Dataway // refer to dataway instance
	idx  int
	exit <-chan interface{}
}

// StartFlushWorkers init wal-queue on each category.
func (dw *Dataway) StartFlushWorkers() error {
	if err := dw.setupWAL(); err != nil {
		return err
	}

	// start wal-queue flush workers on each category
	for cat := range dw.walq {
		n := dw.WAL.Workers
		// nolint: exhaustive
		switch cat { // some category do not need much workers
		case point.Metric,
			point.Network,
			point.Logging,
			point.Tracing,
			point.RUM:

		case point.DialTesting:
			n = 0 // dial-testing are direct to point.DynamicDWCategory
		default:
			n = 1
		}

		l.Infof("start %d flush workers on %s...", n, cat.Alias())
		dw.startFlushWorkers(cat, n, datakit.Exit.Wait())
	}

	return nil
}

func (dw *Dataway) startFlushWorkers(cat point.Category, n int, exit <-chan interface{}) *goroutine.Group {
	dwFlusher := goroutine.G("dw-flusher/" + cat.Alias())
	closer := goroutine.G("dw-flusher-close/" + cat.Alias())
	for i := 0; i < n; i++ {
		dwFlusher.Go(func(_ context.Context) error {
			f := dw.newFlusher(cat)
			f.idx = i
			f.exit = exit
			f.start()
			return nil
		})
	}
	closer.Go(func(_ context.Context) error {
		// A worker callback can run again after a recovered panic. Only Wait
		// includes these retries and guarantees that no consumer still owns WAL.
		if err := dwFlusher.Wait(); err != nil {
			l.Warnf("flush workers on %s stopped: %s", cat.Alias(), err)
		}
		return dw.walq[cat].disk.Close()
	})
	return closer
}

func (dw *Dataway) newFlusher(cat point.Category) *flusher {
	return &flusher{
		cat:  cat,
		wal:  dw.walq[cat],
		dw:   dw,
		exit: datakit.Exit.Wait(),
	}
}

func (dw *Dataway) enqueueBody(w *compact.Writer, b *compact.Body) error {
	q := dw.walq[w.Category]
	if q == nil {
		return fmt.Errorf("WAL on %s not set, should not been here", w.Category)
	}

	l.Debugf("walq pub %s to %s(q: %+#v)", b, w.Category, q)

	walQueueMemLenVec.WithLabelValues(w.Category.Alias()).Set(float64(len(q.mem)))

	return q.Put(b)
}

func (f *flusher) start() {
	cleanFailCacheTick := time.NewTicker(f.dw.WAL.FailCacheCleanInterval)
	defer cleanFailCacheTick.Stop()
	// A write may not be readable until diskcache rotates its current file.
	// Keep periodic reads for this case, while memory arrivals wake immediately.
	diskRetryTick := time.NewTicker(time.Second)
	defer diskRetryTick.Stop()

	l.Infof("flushWorker on %s starting...", f.cat.Alias())

	caller := f.cat.String() + "_flusher"

	for {
		var b *compact.Body
		select {
		case <-f.exit:
			l.Infof("dataway flush worker(%dth) on %s exit", f.idx, f.cat.Alias())
			return

		case <-cleanFailCacheTick.C:
			// try clean fail-cached data if any
			if err := f.cleanFailCache(); err != nil {
				l.Debugf("cleanFailCache: %s, will retry", err)
			}
			continue

		case b = <-f.wal.mem:
		case <-f.wal.diskReady:
		case <-diskRetryTick.C:
		}

		if b == nil {
			var err error
			b, err = f.wal.getDisk(compact.WithNewBuffer(f.dw.MaxRawBodySize), compact.WithCaller(caller))
			if err != nil {
				l.Warnf("Get() from wal-queue: %s, ignored", err)
			}
		}

		if b != nil {
			l.Debugf("walq get on %s, got body %s(from %s) payload", f.cat, b, b.From)

			if err := f.do(b); err != nil {
				l.Warnf("do: %s, b: %s, ignored", err, b)
			}
		}
	}
}

func (f *flusher) do(b *compact.Body, opts ...compact.WriteOption) error {
	w := compact.GetWriter(
		compact.WithHTTPEncoding(b.Enc()),
		compact.WithCompression(f.dw.compression),
		compact.WithCacheAll(true), // cache all data into fail-cache
		compact.WithCategory(b.Cat()),
	)
	defer compact.PutWriter(w)

	return f.dw.doFlush(w, b, opts...)
}

func (dw *Dataway) doFlush(w *compact.Writer, b *compact.Body, opts ...compact.WriteOption) error {
	for _, opt := range opts {
		opt(w)
	}

	// Append extra headers if exist.
	//
	// These headers comes from fail-cache, so we reuse them, it's import for sinked body.
	for _, h := range b.GetHeaders() {
		if strings.EqualFold(h.Key, "Content-Encoding") {
			continue
		}
		compact.WithHTTPHeader(h.Key, h.Value)(w)
	}

	defer func() {
		isGzip := "F"
		if b.ContentEncoding() == compact.CompressionGzip {
			isGzip = "T"
		}
		compression := b.ContentEncoding().String()
		if compression == "" {
			compression = "unknown"
		}
		// NOTE: for multiple dw.eps, here only 1 flush metric.
		walWorkerFlush.WithLabelValues(
			b.Cat().Alias(),
			isGzip,
			b.From.String()).Observe(float64(len(b.Buf())))
		walWorkerFlushByCompression.WithLabelValues(
			b.Cat().Alias(),
			compression,
			b.From.String()).Observe(float64(len(b.Buf())))

		// b always comes from pool, no matter from disk queue or mem queue.
		l.Debugf("put back %s", b)
		compact.PutBody(b)
	}()

	// drop expired packages
	if b.Expired(dw.DropExpiredPackageAt) {
		l.RLWarnf(1, "drop expired package %s", b)
		flushDroppedPackageVec.WithLabelValues(b.Cat().String()).Inc()
		writeDropPointsCounterVec.WithLabelValues(b.Cat().String(), "expired").Add(float64(b.Npts()))
		return nil
	}

	for _, ep := range dw.eps {
		if err := dw.writePointData(ep, w, b); err != nil {
			// 4xx error do not cache data.
			if errors.Is(err, endpoint.ErrWritePoints4XX) {
				writeDropPointsCounterVec.WithLabelValues(w.Category.String(), err.Error()).Add(float64(b.Npts()))
				continue // current endpoint POST 4xx ignored, but other endpoint maybe ok.
			}

			// Dirty request data(e.g. bad HTTP header) should be dropped directly.
			if errors.Is(err, endpoint.ErrDirtyUpload) {
				writeDropPointsCounterVec.WithLabelValues(w.Category.String(), endpoint.ErrDirtyUpload.Error()).Add(float64(b.Npts()))
				l.Debugf("drop %d pts on %s due to dirty upload request: %s", b.Npts(), w.Category, err)
				continue
			}

			// The endpoint logs the classified response with a rate limit.
			l.Debugf("writePointData: %s", err)

			// For a exist failed-cache, we do not need to re-cache it.
			// and make it fail, the diskcache will rollback and Get() the same data again.
			if w.CacheClean {
				return fmt.Errorf("clean fail-cache failed: %w", err)
			}

			//nolint:exhaustive
			switch b.Cat() {
			case point.Metric, // these categories are not default cached.
				point.MetricDeprecated,
				point.Object,
				point.ObjectChange, // Deprecated.
				point.CustomObject,
				point.DynamicDWCategory:

				if !w.CacheAll {
					writeDropPointsCounterVec.WithLabelValues(b.Cat().String(), "not_cached").Add(float64(b.Npts()))
					l.RLWarnf(1, "drop %d pts on %s, not cached", b.Npts(), b.Cat())
					continue
				}

			default: // other categories are default cached.
			}

			if err := dw.dumpFailCache(b); err != nil {
				reason := "fail_cache_write"
				if errors.Is(err, diskcache.ErrCacheFull) {
					reason = "fail_cache_full"
				}
				writeDropPointsCounterVec.WithLabelValues(b.Cat().String(), reason).Add(float64(b.Npts()))
				l.RLErrorf(1, "drop %d pts on %s: %s", b.Npts(), b.Cat(), reason)
			} else {
				l.Debugf("dumping %q to failcache ok", b)
			}
		}
	}

	return nil
}

func (dw *Dataway) dumpFailCache(b *compact.Body) error {
	if dw.walFail == nil || dw.walFail.disk == nil {
		return fmt.Errorf("fail-cache is not initialized")
	}
	b.PersistContentEncoding()
	if x, err := b.Dump(); err != nil {
		return err
	} else {
		return dw.walFail.disk.Put(x) // directly put dumpped body to disk-queue, not mem-queue.
	}
}

func (f *flusher) cleanFailCache() error {
	return f.dw.walFail.DiskGet(
		func(b *compact.Body) error {
			l.Debugf("clean body %s", b)

			var ( // @b will reset within f.do(), pre-fetch it's meta for metric update.
				cat  = b.Cat()
				size = len(b.Buf())
			)

			if err := f.do(b, compact.WithCacheClean(true), compact.WithHTTPHeader("X-Fail-Cache-Retry", "1")); err != nil {
				if errors.Is(err, endpoint.ErrDirtyUpload) {
					l.Debugf("drop dirty fail-cache body %s: %s", b, err)
					return nil
				}

				l.Debugf("cleaning body failed: %s", err)
				return err
			}

			l.Debugf("cleaning body ok: %s", b)

			// only update metric on clean-ok
			flushFailCacheVec.WithLabelValues(cat.Alias()).Observe(float64(size))
			return nil
		},
		compact.WithNewBuffer(f.dw.MaxRawBodySize),
		compact.WithCaller("cleanFailCache"))
}
