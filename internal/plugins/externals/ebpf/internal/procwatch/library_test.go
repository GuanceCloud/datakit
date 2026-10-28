//go:build linux
// +build linux

package procwatch

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
)

func TestLibraryTrackerScanDetectsChanges(t *testing.T) {
	var attached []string
	var detached []string

	tracker, err := NewLibraryTracker([]HookRule{
		{
			Re: regexp.MustCompile(`\.so$`),
			Attach: func(target LibraryTarget) error {
				path := target.Path
				attached = append(attached, path)
				return nil
			},
			Detach: func(target LibraryTarget) error {
				path := target.Path
				detached = append(detached, path)
				return nil
			},
		},
	})
	if err != nil {
		t.Fatalf("new tracker: %v", err)
	}

	current := map[string]struct{}{
		"/tmp/libssl.so": {},
	}
	now := time.Unix(1000, 0)
	tracker.now = func() time.Time { return now }
	tracker.targetFn = fakeLibraryTarget
	tracker.scanFn = func(*regexp.Regexp) map[string]struct{} {
		out := make(map[string]struct{}, len(current))
		for path := range current {
			out[path] = struct{}{}
		}
		return out
	}

	if !tracker.Scan() {
		t.Fatal("expected first scan to report changes")
	}
	if got := attached; !reflect.DeepEqual(got, []string{"/tmp/libssl.so"}) {
		t.Fatalf("attached = %v, want [/tmp/libssl.so]", got)
	}

	attached = nil
	if tracker.Scan() {
		t.Fatal("expected unchanged scan to report no changes")
	}
	if len(attached) != 0 || len(detached) != 0 {
		t.Fatalf("unexpected callbacks on unchanged scan: attached=%v detached=%v", attached, detached)
	}

	current = map[string]struct{}{
		"/tmp/libcrypto.so": {},
	}
	if !tracker.Scan() {
		t.Fatal("expected changed library set to report changes")
	}
	if got := attached; !reflect.DeepEqual(got, []string{"/tmp/libcrypto.so"}) {
		t.Fatalf("attached = %v, want [/tmp/libcrypto.so]", got)
	}
	if len(detached) != 0 {
		t.Fatal("restart grace detached the old library immediately")
	}
	now = now.Add(procwatchDetachGracePeriod)
	tracker.Scan()
	if got := detached; !reflect.DeepEqual(got, []string{"/tmp/libssl.so"}) {
		t.Fatalf("detached = %v, want [/tmp/libssl.so]", got)
	}
}

func TestLibraryDiscoveryIntervalCannotBackOffPastFiveSeconds(t *testing.T) {
	for _, tc := range []struct{ input, want time.Duration }{{0, 5 * time.Second}, {time.Second, time.Second}, {30 * time.Second, 5 * time.Second}, {5 * time.Minute, 5 * time.Second}} {
		if got := libraryScanInterval(tc.input); got != tc.want {
			t.Fatalf("interval %s: %s", tc.input, got)
		}
	}
}

