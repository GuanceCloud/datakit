//go:build linux

package protodec

import (
	"bytes"
	"encoding/binary"
	"testing"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
)

// Recompute independently from ownership roots after every mutation. This
// detects missed charge transfers, replacement, errors, close and export.
func checkMemoryState(t *testing.T, pipe ProtoDecPipe) {
	t.Helper()
	var want, got decoderMemory
	switch dec := pipe.(type) {
	case *httpDecPipe:
		completed := map[*httpInfo]bool{}
		for _, r := range dec.infCache {
			completed[r] = true
			want.completed += httpInfoBytes(r)
		}
		active := map[*httpInfo]bool{}
		for _, r := range dec.requests {
			active[r] = true
		}
		for _, s := range dec.streams {
			if s.inf != nil {
				active[s.inf] = true
			}
		}
		for r := range active {
			if !completed[r] {
				want.pending += httpInfoBytes(r)
			}
		}
		got = dec.memory
	case *redisDecPipe:
		for _, r := range dec.pending {
			want.pending += redisInfoBytes(r)
		}
		for _, r := range dec.infCache {
			want.completed += redisInfoBytes(r)
		}
		got = dec.memory
	case *mysqlDecPipe:
		for _, r := range dec.infCache {
			want.completed += mysqlInfoBytes(r)
		}
		for _, r := range dec.statements {
			want.dictionary += statementBytes(r)
		}
		got = dec.memory
	case *pgsqlDecPipe:
		for _, r := range dec.pending {
			want.pending += pgsqlCycleBytes(r.info)
		}
		for _, r := range dec.infCache {
			want.completed += pgsqlInfoBytes(r)
		}
		for k, r := range dec.statements {
			want.dictionary += len(k) + statementBytes(r)
		}
		for k, r := range dec.portals {
			want.dictionary += len(k) + statementBytes(r)
		}
		got = dec.memory
	case *amqpDecPipe:
		for _, r := range dec.pending {
			want.pending += amqpCallBytes(r.info)
		}
		for _, r := range dec.content {
			want.pending += amqpContentBytes(r.info)
		}
		for _, r := range dec.infCache {
			want.completed += amqpInfoBytes(r)
		}
		got = dec.memory
	case *h2DecPipe:
		for _, r := range dec.elems {
			want.pending += h2InfoBytes(r)
		}
		got = dec.memory
	}
	if want != got {
		t.Fatalf("%T charge=%+v, retained=%+v", pipe, got, want)
	}
}

type memoryScene struct {
	pipe                ProtoDecPipe
	requests, responses [][]byte
}

func memoryScenes(tb testing.TB) []memoryScene {
	tb.Helper()
	var rq, rs bytes.Buffer
	rq.WriteString(http2.ClientPreface)
	fw := http2.NewFramer(&rq, nil)
	if err := fw.WriteHeaders(http2.HeadersFrameParam{StreamID: 1, EndHeaders: true, EndStream: true, BlockFragment: h2Headers(hpack.HeaderField{Name: ":method", Value: "GET"}, hpack.HeaderField{Name: ":path", Value: "/cpu"})}); err != nil {
		tb.Fatal(err)
	}
	fw = http2.NewFramer(&rs, nil)
	if err := fw.WriteHeaders(http2.HeadersFrameParam{StreamID: 1, EndHeaders: true, EndStream: true, BlockFragment: h2Headers(hpack.HeaderField{Name: ":status", Value: "200"}, hpack.HeaderField{Name: "grpc-message", Value: "test"})}); err != nil {
		tb.Fatal(err)
	}
	return []memoryScene{
		{&httpDecPipe{}, [][]byte{[]byte("POST /x HTTP/1.1\r\nHost: example.test\r\nContent-Length: 4\r\n\r\n")}, [][]byte{[]byte("HTTP/1.1 413 Error\r\nContent-Length: 0\r\n\r\n")}},
		{&redisDecPipe{}, [][]byte{[]byte("*1\r\n$4\r\nPING\r\n*1\r\n$4\r\nPING\r\n")}, [][]byte{[]byte("+OK\r\n-ERR test\r\n")}},
		{&mysqlDecPipe{}, [][]byte{mysqlPacket(0, append([]byte{ComStmtPrepare}, []byte("SELECT ?")...)), mysqlPacket(0, []byte{ComStmtClose, 7, 0, 0, 0})}, [][]byte{mysqlPacket(1, []byte{0, 7, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0})}},
		{&pgsqlDecPipe{}, [][]byte{append(append(append(pgsqlFrame('P', "s\x00SELECT 1\x00\x00\x00"), pgsqlFrame('B', "p\x00s\x00\x00\x00\x00\x00\x00\x00")...), pgsqlFrame('E', "p\x00\x00\x00\x00\x00")...), pgsqlFrame('S', "")...), append(pgsqlFrame('P', "s\x00SELECT 22\x00\x00\x00"), pgsqlFrame('S', "")...)}, [][]byte{append(pgsqlFrame('C', "SELECT 1\x00"), pgsqlFrame('Z', "I")...), append(pgsqlFrame('E', "C42P01\x00Mmissing\x00\x00"), pgsqlFrame('Z', "I")...)}},
		{&amqpDecPipe{}, [][]byte{amqpMethod(1, AMQPQueueClass, 10, 0, 0, 1, 'a', 0, 0, 0, 0, 0)}, [][]byte{amqpMethod(1, AMQPQueueClass, 11, 1, 'a', 0, 0, 0, 0, 0, 0, 0, 0)}},
		{newH2DecPipe(ProtoHTTP2), [][]byte{rq.Bytes()}, [][]byte{rs.Bytes()}},
	}
}

