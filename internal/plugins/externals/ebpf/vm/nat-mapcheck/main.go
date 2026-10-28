// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

// This executable runs solely inside the disposable validation VM.
package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"

	"github.com/cilium/ebpf"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
	"golang.org/x/sys/unix"
)

type tuple struct {
	Src, Dst      [4]uint32
	Sport, Dport  uint16
	NetNS         uint32
	Family        uint16
	Protocol, Pad uint8
}
type revision struct{ Epoch, Writers, Version, Members uint64 }
type record struct {
	Writers, Version, Birth, Last uint64
	Origin                        tuple
	Pad                           uint32
	Target                        [4]uint32
	Port, Invalid                 uint16
	SourceNS                      uint32
	Ingress                       [16]byte
	Epoch                         uint64
	PacketSource                  [4]uint32
	PacketPort, Reserved          uint16
	Padding                       uint32
}
type index struct {
	Owner, Birth, Epoch, Version, Blocked uint64
	Target                                [4]uint32
	Port, Pad                             uint16
	NatNS                                 uint32
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stdout, "NAT_MAP_CHECK_FAILED:", err)
		os.Exit(1)
	}
}
func assert(ok bool, detail string) {
	if !ok {
		check(errors.New(detail))
	}
}
func run(program *bpfutil.CommandRunner, value interface{}) {
	var b bytes.Buffer
	check(binary.Write(&b, binary.LittleEndian, value))
	err := program.Run(b.Bytes())
	check(err)
}
func retire(program *bpfutil.CommandRunner, owner uint64, r record) {
	run(program, struct {
		Op, Pad            uint32
		Owner, Birth, Last uint64
	}{1, 0, owner, r.Birth, r.Last})
}
func main() {
	check(unix.Setrlimit(unix.RLIMIT_MEMLOCK, &unix.Rlimit{Cur: math.MaxUint64, Max: math.MaxUint64}))
	spec, err := ebpf.LoadCollectionSpec(os.Args[1] + "/conntrack_legacy.o")
	check(err)
	for name := range spec.Programs {
		if name != "socket__nat_maintenance" && name != "socket__nat_prune" {
			delete(spec.Programs, name)
		}
	}
	for _, name := range []string{"bpfmap_conntrack_owners", "bpfmap_conntrack_revisions", "bpfmap_conntrack_tuple"} {
		spec.Maps[name].MaxEntries = 1024
	}
	collection, err := ebpf.NewCollection(spec)
	check(err)
	defer collection.Close()
	owners, refs, indexes := collection.Maps["bpfmap_conntrack_owners"], collection.Maps["bpfmap_conntrack_revisions"], collection.Maps["bpfmap_conntrack_tuple"]
	maintenance, err := bpfutil.NewCommandRunner(collection.Programs["socket__nat_maintenance"])
	check(err)
	defer func() { check(maintenance.Close()) }()
	prune, err := bpfutil.NewCommandRunner(collection.Programs["socket__nat_prune"])
	check(err)
	defer func() { check(prune.Close()) }()
	key := tuple{Src: [4]uint32{0, 0, 0, 1}, Dst: [4]uint32{0, 0, 0, 2}, Sport: 40000, Dport: 80, NetNS: 77, Family: unix.AF_INET, Protocol: unix.IPPROTO_TCP}
	// CT pointers are aligned; the low bit belongs to their packet alias.
	for n := uint64(1); n <= 1000; n++ {
		ref := revision{Epoch: n, Version: 2, Members: 2}
		r1 := record{Birth: n + 10, Last: n + 20, Origin: key, SourceNS: 77, Epoch: n, Target: [4]uint32{0, 0, 0, 3}, Port: 8080}
		r2 := r1
		r2.Birth++
		check(refs.Update(&key, &ref, ebpf.UpdateAny))
		check(owners.Update(uint64(8), &r1, ebpf.UpdateAny))
		check(owners.Update(uint64(16), &r2, ebpf.UpdateAny))
		value := index{Owner: 8, Birth: r1.Birth, Blocked: 1}
		check(indexes.Update(&key, &value, ebpf.UpdateAny))
		stale := r2
		stale.Birth++
		retire(maintenance, 16, stale)
		var current revision
		check(refs.Lookup(&key, &current))
		assert(current == ref, "stale retirement mutated membership")
		retire(maintenance, 16, r2)
		check(refs.Lookup(&key, &current))
		assert(current.Members == 1 && current.Writers == 0 && current.Version == 4, fmt.Sprintf("conflict member retirement: %+v", current))
		var got index
		check(indexes.Lookup(&key, &got))
		assert(got.Blocked == 1, "retirement silently cleared ambiguity")
		retire(maintenance, 8, r1)
		assert(errors.Is(refs.Lookup(&key, &current), ebpf.ErrKeyNotExist), "last member revision leak")
		assert(errors.Is(indexes.Lookup(&key, &got), ebpf.ErrKeyNotExist), "last member index leak")
	}
	ref := revision{Epoch: 2000, Version: 4}
	value := index{Blocked: uint64(1) << 63}
	check(refs.Update(&key, &ref, ebpf.UpdateAny))
	check(indexes.Update(&key, &value, ebpf.UpdateAny))
	command := struct {
		Key            tuple
		Pad            uint32
		Epoch, Version uint64
	}{Key: key, Epoch: 2000, Version: 3}
	run(prune, command)
	var got revision
	check(refs.Lookup(&key, &got))
	assert(got == ref, "stale prune removed guard")
	command.Version = 4
	run(prune, command)
	assert(errors.Is(refs.Lookup(&key, &got), ebpf.ErrKeyNotExist), "empty gap not pruned")
	failed := 0
	for n := uint64(1); n <= 1100; n++ {
		k := key
		k.Sport = uint16(n)
		r := record{Birth: n + 10, Last: n + 20, Origin: k, SourceNS: 77, Epoch: n, Target: [4]uint32{0, 0, 0, 3}, Port: 8080}
		if err := owners.Update(n<<3, &r, ebpf.UpdateNoExist); err != nil {
			failed++
			continue
		}
		check(refs.Update(&k, &revision{Epoch: n, Version: 2, Members: 1}, ebpf.UpdateAny))
		check(indexes.Update(&k, &index{Owner: n << 3, Birth: r.Birth}, ebpf.UpdateAny))
	}
	assert(failed == 76, "unexpected map capacity failure count")
	for n := uint64(1); n <= 256; n++ {
		var r record
		check(owners.Lookup(n<<3, &r))
		retire(maintenance, n<<3, r)
	}
	for n := uint64(1025); n <= 1100; n++ {
		r := record{}
		check(owners.Update(n<<3, &r, ebpf.UpdateNoExist))
	}
	fmt.Fprintln(os.Stdout, "NAT_MAP_CHECK_OK conflict_cycles=1000 admission_failures=76 reclaimed=256 fresh_admissions=76")
}
