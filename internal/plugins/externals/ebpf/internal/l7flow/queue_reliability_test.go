//go:build linux

package l7flow

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/protodec"
)

func TestSequenceGapTimeoutIsExplicit(t *testing.T) {
	var q dataQueue
	q.Queue(&comm.NetwrkData{Index: 2})
	q.gapSince = time.Now().Add(-time.Second)
	got := q.Queue(nil)
	if len(got) != 1 || !got[0].Gap {
		t.Fatalf("missing gap signal: %+v", got)
	}
}
func TestSequenceDuplicateCannotPinQueue(t *testing.T) {
	var q dataQueue
	q.Queue(&comm.NetwrkData{Index: 1})
	q.Queue(&comm.NetwrkData{Index: 1})
	got := q.Queue(&comm.NetwrkData{Index: 2})
	if len(got) != 1 || len(q.li) != 0 {
		t.Fatal("duplicate pinned queue")
	}
}

func TestTimelineCloseWaitsForOtherCPURing(t *testing.T) {
	var q dataQueue
	closeEvent := &comm.NetwrkData{Timeline: true, SourceCPU: 3, SourceSeq: 7, TSTail: 300, Fn: comm.FnSysClose}
	if len(q.Queue(closeEvent)) != 0 {
		t.Fatal("close bypassed cross-CPU reorder window")
	}
	q.Queue(&comm.NetwrkData{Timeline: true, SourceCPU: 1, SourceSeq: 9, TSTail: 100})
	q.Queue(&comm.NetwrkData{Timeline: true, SourceCPU: 2, SourceSeq: 1, TSTail: 200})
	q.gapSince = time.Now().Add(-time.Second)
	got := q.Queue(nil)
	if len(got) != 3 || got[0].TSTail != 100 || got[1].TSTail != 200 || got[2].Fn != comm.FnSysClose || got[0].Gap || got[1].Gap {
		t.Fatalf("CPU completion merge: %+v", got)
	}
	for _, d := range got {
		putNetwrkData(d)
	}
}

func TestMemoryBudgetReleasesAndRetiredPipeCannotReadmit(t *testing.T) {
	var budget atomic.Int64
	budget.Store(flowPipeMemoryLimit - 512)
	pipe := &FlowPipe{budget: &budget, memoryBytes: flowPipeBaseBytes, detectPrefix: [2][]byte{make([]byte, 4096)}}
	baseline := budget.Load() - flowPipeBaseBytes
	if pipe.reconcileMemoryBudget() || pipe.Decoder != nil || pipe.detectPrefix[0] != nil {
		t.Fatal("state exceeded global budget")
	}
	pipe.releaseQueuedData("test")
	if budget.Load() != baseline {
		t.Fatal("state budget leaked")
	}
	trace := &NetTrace{}
	data := &comm.NetwrkData{Payload: []byte("GET / HTTP/1.1\r\n\r\n"), Fn: comm.FnSysWrite, Index: 1}
	trace.processPipe(1, pipe, data)
	if budget.Load() != baseline || len(pipe.sort.li) != 0 {
		t.Fatal("retired pipe admitted another record")
	}
}
func TestCaptureLossRejectsOldQueuedResponse(t *testing.T) {
	trace := &NetTrace{protoSet: &protodec.ProtoSet{}, currentLoss: func() uint64 { return 1 }}
	pipe := &FlowPipe{}
	for i, p := range []string{"GET / HTTP/1.1\r\n\r\n", "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n"} {
		fn := comm.FnSysWrite
		if i == 1 {
			fn = comm.FnSysRead
		}
		pipe.sort.Queue(&comm.NetwrkData{Timeline: true, Payload: []byte(p), FnCallSize: len(p), Fn: fn, SourceCPU: i, SourceSeq: 1, TSTail: uint64(i + 10)})
	}
	pipe.sort.gapSince = time.Now().Add(-time.Second)
	result, _ := trace.processPipe(1, pipe, nil)
	if result != nil || pipe.Decoder != nil || len(pipe.detectRecords) != 0 {
		t.Fatal("paired records from before unknown loss")
	}
}

func TestKernelLossInvalidatesAcrossCPUsWithoutSourceGap(t *testing.T) {
	tracer := &Tracer{}
	epoch, current := tracer.observeSource(0, 1, 0)
	if epoch != 0 || !current {
		t.Fatal("initial source")
	}
	epoch, current = tracer.observeSource(1, 1, 7)
	if epoch != 1 || !current {
		t.Fatal("kernel admission failure did not invalidate streams")
	}
	// CPU 0's older ring can arrive after CPU 1 observes the failure. Its
	// sequence is continuous, but its bytes must not recreate stale requests.
	epoch, current = tracer.observeSource(0, 2, 0)
	if epoch != 1 || current {
		t.Fatal("old cross-CPU event survived kernel loss")
	}
	epoch, current = tracer.observeSource(0, 3, 7)
	if epoch != 1 || !current {
		t.Fatal("stream failed to recover")
	}
	tracer.observeKernelLoss(8)
	epoch, current = tracer.observeSource(1, 2, 7)
	if epoch != 2 || current {
		t.Fatal("polling did not invalidate an idle source")
	}
	epoch, current = tracer.observeSource(1, 3, 8)
	if epoch != 2 || !current {
		t.Fatal("same generation invalidated twice")
	}
}

