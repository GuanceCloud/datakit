//go:build linux

package procwatch

import (
	"debug/dwarf"
	"encoding/binary"
	"testing"
)

func TestGoDWARFSkipsForwardDeclarationAndIncompleteDefinition(t *testing.T) {
	abbrev := []byte{
		1, byte(dwarf.TagCompileUnit), 1, byte(dwarf.AttrName), 8, 0, 0,
		2, byte(dwarf.TagStructType), 1, byte(dwarf.AttrName), 8, 0, 0,
		4, byte(dwarf.TagStructType), 0, byte(dwarf.AttrName), 8, 0, 0,
		3, byte(dwarf.TagMember), 0, byte(dwarf.AttrName), 8, byte(dwarf.AttrDataMemberLoc), 0x0b, 0, 0, 0,
	}
	info := make([]byte, 0, 128)
	info = append(info, make([]byte, 11)...)
	binary.LittleEndian.PutUint16(info[4:], 4)
	info[10] = 8
	info = append(info, 1)
	info = append(info, "fixture\x00"...)
	info = append(info, 4)
	info = append(info, "runtime.g\x00"...)
	info = append(info, 2)
	info = append(info, "runtime.g\x00"...)
	info = append(info, 0)
	info = append(info, 2)
	info = append(info, "runtime.g\x00"...)
	info = append(info, 3)
	info = append(info, "goid\x00"...)
	info = append(info, 152, 0, 0)
	binary.LittleEndian.PutUint32(info, uint32(len(info)-4))
	data, err := dwarf.New(abbrev, nil, nil, info, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	offset, err := getStructFieldOffsetFromDWARF(data, []string{"runtime.g", "g"}, "goid")
	if err != nil || offset != 152 {
		t.Fatal(offset, err)
	}
}
