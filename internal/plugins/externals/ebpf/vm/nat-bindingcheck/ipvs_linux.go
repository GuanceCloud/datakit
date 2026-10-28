// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"runtime"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/link"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
	"golang.org/x/sys/unix"
)

func runIPVSLayoutCheck(spec *ebpf.CollectionSpec) {
	for name := range spec.Programs {
		if name != "kprobe__ipvs_layout_check" {
			delete(spec.Programs, name)
		}
	}
	for name, m := range spec.Maps {
		if m.Type == ebpf.Hash {
			m.MaxEntries = 16
		}
		if name == "bpfmap_ipvs_skb_layout" {
			m.MaxEntries = 1
		}
	}
	c, err := ebpf.NewCollection(spec)
	check(err)
	defer c.Close()
	var symbol string
	for _, name := range []string{"__x64_sys_getpid", "__ia32_sys_getpid", "sys_getpid", "SyS_getpid"} {
		ok, err := bpfutil.HasKernelSymbol(name)
		check(err)
		if ok {
			symbol = name
			break
		}
	}
	require(symbol != "", "getpid probe target missing")
	probe, err := link.Kprobe(symbol, c.Programs["kprobe__ipvs_layout_check"], nil)
	check(err)
	defer func() { check(probe.Close()) }()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var previous, one unix.CPUSet
	check(unix.SchedGetaffinity(0, &previous))
	one.Set(0)
	check(unix.SchedSetaffinity(0, &one))
	defer func() { check(unix.SchedSetaffinity(0, &previous)) }()
	layout := c.Maps["bpfmap_ipvs_skb_layout"]
	pid := uint32(os.Getpid())
	invoke := func(owner uint64, offset, duplicate uint32) {
		command := make([]byte, 24)
		binary.LittleEndian.PutUint64(command, owner)
		binary.LittleEndian.PutUint32(command[8:], offset)
		binary.LittleEndian.PutUint32(command[12:], duplicate)
		binary.LittleEndian.PutUint32(command[16:], pid)
		check(c.Maps["ipvs_fixture_command"].Update(uint32(0), command, ebpf.UpdateAny))
		require(uint32(unix.Getpid()) == pid, "unexpected syscall PID")
	}
	reset := func() {
		err := layout.Delete(uint32(0))
		require(err == nil || errors.Is(err, ebpf.ErrKeyNotExist), "layout reset failed")
		invoke(0, 0, 0)
	}
	empty := func() {
		var value struct{ Offset, Invalid uint32 }
		require(errors.Is(layout.Lookup(uint32(0), &value), ebpf.ErrKeyNotExist), "unconfirmed pointer layout published")
	}
	valid := func(offset uint32, invalid bool) {
		var value struct{ Offset, Invalid uint32 }
		check(layout.Lookup(uint32(0), &value))
		require(value.Offset == offset && (value.Invalid != 0) == invalid, "pointer proof mismatch")
	}
	reset()
	invoke(0x1000, 64, 0)
	empty()
	invoke(0x1000, 64, 0)
	empty()
	invoke(0x2000, 64, 0)
	valid(64, false)
	invoke(0x3000, 80, 0)
	valid(64, true)
	invoke(0x4000, 64, 0)
	valid(64, true)
	reset()
	invoke(0x1000, 64, 1)
	invoke(0x2000, 64, 1)
	empty()
	reset()
	invoke(0x1000, 64, 0)
	invoke(0x2000, 80, 0)
	empty()
	check(json.NewEncoder(os.Stdout).Encode(map[string]interface{}{"ipvs_layout_checks": 7, "single_owner_rejected": true, "repeated_owner_rejected": true, "two_distinct_owners_confirmed": true, "duplicate_slots_rejected": true, "different_offsets_rejected": true, "conflict_latched": true, "helper": "production ipvs_learn_nfct"}))
}