func TestShutdownDrainsCompletedHTTPInReorderQueue(t *testing.T) {
	protodec.Init()
	ctx, cancel := context.WithCancel(context.Background())
	tracer := newTracer(ctx, &apiTracerConfig{protos: map[protodec.L7Protocol]struct{}{protodec.ProtoHTTP: {}}, selfPid: -1})
	id := CUniID{id: 1, ktime: 1}
	for i, payload := range []string{"GET /last HTTP/1.1\r\nHost: example\r\n\r\n", "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n"} {
		fn := comm.FnSysWrite
		if i == 1 {
			fn = comm.FnSysRead
		}
		tracer.connWatcher.handle(time.Now().UnixNano(), id, &comm.NetwrkData{Timeline: true, SourceCPU: 0, SourceSeq: uint64(i + 1), Conn: comm.ConnectionInfo{Saddr: [4]uint32{0, 0, 0, 0x0100170a}, Daddr: [4]uint32{0, 0, 0, 0x0200170a}, Sport: 12345, Dport: 80}, Fn: fn, Payload: []byte(payload), CaptureSize: len(payload), FnCallSize: len(payload), TS: uint64(100 + i*100), TSTail: uint64(101 + i*100)})
	}
	cancel()
	tracer.connWatcher.finish()
	pts := tracer.aggPool[protodec.ProtoHTTP].Export(nil, nil)
	if len(pts) != 1 || pts[0].Get("count") != int64(1) {
		t.Fatalf("last completed request lost: %v", pts)
	}
	if tracer.connWatcher.trace.stateBytes.Load() != 0 {
		t.Fatal("shutdown parser state retained")
	}
}

func TestAccuracyAuditLossOnCloseCannotCompletePartialHTTP(t *testing.T) {
	req := "GET /partial HTTP/1.1\r\nHost: example\r\n\r\n"
	resp := "HTTP/1.1 200 OK\r\nConnection: close\r\n\r\npartial"
	proto, dec, ok := protodec.HTTPProtoDetect([]byte(req), len(req))
	if !ok {
		t.Fatal("fixture could not detect HTTP")
	}
	dec.Decode(comm.NICDEgress, &comm.NetwrkData{Payload: []byte(req), FnCallSize: len(req), CaptureSize: len(req), TS: 10, TSTail: 11}, 10, nil)
	dec.Decode(comm.NICDIngress, &comm.NetwrkData{Payload: []byte(resp), FnCallSize: len(resp), CaptureSize: len(resp), TS: 20, TSTail: 21}, 20, nil)
	if got := dec.Export(false); len(got) != 0 {
		t.Fatal("fixture response completed before close")
	}
	pipe := &FlowPipe{Decoder: dec, Proto: proto}
	trace := &NetTrace{currentLoss: func() uint64 { return 1 }, enabledProto: map[protodec.L7Protocol]struct{}{protodec.ProtoHTTP: {}}}
	pipe.sort.Queue(&comm.NetwrkData{Fn: comm.FnSysClose, Timeline: true, TSTail: 30, SourceSeq: 1, LossEpoch: 1, Gap: true})
	pipe.sort.gapSince = time.Now().Add(-time.Second)
	result, closed := trace.processPipe(30, pipe, nil)
	if !closed {
		t.Fatal("fixture close did not drain")
	}
	if result != nil {
		t.Fatalf("capture loss finalized partial close-delimited HTTP: exported=%d route=%q status=%q", len(result.protoData), result.protoData[0].PointFields().Get(comm.FieldHTTPRoute).GetS(), result.protoData[0].PointFields().Get(comm.FieldHTTPStatusCode).GetS())
	}
}

func TestAccuracyAuditCompletionTimeCannotOrderSharedSocketWrites(t *testing.T) {
	first := "GET /first HTTP/1.1\r\nHost: example\r\n\r\n"
	second := "GET /second HTTP/1.1\r\nHost: example\r\n\r\n"
	proto, dec, ok := protodec.HTTPProtoDetect([]byte(first), len(first))
	if !ok {
		t.Fatal("fixture detection")
	}
	pipe := &FlowPipe{Decoder: dec, Proto: proto}
	trace := &NetTrace{enabledProto: map[protodec.L7Protocol]struct{}{protodec.ProtoHTTP: {}}}
	// /first entered and placed bytes into TCP first, then was descheduled
	// after socket unlock. /second exited sooner on another CPU.
	events := []*comm.NetwrkData{
		{Fn: comm.FnSysWrite, Payload: []byte(first), TS: 10, TSTail: 30, TCPSeq: 1000, SourceCPU: 0, SourceSeq: 1},
		{Fn: comm.FnSysWrite, Payload: []byte(second), TS: 20, TSTail: 25, TCPSeq: uint32(1000 + len(first)), SourceCPU: 1, SourceSeq: 1},
		{Fn: comm.FnSysRead, Payload: []byte("HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\nHTTP/1.1 404 Not Found\r\nContent-Length: 0\r\n\r\n"), TS: 40, TSTail: 45, TCPSeq: 9000, SourceCPU: 1, SourceSeq: 2},
	}
	for _, e := range events {
		e.Timeline = true
		e.WireSeq = true
		e.WireBase = [2]uint32{9000, 1000}
		e.FnCallSize = len(e.Payload)
		e.CaptureSize = len(e.Payload)
		pipe.sort.Queue(e)
	}
	pipe.sort.gapSince = time.Now().Add(-time.Second)
	result, _ := trace.processPipe(50, pipe, nil)
	if result == nil || len(result.protoData) != 2 {
		t.Fatalf("fixture did not export two responses: %+v", result)
	}
	routes := []string{result.protoData[0].PointFields().Get(comm.FieldHTTPRoute).GetS(), result.protoData[1].PointFields().Get(comm.FieldHTTPRoute).GetS()}
	statuses := []string{result.protoData[0].PointFields().Get(comm.FieldHTTPStatusCode).GetS(), result.protoData[1].PointFields().Get(comm.FieldHTTPStatusCode).GetS()}
	if routes[0] != "/first" || routes[1] != "/second" {
		t.Fatalf("completion order swapped HTTP attribution: routes=%v statuses=%v; wire order expected /first=200 /second=404", routes, statuses)
	}
}

