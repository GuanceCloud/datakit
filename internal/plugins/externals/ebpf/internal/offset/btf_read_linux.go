//go:build linux

package offset

import (
	"debug/elf"
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/cilium/ebpf/btf"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
)

const kernelBTFReadBudget = 128 << 20
const kernelBTFSectionBudget = 64 << 20
const kernelBTFSymbolSectionBudget = 32 << 20

// A budget applies to actual reads, including virtual files with zero stat size.
// Header/section checks run before the parser allocates their declared payloads.
type btfBudgetReader struct {
	reader    io.ReaderAt
	remaining int64
	exceeded  bool
}

func (r *btfBudgetReader) ReadAt(p []byte, offset int64) (int, error) {
	if offset < 0 || int64(len(p)) > r.remaining {
		r.exceeded = true
		return 0, bpfutil.ErrFileReadBudget
	}
	n, err := r.reader.ReadAt(p, offset)
	r.remaining -= int64(n)
	return n, err
}

func checkBTFHeader(reader io.ReaderAt, available uint64) error {
	var raw [24]byte
	if _, err := reader.ReadAt(raw[:], 0); err != nil {
		return err
	}
	var order binary.ByteOrder
	switch {
	case binary.LittleEndian.Uint16(raw[:2]) == 0xeb9f:
		order = binary.LittleEndian
	case binary.BigEndian.Uint16(raw[:2]) == 0xeb9f:
		order = binary.BigEndian
	default:
		return fmt.Errorf("invalid BTF magic")
	}
	header := uint64(order.Uint32(raw[4:8]))
	typeOff := uint64(order.Uint32(raw[8:12]))
	typeLen := uint64(order.Uint32(raw[12:16]))
	strOff := uint64(order.Uint32(raw[16:20]))
	strLen := uint64(order.Uint32(raw[20:24]))
	if header < 24 || header > kernelBTFSectionBudget || typeLen > kernelBTFSectionBudget || strLen > kernelBTFSectionBudget || typeLen+strLen > kernelBTFSectionBudget || header+typeOff+typeLen > available || header+strOff+strLen > available {
		return bpfutil.ErrFileReadBudget
	}
	return nil
}
func loadBoundedBTF(path string) (spec *btf.Spec, err error) {
	var reader *btfBudgetReader
	defer func() {
		var bytes int64
		reason := ""
		if reader != nil {
			bytes = kernelBTFReadBudget - reader.remaining
		}
		if err != nil {
			reason = "read"
			if reader == nil {
				reason = "open"
			} else if reader.exceeded || errors.Is(err, bpfutil.ErrFileReadBudget) {
				reason = "budget"
			}
		}
		exporter.ObserveFileRead("offset", "kernel_btf", bytes, reason)
	}()

	file, err := bpfutil.OpenRegularFile(path)
	if err != nil {
		return nil, err
	}
	defer file.Close() //nolint:errcheck
	reader = &btfBudgetReader{reader: file, remaining: kernelBTFReadBudget}
	var magic [4]byte
	if _, err := reader.ReadAt(magic[:], 0); err != nil {
		return nil, err
	}
	if magic == [4]byte{0x7f, 'E', 'L', 'F'} {
		executable, err := bpfutil.NewELFFile(reader)
		if err != nil {
			return nil, err
		}
		section := executable.Section(".BTF")
		if section == nil {
			return nil, btf.ErrNotFound
		}
		if section.ReaderAt == nil || section.Size > kernelBTFSectionBudget {
			return nil, bpfutil.ErrFileReadBudget
		}
		if err := checkBTFHeader(section.ReaderAt, section.Size); err != nil {
			return nil, err
		}
		var symbols uint64
		for _, section := range executable.Sections {
			if section.Type == elf.SHT_SYMTAB || section.Type == elf.SHT_STRTAB {
				if section.Size > kernelBTFSymbolSectionBudget || symbols > kernelBTFSectionBudget-section.Size {
					return nil, bpfutil.ErrFileReadBudget
				}
				symbols += section.Size
			}
		}
	} else if err := checkBTFHeader(reader, kernelBTFSectionBudget); err != nil {
		return nil, err
	}
	return btf.LoadSpecFromReader(reader)
}
