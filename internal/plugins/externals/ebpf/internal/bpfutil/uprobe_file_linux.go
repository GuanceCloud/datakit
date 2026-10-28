//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// Copyright 2021-present Guance, Inc.

package bpfutil

import (
	"debug/elf"
	"errors"
	"fmt"
	"os"

	"github.com/cilium/ebpf/link"
)

// UprobeExecutable pins one inode and shares bounded ELF preparation across a
// group of hooks. The caller closes it after all synchronous attachments;
// successful kernel links retain their own inode reference.
type UprobeExecutable struct {
	path       string
	file       *os.File
	parsed     *elf.File
	executable *link.Executable
}

func OpenUprobeExecutable(path string) (*UprobeExecutable, error) {
	file, err := OpenRegularFile(path)
	if err != nil {
		return nil, err
	}
	reader := NewReadBudgetReader(file, 128<<20)
	parsed, err := NewELFFile(reader)
	if err != nil {
		file.Close() //nolint:errcheck
		return nil, err
	}
	stable := fmt.Sprintf("/proc/self/fd/%d", file.Fd())
	executable, err := link.OpenExecutable(stable)
	if err != nil {
		file.Close() //nolint:errcheck
		return nil, err
	}
	return &UprobeExecutable{path: path, file: file, parsed: parsed, executable: executable}, nil
}

func (e *UprobeExecutable) Close() error {
	if e == nil || e.file == nil {
		return nil
	}
	err := e.file.Close()
	e.file, e.parsed, e.executable = nil, nil, nil
	return err
}

func (e *UprobeExecutable) resolveOffset(symbol string, offset uint64) (uint64, error) {
	if e == nil || e.file == nil {
		return 0, os.ErrClosed
	}
	if offset != 0 {
		return offset, nil
	}
	for _, kind := range []elf.SectionType{elf.SHT_SYMTAB, elf.SHT_DYNSYM} {
		symbols, err := ELFFunctions(e.parsed, kind, map[string]struct{}{symbol: {}}, 32<<20)
		if err != nil && !errors.Is(err, elf.ErrNoSymbols) {
			return 0, err
		}
		for _, entry := range symbols {
			if entry.Value != 0 {
				return entry.Value, nil
			}
		}
	}
	return 0, fmt.Errorf("uprobe symbol %s: %w", symbol, link.ErrNoSymbol)
}

// AttachUprobeHook reuses preparation without retaining an executable cache or
// doing file work under the runtime lock. Close still cancels in-flight hooks.
func (r *Runtime) AttachUprobeHook(spec HookSpec, executable *UprobeExecutable) error {
	if executable == nil || executable.file == nil {
		return os.ErrClosed
	}
	if spec.BinaryPath != executable.path {
		return fmt.Errorf("uprobe executable path does not match hook")
	}
	return r.attachHook(spec, r.prepareDynamicProbe, func(probe *attachedProbe) error {
		return attachProbeWithExecutable(probe, executable)
	}, detachProbe)
}