func TestAccuracyAuditLaterGapPreservesAlreadyCompletedHTTP(t *testing.T) {
	protodec.Init()
	req := "GET /completed HTTP/1.1\r\nHost: example\r\n\r\n"
	proto, dec, ok := protodec.HTTPProtoDetect([]byte(req), len(req))
	if !ok {
		t.Fatal("fixture detection")
	}
	pipe := &FlowPipe{Decoder: dec, Proto: proto}
	trace := &NetTrace{protoSet: &protodec.ProtoSet{}, enabledProto: map[protodec.L7Protocol]struct{}{protodec.ProtoHTTP: {}}}
	payloads := []string{req, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n", "GET /after-gap HTTP/1.1\r\nHost: example\r\n\r\n"}
	for i, payload := range payloads {
		fn := comm.FnSysWrite
		if i == 1 {
			fn = comm.FnSysRead
		}
		event := &comm.NetwrkData{Fn: fn, Payload: []byte(payload), FnCallSize: len(payload), CaptureSize: len(payload), Timeline: true, SourceSeq: uint64(i + 1), TS: uint64(10 + i*10), TSTail: uint64(11 + i*10)}
		if i == 2 {
			event.GapCount = 1
		}
		pipe.sort.Queue(event)
	}
	pipe.sort.gapSince = time.Now().Add(-time.Second)
	result, _ := trace.processPipe(50, pipe, nil)
	if result == nil || len(result.protoData) != 1 || result.protoData[0].PointFields().Get(comm.FieldHTTPRoute).GetS() != "/completed" {
		n := 0
		if result != nil {
			n = len(result.protoData)
		}
		t.Fatalf("later known connection gap discarded earlier complete HTTP transaction: exported=%d expected=/completed 200", n)
	}
}

func TestVerifiedTCPRangesWrapAndRejectOverlap(t *testing.T) {
	var q dataQueue
	base := ^uint32(0) - 3
	first := &comm.NetwrkData{Timeline: true, WireSeq: true, WireBase: [2]uint32{0, base}, TCPSeq: base, Fn: comm.FnSysWrite, FnCallSize: 8, TSTail: 20, SourceSeq: 1}
	second := &comm.NetwrkData{Timeline: true, WireSeq: true, WireBase: first.WireBase, TCPSeq: 4, Fn: comm.FnSysWrite, FnCallSize: 4, TSTail: 10, SourceSeq: 2}
	q.Queue(second)
	q.Queue(first)
	q.gapSince = time.Now().Add(-time.Second)
	got := q.Queue(nil)
	if len(got) != 2 || got[0] != first || got[1] != second || got[0].Gap || got[1].Gap {
		t.Fatalf("wrapped stream was reordered or gapped: %+v", got)
	}
	for _, d := range got {
		putNetwrkData(d)
	}
	overlap := &comm.NetwrkData{Timeline: true, WireSeq: true, TCPSeq: 6, Fn: comm.FnSysWrite, FnCallSize: 4, Payload: []byte("GET "), CaptureSize: 4, TSTail: 30, SourceSeq: 3}
	q.Queue(overlap)
	q.gapSince = time.Now().Add(-time.Second)
	got = q.Queue(nil)
	if len(got) != 1 || !got[0].Gap || len(got[0].Payload) != 0 {
		t.Fatal("overlapping bytes were admitted as a fresh frame")
	}
	putNetwrkData(got[0])
}

func TestVerifiedTCPFirstMissingRangeIsGap(t *testing.T) {
	var q dataQueue
	q.Queue(&comm.NetwrkData{Timeline: true, WireSeq: true, WireBase: [2]uint32{100, 1000}, TCPSeq: 105, Fn: comm.FnSysRead, FnCallSize: 5, SourceSeq: 1})
	q.gapSince = time.Now().Add(-time.Second)
	if got := q.Queue(nil); len(got) != 0 {
		t.Fatal("verified gap was declared before waiting for the missing range")
	}
	q.li[0].QueuedAt = time.Now().Add(-wireGapWait - time.Second)
	got := q.Queue(nil)
	if len(got) != 1 || !got[0].Gap {
		t.Fatal("missing first receive range went undetected")
	}
	putNetwrkData(got[0])
}

func TestUnknownGapCannotPairNewRequestWithOldResponse(t *testing.T) {
	protodec.Init()
	req := "GET /before HTTP/1.1\r\nHost: example\r\n\r\n"
	proto, dec, ok := protodec.HTTPProtoDetect([]byte(req), len(req))
	if !ok {
		t.Fatal("fixture")
	}
	pipe := &FlowPipe{Proto: proto, Decoder: dec}
	trace := &NetTrace{protoSet: &protodec.ProtoSet{}, enabledProto: map[protodec.L7Protocol]struct{}{protodec.ProtoHTTP: {}}}
	events := []*comm.NetwrkData{{Fn: comm.FnSysWrite, Payload: []byte(req)}, {Fn: comm.FnSysWrite, Gap: true, Payload: []byte("GET /after HTTP/1.1\r\nHost: example\r\n\r\n")}, {Fn: comm.FnSysRead, Payload: []byte("HTTP/1.1 404 OldResponse\r\nContent-Length: 0\r\n\r\n")}}
	for i, d := range events {
		d.Index = uint64(i + 1)
		d.FnCallSize = len(d.Payload)
		d.CaptureSize = len(d.Payload)
		result, _ := trace.processPipe(int64(i+1), pipe, d)
		if result != nil {
			t.Fatal("fabricated request/response pair across missing bytes")
		}
	}
	if !pipe.desynchronized {
		t.Fatal("ambiguous stream resumed pairing")
	}
}

func TestBusyTCPStreamKeepsCrossCPUReorderWindow(t *testing.T) {
	var q dataQueue
	for i := 0; i < queueWindow+4; i++ {
		if got := q.Queue(&comm.NetwrkData{Timeline: true, SourceSeq: uint64(i + 1), TSTail: uint64(i + 1)}); len(got) > 0 {
			t.Fatal("busy stream bypassed the cross-CPU wait")
		}
	}
	q.gapSince = time.Now().Add(-time.Second)
	for _, d := range q.Queue(nil) {
		putNetwrkData(d)
	}
}

func TestFirstRecordCannotReviveSocketBornBeforeUnknownLoss(t *testing.T) {
	trace := &NetTrace{currentLossBoundary: func() uint64 { return 100 }}
	old := trace.getOrCreatePipe(1, CUniID{id: 1, ktime: 99}, &comm.NetwrkData{LossEpoch: 5, Fn: comm.FnSysWrite})
	fresh := trace.getOrCreatePipe(1, CUniID{id: 2, ktime: 101}, &comm.NetwrkData{LossEpoch: 5, Fn: comm.FnSysWrite})
	if old == nil || fresh == nil || !old.desynchronized || fresh.desynchronized {
		t.Fatal("loss boundary failed to distinguish old and new streams")
	}
	old.releaseQueuedData("test")
	fresh.releaseQueuedData("test")
}

func TestKnownAsyncQueueLossOnlyQuarantinesItsSocket(t *testing.T) {
	trace := &NetTrace{}
	id := CUniID{id: 1, ktime: 1}
	other := CUniID{id: 2, ktime: 2}
	metadata := &comm.NetwrkData{Fn: comm.FnSysWrite}
	affected := trace.getOrCreatePipe(1, id, metadata)
	healthy := trace.getOrCreatePipe(1, other, metadata)
	watcher := &ConnWatcher{trace: trace, eventQueues: []chan connWatcherTask{make(chan connWatcherTask, 1)}}
	watcher.eventQueues[0] <- connWatcherTask{}
	watcher.handle(2, id, &comm.NetwrkData{Fn: comm.FnSysRead, Timeline: true})
	if !affected.admissionLost.Load() || healthy.admissionLost.Load() || healthy.desynchronized || watcher.lossEpoch.Load() != 0 {
		t.Fatal("known async loss invalidated unrelated sockets")
	}
	affected.releaseQueuedData("test")
	healthy.releaseQueuedData("test")
}

func TestStaleGapCloseStillReclaimsQuarantinedSocket(t *testing.T) {
	pipe := &FlowPipe{lastGapCount: 2, desynchronized: true}
	pipe.sort.Queue(&comm.NetwrkData{Fn: comm.FnSysClose, Timeline: true, GapCount: 1})
	pipe.sort.gapSince = time.Now().Add(-time.Second)
	result, closed := (&NetTrace{}).processPipe(1, pipe, nil)
	if result != nil || !closed {
		t.Fatal("stale metadata prevented final socket reclamation")
	}
}

func TestCloseTimestampDoesNotInvalidateVerifiedBytes(t *testing.T) {
	var q dataQueue
	q.Queue(&comm.NetwrkData{Fn: comm.FnSysClose, Timeline: true, TSTail: 20, SourceSeq: 2})
	q.Queue(&comm.NetwrkData{Fn: comm.FnSysWrite, Timeline: true, WireSeq: true,
		WireBase: [2]uint32{0, 100}, TCPSeq: 100, FnCallSize: 5, TSTail: 30, SourceSeq: 1})
	q.gapSince = time.Now().Add(-time.Second)
	got := q.Queue(nil)
	if len(got) != 2 || got[0].Fn != comm.FnSysWrite || got[1].Fn != comm.FnSysClose || got[1].Gap {
		t.Fatal("close notification invalidated bytes captured before socket unlock")
	}
	for _, d := range got {
		putNetwrkData(d)
	}
}

func TestMissingProtocolStartCannotResumeAtLaterHTTP(t *testing.T) {
	protodec.Init()
	filter := &protoKernelFilter{keySk: make(chan protocolFilterKey, 1)}
	pipe := &FlowPipe{identity: CUniID{id: 1, ktime: 2}}
	trace := &NetTrace{protoSet: protodec.SubProtoSet(protodec.ProtoHTTP), protocolFilter: filter,
		enabledProto: map[protodec.L7Protocol]struct{}{protodec.ProtoHTTP: {}}}
	events := []*comm.NetwrkData{
		{Fn: comm.FnSysSendfile, FnCallSize: 50},
		{Fn: comm.FnSysWrite, Payload: []byte("GET /later HTTP/1.1\r\nHost: example\r\n\r\n")},
		{Fn: comm.FnSysRead, Payload: []byte("HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")},
	}
	for i, d := range events {
		d.Index, d.SockPtr = uint64(i+1), 123
		if len(d.Payload) > 0 {
			d.FnCallSize, d.CaptureSize = len(d.Payload), len(d.Payload)
		}
		if result, _ := trace.processPipe(int64(i+1), pipe, d); result != nil {
			t.Fatal("incomplete protocol stream produced a request/response pair")
		}
	}
	if !pipe.desynchronized || len(filter.keySk) != 1 {
		t.Fatal("uncaptured start was not quarantined and filtered")
	}
	key := <-filter.keySk
	if key.Socket != 123 || key.Identity != pipe.identity {
		t.Fatal("filter lost socket generation")
	}
}

func TestSlowTLSHandshakeDoesNotFilterLaterPlaintext(t *testing.T) {
	protodec.Init()
	filter := &protoKernelFilter{keySk: make(chan protocolFilterKey, 1)}
	pipe := &FlowPipe{}
	trace := &NetTrace{protoSet: protodec.SubProtoSet(protodec.ProtoHTTP), protocolFilter: filter,
		enabledProto: map[protodec.L7Protocol]struct{}{protodec.ProtoHTTP: {}}}
	ciphertext := &comm.NetwrkData{Index: 1, Fn: comm.FnSysWrite, FnCallSize: 1000,
		Payload: []byte{22, 3, 3, 3, 227}, CaptureSize: 5, SockPtr: 123}
	if result, _ := trace.processPipe(1, pipe, ciphertext); result != nil || pipe.desynchronized || !pipe.wireTLS || len(filter.keySk) != 0 {
		t.Fatal("ciphertext prefix capture prevented future TLS plaintext")
	}
	request := "GET /tls-after-handshake HTTP/1.1\r\nHost: example\r\n\r\n"
	response := "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n"
	trace.processPipe(2, pipe, &comm.NetwrkData{Index: 2, Fn: comm.FnSSLWrite, Payload: []byte(request), CaptureSize: len(request), FnCallSize: len(request)})
	result, _ := trace.processPipe(3, pipe, &comm.NetwrkData{Index: 3, Fn: comm.FnSSLRead, Payload: []byte(response), CaptureSize: len(response), FnCallSize: len(response)})
	if result == nil || len(result.protoData) != 1 || result.protoData[0].PointFields().Get(comm.FieldHTTPRoute).GetS() != "/tls-after-handshake" {
		t.Fatal("slow handshake lost the completed plaintext HTTP request")
	}
}

func TestTLSControlCiphertextCannotGapPlaintextStream(t *testing.T) {
	protodec.Init()
	pipe := &FlowPipe{}
	trace := &NetTrace{protoSet: protodec.SubProtoSet(protodec.ProtoHTTP),
		enabledProto: map[protodec.L7Protocol]struct{}{protodec.ProtoHTTP: {}}}
	trace.processPipe(1, pipe, &comm.NetwrkData{Fn: comm.FnSysWrite, Timeline: true,
		WireSeq: true, WireBase: [2]uint32{0, 100}, TCPSeq: 100, FnCallSize: 5,
		Payload: []byte{22, 3, 3, 0, 10}, SourceSeq: 1, TSTail: 1})
	request := "GET /plaintext HTTP/1.1\r\nHost: example\r\n\r\n"
	response := "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n"
	for i, fn := range []comm.FnID{comm.FnSSLWrite, comm.FnSSLRead, comm.FnSysWrite, comm.FnSSLWrite, comm.FnSSLRead} {
		payload := request
		if fn == comm.FnSSLRead {
			payload = response
		}
		d := &comm.NetwrkData{Fn: fn, Timeline: true, SourceSeq: uint64(i + 2),
			TSTail: uint64(i + 2), Payload: []byte(payload), FnCallSize: len(payload), CaptureSize: len(payload)}
		if fn == comm.FnSysWrite {
			d.WireSeq, d.TCPSeq, d.WireBase = true, 500, [2]uint32{0, 100}
		}
		trace.processPipe(int64(i+2), pipe, d)
	}
	pipe.sort.gapSince = time.Now().Add(-time.Second)
	result, _ := trace.processPipe(10, pipe, nil)
	if result == nil || len(result.protoData) != 2 || pipe.desynchronized {
		t.Fatal("TLS control ciphertext corrupted the independent plaintext stream")
	}
}

func TestVerifiedRangeArrivingAfterBatchWindowIsNotLost(t *testing.T) {
	var q dataQueue
	base := [2]uint32{100, 1000}
	later := &comm.NetwrkData{Fn: comm.FnSysWrite, Timeline: true, WireSeq: true,
		WireBase: base, TCPSeq: 1005, FnCallSize: 5, TSTail: 20, SourceCPU: 1, SourceSeq: 1}
	q.Queue(later)
	q.gapSince = time.Now().Add(-time.Second)
	if got := q.Queue(nil); len(got) != 0 {
		t.Fatal("late CPU span was skipped after only the batch window")
	}
	earlier := &comm.NetwrkData{Fn: comm.FnSysWrite, Timeline: true, WireSeq: true,
		WireBase: base, TCPSeq: 1000, FnCallSize: 5, TSTail: 10, SourceCPU: 0, SourceSeq: 1}
	got := q.Queue(earlier)
	if len(got) != 2 || got[0] != earlier || got[1] != later || got[0].Gap || got[1].Gap {
		t.Fatal("verified delayed range was not rejoined in byte order")
	}
	for _, d := range got {
		putNetwrkData(d)
	}
}

func TestVerifiedBurstDoesNotRetainFullReorderWindow(t *testing.T) {
	queue := dataQueue{}
	var result []*comm.NetwrkData
	for i := 0; i < queueWindow; i++ {
		data := &comm.NetwrkData{Timeline: true, WireSeq: true, Fn: comm.FnSysWrite, TCPSeq: uint32(100 + i), WireBase: [2]uint32{0, 100}, FnCallSize: 1, CaptureSize: 1, Payload: []byte("x"), TSTail: uint64(i + 1), SourceSeq: uint64(i + 1)}
		result = queue.Queue(data)
	}
	if len(result) != queueWindow || len(queue.li) != 0 {
		t.Fatalf("verified burst remained queued: drained=%d pending=%d", len(result), len(queue.li))
	}
	for _, data := range result {
		if data.Gap {
			t.Fatal("contiguous burst produced a gap")
		}
	}
}

func TestQueueMemoryTracksDrainTLSAndTruncatedPayload(t *testing.T) {
	q := dataQueue{}
	first := &comm.NetwrkData{Timeline: true, WireSeq: true, Fn: comm.FnSysWrite, TCPSeq: 100, WireBase: [2]uint32{200, 100}, FnCallSize: 4, Payload: make([]byte, 1, 8), SourceSeq: 1, TSTail: 1}
	q.Queue(first)
	if got := q.bufferedBytes(); got != ownedNetworkDataBytes+8 {
		t.Fatalf("queue ownership=%d", got)
	}
	q.gapSince = time.Now().Add(-time.Second)
	drained := q.Queue(nil)
	if len(drained) != 1 || q.bufferedBytes() != 0 {
		t.Fatalf("truncated drain retained bytes: %d, records %d", q.bufferedBytes(), len(drained))
	}
	for _, d := range drained {
		putNetwrkData(d)
	}
	q.Queue(&comm.NetwrkData{Timeline: true, Fn: comm.FnSysWrite, Payload: make([]byte, 1, 32), SourceSeq: 2, TSTail: 2})
	q.Queue(&comm.NetwrkData{Timeline: true, Fn: comm.FnSSLWrite, Payload: make([]byte, 1, 16), SourceSeq: 3, TSTail: 3})
	q.beginTLS()
	if q.bufferedBytes() != ownedNetworkDataBytes+16 {
		t.Fatalf("TLS ownership=%d", q.bufferedBytes())
	}
	q.finishing = true
	for _, d := range q.Queue(nil) {
		putNetwrkData(d)
	}
	if q.bufferedBytes() != 0 {
		t.Fatal("TLS drain leaked owned bytes")
	}
}

func TestQueueMemoryDuplicateAndGapWait(t *testing.T) {
	q := dataQueue{}
	for _, seq := range []uint64{1, 1, 2} {
		q.Queue(&comm.NetwrkData{Timeline: true, WireSeq: true, Fn: comm.FnSysWrite, TCPSeq: uint32(seq * 10), WireBase: [2]uint32{0, 10}, FnCallSize: 10, Payload: make([]byte, 10, 32), SourceSeq: seq, TSTail: seq})
	}
	if got := q.bufferedBytes(); got != 2*(ownedNetworkDataBytes+32) {
		t.Fatalf("duplicate bytes=%d", got)
	}
	q.gapSince = time.Now().Add(-time.Second)
	for _, d := range q.Queue(nil) {
		putNetwrkData(d)
	}
	if q.bufferedBytes() != 0 {
		t.Fatal("contiguous queue drain leaked")
	}
	q.Queue(&comm.NetwrkData{Timeline: true, WireSeq: true, Fn: comm.FnSysWrite, TCPSeq: 40, FnCallSize: 10, Payload: make([]byte, 10, 64), SourceSeq: 3, TSTail: 3})
	q.gapSince = time.Now().Add(-time.Second)
	if len(q.Queue(nil)) != 0 || q.bufferedBytes() != ownedNetworkDataBytes+64 {
		t.Fatal("gap-wait ownership lost")
	}
	q.finishing = true
	for _, d := range q.Queue(nil) {
		putNetwrkData(d)
	}
	if q.bufferedBytes() != 0 {
		t.Fatal("forced gap drain leaked")
	}
}

func TestTraceByteAdmissionPrecedesFieldsAndIncludesPreviousWindow(t *testing.T) {
	conn := &comm.ConnectionInfo{ProcessName: "fixture", ServiceName: "service", TaskName: "worker"}
	data := func(path string) *protodec.ProtoData {
		return &protodec.ProtoData{HTTP: &protodec.HTTPTransaction{Method: "GET", Path: path, Status: 200}, L7Proto: protodec.ProtoHTTP, Direction: comm.DOut}
	}
	watcher := &ConnWatcher{trace: &NetTrace{}, tracePointLimit: 100, traceByteLimit: traceTransactionBytes(data("/"), conn)}
	huge := data(strings.Repeat("x", 1<<20))
	watcher.buildTracePoints([]*protodec.ProtoData{huge}, conn)
	if huge.KVs != nil || len(watcher.trace.ptsCur) != 0 {
		t.Fatal("oversize detail constructed fields before byte admission")
	}
	watcher.buildTracePoints([]*protodec.ProtoData{data("/")}, conn)
	if len(watcher.trace.ptsCur) != 1 {
		t.Fatal("small trace was not accepted")
	}
	watcher.rotateTracePoints()
	next := data("/")
	watcher.buildTracePoints([]*protodec.ProtoData{next}, conn)
	if next.KVs != nil || len(watcher.trace.ptsCur) != 0 {
		t.Fatal("previous trace window did not count against byte budget")
	}
	watcher.ptsMu.Lock()
	if watcher.traceBytesLocked() > watcher.traceBudgetLimit() || watcher.traceBuildingBytes != 0 {
		t.Fatal("trace byte reservation leaked")
	}
	watcher.ptsMu.Unlock()
}

// A read can return before the sendfile/write that produced its request. The
// fixture deliberately reads response headers one byte at a time.
func TestProtocolDetectionPreservesFragmentedResponseBeforeRequest(t *testing.T) {
	protodec.Init()
	trace := &NetTrace{protoSet: protodec.SubProtoSet(protodec.ProtoHTTP), enabledProto: map[protodec.L7Protocol]struct{}{protodec.ProtoHTTP: {}}}
	pipe := &FlowPipe{}
	var got []*protodec.ProtoData
	collect := func(force bool) {
		if pipe.Decoder != nil {
			got = append(got, pipe.Decoder.Export(force)...)
		}
	}
	feed := func(fn comm.FnID, payload string, start, end uint64) {
		data := &comm.NetwrkData{Fn: fn, Payload: []byte(payload), FnCallSize: len(payload), TS: start, TSTail: end}
		if pipe.Decoder != nil {
			pipe.Decoder.Decode(comm.FnInOut(fn), data, int64(end), nil)
			collect(false)
		} else {
			trace.detectProtocol(pipe, data, comm.FnInOut(fn), int64(end), collect, func() { t.Fatal("continuous stream reset") })
		}
	}
	response := "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n"
	for i := range response {
		feed(comm.FnSysRead, response[i:i+1], uint64(100+i), uint64(101+i))
	}
	if len(got) != 0 {
		t.Fatal("response without observed request was reported")
	}
	request := "GET /zerocopy-hidden HTTP/1.1\r\nHost: native.test\r\n\r\n"
	feed(comm.FnSysSendfile, request, 1, 300)
	collect(true)
	if len(got) != 1 || got[0].HTTP.Path != "/zerocopy-hidden" || got[0].HTTP.Status != 200 || got[0].HTTP.ReadBytes != int64(len(response)) || got[0].HTTP.WrittenBytes != int64(len(request)) {
		t.Fatalf("fragmented displaced response lost or mispaired: %+v", got)
	}
}

func TestProtocolDetectionKeepsBytewiseOptionsPrefix(t *testing.T) {
	protodec.Init()
	trace := &NetTrace{protoSet: protodec.SubProtoSet(protodec.ProtoHTTP), enabledProto: map[protodec.L7Protocol]struct{}{protodec.ProtoHTTP: {}}}
	pipe := &FlowPipe{}
	var got []*protodec.ProtoData
	collect := func(force bool) {
		if pipe.Decoder != nil {
			got = append(got, pipe.Decoder.Export(force)...)
		}
	}
	request := "OPTIONS /probe HTTP/1.1\r\nHost: native.test\r\n\r\n"
	for i := range request {
		data := &comm.NetwrkData{Fn: comm.FnSysWrite, Payload: []byte(request[i : i+1]), FnCallSize: 1, TS: uint64(i + 1), TSTail: uint64(i + 2)}
		if pipe.Decoder == nil {
			trace.detectProtocol(pipe, data, comm.NICDEgress, int64(i+1), collect, func() { t.Fatal("continuous request reset") })
		} else {
			pipe.Decoder.Decode(comm.NICDEgress, data, int64(i+1), nil)
		}
	}
	if pipe.Decoder == nil {
		t.Fatal("eight-record reset lost the nine-byte OPTIONS prefix")
	}
	response := "HTTP/1.1 204 No Content\r\n\r\n"
	pipe.Decoder.Decode(comm.NICDIngress, &comm.NetwrkData{Payload: []byte(response), FnCallSize: len(response), TS: 100, TSTail: 101}, 100, nil)
	collect(true)
	if len(got) != 1 || got[0].HTTP.Method != "OPTIONS" || got[0].HTTP.Path != "/probe" || got[0].HTTP.Status != 204 || got[0].HTTP.WrittenBytes != int64(len(request)) {
		t.Fatalf("bytewise OPTIONS lost or mispaired: %+v", got)
	}
}

func TestProtocolDetectionCannotRestartInsideOversizedUnknownStream(t *testing.T) {
	protodec.Init()
	trace := &NetTrace{protoSet: protodec.SubProtoSet(protodec.ProtoHTTP, protodec.ProtoRedis), enabledProto: map[protodec.L7Protocol]struct{}{protodec.ProtoHTTP: {}, protodec.ProtoRedis: {}}}
	pipe := &FlowPipe{}
	feed := func(payload string) {
		trace.detectProtocol(pipe, &comm.NetwrkData{Payload: []byte(payload), FnCallSize: len(payload), Fn: comm.FnSysWrite}, comm.NICDEgress, 1, func(bool) { t.Fatal("body produced a completed transaction") }, func() { t.Fatal("unexpected decoder reset") })
	}
	feed(strings.Repeat("?", 4096))
	feed("GET /body-looks-like-header HTTP/1.1\r\nHost: native.test\r\n\r\n")
	if pipe.Decoder != nil || pipe.detecTimes != maxDetec || len(pipe.detectRecords) != 0 || len(pipe.detectPrefix[0]) != 0 {
		t.Fatal("protocol detection restarted after discarding the stream prefix")
	}
}

func TestProtocolDetectionKeepsLargeRecoveredHTTPBody(t *testing.T) {
	protodec.Init()
	trace := &NetTrace{protoSet: protodec.SubProtoSet(protodec.ProtoHTTP), enabledProto: map[protodec.L7Protocol]struct{}{protodec.ProtoHTTP: {}}}
	pipe := &FlowPipe{}
	request := "POST /large-sendfile HTTP/1.1\r\nHost: native.test\r\nContent-Length: 8192\r\n\r\n" + strings.Repeat("a", 8192)
	trace.detectProtocol(pipe, &comm.NetwrkData{Payload: []byte(request), FnCallSize: len(request), Fn: comm.FnSysSendfile, TS: 1, TSTail: 2}, comm.NICDEgress, 1, func(bool) {}, func() { t.Fatal("large complete HTTP event reset") })
	if pipe.Decoder == nil {
		t.Fatal("complete HTTP header rejected because its body exceeds detection prefix budget")
	}
	response := "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n"
	pipe.Decoder.Decode(comm.NICDIngress, &comm.NetwrkData{Payload: []byte(response), FnCallSize: len(response), TS: 3, TSTail: 4}, 3, nil)
	got := pipe.Decoder.Export(true)
	if len(got) != 1 || got[0].HTTP.Path != "/large-sendfile" || got[0].HTTP.WrittenBytes != int64(len(request)) {
		t.Fatalf("large body dropped or miscounted: %+v", got)
	}
}

func BenchmarkProtocolDetectionLargeRecoveredHTTP(b *testing.B) {
	protodec.Init()
	trace := &NetTrace{protoSet: protodec.SubProtoSet(protodec.ProtoHTTP), enabledProto: map[protodec.L7Protocol]struct{}{protodec.ProtoHTTP: {}}}
	request := []byte("POST /upload HTTP/1.1\r\nHost: native.test\r\nContent-Length: 524288\r\n\r\n" + strings.Repeat("a", 524288))
	data := &comm.NetwrkData{Payload: request, FnCallSize: len(request), Fn: comm.FnSysSendfile, TS: 1, TSTail: 2}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		pipe := &FlowPipe{}
		trace.detectProtocol(pipe, data, comm.NICDEgress, 1, func(bool) {}, func() {})
		if pipe.Decoder == nil {
			b.Fatal("HTTP not detected")
		}
	}
}

