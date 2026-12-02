// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package tailer

// Rotation and empty-read tests. They count every message instead of
// collecting a set, so a line read twice fails as well as a line lost.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/require"

	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/logtail/openfile"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/metrics"
)

type countingFeeder struct {
	mu     sync.Mutex
	counts map[string]int
	order  []string
}

func newCountingFeeder() *countingFeeder {
	return &countingFeeder{counts: map[string]int{}}
}

func (f *countingFeeder) Feed(_ point.Category, pts []*point.Point, _ ...dkio.FeedOption) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, pt := range pts {
		if m, ok := pt.Get("message").(string); ok {
			f.counts[m]++
			f.order = append(f.order, m)
		}
	}
	return nil
}

func (f *countingFeeder) FeedLastError(string, ...metrics.LastErrorOption) {}

func (f *countingFeeder) snapshot() (map[string]int, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := make(map[string]int, len(f.counts))
	for k, v := range f.counts {
		c[k] = v
	}
	return c, append([]string(nil), f.order...)
}

func linesOf(prefix string, n int) string {
	var sb strings.Builder
	for i := 0; i < n; i++ {
		fmt.Fprintf(&sb, "%s-%d\n", prefix, i)
	}
	return sb.String()
}

func appendTo(t *testing.T, path, s string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o600)
	require.NoError(t, err)
	_, err = f.WriteString(s)
	require.NoError(t, err)
	require.NoError(t, f.Close())
}

func startTailer(t *testing.T, path string, feeder dkio.Feeder, extra ...Option) (stop func()) {
	t.Helper()
	opts := append([]Option{WithSource("test-rotate"), WithFromBeginning(true), WithFeeder(feeder)}, extra...)
	single, err := NewTailerSingle(path, opts...)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		single.Run(single.PrepareRun(ctx))
		close(done)
	}()
	return func() { cancel(); <-done }
}

// requireExactlyOnce fails unless every prefix-i line, i < n, was seen once.
func requireExactlyOnce(t *testing.T, counts map[string]int, prefix string, n int) {
	t.Helper()
	missing, dup := 0, 0
	for i := 0; i < n; i++ {
		switch c := counts[fmt.Sprintf("%s-%d", prefix, i)]; {
		case c == 0:
			missing++
		case c > 1:
			dup++
		}
	}
	require.Zerof(t, missing+dup, "%s: missing=%d dup=%d", prefix, missing, dup)
}

// TestSingleFollowsBackToBackRotations reproduces the docker json-file case
// where a log file is created at the watched path and rotated away again
// while the tailer is idle after reaching EOF. Every file that has lived at
// the path for longer than the idle poll must be read exactly once.
func TestSingleFollowsBackToBackRotations(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "container.log")
	require.NoError(t, os.WriteFile(path, []byte(linesOf("f1", 100)), 0o600))
	feeder := newCountingFeeder()
	stop := startTailer(t, path, feeder)

	// Let the tailer read f1 and go idle at EOF.
	time.Sleep(500 * time.Millisecond)

	// Rotate twice, 1 s apart, like docker json-file at ~10 MB/s with
	// max-size=10m: f2 exists at the path for 1 s only.
	require.NoError(t, os.Rename(path, path+".1"))
	require.NoError(t, os.WriteFile(path, []byte(linesOf("f2", 100)), 0o600))
	time.Sleep(time.Second)
	require.NoError(t, os.Rename(path+".1", path+".2"))
	require.NoError(t, os.Rename(path, path+".1"))
	require.NoError(t, os.WriteFile(path, []byte(linesOf("f3", 100)), 0o600))
	time.Sleep(4 * time.Second)
	stop()

	counts, _ := feeder.snapshot()
	for _, prefix := range []string{"f1", "f2", "f3"} {
		requireExactlyOnce(t, counts, prefix, 100)
	}
}

