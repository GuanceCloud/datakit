//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package procwatch

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"
)

func TestLibraryInventoryShardsWithoutFalseDetach(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOST_PROC", root)
	t.Setenv(libraryScanPIDLimitEnv, "5")
	for pid := 1; pid <= 12; pid++ {
		if err := os.Mkdir(filepath.Join(root, fmt.Sprint(pid)), 0700); err != nil {
			t.Fatal(err)
		}
	}
	seen := map[int]int{}
	failed := 0
	inv := &libraryInventory{scanPID: func(pid int, _ *regexp.Regexp) ([]string, bool) {
		seen[pid]++
		if pid == failed {
			return nil, false
		}
		return []string{fmt.Sprintf("/lib/%d.so", pid)}, true
	}}
	filter := regexp.MustCompile(`\.so$`)
	for step := 0; step < 15; step++ {
		inv.Scan(filter)
	}
	for pid := 1; pid <= 12; pid++ {
		if seen[pid] == 0 {
			t.Fatal("rolling scan permanently excluded a PID")
		}
	}
	if len(inv.result()) != 12 {
		t.Fatal("partial shards detached live libraries")
	}
	failed = 1
	inv.cursor = 0
	inv.Scan(filter)
	if _, ok := inv.result()["/lib/1.so"]; !ok {
		t.Fatal("proc read failure removed a known library")
	}
	// Root change forces a new immutable directory generation without a sleep.
	nextRoot := t.TempDir()
	for pid := 2; pid <= 12; pid++ {
		if err := os.Mkdir(filepath.Join(nextRoot, fmt.Sprint(pid)), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOST_PROC", nextRoot)
	inv.Scan(filter)
	if _, ok := inv.result()["/lib/1.so"]; ok {
		t.Fatal("exited process retained a library")
	}
}
func TestLibraryInventoryPrioritizesProcessHints(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOST_PROC", root)
	t.Setenv(libraryScanPIDLimitEnv, "5")
	for pid := 1; pid <= 20; pid++ {
		if err := os.Mkdir(filepath.Join(root, fmt.Sprint(pid)), 0700); err != nil {
			t.Fatal(err)
		}
	}
	seen := map[int]int{}
	inv := &libraryInventory{scanPID: func(pid int, _ *regexp.Regexp) ([]string, bool) { seen[pid]++; return nil, true }}
	inv.Scan(nil)
	clear(seen)
	inv.cursor = 0
	hintLibraryProcess(20)
	inv.Scan(nil)
	if seen[20] != 1 {
		t.Fatal("exec hint waited for a full rotation")
	}
}

func TestLibraryInventorySteadyPacingAndExecHint(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOST_PROC", root)
	for pid := 1; pid <= 4000; pid++ {
		if err := os.Mkdir(filepath.Join(root, fmt.Sprint(pid)), 0700); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	reads := 0
	inv := &libraryInventory{now: func() time.Time { return now }, scanPID: func(int, *regexp.Regexp) ([]string, bool) { reads++; return nil, true }}
	for seconds := 0; seconds < 15; seconds++ {
		inv.Scan(nil)
		now = now.Add(time.Second)
	}
	reads = 0
	for seconds := 0; seconds < 60; seconds++ {
		inv.Scan(nil)
		now = now.Add(time.Second)
	}
	if reads > 10000 || reads < 4000 {
		t.Fatal("steady-state reads outside rescan budget", reads)
	}
	before := reads
	hintLibraryProcess(4000)
	inv.Scan(nil)
	if reads <= before {
		t.Fatal("exec hint did not bypass stable delay")
	}
}

func TestLibraryExecHintRestartsEarlyDiscoveryWindow(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOST_PROC", root)
	if err := os.Mkdir(filepath.Join(root, "1"), 0700); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1000, 0)
	reads := 0
	inv := &libraryInventory{now: func() time.Time { return now }, scanPID: func(int, *regexp.Regexp) ([]string, bool) { reads++; return nil, true }}
	for _, elapsed := range []int{0, 2, 5} {
		now = time.Unix(1000+int64(elapsed), 0)
		inv.Scan(nil)
	}
	if reads != 3 {
		t.Fatal(reads)
	}
	now = time.Unix(1006, 0)
	hintLibraryProcess(1)
	inv.Scan(nil)
	now = time.Unix(1008, 0)
	inv.Scan(nil)
	if reads != 5 {
		t.Fatal("exec reused a 30-second stable deadline", reads)
	}
}

func TestLibraryReadFailuresBackOffAndKeepPreviousSnapshot(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOST_PROC", root)
	if err := os.Mkdir(filepath.Join(root, "1"), 0700); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(2000, 0)
	reads := 0
	inv := &libraryInventory{records: map[int][]string{1: {"/old/libssl.so"}}, now: func() time.Time { return now }, scanPID: func(int, *regexp.Regexp) ([]string, bool) { reads++; return nil, false }}
	for n := 0; n < 20; n++ {
		now = time.Unix(2000+int64(n), 0)
		inv.Scan(nil)
	}
	if reads != 4 {
		t.Fatal("repeated failures caused hot proc polling", reads)
	}
	if _, ok := inv.result()["/old/libssl.so"]; !ok {
		t.Fatal("failed read removed a valid prior attachment")
	}
	hintLibraryProcess(1)
	inv.Scan(nil)
	if reads != 5 {
		t.Fatal("exec was stuck behind a prior generation's failure backoff", reads)
	}
}

func TestIncompleteLibraryIdentitySnapshotKeepsOldInode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "libssl.so")
	if err := os.WriteFile(path, []byte("replacement"), 0700); err != nil {
		t.Fatal(err)
	}
	old := LibraryTarget{Path: path, identity: 42, UID: "old"}
	inv := &libraryInventory{targets: map[string]LibraryTarget{path: old}}
	if inv.captureTargets([]string{path, path + ".missing"}) {
		t.Fatal("partial identity snapshot succeeded")
	}
	if inv.targets[path] != old {
		t.Fatal("partial rescan published replacement inode")
	}
	if !inv.captureTargets([]string{path}) || inv.targets[path] == old {
		t.Fatal("complete rescan did not publish identity")
	}
}
