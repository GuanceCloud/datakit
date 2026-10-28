//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package netflow

import (
	"errors"
	"fmt"
	"testing"
	"unsafe"

	"github.com/cilium/ebpf"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func kernelFlowFixture(tb testing.TB, entries int) kernelFlowStore {
	tb.Helper()
	mp, err := ebpf.NewMap(&ebpf.MapSpec{Type: ebpf.Hash, KeySize: uint32(unsafe.Sizeof(flowKey{})), ValueSize: uint32(unsafe.Sizeof(kernelFlowSnapshot{})), MaxEntries: uint32(entries)})
	if errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) {
		tb.Skip("isolated BPF map requires BPF privileges")
	}
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() {
		if err := mp.Close(); err != nil {
			tb.Error(err)
		}
	})
	faults, err := ebpf.NewMap(&ebpf.MapSpec{Type: ebpf.Hash, KeySize: uint32(unsafe.Sizeof(faultKey{})), ValueSize: uint32(unsafe.Sizeof(flowFaults{})), MaxEntries: uint32(entries)})
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() {
		if err := faults.Close(); err != nil {
			tb.Error(err)
		}
	})
	for i := 1; i <= entries; i++ {
		key, _ := testFlow(uint64(i), 100, 20000, 80)
		raw := kernelFlowSnapshot{Version: 1, Stats: ConnectionStatsC{sent_bytes: 1, recv_bytes: 2, timestamp: 200, direction: ConnDirectionOutgoing}}
		if err := mp.Update(unsafe.Pointer(&key), unsafe.Pointer(&raw), ebpf.UpdateAny); err != nil {
			tb.Fatal(err)
		}
		fk := faultKey{Socket: key.Socket, Birth: key.Birth}
		fault := flowFaults{Errors: [8]uint64{1}}
		if err := faults.Update(&fk, unsafe.Pointer(&fault), ebpf.UpdateAny); err != nil {
			tb.Fatal(err)
		}
	}
	return kernelFlowStore{mp: mp, faults: faults, batch: &kernelFlowBatch{}}
}

func TestKernelFlowBatchMatchesIteratorAndPartialEnd(t *testing.T) {
	store := kernelFlowFixture(t, 513)
	expected := map[flowKey]flowSnapshot{}
	var referenceKey flowKey
	var referenceRaw flowSnapshot
	iter := store.mp.Iterate()
	var count uint32
	for iter.Next(unsafe.Pointer(&referenceKey), unsafe.Pointer(&referenceRaw)) {
		count++
		require.NoError(t, store.visitSnapshot(referenceKey, referenceRaw, func(k flowKey, v flowSnapshot) error { expected[k] = v; return nil }))
	}
	err := iter.Err()
	require.NoError(t, err)
	require.Equal(t, uint32(513), count)
	actual := map[flowKey]flowSnapshot{}
	count, err = store.scan(func(k flowKey, v flowSnapshot) error { actual[k] = v; return nil })
	require.NoError(t, err)
	if store.batch.disabled {
		t.Skip("native batch API is unavailable; fallback is validated separately")
	}
	require.Equal(t, uint32(513), count)
	require.Equal(t, expected, actual)
}

func TestKernelFlowBatchUnsupportedFallsBackOnce(t *testing.T) {
	for _, errno := range []error{unix.EINVAL, unix.ENOSYS, unix.EOPNOTSUPP, unix.EPERM, unix.ENOSPC} {
		t.Run(errno.Error(), func(t *testing.T) {
			store := kernelFlowFixture(t, 3)
			calls := 0
			store.batch.read = func(*ebpf.Map, *kernelFlowBatch, bool) (int, error) { calls++; return 0, errno }
			for i := 0; i < 2; i++ {
				seen := 0
				count, err := store.scan(func(flowKey, flowSnapshot) error { seen++; return nil })
				require.NoError(t, err)
				require.Equal(t, uint32(3), count)
				require.Equal(t, 3, seen)
			}
			require.True(t, store.batch.disabled)
			require.Equal(t, 1, calls)
		})
	}
}

func TestKernelFlowBatchMidScanFailureDoesNotAdvance(t *testing.T) {
	store := kernelFlowFixture(t, 3)
	key, _ := testFlow(1, 100, 20000, 80)
	calls := 0
	store.batch.read = func(_ *ebpf.Map, b *kernelFlowBatch, _ bool) (int, error) {
		calls++
		if calls > 1 {
			return 0, unix.ENOSPC
		}
		b.keys[0] = key
		b.values[0] = kernelFlowSnapshot{Version: 1, Stats: ConnectionStatsC{sent_bytes: 1, recv_bytes: 2, timestamp: 200, direction: ConnDirectionOutgoing}}
		return 1, nil
	}
	core := newFlowCore(8)
	tracer := NewNetFlowTracer(nil)
	require.ErrorIs(t, tracer.recoverFromStore(core, store), unix.ENOSPC)
	require.Empty(t, core.state.Flows)
	require.Empty(t, core.state.Frames)
	require.True(t, store.batch.disabled)
	require.NoError(t, tracer.recoverFromStore(core, store))
	require.Len(t, core.state.Flows, 3)
}

