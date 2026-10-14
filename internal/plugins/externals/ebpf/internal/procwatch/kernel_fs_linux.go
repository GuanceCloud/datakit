//go:build linux

package procwatch

import (
	"encoding/binary"
	"fmt"
	"runtime"
	"unsafe"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/asm"
	"github.com/cilium/ebpf/link"
	"golang.org/x/sys/unix"
)

// Read-only calibration: two live locked threads retain distinct original FS
// bases. A task field is accepted only when both observed values match it.
// FS is never changed, and no target or kernel memory is written.
func inferAMD64TaskFSBase() (int32, error) {
	if runtime.GOARCH != "amd64" {
		return 0, fmt.Errorf("not amd64")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	readBase := func() (uint64, error) {
		var base uint64
		_, _, errno := unix.RawSyscall(158, 0x1003, uintptr(unsafe.Pointer(&base)), 0)
		runtime.KeepAlive(&base)
		if errno != 0 {
			return 0, errno
		}
		if base == 0 {
			return 0, fmt.Errorf("empty FS base")
		}
		return base, nil
	}
	firstBase, err := readBase()
	if err != nil {
		return 0, err
	}
	firstTID := uint32(unix.Gettid())
	type threadInfo struct {
		base uint64
		tid  uint32
		err  error
	}
	secondInfo := make(chan threadInfo, 1)
	requests := make(chan struct{})
	ack := make(chan struct{})
	done := make(chan struct{})
	const marker = 0x6bd21073
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(done)
		base, err := readBase()
		secondInfo <- threadInfo{base, uint32(unix.Gettid()), err}
		for range requests {
			unix.RawSyscall(39, marker, uintptr(base), 0)
			ack <- struct{}{}
		}
	}()
	defer func() { close(requests); <-done }()
	second := <-secondInfo
	if second.err != nil {
		return 0, second.err
	}
	if second.base == firstBase || second.tid == firstTID {
		return 0, fmt.Errorf("FS calibration threads are not distinct")
	}
	config, err := ebpf.NewMap(&ebpf.MapSpec{Name: "dk_fs_config", Type: ebpf.Array, KeySize: 4, ValueSize: 16, MaxEntries: 1})
	if err != nil {
		return 0, err
	}
	defer config.Close()
	result, err := ebpf.NewMap(&ebpf.MapSpec{Name: "dk_fs_scan", Type: ebpf.Array, KeySize: 4, ValueSize: 72, MaxEntries: 1})
	if err != nil {
		return 0, err
	}
	defer result.Close()
	instructions := asm.Instructions{
		asm.LoadMem(asm.R0, asm.R1, 8, asm.DWord), asm.JNE.Imm(asm.R0, 39, "done"),
		asm.LoadMem(asm.R0, asm.R1, 16, asm.DWord), asm.JNE.Imm(asm.R0, marker, "done"),
		asm.LoadMem(asm.R0, asm.R1, 24, asm.DWord), asm.StoreMem(asm.R10, -16, asm.R0, asm.DWord),
		asm.StoreImm(asm.R10, -4, 0, asm.Word), asm.LoadMapPtr(asm.R1, config.FD()), asm.Mov.Reg(asm.R2, asm.R10), asm.Add.Imm(asm.R2, -4), asm.FnMapLookupElem.Call(), asm.JEq.Imm(asm.R0, 0, "done"),
		asm.LoadMem(asm.R6, asm.R0, 0, asm.DWord), asm.LoadMem(asm.R8, asm.R0, 8, asm.Word), asm.JGT.Imm(asm.R8, 16384-64, "done"),
		asm.LoadMem(asm.R0, asm.R10, -16, asm.DWord), asm.JNE.Reg(asm.R0, asm.R6, "done"),
		asm.LoadMapPtr(asm.R1, result.FD()), asm.Mov.Reg(asm.R2, asm.R10), asm.Add.Imm(asm.R2, -4), asm.FnMapLookupElem.Call(), asm.JEq.Imm(asm.R0, 0, "done"), asm.Mov.Reg(asm.R7, asm.R0),
		asm.StoreMem(asm.R7, 4, asm.R8, asm.Word), asm.FnGetCurrentTask.Call(), asm.Mov.Reg(asm.R3, asm.R0), asm.Add.Reg(asm.R3, asm.R8),
		asm.Mov.Reg(asm.R1, asm.R7), asm.Add.Imm(asm.R1, 8), asm.Mov.Imm(asm.R2, 64), asm.FnProbeRead.Call(), asm.StoreMem(asm.R7, 0, asm.R0, asm.Word),
		asm.Mov.Imm(asm.R0, 0).WithSymbol("done"), asm.Return(),
	}
	program, err := ebpf.NewProgram(&ebpf.ProgramSpec{Name: "dk_fs_calibrate", Type: ebpf.TracePoint, License: "GPL", Instructions: instructions})
	if err != nil {
		return 0, err
	}
	defer program.Close()
	hook, err := link.Tracepoint("raw_syscalls", "sys_enter", program, nil)
	if err != nil {
		return 0, err
	}
	defer hook.Close()
	key := uint32(0)
	secondInfoBase := second.base
	scan := func(_ uint32, offset uint32, second bool) ([72]byte, error) {
		var raw [72]byte
		base := firstBase
		if second {
			base = secondInfoBase
		}
		cfg := struct {
			base        uint64
			offset, pad uint32
		}{base: base, offset: offset}
		if err := config.Update(&key, &cfg, ebpf.UpdateAny); err != nil {
			return raw, err
		}
		if err := result.Update(&key, &raw, ebpf.UpdateAny); err != nil {
			return raw, err
		}
		if second {
			requests <- struct{}{}
			<-ack
		} else {
			unix.RawSyscall(39, marker, uintptr(firstBase), 0)
		}
		if err := result.Lookup(&key, &raw); err != nil {
			return raw, err
		}
		if binary.LittleEndian.Uint32(raw[:4]) != 0 || binary.LittleEndian.Uint32(raw[4:8]) != offset {
			return raw, fmt.Errorf("FS task read failed at %d", offset)
		}
		return raw, nil
	}
	candidates := map[int32]struct{}{}
	for offset := uint32(0); offset <= 16384-64; offset += 56 {
		raw, err := scan(firstTID, offset, false)
		if err != nil {
			continue
		}
		for i := 0; i <= 56; i += 8 {
			if binary.LittleEndian.Uint64(raw[8+i:]) == firstBase {
				candidates[int32(offset)+int32(i)] = struct{}{}
			}
		}
	}
	matches := []int32{}
	for offset := range candidates {
		if offset > 16384-64 {
			continue
		}
		raw, err := scan(second.tid, uint32(offset), true)
		if err == nil && binary.LittleEndian.Uint64(raw[8:16]) == second.base {
			matches = append(matches, offset)
		}
	}
	if len(matches) != 1 {
		return 0, fmt.Errorf("FS calibration candidates=%v validated=%v", candidates, matches)
	}
	return matches[0], nil
}
