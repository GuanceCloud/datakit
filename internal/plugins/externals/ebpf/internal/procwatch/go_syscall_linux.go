//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package procwatch

import (
	"fmt"
	"io"
	"runtime"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/asm"
	"github.com/cilium/ebpf/link"
)

// Only verified non-cgo register-ABI programs use the saved user g register.
// C code can repurpose callee-saved registers; i386 and old kernels retain the
// runtime.execute probe. Helper verification is the actual capability check.
func (w *ProbeWatcher) ensureGoSyscallTracking() bool {
	if w.goSyscallTried {
		return w.goSyscall != nil
	}
	w.goSyscallTried = true
	var offset int16
	var instructions asm.Instructions
	switch runtime.GOARCH {
	case "amd64":
		offset = 8
	case "arm64":
		offset = 224
	case "386":
		offset = 0
	default:
		return false
	}
	inject, err := w.Runtime.LookupMap(mapProcInject)
	if err != nil {
		return false
	}
	epochs, err := w.Runtime.LookupMap(mapExecEpoch)
	if err != nil {
		return false
	}
	tids, err := w.Runtime.LookupMap(mapTidToGoID)
	if err != nil {
		return false
	}
	if runtime.GOARCH == "386" {
		taskTLS, err := inferI386TaskTLS()
		if err != nil {
			log.Debugf("Go task TLS tracking unavailable: %v", err)
			return false
		}
		instructions = goI386SyscallInstructions(inject.FD(), tids.FD(), epochs.FD(), taskTLS)
		w.goSyscallMode = 3
	} else if runtime.GOARCH == "amd64" {
		taskFS, fsErr := inferAMD64TaskFSBase()
		if fsErr == nil {
			instructions = goAMD64TLSSyscallInstructions(inject.FD(), tids.FD(), epochs.FD(), taskFS)
			w.goSyscallMode = 4
		} else {
			log.Debugf("Go FS tracking unavailable: %v", fsErr)
			instructions = goSyscallInstructions(inject.FD(), tids.FD(), epochs.FD(), offset)
			w.goSyscallMode = 2
		}
	} else {
		instructions = goSyscallInstructions(inject.FD(), tids.FD(), epochs.FD(), offset)
		w.goSyscallMode = 2
	}
	prog, err := ebpf.NewProgram(&ebpf.ProgramSpec{Name: "dk_go_syscall", Type: ebpf.TracePoint, License: "GPL", Instructions: instructions})
	if err != nil {
		log.Debugf("Go syscall tracking unavailable: %v", err)
		return false
	}
	hook, err := attachGoSyscallHooks(runtime.GOARCH, func(group, name string) (io.Closer, error) {
		return link.Tracepoint(group, name, prog, nil)
	})
	if err != nil {
		if closeErr := prog.Close(); closeErr != nil {
			log.Debug(closeErr)
		}
		log.Debugf("Go syscall tracepoint unavailable: %v", err)
		return false
	}
	w.goSyscall, w.goSyscallProgram = hook, prog
	log.Debugf("Go syscall tracking attached: hooks=%d raw_fallback=%t", len(hook.links), hook.raw)
	return true
}

