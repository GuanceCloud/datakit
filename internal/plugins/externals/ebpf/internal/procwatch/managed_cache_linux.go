//go:build linux

package procwatch

import (
	"sync"

	"github.com/dgraph-io/ristretto"
)

// Ristretto Close/Clear require exclusion from Get/Set. Keep ownership local
// and make context shutdown safe for consumers finishing their final batch.
type managedCache struct {
	sync.RWMutex
	cache  *ristretto.Cache
	closed bool
}

func newManagedCache(cost, counters int64) *managedCache {
	return &managedCache{cache: newCache(cost, counters)}
}
func (c *managedCache) Get(key interface{}) (interface{}, bool) {
	c.RLock()
	defer c.RUnlock()
	if c.closed {
		return nil, false
	}
	return c.cache.Get(key)
}
func (c *managedCache) Set(key, value interface{}, cost int64) bool {
	c.RLock()
	defer c.RUnlock()
	if c.closed {
		return false
	}
	return c.cache.Set(key, value, cost)
}
func (c *managedCache) Del(key interface{}) {
	c.RLock()
	defer c.RUnlock()
	if !c.closed {
		c.cache.Del(key)
	}
}
func (c *managedCache) Wait() {
	c.RLock()
	defer c.RUnlock()
	if !c.closed {
		c.cache.Wait()
	}
}
func (c *managedCache) Close() {
	c.Lock()
	defer c.Unlock()
	if !c.closed {
		c.cache.Close()
		c.closed = true
	}
}
