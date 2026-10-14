// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

// This command validates compiled objects in the isolated guest without attaching
// them. The smoke fixture separately exercises the real loader and flow values.
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/asm"
	"github.com/cilium/ebpf/btf"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
	"golang.org/x/sys/unix"
)

func main() {
	if err := check(); err != nil {
		fmt.Fprintln(os.Stderr, "BPF_CHECK_FAILED:", err)
		os.Exit(1)
	}
}

func check() error {
	if len(os.Args) != 2 {
		return fmt.Errorf("usage: bpfcheck OBJECT_DIRECTORY")
	}
	if err := unix.Setrlimit(unix.RLIMIT_MEMLOCK, &unix.Rlimit{Cur: ^uint64(0), Max: ^uint64(0)}); err != nil {
		return err
	}
	version, err := bpfutil.CurrentKernelVersion()
	if err != nil {
		return err
	}
	files, err := filepath.Glob(filepath.Join(os.Args[1], "*.o"))
	if err != nil {
		return err
	}
	if len(files) != 16 {
		return fmt.Errorf("expected 16 objects, got %d", len(files))
	}
	objects, programs := 0, 0
	for _, path := range files {
		spec, err := ebpf.LoadCollectionSpec(path)
		if err != nil {
			return err
		}
		if version < 0x0005000200000000 && spec.Maps[".rodata"] != nil {
			fmt.Fprintln(os.Stdout, "BPF_CHECK_SKIP readonly globals:", filepath.Base(path))
			continue
		}
		constants := map[string]interface{}{}
		for name, m := range spec.Maps {
			if m.MaxEntries > 1024 {
				m.MaxEntries = 1024
			}
			if !strings.HasPrefix(name, ".rodata") {
				continue
			}
			section, ok := m.Value.(*btf.Datasec)
			if !ok {
				continue
			}
			for _, v := range section.Vars {
				value := uint64(16)
				if v.Type.TypeName() == "kernel_version" {
					value = version
				}
				constants[v.Type.TypeName()] = value
			}
		}
		if err := spec.RewriteConstants(constants); err != nil {
			return err
		}
		for _, prog := range spec.Programs {
			for i := range prog.Instructions {
				ins := &prog.Instructions[i]
				if !ins.IsConstantLoad(asm.DWord) || uint64(ins.Constant)&0xffffffff00000000 != 0x54A17EAD00000000 {
					continue
				}
				switch uint64(ins.Constant) & 0xffffffff {
				case 0x001:
					ins.Constant = int64(version)
				case 0x024:
					ins.Constant = 0
					if version < 0x0005000300000000 {
						ins.Constant = 1
					}
				default:
					ins.Constant = 16
				}
			}
		}
		coll, err := ebpf.NewCollectionWithOptions(spec, ebpf.CollectionOptions{Programs: ebpf.ProgramOptions{LogSize: 8 * 1024 * 1024}})
		if err != nil {
			var verifier *ebpf.VerifierError
			if errors.As(err, &verifier) {
				return fmt.Errorf("%s: %w\n%+v", filepath.Base(path), err, verifier)
			}
			return fmt.Errorf("%s: %w", filepath.Base(path), err)
		}
		objects++
		programs += len(coll.Programs)
		fmt.Fprintf(os.Stdout, "BPF_CHECK_OK %s programs=%d\n", filepath.Base(path), len(coll.Programs))
		coll.Close()
	}
	fmt.Fprintf(os.Stdout, "BPF_CHECK_DONE objects=%d programs=%d\n", objects, programs)
	return nil
}
