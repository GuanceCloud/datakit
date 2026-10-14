package exporter

import (
	"container/list"
	"sort"
	"strings"
	"sync"
	"time"
)

type KernelFunctionStatus struct {
	Component string    `json:"component"`
	Program   string    `json:"program"`
	Symbol    string    `json:"symbol"`
	Status    string    `json:"status"`
	Reason    string    `json:"reason,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

var (
	kernelFnMu     sync.RWMutex
	kernelFnState  = map[string]KernelFunctionStatus{}
	libraryFnState = map[string]*list.Element{}
	libraryFnOrder list.List
)

func RecordKernelFunctionStatus(component, program, symbol, status, reason string) {
	if component == "" || status == "" {
		return
	}

	component, program, symbol = boundedFunctionLabel(component, 64), boundedFunctionLabel(program, 256), boundedFunctionLabel(symbol, 4096)
	key := strings.Join([]string{component, program, symbol}, "\x00")
	kernelFnMu.Lock()
	defer kernelFnMu.Unlock()
	if _, exists := kernelFnState[key]; !exists && len(kernelFnState) >= 4096 {
		IncBPFEventDrop("exporter", "kernel_function_status", "registry_budget")
		return
	}
	kernelFnState[key] = KernelFunctionStatus{
		Component: component,
		Program:   program,
		Symbol:    symbol,
		Status:    boundedFunctionLabel(status, 64),
		Reason:    trimKernelFunctionReason(reason),
		UpdatedAt: time.Now(),
	}
}

const libraryFunctionStatusLimit = 4096

// Library inode churn must not retain old paths or attach failures forever.
// The UID owns one status across path aliases; detach/canceled retry removes it.
func RecordLibraryProbeStatus(uid, path, status, reason string) {
	if uid == "" || status == "" {
		return
	}
	uid = boundedFunctionLabel(uid, 256)
	item := KernelFunctionStatus{Component: "l7flow", Program: uid,
		Symbol: boundedFunctionLabel(path, 4096), Status: boundedFunctionLabel(status, 64),
		Reason: trimKernelFunctionReason(reason), UpdatedAt: time.Now()}
	kernelFnMu.Lock()
	defer kernelFnMu.Unlock()
	if element := libraryFnState[uid]; element != nil {
		element.Value = item
		libraryFnOrder.MoveToBack(element)
		return
	}
	if len(libraryFnState) >= libraryFunctionStatusLimit {
		oldest := libraryFnOrder.Front()
		delete(libraryFnState, oldest.Value.(KernelFunctionStatus).Program)
		libraryFnOrder.Remove(oldest)
		IncBPFEventDrop("exporter", "library_function_status", "registry_budget")
	}
	libraryFnState[uid] = libraryFnOrder.PushBack(item)
}

func RemoveLibraryProbeStatus(uid string) {
	kernelFnMu.Lock()
	defer kernelFnMu.Unlock()
	if element := libraryFnState[boundedFunctionLabel(uid, 256)]; element != nil {
		delete(libraryFnState, element.Value.(KernelFunctionStatus).Program)
		libraryFnOrder.Remove(element)
	}
}

func boundedFunctionLabel(value string, limit int) string {
	if len(value) > limit {
		value = value[:limit]
	}
	// Long errors/paths may be substrings of much larger backing allocations.
	return strings.Clone(value)
}

func SnapshotKernelFunctionStatus() []KernelFunctionStatus {
	kernelFnMu.RLock()

	out := make([]KernelFunctionStatus, 0, len(kernelFnState)+len(libraryFnState))
	for _, item := range kernelFnState {
		out = append(out, item)
	}
	for element := libraryFnOrder.Front(); element != nil; element = element.Next() {
		out = append(out, element.Value.(KernelFunctionStatus))
	}

	kernelFnMu.RUnlock()

	sort.Slice(out, func(i, j int) bool {
		if out[i].Component != out[j].Component {
			return out[i].Component < out[j].Component
		}
		if out[i].Status != out[j].Status {
			return out[i].Status < out[j].Status
		}
		if out[i].Symbol != out[j].Symbol {
			return out[i].Symbol < out[j].Symbol
		}
		return out[i].Program < out[j].Program
	})

	return out
}

func FailedKernelFunctionStatus(items []KernelFunctionStatus) []KernelFunctionStatus {
	failed := make([]KernelFunctionStatus, 0, len(items))
	for _, item := range items {
		if isKernelFunctionFailure(item.Status) {
			failed = append(failed, item)
		}
	}
	return failed
}

func isKernelFunctionFailure(status string) bool {
	switch status {
	case "available", "ok":
		return false
	default:
		return true
	}
}

func trimKernelFunctionReason(reason string) string {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return ""
	}
	if idx := strings.IndexByte(reason, '\n'); idx >= 0 {
		reason = reason[:idx]
	}
	const maxLen = 240
	if len(reason) > maxLen {
		return strings.Clone(reason[:maxLen]) + "..."
	}
	return strings.Clone(reason)
}
