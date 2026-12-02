// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package tailer

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/logger"
	"github.com/stretchr/testify/require"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/goroutine"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/logtail/fileprovider"
)

func TestTailerOptionsUpdateKeepsLatest(t *testing.T) {
	tailer := newLoopTestTailer(false)
	for i := range 20 {
		require.NoError(t, tailer.UpdateOptions([]Option{WithSource(fmt.Sprintf("source-%d", i))}))
	}
	select {
	case opts := <-tailer.updates.pending:
		require.Equal(t, "source-19", buildConfig(opts).source)
	default:
		t.Fatal("latest options were not queued")
	}
}

func newLoopTestTailer(shortScanEnabled bool) *Tailer {
	return &Tailer{
		shutdownChan:      make(chan struct{}),
		updates:           optionUpdates{pending: make(chan []Option, 1)},
		fileWatcher:       fileprovider.NewNopInotify(),
		shortScanEnabled:  shortScanEnabled,
		log:               logger.SLogger("tailer/test"),
		g:                 goroutine.NewGroup(goroutine.Option{Name: "tailer-test"}),
		monitoredFiles:    map[string]*Single{},
		additionalOptions: nil,
	}
}

func runLoopAndCapturePanic(t *testing.T, tailer *Tailer, shortTick, longTick, runFor time.Duration) (panicked bool) {
	t.Helper()

	panicCh := make(chan interface{}, 1)
	done := make(chan struct{})

	go func() {
		defer close(done)
		defer func() {
			if r := recover(); r != nil {
				panicCh <- r
			}
		}()

		shortTicker := time.NewTicker(shortTick)
		defer shortTicker.Stop()
		longTicker := time.NewTicker(longTick)
		defer longTicker.Stop()

		tailer.runEventLoop(shortTicker, longTicker)
	}()

	time.Sleep(runFor)
	select {
	case <-tailer.shutdownChan:
	default:
		close(tailer.shutdownChan)
	}

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("event loop did not exit in time")
	}

	select {
	case <-panicCh:
		return true
	default:
		return false
	}
}

func TestRunEventLoopShortScanDisabledSkipsShortTicker(t *testing.T) {
	tailer := newLoopTestTailer(false)
	// fileScanner is intentionally nil: if short scan executes, it panics.
	panicked := runLoopAndCapturePanic(t, tailer, 5*time.Millisecond, 1*time.Second, 80*time.Millisecond)
	require.False(t, panicked)
}

func TestRunEventLoopShortScanEnabledTriggersShortTickerScan(t *testing.T) {
	tailer := newLoopTestTailer(true)
	// fileScanner is intentionally nil: short tick should trigger scan and panic.
	panicked := runLoopAndCapturePanic(t, tailer, 5*time.Millisecond, 1*time.Second, 80*time.Millisecond)
	require.True(t, panicked)
}

func TestInitializeFileProvidersInotifySuccessDisablesShortScan(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("inotify success path is Linux-only")
	}

	tmpDir := t.TempDir()
	pattern := filepath.Join(tmpDir, "app.log")
	tailer := &Tailer{
		log: logger.SLogger("tailer/test"),
	}

	err := tailer.initializeFileProviders([]string{pattern}, defaultConfig())
	require.NoError(t, err)
	require.False(t, tailer.shortScanEnabled)
	require.NotNil(t, tailer.fileWatcher)
	require.NoError(t, tailer.fileWatcher.Close())
}

func TestInitializeFileProvidersInotifyFallbackEnablesShortScan(t *testing.T) {
	tailer := &Tailer{
		log: logger.SLogger("tailer/test"),
	}

	invalidPattern := filepath.Join("/path/does/not/exist", fmt.Sprintf("tailer-%d.log", time.Now().UnixNano()))
	err := tailer.initializeFileProviders([]string{invalidPattern}, defaultConfig())
	require.NoError(t, err)
	require.True(t, tailer.shortScanEnabled)
	require.NotNil(t, tailer.fileWatcher)
	require.NoError(t, tailer.fileWatcher.Close())
}

