//go:build linux

package l7flow

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sort"
	"time"
	"unsafe"

	"github.com/cilium/ebpf"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
)

const (
	apiRecoveryGapWait      = 2 * time.Second
	apiRecoveryPollInterval = 100 * time.Millisecond
)

// The key ABI is two explicitly aligned kernel fields, including native i386.
type apiRecoveryKey struct {
	Sequence uint64
	CPU      uint32
	Pad      uint32
}

type apiRecoverySlot struct {
	Index uint32
	Owner apiRecoveryKey
}

type apiEventRecovery struct {
	handler                          bpfutil.PerfHandler
	onGap                            func()
	entries, claims, acknowledgments *ebpf.Map
	buffer                           []byte
	keys                             []apiRecoverySlot
	last                             map[uint32]uint64
	gaps                             map[uint32]time.Time
}

func newAPIEventRecovery(handler bpfutil.PerfHandler) *apiEventRecovery {
	return &apiEventRecovery{handler: handler, last: map[uint32]uint64{}, gaps: map[uint32]time.Time{}}
}

func (r *apiEventRecovery) handle(cpu int, raw []byte, stream *bpfutil.PerfStream, runtime *bpfutil.Runtime) {
	// New producers emit one event per envelope. Metadata is observed before
	// process filtering, so ignored processes cannot create false sequence gaps.
	if len(raw) >= eventsHdrSize+commHdrSize {
		event := (*CNetEventComm)(unsafe.Pointer(&raw[eventsHdrSize])) //nolint:gosec
		previous := r.last[uint32(cpu)]
		if previous != 0 && event.meta.source_seq > previous+1 && r.onGap != nil {
			// Older helpers can report success after dropping an overflowed
			// sample. Only a gap left after recovery proves unrecoverable loss.
			r.onGap()
		}
		if event.meta.source_seq > previous {
			r.last[uint32(cpu)] = event.meta.source_seq
		}
	}
	if r.handler != nil {
		r.handler(cpu, raw, stream, runtime)
	}
}

func (r *apiEventRecovery) drain(stream *bpfutil.PerfStream, runtime *bpfutil.Runtime, final bool) (bool, error) {
	if r.entries == nil {
		var err error
		r.entries, err = runtime.LookupMap("mp_apiflow_recovery")
		if err != nil {
			return false, err
		}
		r.claims, err = runtime.LookupMap("mp_apiflow_recovery_claims")
		if err != nil {
			return false, err
		}
		r.acknowledgments, err = runtime.LookupMap("mp_apiflow_recovery_ack")
		if err != nil {
			return false, err
		}
		info, err := r.entries.Info()
		if err != nil {
			return false, err
		}
		r.buffer = make([]byte, info.ValueSize)
		r.keys = make([]apiRecoverySlot, 0, info.MaxEntries)
	}
	progress := false
	r.keys = r.keys[:0]
	iter := r.claims.Iterate()
	var slot uint32
	var owner apiRecoveryKey
	for iter.Next(&slot, &owner) {
		if owner.Pad == 1 {
			r.keys = append(r.keys, apiRecoverySlot{Index: slot, Owner: owner})
		}
	}
	if err := iter.Err(); err != nil {
		return progress, fmt.Errorf("read L7 recovery keys: %w", err)
	}
	if len(r.keys) == 0 {
		return false, nil
	}
	sort.Slice(r.keys, func(i, j int) bool {
		if r.keys[i].Owner.CPU != r.keys[j].Owner.CPU {
			return r.keys[i].Owner.CPU < r.keys[j].Owner.CPU
		}
		return r.keys[i].Owner.Sequence < r.keys[j].Owner.Sequence
	})
	for i, slot := range r.keys {
		key := slot.Owner
		previous := r.last[key.CPU]
		if key.Sequence > previous+1 {
			// Concurrent insertions may be missed by a hash iteration. Give the next
			// snapshot time to find them; capacity losses eventually advance visibly.
			since, ok := r.gaps[key.CPU]
			if !ok && !final {
				r.gaps[key.CPU] = time.Now()
				log.Debugf("l7 recovery waiting for perf tail: cpu=%d previous=%d next=%d", key.CPU, previous, key.Sequence)
				continue
			}
			if !final && time.Since(since) < apiRecoveryGapWait {
				continue
			}
		}
		if err := r.entries.Lookup(&slot.Index, unsafe.Pointer(&r.buffer[0])); err != nil {
			if errors.Is(err, ebpf.ErrKeyNotExist) {
				continue
			}
			return progress, err
		}
		n, err := apiRecoveryEventSize(r.buffer)
		if err == nil {
			event := (*CNetEventComm)(unsafe.Pointer(&r.buffer[eventsHdrSize])) //nolint:gosec
			if event.meta.source_seq != key.Sequence {
				return progress, fmt.Errorf("L7 recovery ownership mismatch")
			}
		}
		if err != nil {
			return progress, err
		}
		if err := r.claims.Delete(&slot.Index); err != nil {
			return progress, err
		}
		progress = true
		if key.Sequence > previous {
			r.handle(int(key.CPU), r.buffer[:n], stream, runtime)
			exporter.AddL7EventRecovery("delivered", 1)
		} else {
			exporter.IncBPFEventDrop("l7flow", "recovery", "duplicate")
		}
		// A producer sees ACK only after its original event has been delivered.
		ack := r.last[key.CPU]
		if err := r.acknowledgments.Update(&key.CPU, &ack, ebpf.UpdateAny); err != nil {
			return progress, err
		}
		// A CPU's snapshot shares one wait. Restarting at every missing record
		// turns admission pressure into a serial delay that fills recovery again.
		if i+1 == len(r.keys) || r.keys[i+1].Owner.CPU != key.CPU {
			delete(r.gaps, key.CPU)
		}
	}
	return progress, nil
}

func apiRecoveryEventSize(raw []byte) (int, error) {
	if len(raw) < eventsHdrSize+commHdrSize {
		return 0, fmt.Errorf("short L7 recovery record")
	}
	envelopeCount := binary.LittleEndian.Uint32(raw[:4])
	event := (*CNetEventComm)(unsafe.Pointer(&raw[eventsHdrSize])) //nolint:gosec
	n := eventsHdrSize + commHdrSize + int(event.rec.bytes)
	if envelopeCount != 1 || event.rec.num != 1 || n > len(raw) || n < eventsHdrSize+commHdrSize {
		return 0, fmt.Errorf("invalid L7 recovery record length %d", n)
	}
	return n, nil
}
