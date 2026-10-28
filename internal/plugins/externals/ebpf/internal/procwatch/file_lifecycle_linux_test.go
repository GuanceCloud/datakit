//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package procwatch

import (
	"bufio"
	"context"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
)

func TestMapsLongEscapedPathRemainsInCompleteSnapshot(t *testing.T) {
	directory := t.TempDir()
	// proc escapes newlines, so a valid pathname can exceed bufio's 4 KiB buffer.
	escaped := "/tmp/" + strings.Repeat(strings.Repeat("a\\012", 40)+"/", 25) + "libssl.so"
	raw := "00400000-00452000 r-xp 00000000 00:00 1 " + escaped + "\n"
	raw += "00600000-00652000 r-xp 00000000 00:00 2 /tmp/libcrypto.so\n"
	if err := os.WriteFile(filepath.Join(directory, "maps"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	remaining := int64(len(raw) + 1)
	libraries, err := readSharedLibrariesBudget(directory, regexp.MustCompile("lib(ssl|crypto)"), &remaining)
	if err != nil || len(libraries) != 2 || libraries[0] != unescapeProcPathField([]byte(escaped)) {
		t.Fatalf("long line lost from authoritative snapshot: libraries=%d err=%v", len(libraries), err)
	}
	if remaining != 1 {
		t.Fatalf("actual read accounting: %d", remaining)
	}
}

func TestMountInfoLongOverlayOptionsRemainReadable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mountinfo")
	lower := strings.Repeat("/layer:", 1000) + "/last"
	raw := "36 25 0:32 / / rw,relatime - overlay overlay rw,lowerdir=" + lower + "\n"
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	snapshot := readMounts(path)
	if snapshot == nil || len(snapshot.mounts) != 1 || snapshot.mounts[0].options["lowerdir"] != lower {
		t.Fatal("valid long mountinfo line was discarded")
	}
}

type pausedBinaryCache struct {
	entered chan struct{}
	resume  chan struct{}
}

func (c *pausedBinaryCache) Get(interface{}) (interface{}, bool) {
	close(c.entered)
	<-c.resume
	return &binaryResolveResult{skipReason: "test unsupported image"}, true
}
func (*pausedBinaryCache) Set(interface{}, interface{}, int64) bool { return false }
func (*pausedBinaryCache) Del(interface{})                          {}

func TestSlowBinaryAnalysisKeepsOwnershipUntilCompletion(t *testing.T) {
	t.Setenv("HOST_PROC", "/proc")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	catalog := NewCatalog(ctx, WithTracing(true), WithTraceAllProc(true), WithSelfPID(-1))
	cache := &pausedBinaryCache{entered: make(chan struct{}), resume: make(chan struct{})}
	watcher := &ProbeWatcher{catalog: catalog, binaries: newBinaryRegistry(), binCache: cache, Runtime: &bpfutil.Runtime{}}
	result := make(chan error, 1)
	go func() { result <- watcher.attachProcess(attachRequest{pid: os.Getpid(), procDirFD: -1}) }()
	select {
	case <-cache.entered:
	case err := <-result:
		t.Fatalf("analysis not reached: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("analysis did not start")
	}
	// Slow analysis must not stall process event handling or unrelated retirement.
	ownershipFree := watcher.TryLock()
	if ownershipFree {
		watcher.Unlock()
	}
	lifecycleFree := watcher.binaryLifeMu.TryLock()
	if lifecycleFree {
		watcher.binaryLifeMu.Unlock()
	}
	expired := watcher.binaries.CollectExpired(time.Now().Add(time.Hour))
	close(cache.resume)
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("analysis did not finish")
	}
	if !ownershipFree || !lifecycleFree {
		t.Fatal("slow analysis held a lifecycle/event mutex")
	}
	if len(expired) != 0 {
		t.Fatal("in-flight binary lost ownership while analysis was blocked")
	}
	if expired := watcher.binaries.CollectExpired(time.Now().Add(time.Hour)); len(expired) != 1 {
		t.Fatal("failed/unsupported analysis retained its reservation", len(expired))
	}
}

func TestProcTextLongFinalLineWithoutNewline(t *testing.T) {
	for _, size := range []int{4096, 8192, 9000} {
		raw := strings.Repeat("x", size)
		reader := bufio.NewReader(strings.NewReader(raw))
		line, err := readProcMapsLine(reader)
		if err != nil || string(line) != raw {
			t.Fatalf("size=%d bytes=%d err=%v", size, len(line), err)
		}
		if _, err := readProcMapsLine(reader); err != io.EOF {
			t.Fatal("missing final EOF", err)
		}
	}
}

func TestProcTextShortLineAddsNoAllocation(t *testing.T) {
	raw := "00400000-00452000 r-xp 00000000 00:00 1 /usr/lib/libssl.so\n"
	source := strings.NewReader(raw)
	reader := bufio.NewReader(source)
	valid := true
	allocations := testing.AllocsPerRun(1000, func() {
		source.Reset(raw)
		reader.Reset(source)
		line, err := readProcMapsLine(reader)
		if err != nil || len(line) != len(raw)-1 {
			valid = false
		}
	})
	if !valid || allocations != 0 {
		t.Fatal("ordinary record allocation/read failure", allocations, valid)
	}
}
