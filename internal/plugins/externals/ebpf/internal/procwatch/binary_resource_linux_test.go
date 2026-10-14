//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package procwatch

import (
	"context"
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dgraph-io/ristretto"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
	"golang.org/x/sys/unix"
)

func TestBinaryAliasesReuseRegistryAndExpireFailures(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "one")
	alias := filepath.Join(dir, "two")
	if err := os.WriteFile(path, []byte("same inode"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(path, alias); err != nil {
		t.Fatal(err)
	}
	r := newBinaryRegistry()
	a, key, _, err := r.Check(path)
	if err != nil {
		t.Fatal(err)
	}
	b, aliasKey, fresh, err := r.Check(alias)
	if err != nil || fresh || a != b || key != aliasKey {
		t.Fatal("alias attached a second binary", err)
	}
	if len(r.CollectExpired(time.Now().Add(time.Minute))) != 1 || len(r.records) != 0 {
		t.Fatal("unreferenced binary never expired")
	}
	r.limit = 1
	if _, _, _, err = r.Check(path); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "other")
	if err = os.WriteFile(other, []byte("other"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err = r.Check(other); err == nil {
		t.Fatal("registry exceeded budget")
	}
}
func TestBinaryAnalysisReusesBuildAcrossInodes(t *testing.T) {
	original, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.Open(original)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	copyPath := filepath.Join(t.TempDir(), "copied")
	out, err := os.Create(copyPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.Copy(out, source); err != nil {
		t.Fatal(err)
	}
	if err = out.Close(); err != nil {
		t.Fatal(err)
	}
	firstID, err := resolveBinaryIdentity(original)
	if err != nil {
		t.Fatal(err)
	}
	secondID, err := resolveBinaryIdentity(copyPath)
	if err != nil {
		t.Fatal(err)
	}
	if firstID.Key() == secondID.Key() {
		t.Fatal("different inodes shared probe identity")
	}
	w := &ProbeWatcher{binCache: newCache(procwatchBinaryCacheMaxCost, procwatchBinaryCacheCounters)}
	defer w.binCache.(*ristretto.Cache).Close()
	first, err := w.resolveBinaryAttachInfo(firstID.Key(), original)
	if err != nil {
		t.Fatal(err)
	}
	second, err := w.resolveBinaryAttachInfo(secondID.Key(), copyPath)
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatal("identical builds reparsed across inode copies")
	}
}
func TestGoLayoutMatchesRealDWARFAndRejectsUnknown(t *testing.T) {
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	f, err := elf.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if f.Section(".debug_info") == nil {
		t.Skip("test ELF stripped")
	}
	version, ok := resolveGoVersion(path, f)
	if !ok {
		t.Fatal("missing Go version")
	}
	dwarfOffset, source, err := resolveGoRuntimeGoidOffset(f)
	if err != nil || source != "dwarf" {
		t.Fatal("DWARF compile unit was skipped", source, err)
	}
	arch := "amd64"
	if f.Class == elf.ELFCLASS32 {
		arch = "386"
	}
	layout, known := knownRuntimeGoidOffset(version, arch)
	if !known || layout != dwarfOffset {
		t.Fatal("Go layout differs from real DWARF", layout, dwarfOffset)
	}
	if _, known := knownRuntimeGoidOffset([2]int{1, 99}, arch); known {
		t.Fatal("unverified future Go layout accepted")
	}
	for _, tc := range []struct {
		minor int
		arch  string
		want  uint64
	}{{22, "amd64", 152}, {23, "amd64", 160}, {24, "386", 84}, {25, "386", 80}, {26, "arm64", 152}} {
		offset, known := knownRuntimeGoidOffset([2]int{1, tc.minor}, tc.arch)
		if !known || offset != tc.want {
			t.Fatal(tc, offset)
		}
	}
}

func TestProcPortalIsNotPrefixedWithHostRoot(t *testing.T) {
	t.Setenv("HOST_PROC", "/host/proc")
	t.Setenv("HOST_ROOT", "/host")
	for _, path := range []string{"/host/proc/42/root/app", "/proc/self/fd/8/root/app"} {
		if got := processBinaryPath(path); got != path {
			t.Fatal("proc portal lost its namespace", got)
		}
	}
	if got := processBinaryPath("/usr/bin/app"); got != "/host/usr/bin/app" {
		t.Fatal("host mount path bypassed HOST_ROOT", got)
	}
}

func TestProbeOwnershipSurvivesMetadataEviction(t *testing.T) {
	c := &Catalog{active: newCache(processCatalogCacheMaxCost, processCatalogCacheCounters), deleted: newCache(processCatalogCacheMaxCost, processCatalogCacheCounters)}
	info := &ProcessInfo{probeRef: true, binHash: 11}
	registry := newBinaryRegistry()
	registry.records[11] = &binaryProbeState{refCnt: 1}
	w := &ProbeWatcher{catalog: c, binaries: registry, bindings: map[int]*ProcessInfo{42: info}}
	w.releaseProcess(42)
	if len(w.bindings) != 0 || registry.records[11].refCnt != 0 || registry.records[11].pendingDetachAt.IsZero() {
		t.Fatal("metadata eviction leaked an attachment")
	}
}
func TestStopJoinsOwnedWorkers(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	w := &ProbeWatcher{stopLoop: cancel}
	w.workers.Add(1)
	exited := make(chan struct{})
	go func() { defer w.workers.Done(); <-ctx.Done(); close(exited) }()
	if err := w.Stop(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-exited:
	default:
		t.Fatal("Stop returned with a worker running")
	}
}

func TestExecutablePinUsesMappedInodeAfterPathReplacement(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOST_PROC", root)
	original := filepath.Join(root, "old")
	replacement := filepath.Join(root, "new")
	if err := os.WriteFile(original, []byte("old image"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(replacement, []byte("new image"), 0700); err != nil {
		t.Fatal(err)
	}
	pidDir := filepath.Join(root, "42")
	if err := os.Mkdir(pidDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(original, filepath.Join(pidDir, "exe")); err != nil {
		t.Fatal(err)
	}
	pinned, err := openProcessExecutable(42, -1)
	if err != nil {
		t.Fatal(err)
	}
	defer pinned.Close()
	if err := os.Remove(filepath.Join(pidDir, "exe")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(replacement, filepath.Join(pidDir, "exe")); err != nil {
		t.Fatal(err)
	}
	held, err := resolveBinaryIdentity(fmt.Sprintf("/proc/self/fd/%d", pinned.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	current, err := resolveBinaryIdentity(filepath.Join(pidDir, "exe"))
	if err != nil {
		t.Fatal(err)
	}
	if held.Key() == current.Key() {
		t.Fatal("path replacement changed the pinned executable")
	}
}

func TestBinaryReadFailureCoalescesAcrossProcessesAndRetries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "broken")
	if err := os.WriteFile(path, []byte("not an ELF binary"), 0700); err != nil {
		t.Fatal(err)
	}
	cache := newManagedCache(procwatchBinaryCacheMaxCost, procwatchBinaryCacheCounters)
	defer cache.Close()
	watcher := &ProbeWatcher{binCache: cache}
	if _, err := watcher.resolveBinaryAttachInfo(42, path); err == nil {
		t.Fatal("invalid ELF accepted")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := watcher.resolveBinaryAttachInfo(42, path); err == nil || errors.Is(err, os.ErrNotExist) {
		t.Fatal("failure cache reread same inode", err)
	}
	if _, err := watcher.resolveBinaryAttachInfo(43, path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("new inode was suppressed", err)
	}
	cache.Set(42, &binaryResolveFailure{err: errors.New("old"), until: time.Now().Add(-time.Second)}, 1)
	cache.Wait()
	if _, err := watcher.resolveBinaryAttachInfo(42, path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("negative cache did not expire", err)
	}
}

func TestRuntimeMachineLayoutMatchesRealDWARF(t *testing.T) {
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	file, err := elf.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if file.Section(".debug_info") == nil {
		t.Skip("stripped test executable")
	}
	data, err := boundedDWARF(file)
	if err != nil {
		t.Fatal(err)
	}
	gm, err := getStructFieldOffsetFromDWARF(data, []string{"runtime.g"}, "m")
	if err != nil {
		t.Fatal(err)
	}
	curg, err := getStructFieldOffsetFromDWARF(data, []string{"runtime.m"}, "curg")
	if err != nil {
		t.Fatal(err)
	}
	version, known := resolveGoVersion(path, file)
	if !known {
		t.Fatal("unknown toolchain")
	}
	arch := "amd64"
	if file.Class == elf.ELFCLASS32 {
		arch = "386"
	}
	expectedGM, expectedCurg, verified := knownRuntimeMachineLayout(version, arch)
	if !verified || gm != expectedGM || curg != expectedCurg {
		t.Fatal("runtime machine layout changed", gm, curg, expectedGM, expectedCurg)
	}
}

func TestKnownX86MachineLayoutVersionBoundaries(t *testing.T) {
	for _, tc := range []struct {
		minor    int
		arch     string
		gm, curg uint64
	}{
		{15, "386", 24, 104}, {18, "386", 24, 104}, {19, "386", 24, 108}, {24, "386", 24, 108}, {25, "386", 24, 100}, {26, "386", 24, 100},
		{15, "amd64", 48, 192}, {24, "amd64", 48, 192}, {25, "amd64", 48, 184}, {26, "amd64", 48, 184},
	} {
		gm, curg, ok := knownRuntimeMachineLayout([2]int{1, tc.minor}, tc.arch)
		if !ok || gm != tc.gm || curg != tc.curg {
			t.Fatal(tc, gm, curg, ok)
		}
	}
	if _, _, ok := knownRuntimeMachineLayout([2]int{1, 27}, "amd64"); ok {
		t.Fatal("unknown future layout accepted")
	}
}

// Real file contents and build ID stay identical across a temporary read error.
// A failed section must not become a permanent "unsupported" build cache entry.
type faultedBinaryReader struct {
	file    *os.File
	ranges  [][2]int64
	corrupt bool
}

func (r faultedBinaryReader) ReadAt(p []byte, off int64) (int, error) {
	for _, interval := range r.ranges {
		if off < interval[1] && off+int64(len(p)) > interval[0] {
			if r.corrupt {
				n, err := r.file.ReadAt(p, off)
				clear(p[:n])
				return n, err
			}
			return 0, unix.EIO
		}
	}
	return r.file.ReadAt(p, off)
}
func TestBinaryTemporaryReadErrorDoesNotPoisonBuildCache(t *testing.T) {
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	elfFile, err := elf.NewFile(file)
	if err != nil {
		t.Fatal(err)
	}
	section := elfFile.Section(".gopclntab")
	if section == nil {
		t.Fatal("Go fixture has no pclntab")
	}
	key := binaryAnalysisKey(elfFile)
	if key == "" {
		t.Fatal("Go fixture has no verified build identity")
	}
	cache := newCache(procwatchBinaryCacheMaxCost, procwatchBinaryCacheCounters)
	defer cache.Close()
	fault := faultedBinaryReader{file: file, ranges: [][2]int64{{int64(section.Offset), int64(section.Offset + section.Size)}}}
	if symtab := elfFile.Section(".symtab"); symtab != nil {
		fault.ranges = append(fault.ranges, [2]int64{int64(symtab.Offset), int64(symtab.Offset + symtab.Size)})
	}
	got, err := analyzeBinaryResolve(bpfutil.NewReadBudgetReader(fault, 128<<20), cache)
	cache.Wait()
	if err == nil || !errors.Is(err, unix.EIO) || got != nil {
		t.Fatalf("temporary ELF read treated as supported/unsupported cached result: got=%+v err=%v", got, err)
	}
	if _, ok := cache.Get(key); ok {
		t.Fatal("temporary read failure poisoned shared build ID cache")
	}
	got, err = analyzeBinaryResolve(bpfutil.NewReadBudgetReader(file, 128<<20), cache)
	if err != nil || got == nil || !got.attachable {
		t.Fatalf("same inode/build did not recover after read failure: %+v %v", got, err)
	}
}

func TestBinaryReadErrorKeepsVerifiedSymbolFallback(t *testing.T) {
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	elfFile, err := elf.NewFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if elfFile.Section(".symtab") == nil {
		t.Skip("temporary go test binary has no fallback symtab; native compiled test verifies it")
	}
	section := elfFile.Section(".gopclntab")
	if section == nil {
		t.Fatal("no Go pclntab")
	}
	fault := faultedBinaryReader{file: file, ranges: [][2]int64{{int64(section.Offset), int64(section.Offset + section.Size)}}}
	got, err := analyzeBinaryResolve(bpfutil.NewReadBudgetReader(fault, 128<<20), nil)
	if err != nil || got == nil || !got.attachable || got.symbolSource != "symtab" {
		t.Fatalf("verified symbol fallback rejected after optional read error: %+v %v", got, err)
	}
}

func TestUnsupportedRepresentationDoesNotPoisonSharedBuildCache(t *testing.T) {
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	f, err := elf.NewFile(file)
	if err != nil {
		t.Fatal(err)
	}
	key := binaryAnalysisKey(f)
	section := f.Section(".gopclntab")
	if key == "" || section == nil {
		t.Fatal("fixture has no stable Go build identity")
	}
	broken := faultedBinaryReader{file: file, corrupt: true, ranges: [][2]int64{{int64(section.Offset), int64(section.Offset + section.Size)}}}
	if section := f.Section(".symtab"); section != nil {
		broken.ranges = append(broken.ranges, [2]int64{int64(section.Offset), int64(section.Offset + section.Size)})
	}
	cache := newCache(procwatchBinaryCacheMaxCost, procwatchBinaryCacheCounters)
	defer cache.Close()
	got, err := analyzeBinaryResolve(bpfutil.NewReadBudgetReader(broken, 128<<20), cache)
	if err != nil || got == nil || got.attachable {
		t.Fatalf("damaged representation should be unsupported: %+v %v", got, err)
	}
	cache.Wait()
	if _, ok := cache.Get(key); ok {
		t.Fatal("unsupported representation poisoned valid copies of same build")
	}
	got, err = analyzeBinaryResolve(bpfutil.NewReadBudgetReader(file, 128<<20), cache)
	if err != nil || got == nil || !got.attachable {
		t.Fatalf("valid copy of same build could not recover: %+v %v", got, err)
	}
}
