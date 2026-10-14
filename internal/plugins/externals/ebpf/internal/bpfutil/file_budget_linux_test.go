//go:build linux

package bpfutil

import (
	"debug/elf"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/stretchr/testify/require"
)

func TestFileReadBudgetPreservesExactAndRejectsPartial(t *testing.T) {
	p := filepath.Join(t.TempDir(), "counter")
	require.NoError(t, os.WriteFile(p, []byte("12345"), 0600))
	raw, err := ReadFileLimit(p, 5)
	require.NoError(t, err)
	require.Equal(t, "12345", string(raw))
	raw, err = ReadFileLimit(p, 3)
	require.ErrorIs(t, err, ErrFileReadBudget)
	require.Len(t, raw, 4, "only one sentinel byte beyond the budget may be read")
	_, err = ReadFileLimit(p, 0)
	require.ErrorIs(t, err, ErrFileReadBudget)
	// procfs has no useful stat size: enforce the limit on bytes actually read.
	raw, err = ReadFileLimit("/proc/self/stat", 8)
	require.ErrorIs(t, err, ErrFileReadBudget)
	require.Len(t, raw, 9)
}

func TestDWARFDecodedBudgetRejectsBeforeReading(t *testing.T) {
	f := &elf.File{Sections: []*elf.Section{
		{SectionHeader: elf.SectionHeader{Name: ".debug_info", Size: 9}},
		{SectionHeader: elf.SectionHeader{Name: ".debug_abbrev", Size: 8}},
	}}
	_, err := BoundedDWARF(f, 16)
	require.ErrorContains(t, err, "budget exceeded")
	f.Sections[0].Size = ^uint64(0)
	_, err = BoundedDWARF(f, 16)
	require.ErrorContains(t, err, "budget exceeded")
	f.Sections[0].Name = ".zdebug_info"
	_, err = BoundedDWARF(f, 16)
	require.ErrorContains(t, err, "legacy compressed")
}

func TestFileReadersRejectFIFOWithoutWaitingForWriter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "named-pipe")
	if err := unix.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		file, err := OpenRegularFile(path)
		if file != nil {
			file.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("FIFO accepted as executable metadata")
		}
	case <-time.After(time.Second):
		t.Fatal("FIFO open waited for a writer")
	}
	go func() { _, err := ReadFileLimit(path, 1024); done <- err }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("bounded text open waited for a FIFO writer")
	}
}

func TestTextBudgetDoesNotWaitForIdleFIFOProducer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "named-pipe")
	if err := unix.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	done := make(chan error, 1)
	go func() { _, err := ReadFileLimit(path, 1024); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("idle FIFO yielded a complete snapshot")
		}
	case <-time.After(time.Second):
		t.Fatal("text reader waited for idle FIFO producer")
	}
}