func TestDecoderMemoryLifecycle(t *testing.T) {
	for _, split := range []int{1, 7, 65536} {
		for _, scene := range memoryScenes(t) {
			t.Run(scene.pipe.Proto().String(), func(t *testing.T) {
				consume := func(dir comm.NICDirection, payload []byte) {
					for at := 0; at < len(payload); at += split {
						protocolEvent(scene.pipe, dir, payload[at:min(len(payload), at+split)], uint64(at+1))
						checkMemoryState(t, scene.pipe)
					}
				}
				for i, req := range scene.requests {
					consume(comm.NICDEgress, req)
					if i < len(scene.responses) {
						consume(comm.NICDIngress, scene.responses[i])
					}
					scene.pipe.Export(false)
					checkMemoryState(t, scene.pipe)
				}
				scene.pipe.ConnClose()
				checkMemoryState(t, scene.pipe)
				scene.pipe.Export(true)
				checkMemoryState(t, scene.pipe)
			})
		}
	}
}

func TestFrameBatchTailOwnershipAndSequence(t *testing.T) {
	dec := &redisDecPipe{}
	first := []byte("*2\r\n$3\r\nGET\r\n$1\r\na\r\n")
	second := []byte("*2\r\n$3\r\nGET\r\n$1\r\nb\r\n")
	// Seed an owned partial header. Its later compacted tail must still account
	// for the entire allocation, including the consumed prefix.
	dec.Decode(comm.NICDEgress, &comm.NetwrkData{Payload: first[:3], FnCallSize: 3, TCPSeq: 100, TS: 1, TSTail: 1}, 1, nil)
	batch := append(append([]byte{}, first[3:]...), second[:5]...)
	dec.Decode(comm.NICDEgress, &comm.NetwrkData{Payload: batch, FnCallSize: len(batch), TCPSeq: 103, TS: 1, TSTail: 2}, 1, nil)
	clear(batch)
	if string(dec.streams[0].buf) != string(second[:5]) {
		t.Fatal("incomplete frame aliases returned event")
	}
	if dec.streams[0].first.TCPSeq != 100+uint32(len(first)) {
		t.Fatal("frame start did not advance across batched requests")
	}
	if cap(dec.streams[0].buf) < len(first)+5 {
		t.Fatal("tail hid the consumed prefix capacity")
	}
	dec.Decode(comm.NICDEgress, &comm.NetwrkData{Payload: second[5:], FnCallSize: len(second) - 5, TCPSeq: 100 + uint32(len(first)+5), TS: 3, TSTail: 4}, 3, nil)
	protocolEvent(dec, comm.NICDIngress, []byte("+OK\r\n+OK\r\n"), 10)
	checkMemoryState(t, dec)
	got := dec.Export(false)
	if len(got) != 2 || got[0].Meta.ReqTCPSeq != 100 || got[1].Meta.ReqTCPSeq != 100+uint32(len(first)) {
		t.Fatal("pipeline sequence or pairing lost")
	}
	checkMemoryState(t, dec)
}

func TestStatementChargeReplacementAndGap(t *testing.T) {
	dec := &mysqlDecPipe{}
	for _, sql := range []string{"SELECT ?", "SELECT ? + ?", "SELECT ?"} {
		protocolEvent(dec, comm.NICDEgress, mysqlPacket(0, append([]byte{ComStmtPrepare}, []byte(sql)...)), 1)
		protocolEvent(dec, comm.NICDIngress, mysqlPacket(1, []byte{0, 7, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}), 2)
		dec.Export(false)
		checkMemoryState(t, dec)
	}
	dec.Decode(comm.NICDEgress, &comm.NetwrkData{Gap: true}, 0, nil)
	checkMemoryState(t, dec)
	if dec.memory.dictionary != 0 {
		t.Fatal("statement charge survived loss")
	}
}

