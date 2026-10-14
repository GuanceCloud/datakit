//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package bpfutil

import (
	"bytes"
	"strings"
	"testing"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/asm"
	binaries "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/c"
)

func TestAPIFlowUsesSingleEventScratchAndNoPrivateNATMaps(t *testing.T) {
	for _, load := range []func() ([]byte, error){binaries.APIFlowBin, binaries.APIFlowLegacyBin} {
		data, err := load()
		if err != nil {
			t.Fatal(err)
		}
		spec, err := ebpf.LoadCollectionSpecFromReader(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		scratch := spec.Maps["mp_network_data_per_cpu"]
		if scratch == nil || scratch.ValueSize != 2272 {
			t.Fatalf("unexpected single-event scratch: %+v", scratch)
		}
		if spec.Maps["mp_network_events_per_cpu"] != nil {
			t.Fatal("duplicate event scratch remains")
		}
		for name := range spec.Maps {
			if strings.HasPrefix(name, "bpfmap_conntrack_") {
				t.Fatalf("private NAT map remains: %s", name)
			}
		}
	}
	data, err := binaries.APIFlowLegacyBin()
	if err != nil {
		t.Fatal(err)
	}
	spec, err := ebpf.LoadCollectionSpecFromReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ins := range spec.Programs["kprobe__tcp_close"].Instructions {
		if ins.OpCode.ALUOp() == asm.And && ins.Constant == 511 {
			found = true
		}
	}
	if !found {
		t.Fatal("legacy verifier output-length bound was optimized away")
	}
}