func goSyscallInstructions(injectFD, tidFD, epochFD int, gRegisterOffset int16) asm.Instructions {
	// The raw fallback filters IDs before looking up process metadata. Named
	// hooks keep the same predicate as an additional syscall-ABI guard.
	calls := goTrackedSyscalls(runtime.GOARCH)
	instructions := asm.Instructions{asm.LoadMem(asm.R0, asm.R1, 8, asm.DWord)}
	for _, call := range calls {
		instructions = append(instructions, asm.JEq.Imm(asm.R0, call.id, "track"))
	}
	instructions = append(instructions, asm.Mov.Imm(asm.R0, 0), asm.Return())
	return append(instructions, asm.Instructions{
		asm.FnGetCurrentPidTgid.Call().WithSymbol("track"),
		asm.StoreMem(asm.R10, -8, asm.R0, asm.DWord),
		asm.RSh.Imm(asm.R0, 32), asm.StoreMem(asm.R10, -12, asm.R0, asm.Word),
		asm.LoadMapPtr(asm.R1, injectFD), asm.Mov.Reg(asm.R2, asm.R10), asm.Add.Imm(asm.R2, -12), asm.FnMapLookupElem.Call(),
		asm.JEq.Imm(asm.R0, 0, "done"),
		asm.LoadMem(asm.R1, asm.R0, 8, asm.DWord), asm.JNE.Imm(asm.R1, 2, "done"),
		asm.LoadMem(asm.R9, asm.R0, 0, asm.DWord),
		asm.LoadMem(asm.R8, asm.R0, 16, asm.DWord),
		asm.LoadMapPtr(asm.R1, epochFD), asm.Mov.Reg(asm.R2, asm.R10), asm.Add.Imm(asm.R2, -12), asm.FnMapLookupElem.Call(),
		asm.JEq.Imm(asm.R0, 0, "failed"), asm.LoadMem(asm.R0, asm.R0, 0, asm.DWord), asm.JNE.Reg(asm.R0, asm.R8, "failed"),
		asm.FnGetCurrentTaskBtf.Call(), asm.Mov.Reg(asm.R1, asm.R0), asm.FnTaskPtRegs.Call(), asm.JEq.Imm(asm.R0, 0, "failed"),
		asm.Mov.Reg(asm.R3, asm.R0), asm.Add.Imm(asm.R3, int32(gRegisterOffset)),
		asm.Mov.Reg(asm.R1, asm.R10), asm.Add.Imm(asm.R1, -24), asm.Mov.Imm(asm.R2, 8), asm.FnProbeReadKernel.Call(), asm.JNE.Imm(asm.R0, 0, "failed"),
		asm.LoadMem(asm.R3, asm.R10, -24, asm.DWord), asm.JEq.Imm(asm.R3, 0, "failed"), asm.Add.Reg(asm.R3, asm.R9),
		asm.Mov.Reg(asm.R1, asm.R10), asm.Add.Imm(asm.R1, -24), asm.Mov.Imm(asm.R2, 8), asm.FnProbeReadUser.Call(), asm.JNE.Imm(asm.R0, 0, "failed"),
		asm.LoadMem(asm.R7, asm.R10, -24, asm.DWord), asm.JEq.Imm(asm.R7, 0, "failed"),
		asm.LoadMapPtr(asm.R1, tidFD), asm.Mov.Reg(asm.R2, asm.R10), asm.Add.Imm(asm.R2, -8), asm.FnMapLookupElem.Call(), asm.JEq.Imm(asm.R0, 0, "new"),
		asm.StoreMem(asm.R0, 0, asm.R7, asm.DWord), asm.Ja.Label("done"),
		asm.LoadMapPtr(asm.R1, tidFD).WithSymbol("new"), asm.Mov.Reg(asm.R2, asm.R10), asm.Add.Imm(asm.R2, -8), asm.Mov.Reg(asm.R3, asm.R10), asm.Add.Imm(asm.R3, -24), asm.Mov.Imm(asm.R4, 0), asm.FnMapUpdateElem.Call(), asm.Ja.Label("done"),
		// A read failure must erase the previous goroutine instead of attributing
		// this operation to stale thread state.
		asm.LoadMapPtr(asm.R1, tidFD).WithSymbol("failed"), asm.Mov.Reg(asm.R2, asm.R10), asm.Add.Imm(asm.R2, -8), asm.FnMapDeleteElem.Call(),
		asm.Mov.Imm(asm.R0, 0).WithSymbol("done"), asm.Return(),
	}...)
}

func (w *ProbeWatcher) closeGoSyscallTracking() error {
	var err error
	if w.goSyscall != nil {
		err = w.goSyscall.Close()
		w.goSyscall = nil
	}
	if w.goSyscallProgram != nil {
		if e := w.goSyscallProgram.Close(); e != nil && err == nil {
			err = e
		}
		w.goSyscallProgram = nil
	}
	if err != nil {
		return fmt.Errorf("close Go syscall tracking: %w", err)
	}
	return nil
}

