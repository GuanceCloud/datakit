//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l4log

import (
	"sync/atomic"
	"unsafe"
)

// Completed payloads share this allowance across all connections of a capture.
// Active protocol state keeps its existing connection/stream limits. Accounting
// stays charged while a detached snapshot waits for output.
const completedL7Bytes = 16 << 20

type l7CompletionBudget struct {
	used atomic.Int64
}

type l7Retention struct {
	budget *l7CompletionBudget
	bytes  int64
}

func (r *l7Retention) reserve(b *l7CompletionBudget, size int64) bool {
	if b == nil || r.budget != nil {
		return true
	}
	for {
		used := b.used.Load()
		if size > completedL7Bytes-used {
			return false
		}
		if b.used.CompareAndSwap(used, used+size) {
			r.budget, r.bytes = b, size
			return true
		}
	}
}

func (r *l7Retention) release() {
	if r.budget != nil {
		r.budget.used.Add(-r.bytes)
		*r = l7Retention{}
	}
}

// Count strings conservatively even when summaries alias header values. Include
// pointer backing and hash-entry overhead; this is retained data accounting,
// not a replacement for Go heap or process RSS measurement.
func l7HeaderRetentionBytes(headers map[string]string) int64 {
	if headers == nil {
		return 0
	}
	n := int64(64)
	for k, v := range headers {
		n += int64(len(k) + len(v) + 64)
	}
	return n
}

func (e *HTTPLogElem) retainedBytes() int64 {
	return int64(unsafe.Sizeof(*e)+32) +
		int64(len(e.Path)+len(e.Host)+len(e.Method)+len(e.Direction)+
			len(e.TraceID)+len(e.ParentID)+len(e.TraceProvider)+len(e.UserAgent)+
			len(e.ReqContentType)+len(e.RespContentType)+len(e.messageCache)) +
		l7HeaderRetentionBytes(e.ReqHeaders) + l7HeaderRetentionBytes(e.RespHeaders)
}

func (e *HTTP2LogElem) retainedBytes() int64 {
	return int64(unsafe.Sizeof(*e)+32) +
		int64(len(e.Path)+len(e.Host)+len(e.Param)+len(e.Method)+len(e.Direction)+
			len(e.TraceID)+len(e.ParentID)+len(e.TraceProvider)+len(e.UserAgent)+
			len(e.ReqContentType)+len(e.RespContentType)+len(e.GRPCStatus)+
			len(e.GRPCMessage)+len(e.grpcMessage)+len(e.messageCache)) +
		l7HeaderRetentionBytes(e.ReqHeaders) + l7HeaderRetentionBytes(e.RespHeaders)
}

func (h *HTTPLog) finishElem(elem *HTTPLogElem) {
	if elem.hFinished {
		return
	}
	elem.hFinished = true
	h.completed++
	if !elem.retention.reserve(h.completionBudget, elem.retainedBytes()) {
		h.trimFinishedElems("completed_budget")
	}
}
