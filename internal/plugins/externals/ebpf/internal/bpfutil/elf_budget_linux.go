//go:build linux

package bpfutil

import (
	"debug/elf"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
)

const elfMetadataTableBudget = 1 << 20
const elfSectionNameBudget = 1 << 20

// ReadBudgetReader bounds cumulative I/O across all parser stages. A reader is
// owned by one analysis; parser-derived SectionReaders share the same budget.
type ReadBudgetReader struct {
	reader    io.ReaderAt
	limit     int64
	remaining int64
	exceeded  bool
	readErr   error
}

func NewReadBudgetReader(reader io.ReaderAt, limit int64) *ReadBudgetReader {
	return &ReadBudgetReader{reader: reader, limit: limit, remaining: limit}
}
func (r *ReadBudgetReader) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || int64(len(p)) > r.remaining {
		r.exceeded = true
		return 0, ErrFileReadBudget
	}
	n, err := r.reader.ReadAt(p, off)
	r.remaining -= int64(n)
	// Optional parser probes legitimately reach EOF. Preserve real read errors
	// so an ignored fallback failure cannot poison the shared build cache.
	if r.readErr == nil && err != nil && !errors.Is(err, io.EOF) {
		r.readErr = err
	}
	return n, err
}
func (r *ReadBudgetReader) BytesRead() int64 { return r.limit - r.remaining }
func (r *ReadBudgetReader) Exceeded() bool   { return r.exceeded }
func (r *ReadBudgetReader) ReadError() error { return r.readErr }

// NewELFFile validates metadata sizes before debug/elf allocates tables or
// decodes the section-name string table. Payload limits remain parser-specific.
func NewELFFile(reader io.ReaderAt) (*elf.File, error) {
	if err := checkELFMetadata(reader); err != nil {
		return nil, err
	}
	return elf.NewFile(reader)
}

func checkELFMetadata(reader io.ReaderAt) error {
	var raw [64]byte
	if _, err := reader.ReadAt(raw[:16], 0); err != nil {
		return err
	}
	if string(raw[:4]) != "\x7fELF" {
		return fmt.Errorf("invalid ELF magic")
	}
	var order binary.ByteOrder
	switch elf.Data(raw[5]) {
	case elf.ELFDATA2LSB:
		order = binary.LittleEndian
	case elf.ELFDATA2MSB:
		order = binary.BigEndian
	case elf.ELFDATANONE:
		fallthrough
	default:
		return fmt.Errorf("invalid ELF byte order")
	}
	var phoff, shoff uint64
	var phsize, phnum, shsize, shnum, names uint16
	var sectionSize int
	switch elf.Class(raw[4]) {
	case elf.ELFCLASS32:
		if _, err := reader.ReadAt(raw[16:52], 16); err != nil {
			return err
		}
		phoff, shoff = uint64(order.Uint32(raw[28:32])), uint64(order.Uint32(raw[32:36]))
		phsize, phnum = order.Uint16(raw[42:44]), order.Uint16(raw[44:46])
		shsize, shnum, names = order.Uint16(raw[46:48]), order.Uint16(raw[48:50]), order.Uint16(raw[50:52])
		sectionSize = 40
	case elf.ELFCLASS64:
		if _, err := reader.ReadAt(raw[16:64], 16); err != nil {
			return err
		}
		phoff, shoff = order.Uint64(raw[32:40]), order.Uint64(raw[40:48])
		phsize, phnum = order.Uint16(raw[54:56]), order.Uint16(raw[56:58])
		shsize, shnum, names = order.Uint16(raw[58:60]), order.Uint16(raw[60:62]), order.Uint16(raw[62:64])
		sectionSize = 64
	case elf.ELFCLASSNONE:
		fallthrough
	default:
		return fmt.Errorf("invalid ELF class")
	}
	// Extended section numbering implies >= 65280 sections, beyond this
	// collector's metadata budget. Ordinary kernel/application ELFs fit here.
	if phnum > 4096 || shnum > 8192 || (shoff != 0 && shnum == 0) || names == uint16(elf.SHN_XINDEX) {
		return ErrFileReadBudget
	}
	for _, table := range []struct {
		offset      uint64
		size, count uint16
	}{{phoff, phsize, phnum}, {shoff, shsize, shnum}} {
		length := uint64(table.size) * uint64(table.count)
		if length > elfMetadataTableBudget || table.offset > math.MaxInt64 || length > math.MaxInt64-table.offset {
			return ErrFileReadBudget
		}
	}
	if shnum == 0 || names == 0 {
		return nil
	}
	if names >= shnum || int(shsize) < sectionSize {
		return fmt.Errorf("invalid ELF section-name index or header size")
	}
	offset := shoff + uint64(names)*uint64(shsize)
	if _, err := reader.ReadAt(raw[:sectionSize], int64(offset)); err != nil {
		return err
	}
	var flags, dataOffset, size uint64
	if sectionSize == 40 {
		flags, dataOffset, size = uint64(order.Uint32(raw[8:12])), uint64(order.Uint32(raw[16:20])), uint64(order.Uint32(raw[20:24]))
	} else {
		flags, dataOffset, size = order.Uint64(raw[8:16]), order.Uint64(raw[24:32]), order.Uint64(raw[32:40])
	}
	if size > elfSectionNameBudget || dataOffset > math.MaxInt64 || size > math.MaxInt64-dataOffset {
		return ErrFileReadBudget
	}
	if flags&uint64(elf.SHF_COMPRESSED) == 0 {
		return nil
	}
	headerSize := 12
	if sectionSize == 64 {
		headerSize = 24
	}
	if size < uint64(headerSize) {
		return fmt.Errorf("short ELF compression header")
	}
	if _, err := reader.ReadAt(raw[:headerSize], int64(dataOffset)); err != nil {
		return err
	}
	decoded := uint64(order.Uint32(raw[4:8]))
	if sectionSize == 64 {
		decoded = order.Uint64(raw[8:16])
	}
	if decoded > elfSectionNameBudget {
		return ErrFileReadBudget
	}
	return nil
}
