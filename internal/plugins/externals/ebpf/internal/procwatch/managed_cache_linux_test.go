//go:build linux

package procwatch

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestManagedCacheConcurrentClose(t *testing.T) {
	c := newManagedCache(4096, 1024)
	var workers sync.WaitGroup
	for n := 0; n < 8; n++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for i := 0; i < 500; i++ {
				c.Set(i, i, 1)
				c.Get(i)
				c.Del(i)
			}
		}()
	}
	c.Close()
	workers.Wait()
	c.Close()
	if _, ok := c.Get(1); ok || c.Set(1, 1, 1) {
		t.Fatal("closed cache accepted data")
	}
}
func TestCatalogCancellationClosesOwnedCaches(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	c := NewCatalog(ctx)
	cancel()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		cache := c.active.(*managedCache)
		cache.RLock()
		closed := cache.closed
		cache.RUnlock()
		if closed {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("catalog retained cache workers after cancellation")
}