// TestSingleEmptyReadBackoff pins the poll schedule after EOF: 250 ms,
// doubling up to the 1 s cap, and back to the start as soon as data is read.
// The end-to-end rotation test cannot see the cap or the reset.
func TestSingleEmptyReadBackoff(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "c.log")
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	s, err := NewTailerSingle(path, WithSource("test-rotate"), WithFeeder(newCountingFeeder()))
	require.NoError(t, err)
	defer s.closeFile()

	want := []time.Duration{250 * time.Millisecond, 500 * time.Millisecond, time.Second, time.Second}
	for i, w := range want {
		require.False(t, s.handleEmptyRead())
		require.Equalf(t, w, s.emptyReadSleep, "step %d", i)
	}

	appendTo(t, path, "x\n")
	require.NoError(t, s.readOnce())
	require.Equal(t, time.Duration(0), s.emptyReadSleep, "data read must reset the backoff")
}

type rotationTestReader func([]byte) (int, error)

func (r rotationTestReader) Read(buf []byte) (int, error) { return r(buf) }

func TestSinglePinsReplacementWhileDraining(t *testing.T) {
	path := filepath.Join(t.TempDir(), "container.log")
	appendTo(t, path, "old\n")
	feeder := newCountingFeeder()
	s, err := NewTailerSingle(path, WithFromBeginning(true), WithFeeder(feeder))
	require.NoError(t, err)
	defer s.closeFile()
	require.NoError(t, os.Rename(path, path+".1"))
	appendTo(t, path, "middle\n")
	middleKey := openfile.FileKey(path)

	// Rotate once more during the first drain, before the tailer changes
	// its reader or records the identity of the middle file.
	var once sync.Once
	s.reader.SetReader(rotationTestReader(func(buf []byte) (int, error) {
		once.Do(func() {
			require.NoError(t, os.Rename(path, path+".2"))
			appendTo(t, path, "new\n")
		})
		return s.file.Read(buf)
	}))
	require.False(t, s.handleFileCheck())
	require.Equal(t, middleKey, s.recordKey)
	require.NoError(t, s.readOnce())
	require.False(t, s.handleFileCheck())
	require.NoError(t, s.readOnce())
	_, lines := feeder.snapshot()
	require.Equal(t, []string{"old", "middle", "new"}, lines)
}

func TestSingleKeepsActiveFileDuringRenameGap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	appendTo(t, path, "first\n")
	feed := newCountingFeeder()
	s, err := NewTailerSingle(path, WithFromBeginning(true), WithFeeder(feed), WithIgnoreDeadLog(time.Hour))
	require.NoError(t, err)
	defer s.closeFile()
	require.NoError(t, s.readOnce())

	require.NoError(t, os.Rename(path, path+".1"))
	require.False(t, s.handleFileCheck(), "a missing path can still have an active writer")
	appendTo(t, path+".1", "late\n")
	appendTo(t, path, "new\n")
	require.False(t, s.handleFileCheck())
	require.NoError(t, s.readOnce())
	_, lines := feed.snapshot()
	require.Equal(t, []string{"first", "late", "new"}, lines)

	require.NoError(t, os.Rename(path, path+".2"))
	stale := time.Now().Add(-2 * time.Hour)
	require.NoError(t, os.Chtimes(path+".2", stale, stale))
	require.True(t, s.handleFileCheck(), "retire the descriptor when it is idle and the path stays missing")
}

// A replacement may be visible to stat before the tailer's user can open it.
func TestSingleRetriesUnreadableRotation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "container.log")
	appendTo(t, path, "old\n")
	feeder := newCountingFeeder()
	s, err := NewTailerSingle(path, WithFromBeginning(true), WithFeeder(feeder), WithIgnoreDeadLog(time.Hour))
	require.NoError(t, err)
	defer s.closeFile()
	require.NoError(t, s.readOnce())
	oldFile, oldOffset := s.file, s.offset

	require.NoError(t, os.Rename(path, path+".1"))
	require.NoError(t, os.WriteFile(path, []byte("new\n"), 0o000))
	if f, err := os.Open(path); err == nil {
		require.NoError(t, f.Close())
		t.Skip("current user can read a file without read permissions")
	} else {
		require.ErrorIs(t, err, os.ErrPermission)
	}
	start := time.Now()
	require.False(t, s.handleFileRead())
	require.GreaterOrEqual(t, time.Since(start), minEmptyReadSleep)
	require.Same(t, oldFile, s.file)
	require.Equal(t, oldOffset, s.offset)

	stale := time.Now().Add(-2 * time.Hour)
	require.NoError(t, os.Chtimes(path, stale, stale))
	require.False(t, s.handleFileCheck(), "an unreadable replacement's old mtime must not retire the active descriptor")

	dir := filepath.Dir(path)
	require.NoError(t, os.Chmod(dir, 0o000))
	defer func() { _ = os.Chmod(dir, 0o700) }()
	require.False(t, s.handleFileCheck(), "an inaccessible directory must not retire the tailer")
	require.NoError(t, os.Chmod(dir, 0o700))

	appendTo(t, path+".1", "late\n")
	require.NoError(t, os.Chmod(path, 0o600))
	require.False(t, s.handleFileCheck())
	require.NoError(t, s.readOnce())
	_, lines := feeder.snapshot()
	require.Equal(t, []string{"old", "late", "new"}, lines)

	require.NoError(t, os.Chtimes(path, stale, stale))
	require.NoError(t, os.Chmod(dir, 0o000))
	require.True(t, s.handleFileCheck(), "an inaccessible path must still retire its idle descriptor")
}

