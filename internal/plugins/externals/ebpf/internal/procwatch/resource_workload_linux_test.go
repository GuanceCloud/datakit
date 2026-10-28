//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package procwatch

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/testuitls/resourceprobe"
)

// Synthetic directories exercise the real readers/stat calls on a local
// filesystem. They do not reproduce procfs kernel traversal or cold disk I/O.
func resourceProcFixture(t *testing.T, count, namespaces int) string {
	t.Helper()
	root := t.TempDir()
	for i := 0; i <= namespaces; i++ {
		if err := os.WriteFile(filepath.Join(root, "namespace-"+strconv.Itoa(i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= count; i++ {
		dir := filepath.Join(root, strconv.Itoa(i))
		if err := os.MkdirAll(filepath.Join(dir, "ns"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("../../namespace-"+strconv.Itoa(1+(i-1)%namespaces), filepath.Join(dir, "ns/net")); err != nil {
			t.Fatal(err)
		}
		writeFakeProcStat(t, root, i, "resource-app", 1)
	}
	if err := os.MkdirAll(filepath.Join(root, "self/ns"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../namespace-0", filepath.Join(root, "self/ns/net")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOST_PROC", root)
	return root
}

func TestProcResourceWorkload(t *testing.T) {
	resourceprobe.Require(t)
	kind := os.Getenv("DK_EBPF_RESOURCE_CASE")
	count := 4000
	if raw := os.Getenv("DK_EBPF_RESOURCE_PIDS"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 10000 {
			t.Fatal("invalid resource PID count", raw)
		}
		count = n
	}
	switch {
	case strings.HasPrefix(kind, "inventory-"):
		const namespaces, rounds = 128, 30
		root := resourceProcFixture(t, count, namespaces)
		catalog := NewNamespaceCatalog()
		resourceprobe.Run(t, func() any {
			for i := 0; i < rounds; i++ {
				if kind == "inventory-full" {
					catalog.fullAt = time.Time{}
				}
				refresh := namespaceInventoryRefresh
				if kind == "inventory-topology" {
					refresh = 2 * time.Second
				}
				rows, err := catalog.snapshot(root, time.Unix(1000+int64(i), 0), refresh)
				if err != nil || len(rows) != min(count, namespaces)+1 {
					t.Fatalf("namespace coverage=%d err=%v", len(rows), err)
				}
			}
			return map[string]any{"kind": kind, "pids": count, "namespaces": min(count, namespaces) + 1, "logical_seconds": rounds}
		})
	case strings.HasPrefix(kind, "library-"):
		root := resourceProcFixture(t, count, 1)
		library := filepath.Join(t.TempDir(), "libssl-resource.so")
		if err := os.WriteFile(library, []byte("regular library identity fixture"), 0600); err != nil {
			t.Fatal(err)
		}
		lines := 16
		if raw := os.Getenv("DK_EBPF_RESOURCE_MAP_LINES"); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > 8192 {
				t.Fatal("maps line count must be in 1..8192")
			}
			lines = n
		}
		maps := strings.Repeat("00400000-00452000 r-xp 00000000 00:00 0 /usr/bin/resource-app\n", lines-1) +
			"00600000-00652000 r-xp 00000000 00:00 0 " + library + "\n"
		for i := 1; i <= count; i++ {
			dir := filepath.Join(root, strconv.Itoa(i))
			if err := os.Symlink("/", filepath.Join(dir, "root")); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "maps"), []byte(maps), 0600); err != nil {
				t.Fatal(err)
			}
		}
		now := time.Unix(1000, 0)
		inventory := &libraryInventory{now: func() time.Time { return now }}
		filter := regexp.MustCompile("libssl-resource[.]so$")
		// Exclude initial startup discovery from the steady workload comparison.
		for i := 0; i < 15; i++ {
			inventory.Scan(filter)
			now = now.Add(time.Second)
		}
		if len(inventory.records) != count {
			t.Fatalf("initial library discovery covered %d/%d", len(inventory.records), count)
		}
		resourceprobe.Run(t, func() any {
			for second := 0; second < 60; second++ {
				if kind == "library-full" && second%5 == 0 {
					for pid := 1; pid <= count; pid++ {
						remaining := int64(16 << 20)
						paths, ok := scanLibraryPIDBudget(pid, filter, &remaining)
						if !ok || len(paths) != 1 {
							t.Fatalf("full library scan pid=%d complete=%v paths=%v", pid, ok, paths)
						}
						if _, err := resolveLibraryTarget(paths[0]); err != nil {
							t.Fatal(err)
						}
					}
				} else if kind != "library-full" {
					if kind == "library-hints" {
						for j := 0; j < min(count, 100); j++ {
							hintLibraryProcess(1 + (second*100+j)%count)
						}
					}
					if paths := inventory.Scan(filter); len(paths) != count {
						t.Fatalf("partial scanning lost library ownership: %d/%d", len(paths), count)
					}
				}
				now = now.Add(time.Second)
			}
			return map[string]any{"kind": kind, "pids": count, "logical_seconds": 60, "maps_bytes_per_pid": len(maps), "retained_pids": len(inventory.records)}
		})
	case strings.HasPrefix(kind, "binary-"):
		source := os.Getenv("DK_EBPF_RESOURCE_BINARY")
		if source == "" {
			t.Fatal("missing DK_EBPF_RESOURCE_BINARY")
		}
		dir := t.TempDir()
		paths := make([]string, 16)
		keys := make([]uint64, len(paths))
		for i := range paths {
			paths[i] = filepath.Join(dir, fmt.Sprintf("app-%d", i))
			input, err := os.Open(source)
			if err != nil {
				t.Fatal(err)
			}
			output, err := os.Create(paths[i])
			if err != nil {
				t.Fatal(err)
			}
			_, copyErr := io.Copy(output, input)
			inErr, outErr := input.Close(), output.Close()
			if copyErr != nil || inErr != nil || outErr != nil {
				t.Fatal(copyErr, inErr, outErr)
			}
			id, err := resolveBinaryIdentity(paths[i])
			if err != nil {
				t.Fatal(err)
			}
			keys[i] = id.Key()
		}
		cache := newManagedCache(procwatchBinaryCacheMaxCost, procwatchBinaryCacheCounters)
		t.Cleanup(cache.Close)
		watcher := &ProbeWatcher{binCache: cache}
		resourceprobe.Run(t, func() any {
			var first *binaryResolveResult
			for i := 0; i < 64; i++ {
				index := i % len(paths)
				var result *binaryResolveResult
				var err error
				if kind == "binary-uncached" {
					result, err = buildBinaryResolveResult(paths[index])
				} else {
					result, err = watcher.resolveBinaryAttachInfo(keys[index], paths[index])
				}
				if err != nil || result == nil || !result.attachable {
					t.Fatalf("binary analysis failed: %+v %v", result, err)
				}
				if first != nil && kind == "binary-cache" && result != first {
					t.Fatal("identical builds did not share immutable analysis")
				}
				first = result
			}
			return map[string]any{"kind": kind, "inode_copies": len(paths), "resolutions": 64, "symbol_source": first.symbolSource}
		})
	case strings.HasPrefix(kind, "generation-"):
		resourceProcFixture(t, count, 1)
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		catalog := NewCatalog(ctx, WithSelfPID(-1))
		for pid := 1; pid <= count; pid++ {
			if _, _, err := catalog.Resolve(pid); err != nil {
				t.Fatal(err)
			}
		}
		if cache, ok := catalog.active.(interface{ Wait() }); ok {
			cache.Wait()
		}
		resourceprobe.Run(t, func() any {
			var lookup GenerationLookup
			const windows, duplicates = 20, 10
			for i := 0; i < windows; i++ {
				lookup.Reset(catalog, time.Now())
				for j := 0; j < duplicates; j++ {
					for pid := 1; pid <= count; pid++ {
						var ok bool
						if kind == "generation-direct" {
							_, ok = catalog.LookupBorn(pid, 1000000000000)
						} else {
							_, ok = lookup.LookupBorn(pid, 1000000000000)
						}
						if !ok {
							t.Fatalf("generation check failed for pid %d", pid)
						}
					}
				}
			}
			return map[string]any{"kind": kind, "pids": count, "validation_windows": windows, "lookups": count * duplicates * windows}
		})
	default:
		t.Fatal("unknown resource workload", kind)
	}
}
