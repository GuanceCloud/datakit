package exporter

import (
	"fmt"
	"strings"
	"sync"
	"testing"
)

func clearLibraryFunctionStatus(t *testing.T) {
	t.Helper()
	kernelFnMu.Lock()
	clear(libraryFnState)
	libraryFnOrder.Init()
	kernelFnMu.Unlock()
	t.Cleanup(func() { kernelFnMu.Lock(); clear(libraryFnState); libraryFnOrder.Init(); kernelFnMu.Unlock() })
}

func TestLibraryStatusBoundedChurnAndAliasReplacement(t *testing.T) {
	clearLibraryFunctionStatus(t)
	RecordKernelFunctionStatus("test", "static", "symbol", "available", "")
	t.Cleanup(func() { kernelFnMu.Lock(); delete(kernelFnState, "test\x00static\x00symbol"); kernelFnMu.Unlock() })
	for n := 0; n < libraryFunctionStatusLimit+100; n++ {
		RecordLibraryProbeStatus(fmt.Sprint(n), "/proc/1/root/ssl", "attach_failed", "failed")
	}
	kernelFnMu.RLock()
	count, queued := len(libraryFnState), libraryFnOrder.Len()
	_, old := libraryFnState["0"]
	kernelFnMu.RUnlock()
	if count != libraryFunctionStatusLimit || queued != count || old {
		t.Fatal("status retained all old library generations", count, queued, old)
	}
	RecordLibraryProbeStatus("live", "/old", "attach_failed", "old failure")
	RecordLibraryProbeStatus("live", "/new", "ok", "")
	matches := 0
	static := false
	for _, item := range SnapshotKernelFunctionStatus() {
		if item.Program == "live" {
			matches++
			if item.Symbol != "/new" || item.Status != "ok" || item.Reason != "" {
				t.Fatal("alias retained old failure", item)
			}
		}
		if item.Component == "test" && item.Program == "static" {
			static = true
		}
	}
	if matches != 1 || !static {
		t.Fatal("library churn changed static capabilities", matches, static)
	}
	RemoveLibraryProbeStatus("live")
	kernelFnMu.RLock()
	_, present := libraryFnState["live"]
	kernelFnMu.RUnlock()
	if present {
		t.Fatal("detached library status retained")
	}
}

func TestLibraryStatusConcurrentMutationAndSnapshot(t *testing.T) {
	clearLibraryFunctionStatus(t)
	var wg sync.WaitGroup
	for worker := 0; worker < 4; worker++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			uid := fmt.Sprint(n)
			for i := 0; i < 100; i++ {
				RecordLibraryProbeStatus(uid, strings.Repeat("x", 10000), "ok", strings.Repeat("error", 10000))
				SnapshotKernelFunctionStatus()
				RemoveLibraryProbeStatus(uid)
			}
		}(worker)
	}
	wg.Wait()
	kernelFnMu.RLock()
	defer kernelFnMu.RUnlock()
	if len(libraryFnState) != 0 || libraryFnOrder.Len() != 0 {
		t.Fatal("concurrent cleanup leaked status")
	}
}