func TestPgsqlStatementChargeDeletion(t *testing.T) {
	dec := &pgsqlDecPipe{}
	protocolEvent(dec, comm.NICDEgress, append(pgsqlFrame('P', "s\x00SELECT 1\x00\x00\x00"), pgsqlFrame('S', "")...), 1)
	protocolEvent(dec, comm.NICDIngress, append(pgsqlFrame('1', ""), pgsqlFrame('Z', "I")...), 2)
	dec.Export(false)
	checkMemoryState(t, dec)
	protocolEvent(dec, comm.NICDEgress, append(pgsqlFrame('C', "Ss\x00"), pgsqlFrame('S', "")...), 3)
	checkMemoryState(t, dec)
	if dec.memory.dictionary != 0 {
		t.Fatal("closed statement retained its charge")
	}
}

func TestAMQPContentChargeTransfer(t *testing.T) {
	dec := &amqpDecPipe{direction: comm.DOut}
	publish := amqpMethod(1, AMQPBasicClass, 40, 0, 0, 0, 1, 'k', 0)
	header := make([]byte, 14)
	binary.BigEndian.PutUint16(header, AMQPBasicClass)
	binary.BigEndian.PutUint64(header[4:], 6)
	frames := [][]byte{publish, amqpFrame(AMQPFrameHeaderType, 1, header), amqpFrame(AMQPFrameBodyType, 1, []byte("abc")), amqpFrame(AMQPFrameBodyType, 1, []byte("def"))}
	for _, frame := range frames {
		protocolEvent(dec, comm.NICDEgress, frame, 1)
		checkMemoryState(t, dec)
	}
	if len(dec.Export(false)) != 1 {
		t.Fatal("completed content missing")
	}
	checkMemoryState(t, dec)
	protocolEvent(dec, comm.NICDEgress, publish, 2)
	checkMemoryState(t, dec)
	dec.Decode(comm.NICDIngress, &comm.NetwrkData{Gap: true}, 0, nil)
	checkMemoryState(t, dec)
}

func TestHTTPBodyCompletionAfterEarlyResponseCharge(t *testing.T) {
	dec := &httpDecPipe{}
	protocolEvent(dec, comm.NICDEgress, []byte("POST /x HTTP/1.1\r\nContent-Length: 4\r\n\r\na"), 1)
	checkMemoryState(t, dec)
	protocolEvent(dec, comm.NICDIngress, []byte("HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n"), 2)
	checkMemoryState(t, dec)
	protocolEvent(dec, comm.NICDEgress, []byte("bcd"), 3)
	checkMemoryState(t, dec)
	if len(dec.Export(false)) != 1 {
		t.Fatal("completed request missing")
	}
	checkMemoryState(t, dec)
	if dec.inf != nil {
		t.Fatal("export retained the completed request")
	}
}

func TestHTTP2IndexRetirement(t *testing.T) {
	dec := newH2DecPipe(ProtoHTTP2).(*h2DecPipe)
	first := dec.GetElem(1)
	second := dec.GetElem(3)
	first.hFinished, first.method, first.statusCode = true, "GET", 200
	if len(dec.Export(false)) != 1 || dec.GetElem(3) != second {
		t.Fatal("export lost the active stream")
	}
	if _, exists := dec.index[1]; exists {
		t.Fatal("completed stream retained in index")
	}
	if fresh := dec.GetElem(1); fresh == first {
		t.Fatal("retired stream reused stale data")
	}
}

func TestHTTPHeaderCasePreservesHostAndTrace(t *testing.T) {
	for _, host := range []string{"Host", "host", "HOST"} {
		for _, trace := range []string{"traceparent", "Traceparent", "TRACEPARENT"} {
			dec := &httpDecPipe{}
			req := "GET /x HTTP/1.1\r\n" + host + ": Example.Test\r\n" + trace + ": 00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01\r\n\r\n"
			protocolEvent(dec, comm.NICDEgress, []byte(req), 1)
			if dec.inf == nil || dec.inf.host != "example.test" || !dec.inf.meta.SampledSpan || !dec.inf.meta.SpanHexEnc || dec.inf.meta.TraceID.Low != 0xa3ce929d0e0e4736 || dec.inf.meta.ParentSpanID != 0x00f067aa0ba902b7 {
				t.Fatalf("case lost host/trace: %s %s", host, trace)
			}
			checkMemoryState(t, dec)
		}
	}
	dec := &httpDecPipe{}
	protocolEvent(dec, comm.NICDEgress, []byte("GET http://example.test/x HTTP/1.1\r\nhost: other.test\r\nX-Datadog-Trace-Id: 123\r\nX-Datadog-Parent-Id: 456\r\nX-Datadog-Sampling-Priority: 1\r\n\r\n"), 1)
	if dec.inf == nil || dec.inf.host != "example.test" || dec.inf.meta.TraceID.Low != 123 || dec.inf.meta.ParentSpanID != 456 || dec.inf.meta.SpanHexEnc || !dec.inf.meta.SampledSpan {
		t.Fatal("absolute URI or canonical Datadog headers lost")
	}
}
