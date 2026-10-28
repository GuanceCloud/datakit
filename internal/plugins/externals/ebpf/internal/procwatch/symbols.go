//go:build linux
// +build linux

package procwatch

import (
	"debug/buildinfo"
	"debug/dwarf"
	"debug/elf"
	"errors"
	"fmt"
	"regexp"
	"strconv"

	bpfutil "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
)

var errDWARFFieldMissing = errors.New("DWARF struct field missing")

var goVersionPattern = regexp.MustCompile(`\bgo(\d+)\.(\d+)\b`)

type symbolLocation struct {
	Name  string
	Start uint64
	End   uint64
}

func findSymbol(elfFile *elf.File, funcName string) ([]elf.Symbol, error) {
	return bpfutil.ELFFunctions(elfFile, elf.SHT_SYMTAB, map[string]struct{}{funcName: {}}, 32<<20)
}

func parseGoVersion(version string) ([2]int, bool) {
	match := goVersionPattern.FindStringSubmatch(version)
	if len(match) != 3 {
		return [2]int{}, false
	}

	major, err := strconv.Atoi(match[1])
	if err != nil {
		return [2]int{}, false
	}
	minor, err := strconv.Atoi(match[2])
	if err != nil {
		return [2]int{}, false
	}

	return [2]int{major, minor}, true
}

func findGoRuntimeExecute(elfFile *elf.File, symbolName string) (*symbolLocation, error) {
	location, _, err := findGoRuntimeExecuteWithSource(elfFile, symbolName)
	return location, err
}

func findGoRuntimeExecuteWithSource(elfFile *elf.File, symbolName string) (*symbolLocation, string, error) {
	if elfFile == nil {
		return nil, "", nil
	}

	textSection := elfFile.Section(".text")
	if textSection == nil {
		return findGoRuntimeExecuteFromSymtab(elfFile, symbolName)
	}

	pclnSection := elfFile.Section(".gopclntab")
	if pclnSection == nil {
		return findGoRuntimeExecuteFromSymtab(elfFile, symbolName)
	}

	symbol, err := findGoPCLNSymbol(elfFile, pclnSection, symbolName)
	if err == nil {
		return symbol, "gopclntab", nil
	}
	fallback, source, fallbackErr := findGoRuntimeExecuteFromSymtab(elfFile, symbolName)
	if fallbackErr == nil {
		return fallback, source, nil
	}
	return nil, "", fmt.Errorf("resolve %s: pclntab: %w; symtab: %v", symbolName, err, fallbackErr)
}

func findGoRuntimeExecuteFromSymtab(elfFile *elf.File, symbolName string) (*symbolLocation, string, error) {
	if elfFile == nil {
		return nil, "", errors.New("nil elf file")
	}

	symbols, err := findSymbol(elfFile, symbolName)
	if err != nil {
		return nil, "", err
	}
	if len(symbols) == 0 {
		return nil, "", fmt.Errorf("symbol %s not found in symtab", symbolName)
	}

	sym := symbols[0]
	// ELFFunctions already returns file offsets suitable for uprobes.
	location := &symbolLocation{
		Name:  sym.Name,
		Start: sym.Value,
		End:   sym.Value + sym.Size,
	}
	return location, "symtab", nil
}

func resolveGoVersion(binPath string, elfFile *elf.File) ([2]int, bool) {
	if binPath != "" {
		file, openErr := bpfutil.OpenRegularFile(binPath)
		if openErr == nil {
			defer file.Close() //nolint:errcheck
			reader := bpfutil.NewReadBudgetReader(file, 4<<20)
			if _, err := bpfutil.NewELFFile(reader); err != nil {
				return [2]int{}, false
			}
			if buildInfo, err := buildinfo.Read(reader); err == nil {
				if version, ok := parseGoVersion(buildInfo.GoVersion); ok {
					return version, true
				}
			}
		}
	}

	if elfFile == nil {
		return [2]int{}, false
	}

	dw, err := boundedDWARF(elfFile)
	if err != nil {
		return [2]int{}, false
	}

	return resolveGoVersionFromDWARF(dw)
}

func resolveGoVersionFromDWARF(data *dwarf.Data) ([2]int, bool) {
	if data == nil {
		return [2]int{}, false
	}

	r := data.Reader()
	for {
		ent, err := r.Next()
		if err != nil || ent == nil {
			return [2]int{}, false
		}

		if ent.Tag == dwarf.TagCompileUnit {
			if producer, _ := ent.Val(dwarf.AttrProducer).(string); producer != "" {
				if version, ok := parseGoVersion(producer); ok {
					return version, true
				}
			}
		}

		if ent.Children {
			r.SkipChildren()
		}
	}
}

func resolveGoRuntimeGoidOffset(elfFile *elf.File) (uint64, string, error) {
	if elfFile == nil {
		return 0, "unavailable", errors.New("nil elf file")
	}
	dw, err := boundedDWARF(elfFile)
	if err != nil {
		return 0, "unavailable", err
	}
	offset, err := getStructFieldOffsetFromDWARF(dw, []string{"runtime.g", "g"}, "goid")
	if err != nil {
		return 0, "unavailable", err
	}
	return offset, "dwarf", nil
}