func goI386SyscallInstructions(injectFD, tidFD, epochFD int, taskTLS int32) asm.Instructions {
	// i386 tracepoint longs are 32-bit. Native and socketcall I/O are supported.
	calls := goTrackedSyscalls("386")
	instructions := asm.Instructions{asm.LoadMem(asm.R0, asm.R1, 8, asm.Word)}
	for _, call := range calls {
		instructions = append(instructions, asm.JEq.Imm(asm.R0, call.id, "track"))
	}
	instructions = append(instructions, asm.Mov.Imm(asm.R0, 0), asm.Return())
	return append(instructions, asm.Instructions{
		asm.FnGetCurrentPidTgid.Call().WithSymbol("track"), asm.StoreMem(asm.R10, -8, asm.R0, asm.DWord), asm.RSh.Imm(asm.R0, 32), asm.StoreMem(asm.R10, -12, asm.R0, asm.Word),
		asm.LoadMapPtr(asm.R1, injectFD), asm.Mov.Reg(asm.R2, asm.R10), asm.Add.Imm(asm.R2, -12), asm.FnMapLookupElem.Call(), asm.JEq.Imm(asm.R0, 0, "done"),
		asm.LoadMem(asm.R1, asm.R0, 8, asm.DWord), asm.JNE.Imm(asm.R1, 3, "done"), asm.LoadMem(asm.R9, asm.R0, 0, asm.DWord),
		asm.LoadMem(asm.R6, asm.R0, 24, asm.DWord), asm.LoadMem(asm.R7, asm.R0, 32, asm.DWord),
		asm.LoadMem(asm.R8, asm.R0, 16, asm.DWord),
		asm.LoadMapPtr(asm.R1, epochFD), asm.Mov.Reg(asm.R2, asm.R10), asm.Add.Imm(asm.R2, -12), asm.FnMapLookupElem.Call(),
		asm.JEq.Imm(asm.R0, 0, "failed"), asm.LoadMem(asm.R0, asm.R0, 0, asm.DWord), asm.JNE.Reg(asm.R0, asm.R8, "failed"),
		asm.FnGetCurrentTask.Call(), asm.Mov.Reg(asm.R3, asm.R0), asm.Add.Imm(asm.R3, taskTLS),
		asm.Mov.Reg(asm.R1, asm.R10), asm.Add.Imm(asm.R1, -24), asm.Mov.Imm(asm.R2, 8), asm.FnProbeRead.Call(), asm.JNE.Imm(asm.R0, 0, "failed"),
		// Decode the first GDT TLS descriptor. Pure Go Linux uses slot 6; setldt
		// makes GS:0 point to itself, and the current g lives at base-4.
		asm.LoadMem(asm.R3, asm.R10, -24, asm.Word), asm.RSh.Imm(asm.R3, 16),
		asm.LoadMem(asm.R4, asm.R10, -20, asm.Word), asm.Mov.Reg(asm.R5, asm.R4), asm.And.Imm(asm.R4, 255), asm.LSh.Imm(asm.R4, 16), asm.Or.Reg(asm.R3, asm.R4),
		asm.And.Imm32(asm.R5, -16777216), asm.Or.Reg(asm.R3, asm.R5), asm.JEq.Imm(asm.R3, 0, "failed"), asm.Mov.Reg(asm.R8, asm.R3),
		asm.Mov.Reg(asm.R1, asm.R10), asm.Add.Imm(asm.R1, -24), asm.Mov.Imm(asm.R2, 4), asm.FnProbeRead.Call(), asm.JNE.Imm(asm.R0, 0, "failed"),
		asm.LoadMem(asm.R3, asm.R10, -24, asm.Word), asm.JNE.Reg(asm.R3, asm.R8, "failed"), asm.Add.Imm(asm.R3, -4),
		asm.Mov.Reg(asm.R1, asm.R10), asm.Add.Imm(asm.R1, -24), asm.Mov.Imm(asm.R2, 4), asm.FnProbeRead.Call(), asm.JNE.Imm(asm.R0, 0, "failed"),
		asm.LoadMem(asm.R3, asm.R10, -24, asm.Word), asm.JEq.Imm(asm.R3, 0, "failed"),
		asm.JEq.Imm(asm.R7, 0, "read_id"), asm.Add.Reg(asm.R3, asm.R6),
		asm.Mov.Reg(asm.R1, asm.R10), asm.Add.Imm(asm.R1, -24), asm.Mov.Imm(asm.R2, 4), asm.FnProbeRead.Call(), asm.JNE.Imm(asm.R0, 0, "failed"),
		asm.LoadMem(asm.R3, asm.R10, -24, asm.Word), asm.JEq.Imm(asm.R3, 0, "failed"), asm.Add.Reg(asm.R3, asm.R7),
		asm.Mov.Reg(asm.R1, asm.R10), asm.Add.Imm(asm.R1, -24), asm.Mov.Imm(asm.R2, 4), asm.FnProbeRead.Call(), asm.JNE.Imm(asm.R0, 0, "failed"),
		asm.LoadMem(asm.R3, asm.R10, -24, asm.Word), asm.JEq.Imm(asm.R3, 0, "failed"),
		asm.Add.Reg(asm.R3, asm.R9).WithSymbol("read_id"),
		asm.Mov.Reg(asm.R1, asm.R10), asm.Add.Imm(asm.R1, -24), asm.Mov.Imm(asm.R2, 8), asm.FnProbeRead.Call(), asm.JNE.Imm(asm.R0, 0, "failed"),
		asm.LoadMem(asm.R7, asm.R10, -24, asm.DWord), asm.JEq.Imm(asm.R7, 0, "failed"),
		asm.LoadMapPtr(asm.R1, tidFD), asm.Mov.Reg(asm.R2, asm.R10), asm.Add.Imm(asm.R2, -8), asm.FnMapLookupElem.Call(), asm.JEq.Imm(asm.R0, 0, "new"), asm.StoreMem(asm.R0, 0, asm.R7, asm.DWord), asm.Ja.Label("done"),
		asm.LoadMapPtr(asm.R1, tidFD).WithSymbol("new"), asm.Mov.Reg(asm.R2, asm.R10), asm.Add.Imm(asm.R2, -8), asm.Mov.Reg(asm.R3, asm.R10), asm.Add.Imm(asm.R3, -24), asm.Mov.Imm(asm.R4, 0), asm.FnMapUpdateElem.Call(), asm.Ja.Label("done"),
		asm.LoadMapPtr(asm.R1, tidFD).WithSymbol("failed"), asm.Mov.Reg(asm.R2, asm.R10), asm.Add.Imm(asm.R2, -8), asm.FnMapDeleteElem.Call(),
		asm.Mov.Imm(asm.R0, 0).WithSymbol("done"), asm.Return(),
	}...)
}