// Lines appended to the old file right before it is renamed away are read
// once, and nothing is read again after the switch.
func TestSingleRotateKeepsTailOfOldFile(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "c.log")
	require.NoError(t, os.WriteFile(path, []byte(linesOf("f1", 100)), 0o600))
	feeder := newCountingFeeder()
	stop := startTailer(t, path, feeder)

	time.Sleep(700 * time.Millisecond)
	appendTo(t, path, linesOf("tail", 50))
	require.NoError(t, os.Rename(path, path+".1"))
	require.NoError(t, os.WriteFile(path, []byte(linesOf("f2", 100)), 0o600))
	time.Sleep(4 * time.Second)
	stop()

	counts, _ := feeder.snapshot()
	requireExactlyOnce(t, counts, "f1", 100)
	requireExactlyOnce(t, counts, "tail", 50)
	requireExactlyOnce(t, counts, "f2", 100)
}

// copytruncate where the new content is shorter than the old offset: the
// truncation is detected, the new lines are read once and old lines not again.
func TestSingleCopyTruncateShort(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "c.log")
	require.NoError(t, os.WriteFile(path, []byte(linesOf("f1", 100)), 0o600))
	feeder := newCountingFeeder()
	stop := startTailer(t, path, feeder)

	time.Sleep(700 * time.Millisecond)
	require.NoError(t, os.Truncate(path, 0))
	appendTo(t, path, linesOf("c", 20))
	time.Sleep(4 * time.Second)
	stop()

	counts, _ := feeder.snapshot()
	requireExactlyOnce(t, counts, "f1", 100)
	requireExactlyOnce(t, counts, "c", 20)
}

// kubelet/CRI layout: the tailed path is a symlink (/var/log/containers/x.log)
// to /var/log/pods/.../0.log; kubelet renames 0.log to 0.log.<timestamp> and
// creates a new 0.log. Same back-to-back timing as the docker case.
func TestSingleSymlinkKubeletRotation(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pods := filepath.Join(dir, "pods")
	ctrs := filepath.Join(dir, "containers")
	require.NoError(t, os.MkdirAll(pods, 0o700))
	require.NoError(t, os.MkdirAll(ctrs, 0o700))
	target := filepath.Join(pods, "0.log")
	link := filepath.Join(ctrs, "x.log")
	require.NoError(t, os.WriteFile(target, []byte(linesOf("f1", 100)), 0o600))
	require.NoError(t, os.Symlink(target, link))

	feeder := newCountingFeeder()
	stop := startTailer(t, link, feeder)
	time.Sleep(500 * time.Millisecond)
	require.NoError(t, os.Rename(target, target+".20261128-000001"))
	require.NoError(t, os.WriteFile(target, []byte(linesOf("f2", 100)), 0o600))
	time.Sleep(time.Second)
	require.NoError(t, os.Rename(target, target+".20261128-000002"))
	require.NoError(t, os.WriteFile(target, []byte(linesOf("f3", 100)), 0o600))
	time.Sleep(4 * time.Second)
	stop()

	counts, _ := feeder.snapshot()
	for _, p := range []string{"f1", "f2", "f3"} {
		requireExactlyOnce(t, counts, p, 100)
	}
}

