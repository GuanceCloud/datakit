//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package procwatch

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func generationFixture(t *testing.T) (*Catalog, int, string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOST_PROC", root)
	const pid = 4321
	writeFakeProcStat(t, root, pid, "old-app", 1)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	catalog := NewCatalog(ctx, WithSelfPID(-1))
	if _, _, err := catalog.Resolve(pid); err != nil {
		t.Fatal(err)
	}
	if cache, ok := catalog.active.(interface{ Wait() }); ok {
		cache.Wait()
	}
	return catalog, pid, filepath.Join(root, "4321", "stat")
}
func TestGenerationScopeProtectsFutureBirthAndRefresh(t *testing.T) {
	catalog, pid, path := generationFixture(t)
	var lookup GenerationLookup
	lookup.Reset(catalog, time.Now())
	lookup.mono = 200000000000
	lookup.offset = 0
	lookup.clockOK = true
	if _, ok := lookup.LookupBorn(pid, 150000000000); !ok {
		t.Fatal("initial identity unavailable")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte(strings.ReplaceAll(string(raw), "12345", "12346")), 0600); err != nil {
		t.Fatal(err)
	}
	// An old connection still belongs to the confirmed old generation. A newer
	// birth requires reading proc even while the scoped cache remains populated.
	if _, ok := lookup.LookupBorn(pid, 150000000000); !ok {
		t.Fatal("old connection lost its confirmed identity")
	}
	if _, ok := lookup.LookupBorn(pid, lookup.mono+1); ok {
		t.Fatal("PID reuse attributed a new birth to the old generation")
	}
}
func TestGenerationScopeRejectsOlderSocketAndMetadataReplacement(t *testing.T) {
	catalog, pid, _ := generationFixture(t)
	var lookup GenerationLookup
	lookup.Reset(catalog, time.Now())
	lookup.mono = 200000000000
	lookup.offset = 0
	lookup.clockOK = true
	if _, ok := lookup.LookupBorn(pid, 1); ok {
		t.Fatal("new process renamed older socket")
	}
	info, _ := catalog.Lookup(pid)
	replacement := *info
	replacement.startTime++
	catalog.active.Set(pid, &replacement, replacement.cacheCost())
	if cache, ok := catalog.active.(interface{ Wait() }); ok {
		cache.Wait()
	}
	if _, ok := lookup.LookupBorn(pid, 150000000000); ok {
		t.Fatal("replacement bypassed generation check")
	}
}
func TestRawProcStatBoundAndMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stat")
	if _, err := readProcStat(path); err == nil {
		t.Fatal("missing proc stat accepted")
	}
	if err := os.WriteFile(path, []byte(strings.Repeat("x", maxProcessStatReadBytes+1)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readProcStat(path); err == nil {
		t.Fatal("oversize proc stat accepted")
	}
}
func BenchmarkGenerationLookup(b *testing.B) {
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
	var scope GenerationLookup
	scope.Reset(c, time.Now())
	birth := scope.mono
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, ok := scope.LookupBorn(pid, birth); !ok {
			b.Fatal("identity unavailable")
		}
	}
}

func TestGenerationScopeRejectsCachedMetadataAfterExecCoverageLoss(t *testing.T) {
	catalog, pid, _ := generationFixture(t)
	var lookup GenerationLookup
	lookup.Reset(catalog, time.Now())
	lookup.mono, lookup.offset, lookup.clockOK = 200000000000, 0, true
	if _, ok := lookup.LookupBorn(pid, 150000000000); !ok {
		t.Fatal("initial generation was not validated")
	}
	catalog.invalidateMetadataOnLoss()
	if _, ok := lookup.LookupBorn(pid, 150000000000); ok {
		t.Fatal("cached proc validation bypassed metadata coverage loss")
	}
}
