//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package bpfutil

import (
	"encoding/binary"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/asm"
	"github.com/cilium/ebpf/perf"
	"golang.org/x/sys/unix"
)

func perfBatchProgram(tb testing.TB, mp *ebpf.Map, events int) *ebpf.Program {
	tb.Helper()
	ins := asm.Instructions{asm.Mov.Reg(asm.R6, asm.R1), asm.StoreImm(asm.RFP, -8, 1, asm.DWord)}
	for i := 0; i < events; i++ {
		ins = append(ins, asm.Mov.Reg(asm.R1, asm.R6), asm.LoadMapPtr(asm.R2, mp.FD()), asm.LoadImm(asm.R3, int64(0xffffffff), asm.DWord), asm.Mov.Reg(asm.R4, asm.RFP), asm.Add.Imm(asm.R4, -8), asm.Mov.Imm(asm.R5, 8), asm.FnPerfEventOutput.Call())
	}
	ins = append(ins, asm.Mov.Imm(asm.R0, 0), asm.Return())
	prog, err := ebpf.NewProgram(&ebpf.ProgramSpec{Name: "batch_fixture", Type: ebpf.SchedCLS, License: "GPL", Instructions: ins})
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() {
		if err := prog.Close(); err != nil {
			tb.Error(err)
		}
	})
	return prog
}
func TestPerfBatchNativeDrainAndSparseTail(t *testing.T) {
	mp, err := ebpf.NewMap(&ebpf.MapSpec{Type: ebpf.PerfEventArray, KeySize: 4, ValueSize: 4})
	if errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) {
		t.Skip("isolated perf map requires BPF privilege")
	}
	if err != nil {
		t.Fatal(err)
	}
	defer mp.Close() //nolint:errcheck
	reader, err := perf.NewReaderWithOptions(mp, 64<<10, perf.ReaderOptions{CPURefreshInterval: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close() //nolint:errcheck
	prog := perfBatchProgram(t, mp, 100)
	for i := 0; i < 10; i++ {
		if _, _, err = prog.Test(make([]byte, 64)); err != nil {
			t.Fatal(err)
		}
	}
	reader.SetDeadline(time.Now().Add(2 * time.Second))
	var records [16]perf.Record
	count := 0
	for count < 1000 {
		n, err := reader.ReadBatch(records[:])
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < n; i++ {
			if records[i].LostSamples != 0 || len(records[i].RawSample) < 8 || binary.LittleEndian.Uint64(records[i].RawSample) != 1 {
				t.Fatal("batch corrupted or lost sample")
			}
		}
		count += n
	}
	if count != 1000 {
		t.Fatal("extra batch records")
	}
	sparse := perfBatchProgram(t, mp, 1)
	if _, _, err = sparse.Test(make([]byte, 64)); err != nil {
		t.Fatal(err)
	}
	n, err := reader.ReadBatch(records[:])
	if err != nil || n != 1 {
		t.Fatal("sparse final record waited for a full batch", n, err)
	}
	closed := make(chan error, 1)
	go func() { _, err := reader.ReadBatch(records[:]); closed <- err }()
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-closed:
		if !errors.Is(err, perf.ErrClosed) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("close did not interrupt blocked batch")
	}
}
func TestMapEntryCounterNativeMatchesSDK(t *testing.T) {
	mp, err := ebpf.NewMap(&ebpf.MapSpec{Type: ebpf.Hash, KeySize: 8, ValueSize: 8, MaxEntries: 513})
	if errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) {
		t.Skip("isolated map requires BPF privilege")
	}
	if err != nil {
		t.Fatal(err)
	}
	defer mp.Close() //nolint:errcheck
	var counter MapEntryCounter
	if n, err := counter.Count(mp); err != nil || n != 0 {
		t.Fatal("empty count", n, err)
	}
	for key := uint64(0); key < 513; key++ {
		if err := mp.Put(key, key); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := counter.Count(mp); err != nil || n != 513 {
		t.Fatal("full count", n, err)
	}
	if err := mp.Delete(uint64(0)); err != nil {
		t.Fatal(err)
	}
	if n, err := counter.Count(mp); err != nil || n != 512 {
		t.Fatal("delete count", n, err)
	}
}

