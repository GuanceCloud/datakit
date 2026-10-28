//go:build linux
// +build linux

package l7flow

import (
	"reflect"
	"sync"
	"testing"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
)

func TestPutNetwrkDataResetsState(t *testing.T) {
	data := getNetwrkData(128)
	if data == nil {
		t.Fatal("expected pooled network data")
	}

	data.Conn = comm.ConnectionInfo{Pid: 123}
	data.CaptureSize = 64
	data.FnCallSize = 32
	data.TCPSeq = 100
	data.Thread = [2]uint64{1, 2}
	data.TS = 1
	data.TSTail = 2
	data.Index = 3
	data.Fn = comm.FnSSLRead
	data.Payload = append(data.Payload, []byte("hello")...)

	putNetwrkData(data)

	reused := getNetwrkData(128)
	if reused == nil {
		t.Fatal("expected reused network data")
	}
	defer putNetwrkData(reused)

	if reused.Conn != (comm.ConnectionInfo{}) {
		t.Fatalf("expected reset connection info, got %+v", reused.Conn)
	}
	if reused.CaptureSize != 0 || reused.FnCallSize != 0 || reused.TCPSeq != 0 {
		t.Fatalf("expected counters reset, got %+v", reused)
	}
	if len(reused.Payload) != 0 {
		t.Fatalf("expected empty payload, got len=%d", len(reused.Payload))
	}
}

func BenchmarkNetwrkDataPool(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		data := getNetwrkData(256)
		if data == nil {
			b.Fatal("expected pooled object")
		}
		data.Payload = append(data.Payload[:0], []byte("payload")...)
		putNetwrkData(data)
	}
}

func TestResetNetwrkDataClearsOrderingAndCloseState(t *testing.T) {
	data := &comm.NetwrkData{
		Payload:  make([]byte, 5, 128),
		QueuedAt: time.Now(), WireClose: true, CloseEnd: [2]uint32{12, 34},
		Gap: true, GapCount: 4, LossEpoch: 7, SourceSeq: 9,
	}
	resetNetwrkData(data)
	want := &comm.NetwrkData{Payload: data.Payload}
	if !reflect.DeepEqual(data, want) || len(data.Payload) != 0 || cap(data.Payload) != 128 {
		t.Fatalf("pooled event retained stale state: %+v", data)
	}
}

func TestNetDataPoolIdleRetentionIsBounded(t *testing.T) {
	p := newNetDataPool(4096)
	held := make([]*comm.NetwrkData, cap(p.free)*2)
	for i := range held {
		held[i] = p.get()
	}
	for _, d := range held {
		p.put(resetNetwrkData(d))
	}
	if len(p.free) != cap(p.free) || int64(len(p.free))*p.charge > netDataPoolIdleBytes {
		t.Fatal("idle pool exceeded byte budget")
	}
	before := len(p.free)
	p.put(&comm.NetwrkData{Payload: make([]byte, 0, 8192)})
	if len(p.free) != before {
		t.Fatal("oversized backing entered small pool")
	}
}

func BenchmarkNetDataPoolParallel(b *testing.B) {
	b.Run("previous_sync_pool", func(b *testing.B) {
		p := sync.Pool{New: func() any { return &comm.NetwrkData{Payload: make([]byte, 0, 256)} }}
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				data := p.Get().(*comm.NetwrkData)
				p.Put(resetNetwrkData(data))
			}
		})
	})
	b.Run("bounded", func(b *testing.B) {
		p := newNetDataPool(256)
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				data := p.get()
				p.put(resetNetwrkData(data))
			}
		})
	})
}

func TestNetworkEventClassesHaveBoundedCombinedIdleRetention(t *testing.T) {
	var retained int64
	for _, size := range []int{64, 128, 256, 512, 1024, 2048, 4096} {
		p := newNetDataPool(size)
		held := make([]*comm.NetwrkData, cap(p.free)*2)
		for i := range held {
			held[i] = p.get()
		}
		for _, data := range held {
			p.put(resetNetwrkData(data))
		}
		retained += int64(len(p.free)) * p.charge
	}
	if retained > 7*netDataPoolIdleBytes || retained > 4<<20 {
		t.Fatal("combined idle budget exceeded", retained)
	}
}

func TestResetPooledEventRestartsCloseWait(t *testing.T) {
	data := &comm.NetwrkData{Payload: make([]byte, 0, 4096), QueuedAt: time.Now().Add(-time.Hour)}
	resetNetwrkData(data)
	data.WireClose = true
	data.CloseEnd = [2]uint32{1, 1}
	q := dataQueue{}
	if !q.waitClose(data) || data.QueuedAt.IsZero() || time.Since(data.QueuedAt) > time.Second {
		t.Fatal("reused close event lost its new wait window")
	}
}
