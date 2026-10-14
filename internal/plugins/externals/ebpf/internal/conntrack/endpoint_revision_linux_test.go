//go:build linux

package conntrack

import (
	"errors"
	"testing"
	"unsafe"

	"github.com/cilium/ebpf"
	"golang.org/x/sys/unix"
)

func TestNativeEndpointRevisionRawLookupMatchesSDK(t *testing.T) {
	mp, err := ebpf.NewMap(&ebpf.MapSpec{Type: ebpf.Hash, KeySize: uint32(unsafe.Sizeof(originTupleKey{})), ValueSize: uint32(unsafe.Sizeof(natRevision{})), MaxEntries: 4})
	if errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) {
		t.Skip("isolated BPF privilege required")
	}
	if err != nil {
		t.Fatal(err)
	}
	defer mp.Close()
	key := originTupleKey{NetNS: 7, SrcPort: 123, DstPort: 443}
	want := natRevision{Epoch: 10, Version: 20, Members: 1}
	if err := mp.Update(&key, &want, ebpf.UpdateAny); err != nil {
		t.Fatal(err)
	}
	scratch := endpointLookupScratch{key: key}
	if err := lookupEndpointRevision(mp, &scratch.key, &scratch.revision); err != nil || scratch.revision != want {
		t.Fatal("raw revision mismatch", scratch.revision, err)
	}
	scratch.key.SrcPort++
	if err := lookupEndpointRevision(mp, &scratch.key, &scratch.revision); !errors.Is(err, unix.ENOENT) {
		t.Fatal("missing revision mismatch", err)
	}
	if allocations := testing.AllocsPerRun(1000, func() { _ = lookupEndpointRevision(mp, &scratch.key, &scratch.revision) }); allocations != 0 {
		t.Fatal("native ordinary miss allocates", allocations)
	}
	wrong, err := ebpf.NewMap(&ebpf.MapSpec{Type: ebpf.Hash, KeySize: 4, ValueSize: 4, MaxEntries: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer wrong.Close()
	if err := lookupEndpointRevision(wrong, &scratch.key, &scratch.revision); !errors.Is(err, errEndpointRevisionLayout) {
		t.Fatal("wrong map layout reached unsafe syscall", err)
	}
}
