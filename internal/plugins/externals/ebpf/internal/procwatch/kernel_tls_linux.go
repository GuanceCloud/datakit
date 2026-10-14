//go:build linux

package procwatch

import (
	"encoding/binary"
	"fmt"
	"runtime"
	"strings"
	"unsafe"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/asm"
	"github.com/cilium/ebpf/link"
	"golang.org/x/sys/unix"
)

// Infer the actual task TLS descriptor array using an unused GDT TLS slot on
// this private, locked thread. Two descriptor words must match the controlled
// sentinel; nothing is written to task memory and the descriptor is cleared.
func inferI386TaskTLS() (int32, error) {
	if runtime.GOARCH != "386" {
		return 0, fmt.Errorf("not i386")
	}
	var uname unix.Utsname
	if err := unix.Uname(&uname); err != nil {
		return 0, err
	}
	var machine []byte
	for _, b := range uname.Machine {
		if b == 0 {
			break
		}
		machine = append(machine, b)
	}
	if !strings.HasPrefix(string(machine), "i") || !strings.HasSuffix(string(machine), "86") {
		return 0, fmt.Errorf("not an i386 kernel: %s", machine)
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	descriptor := [4]uint32{0xffffffff, 0x71ab29f4, 0xf1e67, 0x51}
	if _, _, errno := unix.RawSyscall(243, uintptr(unsafe.Pointer(&descriptor[0])), 0, 0); errno != 0 {
		return 0, errno
	}
	defer func() {
		empty := [4]uint32{descriptor[0], 0, 0, 0x28}
		unix.RawSyscall(243, uintptr(unsafe.Pointer(&empty[0])), 0, 0)
	}()
	if descriptor[0] < 6 || descriptor[0] > 8 {
		return 0, fmt.Errorf("unexpected TLS slot %d", descriptor[0])
	}
	config, err := ebpf.NewMap(&ebpf.MapSpec{Name: "dk_tls_config", Type: ebpf.Array, KeySize: 4, ValueSize: 4, MaxEntries: 1})
	if err != nil {
		return 0, err
	}
	defer config.Close()
	result, err := ebpf.NewMap(&ebpf.MapSpec{Name: "dk_tls_scan", Type: ebpf.Array, KeySize: 4, ValueSize: 40, MaxEntries: 1})
	if err != nil {
		return 0, err
	}
	defer result.Close()
	const marker = 0x6bd21073
	instructions := asm.Instructions{
		asm.LoadMem(asm.R0, asm.R1, 8, asm.Word), asm.JNE.Imm(asm.R0, 20, "done"),
		asm.LoadMem(asm.R0, asm.R1, 12, asm.Word), asm.JNE.Imm(asm.R0, marker, "done"),
		asm.Mov.Imm(asm.R0, 0), asm.StoreMem(asm.R10, -4, asm.R0, asm.Word),
		asm.LoadMapPtr(asm.R1, config.FD()), asm.Mov.Reg(asm.R2, asm.R10), asm.Add.Imm(asm.R2, -4), asm.FnMapLookupElem.Call(), asm.JEq.Imm(asm.R0, 0, "done"),
		asm.LoadMem(asm.R6, asm.R0, 0, asm.Word), asm.JGT.Imm(asm.R6, 8192-32, "done"),
		asm.LoadMapPtr(asm.R1, result.FD()), asm.Mov.Reg(asm.R2, asm.R10), asm.Add.Imm(asm.R2, -4), asm.FnMapLookupElem.Call(), asm.JEq.Imm(asm.R0, 0, "done"), asm.Mov.Reg(asm.R7, asm.R0),
		asm.StoreMem(asm.R7, 4, asm.R6, asm.Word), asm.FnGetCurrentTask.Call(), asm.Mov.Reg(asm.R3, asm.R0), asm.Add.Reg(asm.R3, asm.R6),
		asm.Mov.Reg(asm.R1, asm.R7), asm.Add.Imm(asm.R1, 8), asm.Mov.Imm(asm.R2, 32), asm.FnProbeRead.Call(), asm.StoreMem(asm.R7, 0, asm.R0, asm.Word),
		asm.Mov.Imm(asm.R0, 0).WithSymbol("done"), asm.Return(),
	}
	program, err := ebpf.NewProgram(&ebpf.ProgramSpec{Name: "dk_tls_calibrate", Type: ebpf.TracePoint, License: "GPL", Instructions: instructions})
	if err != nil {
		return 0, err
	}
	defer program.Close()
	hook, err := link.Tracepoint("raw_syscalls", "sys_enter", program, nil)
	if err != nil {
		return 0, err
	}
	defer hook.Close()
	// x86 user_desc -> two hardware segment descriptor words.
	base, limit := descriptor[1], descriptor[2]
	wantA := (base&0xffff)<<16 | limit&0xffff
	wantB := base&0xff000000 | (base&0xff0000)>>16 | limit&0xf0000 | 0x00d0f300
	matches := []int32{}
	key := uint32(0)
	for offset := uint32(0); offset <= 8192-32; offset += 24 {
		if err := config.Update(&key, &offset, ebpf.UpdateAny); err != nil {
			return 0, err
		}
		var raw [40]byte
		if err := result.Update(&key, &raw, ebpf.UpdateAny); err != nil {
			return 0, err
		}
		unix.RawSyscall(20, marker, 0, 0)
		if err := result.Lookup(&key, &raw); err != nil {
			return 0, err
		}
		if binary.LittleEndian.Uint32(raw[:4]) != 0 || binary.LittleEndian.Uint32(raw[4:8]) != offset {
			continue
		}
		for index := 0; index <= 24; index += 4 {
			if binary.LittleEndian.Uint32(raw[8+index:]) == wantA && binary.LittleEndian.Uint32(raw[12+index:]) == wantB {
				candidate := int32(offset) + int32(index) - int32(descriptor[0]-6)*8
				found := false
				for _, previous := range matches {
					found = found || previous == candidate
				}
				if !found {
					matches = append(matches, candidate)
				}
			}
		}
	}
	if len(matches) != 1 || matches[0] < 0 {
		return 0, fmt.Errorf("TLS descriptor calibration candidates: %v", matches)
	}
	return matches[0], nil
}
