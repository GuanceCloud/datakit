// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package container

import (
	"context"
	"hash/crc32"
	"sync"
	"time"

	"github.com/hashicorp/golang-lru/v2/simplelru"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"golang.org/x/time/rate"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	typedcorev1 "k8s.io/client-go/kubernetes/typed/core/v1"
)

const (
	cloudNodeCapacityCacheSize = 4096
	cloudNodeCapacityTTL       = 5 * time.Minute
	cloudNodeCapacityErrorTTL  = 30 * time.Second
	cloudNodeCapacityTimeout   = 5 * time.Second
)

type cloudNodeCapacity struct {
	cpu    int64
	memory int64
}

type cloudNodeCapacityEntry struct {
	capacity cloudNodeCapacity
	expires  time.Time
}

// The cache is shared by metric and object collection. Failed lookups are
// cached briefly so a missing Node or denied permission cannot cause one API
// request per container. Expired capacity is never reused after a failed GET.
type cloudNodeCapacityCache struct {
	nodes typedcorev1.NodeInterface
	now   func() time.Time
	stop  <-chan interface{}

	mu      sync.Mutex
	entries *simplelru.LRU[string, cloudNodeCapacityEntry]
	// A fixed set of load locks coalesces misses without retaining a lock for
	// every node ever observed. Cache hits never acquire these locks.
	loads    [64]sync.Mutex
	warnings *rate.Limiter
}

func newCloudNodeCapacityCache(nodes typedcorev1.NodeInterface) (*cloudNodeCapacityCache, error) {
	entries, err := simplelru.NewLRU[string, cloudNodeCapacityEntry](cloudNodeCapacityCacheSize, nil)
	if err != nil {
		return nil, err
	}
	return &cloudNodeCapacityCache{
		nodes:    nodes,
		now:      time.Now,
		stop:     datakit.Exit.Wait(),
		entries:  entries,
		warnings: rate.NewLimiter(rate.Every(time.Minute), 1),
	}, nil
}

func (c *cloudNodeCapacityCache) cached(name string) (cloudNodeCapacity, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries.Get(name)
	if ok && c.now().Before(entry.expires) {
		return entry.capacity, true
	}
	return cloudNodeCapacity{}, false
}

func (c *cloudNodeCapacityCache) get(ctx context.Context, name string) cloudNodeCapacity {
	if c == nil || name == "" || c.stopped(ctx) {
		return cloudNodeCapacity{}
	}
	if capacity, ok := c.cached(name); ok {
		return capacity
	}
	load := &c.loads[crc32.ChecksumIEEE([]byte(name))%uint32(len(c.loads))]
	load.Lock()
	defer load.Unlock()
	if c.stopped(ctx) {
		return cloudNodeCapacity{}
	}
	if capacity, ok := c.cached(name); ok {
		return capacity
	}
	requestCtx, cancel := context.WithTimeout(ctx, cloudNodeCapacityTimeout)
	// Only cache misses start a watcher. The request owns and joins it, so
	// neither successful lookups nor shutdown can leave a goroutine behind.
	var watcher sync.WaitGroup
	watcher.Go(func() {
		select {
		case <-c.stop:
			cancel()
		case <-requestCtx.Done():
		}
	})
	defer func() {
		cancel()
		watcher.Wait()
	}()
	node, err := c.nodes.Get(requestCtx, name, metav1.GetOptions{})
	if c.stopped(ctx) {
		return cloudNodeCapacity{}
	}
	var capacity cloudNodeCapacity
	ttl := cloudNodeCapacityTTL
	if err != nil {
		ttl = cloudNodeCapacityErrorTTL
		if c.warnings.Allow() {
			l.Warnf("GCP node capacity lookup failed, node=%s, reason=%s", name, apierrors.ReasonForError(err))
		}
	} else {
		capacity.cpu = positiveCapacity(node.Status.Capacity[corev1.ResourceCPU])
		capacity.memory = positiveCapacity(node.Status.Capacity[corev1.ResourceMemory])
	}
	c.mu.Lock()
	c.entries.Add(name, cloudNodeCapacityEntry{capacity: capacity, expires: c.now().Add(ttl)})
	c.mu.Unlock()
	return capacity
}

func (c *cloudNodeCapacityCache) stopped(ctx context.Context) bool {
	if ctx.Err() != nil {
		return true
	}
	select {
	case <-c.stop:
		return true
	default:
		return false
	}
}

// Reject zero, negative, fractional and overflowing quantities independently.
// CPU capacity counts logical CPUs; memory capacity counts whole bytes.
func positiveCapacity(quantity resource.Quantity) int64 {
	value := quantity.Value()
	if value <= 0 || quantity.Cmp(*resource.NewQuantity(value, resource.DecimalSI)) != 0 {
		return 0
	}
	return value
}