func TestKernelFlowBatchStillValidatesFaultAndVersion(t *testing.T) {
	store := kernelFlowFixture(t, 1)
	key, _ := testFlow(1, 100, 20000, 80)
	store.batch.read = func(mp *ebpf.Map, b *kernelFlowBatch, _ bool) (int, error) {
		b.keys[0] = key
		b.values[0] = kernelFlowSnapshot{Version: 1, Stats: ConnectionStatsC{sent_bytes: 1, timestamp: 200}}
		latest := kernelFlowSnapshot{Version: 2, Stats: ConnectionStatsC{sent_bytes: 99, timestamp: 300}}
		if err := mp.Update(unsafe.Pointer(&key), unsafe.Pointer(&latest), ebpf.UpdateAny); err != nil {
			return 0, err
		}
		fk := faultKey{Socket: key.Socket, Birth: key.Birth}
		fault := flowFaults{Errors: [8]uint64{2}}
		if err := store.faults.Update(&fk, unsafe.Pointer(&fault), ebpf.UpdateAny); err != nil {
			return 0, err
		}
		return 1, ebpf.ErrKeyNotExist
	}
	count, err := store.scan(func(_ flowKey, raw flowSnapshot) error {
		require.Equal(t, uint64(99), raw.Stats.sent_bytes)
		require.Equal(t, uint64(2), raw.Faults.Errors[0])
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, uint32(1), count)
}

func TestKernelFlowBatchNoProgressIsBounded(t *testing.T) {
	store := kernelFlowFixture(t, 1)
	store.batch.read = func(*ebpf.Map, *kernelFlowBatch, bool) (int, error) { return 0, nil }
	count, err := store.scan(func(flowKey, flowSnapshot) error { t.Fatal("invalid batch visited"); return nil })
	require.Error(t, err)
	require.Zero(t, count)
}

func BenchmarkKernelFlowScan(b *testing.B) {
	for _, entries := range []int{1000, 10000, 65536} {
		b.Run(fmt.Sprint(entries), func(b *testing.B) {
			store := kernelFlowFixture(b, entries)
			for _, batch := range []bool{false, true} {
				b.Run(fmt.Sprint("batch=", batch), func(b *testing.B) {
					source := store
					if !batch {
						source.batch = &kernelFlowBatch{disabled: true}
					}
					visit := func(_ flowKey, raw flowSnapshot) error {
						if raw.Stats.sent_bytes != 1 || raw.Faults.Errors[0] != 1 {
							return errors.New("incorrect stable snapshot")
						}
						return nil
					}
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						count, err := source.scan(visit)
						if err != nil || count != uint32(entries) {
							b.Fatalf("scan count=%d err=%v", count, err)
						}
					}
					if batch && source.batch.disabled {
						b.Fatal("batch benchmark fell back")
					}
				})
			}
		})
	}
}

func TestKernelFlowBatchDefersBusyWriters(t *testing.T) {
	store := kernelFlowFixture(t, 1)
	key, _ := testFlow(1, 100, 20000, 80)
	raw := kernelFlowSnapshot{Writers: 1, Version: 1, Stats: ConnectionStatsC{sent_bytes: 1, timestamp: 200}}
	require.NoError(t, store.mp.Update(unsafe.Pointer(&key), unsafe.Pointer(&raw), ebpf.UpdateAny))
	var deferred uint64
	store.deferred = &deferred
	count, err := store.scan(func(flowKey, flowSnapshot) error { t.Fatal("busy snapshot reached the collector"); return nil })
	require.NoError(t, err)
	require.Equal(t, uint32(1), count)
	require.Equal(t, uint64(1), deferred)
}

type retryingKernelFlowStore struct{ kernelFlowStore }

func (s retryingKernelFlowStore) remove(flowKey) error {
	return errors.New("delete temporarily unavailable")
}

func TestBusyFinalSnapshotRetainsWatermarkUntilDeleteCompletes(t *testing.T) {
	store := kernelFlowFixture(t, 1)
	key, _ := testFlow(1, 100, 20000, 80)
	raw := kernelFlowSnapshot{Version: 1, Stats: ConnectionStatsC{sent_bytes: 1, timestamp: 200, direction: ConnDirectionOutgoing}, Lifecycle: 3}
	require.NoError(t, store.mp.Update(unsafe.Pointer(&key), unsafe.Pointer(&raw), ebpf.UpdateAny))
	core := newFlowCore(16)
	tracer := NewNetFlowTracer(nil)
	store.unavailable = func(key flowKey) error { return core.markUnavailableFlow(key, store.capacity()) }
	retry := retryingKernelFlowStore{store}
	require.NoError(t, tracer.recoverFromStore(core, retry))
	raw.Writers = 1
	require.NoError(t, store.mp.Update(unsafe.Pointer(&key), unsafe.Pointer(&raw), ebpf.UpdateAny))
	require.NoError(t, tracer.recoverFromStore(core, retry))
	require.Contains(t, core.state.Flows, key, "a busy snapshot is not proof that the final kernel record disappeared")
	raw.Writers, raw.Version = 0, 2
	raw.Stats.sent_bytes = 2
	require.NoError(t, store.mp.Update(unsafe.Pointer(&key), unsafe.Pointer(&raw), ebpf.UpdateAny))
	require.NoError(t, tracer.recoverFromStore(core, retry))
	for _, frame := range core.state.Frames {
		require.Equal(t, uint64(2), frame.Stats.Stats.SentBytes)
	}
}
