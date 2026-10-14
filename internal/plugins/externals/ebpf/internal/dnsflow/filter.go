//go:build linux

package dnsflow

import (
	"fmt"

	"golang.org/x/net/bpf"
)

// Only extension-header and fragmented candidates bypass the port check. The
// bounded userspace decoder then walks headers and reassembles DNS fragments.
func dnsSocketFilter() ([]bpf.RawInstruction, error) {
	type branch struct {
		at      int
		yes, no string
	}
	var code []bpf.Instruction
	labels := map[string]int{}
	var branches []branch
	emit := func(i bpf.Instruction) { code = append(code, i) }
	label := func(name string) { labels[name] = len(code) }
	jump := func(value uint32, yes, no string) {
		branches = append(branches, branch{len(code), yes, no})
		emit(bpf.JumpIf{Cond: bpf.JumpEqual, Val: value})
	}
	for depth := 0; depth < 3; depth++ {
		label(fmt.Sprintf("ether%d", depth))
		emit(bpf.LoadAbsolute{Off: uint32(12 + 4*depth), Size: 2})
		jump(0x800, fmt.Sprintf("v4_%d", depth), "")
		jump(0x86dd, fmt.Sprintf("v6_%d", depth), "")
		if depth < 2 {
			jump(0x8100, fmt.Sprintf("ether%d", depth+1), "")
			jump(0x88a8, fmt.Sprintf("ether%d", depth+1), "drop")
		} else {
			jump(0x8100, "drop", "drop")
		}
	}
	for depth := 0; depth < 3; depth++ {
		base := uint32(14 + 4*depth)
		id := fmt.Sprint(depth)
		label("v4_" + id)
		emit(bpf.LoadAbsolute{Off: base + 9, Size: 1})
		jump(6, "v4_proto_"+id, "")
		jump(17, "v4_proto_"+id, "drop")
		label("v4_proto_" + id)
		emit(bpf.LoadAbsolute{Off: base + 6, Size: 2})
		emit(bpf.ALUOpConstant{Op: bpf.ALUOpAnd, Val: 0x1fff})
		jump(0, "v4_ports_"+id, "accept")
		label("v4_ports_" + id)
		emit(bpf.LoadMemShift{Off: base})
		emit(bpf.LoadIndirect{Off: base, Size: 2})
		jump(53, "accept", "")
		emit(bpf.LoadIndirect{Off: base + 2, Size: 2})
		jump(53, "accept", "drop")
		label("v6_" + id)
		emit(bpf.LoadAbsolute{Off: base + 6, Size: 1})
		jump(6, "v6_ports_"+id, "")
		jump(17, "v6_ports_"+id, "")
		for _, next := range []uint32{0, 43, 44, 60, 51} {
			jump(next, "accept", "")
		}
		jump(255, "drop", "drop")
		label("v6_ports_" + id)
		emit(bpf.LoadAbsolute{Off: base + 40, Size: 2})
		jump(53, "accept", "")
		emit(bpf.LoadAbsolute{Off: base + 42, Size: 2})
		jump(53, "accept", "drop")
	}
	label("accept")
	emit(bpf.RetConstant{Val: 262144})
	label("drop")
	emit(bpf.RetConstant{Val: 0})
	for _, v := range branches {
		instruction := code[v.at].(bpf.JumpIf)
		if v.yes != "" {
			instruction.SkipTrue = uint8(labels[v.yes] - v.at - 1)
		}
		if v.no != "" {
			instruction.SkipFalse = uint8(labels[v.no] - v.at - 1)
		}
		code[v.at] = instruction
	}
	return bpf.Assemble(code)
}