// Layouts are checked against runtime2.go for released Go 1.15 through 1.26.
// syscallbp arrived in 1.23; gobuf.ret disappeared in 1.25. Unknown toolchains
// require real DWARF rather than guessing an offset from the collector's ABI.
func knownRuntimeGoidOffset(version [2]int, arch string) (uint64, bool) {
	if version[0] != 1 || version[1] < 15 || version[1] > 26 {
		return 0, false
	}
	var pointerSize uint64
	switch arch {
	case "386":
		pointerSize = 4
	case "amd64", "arm64":
		pointerSize = 8
	default:
		return 0, false
	}
	pointers := uint64(18)
	if version[1] == 23 || version[1] == 24 {
		pointers++
	}
	return pointers*pointerSize + 8, true
}

func boundedDWARF(f *elf.File) (*dwarf.Data, error) {
	return bpfutil.BoundedDWARF(f, 64<<20)
}

func resolveGoRuntimeRegisterABI(goVersion [2]int, known bool, arch string) (bool, error) {
	if !known {
		return false, fmt.Errorf("unknown Go version")
	}

	if goVersion[0] != 1 {
		return false, fmt.Errorf("unsupported Go major version %d", goVersion[0])
	}

	switch arch {
	case "386":
		return false, nil
	case "amd64":
		return goVersion[1] >= 17, nil
	case "arm64":
		return goVersion[1] >= 18, nil
	default:
		return false, fmt.Errorf("unsupported arch %q", arch)
	}
}

func getStructFieldOffsetFromDWARF(data *dwarf.Data, structNames []string, fieldName string) (uint64, error) {
	r := data.Reader()
	for {
		ent, err := r.Next()
		if err != nil {
			return 0, err
		}
		if ent == nil {
			break
		}

		if ent.Tag == dwarf.TagStructType {
			if name, _ := ent.Val(dwarf.AttrName).(string); name != "" {
				for _, candidate := range structNames {
					if name == candidate {
						offset, fieldErr := getStructFieldOffsetFromDWARFEntry(r, ent, fieldName)
						if fieldErr == nil {
							return offset, nil
						}
						if !errors.Is(fieldErr, errDWARFFieldMissing) {
							return 0, fieldErr
						}
						break
					}
				}
			}
		}

		if ent.Children && ent.Tag != dwarf.TagCompileUnit {
			r.SkipChildren()
		}
	}

	return 0, fmt.Errorf("struct %q not found", structNames)
}

func getStructFieldOffsetFromDWARFEntry(r *dwarf.Reader, ent *dwarf.Entry, fieldName string) (uint64, error) {
	if !ent.Children {
		return 0, fmt.Errorf("%w: struct has no children", errDWARFFieldMissing)
	}

	for {
		child, err := r.Next()
		if err != nil {
			return 0, err
		}
		if child == nil || child.Tag == 0 {
			break
		}

		if child.Tag == dwarf.TagMember {
			if name, _ := child.Val(dwarf.AttrName).(string); name == fieldName {
				return dwarfFieldOffset(child)
			}
		}

		if child.Children {
			r.SkipChildren()
		}
	}

	return 0, fmt.Errorf("%w: %q", errDWARFFieldMissing, fieldName)
}

func dwarfFieldOffset(ent *dwarf.Entry) (uint64, error) {
	loc := ent.Val(dwarf.AttrDataMemberLoc)
	switch v := loc.(type) {
	case int64:
		if v < 0 {
			return 0, fmt.Errorf("negative offset %d", v)
		}
		return uint64(v), nil
	case uint64:
		return v, nil
	default:
		return 0, fmt.Errorf("unsupported DWARF member location type %T", loc)
	}
}

func normalizeSymbolLocation(elfFile *elf.File, sym *symbolLocation) *symbolLocation {
	if elfFile.Type == elf.ET_EXEC || elfFile.Type == elf.ET_DYN {
		for _, prog := range elfFile.Progs {
			if prog.Type == elf.PT_LOAD && sym.Start >= prog.Vaddr && sym.Start < prog.Vaddr+prog.Memsz {
				sym.Start = sym.Start - prog.Vaddr + prog.Off
				sym.End = sym.End - prog.Vaddr + prog.Off
				return sym
			}
		}
	}
	return sym
}

// Linux x86 prefixes are checked against released runtime2.go/signal_unix.go.
// Go1.19..1.24 explicitly pad m.divmod on386; Go1.25 removes gobuf.ret.
func knownRuntimeMachineLayout(version [2]int, arch string) (gm, curg uint64, known bool) {
	if version[0] != 1 || version[1] < 15 || version[1] > 26 {
		return 0, 0, false
	}
	width := uint64(8)
	curg = 192
	switch arch {
	case "amd64":
	case "386":
		width = 4
		curg = 104
		if version[1] >= 19 && version[1] <= 24 {
			curg += 4
		}
	default:
		return 0, 0, false
	}
	if version[1] >= 25 {
		curg -= width
	}
	return 6 * width, curg, true
}
