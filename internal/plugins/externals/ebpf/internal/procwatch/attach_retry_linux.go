//go:build linux

package procwatch

import (
	"container/heap"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
)

const attachRetryLimit = 4096
const attachRetryBatch = 32

type attachRetryItem struct {
	req   attachRequest
	at    time.Time
	index int
}
type attachRetryHeap []*attachRetryItem

func (h attachRetryHeap) Len() int           { return len(h) }
func (h attachRetryHeap) Less(i, j int) bool { return h[i].at.Before(h[j].at) }
func (h attachRetryHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i]; h[i].index, h[j].index = i, j }
func (h *attachRetryHeap) Push(v any) {
	item := v.(*attachRetryItem)
	item.index = len(*h)
	*h = append(*h, item)
}
func (h *attachRetryHeap) Pop() any {
	last := len(*h) - 1
	item := (*h)[last]
	(*h)[last] = nil
	*h = (*h)[:last]
	item.index = -1
	return item
}

// The ownership mutex protects the heap and index. Delayed retries retain no
// proc FD, labels, ELF data or program handle, and never enumerate all PIDs.
type attachRetryQueue struct {
	items attachRetryHeap
	byPID map[int]*attachRetryItem
}

func (q *attachRetryQueue) remove(pid int) {
	if item := q.byPID[pid]; item != nil {
		heap.Remove(&q.items, item.index)
		delete(q.byPID, pid)
	}
}
func (q *attachRetryQueue) schedule(req attachRequest, now time.Time) bool {
	if q.byPID == nil {
		q.byPID = make(map[int]*attachRetryItem)
	}
	item := q.byPID[req.pid]
	if item == nil && len(q.items) >= attachRetryLimit {
		return false
	}
	req.procDirFD, req.urgent = -1, false
	if req.retryAttempt < 4 {
		req.retryAttempt++
	}
	delay := min(time.Minute, (10*time.Second)<<(req.retryAttempt-1))
	if item == nil {
		item = &attachRetryItem{req: req, at: now.Add(delay)}
		q.byPID[req.pid] = item
		heap.Push(&q.items, item)
	} else {
		item.req, item.at = req, now.Add(delay)
		heap.Fix(&q.items, item.index)
	}
	return true
}
func (q *attachRetryQueue) popDue(now time.Time) (attachRequest, bool) {
	if len(q.items) == 0 || now.Before(q.items[0].at) {
		return attachRequest{}, false
	}
	item := heap.Pop(&q.items).(*attachRetryItem)
	delete(q.byPID, item.req.pid)
	return item.req, true
}

func (w *ProbeWatcher) currentAttachGeneration(req attachRequest) bool {
	if !req.generationReady || w.catalog == nil {
		return true
	}
	current := w.catalog.resolutionGeneration(req.pid)
	return req.generation == [2]uint64{current.validAfter, current.metadataEpoch}
}
func (w *ProbeWatcher) finishAttach(req attachRequest, err error, now time.Time) {
	req.close()
	w.Lock()
	defer func() {
		count := len(w.attachRetries.items)
		w.Unlock()
		exporter.ObserveCacheEntries("procwatch", "binary_attach_retry", count)
	}()
	latest, pending := w.pendingAttach[req.pid]
	delete(w.pendingAttach, req.pid)
	if pending && !w.stopping && (latest.generation != req.generation || latest.startTime != req.startTime) && w.currentAttachGeneration(latest) {
		if w.attachRetries.schedule(latest, now) {
			item := w.attachRetries.byPID[req.pid]
			item.at, item.req.retryAttempt = now, 0
			heap.Fix(&w.attachRetries.items, item.index)
		} else {
			exporter.IncBPFEventDrop("procwatch", "binary_attach", "retry_budget")
		}
		return
	}
	if err == nil {
		w.attachRetries.remove(req.pid)
	} else if !w.stopping && w.currentAttachGeneration(req) {
		if !w.attachRetries.schedule(req, now) {
			exporter.IncBPFEventDrop("procwatch", "binary_attach", "retry_budget")
		}
	}
}
func (w *ProbeWatcher) enqueueAttachRetries(now time.Time) {
	w.Lock()
	defer w.Unlock()
	if w.stopping || now.Before(w.attachFuseUntil) {
		return
	}
	for range attachRetryBatch {
		req, ok := w.attachRetries.popDue(now)
		if !ok {
			break
		}
		if !w.currentAttachGeneration(req) {
			continue
		}
		if _, pending := w.pendingAttach[req.pid]; pending {
			continue
		}
		if len(w.pendingAttach) >= procwatchAttachFuseBacklog {
			w.attachRetries.schedule(req, now)
			break
		}
		if w.pendingAttach == nil {
			w.pendingAttach = make(map[int]attachRequest)
		}
		w.pendingAttach[req.pid] = req
		select {
		case w.attachCh <- req:
		default:
			delete(w.pendingAttach, req.pid)
			w.attachRetries.schedule(req, now)
			return
		}
	}
}
