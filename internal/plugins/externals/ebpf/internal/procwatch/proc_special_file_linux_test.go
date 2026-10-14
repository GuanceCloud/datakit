//go:build linux

package procwatch

import (
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestProcScanRejectsReplacedSpecialFiles(t *testing.T) {
	for _, kind := range []string{"maps", "mountinfo", "task", "inventory", "stat", "stat_writer"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, kind)
			if err := unix.Mkfifo(path, 0600); err != nil {
				t.Fatal(err)
			}
			if kind == "stat_writer" {
				fd, err := unix.Open(path, unix.O_RDWR|unix.O_NONBLOCK, 0)
				if err != nil {
					t.Fatal(err)
				}
				defer unix.Close(fd) //nolint:errcheck
			}
			done := make(chan bool, 1)
			go func() {
				switch kind {
				case "stat", "stat_writer":
					data, err := readProcStat(path)
					done <- err != nil || len(data) == 0
				case "maps":
					_, err := readSharedLibraries(root, nil)
					done <- err != nil
				case "mountinfo":
					done <- readMounts(path) == nil
				case "task":
					done <- len(liveThreadProcPaths(root)) == 0
				case "inventory":
					_, err := scanProcessDirectory(path)
					done <- err != nil
				}
			}()
			select {
			case rejected := <-done:
				if !rejected {
					t.Fatal("special file accepted as complete scan")
				}
			case <-time.After(time.Second):
				// Release a failed blocking-open implementation before temp cleanup.
				if fd, err := unix.Open(path, unix.O_RDWR|unix.O_NONBLOCK, 0); err == nil {
					unix.Close(fd)
				}
				t.Fatal("proc scan blocked on replaced FIFO")
			}
		})
	}
}

func TestProcScansReadRealProcFiles(t *testing.T) {
	root := "/proc/self"
	if data, err := readProcStat(filepath.Join(root, "stat")); err != nil || len(data) == 0 {
		t.Fatal("real proc stat rejected", err)
	}
	if mounts := readMounts(filepath.Join(root, "mountinfo")); mounts == nil || len(mounts.mounts) == 0 {
		t.Fatal("real proc mountinfo rejected")
	}
	if _, err := readSharedLibraries(root, nil); err != nil {
		t.Fatal("real proc maps rejected", err)
	}
	if ids, err := scanProcessDirectory("/proc"); err != nil || len(ids) == 0 {
		t.Fatal("real proc directory rejected", ids, err)
	}
}
