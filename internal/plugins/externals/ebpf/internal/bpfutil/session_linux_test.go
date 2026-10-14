//go:build linux
// +build linux

package bpfutil

import "testing"

func TestPerfRingBufferPagesHonorsMemoryBudget(t *testing.T) {
	if got := perfRingBufferPages(32, 16*1024*1024, 4, 4096, 1); got != 32 {
		t.Fatalf("normal perf pages = %d, want 32", got)
	}
	if got := perfRingBufferPages(32, 16*1024*1024, 4, 4096, 1024); got != 4 {
		t.Fatalf("min-budget perf pages = %d, want 4", got)
	}
	if got := perfRingBufferPages(32, 16*1024*1024, 4, 4096, 4096); got != 1 {
		t.Fatalf("over-min-budget perf pages = %d, want 1", got)
	}
}

func TestPerfRingBufferPagesFallbacks(t *testing.T) {
	if got := perfRingBufferPages(0, 0, 0, 4096, 1); got != 1 {
		t.Fatalf("zero config perf pages = %d, want 1", got)
	}
	if got := perfRingBufferPages(2, 0, 4, 4096, 1); got != 4 {
		t.Fatalf("no budget perf pages = %d, want min 4", got)
	}
}

func TestPerfRingBufferBudgetIncludesPageRounding(t *testing.T) {
	const budget = 16 << 20
	for _, cpus := range []int{1, 48, 80, 96, 192, 384, 1024, 2048, 4096} {
		pages := perfRingBufferPages(32, budget, 4, 4096, cpus)
		allocatedPages := 1
		for allocatedPages < pages {
			allocatedPages *= 2
		}
		if got := uint64(allocatedPages) * 4096 * uint64(cpus); got > budget {
			t.Fatalf("CPU=%d requested=%d allocated=%d data bytes=%d exceed budget=%d", cpus, pages, allocatedPages, got, budget)
		}
	}
}