func TestLibraryTrackerScansImmediatelyAndJoinsOnStop(t *testing.T) {
	tracker, err := NewLibraryTracker([]HookRule{
		{
			Re:     regexp.MustCompile(`\.so$`),
			Attach: func(LibraryTarget) error { return nil },
			Detach: func(LibraryTarget) error { return nil },
		},
	})
	if err != nil {
		t.Fatalf("new tracker: %v", err)
	}

	var scans atomic.Int32
	scanned := make(chan struct{}, 1)
	tracker.targetFn = fakeLibraryTarget
	tracker.scanFn = func(*regexp.Regexp) map[string]struct{} {
		scans.Add(1)
		select {
		case scanned <- struct{}{}:
		default:
		}
		return nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	tracker.Run(ctx, time.Second)
	select {
	case <-scanned:
	case <-time.After(time.Second):
		t.Fatal("initial TLS discovery was delayed")
	}
	cancel()
	tracker.Wait()

	if atomic.LoadInt32(&tracker.running) != 0 || scans.Load() != 1 {
		t.Fatal("library watcher did not stop")
	}
}

func TestLibraryAttachFailureIsRetried(t *testing.T) {
	attempts := 0
	tracker, err := NewLibraryTracker([]HookRule{{Re: regexp.MustCompile(`libssl`), Attach: func(LibraryTarget) error {
		attempts++
		if attempts == 1 {
			return errors.New("temporary attach failure")
		}
		return nil
	}, Detach: func(LibraryTarget) error { return nil }}})
	if err != nil {
		t.Fatal(err)
	}
	tracker.targetFn = fakeLibraryTarget
	tracker.scanFn = func(*regexp.Regexp) map[string]struct{} { return map[string]struct{}{"/test/libssl.so": {}} }
	now := time.Now()
	tracker.now = func() time.Time { return now }
	tracker.Scan()
	if len(tracker.bindings) != 0 {
		t.Fatal("failed library reported available")
	}
	now = now.Add(time.Second)
	tracker.Scan()
	if attempts != 2 || len(tracker.bindings) != 1 {
		t.Fatal("failed library not retried")
	}
	tracker.Scan()
	if attempts != 2 {
		t.Fatal("available library attached repeatedly")
	}
}

func TestLibraryShutdownDetachesPreviouslyObservedLibraries(t *testing.T) {
	detached := ""
	tracker, err := NewLibraryTracker([]HookRule{{Re: regexp.MustCompile(`libssl`), Attach: func(LibraryTarget) error { return nil }, Detach: func(target LibraryTarget) error {
		path := target.Path
		detached = path
		return nil
	}}})
	if err != nil {
		t.Fatal(err)
	}
	tracker.targetFn = fakeLibraryTarget
	tracker.scanFn = func(*regexp.Regexp) map[string]struct{} { return map[string]struct{}{"/test/libssl.so": {}} }
	tracker.Scan()
	tracker.targetFn = fakeLibraryTarget
	tracker.scanFn = func(*regexp.Regexp) map[string]struct{} { return nil }
	tracker.Clean()
	if detached != "/test/libssl.so" || len(tracker.bindings) != 0 {
		t.Fatal("exited process left an attached library behind")
	}
}

func TestLibraryTrackerDeduplicatesHardlinkAliases(t *testing.T) {
	dir := t.TempDir()
	one := filepath.Join(dir, "libssl-one.so")
	two := filepath.Join(dir, "libssl-two.so")
	if err := os.WriteFile(one, []byte("one inode"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(one, two); err != nil {
		t.Fatal(err)
	}
	attaches := 0
	tracker, err := NewLibraryTracker([]HookRule{{Re: regexp.MustCompile(`libssl`), Attach: func(LibraryTarget) error { attaches++; return nil }, Detach: func(LibraryTarget) error { return nil }}})
	if err != nil {
		t.Fatal(err)
	}
	tracker.targetFn = resolveLibraryTarget
	tracker.scanFn = func(*regexp.Regexp) map[string]struct{} { return map[string]struct{}{one: {}, two: {}} }
	tracker.Scan()
	if attaches != 1 {
		t.Fatalf("same inode attached %d times through aliases", attaches)
	}
}

func fakeLibraryTarget(path string) (LibraryTarget, error) {
	// Synthetic path callbacks test discovery/retry without filesystem fixtures.
	return LibraryTarget{Path: path, identity: fakeLibraryIdentity(path)}, nil
}

func fakeLibraryIdentity(path string) uint64 {
	sum := sha256.Sum256([]byte(path))
	return binary.BigEndian.Uint64(sum[:])
}

func TestLibraryAliasesRetainBindingUntilLastReference(t *testing.T) {
	dir := t.TempDir()
	one := filepath.Join(dir, "libssl-one.so")
	two := filepath.Join(dir, "libssl-two.so")
	if err := os.WriteFile(one, []byte("one inode"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(one, two); err != nil {
		t.Fatal(err)
	}
	attaches, detaches := 0, 0
	tracker, err := NewLibraryTracker([]HookRule{{Re: regexp.MustCompile(`libssl`), Attach: func(LibraryTarget) error { attaches++; return nil }, Detach: func(LibraryTarget) error { detaches++; return nil }}})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1000, 0)
	tracker.now = func() time.Time { return now }
	tracker.targetFn = resolveLibraryTarget
	current := map[string]struct{}{one: {}, two: {}}
	tracker.scanFn = func(*regexp.Regexp) map[string]struct{} { return current }
	tracker.Scan()
	if err := os.Remove(one); err != nil {
		t.Fatal(err)
	}
	delete(current, one)
	tracker.Scan()
	if attaches != 1 || detaches != 0 {
		t.Fatal("alias exit churned a live probe", attaches, detaches)
	}
	// Same pathname with a fresh inode must be a fresh attachment generation.
	replacement := filepath.Join(dir, "replacement")
	if err := os.WriteFile(replacement, []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, two); err != nil {
		t.Fatal(err)
	}
	tracker.Scan()
	if attaches != 2 || detaches != 0 {
		t.Fatal("replacement was delayed or old library detached without grace", attaches, detaches)
	}
	now = now.Add(procwatchDetachGracePeriod)
	tracker.Scan()
	if attaches != 2 || detaches != 1 {
		t.Fatal("replaced inode reused old offsets", attaches, detaches)
	}
	clear(current)
	tracker.Scan()
	now = now.Add(procwatchDetachGracePeriod)
	tracker.Scan()
	if detaches != 2 || len(tracker.bindings) != 0 {
		t.Fatal("last alias leaked a probe", detaches)
	}
}

func TestLibraryDetachFailureKeepsOwnedReferenceForRetry(t *testing.T) {
	fail := true
	attempts := 0
	tracker, err := NewLibraryTracker([]HookRule{{Re: regexp.MustCompile(`libssl`), Attach: func(LibraryTarget) error { return nil }, Detach: func(LibraryTarget) error {
		attempts++
		if fail {
			return errors.New("transient detach")
		}
		return nil
	}}})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1000, 0)
	tracker.now = func() time.Time { return now }
	tracker.targetFn = fakeLibraryTarget
	current := map[string]struct{}{"/test/libssl.so": {}}
	tracker.scanFn = func(*regexp.Regexp) map[string]struct{} { return current }
	tracker.Scan()
	clear(current)
	tracker.Scan()
	now = now.Add(procwatchDetachGracePeriod)
	tracker.Scan()
	if len(tracker.bindings) != 1 {
		t.Fatal("failed detach discarded ownership")
	}
	fail = false
	tracker.Scan()
	if attempts != 2 || len(tracker.bindings) != 0 {
		t.Fatal("detach was not retried", attempts)
	}
}

func TestLibraryTrackerStatusFollowsAliasAndLifetime(t *testing.T) {
	paths := map[string]struct{}{"/old-lib.so": {}}
	now := time.Now()
	fail := true
	tracker, err := NewLibraryTracker([]HookRule{{Re: regexp.MustCompile(`lib.so$`), Attach: func(LibraryTarget) error {
		if fail {
			return errors.New("test failure")
		}
		return nil
	}}})
	if err != nil {
		t.Fatal(err)
	}
	tracker.now = func() time.Time { return now }
	tracker.scanFn = func(*regexp.Regexp) map[string]struct{} { return paths }
	tracker.targetFn = func(path string) (LibraryTarget, error) { return LibraryTarget{Path: path, identity: 0xf13}, nil }
	uid := libraryProbeUID(libraryKey{identity: 0xf13, rule: 0})
	t.Cleanup(func() { exporter.RemoveLibraryProbeStatus(uid) })
	tracker.Scan()
	now = now.Add(time.Second)
	fail = false
	paths = map[string]struct{}{"/new-lib.so": {}}
	tracker.Scan()
	found := false
	for _, status := range exporter.SnapshotKernelFunctionStatus() {
		if status.Program == uid {
			found = true
			if status.Symbol != "/new-lib.so" || status.Status != "ok" {
				t.Fatal("alias retained failure", status)
			}
		}
	}
	if !found {
		t.Fatal("live status missing")
	}
	paths = map[string]struct{}{}
	tracker.Scan()
	now = now.Add(procwatchDetachGracePeriod)
	tracker.Scan()
	for _, status := range exporter.SnapshotKernelFunctionStatus() {
		if status.Program == uid {
			t.Fatal("detached library status retained", status)
		}
	}
	fail = true
	paths = map[string]struct{}{"/old-lib.so": {}}
	tracker.Scan()
	paths = map[string]struct{}{}
	tracker.Scan()
	for _, status := range exporter.SnapshotKernelFunctionStatus() {
		if status.Program == uid {
			t.Fatal("canceled retry status retained", status)
		}
	}
}

func TestLibraryRestartGapDoesNotReattachProbes(t *testing.T) {
	now := time.Unix(1000, 0)
	current := map[string]struct{}{"/test/libssl.so": {}}
	attaches, detaches := 0, 0
	tracker, err := NewLibraryTracker([]HookRule{{
		Re:     regexp.MustCompile("libssl"),
		Attach: func(LibraryTarget) error { attaches++; return nil },
		Detach: func(LibraryTarget) error { detaches++; return nil },
	}})
	if err != nil {
		t.Fatal(err)
	}
	tracker.now = func() time.Time { return now }
	tracker.targetFn = fakeLibraryTarget
	tracker.scanFn = func(*regexp.Regexp) map[string]struct{} { return current }
	tracker.Scan()
	for round := 0; round < 100; round++ {
		clear(current)
		tracker.Scan()
		now = now.Add(time.Second)
		current["/test/libssl.so"] = struct{}{}
		tracker.Scan()
	}
	if attaches != 1 || detaches != 0 {
		t.Fatalf("restart gaps churned probes: attach=%d detach=%d", attaches, detaches)
	}
	clear(current)
	tracker.Scan()
	now = now.Add(procwatchDetachGracePeriod)
	tracker.Scan()
	if attaches != 1 || detaches != 1 || len(tracker.bindings) != 0 {
		t.Fatalf("idle probe retained: attach=%d detach=%d bindings=%d", attaches, detaches, len(tracker.bindings))
	}
}

func TestLibraryIdleGraceYieldsToWholeNewSet(t *testing.T) {
	attaches, detaches := 0, 0
	tracker, err := NewLibraryTracker([]HookRule{{
		Re:     regexp.MustCompile("."),
		Attach: func(LibraryTarget) error { attaches++; return nil },
		Detach: func(LibraryTarget) error { detaches++; return nil },
	}})
	if err != nil {
		t.Fatal(err)
	}
	tracker.bindings = make(map[libraryKey]libraryBinding, libraryInventoryLimit)
	for n := 0; n < libraryInventoryLimit; n++ {
		tracker.bindings[libraryKey{identity: uint64(n + 1)}] = libraryBinding{target: LibraryTarget{UID: "idle-" + strconv.Itoa(n)}}
	}
	paths := map[string]struct{}{"1": {}} // One existing library remains active.
	for n := 0; n < 100; n++ {
		paths[strconv.Itoa(libraryInventoryLimit+n+1)] = struct{}{}
	}
	tracker.scanFn = func(*regexp.Regexp) map[string]struct{} { return paths }
	tracker.targetFn = func(path string) (LibraryTarget, error) {
		key, err := strconv.ParseUint(path, 10, 64)
		return LibraryTarget{Path: path, identity: key}, err
	}
	tracker.Scan()
	if attaches != 100 || detaches != 100 || len(tracker.bindings) != libraryInventoryLimit {
		t.Fatalf("grace blocked discovery: attach=%d detach=%d bindings=%d", attaches, detaches, len(tracker.bindings))
	}
	if _, ok := tracker.bindings[libraryKey{identity: 1}]; !ok {
		t.Fatal("live target evicted")
	}
}

func TestLibraryGroupValidatesAllAddressesBeforeFileWork(t *testing.T) {
	err := attachLibraryProgramsWithUID(&bpfutil.Runtime{}, "not-opened", "not-opened", "test",
		[]string{"uprobe__first", "uprobe__missing"}, map[string]uint64{"first": 123})
	if err == nil || !strings.Contains(err.Error(), "unresolved TLS symbol missing") {
		t.Fatal("group started I/O before validating all offsets", err)
	}
}

func TestLibraryIdleGraceYieldsOnKernelResourcePressure(t *testing.T) {
	current := map[string]struct{}{"/test/old.so": {}}
	occupied := false
	attempts, detaches := 0, 0
	tracker, err := NewLibraryTracker([]HookRule{{
		Re: regexp.MustCompile("[.]so$"),
		Attach: func(target LibraryTarget) error {
			if target.Path == "/test/old.so" {
				occupied = true
				return nil
			}
			attempts++
			if occupied {
				return errors.Join(errors.New("wrapped attach failure"), unix.EMFILE)
			}
			return nil
		},
		Detach: func(LibraryTarget) error { occupied = false; detaches++; return nil },
	}})
	if err != nil {
		t.Fatal(err)
	}
	tracker.targetFn = fakeLibraryTarget
	tracker.scanFn = func(*regexp.Regexp) map[string]struct{} { return current }
	tracker.Scan()
	current = map[string]struct{}{"/test/new.so": {}}
	tracker.Scan()
	if attempts != 2 || detaches != 1 || len(tracker.bindings) != 1 || len(tracker.retries) != 0 {
		t.Fatalf("idle grace consumed new target resources: attempts=%d detaches=%d bindings=%d retries=%d", attempts, detaches, len(tracker.bindings), len(tracker.retries))
	}
}