// Current TLS g may be g0 while C runs. The validated per-build m.curg offset
// recovers the calling user goroutine without a runtime.execute trap.
func goAMD64TLSSyscallInstructions(injectFD, tidFD, epochFD int, taskFS int32) asm.Instructions {
	calls := goTrackedSyscalls("amd64")
	instructions := asm.Instructions{asm.LoadMem(asm.R0, asm.R1, 8, asm.DWord)}
	for _, call := range calls {
		instructions = append(instructions, asm.JEq.Imm(asm.R0, call.id, "track"))
	}
	instructions = append(instructions, asm.Mov.Imm(asm.R0, 0), asm.Return())
	return append(instructions, asm.Instructions{
		asm.FnGetCurrentPidTgid.Call().WithSymbol("track"), asm.StoreMem(asm.R10, -8, asm.R0, asm.DWord), asm.RSh.Imm(asm.R0, 32), asm.StoreMem(asm.R10, -12, asm.R0, asm.Word),
		asm.LoadMapPtr(asm.R1, injectFD), asm.Mov.Reg(asm.R2, asm.R10), asm.Add.Imm(asm.R2, -12), asm.FnMapLookupElem.Call(), asm.JEq.Imm(asm.R0, 0, "done"),
		asm.LoadMem(asm.R1, asm.R0, 8, asm.DWord), asm.JNE.Imm(asm.R1, 4, "done"),
		asm.LoadMem(asm.R9, asm.R0, 0, asm.DWord), asm.LoadMem(asm.R8, asm.R0, 16, asm.DWord), asm.LoadMem(asm.R6, asm.R0, 24, asm.DWord), asm.LoadMem(asm.R7, asm.R0, 32, asm.DWord),
		asm.LoadMapPtr(asm.R1, epochFD), asm.Mov.Reg(asm.R2, asm.R10), asm.Add.Imm(asm.R2, -12), asm.FnMapLookupElem.Call(), asm.JEq.Imm(asm.R0, 0, "failed"), asm.LoadMem(asm.R0, asm.R0, 0, asm.DWord), asm.JNE.Reg(asm.R0, asm.R8, "failed"),
		asm.FnGetCurrentTask.Call(), asm.Mov.Reg(asm.R3, asm.R0), asm.Add.Imm(asm.R3, taskFS),
		asm.Mov.Reg(asm.R1, asm.R10), asm.Add.Imm(asm.R1, -24), asm.Mov.Imm(asm.R2, 8), asm.FnProbeRead.Call(), asm.JNE.Imm(asm.R0, 0, "failed"),
		asm.LoadMem(asm.R3, asm.R10, -24, asm.DWord), asm.JEq.Imm(asm.R3, 0, "failed"), asm.Add.Imm(asm.R3, -8),
		asm.Mov.Reg(asm.R1, asm.R10), asm.Add.Imm(asm.R1, -24), asm.Mov.Imm(asm.R2, 8), asm.FnProbeRead.Call(), asm.JNE.Imm(asm.R0, 0, "failed"),
		asm.LoadMem(asm.R3, asm.R10, -24, asm.DWord), asm.JEq.Imm(asm.R3, 0, "failed"), asm.JEq.Imm(asm.R7, 0, "read_id"), asm.Add.Reg(asm.R3, asm.R6),
		asm.Mov.Reg(asm.R1, asm.R10), asm.Add.Imm(asm.R1, -24), asm.Mov.Imm(asm.R2, 8), asm.FnProbeRead.Call(), asm.JNE.Imm(asm.R0, 0, "failed"),
		asm.LoadMem(asm.R3, asm.R10, -24, asm.DWord), asm.JEq.Imm(asm.R3, 0, "failed"), asm.Add.Reg(asm.R3, asm.R7),
		asm.Mov.Reg(asm.R1, asm.R10), asm.Add.Imm(asm.R1, -24), asm.Mov.Imm(asm.R2, 8), asm.FnProbeRead.Call(), asm.JNE.Imm(asm.R0, 0, "failed"),
		asm.LoadMem(asm.R3, asm.R10, -24, asm.DWord), asm.JEq.Imm(asm.R3, 0, "failed"), asm.Add.Reg(asm.R3, asm.R9).WithSymbol("read_id"),
		asm.Mov.Reg(asm.R1, asm.R10), asm.Add.Imm(asm.R1, -24), asm.Mov.Imm(asm.R2, 8), asm.FnProbeRead.Call(), asm.JNE.Imm(asm.R0, 0, "failed"), asm.LoadMem(asm.R7, asm.R10, -24, asm.DWord), asm.JEq.Imm(asm.R7, 0, "failed"),
		asm.LoadMapPtr(asm.R1, tidFD), asm.Mov.Reg(asm.R2, asm.R10), asm.Add.Imm(asm.R2, -8), asm.FnMapLookupElem.Call(), asm.JEq.Imm(asm.R0, 0, "new"), asm.StoreMem(asm.R0, 0, asm.R7, asm.DWord), asm.Ja.Label("done"),
		asm.LoadMapPtr(asm.R1, tidFD).WithSymbol("new"), asm.Mov.Reg(asm.R2, asm.R10), asm.Add.Imm(asm.R2, -8), asm.Mov.Reg(asm.R3, asm.R10), asm.Add.Imm(asm.R3, -24), asm.Mov.Imm(asm.R4, 0), asm.FnMapUpdateElem.Call(), asm.Ja.Label("done"),
		asm.LoadMapPtr(asm.R1, tidFD).WithSymbol("failed"), asm.Mov.Reg(asm.R2, asm.R10), asm.Add.Imm(asm.R2, -8), asm.FnMapDeleteElem.Call(),
		asm.Mov.Imm(asm.R0, 0).WithSymbol("done"), asm.Return(),
	}...)
}

// Called only by the attach worker, which also owns ensureGoSyscallTracking.
// Stop joins that worker before closing these handles. Keep the existing binary
// grace window so restart bursts do not repeatedly register a global tracepoint.
func (w *ProbeWatcher) closeIdleGoSyscallTracking() {
	if w.goSyscall == nil || w.binaries == nil {
		return
	}
	w.Lock()
	idle := len(w.bindings) == 0 && len(w.pendingAttach) == 0
	w.Unlock()
	if !idle {
		return
	}
	w.binaries.mu.RLock()
	idle = len(w.binaries.records) == 0
	w.binaries.mu.RUnlock()
	if !idle {
		return
	}
	if err := w.closeGoSyscallTracking(); err != nil {
		log.Warn(err)
	}
	// The next actual target must be able to install tracking again.
	w.goSyscallTried = false
}
