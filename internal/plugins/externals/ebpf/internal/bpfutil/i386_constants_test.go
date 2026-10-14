//go:build linux && 386

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package bpfutil

import (
	"bytes"
	"testing"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/asm"
	binaries "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/c"
)

// Exercise the actual clang/LLVM output. A source-level opaque expression can
// still be folded by LLVM and silently discard the runtime ABI branch.
func TestI386CompiledConstantsRemainPatchable(t *testing.T) {
	for _, object := range []struct {
		name   string
		load   func() ([]byte, error)
		legacy bool
	}{
		{"netflow", binaries.NetFlowBin, false},
		{"netflow_legacy", binaries.NetFlowLegacyBin, true},
	} {
		t.Run(object.name, func(t *testing.T) {
			data, err := object.load()
			if err != nil {
				t.Fatal(err)
			}
			spec, err := ebpf.LoadCollectionSpecFromReader(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			for _, test := range []struct{ program, constant string }{
				{"kprobe__ip6_make_skb", "dk_kernel_stack_legacy"},
				{"kprobe__udp_recvmsg", "dk_kernel_stack_legacy"},
				{"kprobe__ip6_make_skb", "kernel_version"},
			} {
				// Each assertion starts with the unmodified compiler output.
				spec, err = ebpf.LoadCollectionSpecFromReader(bytes.NewReader(data))
				if err != nil {
					t.Fatal(err)
				}
				if !object.legacy && test.constant == "kernel_version" {
					continue
				}
				prog := spec.Programs[test.program]
				if prog == nil {
					t.Fatalf("missing program %s", test.program)
				}
				sentinel := int64(legacyConstSentinels[test.constant])
				found := false
				for _, ins := range prog.Instructions {
					if ins.IsConstantLoad(asm.DWord) && ins.Constant == sentinel {
						found = true
					}
				}
				if !found {
					t.Fatalf("%s: compiler removed %s", test.program, test.constant)
				}
				if err := rewriteLegacyConstants(spec, []Constant{{Name: test.constant, Value: uint64(0)}}); err != nil {
					t.Fatal(err)
				}
				for _, ins := range prog.Instructions {
					if ins.IsConstantLoad(asm.DWord) && ins.Constant == sentinel {
						t.Fatalf("unpatched %s", test.constant)
					}
				}
			}
		})
	}
}
