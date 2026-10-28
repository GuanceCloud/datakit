//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package bpfutil

import (
	"bytes"
	"testing"

	"github.com/cilium/ebpf"
	binaries "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/c"
	"golang.org/x/sys/unix"
)

func TestNetflowTracingMapsPreallocate(t *testing.T) {
	for name, load := range map[string]func() ([]byte, error){
		"modern": binaries.NetFlowBin, "legacy": binaries.NetFlowLegacyBin,
	} {
		t.Run(name, func(t *testing.T) {
			data, err := load()
			if err != nil {
				t.Fatal(err)
			}
			spec, err := ebpf.LoadCollectionSpecFromReader(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			for name, mp := range spec.Maps {
				// Tracing can run inside the allocator itself. This contract
				// must hold in the shipped ELF, not just the C declaration.
				if (mp.Type == ebpf.Hash || mp.Type == ebpf.PerCPUHash || mp.Type == ebpf.HashOfMaps) && mp.Flags&unix.BPF_F_NO_PREALLOC != 0 {
					t.Errorf("tracing map %s performs runtime allocation", name)
				}
			}
			faults, flows := spec.Maps["bpfmap_flow_faults"], spec.Maps["bpfmap_flows"]
			if faults == nil || flows == nil {
				t.Fatal("missing flow or diagnostic map")
			}
			if faults.Type != ebpf.Hash || faults.KeySize != 16 || faults.ValueSize != 144 || faults.MaxEntries != flows.MaxEntries {
				t.Fatalf("incompatible flow diagnostic storage: %+v", faults)
			}
		})
	}
}
