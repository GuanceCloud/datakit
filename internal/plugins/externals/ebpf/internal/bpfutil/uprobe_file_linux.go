//go:build linux

package bpfutil

import (
	"debug/elf"
	"errors"
	"fmt"

	"github.com/cilium/ebpf/link"
)

// Resolve names with the collector's bounded parser before delegating perf/
// tracefs attachment. Keep one inode pinned through both parse and registration.
func openUprobeExecutable(path, symbol string, offset uint64) (*link.Executable, uint64, func(), error) {
	file, err := OpenRegularFile(path)
	if err != nil {
		return nil, 0, nil, err
	}
	closeFile := func() { file.Close() } //nolint:errcheck
	reader := NewReadBudgetReader(file, 128<<20)
	parsed, err := NewELFFile(reader)
	if err != nil {
		closeFile()
		return nil, 0, nil, err
	}
	if offset == 0 {
		for _, kind := range []elf.SectionType{elf.SHT_SYMTAB, elf.SHT_DYNSYM} {
			symbols, err := ELFFunctions(parsed, kind, map[string]struct{}{symbol: {}}, 32<<20)
			if err != nil && !errors.Is(err, elf.ErrNoSymbols) {
				closeFile()
				return nil, 0, nil, err
			}
			for _, entry := range symbols {
				if entry.Value != 0 {
					offset = entry.Value
					break
				}
			}
			if offset != 0 {
				break
			}
		}
		if offset == 0 {
			closeFile()
			return nil, 0, nil, fmt.Errorf("uprobe symbol %s: %w", symbol, link.ErrNoSymbol)
		}
	}
	stable := fmt.Sprintf("/proc/self/fd/%d", file.Fd())
	executable, err := link.OpenExecutable(stable)
	if err != nil {
		closeFile()
		return nil, 0, nil, err
	}
	return executable, offset, closeFile, nil
}
