//go:build linux
// +build linux

package l7flow

import (
	"reflect"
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

func TestResetNetwrkDataClearsRecoveryAndCloseState(t *testing.T) {
	data := &comm.NetwrkData{
		Payload: make([]byte, 5, 128), PayloadResolved: true,
		PayloadWait: time.Now(), WireClose: true, CloseEnd: [2]uint32{12, 34},
		Gap: true, GapCount: 4, LossEpoch: 7, SourceSeq: 9,
	}
	resetNetwrkData(data)
	want := &comm.NetwrkData{Payload: data.Payload}
	if !reflect.DeepEqual(data, want) || len(data.Payload) != 0 || cap(data.Payload) != 128 {
		t.Fatalf("pooled event retained stale state: %+v", data)
	}
}

func TestResetPooledEventReenablesPayloadRecoveryAndCloseWait(t *testing.T) {
	data := &comm.NetwrkData{Payload: make([]byte, 0, 4096), PayloadResolved: true, PayloadWait: time.Now().Add(-time.Hour)}
	resetNetwrkData(data)
	data.WireSeq = true
	data.FnCallSize = 8
	calls := 0
	q := dataQueue{recoverPayload: func(d *comm.NetwrkData) bool {
		calls++
		d.Payload = append(d.Payload, []byte("recovered")...)
		return true
	}}
	if q.waitPayload(data) || calls != 1 || !data.PayloadResolved {
		t.Fatal("reused event skipped fresh recovery", calls)
	}
	resetNetwrkData(data)
	data.WireClose = true
	data.CloseEnd = [2]uint32{1, 1}
	if !q.waitClose(data) || data.PayloadWait.IsZero() || time.Since(data.PayloadWait) > time.Second {
		t.Fatal("reused close event lost its new wait window")
	}
}
