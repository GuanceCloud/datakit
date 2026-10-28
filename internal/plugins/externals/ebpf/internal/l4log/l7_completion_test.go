//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l4log

import (
	"bytes"
	"testing"

	"github.com/GuanceCloud/cliutils/point"
	"golang.org/x/net/http2"
)

func TestCompletedL7RetainsActiveLimit(t *testing.T) {
	var budget l7CompletionBudget
	h := HTTPLog{elemLimit: 2, completionBudget: &budget}
	for i := 0; i < 4096; i++ {
		elem := h.newElem()
		if elem == nil {
			t.Fatalf("completed transaction %d exhausted active capacity", i)
		}
		h.finishElem(elem)
	}
	used := budget.used.Load()
	if used <= 0 || used > completedL7Bytes || h.completed != 4096 {
		t.Fatalf("completed=%d retained=%d", h.completed, used)
	}
	first, second := h.newElem(), h.newElem()
	if first == nil || second == nil || h.newElem() != nil {
		t.Fatal("unfinished transaction capacity changed")
	}
	if h.completed != 4096 || budget.used.Load() != used {
		t.Fatal("active admission failure evicted accepted completed records")
	}
	h.trimFinishedElems("test_cleanup")
	if budget.used.Load() != 0 || len(h.elems) != 2 || h.elems[0] != first || h.elems[1] != second {
		t.Fatal("completion cleanup removed an unfinished owner or leaked its budget")
	}
}

func TestCompletedL7BudgetFollowsSnapshot(t *testing.T) {
	old := enableNetlog
	enableNetlog = true
	defer func() { enableNetlog = old }()
	key, v, c := transactionSnapshotContext()
	v.httpInfo.completionBudget, v.http2Info.completionBudget = &c.completedBudget, &c.completedBudget
	for i := 0; i < 8; i++ {
		elem := v.httpInfo.newElem()
		elem.hState, elem.Direction, elem.Path = 2, DOutging, "/budget"
		elem.txFirstByteTS, elem.rxLastByteTS = 100, 200
		v.httpInfo.finishElem(elem)
		h2 := v.http2Info.GetElem(uint32(2*i + 1))
		h2.hState, h2.Direction, h2.Path = 2, DOutging, "/budget"
		h2.txFirstByteTS, h2.rxLastByteTS = 100, 200
		v.http2Info.finishStream(h2)
	}
	used := c.completedBudget.used.Load()
	snapshot := c.detachNetworkLog(key, v, false, 300, nil)
	if len(snapshot.http) != 8 || len(snapshot.http2) != 8 || used <= 0 || c.completedBudget.used.Load() != used {
		t.Fatal("detaching payloads released accounting before encoding")
	}
	count := 0
	snapshot.emit(nil, c.nsUID, func(_ *point.Point) {
		count++
		if c.completedBudget.used.Load() <= 0 {
			t.Fatal("output still owns a payload but its budget was released")
		}
	})
	if count != 16 || c.completedBudget.used.Load() != 0 || v.httpInfo.completed != 0 {
		t.Fatalf("encoded=%d retained=%d", count, c.completedBudget.used.Load())
	}
	for _, elem := range snapshot.http {
		if elem != nil {
			t.Fatal("encoded HTTP backing still retains its payload")
		}
	}
	for _, elem := range snapshot.http2 {
		if elem != nil {
			t.Fatal("encoded HTTP2 backing still retains its payload")
		}
	}
}

