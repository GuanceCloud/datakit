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
	"errors"
	"fmt"
	"io"
)

const pclnReadBudget = 32 << 20
const pclnWindowSize = 64 << 10

type pclnWindow struct {
	section *elf.Section
	data    []byte
	start   uint64
	read    *uint64
}

func (w *pclnWindow) at(offset, size uint64) ([]byte, error) {
	if size > pclnWindowSize || offset > w.section.Size || size > w.section.Size-offset {
		return nil, errors.New("pclntab range outside section")
	}
	if w.data != nil && offset >= w.start && offset+size <= w.start+uint64(len(w.data)) {
		return w.data[offset-w.start : offset-w.start+size], nil
	}
	length := min(uint64(pclnWindowSize), w.section.Size-offset)
	if *w.read+length > pclnReadBudget {
		return nil, errors.New("pclntab read budget exceeded")
	}
	if cap(w.data) < int(length) {
		w.data = make([]byte, length)
	} else {
		w.data = w.data[:length]
	}
	if _, err := w.section.ReadAt(w.data, int64(offset)); err != nil {
		return nil, err
	}
	w.start = offset
	*w.read += length
	return w.data[:size], nil
}
func pclnUint(data []byte, size uint64) uint64 {
	if size == 4 {
		return uint64(binary.LittleEndian.Uint32(data))
	}
	return binary.LittleEndian.Uint64(data)
}

// Read only the names and function records needed for this one probe, without
// materializing the full pclntab or a gosym table for every function in the bin.
func findGoPCLNSymbol(f *elf.File, section *elf.Section, name string) (*symbolLocation, error) {
	if section.ReaderAt == nil || section.Flags&elf.SHF_COMPRESSED != 0 {
		return nil, errors.New("compressed pclntab unavailable")
	}
	var header [72]byte
	n, err := section.ReadAt(header[:], 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if n < 16 || header[4] != 0 || header[5] != 0 || (header[6] != 1 && header[6] != 2 && header[6] != 4) {
		return nil, errors.New("invalid pclntab header")
	}
	ptr := uint64(header[7])
	if ptr != 4 && ptr != 8 {
		return nil, errors.New("invalid pclntab pointer size")
	}
	if (ptr == 4) != (f.Class == elf.ELFCLASS32) {
		return nil, errors.New("pclntab ELF ABI mismatch")
	}
	magic := binary.LittleEndian.Uint32(header[:])
	modern := magic == 0xfffffff0 || magic == 0xfffffff1
	legacy := magic == 0xfffffffb
	if !modern && !legacy && magic != 0xfffffffa {
		return nil, fmt.Errorf("unsupported pclntab magic %#x", magic)
	}
	words := uint64(7)
	if modern {
		words = 8
	}
	if !legacy && uint64(n) < 8+words*ptr {
		return nil, errors.New("short pclntab header")
	}
	word := func(i uint64) uint64 { return pclnUint(header[8+i*ptr:], ptr) }
	count := word(0)
	if count == 0 || count > 1<<20 {
		return nil, errors.New("invalid pclntab function count")
	}
	var names, namesEnd, funcs uint64
	if legacy {
		namesEnd = section.Size
		funcs = 8 + ptr
	} else {
		names, namesEnd, funcs = word(2), word(3), word(6)
	}
	text := f.Section(".text")
	if text == nil {
		return nil, errors.New("missing Go text section")
	}
	base := text.Addr
	field := ptr
	if modern {
		names, namesEnd, funcs = word(3), word(4), word(7)
		field = 4
		if word(2) != 0 {
			base = word(2)
		}
	}
	if names >= namesEnd || namesEnd > section.Size || funcs > section.Size || (count*2+1)*field > section.Size-funcs {
		return nil, errors.New("invalid pclntab offsets")
	}
	read := uint64(n)
	namesWindow := pclnWindow{section: section, read: &read}
	needle := append(append([]byte{0}, []byte(name)...), 0)
	var wanted uint64
	found := false
	for offset := names; offset < namesEnd; {
		size := min(uint64(pclnWindowSize), namesEnd-offset)
		data, err := namesWindow.at(offset, size)
		if err != nil {
			return nil, err
		}
		if idx := bytes.Index(data, needle); idx >= 0 {
			wanted = offset + uint64(idx) + 1 - names
			found = true
			break
		}
		if offset == names && bytes.HasPrefix(data, needle[1:]) {
			wanted = 0
			found = true
			break
		}
		if size <= uint64(len(needle)) {
			break
		}
		offset += size - uint64(len(needle)) + 1
	}
	if !found {
		return nil, fmt.Errorf("symbol %s missing from pclntab", name)
	}
	funcdata := funcs
	if legacy {
		funcdata = 0
	}
	table := pclnWindow{section: section, read: &read}
	metadata := pclnWindow{section: section, read: &read}
	for index := uint64(0); index < count; index++ {
		row, err := table.at(funcs+index*2*field, 3*field)
		if err != nil {
			return nil, err
		}
		entry, end, off := pclnUint(row, field), pclnUint(row[2*field:], field), pclnUint(row[field:], field)
		if off > section.Size-funcdata || field > section.Size-funcdata-off {
			return nil, errors.New("invalid Go function record")
		}
		record, err := metadata.at(funcdata+off+field, 4)
		if err != nil {
			return nil, err
		}
		if uint64(binary.LittleEndian.Uint32(record)) != wanted {
			continue
		}
		if modern {
			entry += base
			end += base
		}
		if entry < text.Addr || end <= entry || end > text.Addr+text.Size {
			return nil, errors.New("Go function outside text section")
		}
		return normalizeSymbolLocation(f, &symbolLocation{Name: name, Start: entry, End: end}), nil
	}
	return nil, fmt.Errorf("symbol %s has no pclntab function", name)
}
