//go:build linux

package offset

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
)

func TestBTFHeaderRejectsOversizedPayloadBeforeParsing(t *testing.T) {
	for _, order := range []binary.ByteOrder{binary.LittleEndian, binary.BigEndian} {
		raw := make([]byte, 24)
		order.PutUint16(raw, 0xeb9f)
		raw[2] = 1
		order.PutUint32(raw[4:8], 24)
		order.PutUint32(raw[20:24], 0xffffffff)
		if err := checkBTFHeader(bytes.NewReader(raw), kernelBTFSectionBudget); !errors.Is(err, bpfutil.ErrFileReadBudget) {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "btf")
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadBoundedBTF(path); !errors.Is(err, bpfutil.ErrFileReadBudget) {
			t.Fatal(err)
		}
	}
}
func TestBTFReadBudgetCountsActualReads(t *testing.T) {
	r := &btfBudgetReader{reader: bytes.NewReader(make([]byte, 100)), remaining: 8}
	if n, err := r.ReadAt(make([]byte, 5), 0); n != 5 || err != nil {
		t.Fatal(n, err)
	}
	if n, err := r.ReadAt(make([]byte, 4), 0); n != 0 || !errors.Is(err, bpfutil.ErrFileReadBudget) {
		t.Fatal(n, err)
	}
	if n, err := r.ReadAt(make([]byte, 3), 0); n != 3 || err != nil {
		t.Fatal(n, err)
	}
}
func TestNativeBoundedKernelBTF(t *testing.T) {
	if os.Getenv("DK_EBPF_TEST_BTF_IO") != "1" {
		t.Skip("explicit native BTF fixture")
	}
	if path := os.Getenv("DK_EBPF_TEST_BTF_ELF"); path != "" {
		if _, err := loadBoundedBTF(path); err != nil {
			t.Fatal("ELF BTF", err)
		}
	}
	if _, err := loadBoundedBTF("/sys/kernel/btf/vmlinux"); err != nil {
		t.Fatal(err)
	}
}
