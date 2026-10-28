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
		recovery := spec.Maps["mp_apiflow_recovery"]
		if recovery == nil || recovery.Type != ebpf.Array || recovery.KeySize != 4 || recovery.ValueSize != 2296 || recovery.MaxEntries != 2048 {
			t.Fatalf("unbounded or incompatible recovery map: %+v", recovery)
		}
		claims := spec.Maps["mp_apiflow_recovery_claims"]
		if claims == nil || claims.Type != ebpf.Hash || claims.KeySize != 4 || claims.ValueSize != 16 || claims.MaxEntries != 2048 {
			t.Fatalf("incompatible recovery ownership map: %+v", claims)
		}
		scratch := spec.Maps["mp_network_data_per_cpu"]
		if scratch == nil || scratch.ValueSize != 2296 {
			t.Fatalf("unexpected single-event scratch: %+v", scratch)
		}
		// The old verifier envelope uses an explicit 511-byte bound. Its
		// variable prefix must still fit after metadata grows.
		if legacyOutput := scratch.ValueSize - 2048 - 8 + 256; legacyOutput > 511 {
			t.Fatalf("legacy event no longer fits its output bound: %d", legacyOutput)
		}
		if spec.Maps["mp_network_events_per_cpu"] != nil {
			t.Fatal("duplicate event scratch remains")
		}
		for _, name := range []string{"bpfmap_sockets", "bpfmap_flows"} {
			if mp := spec.Maps[name]; mp == nil || mp.Type != ebpf.Hash || mp.MaxEntries != 1 {
				t.Fatalf("standalone L7 allocated a private flow store: %s %+v", name, mp)
			}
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
