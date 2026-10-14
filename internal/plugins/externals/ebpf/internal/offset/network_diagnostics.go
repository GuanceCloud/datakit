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
}

// Prefer field metadata, then validate missing fields using private sockets.
// Missing fields disable only that evidence; ordinary collection still starts.
func NetworkDiagnosticPatches(kernel []bpfutil.ConstantPatch, verify bool) []bpfutil.ConstantPatch {
	specs := diagnosticOffsetFields
	values := map[string]uint64{}
	layout := cachedKernelLayout()
	err := layout.loadErr
	missing := false
	for _, item := range specs {
		if err == nil {
			values[item.name] = layout.diagnostics[item.name]
		}
		missing = missing || values[item.name] == 0
	}
	if missing && verify {
		if confirmed, err := guessNetworkDiagnostics(kernel); err != nil {
			l.Warnf("network diagnostic offset self-test unavailable: %v", err)
		} else {
			for name, value := range confirmed {
				if values[name] == 0 {
					values[name] = value
				}
			}
		}
	}
	patches := make([]bpfutil.ConstantPatch, 0, len(specs))
	for _, item := range specs {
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
