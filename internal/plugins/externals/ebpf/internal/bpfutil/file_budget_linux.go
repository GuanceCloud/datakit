//go:build linux

package bpfutil

import (
	"debug/dwarf"
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

var ErrFileReadBudget = errors.New("file read budget exceeded")

// Open before validating the inode so replacement races cannot turn a target
// into a blocking FIFO open. Nonblocking mode is ignored for regular files.
func OpenRegularFile(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	stat, err := file.Stat()
	if err != nil || !stat.Mode().IsRegular() {
		file.Close() //nolint:errcheck
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("non-regular file: %s", path)
	}
	return file, nil
}

// ReadFileLimit also bounds virtual files whose stat size is zero. On error the
// bytes are returned for accounting only; callers must not parse partial data.
func ReadFileLimit(path string, limit int64) ([]byte, error) {
	return ReadFileLimitAt(unix.AT_FDCWD, path, limit)
}

// ReadFileLimitAt keeps process text reads relative to a pinned proc directory.
// It shares the same byte budget and nonblocking read semantics as ReadFileLimit.
func ReadFileLimitAt(dirfd int, path string, limit int64) ([]byte, error) {
	if limit <= 0 {
		return nil, ErrFileReadBudget
	}

	// Read virtual proc/sys text without an extra fstat per PID. Use raw reads so
	// Go's poller cannot turn a nonblocking FIFO into an indefinite wait.
	fd, err := unix.Openat(dirfd, path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	defer unix.Close(fd) //nolint:errcheck
	raw, err := io.ReadAll(io.LimitReader(nonblockingFileReader{fd}, limit+1))
	if err != nil {
		return raw, err
	}
	if int64(len(raw)) > limit {
		return raw, ErrFileReadBudget
	}
	return raw, nil
}

type nonblockingFileReader struct{ fd int }

func (r nonblockingFileReader) Read(p []byte) (int, error) {
	for {
		n, err := unix.Read(r.fd, p)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if n < 0 {
			n = 0
		}
		if n == 0 && err == nil && len(p) > 0 {
			err = io.EOF
		}
		return n, err
	}
}

// ELF reports SHF_COMPRESSED Size after decoding its compression header. Check
// decoded sizes before DWARF allocates them, including unused debug sections.
// Legacy .zdebug lacks that guarantee and is rejected rather than decompressing
// an unbounded target binary in the collector.
func BoundedDWARF(f *elf.File, budget uint64) (*dwarf.Data, error) {
	if f == nil {
		return nil, errors.New("nil ELF file")
	}
	var total uint64
	for _, section := range f.Sections {
		if strings.HasPrefix(section.Name, ".zdebug") {
			return nil, errors.New("legacy compressed DWARF unavailable within decoded budget")
		}
		if strings.HasPrefix(section.Name, ".debug_") {
			if section.Size > budget || total > budget-section.Size {
				return nil, errors.New("DWARF decoded section budget exceeded")
			}
			total += section.Size
		}
	}
	return f.DWARF()
}
