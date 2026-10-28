// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

// Run only inside a disposable VM with at least two CPUs.
package main

import (
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"runtime"

	"github.com/cilium/ebpf"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
	"golang.org/x/sys/unix"
)

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func require(ok bool, message string) {
	if !ok {
		check(fmt.Errorf("%s", message))
	}
}
func main() {
	object := flag.String("object", "", "test wrapper object built from the production helper")
	control := flag.Bool("control", false, "interpret the old non-atomic proof format")
	rounds := flag.Int("rounds", 4000, "conflicting concurrent initializations")
	flag.Parse()
	check(unix.Setrlimit(unix.RLIMIT_MEMLOCK, &unix.Rlimit{Cur: math.MaxUint64, Max: math.MaxUint64}))
	spec, err := ebpf.LoadCollectionSpec(*object)
	check(err)
	if spec.Programs["kprobe__ipvs_layout_check"] != nil {
		runIPVSLayoutCheck(spec)
		return
	}
	for name := range spec.Programs {
		if name != "socket__nat_binding_check" {
			delete(spec.Programs, name)
		}
	}
	for _, m := range spec.Maps {
		if m.Type != ebpf.Array {
			m.MaxEntries = 16
		}
	}
	collection, err := ebpf.NewCollection(spec)
	check(err)
	defer collection.Close()
	sockets, flows := collection.Maps["bpfmap_sockets"], collection.Maps["bpfmap_flows"]
	require(sockets.ValueSize() == 72 && flows.KeySize() == 72 && flows.ValueSize() == 248, fmt.Sprintf("unexpected production ABI: socket=%d key=%d flow=%d", sockets.ValueSize(), flows.KeySize(), flows.ValueSize()))
	put64, put32, put16 := binary.LittleEndian.PutUint64, binary.LittleEndian.PutUint32, binary.LittleEndian.PutUint16
	conn := make([]byte, 48)
	put32(conn[12:], 0x0100000a)
	put32(conn[28:], 0x0200000a)
	put16(conn[32:], 40000)
	put16(conn[34:], 80)
	put32(conn[40:], 77)
	socketKey := uint64(1234)
	id := make([]byte, 72)
	put64(id, 99)
	copy(id[8:], conn)
	put32(id[56:], 3) // unknown role must still work
	key := make([]byte, 72)
	put64(key, socketKey)
	put64(key[8:], 99)
	copy(key[24:], conn)
	check(sockets.Update(socketKey, id, ebpf.UpdateAny))
	command := make([]byte, 216)
	put64(command[32:], socketKey)
	put64(command[40:], 99)
	copy(command[96:], conn[:36])
	put32(command[132:], 77)
	put16(command[136:], unix.AF_INET)
	command[138] = unix.IPPROTO_TCP
	put32(command[156:], 0x0300000a)
	put16(command[160:], 8080)
	put32(command[164:], 77)
	other := append([]byte(nil), command...)
	put32(other[156:], 0x0400000a)
	reset := func() { check(flows.Update(key, make([]byte, 248), ebpf.UpdateAny)) }
	lookup := func() []byte { value := make([]byte, 248); check(flows.Lookup(key, &value)); return value }
	proven := func(value []byte) bool {
		flags := binary.LittleEndian.Uint32(value[56:])
		if *control {
			return flags&(1<<30) != 0 && flags&(1<<31) == 0
		}
		return flags&0xffff0000 == 1<<16 && flags&(1<<15) != 0
	}
	first, err := bpfutil.NewCommandRunner(collection.Programs["socket__nat_binding_check"])
	check(err)
	defer func() { check(first.Close()) }()
	second, err := bpfutil.NewCommandRunner(collection.Programs["socket__nat_binding_check"])
	check(err)
	defer func() { check(second.Close()) }()
	reset()
	check(first.Run(command))
	value := lookup()
	require(proven(value) && binary.LittleEndian.Uint32(value[72:]) == 0x0300000a && binary.LittleEndian.Uint16(value[76:]) == 8080, "single packet proof missing or wrong")
	check(second.Run(other))
	require(!proven(lookup()), "sequential conflict accepted")
	for _, at := range []int{40, 96, 128, 164} { // generation, address, port, namespace mismatches
		bad := append([]byte(nil), command...)
		bad[at] ^= 1
		reset()
		check(first.Run(bad))
		require(!proven(lookup()), "mismatched identity accepted")
	}
	type job struct {
		start   <-chan struct{}
		payload []byte
	}
	jobs := [2]chan job{make(chan job), make(chan job)}
	done := make(chan error, 2)
	for cpu, runner := range []*bpfutil.CommandRunner{first, second} {
		go func(cpu int, runner *bpfutil.CommandRunner) {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			var mask unix.CPUSet
			mask.Set(cpu)
			check(unix.SchedSetaffinity(0, &mask))
			for j := range jobs[cpu] {
				<-j.start
				done <- runner.Run(j.payload)
			}
		}(cpu, runner)
	}
	accepted := 0
	for i := 0; i < *rounds; i++ {
		reset()
		start := make(chan struct{})
		jobs[0] <- job{start, command}
		jobs[1] <- job{start, other}
		close(start)
		check(<-done)
		check(<-done)
		if proven(lookup()) {
			accepted++
		}
	}
	close(jobs[0])
	close(jobs[1])
	check(json.NewEncoder(os.Stdout).Encode(map[string]interface{}{"rounds": *rounds, "incorrectly_accepted_conflicts": accepted, "control": *control, "unknown_role_single_proof": true, "identity_mismatches_rejected": true}))
	require(accepted == 0, "concurrent conflicting proof accepted")
}
