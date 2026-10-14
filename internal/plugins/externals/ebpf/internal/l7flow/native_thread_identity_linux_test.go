//go:build linux

package l7flow

import (
	"os"
	"testing"
	"unsafe"

	"github.com/cilium/ebpf"
)

// Runs the production metadata helper through BPF_PROG_TEST_RUN, without
// attaching a probe or touching business sockets on the test host.
func TestNativeWideThreadIdentityTransport(t *testing.T) {
	path := os.Getenv("DK_EBPF_TEST_THREAD_OBJECT")
	if path == "" {
		t.Skip("set explicit native metadata test object")
	}
	spec, err := ebpf.LoadCollectionSpec(path)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := ebpf.NewCollection(spec)
	if err != nil {
		t.Fatal(err)
	}
	defer collection.Close()
	inject := collection.Maps["bmap_procinject"]
	gids := collection.Maps["bmap_tid2goid"]
	epochs := collection.Maps["bmap_exec_epoch"]
	program := collection.Programs["thread_identity"]
	pid := uint32(1234)
	key := uint64(pid)<<32 | 5678
	for _, goID := range []uint64{1, 0x7fffffff, 0xffffffff, 1<<40 | 7} {
		if err := inject.Update(&pid, [5]uint64{80, 0, 0, 0, 0}, ebpf.UpdateAny); err != nil {
			t.Fatal(err)
		}
		epoch := uint64(0)
		if err := epochs.Update(&pid, &epoch, ebpf.UpdateAny); err != nil {
			t.Fatal(err)
		}
		if err := gids.Update(&key, &goID, ebpf.UpdateAny); err != nil {
			t.Fatal(err)
		}
		result, raw, err := program.Test(make([]byte, 512))
		if err != nil {
			t.Fatal(err)
		}
		if result != 512 || len(raw) < int(unsafe.Sizeof(cNetdataMeta{})) {
			t.Fatal("metadata helper output", result, len(raw))
		}
		meta := *(*cNetdataMeta)(unsafe.Pointer(&raw[0]))
		if meta.tid != 5678 || meta.goid != goID {
			t.Fatal("transport truncated or mixed identifiers", meta.tid, meta.goid, goID)
		}
		epoch = 99
		if err := epochs.Update(&pid, &epoch, ebpf.UpdateAny); err != nil {
			t.Fatal(err)
		}
		_, stale, err := program.Test(make([]byte, 512))
		if err != nil {
			t.Fatal(err)
		}
		staleMeta := *(*cNetdataMeta)(unsafe.Pointer(&stale[0]))
		if staleMeta.goid != 0 {
			t.Fatal("stale exec epoch inherited GoID", staleMeta.goid)
		}
		if err := inject.Delete(&pid); err != nil {
			t.Fatal(err)
		}
		_, raw, err = program.Test(make([]byte, 512))
		if err != nil {
			t.Fatal(err)
		}
		meta = *(*cNetdataMeta)(unsafe.Pointer(&raw[0]))
		if meta.tid != 5678 || meta.goid != 0 {
			t.Fatal("unbound PID inherited stale GoID", meta.tid, meta.goid)
		}
	}
	t.Log("full GoID transport and absent PID binding verified in native kernel")
}
