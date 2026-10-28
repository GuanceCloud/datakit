//go:build linux

package l7flow

import (
	"encoding/binary"
	"testing"
	"unsafe"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
)

func TestRecoveryInvalidatesOnlyUnrecoveredSourceGaps(t *testing.T) {
	tracer := &Tracer{}
	recovery := newAPIEventRecovery(nil)
	recovery.onGap = tracer.markLoss
	wantEpoch := uint64(0)
	recovery.handler = func(cpu int, raw []byte, _ *bpfutil.PerfStream, _ *bpfutil.Runtime) {
		event := (*CNetEventComm)(unsafe.Pointer(&raw[eventsHdrSize]))
		epoch, _ := tracer.observeSource(cpu, event.meta.source_seq, event.meta.loss_epoch)
		if epoch != wantEpoch {
			t.Fatalf("event reached decoder before its gap was invalidated: got %d, want %d", epoch, wantEpoch)
		}
	}
	raw := make([]byte, eventsHdrSize+commHdrSize)
	event := (*CNetEventComm)(unsafe.Pointer(&raw[eventsHdrSize]))
	for _, step := range []struct {
		cpu   int
		seq   uint64
		epoch uint64
	}{
		{0, 1, 0}, {1, 100, 0}, {0, 2, 0}, {1, 101, 0},
		{0, 4, 1}, {0, 5, 1}, {1, 102, 1},
	} {
		event.meta.source_seq = step.seq
		wantEpoch = step.epoch
		recovery.handle(step.cpu, raw, nil, nil)
	}
}

func TestRecoveryEnvelopeExportsOnlyCapturedPrefix(t *testing.T) {
	if unsafe.Sizeof(apiRecoveryKey{}) != 16 || unsafe.Offsetof(apiRecoveryKey{}.CPU) != 8 {
		t.Fatal("recovery key differs from BPF ABI")
	}
	raw := make([]byte, eventsHdrSize+commHdrSize+64)
	binary.LittleEndian.PutUint32(raw[:4], 1)
	event := (*CNetEventComm)(unsafe.Pointer(&raw[eventsHdrSize]))
	event.rec.num = 1
	event.rec.bytes = 3
	copy(raw[eventsHdrSize+commHdrSize:], "abc")
	for i := eventsHdrSize + commHdrSize + 3; i < len(raw); i++ {
		raw[i] = 255
	}
	n, err := apiRecoveryEventSize(raw)
	if err != nil || n != eventsHdrSize+commHdrSize+3 || string(raw[n-3:n]) != "abc" {
		t.Fatal("exported unused scratch tail", n, err)
	}
	event.rec.bytes = uint32(len(raw))
	if _, err := apiRecoveryEventSize(raw); err == nil {
		t.Fatal("oversized envelope accepted")
	}
}
