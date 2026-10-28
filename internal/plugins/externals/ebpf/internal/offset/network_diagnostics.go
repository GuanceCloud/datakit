//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package offset

import (
	"github.com/cilium/ebpf/btf"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
)

var diagnosticOffsetFields = []struct{ name, owner, field string }{
	{"offset_sk_ack_backlog", "sock", "sk_ack_backlog"},
	{"offset_sk_max_ack_backlog", "sock", "sk_max_ack_backlog"},
	{"offset_sk_err", "sock", "sk_err"},
	{"offset_copied_seq", "tcp_sock", "copied_seq"},
	{"offset_write_seq", "tcp_sock", "write_seq"},
	{"offset_tcp_snd_una", "tcp_sock", "snd_una"},
	{"offset_tcp_snd_nxt", "tcp_sock", "snd_nxt"},
	{"offset_tcp_rcv_nxt", "tcp_sock", "rcv_nxt"},
	{"offset_tcp_snd_wnd", "tcp_sock", "snd_wnd"},
	{"offset_tcp_total_retrans", "tcp_sock", "total_retrans"},
}

// Prefer field metadata, then validate missing fields using private sockets.
// Missing fields disable only that evidence; ordinary collection still starts.
func NetworkDiagnosticPatches(kernel []bpfutil.ConstantPatch, verify bool) []bpfutil.ConstantPatch {
	specs := diagnosticOffsetFields
	values := map[string]uint64{}
	for _, patch := range kernel {
		if value, ok := patch.Value.(uint64); ok && value != 0 {
			values[patch.Name] = value
		}
	}
	layout := cachedKernelLayout()
	err := layout.loadErr
	missingFull := false
	for _, item := range specs {
		if values[item.name] == 0 && err == nil {
			values[item.name] = layout.diagnostics[item.name]
		}
		missingFull = missingFull || (item.name != "offset_tcp_total_retrans" && values[item.name] == 0)
	}
	missingRetransmit := values["offset_tcp_total_retrans"] == 0
	if (missingFull || missingRetransmit) && verify {
		if confirmed, err := guessNetworkDiagnostics(kernel, missingFull, missingRetransmit); err != nil {
			l.Warnf("network diagnostic offset self-test unavailable: %v", err)
		} else {
			for name, value := range confirmed {
				if values[name] == 0 {
					values[name] = value
				}
			}
		}
	}
	return networkDiagnosticPatches(values)
}

func networkDiagnosticPatches(values map[string]uint64) []bpfutil.ConstantPatch {
	patches := make([]bpfutil.ConstantPatch, 0, len(diagnosticOffsetFields))
	for _, item := range diagnosticOffsetFields {
		value := values[item.name]
		// Preserve independently verified L7 sequence patches if optional
		// diagnostic inference failed or was disabled.
		if value != 0 || (item.name != "offset_copied_seq" && item.name != "offset_write_seq") {
			patches = append(patches, bpfutil.ConstantPatch{Name: item.name, Value: value})
		}
	}
	return patches
}

func diagnosticFieldOffset(spec *btf.Spec, owner, name string) uint64 {
	var st *btf.Struct
	if spec == nil || spec.TypeByName(owner, &st) != nil {
		return 0
	}
	for _, member := range st.Members {
		if member.Name != name || member.BitfieldSize != 0 || member.Offset%8 != 0 {
			continue
		}
		size, err := btf.Sizeof(member.Type)
		offset := uint64(member.Offset / 8)
		if err == nil && size == 4 && offset > 0 && offset%4 == 0 && offset+4 <= uint64(st.Size) && offset < 65536 {
			return offset
		}
	}
	return 0
}

// NetflowOffsetPatches keeps the original retransmits field independent of the
// optional diagnostics feature. A counter-only fallback needs no packet ring,
// listener/queue challenges or permanent additional probe.
func NetflowOffsetPatches(kernel []bpfutil.ConstantPatch, diagnostics bool) []bpfutil.ConstantPatch {
	patches := NetworkDiagnosticPatches(kernel, diagnostics)
	if !diagnostics {
		for i := range patches {
			if patches[i].Name != "offset_tcp_total_retrans" || patches[i].Value != uint64(0) {
				continue
			}
			if values, err := guessNetworkDiagnostics(kernel, false, true); err == nil {
				patches[i].Value = values["offset_tcp_total_retrans"]
			} else {
				l.Warnf("TCP retransmit offset self-test unavailable: %v", err)
			}
		}
	}
	return patches
}
