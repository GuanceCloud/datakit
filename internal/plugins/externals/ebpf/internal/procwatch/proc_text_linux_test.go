//go:build linux

package procwatch

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestProcTextPinnedDirectoryAndLimits(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "process")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "environ"), []byte("A=1\x00B=2345\x00"), 0600); err != nil {
		t.Fatal(err)
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	if err := os.Rename(path, path+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "environ"), []byte("NEW=1\x00"), 0600); err != nil {
		t.Fatal(err)
	}
	data, err := readProcFileAtTruncated(fd, "environ", 8)
	if err != nil || string(data) != "A=1\x00" {
		t.Fatalf("pinned/truncated: %q, %v", data, err)
	}
	if data, err := readProcFileAt(fd, "environ", 8); err == nil || data != nil {
		t.Fatalf("partial snapshot accepted: %q, %v", data, err)
	}
	data, err = readProcFile(filepath.Join(path, "environ"), 6)
	if err != nil || string(data) != "NEW=1\x00" {
		t.Fatalf("exact boundary: %q, %v", data, err)
	}
}

func TestProcTextPinnedIdlePipeDoesNotBlock(t *testing.T) {
	path := t.TempDir()
	if err := unix.Mkfifo(filepath.Join(path, "stat"), 0600); err != nil {
		t.Fatal(err)
	}
	producer, err := unix.Open(filepath.Join(path, "stat"), unix.O_RDWR|unix.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(producer)
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	done := make(chan error, 1)
	go func() { _, err := readProcFileAt(fd, "stat", 4096); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("idle pipe published complete snapshot")
		}
	case <-time.After(time.Second):
		t.Fatal("proc text reader waited for idle producer")
	}
}

func BenchmarkProcMetadataRead(b *testing.B) {
	fd, err := openProcessDir(os.Getpid())
	if err != nil {
		b.Fatal(err)
	}
	defer unix.Close(fd)
	b.ReportAllocs()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		if _, err := readProcFileAt(fd, "stat", maxProcessStatReadBytes); err != nil {
			b.Fatal(err)
		}
		if _, err := readProcFileAt(fd, "cmdline", maxProcessCmdlineReadBytes); err != nil {
			b.Fatal(err)
		}
		if _, err := readProcFileAtTruncated(fd, "environ", maxProcessEnvironReadBytes); err != nil {
			b.Fatal(err)
		}
	}
}