func TestSourceSequenceHoleDoesNotInvalidateUnrelatedSockets(t *testing.T) {
	tracer := &Tracer{}
	tracer.observeSource(0, 1, 0)
	epoch, current := tracer.observeSource(0, 3, 0)
	if epoch != 0 || !current {
		t.Fatal("known source hole invalidated all sockets")
	}
	// A real unknown kernel loss still retains its cross-CPU safety boundary.
	epoch, current = tracer.observeSource(1, 1, 1)
	if epoch != 1 || !current {
		t.Fatal("unknown loss protection disabled")
	}
}

func TestFlowPipeContinuesAfterKnownHTTPBodyGap(t *testing.T) {
	protodec.Init()
	pipe := &FlowPipe{}
	pipe.sort.finishing = true
	trace := &NetTrace{protoSet: protodec.SubProtoSet(protodec.ProtoHTTP), enabledProto: map[protodec.L7Protocol]struct{}{protodec.ProtoHTTP: {}}}
	bases := [2]uint32{9000, 1000}
	positions := bases
	source := uint64(0)
	results := []*protodec.ProtoData{}
	send := func(fn comm.FnID, payload string, missing uint32) {
		source++
		dir := 0
		if fn == comm.FnSysWrite {
			dir = 1
		}
		positions[dir] += missing
		d := &comm.NetwrkData{Fn: fn, Timeline: true, WireSeq: true, WireBase: bases, TCPSeq: positions[dir], Payload: []byte(payload), CaptureSize: len(payload), FnCallSize: len(payload), SourceSeq: source, TS: source * 10, TSTail: source*10 + 1}
		positions[dir] += uint32(len(payload))
		result, _ := trace.processPipe(int64(source), pipe, d)
		for result != nil {
			results = append(results, result.protoData...)
			result = result.next
		}
	}
	send(comm.FnSysWrite, "GET /affected HTTP/1.1\r\n\r\n", 0)
	send(comm.FnSysRead, "HTTP/1.1 200 OK\r\nContent-Length: 8\r\n\r\nab", 0)
	send(comm.FnSysRead, "gh", 4)
	send(comm.FnSysWrite, "GET /later HTTP/1.1\r\n\r\n", 0)
	send(comm.FnSysRead, "HTTP/1.1 201 Created\r\nContent-Length: 0\r\n\r\n", 0)
	if pipe.desynchronized || len(results) != 1 || results[0].HTTP.Path != "/later" || results[0].HTTP.Status != 201 {
		t.Fatal("flow wrapper failed to preserve HTTP body recovery", len(results), pipe.desynchronized)
	}
}
