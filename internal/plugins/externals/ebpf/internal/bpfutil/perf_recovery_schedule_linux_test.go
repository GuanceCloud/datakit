//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package bpfutil

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cilium/ebpf"
	"golang.org/x/sys/unix"
)

func TestPerfRecoveryRunsBeforeIdlePollDeadline(t *testing.T) {
	mp, err := ebpf.NewMap(&ebpf.MapSpec{Type: ebpf.PerfEventArray, KeySize: 4, ValueSize: 4})
	if errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) {
		t.Skip("isolated perf map requires BPF privilege")
	}
	if err != nil {
		t.Fatal(err)
	}
	defer mp.Close() //nolint:errcheck
	var received atomic.Uint64
	drained := make(chan uint64, 16)
	stream := &PerfStream{spec: PerfReaderSpec{
		MapName: "events", BufferSize: 64 << 10, PollInterval: 500 * time.Millisecond,
		DataHandler: func(_ int, _ []byte, _ *PerfStream, _ *Runtime) { received.Add(1) },
		DrainHandler: func(_ *PerfStream, _ *Runtime, _ bool) (bool, error) {
			select {
			case drained <- received.Load():
			default:
			}
			return false, nil
		},
	}}
	rt := &Runtime{maps: map[string]*ebpf.Map{"events": mp}, perfReaders: []*PerfStream{stream}, collection: &ebpf.Collection{}, started: true}
	defer rt.Close() //nolint:errcheck
	if err := stream.start(rt); err != nil {
		t.Fatal(err)
	}
	// Begin immediately after an idle poll drained recovery. The next sparse
	// perf batch must check the backup channel before blocking in epoll again.
	select {
	case <-drained:
	case <-time.After(2 * time.Second):
		t.Fatal("initial recovery poll did not run")
	}
	prog := perfBatchProgram(t, mp, 1)
	start := time.Now()
	if _, _, err := prog.Test(make([]byte, 64)); err != nil {
		t.Fatal(err)
	}
	select {
	case n := <-drained:
		if n != 1 {
			t.Fatal("recovery ran before its perf record was delivered", n)
		}
		t.Logf("sparse batch recovery latency=%s", time.Since(start))
	case <-time.After(150 * time.Millisecond):
		t.Fatalf("received %d perf records, but recovery still waits for the idle poll", received.Load())
	}
}

func TestPerfRecoveryProgressRetriesThenReturnsToIdle(t *testing.T) {
	mp, err := ebpf.NewMap(&ebpf.MapSpec{Type: ebpf.PerfEventArray, KeySize: 4, ValueSize: 4})
	if errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) {
		t.Skip("isolated perf map requires BPF privilege")
	}
	if err != nil {
		t.Fatal(err)
	}
	defer mp.Close() //nolint:errcheck
	calls := make(chan uint64, 16)
	var count atomic.Uint64
	stream := &PerfStream{spec: PerfReaderSpec{MapName: "events", BufferSize: 64 << 10, PollInterval: 500 * time.Millisecond,
		DrainHandler: func(_ *PerfStream, _ *Runtime, final bool) (bool, error) {
			if final {
				return false, nil
			}
			n := count.Add(1)
			calls <- n
			return n == 2, nil
		},
	}}
	rt := &Runtime{maps: map[string]*ebpf.Map{"events": mp}, perfReaders: []*PerfStream{stream}, collection: &ebpf.Collection{}, started: true}
	defer rt.Close() //nolint:errcheck
	if err := stream.start(rt); err != nil {
		t.Fatal(err)
	}
	select {
	case <-calls:
	case <-time.After(2 * time.Second):
		t.Fatal("idle poll missing")
	}
	prog := perfBatchProgram(t, mp, 1)
	if _, _, err := prog.Test(make([]byte, 64)); err != nil {
		t.Fatal(err)
	}
	for _, want := range []uint64{2, 3} {
		select {
		case got := <-calls:
			if got != want {
				t.Fatal(got, want)
			}
		case <-time.After(150 * time.Millisecond):
			t.Fatal("backup progress was followed by an idle wait", want)
		}
	}
	select {
	case n := <-calls:
		t.Fatal("empty recovery kept fast polling", n)
	case <-time.After(50 * time.Millisecond):
	}
}
