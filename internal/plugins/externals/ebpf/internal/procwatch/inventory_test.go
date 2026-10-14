//go:build linux

package procwatch

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"sync"
	"testing"
	"time"
)

func fakeNamespaceCatalog(tb testing.TB, pids int, namespaces int) (*NamespaceCatalog, string, *int) {
	tb.Helper()
	root := tb.TempDir()
	for i := 1; i <= pids; i++ {
		if err := os.Mkdir(filepath.Join(root, strconv.Itoa(i)), 0700); err != nil {
			tb.Fatal(err)
		}
	}
	reads := new(int)
	catalog := &NamespaceCatalog{directory: &processDirectory{}, stat: func(path string) (uint32, error) {
		*reads++
		pid, err := strconv.Atoi(filepath.Base(filepath.Dir(filepath.Dir(path))))
		if err != nil {
			return 0, os.ErrNotExist
		}
		return uint32(100 + pid%namespaces), nil
	}}
	return catalog, root, reads
}

func TestNamespaceCatalogRefreshAndPIDReuse(t *testing.T) {
	c, root, reads := fakeNamespaceCatalog(t, 100, 5)
	now := time.Unix(100, 0)
	first, err := c.snapshot(root, now)
	if err != nil || len(first) != 5 {
		t.Fatalf("namespaces=%v err=%v", first, err)
	}
	*reads = 0
	again, err := c.snapshot(root, now.Add(time.Second))
	if err != nil || !reflect.DeepEqual(first, again) || *reads != 6 {
		t.Fatalf("unchanged scan did %d stats, namespaces=%v err=%v", *reads, again, err)
	}
	// A nonrepresentative process moving namespaces is reconciled at the
	// bounded full refresh; representative paths are verified every round.
	original := c.stat
	c.stat = func(path string) (uint32, error) {
		if path == filepath.Join(root, "100/ns/net") {
			return 999, nil
		}
		return original(path)
	}
	changed, err := c.snapshot(root, now.Add(namespaceInventoryRefresh))
	if err != nil || len(changed) != 6 || changed[5].ID != 999 {
		t.Fatalf("PID reuse not reconciled: %v, %v", changed, err)
	}
	if err := os.Mkdir(filepath.Join(root, "101"), 0700); err != nil {
		t.Fatal(err)
	}
	c.stat = func(path string) (uint32, error) {
		if path == filepath.Join(root, "101/ns/net") {
			return 1000, nil
		}
		return original(path)
	}
	newer, err := c.snapshot(root, now.Add(namespaceInventoryRefresh+time.Second))
	if err != nil || newer[len(newer)-1].ID != 1000 {
		t.Fatalf("new PID not discovered: %v %v", newer, err)
	}
}

func TestNamespaceCatalogExitFailureAndSnapshotOwnership(t *testing.T) {
	c, root, _ := fakeNamespaceCatalog(t, 20, 2)
	now := time.Unix(100, 0)
	first, err := c.snapshot(root, now)
	if err != nil {
		t.Fatal(err)
	}
	first[0].Path = "mutated"
	next, err := c.snapshot(root, now.Add(time.Millisecond))
	if err != nil || next[0].Path == "mutated" {
		t.Fatal("caller mutated published inventory")
	}
	vanished := next[0].Path
	original := c.stat
	c.stat = func(path string) (uint32, error) {
		if path == vanished {
			return 0, os.ErrNotExist
		}
		return original(path)
	}
	next, err = c.snapshot(root, now.Add(time.Second))
	if err != nil || len(next) != 2 || next[0].Path == vanished {
		t.Fatal("exited representative lost the live namespace")
	}
	if _, err = c.snapshot(filepath.Join(root, "missing"), now.Add(2*time.Second)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("scan failure represented as empty success: %v", err)
	}
	next, err = c.snapshot(root, now.Add(3*time.Second))
	if err != nil || len(next) != 2 {
		t.Fatalf("did not recover after directory error: %v %v", next, err)
	}
}

func TestNamespaceCatalogConcurrentSnapshots(t *testing.T) {
	c, root, _ := fakeNamespaceCatalog(t, 20, 2)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				if _, err := c.snapshot(root, time.Unix(100, 0)); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
}

func TestSharedProcessDirectoryRootAndOwnership(t *testing.T) {
	var d processDirectory
	one, two := t.TempDir(), t.TempDir()
	for root, pid := range map[string]string{one: "17", two: "33"} {
		if err := os.Mkdir(filepath.Join(root, pid), 0700); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Unix(100, 0)
	first, err := d.snapshot(one, now)
	if err != nil || !reflect.DeepEqual(first, []int{17}) {
		t.Fatal(first, err)
	}
	next, err := d.snapshot(two, now)
	if err != nil || !reflect.DeepEqual(next, []int{33}) || !reflect.DeepEqual(first, []int{17}) {
		t.Fatal("root switch reused stale PID slice")
	}
}

func BenchmarkNamespaceInventory(b *testing.B) {
	c, root, reads := fakeNamespaceCatalog(b, 4000, 200)
	b.Run("full_scan", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			entries, err := os.ReadDir(root)
			if err != nil {
				b.Fatal(err)
			}
			paths := map[uint32]string{}
			for _, entry := range entries {
				if _, err := strconv.Atoi(entry.Name()); err != nil {
					continue
				}
				path := filepath.Join(root, entry.Name(), "ns/net")
				ns, err := c.stat(path)
				if err != nil {
					continue
				}
				paths[ns] = path
			}
			if len(paths) != 200 {
				b.Fatal("missing namespace")
			}
		}
	})
	b.Run("representatives_and_periodic_full_scan", func(b *testing.B) {
		catalog := &NamespaceCatalog{directory: &processDirectory{}, stat: c.stat}
		now := time.Unix(100, 0)
		if _, err := catalog.snapshot(root, now); err != nil {
			b.Fatal(err)
		}
		*reads = 0
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			next, err := catalog.snapshot(root, now.Add(time.Duration(i+1)*time.Second))
			if err != nil || len(next) != 200 {
				b.Fatal("missing namespace", err)
			}
		}
		b.ReportMetric(float64(*reads)/float64(b.N), "namespace_stats/op")
	})
}