func TestSidecarDrainsRotatedAndNewFilesOnClose(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.log"), filepath.Join(dir, "b.log")
	appendTo(t, a, "old a\n")
	appendTo(t, b, "old b\n")
	feed := newCountingFeeder()
	files, err := NewTailer([]string{filepath.Join(dir, "*.log")}, WithSource("sidecar-close"),
		WithLogfwdSidecar(context.Background()), WithFromBeginning(true), WithFeeder(feed))
	require.NoError(t, err)
	// Exercise final discovery without relying on the timing of file events.
	require.NoError(t, files.fileWatcher.Close())
	files.fileWatcher = fileprovider.NewNopInotify()
	done := make(chan struct{})
	go func() {
		defer close(done)
		files.Start()
	}()
	stop := sync.OnceFunc(func() { files.Close(); <-done })
	defer stop()

	require.Eventually(t, func() bool {
		counts, _ := feed.snapshot()
		return counts["old a"] == 1 && counts["old b"] == 1
	}, 5*time.Second, 10*time.Millisecond)
	appendTo(t, a, "tail a\n")
	appendTo(t, b, "tail b\n")
	require.NoError(t, os.Rename(a, a+".archive"))
	require.NoError(t, os.Rename(b, filepath.Join(dir, "b-rotated.log")))
	appendTo(t, a, "replacement a\n")
	appendTo(t, b, "replacement b\n")
	appendTo(t, filepath.Join(dir, "new.log"), "new file\n")
	stop()

	counts, _ := feed.snapshot()
	require.Equal(t, map[string]int{
		"old a": 1, "old b": 1, "tail a": 1, "tail b": 1,
		"replacement a": 1, "replacement b": 1, "new file": 1,
	}, counts)
}

func TestSidecarFinalScanSkipsDrainedArchive(t *testing.T) {
	dir := t.TempDir()
	active := filepath.Join(dir, "app.log")
	appendTo(t, active, "sent before rotation\n")
	feed := newCountingFeeder()
	files, err := NewTailer([]string{filepath.Join(dir, "*.log")}, WithSource("sidecar-final-scan"),
		WithLogfwdSidecar(context.Background()), WithFeeder(feed))
	require.NoError(t, err)
	// Leave new paths for the final scan while the active reader follows rotation.
	require.NoError(t, files.fileWatcher.Close())
	files.fileWatcher = fileprovider.NewNopInotify()
	done := make(chan struct{})
	go func() {
		defer close(done)
		files.Start()
	}()
	stop := sync.OnceFunc(func() { files.Close(); <-done })
	defer stop()

	waitFor := func(line string) {
		t.Helper()
		require.Eventually(t, func() bool {
			counts, _ := feed.snapshot()
			return counts[line] == 1
		}, 5*time.Second, 10*time.Millisecond)
	}
	waitFor("sent before rotation")
	appendTo(t, active, "drained during rotation\n")
	require.NoError(t, os.Rename(active, filepath.Join(dir, "app-rotated.log")))
	appendTo(t, active, "sent after rotation\n")
	waitFor("sent after rotation")
	appendTo(t, active, "active tail\n")
	appendTo(t, filepath.Join(dir, "new.log"), "new file\n")
	stop()

	counts, _ := feed.snapshot()
	require.Equal(t, map[string]int{
		"sent before rotation": 1, "sent after rotation": 1,
		"drained during rotation": 1, "active tail": 1, "new file": 1,
	}, counts)
}

func TestSidecarFinalScanChecksDrainedFileMetadata(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	appendTo(t, path, "drained\n")
	drained, err := os.Stat(path)
	require.NoError(t, err)
	oldReader := &Single{}
	oldReader.sidecarFiles.Store(&sidecarFileIdentities{drained: drained})
	files := &Tailer{monitoredFiles: map[string]*Single{path: oldReader}}
	require.True(t, files.coveredByReader(drained))

	// Keep the same inode and vary one metadata field at a time.
	changedTime := drained.ModTime().Add(time.Hour)
	require.NoError(t, os.Chtimes(path, changedTime, changedTime))
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.True(t, os.SameFile(drained, info))
	require.False(t, files.coveredByReader(info), "modification time changed")

	appendTo(t, path, "more\n")
	require.NoError(t, os.Chtimes(path, drained.ModTime(), drained.ModTime()))
	info, err = os.Stat(path)
	require.NoError(t, err)
	require.True(t, os.SameFile(drained, info))
	require.False(t, files.coveredByReader(info), "size changed")
}