func TestPerfStreamRestartNativePreservesMapsAndCallbacks(t *testing.T) {
	for _, recovery := range []bool{false, true} {
		name := "plain"
		if recovery {
			name = "recovery"
		}
		t.Run(name, func(t *testing.T) {
			mp, err := ebpf.NewMap(&ebpf.MapSpec{Type: ebpf.PerfEventArray, KeySize: 4, ValueSize: 4})
			if errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) {
				t.Skip("isolated perf map requires BPF privilege")
			}
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := mp.Close(); err != nil {
					t.Error(err)
				}
			})
			messages := make(chan []byte, 16)
			stream := &PerfStream{spec: PerfReaderSpec{MapName: "events", BufferSize: 64 << 10, DataHandler: func(_ int, data []byte, _ *PerfStream, runtime *Runtime) {
				if _, err := runtime.LookupMap("events"); err != nil {
					t.Error(err)
				}
				messages <- append([]byte(nil), data...)
			}}}
			idle := make(chan struct{}, 1)
			var finalCalls atomic.Uint64
			if recovery {
				stream.spec.PollInterval = 10 * time.Millisecond
				stream.spec.DrainHandler = func(_ *PerfStream, _ *Runtime, final bool) (bool, error) {
					if final {
						finalCalls.Add(1)
					} else {
						select {
						case idle <- struct{}{}:
						default:
						}
					}
					return false, nil
				}
			}
			runtime := &Runtime{maps: map[string]*ebpf.Map{"events": mp}, perfReaders: []*PerfStream{stream}, collection: &ebpf.Collection{}, started: true}
			t.Cleanup(func() {
				if err := runtime.Close(); err != nil {
					t.Error(err)
				}
			})
			if err := stream.start(runtime); err != nil {
				t.Fatal(err)
			}
			producer := perfBatchProgram(t, mp, 1)
			originalFD := mp.FD()
			const restarts = 5
			for round := 0; round <= restarts; round++ {
				if round > 0 && recovery {
					// Discard notifications left by the old reader, then require
					// an idle poll from this generation before its next event.
					for len(idle) > 0 {
						<-idle
					}
					select {
					case <-idle:
					case <-time.After(2 * time.Second):
						t.Fatal("restarted recovery reader stopped during idle")
					}
					if finalCalls.Load() != uint64(round) {
						t.Fatal("restart finalized the new reader", finalCalls.Load(), round)
					}
				}
				if _, _, err := producer.Test(make([]byte, 64)); err != nil {
					t.Fatal(err)
				}
				select {
				case data := <-messages:
					if len(data) < 8 || binary.LittleEndian.Uint64(data) != 1 {
						t.Fatal("corrupt event", data)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("restarted reader did not deliver")
				}
				if round < restarts {
					if err := runtime.RestartPerfStream("events"); err != nil {
						t.Fatal(err)
					}
					if mp.FD() != originalFD {
						t.Fatal("restart replaced shared map")
					}
				}
			}
			if err := runtime.Close(); err != nil {
				t.Fatal(err)
			}
			if recovery && finalCalls.Load() != restarts+1 {
				t.Fatal("each reader must drain exactly once", finalCalls.Load())
			}
			select {
			case <-messages:
				t.Fatal("reader restart replayed an event")
			default:
			}
		})
	}
}

func TestPerfStreamCloseDrainsAvailableRecordsBeforeRecovery(t *testing.T) {
	mp, err := ebpf.NewMap(&ebpf.MapSpec{Type: ebpf.PerfEventArray, KeySize: 4, ValueSize: 4})
	if errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) {
		t.Skip("isolated perf map requires BPF privilege")
	}
	if err != nil {
		t.Fatal(err)
	}
	defer mp.Close() //nolint:errcheck
	runtime := &Runtime{maps: map[string]*ebpf.Map{"events": mp}}
	var delivered, finalCalls, finalCount atomic.Uint64
	var failed atomic.Bool
	stream := &PerfStream{spec: PerfReaderSpec{MapName: "events", BufferSize: 64 << 10, PollInterval: 10 * time.Millisecond,
		DataHandler: func(_ int, data []byte, _ *PerfStream, _ *Runtime) {
			if len(data) < 8 || binary.LittleEndian.Uint64(data) != 1 {
				failed.Store(true)
			}
			delivered.Add(1)
		},
		LostHandler: func(_ int, _ uint64, _ *PerfStream, _ *Runtime) { failed.Store(true) },
		DrainHandler: func(_ *PerfStream, _ *Runtime, final bool) (bool, error) {
			if final {
				finalCalls.Add(1)
				finalCount.Store(delivered.Load())
			}
			return false, nil
		},
		ErrorHandler: func(_ error, _ *PerfStream, _ *Runtime) { failed.Store(true) },
	}}
	if err := stream.start(runtime); err != nil {
		t.Fatal(err)
	}
	prog := perfBatchProgram(t, mp, 100)
	for i := 0; i < 10; i++ {
		if _, _, err := prog.Test(make([]byte, 64)); err != nil {
			t.Fatal(err)
		}
	}
	stopped := make(chan error, 1)
	go func() { stopped <- stream.close() }()
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("recovery stream close blocked")
	}
	if failed.Load() || delivered.Load() != 1000 || finalCalls.Load() != 1 || finalCount.Load() != 1000 {
		t.Fatal("close lost records or recovered before perf drained", delivered.Load(), finalCalls.Load(), finalCount.Load())
	}
}
