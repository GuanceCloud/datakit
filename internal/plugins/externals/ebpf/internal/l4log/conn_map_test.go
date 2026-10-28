//go:build linux
// +build linux

package l4log

import (
	"sync"
	"testing"
)

func TestConnMapShrinksAfterDeletes(t *testing.T) {
	cm := newConnMap()

	for i := 0; i < 512; i++ {
		cm.insert(PMeta{SrcPort: uint16(i + 1)}, &PValue{})
	}

	for i := 0; i < 205; i++ {
		cm.delete(PMeta{SrcPort: uint16(i + 1)})
	}

	if got, want := len(cm.m), 307; got != want {
		t.Fatalf("unexpected map length: got %d want %d", got, want)
	}
	if cm.insertCount != len(cm.m) {
		t.Fatalf("expected insertCount to shrink with map, got insertCount=%d len=%d", cm.insertCount, len(cm.m))
	}
	if cm.deleteCount != 0 {
		t.Fatalf("expected deleteCount to reset after shrink, got %d", cm.deleteCount)
	}
}

func TestTCPLogTrimsChunksByDefaultLimit(t *testing.T) {
	t.Setenv(envNetlogMaxChunksPerConn, "")
	netlogMemoryConfigOnce = sync.Once{}

	var log TCPLog
	for i := 0; i < defaultNetlogMaxChunksPerConn+3; i++ {
		log.GetPktChunk(true, true)
	}

	if got, want := len(log.chunk), defaultNetlogMaxChunksPerConn; got != want {
		t.Fatalf("unexpected chunk count: got %d want %d", got, want)
	}
	if got := log.chunk[0].ChunkID; got != 4 {
		t.Fatalf("expected oldest retained chunk id to be 4, got %d", got)
	}
}

func BenchmarkConnMapInsertDelete(b *testing.B) {
	keys := make([]PMeta, 1024)
	for i := range keys {
		keys[i] = PMeta{
			SrcIP:   "10.0.0.1",
			DstIP:   "10.0.0.2",
			SrcPort: uint16(10000 + i),
			DstPort: 80,
		}
	}

	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		cm := newConnMap()
		for j := range keys {
			cm.insert(keys[j], &PValue{})
		}
		for j := 0; j < len(keys)/2; j++ {
			cm.delete(keys[j])
		}
	}
}

func BenchmarkConnMapSteadyStateChurn(b *testing.B) {
	const window = 2048

	keys := make([]PMeta, window)
	for i := range keys {
		keys[i] = PMeta{
			SrcIP:   "10.0.0.1",
			DstIP:   "10.0.0.2",
			SrcPort: uint16(10000 + i),
			DstPort: 80,
		}
	}

	cm := newConnMap()
	val := &PValue{}
	for i := range keys {
		cm.insert(keys[i], val)
	}

	nextPort := 10000 + window
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		slot := i % window
		cm.delete(keys[slot])
		keys[slot] = PMeta{
			SrcIP:   "10.0.0.1",
			DstIP:   "10.0.0.2",
			SrcPort: uint16(nextPort),
			DstPort: 80,
		}
		nextPort++
		cm.insert(keys[slot], val)
	}
}

func TestDirtyRingWrapGrowthAndTupleReuse(t *testing.T) {
	cm := newConnMap()
	first := PMeta{SrcPort: 1}
	cm.insert(first, &PValue{})
	cm.markDirty(first)
	cm.delete(first)
	cm.insert(first, &PValue{})
	cm.markDirty(first)
	if cm.dirtyCount != 1 {
		t.Fatal("tuple reuse duplicated pending dirty entries")
	}
	for i := 1; i < 16; i++ {
		cm.markDirty(PMeta{SrcPort: uint16(i + 1)})
	}
	for i := 0; i < 8; i++ {
		k, ok := cm.popDirty()
		if !ok || k.SrcPort != uint16(i+1) {
			t.Fatal("dirty FIFO order changed")
		}
	}
	// Wrap the queue, then grow while its live prefix crosses the backing end.
	for i := 16; i < 40; i++ {
		cm.markDirty(PMeta{SrcPort: uint16(i + 1)})
	}
	for i := 8; i < 40; i++ {
		k, ok := cm.popDirty()
		if !ok || k.SrcPort != uint16(i+1) {
			t.Fatalf("wrapped/grown queue: got %d want %d", k.SrcPort, i+1)
		}
	}
	if cm.dirtyCount != 0 || len(cm.dirtySet) != 0 {
		t.Fatal("consumed key references retained")
	}
	for _, k := range cm.dirty {
		if k != (PMeta{}) {
			t.Fatal("consumed backing retains addresses")
		}
	}
}

func TestDirtyRingShrinksWhileNewPacketsRemainPending(t *testing.T) {
	cm := newConnMap()
	for i := 0; i < 4096; i++ {
		cm.markDirty(PMeta{SrcPort: uint16(i)})
	}
	for i := 0; i < 4090; i++ {
		cm.popDirty()
	}
	cm.markDirty(PMeta{SrcPort: 5000})
	cm.trimDirty()
	if len(cm.dirty) > 1024 || cm.dirtyCount != 7 || len(cm.dirtySet) != 7 {
		t.Fatal("busy tail retained the old high-water backing or lost keys")
	}
	for i := 4090; i < 4096; i++ {
		k, _ := cm.popDirty()
		if k.SrcPort != uint16(i) {
			t.Fatal("shrinking changed the next pass order")
		}
	}
	k, _ := cm.popDirty()
	if k.SrcPort != 5000 {
		t.Fatal("new packet marker lost during shrink")
	}
}
