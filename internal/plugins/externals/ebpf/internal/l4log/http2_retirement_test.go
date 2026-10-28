//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l4log

import (
	"bytes"
	"testing"

	"golang.org/x/net/http2"
)

func TestH2BudgetTrimPreservesEarlyTerminal(t *testing.T) {
	for _, pressure := range []bool{false, true} {
		t.Run(map[bool]string{false: "normal", true: "completion_budget_full"}[pressure], func(t *testing.T) {
			h := NewH2Log()
			h.completionBudget = &l7CompletionBudget{}
			var otherConnections l7Retention
			req, resp := newTransactionH2Writer(), newTransactionH2Writer()
			seq := map[int8]uint32{directionTX: 100, directionRX: 10000}
			send := func(dir int8, b []byte) {
				t.Helper()
				h.Handle(dir, b, int64(len(b)), &PktTCPHdr{Seq: seq[dir], TS: 1}, nil, 0, 1)
				seq[dir] += uint32(len(b))
			}
			send(directionTX, transactionH2Settings(t))
			// Both response completions precede the corresponding request completions.
			// RST retires the response-only records, preserving terminal identities.
			for _, id := range []uint32{3, 5} {
				response := resp.response(t, id)
				response[4] &^= byte(http2.FlagHeadersEndStream) // RST cancels an open response body.
				send(directionRX, response)
				if pressure && id == 5 {
					if !otherConnections.reserve(h.completionBudget, completedL7Bytes-h.completionBudget.used.Load()) {
						t.Fatal("fill shared completed budget")
					}
				}
				var b bytes.Buffer
				if err := http2.NewFramer(&b, nil).WriteRSTStream(id, http2.ErrCodeCancel); err != nil {
					t.Fatal(err)
				}
				send(directionRX, b.Bytes())
			}
			_, marker3 := h.active[3]
			send(directionTX, req.request(t, 3))
			reopened := h.findStream(3) != nil
			t.Logf("pressure=%v marker3_before_delayed_request=%v reopened_canceled=%v pendingResets=%d actual_index=%d", pressure, marker3, reopened, h.pendingResets, len(h.active))
			if !marker3 || reopened {
				t.Fatal("trimming a finished response erased the early reset identity")
			}
			send(directionTX, req.request(t, 5))
			if len(h.active) != 0 || h.pendingResets != 0 {
				t.Fatal("terminal identity counts diverged after delayed requests")
			}
			otherConnections.release()
			h.trimFinishedElems("test_flush")
			send(directionTX, req.request(t, 7))
			send(directionRX, resp.response(t, 7))
			last := h.elems[len(h.elems)-1]
			if h.h2dec.failed || len(h.active) != 0 || !last.hFinished || last.Method != "GET" || last.StatusCode != 200 {
				t.Fatal("completion pressure prevented the next healthy request")
			}
			h.trimFinishedElems("test_flush")
			if h.completionBudget.used.Load() != 0 {
				t.Fatal("completion retention leaked")
			}
		})
	}
}
