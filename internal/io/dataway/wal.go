// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package dataway

import (
	"errors"
	"path/filepath"
	"time"

	"github.com/GuanceCloud/cliutils/diskcache"
	"github.com/GuanceCloud/cliutils/point"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io/compact"
)

var defaultRotateAt = 3 * time.Second

type Cache interface {
	// NOTE: reuse callback in diskcache to keep interface ok
	// it's better to define Get as
	//   Get() []byte
	BufCallbackGet(diskcache.BufFunc, diskcache.Fn) error
	Put([]byte) error
	Size() int64
	Close() error
}

type WALConf struct {
	MaxCapacityGB float64 `toml:"max_capacity_gb"`
	Path          string  `toml:"path,omitempty"`

	NoPos           bool          `toml:"no_pos"`
	PosDumpAt       int           `toml:"pos_dump_at"`
	PosDumpInterval time.Duration `toml:"pos_dump_interval"`

	FailCacheCleanInterval time.Duration `toml:"fail_cache_clean_interval"`

	NoDropCategories []string `toml:"no_drop_categories"`
	Workers          int      `toml:"workers"`
	MemCap           int      `toml:"mem_cap,omitempty"`
}

type WALQueue struct {
	disk      Cache
	mem       chan *compact.Body
	diskReady chan struct{}
	dw        *Dataway // back-ref to dataway configures
	noDrop    bool
}

func NewWAL(dw *Dataway, c Cache) *WALQueue {
	q := &WALQueue{
		disk:      c,
		dw:        dw,
		diskReady: make(chan struct{}, 1),
	}

	if dw.WAL.Workers <= 0 {
		dw.WAL.Workers = 1 // set minimal worker, or no flush worker running.
	}

	// TIPS: set mem_cap = -1 to disable mem-queue
	if dw.WAL.MemCap != -1 && dw.WAL.Workers > 0 {
		dw.WAL.MemCap = dw.WAL.Workers
	}

	if dw.WAL.MemCap >= 0 {
		l.Infof("set wal mem queue cap to %d", dw.WAL.MemCap)
		q.mem = make(chan *compact.Body, dw.WAL.MemCap)
	}

	// Check persisted data at startup, even when no new producer writes arrive.
	q.wakeDiskReader()
	return q
}

// Coalesce notifications; a successful reader hands off to the next worker.
func (q *WALQueue) wakeDiskReader() {
	select {
	case q.diskReady <- struct{}{}:
	default:
	}
}

// Put put a ready-to-send Dataway body to the send queue.
func (q *WALQueue) Put(b *compact.Body) error {
	// A waiting consumer may flush and recycle b as soon as the send succeeds.
	category, points := b.Cat().Alias(), float64(b.Npts())
	select {
	case q.mem <- b: // @b will reuse by flush worker
		walPointCounterVec.WithLabelValues(category, "M").Add(points)
		return nil
	default: // pass: put b into disk WAL
	}

	putStatus := ""

	l.Debugf("dump body %s to disk queue", b)

	defer func() {
		if putStatus != "" {
			walPointCounterVec.WithLabelValues(b.Cat().Alias(), putStatus).Add(float64(b.Npts()))
		}
		compact.PutBody(b) // b has dump to disk, do not used any more.
	}()

	if x, err := b.Dump(); err != nil {
		putStatus = "drop"
		return err
	} else {
		retried := 0
	__retry:
		if err := q.disk.Put(x); err != nil {
			if errors.Is(err, diskcache.ErrCacheFull) && q.noDrop {
				timer := time.NewTimer(time.Second)
				select {
				case <-timer.C:
				case <-datakit.Exit.Wait():
					timer.Stop()
					putStatus = "drop"
					return err
				}
				retried++
				goto __retry
			} else {
				putStatus = "drop"
			}

			return err
		} else {
			q.wakeDiskReader()
			if retried > 0 {
				l.Warnf("WAL retried %d times", retried)
				walPutRetriedVec.WithLabelValues(b.Cat().Alias()).Observe(float64(retried))
			}

			// NOTE: do not set putStatus here, we'll update walPointCounterVec during Get().
			return nil
		}
	}
}

// Get fetch a ready-to-send Dataway body from the send queue.
func (q *WALQueue) Get(opts ...compact.BodyOpt) (*compact.Body, error) {
	select {
	case b := <-q.mem:
		// fast path: we get body from WAL.mem
		return b, nil // NOTE: no opts are applied to @b if comes from channel
	default: // pass: then read from disk queue.
	}
	return q.getDisk(opts...)
}