func TestCompletedL7BudgetSharedAndBounded(t *testing.T) {
	var budget l7CompletionBudget
	// Another detached connection occupies nearly the whole allowance.
	occupied := completedL7Bytes - 2048
	budget.used.Store(int64(occupied))
	h := HTTPLog{completionBudget: &budget}
	pending := h.newElem()
	for i := 0; i < 64; i++ {
		elem := h.newElem()
		elem.Path = "/bounded"
		h.finishElem(elem)
		if used := budget.used.Load(); used < int64(occupied) || used > completedL7Bytes {
			t.Fatalf("budget escaped bound: %d", used)
		}
	}
	if len(h.elems) == 0 || h.elems[0] != pending || pending.hFinished {
		t.Fatal("completion pressure removed an unfinished request")
	}
	h.trimFinishedElems("test_cleanup")
	if budget.used.Load() != int64(occupied) {
		t.Fatal("cleanup changed another connection's reservation")
	}
	h.finishElem(pending)
	h.trimFinishedElems("test_cleanup")
	if budget.used.Load() != int64(occupied) {
		t.Fatal("pending cleanup leaked a reservation")
	}
}

func TestHTTP2CoalescedCancelBurstRetainsAllCompletions(t *testing.T) {
	var budget l7CompletionBudget
	h := NewH2Log()
	h.completionBudget = &budget
	h.Handle(directionTX, transactionH2Settings(t), 0, &PktTCPHdr{Seq: 100, TS: 1}, nil, 0, 1)
	w := newTransactionH2Writer()
	var wire bytes.Buffer
	framer := http2.NewFramer(&wire, nil)
	const total = 4096
	for i := 0; i < total; i++ {
		id := uint32(2*i + 1)
		wire.Write(w.request(t, id))
		if err := framer.WriteRSTStream(id, http2.ErrCodeCancel); err != nil {
			t.Fatal(err)
		}
	}
	h.Handle(directionTX, wire.Bytes(), int64(wire.Len()), &PktTCPHdr{Seq: 100 + uint32(len(transactionH2Settings(t))), TS: 2}, nil, 0, 1)
	if len(h.elems) != total || len(h.active) != 0 {
		t.Fatalf("coalesced burst retained=%d active=%d", len(h.elems), len(h.active))
	}
	for i, elem := range h.elems {
		if elem.streamid != uint32(2*i+1) || !elem.hFinished {
			t.Fatalf("stream %d lost ownership", i)
		}
	}
	h.trimFinishedElems("test_cleanup")
	if budget.used.Load() != 0 {
		t.Fatal("coalesced burst cleanup leaked its budget")
	}
}

func TestCompletedL7WithoutDetailReleasesBudget(t *testing.T) {
	old := enableNetlog
	enableNetlog = false
	defer func() { enableNetlog = old }()
	key, v, c := transactionSnapshotContext()
	v.httpInfo.completionBudget = &c.completedBudget
	elem := v.httpInfo.newElem()
	elem.hState, elem.Path, elem.Direction = 2, "/metrics-only", DOutging
	v.httpInfo.finishElem(elem)
	if c.completedBudget.used.Load() == 0 {
		t.Fatal("completed payload was not charged")
	}
	snapshot := c.detachNetworkLog(key, v, false, 300, nil)
	if c.completedBudget.used.Load() != 0 || len(snapshot.http) != 0 || len(v.httpInfo.elems) != 0 {
		t.Fatal("metrics-only gather retained a completed payload")
	}
}

func TestCompletedL7PressureDuringProtocolInvalidation(t *testing.T) {
	var budget l7CompletionBudget
	budget.used.Store(completedL7Bytes - 1)
	h := HTTPLog{completionBudget: &budget}
	h2 := NewH2Log()
	h2.completionBudget = &budget
	for i := 0; i < 128; i++ {
		if h.newElem() == nil || h2.GetElem(uint32(2*i+1)) == nil {
			t.Fatal("failed to admit active transaction")
		}
	}
	h.disable("")
	h2.invalidate()
	if len(h.elems) != 0 || h.completed != 0 || len(h2.elems) != 0 || len(h2.active) != 0 {
		t.Fatal("budget-pressure compaction skipped a previously active owner")
	}
	if budget.used.Load() != completedL7Bytes-1 {
		t.Fatal("invalidation changed another connection's reservation")
	}
}
