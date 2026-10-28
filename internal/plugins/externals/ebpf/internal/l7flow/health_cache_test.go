//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l7flow

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAPIThreadChecksAreScopedToOneCleanupSweep(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOST_PROC", root)
	task := filepath.Join(root, "42", "task", "43")
	require.NoError(t, os.MkdirAll(task, 0o700))
	key := uint64(42)<<32 | 43
	alive := make(map[uint64]bool)
	require.True(t, cachedAPIThreadAlive(key, alive))
	require.NoError(t, os.Remove(task))
	require.True(t, cachedAPIThreadAlive(key, alive))
	require.False(t, cachedAPIThreadAlive(key, make(map[uint64]bool)))
	// A thread and its leader are separate identities in the same sweep.
	require.False(t, cachedAPIThreadAlive(uint64(42)<<32|42, alive))
	require.Len(t, alive, 1)
	leader := filepath.Join(root, "42", "task", "42")
	require.NoError(t, os.MkdirAll(leader, 0o700))
	require.True(t, cachedAPIThreadAlive(uint64(42)<<32|42, alive))
	require.Len(t, alive, 2)
}

func BenchmarkAPIThreadCleanupUncached(b *testing.B) {
	b.Setenv("HOST_PROC", "/proc")
	key := uint64(os.Getpid())<<32 | uint64(os.Getpid())
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		for table := 0; table < 8; table++ {
			if !apiThreadAlive(key) {
				b.Fatal("own thread missing")
			}
		}
	}
}

func BenchmarkAPIThreadCleanupCached(b *testing.B) {
	b.Setenv("HOST_PROC", "/proc")
	key := uint64(os.Getpid())<<32 | uint64(os.Getpid())
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		alive := make(map[uint64]bool)
		for table := 0; table < 8; table++ {
			if !cachedAPIThreadAlive(key, alive) {
				b.Fatal("own thread missing")
			}
		}
	}
}
