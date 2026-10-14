//go:build linux

package bpfutil

import (
	"bytes"
	"debug/elf"
	"errors"
	"fmt"
	"io"
)

// ELFFunctions retains only requested function symbols. Probe offsets do not
// require GNU version graphs or a full []elf.Symbol for every exported name.
func ELFFunctions(file *elf.File, kind elf.SectionType, wanted map[string]struct{}, budget uint64) ([]elf.Symbol, error) {
	table := file.SectionByType(kind)
	if table == nil {
		return nil, elf.ErrNoSymbols
	}
	entrySize := 24
	if file.Class == elf.ELFCLASS32 {
		entrySize = 16
	}
	if table.Size > budget || table.Size%uint64(entrySize) != 0 || uint64(table.Link) >= uint64(len(file.Sections)) {
		return nil, ErrFileReadBudget
	}
	strings := file.Sections[table.Link]
	if strings.Type != elf.SHT_STRTAB {
		return nil, errors.New("ELF symbol link is not a string table")
	}
	if strings.Size > budget {
		return nil, ErrFileReadBudget
	}
	str, err := strings.Data()
	if err != nil {
		return nil, err
	}
	reader := table.Open()
	storage := make([]byte, 256*entrySize)
	var found []elf.Symbol
	for remaining := table.Size; remaining > 0; {
		length := min(uint64(len(storage)), remaining)
		chunk := storage[:int(length)]
		if _, err := io.ReadFull(reader, chunk); err != nil {
			return nil, err
		}
		remaining -= length
		for len(chunk) > 0 {
			entry := chunk[:entrySize]
			chunk = chunk[entrySize:]
			index := file.ByteOrder.Uint32(entry[:4])
			var symbol elf.Symbol
			if entrySize == 16 {
				symbol.Info, symbol.Other = entry[12], entry[13]
				symbol.Section = elf.SectionIndex(file.ByteOrder.Uint16(entry[14:16]))
				symbol.Value, symbol.Size = uint64(file.ByteOrder.Uint32(entry[4:8])), uint64(file.ByteOrder.Uint32(entry[8:12]))
			} else {
				symbol.Info, symbol.Other = entry[4], entry[5]
				symbol.Section = elf.SectionIndex(file.ByteOrder.Uint16(entry[6:8]))
				symbol.Value, symbol.Size = file.ByteOrder.Uint64(entry[8:16]), file.ByteOrder.Uint64(entry[16:24])
			}
			if elf.ST_TYPE(symbol.Info) != elf.STT_FUNC || symbol.Section == elf.SHN_UNDEF {
				continue
			}
			if uint64(index) >= uint64(len(str)) {
				return nil, fmt.Errorf("ELF symbol name outside string table")
			}
			name := str[index:]
			// Kernel probe target names are small; bound scans through malformed
			// giant strings even if many symbols point to the same position.
			end := bytes.IndexByte(name[:min(len(name), 4096)], 0)
			if end < 0 {
				continue
			}
			if _, ok := wanted[string(name[:end])]; !ok {
				continue
			}
			symbol.Name = string(name[:end])
			if len(found) >= 4096 {
				return nil, ErrFileReadBudget
			}
			found = append(found, symbol)
		}
	}
	SanitizeUprobeAddresses(file, found)
	return found, nil
}
