// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package procwatch

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// Publish a concurrent owner's result just after this resolver observes a miss.
// Its own subsequent Set remains buffered, matching the cache's async admission.
type concurrentPublicationCache struct {
	*managedCache
	owner  *ProcessInfo
	missed bool
}

func (c *concurrentPublicationCache) Get(key interface{}) (interface{}, bool) {
	if !c.missed {
		c.missed = true
		c.managedCache.Set(key, c.owner, c.owner.cacheCost())
		c.managedCache.Wait()
		return nil, false
	}
	return c.managedCache.Get(key)
}
func (c *concurrentPublicationCache) Set(key, value interface{}, cost int64) bool { return true }

func TestResolveMissPreservesConcurrentOwnerUntilExec(t *testing.T) {
	for _, viaFD := range []bool{false, true} {
		name := "path"
		if viaFD {
			name = "procfd"
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("HOST_PROC", root)
			const pid = 4321
			writeFakeProcStat(t, root, pid, "owner-app", 1)
			active := newManagedCache(processCatalogCacheMaxCost, processCatalogCacheCounters)
			deleted := newManagedCache(processCatalogCacheMaxCost, processCatalogCacheCounters)
			t.Cleanup(active.Close)
			t.Cleanup(deleted.Close)
			owner := &ProcessInfo{name: "owner-app", startTime: 12345}
			c := &Catalog{active: &concurrentPublicationCache{managedCache: active, owner: owner}, deleted: deleted,
				pending: make(map[int]struct{}), asyncCh: make(chan int, 1)}
			if viaFD {
				file, err := os.Open(filepath.Join(root, "4321"))
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if err := file.Close(); err != nil {
						t.Error(err)
					}
				}()
				if _, _, err = c.ResolveWithProcFD(pid, int(file.Fd())); err != nil {
					t.Fatal(err)
				}
			} else if _, _, err := c.Resolve(pid); err != nil {
				t.Fatal(err)
			}
			if !c.ObserveExec(pid, 200) {
				t.Fatal("exec was not accepted")
			}
			waitCatalogCache(t, c)
			prior, ok := c.LookupBorn(pid, 100)
			if !ok || prior.Name() != owner.Name() || prior.validUntil != 200 {
				t.Fatal("cache miss erased the concurrently published pre-exec connection owner")
			}
		})
	}
}

func BenchmarkProcStatIdentity(b *testing.B) {
	pid := os.Getpid()
	data, err := readProcStat(HostProc("self", "stat"))
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		name, _, start, err := parseProcessStatData(pid, data)
		if err != nil || name == "" || start == 0 {
			b.Fatal("process identity unavailable", err)
		}
	}
}

func BenchmarkCatalogResolveParallel(b *testing.B) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := NewCatalog(ctx, WithSelfPID(-1))
	pid := os.Getpid()
	if _, _, err := c.Resolve(pid); err != nil {
		b.Fatal(err)
	}
	if cache, ok := c.active.(interface{ Wait() }); ok {
		cache.Wait()
	}
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, info, err := c.Resolve(pid); err != nil || info == nil {
				b.Fatal("metadata unavailable", err)
			}
		}
	})
}