func TestSingleRewindsObservedTruncation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	appendTo(t, path, "old\nx") // Part of the next physical line is already buffered.
	feed := newCountingFeeder()
	s, err := NewTailerSingle(path, WithFromBeginning(true), WithFeeder(feed))
	require.NoError(t, err)
	defer s.closeFile()
	require.NoError(t, s.readOnce())
	require.NoError(t, os.Truncate(path, 0))
	observed, err := os.Stat(path)
	require.NoError(t, err)
	require.True(t, s.isRotated(observed))

	appendTo(t, path, "new\nend\n")
	exit, err := s.reopen(observed)
	require.NoError(t, err)
	require.False(t, exit)
	require.NoError(t, s.readOnce())
	_, lines := feed.snapshot()
	require.Equal(t, []string{"old", "new", "end"}, lines)
}

func TestSingleEmptyLinesDoNotDelayMultilineFlush(t *testing.T) {
	for _, tc := range []struct {
		name, first, blank, want string
		mode                     Mode
	}{
		{"file", "START record", "", "START record", FileMode},
		{"docker", `{"log":"START record\n","stream":"stdout"}`, `{"log":"\n","stream":"stdout"}`, "START record\n", DockerJSONLogMode},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "app.log")
			appendTo(t, path, tc.first+"\n")
			feed := newCountingFeeder()
			opts := append(multilineOpts(), WithFromBeginning(true), WithFeeder(feed), WithTextParserMode(tc.mode))
			s, err := NewTailerSingle(path, opts...)
			require.NoError(t, err)
			defer s.closeFile()
			require.NoError(t, s.readOnce())
			s.multilineWritten = time.Now().Add(-checkInterval)
			appendTo(t, path, tc.blank+"\n")
			require.NoError(t, s.readOnce()) // More data arrived, so the tailer has not observed EOF.
			_, lines := feed.snapshot()
			require.Equal(t, []string{tc.want}, lines)
		})
	}
}

func multilineOpts() []Option {
	return []Option{EnableMultiline(true), WithMultilinePattern("^START"), WithMaxMultilineLength(1 << 20)}
}

// A writer that emits a multiline record line by line leaves the tailer at
// EOF between the lines, several polls in a row. The record must still arrive
// whole, and the last record must be flushed once the file stays idle.
func TestSingleMultilineSpansEmptyReads(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "c.log")
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	feeder := newCountingFeeder()
	stop := startTailer(t, path, feeder, multilineOpts()...)
	time.Sleep(500 * time.Millisecond)

	// 1.2 s gaps: longer than the 1 s poll cap, shorter than the 3 s flush.
	appendTo(t, path, "START-0\n")
	time.Sleep(1200 * time.Millisecond)
	appendTo(t, path, "  cont-0-a\n")
	time.Sleep(1200 * time.Millisecond)
	appendTo(t, path, "  cont-0-b\n")
	time.Sleep(300 * time.Millisecond)
	appendTo(t, path, "START-1\n")
	time.Sleep(5 * time.Second)
	stop()

	_, order := feeder.snapshot()
	require.Equal(t, []string{"START-0\n  cont-0-a\n  cont-0-b", "START-1"}, order)
}

// docker json-file rotates by size, so a multiline record can start at the end
// of the old file and continue at the start of the new one. The buffer is kept
// across the switch and the record arrives whole. (A continuation line at the
// start of a new file is therefore glued to the old file's last record even if
// it does not belong to it; main behaves the same.)
func TestSingleMultilineSpansRotation(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "c.log")
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	feeder := newCountingFeeder()
	stop := startTailer(t, path, feeder, multilineOpts()...)
	time.Sleep(500 * time.Millisecond)

	appendTo(t, path, "START-a\n  cont-a-1\n")
	time.Sleep(300 * time.Millisecond)
	require.NoError(t, os.Rename(path, path+".1"))
	require.NoError(t, os.WriteFile(path, []byte("  cont-a-2\n  cont-a-3\nSTART-b\n  cont-b-1\n"), 0o600))
	time.Sleep(5 * time.Second)
	stop()

	_, order := feeder.snapshot()
	require.Equal(t, []string{"START-a\n  cont-a-1\n  cont-a-2\n  cont-a-3", "START-b\n  cont-b-1"}, order)
}
