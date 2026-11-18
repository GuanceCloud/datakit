// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package procwatch

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
)

func TestCatalogOutlivesCollectionAndCloseJoinsCaches(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	catalog := NewCatalog(context.WithoutCancel(ctx))
	t.Cleanup(catalog.Close)
	cache := catalog.active.(*managedCache)
	if !cache.Set("final-batch", "metadata", 1) {
		t.Fatal("could not cache metadata")
	}
	cache.Wait()
	cancel()
	if value, ok := cache.Get("final-batch"); !ok || value != "metadata" {
		t.Fatal("work cancellation discarded metadata before final collection")
	}
	catalog.Close()
	select {
	case <-catalog.done:
	default:
		t.Fatal("catalog Close returned before its worker and caches stopped")
	}
	if _, ok := cache.Get("final-batch"); ok {
		t.Fatal("catalog retained its cache after Close")
	}
}

func TestCatalogRetainsParentCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	catalog := NewCatalog(ctx)
	t.Cleanup(catalog.Close)
	cancel()
	select {
	case <-catalog.done:
	case <-time.After(time.Second):
		t.Fatal("ordinary catalog did not honor parent cancellation")
	}
}

func TestProbeWatcherFailedStartupRollsBackOwnedResources(t *testing.T) {
	for _, canceled := range []bool{false, true} {
		t.Run(map[bool]string{false: "proc-unavailable", true: "already-canceled"}[canceled], func(t *testing.T) {
			active, deleted, binary := newManagedCache(1024, 64), newManagedCache(1024, 64), newManagedCache(1024, 64)
			t.Cleanup(active.Close)
			t.Cleanup(deleted.Close)
			t.Cleanup(binary.Close)
			watcher := &ProbeWatcher{catalog: &Catalog{active: active, deleted: deleted}, Runtime: &bpfutil.Runtime{}, binCache: binary}
			t.Cleanup(func() {
				if err := watcher.Stop(); err != nil {
					t.Error(err)
				}
			})
			t.Setenv("HOST_PROC", filepath.Join(t.TempDir(), "missing-proc"))
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			if canceled {
				cancel()
			}
			err := watcher.Start(ctx)
			if err == nil || canceled && !errors.Is(err, context.Canceled) {
				t.Fatalf("startup failure reported success or lost cause: %v", err)
			}
			if watcher.started || watcher.stopLoop != nil || !binary.closed {
				t.Fatal("failed startup retained runtime workers or binary cache")
			}
			if err := watcher.Runtime.Start(); err == nil {
				t.Fatal("failed startup left its runtime open for attachment")
			}
		})
	}
}
