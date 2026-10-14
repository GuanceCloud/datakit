//go:build linux

package dumpstd

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDumpStderrWriteFailureDoesNotLeakFD(t *testing.T) {
	if _, err := os.Stat("/dev/full"); err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "externals"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/dev/full", filepath.Join(dir, "externals", "datakit-ebpf.stderr")); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	for n := 0; n < 128; n++ {
		if err := DumpStderr2File(dir); err == nil {
			t.Fatal("disk-full write succeeded")
		}
	}
	after, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	if len(after) > len(before)+1 {
		t.Fatal("stderr write errors leaked file descriptors", len(before), len(after))
	}
}
