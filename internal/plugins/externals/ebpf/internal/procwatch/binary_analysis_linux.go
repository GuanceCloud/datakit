//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package procwatch

import (
	"debug/elf"
	"encoding/hex"
	"fmt"
)

// Go's linker build ID identifies an immutable build across container copies.
// Include the ELF ABI and section layout: stripping or relocating a file must
// not reuse offsets for a different executable layout. Inode identity remains
// separate for actual probe attachment; files without IDs use only that cache.
func binaryAnalysisKey(f *elf.File) string {
	note := f.Section(".note.go.buildid")
	if note == nil || note.Size > 4096 {
		return ""
	}
	data, err := note.Data()
	if err != nil || len(data) < 16 {
		return ""
	}
	order := f.ByteOrder
	names := int(order.Uint32(data))
	size := int(order.Uint32(data[4:]))
	kind := order.Uint32(data[8:])
	start := 12 + (names+3)&^3
	if names != 4 || kind != 4 || start > len(data) || size <= 0 || size > len(data)-start || string(data[12:16]) != "Go\x00\x00" {
		return ""
	}
	key := fmt.Sprintf("go/%d/%d/%d/%s", f.Class, f.Machine, f.Type, hex.EncodeToString(data[start:start+size]))
	for _, name := range []string{".text", ".gopclntab"} {
		section := f.Section(name)
		if section == nil {
			return ""
		}
		key += fmt.Sprintf("/%x/%x/%x", section.Addr, section.Offset, section.Size)
	}
	return key
}
