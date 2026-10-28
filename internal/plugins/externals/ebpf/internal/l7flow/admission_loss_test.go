//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l7flow

import (
	"sync/atomic"
	"testing"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/protodec"
)

func TestAsyncOverflowDoesNotWaitForDecoder(t *testing.T) {
	trace := &NetTrace{}
	id := CUniID{id: 1, ktime: 1}
	pipe := trace.getOrCreatePipe(1, id, &comm.NetwrkData{Fn: comm.FnSysWrite})
	defer pipe.releaseQueuedData("test")
	queue := make(chan connWatcherTask, 1)
	queue <- connWatcherTask{}
	watcher := &ConnWatcher{trace: trace, eventQueues: []chan connWatcherTask{queue}}
	pipe.mu.Lock()
	done := make(chan struct{})
	go func() { watcher.handle(2, id, &comm.NetwrkData{Fn: comm.FnSysWrite}); close(done) }()
	returned := false
	select {
	case <-done:
		returned = true
	case <-time.After(time.Second):
	}
	pipe.mu.Unlock()
	if !returned {
		<-done
		t.Fatal("perf admission waited for decoder lock")
	}
	if !pipe.admissionLost.Load() || watcher.lossEpoch.Load() != 0 || watcher.queueBytes.Load() != 0 {
		t.Fatal("loss scope or queue ownership changed")
	}
	trace.processPipe(3, pipe, &comm.NetwrkData{Fn: comm.FnSysWrite, Payload: []byte("GET / HTTP/1.1\r\n\r\n")})
	if pipe.Decoder != nil || len(pipe.sort.li) != 0 || len(pipe.detectRecords) != 0 {
		t.Fatal("quarantined parser retained payload")
	}
}

func TestAsyncOverflowBeforeFirstRecordKeepsBoundedTombstone(t *testing.T) {
	trace := &NetTrace{connShardLimit: 2}
	id := CUniID{id: 1, ktime: 1}
	if !trace.quarantine(2, id, &comm.NetwrkData{}) {
		t.Fatal("quarantine")
	}
	shard := trace.shardFor(id)
	if len(shard.open) != 0 || len(shard.retired) != 1 || trace.stateBytes.Load() != retiredEntryBytes {
		t.Fatal("admission loss allocated a parser")
	}
	if p := trace.getOrCreatePipe(3, id, &comm.NetwrkData{Fn: comm.FnSysWrite}); p != nil {
		t.Fatal("tail revived dropped stream start")
	}
	for i := uint32(2); i < 1000; i++ {
		candidate := CUniID{id: i, ktime: uint64(i)}
		if connMapShardIndex(candidate) == connMapShardIndex(id) {
			trace.quarantine(int64(i), candidate, &comm.NetwrkData{})
		}
	}
	if len(shard.retired) > 2 || trace.stateBytes.Load() != int64(len(shard.retired))*retiredEntryBytes {
		t.Fatal("unbounded loss tombstones")
	}
}

func TestAdmissionLossDuringHTTPDecodeSuppressesInFlightResult(t *testing.T) {
	for _, lost := range []bool{false, true} {
		t.Run(map[bool]string{false: "complete", true: "lost"}[lost], func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			ps := protodec.SubProtoSet()
			ps.RegisterDetector(protodec.ProtoHTTP, func(data []byte, size int) (protodec.L7Protocol, protodec.ProtoDecPipe, bool) {
				close(entered)
				<-release
				return protodec.HTTPProtoDetect(data, size)
			})
			trace := &NetTrace{protoSet: ps, enabledProto: map[protodec.L7Protocol]struct{}{protodec.ProtoHTTP: {}}}
			id := CUniID{id: 1, ktime: 1}
			pipe := trace.getOrCreatePipe(1, id, &comm.NetwrkData{Fn: comm.FnSysWrite})
			defer pipe.releaseQueuedData("test")
			for i, payload := range []string{"GET / HTTP/1.1\r\nHost: fixture\r\n\r\n", "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n"} {
				fn := comm.FnSysWrite
				if i == 1 {
					fn = comm.FnSysRead
				}
				pipe.sort.Queue(&comm.NetwrkData{Fn: fn, Payload: []byte(payload), FnCallSize: len(payload), Timeline: true, SourceSeq: uint64(i + 1), TSTail: uint64(i + 10), TS: uint64(i + 9)})
			}
			pipe.sort.gapSince = time.Now().Add(-time.Second)
			done := make(chan *streamHandleResult, 1)
			go func() { r, _ := trace.processPipe(2, pipe, nil); done <- r }()
			select {
			case <-entered:
			case <-time.After(time.Second):
				close(release)
				<-done
				t.Fatal("decoder did not start")
			}
			if lost {
				trace.quarantine(3, id, &comm.NetwrkData{})
			}
			close(release)
			result := <-done
			if lost {
				if result != nil || pipe.Decoder != nil || len(pipe.sort.li) != 0 {
					t.Fatal("in-flight decode escaped admission loss")
				}
			} else if result == nil || len(result.protoData) != 1 {
				t.Fatal("control did not export one complete HTTP transaction")
			}
		})
	}
}

func BenchmarkAsyncOverflowAdmission(b *testing.B) {
	watcher := &ConnWatcher{}
	q := make(chan connWatcherTask, 1)
	q <- connWatcherTask{}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if watcher.enqueue(q, connWatcherTask{}) != "queue_full" {
			b.Fatal("queue not full")
		}
	}
}

func TestUnsynchronizedPipeReleasesPendingBytesAndClose(t *testing.T) {
	var budget atomic.Int64
	budget.Store(flowPipeBaseBytes)
	pipe := &FlowPipe{budget: &budget, memoryBytes: flowPipeBaseBytes}
	for i := 0; i < 16; i++ {
		data := getNetwrkData(4096)
		data.Payload = append(data.Payload, make([]byte, 4096)...)
		data.Timeline = true
		data.SourceSeq = uint64(i + 1)
		data.TSTail = uint64(i + 100)
		pipe.sort.Queue(data)
	}
	pipe.sort.Queue(&comm.NetwrkData{Timeline: true, SourceSeq: 17, TSTail: 200, Fn: comm.FnSysClose})
	pipe.hasQueued.Store(true)
	if !pipe.reconcileMemoryBudget() || budget.Load() <= flowPipeBaseBytes {
		t.Fatal("fixture did not retain payload")
	}
	pipe.desynchronized = true
	result, closed := (&NetTrace{}).processPipe(1, pipe, nil)
	if result != nil || !closed || pipe.hasQueued.Load() || len(pipe.sort.li) != 0 || pipe.sort.bufferedBytes() != 0 {
		t.Fatal("unrecoverable bytes or close were retained")
	}
	if budget.Load() != flowPipeBaseBytes {
		t.Fatalf("retained charge: %d", budget.Load())
	}
	pipe.releaseQueuedData("test")
	if budget.Load() != 0 {
		t.Fatal("final ownership leaked")
	}
}
