//go:build linux

package bpfutil

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"testing"
)

func elfBudgetFixture(class elf.Class, order binary.ByteOrder) []byte {
	raw := make([]byte, 512)
	copy(raw, "\x7fELF")
	raw[4], raw[5], raw[6] = byte(class), byte(elf.ELFDATA2LSB), 1
	if order == binary.BigEndian {
		raw[5] = byte(elf.ELFDATA2MSB)
	}
	order.PutUint16(raw[16:], uint16(elf.ET_EXEC))
	order.PutUint32(raw[20:], 1)
	if class == elf.ELFCLASS32 {
		order.PutUint32(raw[32:], 64)
		order.PutUint16(raw[40:], 52)
		order.PutUint16(raw[46:], 40)
		order.PutUint16(raw[48:], 2)
		order.PutUint16(raw[50:], 1)
		order.PutUint32(raw[108:], uint32(elf.SHT_STRTAB))
		order.PutUint32(raw[120:], 256)
		order.PutUint32(raw[124:], 1)
	} else {
		order.PutUint64(raw[40:], 64)
		order.PutUint16(raw[52:], 64)
		order.PutUint16(raw[58:], 64)
		order.PutUint16(raw[60:], 2)
		order.PutUint16(raw[62:], 1)
		order.PutUint32(raw[132:], uint32(elf.SHT_STRTAB))
		order.PutUint64(raw[152:], 256)
		order.PutUint64(raw[160:], 1)
	}
	return raw
}

func TestELFMetadataBudgetBeforePayloadRead(t *testing.T) {
	for _, class := range []elf.Class{elf.ELFCLASS32, elf.ELFCLASS64} {
		for _, order := range []binary.ByteOrder{binary.LittleEndian, binary.BigEndian} {
			for _, compressed := range []bool{false, true} {
				raw := elfBudgetFixture(class, order)
				if class == elf.ELFCLASS32 {
					if compressed {
						order.PutUint32(raw[112:], uint32(elf.SHF_COMPRESSED))
						order.PutUint32(raw[124:], 12)
						order.PutUint32(raw[260:], 1<<30)
					} else {
						order.PutUint32(raw[124:], 1<<30)
					}
				} else {
					if compressed {
						order.PutUint64(raw[136:], uint64(elf.SHF_COMPRESSED))
						order.PutUint64(raw[160:], 24)
						order.PutUint64(raw[264:], 1<<40)
					} else {
						order.PutUint64(raw[160:], 1<<40)
					}
				}
				reader := NewReadBudgetReader(bytes.NewReader(raw), 512)
				if _, err := NewELFFile(reader); !errors.Is(err, ErrFileReadBudget) {
					t.Fatalf("class=%s compressed=%v: %v", class, compressed, err)
				}
				if reader.BytesRead() > 152 {
					t.Fatal("read oversized metadata payload", reader.BytesRead())
				}
			}
			raw := elfBudgetFixture(class, order)
			if _, err := NewELFFile(bytes.NewReader(raw)); err != nil {
				t.Fatal(class, err)
			}
		}
	}
}

func TestELFHeaderTableAndOffsetBudgets(t *testing.T) {
	for _, mutate := range []func([]byte){
		func(raw []byte) { binary.LittleEndian.PutUint16(raw[60:], 9000) },
		func(raw []byte) {
			binary.LittleEndian.PutUint16(raw[58:], 65535)
			binary.LittleEndian.PutUint16(raw[60:], 32)
		},
		func(raw []byte) { binary.LittleEndian.PutUint16(raw[60:], 0) },
		func(raw []byte) { binary.LittleEndian.PutUint64(raw[40:], 1<<63-1) },
	} {
		raw := elfBudgetFixture(elf.ELFCLASS64, binary.LittleEndian)
		mutate(raw)
		if _, err := NewELFFile(bytes.NewReader(raw)); !errors.Is(err, ErrFileReadBudget) {
			t.Fatal(err)
		}
	}
}
func TestELFBudgetAcceptsCollectorExecutable(t *testing.T) {
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	file, err := OpenRegularFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := NewELFFile(file); err != nil {
		t.Fatal(err)
	}
}
func TestReadBudgetCountsActualReadsAndRejectsFurtherIO(t *testing.T) {
	reader := NewReadBudgetReader(bytes.NewReader([]byte("abcdef")), 4)
	var raw [3]byte
	if n, err := reader.ReadAt(raw[:], 0); n != 3 || err != nil {
		t.Fatal(n, err)
	}
	if n, err := reader.ReadAt(raw[:2], 3); n != 0 || !errors.Is(err, ErrFileReadBudget) {
		t.Fatal(n, err)
	}
	if reader.BytesRead() != 3 || !reader.Exceeded() {
		t.Fatal("bad accounting")
	}
	reader = NewReadBudgetReader(bytes.NewReader([]byte("a")), 4)
	if n, err := reader.ReadAt(raw[:], 0); n != 1 || err != io.EOF {
		t.Fatal(n, err)
	}
	if reader.BytesRead() != 1 {
		t.Fatal("counted requested, not returned bytes")
	}
}
