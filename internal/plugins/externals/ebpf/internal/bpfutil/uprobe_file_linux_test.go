//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// Copyright 2021-present Guance, Inc.

package bpfutil

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/asm"
)

func TestPreparedUprobeExecutablePinsInodeAndCloses(t *testing.T) {
	source, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	input, err := os.Open(source)
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close() //nolint:errcheck
	path := filepath.Join(t.TempDir(), "fixture")
	output, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	_, copyErr := io.Copy(output, input)
	closeErr := output.Close()
	if copyErr != nil || closeErr != nil {
		t.Fatal(copyErr, closeErr)
	}
	target, err := OpenUprobeExecutable(path)
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close() //nolint:errcheck
	original, err := target.file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	replacement := path + ".next"
	if err := os.WriteFile(replacement, []byte("replacement is not ELF"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	pinned, err := os.Stat(fmt.Sprintf("/proc/self/fd/%d", target.file.Fd()))
	if err != nil || !os.SameFile(original, pinned) {
		t.Fatal("lost pinned inode", err)
	}
	if _, err := NewELFFile(target.file); err != nil {
		t.Fatal("pinned ELF changed", err)
	}
	if offset, err := target.resolveOffset("pre-resolved", 1234); err != nil || offset != 1234 {
		t.Fatal(offset, err)
	}
	if err := (&Runtime{}).AttachUprobeHook(HookSpec{BinaryPath: path + ".wrong"}, target); err == nil {
		t.Fatal("accepted different target")
	}
	if err := target.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := target.resolveOffset("pre-resolved", 1234); !errors.Is(err, os.ErrClosed) {
		t.Fatal("closed target remained usable", err)
	}
	if err := (&Runtime{}).AttachUprobeHook(HookSpec{BinaryPath: path}, target); !errors.Is(err, os.ErrClosed) {
		t.Fatal(err)
	}
}

func BenchmarkUprobeExecutablePreparation(b *testing.B) {
	path, err := os.Executable()
	if err != nil {
		b.Fatal(err)
	}
	for _, shared := range []bool{false, true} {
		name := "per_hook"
		if shared {
			name = "shared_group"
		}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for n := 0; n < b.N; n++ {
				var target *UprobeExecutable
				for hook := 0; hook < 16; hook++ {
					if !shared || target == nil {
						target, err = OpenUprobeExecutable(path)
						if err != nil {
							b.Fatal(err)
						}
					}
					if _, err := target.resolveOffset("resolved", 1234); err != nil {
						b.Fatal(err)
					}
					if !shared {
						if err := target.Close(); err != nil {
							b.Fatal(err)
						}
					}
				}
				if shared {
					if err := target.Close(); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}

// Only an explicitly supplied disposable fixture receives these uprobes.
// Counter assertions cover entry/return links after prepared-file closure.
func TestNativePreparedUprobeGroup(t *testing.T) {
	path := os.Getenv("DK_EBPF_TEST_UPROBE_BIN")
	if path == "" {
		t.Skip("explicit isolated fixture required")
	}
	target, err := OpenUprobeExecutable(path)
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close() //nolint:errcheck
	offset, err := target.resolveOffset("fixture_tick", 0)
	if err != nil {
		t.Fatal(err)
	}
	counts, err := ebpf.NewMap(&ebpf.MapSpec{Name: "group_counts", Type: ebpf.Array, KeySize: 4, ValueSize: 8, MaxEntries: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer counts.Close() //nolint:errcheck
	r := &Runtime{collection: &ebpf.Collection{Programs: map[string]*ebpf.Program{}}, spec: &ebpf.CollectionSpec{Programs: map[string]*ebpf.ProgramSpec{}}}
	defer r.Close() //nolint:errcheck
	for n := 0; n < 16; n++ {
		name := "probe_" + strconv.Itoa(n)
		program, err := ebpf.NewProgram(&ebpf.ProgramSpec{Name: name, Type: ebpf.Kprobe, License: "GPL", Instructions: asm.Instructions{
			asm.StoreImm(asm.R10, -4, 0, asm.Word), asm.LoadMapPtr(asm.R1, counts.FD()), asm.Mov.Reg(asm.R2, asm.R10), asm.Add.Imm(asm.R2, -4), asm.FnMapLookupElem.Call(),
			asm.JEq.Imm(asm.R0, 0, "done"), asm.Mov.Imm(asm.R1, 1), asm.StoreXAdd(asm.R0, asm.R1, asm.DWord), asm.Mov.Imm(asm.R0, 0).WithSymbol("done"), asm.Return(),
		}})
		if err != nil {
			t.Fatal(err)
		}
		section := "uprobe/fixture_tick"
		if n >= 8 {
			section = "uretprobe/fixture_tick"
		}
		r.collection.Programs[name] = program
		r.spec.Programs[name] = &ebpf.ProgramSpec{SectionName: section}
	}
	before, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	for round := 0; round < 3; round++ {
		prepared, err := OpenUprobeExecutable(path)
		if err != nil {
			t.Fatal(err)
		}
		for n := 0; n < 16; n++ {
			id := HookID{UID: "group", Program: "probe_" + strconv.Itoa(n)}
			if err := r.AttachUprobeHook(HookSpec{ID: id, BinaryPath: path, UprobeOffset: offset}, prepared); err != nil {
				t.Fatal(err)
			}
		}
		if err := prepared.Close(); err != nil {
			t.Fatal(err)
		}
		if output, err := exec.Command(path).CombinedOutput(); err != nil {
			t.Fatal(string(output), err)
		}
		var value uint64
		if err := counts.Lookup(uint32(0), &value); err != nil {
			t.Fatal(err)
		}
		if value != uint64((round+1)*16000) {
			t.Fatalf("hook calls=%d want=%d", value, (round+1)*16000)
		}
		for n := 0; n < 16; n++ {
			if err := r.DetachHookSpec(HookID{UID: "group", Program: "probe_" + strconv.Itoa(n)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	after, err := os.ReadDir("/proc/self/fd")
	if err != nil || len(after) != len(before) {
		t.Fatalf("FD before=%d after=%d err=%v", len(before), len(after), err)
	}
	t.Log("16 entry/return hooks x 1000 calls x 3 rounds = 48000 exact callbacks; FD balanced")
}
