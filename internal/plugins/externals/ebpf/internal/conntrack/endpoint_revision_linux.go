//go:build linux

package conntrack

import (
	"errors"
	"runtime"
	"sync"
	"unsafe"

	"github.com/cilium/ebpf"
	"golang.org/x/sys/unix"
)

type endpointLookupScratch struct {
	key             originTupleKey
	revision, after natRevision
}

var endpointScratchPool = sync.Pool{New: func() any { return &endpointLookupScratch{} }}
var errEndpointRevisionLayout = errors.New("unexpected NAT revision map layout")

// The revision is fixed-width and queried for every flow, including missing
// non-NAT tuples. Raw lookup avoids reflective buffers and error wrapping on
// ordinary misses. Fake stores keep their typed Lookup interface for race tests.
func lookupEndpointRevision(store mapLookup, key *originTupleKey, value *natRevision) error {
	mp, native := store.(*ebpf.Map)
	if !native {
		return store.Lookup(key, value)
	}
	if (mp.Type() != ebpf.Hash && mp.Type() != ebpf.LRUHash) || mp.KeySize() != uint32(unsafe.Sizeof(*key)) || mp.ValueSize() != uint32(unsafe.Sizeof(*value)) {
		return errEndpointRevisionLayout
	}
	attr := struct {
		mapFD, pad        uint32
		key, value, flags uint64
	}{mapFD: uint32(mp.FD()), key: uint64(uintptr(unsafe.Pointer(key))), value: uint64(uintptr(unsafe.Pointer(value)))}
	_, _, errno := unix.Syscall(unix.SYS_BPF, unix.BPF_MAP_LOOKUP_ELEM, uintptr(unsafe.Pointer(&attr)), unsafe.Sizeof(attr))
	runtime.KeepAlive(mp)
	runtime.KeepAlive(key)
	runtime.KeepAlive(value)
	if errno != 0 {
		return errno
	}
	return nil
}
