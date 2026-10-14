//go:build linux

package l7flow

import "golang.org/x/net/bpf"

// Absolute/indirect offsets follow Ethernet + IP + TCP. Both protocol lengths
// are checked, so ACKs with data, including cork/splice without PSH, are retained.
func payloadSocketFilter(loopbacks []int) ([]bpf.RawInstruction, error) {
	type branch struct {
		at      int
		yes, no string
	}
	var code []bpf.Instruction
	labels := make(map[string]int)
	var branches []branch
	mark := func(name string) { labels[name] = len(code) }
	emit := func(ins bpf.Instruction) { code = append(code, ins) }
	jump := func(cond bpf.JumpTest, val uint32, yes, no string) {
		branches = append(branches, branch{len(code), yes, no})
		emit(bpf.JumpIf{Cond: cond, Val: val})
	}
	if len(loopbacks) > 0 {
		emit(bpf.LoadExtension{Num: bpf.ExtType})
		jump(bpf.JumpEqual, 4, "outgoing", "ethernet")
		mark("outgoing")
		emit(bpf.LoadExtension{Num: bpf.ExtInterfaceIndex})
		for _, index := range loopbacks {
			jump(bpf.JumpEqual, uint32(index), "drop", "")
		}
	}
	mark("ethernet")
	emit(bpf.LoadAbsolute{Off: 12, Size: 2})
	jump(bpf.JumpEqual, 0x0800, "ipv4", "")
	jump(bpf.JumpEqual, 0x86dd, "ipv6", "")
	jump(bpf.JumpEqual, 0x8100, "accept", "")
	jump(bpf.JumpEqual, 0x88a8, "accept", "drop")
	mark("ipv4")
	emit(bpf.LoadAbsolute{Off: 23, Size: 1})
	jump(bpf.JumpEqual, 6, "", "drop")
	emit(bpf.LoadAbsolute{Off: 20, Size: 2})
	jump(bpf.JumpBitsSet, 0x3fff, "drop", "")
	emit(bpf.LoadMemShift{Off: 14})
	emit(bpf.LoadIndirect{Off: 26, Size: 1})
	emit(bpf.ALUOpConstant{Op: bpf.ALUOpShiftRight, Val: 4})
	emit(bpf.ALUOpConstant{Op: bpf.ALUOpMul, Val: 4})
	emit(bpf.ALUOpX{Op: bpf.ALUOpAdd})
	emit(bpf.TAX{})
	emit(bpf.LoadAbsolute{Off: 16, Size: 2})
	jump(bpf.JumpGreaterThan, 0, "ipv4length", "drop")
	mark("ipv4length")
	emit(bpf.JumpIfX{Cond: bpf.JumpGreaterThan, SkipTrue: 3})
	emit(bpf.LoadMemShift{Off: 14})
	emit(bpf.LoadIndirect{Off: 27, Size: 1})
	jump(bpf.JumpBitsSet, 7, "accept", "drop")
	// The length comparison jumps to this branch only when payload exists.
	jump(bpf.JumpGreaterThan, 0, "accept", "drop")
	mark("ipv6")
	emit(bpf.LoadAbsolute{Off: 20, Size: 1})
	jump(bpf.JumpEqual, 6, "ipv6tcp", "")
	for _, header := range []uint32{0, 43, 60, 51} {
		jump(bpf.JumpEqual, header, "accept", "")
	}
	jump(bpf.JumpEqual, 44, "drop", "drop")
	mark("ipv6tcp")
	emit(bpf.LoadAbsolute{Off: 66, Size: 1})
	emit(bpf.ALUOpConstant{Op: bpf.ALUOpShiftRight, Val: 4})
	emit(bpf.ALUOpConstant{Op: bpf.ALUOpMul, Val: 4})
	emit(bpf.TAX{})
	emit(bpf.LoadAbsolute{Off: 18, Size: 2})
	emit(bpf.JumpIfX{Cond: bpf.JumpGreaterThan, SkipTrue: 2})
	emit(bpf.LoadAbsolute{Off: 67, Size: 1})
	jump(bpf.JumpBitsSet, 7, "accept", "drop")
	jump(bpf.JumpGreaterThan, 0, "accept", "drop")
	mark("accept")
	emit(bpf.RetConstant{Val: 128 << 10})
	mark("drop")
	emit(bpf.RetConstant{Val: 0})
	for _, br := range branches {
		ins := code[br.at].(bpf.JumpIf)
		if br.yes != "" {
			ins.SkipTrue = uint8(labels[br.yes] - br.at - 1)
		}
		if br.no != "" {
			ins.SkipFalse = uint8(labels[br.no] - br.at - 1)
		}
		code[br.at] = ins
	}
	return bpf.Assemble(code)
}
