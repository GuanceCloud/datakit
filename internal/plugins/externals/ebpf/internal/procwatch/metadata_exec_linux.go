//go:build linux

package procwatch

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"sync"
	"time"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/asm"
	"github.com/cilium/ebpf/link"
	"github.com/cilium/ebpf/perf"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
	"golang.org/x/sys/unix"
)

// Metadata-only collectors need exec invalidation even without Go tracing.
// One cold-path tracepoint and a small perf ring avoid polling every executable.
type metadataExecWatcher struct {
	mapEvents *ebpf.Map
	program   *ebpf.Program
	hook      link.Link
	reader    *perf.Reader
	done      chan struct{}
	once      sync.Once
}

func startMetadataExecWatcher(c *Catalog) (*metadataExecWatcher, error) {
	// Older kernels charge BPF maps/perf buffers to memlock. Newer memcg kernels
	// can still work when a container lacks permission to raise this limit.
	if err := unix.Setrlimit(unix.RLIMIT_MEMLOCK, &unix.Rlimit{Cur: math.MaxUint64, Max: math.MaxUint64}); err != nil {
		log.Debugf("metadata exec memlock limit unchanged: %v", err)
	}

	events, err := ebpf.NewMap(&ebpf.MapSpec{Name: "dk_metadata_exec", Type: ebpf.PerfEventArray, KeySize: 4, ValueSize: 4})
	if err != nil {
		return nil, err
	}
	w := &metadataExecWatcher{mapEvents: events, done: make(chan struct{})}
	cleanup := func() {
		if w.hook != nil {
			w.hook.Close()
		}
		if w.reader != nil {
			w.reader.Close()
		}
		if w.program != nil {
			w.program.Close()
		}
		events.Close()
	}
	instructions := asm.Instructions{
		asm.Mov.Reg(asm.R6, asm.R1),
		asm.FnGetCurrentPidTgid.Call(), asm.RSh.Imm(asm.R0, 32), asm.StoreMem(asm.R10, -16, asm.R0, asm.DWord),
		asm.FnKtimeGetNs.Call(), asm.StoreMem(asm.R10, -8, asm.R0, asm.DWord),
		asm.Mov.Reg(asm.R1, asm.R6), asm.LoadMapPtr(asm.R2, events.FD()), asm.LoadImm(asm.R3, 0xffffffff, asm.DWord), asm.Mov.Reg(asm.R4, asm.R10), asm.Add.Imm(asm.R4, -16), asm.Mov.Imm(asm.R5, 16), asm.FnPerfEventOutput.Call(),
		asm.Mov.Imm(asm.R0, 0), asm.Return(),
	}
	w.program, err = ebpf.NewProgram(&ebpf.ProgramSpec{Name: "dk_metadata_exec", Type: ebpf.TracePoint, License: "GPL", Instructions: instructions})
	if err != nil {
		cleanup()
		return nil, err
	}
	w.reader, err = perf.NewReaderWithOptions(events, bpfutil.SmallPerfRingBufferSize(), perf.ReaderOptions{
		CPURefreshInterval: time.Second,
		CPUChangeHandler:   c.invalidateMetadataOnLoss,
	})
	if err != nil {
		cleanup()
		return nil, err
	}
	w.hook, err = link.Tracepoint("sched", "sched_process_exec", w.program, nil)
	if err != nil {
		cleanup()
		return nil, err
	}
	go func() {
		defer close(w.done)
		for {
			record, err := w.reader.Read()
			if err != nil {
				if !errors.Is(err, perf.ErrClosed) {
					c.invalidateMetadataOnLoss()
					exporter.IncPerfReadError("procwatch", "metadata_exec")
				}
				return
			}
			if record.LostSamples > 0 {
				exporter.AddPerfLost("procwatch", "metadata_exec", record.LostSamples)
				c.invalidateMetadataOnLoss()
			}
			if len(record.RawSample) < 16 {
				continue
			}
			c.ObserveExec(int(binary.LittleEndian.Uint64(record.RawSample)), binary.LittleEndian.Uint64(record.RawSample[8:]))
		}
	}()
	return w, nil
}
func (w *metadataExecWatcher) close() {
	if w == nil {
		return
	}
	w.once.Do(func() { w.hook.Close(); w.reader.Close(); <-w.done; w.program.Close(); w.mapEvents.Close() })
}

// One owned supervisor repairs an exec stream that terminates unexpectedly.
// Retry waits are interruptible; every old map/program/reader is closed first.
func (w *ProbeWatcher) watchMetadataExec(ctx context.Context) {
	for {
		w.Lock()
		watcher := w.metadataExec
		w.Unlock()
		if watcher != nil {
			select {
			case <-ctx.Done():
				watcher.close()
				return
			case <-watcher.done:
			}
			w.catalog.setMetadataObservation(false)
			watcher.close()
			w.Lock()
			if w.metadataExec == watcher {
				w.metadataExec = nil
			}
			w.Unlock()
		}
		exporter.RecordKernelFunctionStatus("procwatch", "metadata_exec", "sched_process_exec", "unavailable", "exec stream restarting")
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		next, err := startMetadataExecWatcher(w.catalog)
		if err != nil {
			exporter.RecordKernelFunctionStatus("procwatch", "metadata_exec", "sched_process_exec", "unavailable", err.Error())
			continue
		}
		w.catalog.invalidateMetadataOnLoss()
		w.catalog.setMetadataObservation(true)
		w.Lock()
		w.metadataExec = next
		w.Unlock()
		exporter.RecordKernelFunctionStatus("procwatch", "metadata_exec", "sched_process_exec", "available", "")
	}
}
