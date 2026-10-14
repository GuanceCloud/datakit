//go:build linux
// +build linux

// Package comm stores connection information
package comm

import (
	"bytes"
	"encoding/json"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestDump(t *testing.T) {
	d := NetwrkData{
		Conn: ConnectionInfo{
			Saddr: [4]uint32{1},
		},
		Payload: []byte("assss\n"),
	}
	d.Payload = append(d.Payload, 11)

	s, _ := json.Marshal(d)
	t.Log(string(s))
	d2 := NetwrkData{}
	json.Unmarshal(s, &d2)
	assert.Equal(t, d, d2)
	assert.Equal(t, true, bytes.Equal(d.Payload, d2.Payload))
}

func TestNetwrkDataStringShortPayloadDoesNotPanic(t *testing.T) {
	d := NetwrkData{
		Payload: []byte("12345678901"),
	}

	assert.NotPanics(t, func() {
		_ = d.String()
	})
}

func TestThreadTraceInitializesRandInnerID(t *testing.T) {
	randInnerIDMu.Lock()
	previousRand := randInnerID
	randInnerID = nil
	randInnerIDMu.Unlock()
	t.Cleanup(func() {
		randInnerIDMu.Lock()
		randInnerID = previousRand
		randInnerIDMu.Unlock()
	})

	var trace ThreadTrace
	id := trace.Insert(DIn, 1, [2]uint64{2, 0}, 100)
	if id == 0 {
		t.Fatal("expected non-zero inner id")
	}
	if got := trace.GetInnerID(1, [2]uint64{2, 0}, 100); got != id {
		t.Fatalf("inner id = %d, want %d", got, id)
	}
}

func TestNextInnerIDConcurrent(t *testing.T) {
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = nextInnerID()
		}()
	}
	wg.Wait()
}

func TestThreadTraceDoesNotMergeKernelAndGoIdentities(t *testing.T) {
	var trace ThreadTrace
	kernel := [2]uint64{2, 0}
	user := [2]uint64{9, 2}
	first := trace.Insert(DIn, 1, kernel, 100)
	second := trace.Insert(DIn, 1, user, 100)
	if first == second || trace.GetInnerID(1, kernel, 100) != first || trace.GetInnerID(1, user, 100) != second {
		t.Fatal("kernel TID and GoID shared a correlation key")
	}
}

func TestThreadTraceDoesNotMergePIDsAtSignedGoIDBoundary(t *testing.T) {
	var trace ThreadTrace
	goID := uint64(0xffffffff)
	thread := [2]uint64{9, goID}
	first := trace.Insert(DIn, 1, thread, 100)
	second := trace.Insert(DIn, 2, thread, 100)
	if first == second || trace.GetInnerID(1, thread, 100) != first || trace.GetInnerID(2, thread, 100) != second {
		t.Fatal("signed GoID erased PID bits from the correlation key")
	}
}

func TestThreadTraceWideGoIDsAndOutOfOrderLookup(t *testing.T) {
	var trace ThreadTrace
	thread := [2]uint64{9, 1<<40 | 7}
	ids := map[uint64]int64{}
	for _, at := range []uint64{300, 100, 200} {
		ids[at] = trace.Insert(DIn, 1, thread, at)
	}
	for _, at := range []uint64{100, 200, 300} {
		if trace.GetInnerID(1, thread, at) != ids[at] {
			t.Fatal("out of order insertion lost history", at)
		}
	}
	if trace.GetInnerID(1, [2]uint64{9, 7}, 300) == ids[300] {
		t.Fatal("wide GoID was truncated")
	}
	if trace.GetInnerID(1, [2]uint64{90, thread[1]}, 300) != ids[300] {
		t.Fatal("goroutine migration changed its identity")
	}
}

func TestThreadTraceHistoryBudgetAndIdleCleanup(t *testing.T) {
	var trace ThreadTrace
	thread := [2]uint64{9, 12}
	first := trace.Insert(DIn, 1, thread, 1)
	latest := int64(0)
	for at := uint64(2); at <= threadTraceHistoryLimit+100; at++ {
		latest = trace.Insert(DIn, 1, thread, at)
	}
	stats := trace.Stats()
	if stats.Records != threadTraceHistoryLimit || trace.GetInnerID(1, thread, threadTraceHistoryLimit+100) != latest {
		t.Fatal("history budget lost newest identity", stats)
	}
	if trace.GetInnerID(1, thread, 1) == first {
		t.Fatal("retired oldest history remained attributable")
	}
	trace.cleanupAt(threadTraceRetention + threadTraceHistoryLimit + 101)
	stats = trace.Stats()
	if stats.Keys != 0 || stats.Records != 0 || stats.Bytes != 0 {
		t.Fatal("idle history retained memory", stats)
	}
}

func TestThreadTraceKeyAdmissionBudget(t *testing.T) {
	var trace ThreadTrace
	for goID := uint64(1); goID <= threadTraceKeyLimit+16; goID++ {
		trace.Insert(DIn, 1, [2]uint64{9, goID}, 100)
	}
	stats := trace.Stats()
	if stats.Keys != threadTraceKeyLimit || stats.Records != threadTraceKeyLimit {
		t.Fatal("key registry exceeded limit", stats)
	}
}

func BenchmarkThreadTraceBoundedHotThread(b *testing.B) {
	var trace ThreadTrace
	thread := [2]uint64{9, 12}
	b.ReportAllocs()
	for at := uint64(1); at <= uint64(b.N); at++ {
		trace.Insert(DIn, 1, thread, at)
		trace.GetInnerID(1, thread, at)
	}
}

func TestThreadRingPreservesDelayedInsertAfterWrapAndShrink(t *testing.T) {
	var trace ThreadTrace
	thread := [2]uint64{9, 12}
	for at := uint64(2); at <= 2*threadTraceHistoryLimit+20; at += 2 {
		trace.Insert(DIn, 1, thread, at)
	}
	delayed := uint64(2*threadTraceHistoryLimit + 9)
	id := trace.Insert(DIn, 1, thread, delayed)
	if trace.GetInnerID(1, thread, delayed) != id {
		t.Fatal("wrapped ring lost a delayed insertion")
	}
	trace.cleanupAt(threadTraceRetention + 2*threadTraceHistoryLimit)
	if trace.GetInnerID(1, thread, delayed) != id {
		t.Fatal("compaction lost retained history")
	}
	if stats := trace.Stats(); stats.Records > 16 || stats.Bytes > 4096 {
		t.Fatal("expired capacity was not released", stats)
	}
}

func TestThreadTraceTotalRecordPressureIsBounded(t *testing.T) {
	var trace ThreadTrace
	for index := 0; index < threadTraceRecordLimit+1024; index++ {
		trace.Insert(DIn, 1, [2]uint64{9, uint64(index%256 + 1)}, uint64(index+1))
	}
	stats := trace.Stats()
	if stats.Records > threadTraceRecordLimit || stats.Bytes > 32<<20 {
		t.Fatal("global correlation memory was unbounded", stats)
	}
}
