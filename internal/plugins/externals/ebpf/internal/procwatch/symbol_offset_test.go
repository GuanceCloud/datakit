//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package procwatch

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"testing"
)

func TestGoSymtabFileOffsetConvertedOnce(t *testing.T) {
	for _, tc := range []struct {
		name    string
		class   elf.Class
		machine elf.Machine
		kind    elf.Type
		base    uint64
	}{
		{"arm64-exec", elf.ELFCLASS64, elf.EM_AARCH64, elf.ET_EXEC, 0x10000},
		{"arm64-pie", elf.ELFCLASS64, elf.EM_AARCH64, elf.ET_DYN, 0},
		{"amd64-exec", elf.ELFCLASS64, elf.EM_X86_64, elf.ET_EXEC, 0x400000},
		{"amd64-pie", elf.ELFCLASS64, elf.EM_X86_64, elf.ET_DYN, 0},
		{"i386-exec", elf.ELFCLASS32, elf.EM_386, elf.ET_EXEC, 0x8048000},
		{"i386-low-base", elf.ELFCLASS32, elf.EM_386, elf.ET_EXEC, 0x10000},
		{"i386-pie", elf.ELFCLASS32, elf.EM_386, elf.ET_DYN, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := symtabOffsetELF(t, tc.class, tc.machine, tc.kind, tc.base)
			got, source, err := findGoRuntimeExecuteWithSource(f, "runtime.execute")
			if err != nil {
				t.Fatal(err)
			}
			if source != "symtab" || got.Start != 0x20000 || got.End != 0x20008 {
				t.Fatalf("source=%s offset=%#x..%#x", source, got.Start, got.End)
			}
			virtual := &symbolLocation{Name: "runtime.execute", Start: tc.base + 0x20000, End: tc.base + 0x20008}
			if normalized := normalizeSymbolLocation(f, virtual); normalized.Start != got.Start || normalized.End != got.End {
				t.Fatalf("PCLN virtual-address path differs from symtab file-offset path: %+v / %+v", normalized, got)
			}
		})
	}
}

// A small self-contained ELF exercises the real bounded symbol reader. Low
// load bases expose the bug hidden by the usual amd64 4 MiB virtual base.
func symtabOffsetELF(t *testing.T, class elf.Class, machine elf.Machine, kind elf.Type, base uint64) *elf.File {
	t.Helper()
	image := make([]byte, 0x30000)
	var ident [16]byte
	copy(ident[:], "\x7fELF")
	ident[elf.EI_CLASS], ident[elf.EI_DATA], ident[elf.EI_VERSION] = byte(class), byte(elf.ELFDATA2LSB), 1
	write := func(offset int, value any) {
		t.Helper()
		var b bytes.Buffer
		if err := binary.Write(&b, binary.LittleEndian, value); err != nil {
			t.Fatal(err)
		}
		copy(image[offset:], b.Bytes())
	}
	names := []byte("\x00.shstrtab\x00.strtab\x00.symtab\x00.text\x00")
	copy(image[0x400:], names)
	copy(image[0x380:], "\x00runtime.execute\x00")
	if class == elf.ELFCLASS64 {
		write(0, elf.Header64{Ident: ident, Type: uint16(kind), Machine: uint16(machine), Version: 1,
			Phoff: 64, Shoff: 0x500, Ehsize: 64, Phentsize: 56, Phnum: 1, Shentsize: 64, Shnum: 5, Shstrndx: 1})
		write(64, elf.Prog64{Type: uint32(elf.PT_LOAD), Flags: uint32(elf.PF_R | elf.PF_X),
			Vaddr: base, Filesz: uint64(len(image)), Memsz: uint64(len(image)), Align: 0x1000})
		write(0x500+64, elf.Section64{Name: 1, Type: uint32(elf.SHT_STRTAB), Off: 0x400, Size: uint64(len(names)), Addralign: 1})
		write(0x500+128, elf.Section64{Name: 11, Type: uint32(elf.SHT_STRTAB), Off: 0x380, Size: 17, Addralign: 1})
		write(0x500+192, elf.Section64{Name: 19, Type: uint32(elf.SHT_SYMTAB), Off: 0x300, Size: 48, Link: 2, Info: 1, Addralign: 8, Entsize: 24})
		write(0x500+256, elf.Section64{Name: 27, Type: uint32(elf.SHT_PROGBITS), Flags: uint64(elf.SHF_ALLOC | elf.SHF_EXECINSTR), Addr: base + 0x20000, Off: 0x20000, Size: 8, Addralign: 4})
		write(0x300+24, elf.Sym64{Name: 1, Info: byte(elf.STB_GLOBAL)<<4 | byte(elf.STT_FUNC), Shndx: 4, Value: base + 0x20000, Size: 8})
	} else {
		write(0, elf.Header32{Ident: ident, Type: uint16(kind), Machine: uint16(machine), Version: 1,
			Phoff: 52, Shoff: 0x500, Ehsize: 52, Phentsize: 32, Phnum: 1, Shentsize: 40, Shnum: 5, Shstrndx: 1})
		write(52, elf.Prog32{Type: uint32(elf.PT_LOAD), Flags: uint32(elf.PF_R | elf.PF_X),
			Vaddr: uint32(base), Filesz: uint32(len(image)), Memsz: uint32(len(image)), Align: 0x1000})
		write(0x500+40, elf.Section32{Name: 1, Type: uint32(elf.SHT_STRTAB), Off: 0x400, Size: uint32(len(names)), Addralign: 1})
		write(0x500+80, elf.Section32{Name: 11, Type: uint32(elf.SHT_STRTAB), Off: 0x380, Size: 17, Addralign: 1})
		write(0x500+120, elf.Section32{Name: 19, Type: uint32(elf.SHT_SYMTAB), Off: 0x300, Size: 32, Link: 2, Info: 1, Addralign: 4, Entsize: 16})
		write(0x500+160, elf.Section32{Name: 27, Type: uint32(elf.SHT_PROGBITS), Flags: uint32(elf.SHF_ALLOC | elf.SHF_EXECINSTR), Addr: uint32(base) + 0x20000, Off: 0x20000, Size: 8, Addralign: 4})
		write(0x300+16, elf.Sym32{Name: 1, Info: byte(elf.STB_GLOBAL)<<4 | byte(elf.STT_FUNC), Shndx: 4, Value: uint32(base) + 0x20000, Size: 8})
	}
	f, err := elf.NewFile(bytes.NewReader(image))
	if err != nil {
		t.Fatal(err)
	}
	return f
}
