//go:build linux

package bpfutil

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"errors"
	"os"
	"testing"
)

func symbolELFFixture(class elf.Class, order binary.ByteOrder) []byte {
	raw := make([]byte, 2048)
	copy(raw, elfBudgetFixture(class, order))
	entrySize := 24
	if class == elf.ELFCLASS32 {
		entrySize = 16
		order.PutUint16(raw[48:], 3)
		order.PutUint16(raw[50:], 0)
		order.PutUint32(raw[108:], uint32(elf.SHT_DYNSYM))
		order.PutUint32(raw[120:], 512)
		order.PutUint32(raw[124:], uint32(3*entrySize))
		order.PutUint32(raw[128:], 2)
		order.PutUint32(raw[148:], uint32(elf.SHT_STRTAB))
		order.PutUint32(raw[160:], 1024)
		order.PutUint32(raw[164:], 8)
	} else {
		order.PutUint16(raw[60:], 3)
		order.PutUint16(raw[62:], 0)
		order.PutUint32(raw[132:], uint32(elf.SHT_DYNSYM))
		order.PutUint64(raw[152:], 512)
		order.PutUint64(raw[160:], uint64(3*entrySize))
		order.PutUint32(raw[168:], 2)
		order.PutUint32(raw[196:], uint32(elf.SHT_STRTAB))
		order.PutUint64(raw[216:], 1024)
		order.PutUint64(raw[224:], 8)
	}
	copy(raw[1024:], "\x00target\x00")
	for i := 1; i <= 2; i++ {
		entry := raw[512+i*entrySize:]
		order.PutUint32(entry[:4], 1)
		info := byte(elf.STT_FUNC)
		if i == 2 {
			info = byte(elf.STT_OBJECT)
		}
		if entrySize == 16 {
			order.PutUint32(entry[4:8], 0x1234)
			order.PutUint32(entry[8:12], 7)
			entry[12] = info
			order.PutUint16(entry[14:16], 1)
		} else {
			entry[4] = info
			order.PutUint16(entry[6:8], 1)
			order.PutUint64(entry[8:16], 0x1234)
			order.PutUint64(entry[16:24], 7)
		}
	}
	return raw
}
func TestTargetedELFSymbolsAcrossABIAndByteOrder(t *testing.T) {
	for _, class := range []elf.Class{elf.ELFCLASS32, elf.ELFCLASS64} {
		for _, order := range []binary.ByteOrder{binary.LittleEndian, binary.BigEndian} {
			raw := symbolELFFixture(class, order)
			file, err := NewELFFile(bytes.NewReader(raw))
			if err != nil {
				t.Fatal(err)
			}
			symbols, err := ELFFunctions(file, elf.SHT_DYNSYM, map[string]struct{}{"target": {}}, 16<<20)
			if err != nil || len(symbols) != 1 || symbols[0].Name != "target" || symbols[0].Value != 0x1234 || symbols[0].Size != 7 {
				t.Fatal(class, symbols, err)
			}
			// Section names cannot bypass a limit on the linked string table.
			file.Sections[2].Size = 1 << 30
			if _, err := ELFFunctions(file, elf.SHT_DYNSYM, nil, 16<<20); !errors.Is(err, ErrFileReadBudget) {
				t.Fatal(err)
			}
		}
	}
}
func TestTargetedELFSymbolsMatchStandardParser(t *testing.T) {
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	file, err := elf.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	all, err := file.Symbols()
	if err == elf.ErrNoSymbols {
		t.Skip("test binary stripped")
	}
	if err != nil {
		t.Fatal(err)
	}
	wanted := map[string]struct{}{"runtime.execute": {}, "runtime.main": {}}
	SanitizeUprobeAddresses(file, all)
	expected := map[string]elf.Symbol{}
	for _, symbol := range all {
		if _, ok := wanted[symbol.Name]; ok {
			expected[symbol.Name] = symbol
		}
	}
	matched, err := ELFFunctions(file, elf.SHT_SYMTAB, wanted, 32<<20)
	if err != nil || len(matched) != len(expected) {
		t.Fatal(matched, err)
	}
	for _, symbol := range matched {
		if symbol != expected[symbol.Name] {
			t.Fatal(symbol, expected[symbol.Name])
		}
	}
}
func BenchmarkELFSSLTargeted(b *testing.B) { benchmarkELFSSL(b, false) }
func BenchmarkELFSSLStandard(b *testing.B) { benchmarkELFSSL(b, true) }
func benchmarkELFSSL(b *testing.B, standard bool) {
	b.Helper()
	path := "/usr/lib/x86_64-linux-gnu/libssl.so.3"
	file, err := elf.Open(path)
	if err != nil {
		b.Skip(err)
	}
	defer file.Close()
	wanted := map[string]struct{}{"SSL_read": {}, "SSL_write": {}, "SSL_read_ex": {}, "SSL_write_ex": {}}
	b.ReportAllocs()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		if standard {
			symbols, err := file.DynamicSymbols()
			if err != nil || len(symbols) == 0 {
				b.Fatal(err)
			}
		} else {
			symbols, err := ELFFunctions(file, elf.SHT_DYNSYM, wanted, 16<<20)
			if err != nil || len(symbols) != 4 {
				b.Fatal(symbols, err)
			}
		}
	}
}