// Separate disk reads so an arriving memory stream cannot consume a disk wakeup.
func (q *WALQueue) getDisk(opts ...compact.BodyOpt) (*compact.Body, error) {
	var b *compact.Body
	// slow path: we try get body from WAL.disk
	defer func() {
		if b != nil {
			if len(b.Buf()) == 0 { // no data read from disk
				compact.PutBody(b)
			} else {
				// Update the metric within Get,because after datakit start, there may be old
				// cached data in WAL.disk, we'd add them to current running datakit's metric.
				walPointCounterVec.WithLabelValues(b.Cat().Alias(), "D").Add(float64(b.Npts()))
			}
		}
	}()

	var raw []byte
	if err := q.disk.BufCallbackGet(
		func() []byte {
			b = compact.GetNewBufferBody(opts...) // delay get new buffer
			return b.MarshalBuf
		},
		func(x []byte) error {
			raw = x
			// ASAP ok on Get: we should not occupy the Get lock here, and other flush workers
			// need to read next raw body.
			return nil
		}); err != nil {
		if errors.Is(err, diskcache.ErrNoData) {
			return nil, nil
		}

		l.Errorf("BufCallbackGet: %s", err)
		return nil, err
	}

	if len(raw) == 0 || b == nil { // no job available
		l.Debug("no data available")
		return nil, nil
	}

	l.Debugf("from queue get %d bytes", len(raw))

	if err := b.LoadCache(raw); err != nil {
		return nil, err
	}

	b.From = compact.WalFromDisk
	b.Gzon = compact.IsGzip(b.Buf())
	q.wakeDiskReader()

	return b, nil
}

type walBodyCallback func(*compact.Body) error

// DiskGet will fallback if callback failed.
func (q *WALQueue) DiskGet(fn walBodyCallback, opts ...compact.BodyOpt) error {
	var b *compact.Body

	if err := q.disk.BufCallbackGet(
		func() []byte {
			b = compact.GetNewBufferBody(opts...)
			return b.MarshalBuf
		},

		func(x []byte) error {
			if len(x) == 0 {
				return nil
			}

			if b == nil {
				return nil
			}

			if err := b.LoadCache(x); err != nil {
				l.Warnf("load cache failed: %s, ignored", err)
				return nil
			}

			b.From = compact.WalFromDisk
			b.Gzon = compact.IsGzip(b.Buf())
			if err := fn(b); err != nil {
				l.Debugf("walBodyCallback: %s, will retry", err)
				return err
			} else {
				return nil
			}
		}); err != nil {
		if errors.Is(err, diskcache.ErrNoData) {
			return nil
		} else {
			return err
		}
	}

	return nil
}

func (dw *Dataway) doSetupWAL(opts ...diskcache.CacheOption) (*WALQueue, error) {
	dc, err := diskcache.Open(opts...)
	if err != nil {
		return nil, err
	}

	return NewWAL(dw, dc), nil
}

func (dw *Dataway) setupWAL() error {
	for _, cat := range point.AllCategories() {
		if cat == point.DialTesting {
			l.Info("ignore WAL on dial-testing")
			continue
		}

		cacheDir := filepath.Join(dw.WAL.Path, cat.String())
		opts := []diskcache.CacheOption{
			diskcache.WithPath(cacheDir),

			diskcache.WithNoPos(dw.WAL.NoPos),
			// diskcache.WithPosUpdate(dw.WAL.PosDumpAt, dw.WAL.PosDumpInterval),

			diskcache.WithNoLock(datakit.Docker),
			diskcache.WithWakeup(defaultRotateAt), // short wakeup on WAL queue
		}

		switch cat { // nolint:exhaustive
		case point.Object, point.CustomObject:
			opts = append(opts,
				// 128MiB: object do not need too much capacity
				diskcache.WithCapacity(128*(1<<20)),
			)
		default:
			opts = append(opts,
				diskcache.WithCapacity(int64(dw.WAL.MaxCapacityGB*float64(1<<30))),
			)
		}

		if dw.isNoDropWAL(cat) {
			opts = append(opts,
				diskcache.WithNoDrop(true), // no-drop any data if cache full.
			)
		} else {
			opts = append(opts,
				diskcache.WithFILODrop(true), // drop new data if cache full, no matter normal WAL or fail-cache WAL.
			)
		}

		if wal, err := dw.doSetupWAL(opts...); err != nil {
			l.Errorf("NewWALCache %s with capacity %f GB: %s", cacheDir, dw.WAL.MaxCapacityGB, err.Error())
			return err
		} else {
			wal.noDrop = dw.isNoDropWAL(cat)
			dw.walq[cat] = wal
			l.Infof("diskcache.New on %q ok(%+#v)", cat.Alias(), wal)
		}
	}

	// setup fail-cache
	if wal, err := dw.doSetupWAL(
		diskcache.WithPath(filepath.Join(dw.WAL.Path, "fc")),
		diskcache.WithFILODrop(true), // under fail-cache, still drop data if WAL disk full(no matter which category)
		diskcache.WithNoLock(datakit.Docker),

		diskcache.WithWakeup(defaultRotateAt),
		diskcache.WithCapacity(int64(dw.WAL.MaxCapacityGB*float64(1<<30)))); err != nil {
		return err
	} else {
		dw.walFail = wal
	}
	return nil
}

func (dw *Dataway) isNoDropWAL(cat point.Category) bool {
	if dw.WAL == nil { // all categories are drop if WAL full.
		return false
	}

	for _, c := range dw.WAL.NoDropCategories {
		if c == cat.Alias() {
			return true
		}
	}

	return false
}
