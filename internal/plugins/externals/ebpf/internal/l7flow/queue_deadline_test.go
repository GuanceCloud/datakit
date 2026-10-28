//go:build linux

package l7flow

import (
	"encoding/binary"
	"testing"
	"time"
	"unsafe"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
)

func TestPerfBatchArrivalPrecedesAsyncProcessing(t *testing.T) {
	queue := make(chan connWatcherTask, 2)
	watcher := &ConnWatcher{eventQueues: []chan connWatcherTask{queue}}
	tracer := &Tracer{connWatcher: watcher, selfPid: 1}
	raw := make([]byte, eventsHdrSize+2*commHdrSize)
	binary.LittleEndian.PutUint32(raw, 2)
	for i := 0; i < 2; i++ {
		hdr := (*CNetEventComm)(unsafe.Pointer(&raw[eventsHdrSize+i*commHdrSize]))
		hdr.meta.flags = 4
		hdr.meta.sk_inf.conn.pid = 2
	}
	before := time.Now()
	tracer.PerfEventHandle(0, raw, nil, nil)
	first, second := (<-queue).netdata, (<-queue).netdata
	defer putNetwrkData(first)
	defer putNetwrkData(second)
	if first.QueuedAt.Before(before) || first.QueuedAt.After(time.Now()) || !first.QueuedAt.Equal(second.QueuedAt) {
		t.Fatal("batch did not stamp arrival before handing events to async workers")
	}
}

func TestTruncatedSyscallDoesNotWaitForPacketCapture(t *testing.T) {
	q := dataQueue{}
	first := &comm.NetwrkData{Timeline: true, WireSeq: true, Fn: comm.FnSysWrite,
		WireBase: [2]uint32{0, 100}, TCPSeq: 100, FnCallSize: 4096,
		Payload: []byte("POST / HTTP/1.1\r\n"), SourceSeq: 1, TSTail: 1}
	if got := q.Queue(first); len(got) != 0 {
		t.Fatal("ordering window bypassed")
	}
	q.gapSince = time.Now().Add(-queueGapWait)
	got := q.Queue(nil)
	defer func() {
		for _, d := range got {
			putNetwrkData(d)
		}
	}()
	if len(got) != 1 || len(q.li) != 0 || q.bufferedBytes() != 0 || got[0].Gap {
		t.Fatalf("truncated syscall waited for a second data source: drained=%d pending=%d", len(got), len(q.li))
	}
	if q.nextSeq[1] != 100+4096 {
		t.Fatal("ordering used captured prefix instead of completed I/O bytes")
	}
}

func TestWireReorderWaitIncludesTransportRecovery(t *testing.T) {
	var q dataQueue
	base := [2]uint32{0, 100}
	later := &comm.NetwrkData{Timeline: true, WireSeq: true, WireBase: base,
		Fn: comm.FnSysWrite, TCPSeq: 228, FnCallSize: 128,
		Payload: make([]byte, 128), CaptureSize: 128, SourceCPU: 0, SourceSeq: 2, TSTail: 300,
		QueuedAt: time.Now().Add(-apiRecoveryGapWait - apiRecoveryPollInterval)}
	earlier := &comm.NetwrkData{Timeline: true, WireSeq: true, WireBase: base,
		Fn: comm.FnSysWrite, TCPSeq: 100, FnCallSize: 128,
		Payload: make([]byte, 128), CaptureSize: 128, SourceCPU: 3, SourceSeq: 1, TSTail: 200}
	defer putNetwrkData(later)
	defer putNetwrkData(earlier)
	q.Queue(later)
	q.gapSince = time.Now().Add(-queueGapWait)
	if got := q.Queue(nil); len(got) != 0 {
		t.Fatal("L7 declared a byte gap while the preceding CPU's recovery deadline and poll were still in flight")
	}
	got := q.Queue(earlier)
	if len(got) != 2 || got[0] != earlier || got[1] != later || got[0].Gap || got[1].Gap {
		t.Fatalf("cross-CPU recovered range was not conserved: records=%d pending=%d", len(got), len(q.li))
	}
	if q.bufferedBytes() != 0 {
		t.Fatal("recovered records retained queue memory")
	}
}
