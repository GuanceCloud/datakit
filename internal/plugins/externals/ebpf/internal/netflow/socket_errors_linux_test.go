// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package netflow

import (
	"errors"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/cilium/ebpf"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestSocketFailureClaimsWithConcurrentWriters(t *testing.T) {
	for _, fallback := range []bool{false, true} {
		name := "batch"
		if fallback {
			name = "iterator"
		}
		t.Run(name, func(t *testing.T) {
			mp, err := ebpf.NewMap(&ebpf.MapSpec{Type: ebpf.Hash, KeySize: 16, ValueSize: uint32(unsafe.Sizeof(failedConnectC{})), MaxEntries: 2048})
			if errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) {
				t.Skip("requires BPF map privilege")
			}
			require.NoError(t, err)
			defer mp.Close() //nolint:errcheck
			var writers sync.WaitGroup
			defer writers.Wait()
			failures := make(chan error, 1024)
			for worker := 0; worker < 8; worker++ {
				writers.Add(1)
				go func(worker int) {
					defer writers.Done()
					for i := 0; i < 128; i++ {
						id := uint64(worker*128 + i + 1)
						key := socketErrorKey{At: 100, Task: id}
						value := failedConnectC{Start: 90, End: 100, Socket: id, Errno: -111}
						if err := mp.Update(&key, unsafe.Pointer(&value), ebpf.UpdateNoExist); err != nil {
							failures <- err
						}
					}
				}(worker)
			}
			done := make(chan struct{})
			go func() { writers.Wait(); close(done) }()
			d := &socketFailureDrain{disabled: fallback}
			got := make(map[uint64]bool)
			consume := func(value failedConnectC) {
				require.False(t, got[value.Socket], "duplicate immutable sample %d", value.Socket)
				require.Equal(t, int32(-111), value.Errno)
				got[value.Socket] = true
			}
			deadline := time.Now().Add(5 * time.Second)
			for len(got) < 1024 && time.Now().Before(deadline) {
				d.drain(mp, "test_socket_errors", consume)
				time.Sleep(time.Millisecond)
			}
			<-done
			close(failures)
			for err := range failures {
				require.NoError(t, err)
			}
			require.Len(t, got, 1024)
			d.drain(mp, "test_socket_errors", func(failedConnectC) { t.Error("sample delivered twice after drain") })
			t.Logf("atomic lookup-delete batches available=%t, retained=%d", !d.disabled, len(got))
		})
	}
}

func TestSocketFailureHistoryIsBoundedAndImmutable(t *testing.T) {
	diagnosticCache.Lock()
	old := diagnosticCache.State.Evidence.ConnectFailures
	diagnosticCache.State.Evidence.ConnectFailures = nil
	diagnosticCache.Unlock()
	defer func() {
		diagnosticCache.Lock()
		diagnosticCache.State.Evidence.ConnectFailures = old
		diagnosticCache.Unlock()
	}()
	initial := make([]FailedConnect, 1024)
	for i := range initial {
		initial[i].Start = uint64(i)
	}
	publishSocketFailures(initial)
	diagnosticCache.RLock()
	snapshot := diagnosticCache.State.Evidence.ConnectFailures
	diagnosticCache.RUnlock()
	publishSocketFailures([]FailedConnect{{Start: 1024}})
	require.Equal(t, uint64(0), snapshot[0].Start)
	require.Equal(t, uint64(1023), snapshot[1023].Start)
	diagnosticCache.RLock()
	latest := diagnosticCache.State.Evidence.ConnectFailures
	diagnosticCache.RUnlock()
	require.Len(t, latest, 1024)
	require.Equal(t, uint64(1), latest[0].Start)
	require.Equal(t, uint64(1024), latest[1023].Start)
}

func TestSocketFailureBatchPartialClaimKeepsPrefixOnFallback(t *testing.T) {
	mp, err := ebpf.NewMap(&ebpf.MapSpec{Type: ebpf.Hash, KeySize: 16, ValueSize: uint32(unsafe.Sizeof(failedConnectC{})), MaxEntries: 3})
	if errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) {
		t.Skip("requires BPF map privilege")
	}
	require.NoError(t, err)
	defer mp.Close() //nolint:errcheck
	for id := uint64(1); id <= 3; id++ {
		key := socketErrorKey{At: 100, Task: id}
		value := failedConnectC{Socket: id, Errno: -111}
		require.NoError(t, mp.Update(&key, unsafe.Pointer(&value), ebpf.UpdateNoExist))
	}
	d := &socketFailureDrain{}
	d.read = func(mp *ebpf.Map, first bool) (int, error) {
		require.True(t, first)
		for id := uint64(1); id <= 2; id++ {
			key := socketErrorKey{At: 100, Task: id}
			require.NoError(t, mp.Lookup(&key, unsafe.Pointer(&d.values[id-1])))
			require.NoError(t, mp.Delete(&key))
		}
		return 2, unix.ENOSPC
	}
	got := map[uint64]bool{}
	d.drain(mp, "test_partial_socket_errors", func(v failedConnectC) { require.False(t, got[v.Socket]); got[v.Socket] = true })
	require.True(t, d.disabled)
	require.Len(t, got, 3)
	d.drain(mp, "test_partial_socket_errors", func(failedConnectC) { t.Error("already claimed prefix replayed") })
}

func BenchmarkSocketFailureDrain(b *testing.B) {
	for _, fallback := range []bool{false, true} {
		name := "batch"
		if fallback {
			name = "iterator"
		}
		b.Run(name, func(b *testing.B) {
			b.StopTimer()
			mp, err := ebpf.NewMap(&ebpf.MapSpec{Type: ebpf.Hash, KeySize: 16, ValueSize: uint32(unsafe.Sizeof(failedConnectC{})), MaxEntries: 1024})
			if errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) {
				b.Skip("requires BPF map privilege")
			}
			if err != nil {
				b.Fatal(err)
			}
			defer mp.Close() //nolint:errcheck
			d := &socketFailureDrain{disabled: fallback}
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				for id := uint64(1); id <= 1024; id++ {
					key := socketErrorKey{At: 100, Task: id}
					v := failedConnectC{Socket: id, Errno: -111}
					if err := mp.Update(&key, unsafe.Pointer(&v), ebpf.UpdateNoExist); err != nil {
						b.Fatal(err)
					}
				}
				count := 0
				b.StartTimer()
				d.drain(mp, "benchmark_socket_errors", func(failedConnectC) { count++ })
				b.StopTimer()
				if count != 1024 {
					b.Fatalf("claimed %d of 1024", count)
				}
			}
		})
	}
}
