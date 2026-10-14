//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package procwatch

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
)

const libraryInventoryLimit = 65536
const libraryPathLimit = 131072
const libraryStableRescan = 30 * time.Second

type libraryCheck struct {
	next     time.Time
	passes   uint8
	failures uint8
}

var libraryHints = struct {
	sync.Mutex
	pids map[int]struct{}
}{}

func hintLibraryProcess(pid int) {
	if pid <= 0 {
		return
	}
	libraryHints.Lock()
	defer libraryHints.Unlock()
	if libraryHints.pids == nil {
		libraryHints.pids = make(map[int]struct{})
	}
	if len(libraryHints.pids) < 4096 {
		libraryHints.pids[pid] = struct{}{}
	}
}

type libraryInventory struct {
	cursor   int
	previous []int
	records  map[int][]string
	checks   map[int]libraryCheck
	targets  map[string]LibraryTarget
	paths    int
	now      func() time.Time
	scanPID  func(int, *regexp.Regexp) ([]string, bool)
}

// Scan spreads the existing five-second PID budget across five ticks. Cached
// results remain authoritative until that PID is rescanned or actually exits;
// a partial scan must never detach libraries belonging to the other shards.
func (i *libraryInventory) Scan(filter *regexp.Regexp) map[string]struct{} {
	now := time.Now()
	if i.now != nil {
		now = i.now()
	}
	pids, err := sharedProcesses.snapshot(HostProc(), now)
	if err != nil {
		return i.result()
	}
	alive := make(map[int]struct{}, len(pids))
	for _, pid := range pids {
		alive[pid] = struct{}{}
	}
	for pid := range i.records {
		if _, ok := alive[pid]; !ok {
			i.paths -= len(i.records[pid])
			delete(i.records, pid)
		}
	}
	for pid := range i.checks {
		if _, ok := alive[pid]; !ok {
			delete(i.checks, pid)
		}
	}
	if i.checks == nil {
		i.checks = make(map[int]libraryCheck)
	}
	if i.records == nil {
		i.records = make(map[int][]string)
	}
	libraryHints.Lock()
	hints := libraryHints.pids
	libraryHints.pids = nil
	libraryHints.Unlock()
	budget := (min(len(pids), libraryScanPIDLimit()) + 4) / 5
	if i.previous == nil {
		budget = min(len(pids), libraryScanPIDLimit())
	}
	selected := make(map[int]struct{}, budget*2)
	// New processes and resolved exec generations receive an early inspection.
	old := 0
	for _, pid := range pids {
		for old < len(i.previous) && i.previous[old] < pid {
			old++
		}
		_, hinted := hints[pid]
		if (hinted || old == len(i.previous) || i.previous[old] != pid) && len(selected) < budget {
			selected[pid] = struct{}{}
		}
	}
	for step := 0; step < budget && len(pids) > 0; step++ {
		i.cursor %= len(pids)
		selected[pids[i.cursor]] = struct{}{}
		i.cursor++
	}
	i.previous = pids
	scan := i.scanPID
	if scan == nil {
		remaining := int64(16 << 20)
		if i.targets == nil {
			i.targets = make(map[string]LibraryTarget)
		}
		scan = func(pid int, filter *regexp.Regexp) ([]string, bool) {
			libs, ok := scanLibraryPIDBudget(pid, filter, &remaining)
			if !ok {
				return nil, false
			}
			if i.paths-len(i.records[pid])+len(libs) > libraryPathLimit {
				exporter.IncBPFEventDrop("procwatch", "library_discovery", "path_budget")
				return nil, false
			}
			if !i.captureTargets(libs) {
				return nil, false
			}
			return libs, true
		}
	}
	for pid := range selected {
		checked := i.checks[pid]
		_, hinted := hints[pid]
		if hinted {
			checked = libraryCheck{}
		}
		if !hinted && now.Before(checked.next) {
			continue
		}
		if _, exists := i.checks[pid]; !exists && len(i.checks) >= libraryInventoryLimit {
			exporter.IncBPFEventDrop("procwatch", "library_discovery", "check_budget")
			continue
		}
		libs, ok := scan(pid, filter)
		if !ok {
			if checked.failures < 6 {
				checked.failures++
			}
			delay := min(60*time.Second, (2*time.Second)<<min(checked.failures-1, 5))
			checked.next = now.Add(delay)
			i.checks[pid] = checked
			continue
		}
		checked.failures = 0
		if checked.passes < 3 {
			checked.passes++
		}
		delay := libraryStableRescan
		if checked.passes == 1 {
			delay = 2 * time.Second
		} else if checked.passes == 2 {
			delay = 3 * time.Second
		}
		checked.next = now.Add(delay)
		i.checks[pid] = checked
		if len(libs) == 0 {
			i.paths -= len(i.records[pid])
			delete(i.records, pid)
			continue
		}
		if _, exists := i.records[pid]; !exists && len(i.records) >= libraryInventoryLimit {
			exporter.IncBPFEventDrop("procwatch", "library_discovery", "inventory_full")
			continue
		}
		i.paths += len(libs) - len(i.records[pid])
		i.records[pid] = libs
	}
	libraryHints.Lock()
	for pid := range hints {
		if _, processed := selected[pid]; !processed {
			if _, live := alive[pid]; live {
				if libraryHints.pids == nil {
					libraryHints.pids = make(map[int]struct{})
				}
				if len(libraryHints.pids) < 4096 {
					libraryHints.pids[pid] = struct{}{}
				}
			}
		}
	}
	libraryHints.Unlock()
	return i.result()
}
func (i *libraryInventory) result() map[string]struct{} {
	found := make(map[string]struct{})
	for _, libs := range i.records {
		for _, path := range libs {
			found[path] = struct{}{}
		}
	}
	for path := range i.targets {
		if _, live := found[path]; !live {
			delete(i.targets, path)
		}
	}
	return found
}
func (i *libraryInventory) target(path string) (LibraryTarget, error) {
	target, ok := i.targets[path]
	if !ok {
		return LibraryTarget{}, fmt.Errorf("library identity unavailable: %s", path)
	}
	return target, nil
}
func scanLibraryPIDBudget(pid int, filter *regexp.Regexp, remaining *int64) ([]string, bool) {
	pidPath := HostProc(strconv.Itoa(pid))
	before := *remaining
	libs, err := readSharedLibrariesBudget(pidPath, filter, remaining)
	if err == nil && *remaining == before {
		for _, thread := range liveThreadProcPaths(pidPath) {
			threadBefore := *remaining
			candidate, readErr := readSharedLibrariesBudget(thread, filter, remaining)
			if readErr != nil {
				return nil, false
			}
			if *remaining != threadBefore {
				libs = candidate
				pidPath = thread
				break
			}
		}
	}
	if err != nil {
		return nil, false
	}
	// Most processes have no TLS libraries. Do not stat their mount namespace.
	if len(libs) == 0 {
		return nil, true
	}
	found := make([]string, 0, len(libs))
	for _, path := range libs {
		resolved := resolveViaProcRootPortal(filepath.Join(pidPath, "root"), path)
		if resolved == "" {
			resolved = normalizeProcfsBinaryPath(sharedResolverCache.Resolve(pidPath, path))
		}
		if resolved == "" || !isRegularFile(resolved) {
			return nil, false
		}
		found = append(found, resolved)
	}
	return found, true
}

// Publish identity changes only after every file in this PID's snapshot is
// validated. A failed rescan must preserve both the paths and their old inodes.
func (i *libraryInventory) captureTargets(paths []string) bool {
	staged := make(map[string]LibraryTarget, len(paths))
	for _, path := range paths {
		target, err := resolveLibraryTarget(path)
		if err != nil {
			return false
		}
		staged[path] = target
	}
	for path, target := range staged {
		i.targets[path] = target
	}
	return true
}
