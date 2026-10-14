//go:build linux

package protodec

import (
	"bytes"
	"testing"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
)

func protocolEvent(dec ProtoDecPipe, dir comm.NICDirection, p []byte, ts uint64) {
	dec.Decode(dir, &comm.NetwrkData{Payload: p, FnCallSize: len(p), TS: ts, TSTail: ts + 1}, int64(ts), nil)
}
func TestRedisSplitPipelineAndPushPreserveFIFO(t *testing.T) {
	dec := &redisDecPipe{}
	req := "*2\r\n$3\r\nGET\r\n$1\r\na\r\n*2\r\n$3\r\nGET\r\n$1\r\nb\r\n"
	protocolEvent(dec, comm.NICDEgress, []byte(req[:7]), 1)
	protocolEvent(dec, comm.NICDEgress, []byte(req[7:]), 2)
	protocolEvent(dec, comm.NICDIngress, []byte(">1\r\n+notification\r\n$3\r\na"), 5)
	if got := dec.Export(false); len(got) != 0 {
		t.Fatal("exported partial bulk reply")
	}
	protocolEvent(dec, comm.NICDIngress, []byte("bc\r\n-ERR missing\r\n"), 6)
	got := dec.Export(false)
	if len(got) != 2 || got[0].KVs.Get(comm.FieldResource).GetS() != "GET a" || got[1].KVs.Get(comm.FieldResource).GetS() != "GET b" {
		t.Fatalf("pipeline pairing: %+v", got)
	}
	if got[0].KVs.Get(comm.FieldBytesRead).GetI() != 9 || got[1].KVs.Get(comm.FieldStatus).GetS() != "error" {
		t.Fatal("reply bytes/status")
	}
}
func TestRedisGapAndNestingCannotFabricateReply(t *testing.T) {
	dec := &redisDecPipe{}
	protocolEvent(dec, comm.NICDEgress, []byte("*1\r\n$4\r\nPING\r\n"), 1)
	dec.Decode(comm.NICDIngress, &comm.NetwrkData{Payload: []byte("+OK\r\n"), FnCallSize: 20, TSTail: 3}, 3, nil)
	protocolEvent(dec, comm.NICDIngress, []byte("+OK\r\n"), 4)
	if len(dec.Export(true)) != 0 {
		t.Fatal("paired response across capture hole")
	}
	work := 0
	if _, err := respFrameLen([]byte(string(bytes.Repeat([]byte("*1\r\n"), 32))+"+OK\r\n"), 0, &work); err == nil {
		t.Fatal("unbounded nested aggregate")
	}
}
func mysqlPacket(seq byte, body []byte) []byte {
	n := len(body)
	return append([]byte{byte(n), byte(n >> 8), byte(n >> 16), seq}, body...)
}
func TestMySQLSplitHeaderAndCompleteResultset(t *testing.T) {
	dec := &mysqlDecPipe{}
	req := mysqlPacket(0, append([]byte{ComQuery}, []byte("SELECT 1")...))
	protocolEvent(dec, comm.NICDEgress, req[:2], 1)
	protocolEvent(dec, comm.NICDEgress, req[2:5], 2)
	protocolEvent(dec, comm.NICDEgress, req[5:], 3)
	parts := [][]byte{{1}, {3, 'd', 'e', 'f'}, {0xfe, 0, 0, 2, 0}, {1, '1'}, {0xfe, 0, 0, 2, 0}}
	for i, body := range parts {
		protocolEvent(dec, comm.NICDIngress, mysqlPacket(byte(i+1), body), uint64(10+i))
		if i < 4 && len(dec.Export(false)) != 0 {
			t.Fatal("result exported before final EOF")
		}
	}
	got := dec.Export(false)
	if len(got) != 1 || got[0].KVs.Get(comm.FieldBytesWritten).GetI() != int64(len(req)) {
		t.Fatalf("resultset export: %+v", got)
	}
	expected := 0
	for _, body := range parts {
		expected += len(body) + 4
	}
	if got[0].KVs.Get(comm.FieldBytesRead).GetI() != int64(expected) {
		t.Fatal("multi-packet reply bytes lost")
	}
}
func TestMySQLMoreResultsAndSequenceLoss(t *testing.T) {
	dec := &mysqlDecPipe{}
	protocolEvent(dec, comm.NICDEgress, mysqlPacket(0, append([]byte{ComQuery}, []byte("SELECT 1")...)), 1)
	protocolEvent(dec, comm.NICDIngress, mysqlPacket(1, []byte{0, 0, 0, 10, 0, 0, 0}), 5)
	if len(dec.Export(false)) != 0 {
		t.Fatal("MORE_RESULTS was treated as completion")
	}
	protocolEvent(dec, comm.NICDIngress, mysqlPacket(3, []byte{0, 0, 0, 2, 0, 0, 0}), 6)
	if len(dec.Export(true)) != 0 {
		t.Fatal("missing packet sequence fabricated completion")
	}
}
func h2Headers(fields ...hpack.HeaderField) []byte {
	var b bytes.Buffer
	e := hpack.NewEncoder(&b)
	for _, f := range fields {
		_ = e.WriteField(f)
	}
	return b.Bytes()
}
func TestHTTP2FragmentationAndMixedGRPCStreams(t *testing.T) {
	dec := newH2DecPipe(ProtoHTTP2)
	var requests bytes.Buffer
	requests.WriteString(http2.ClientPreface)
	w := http2.NewFramer(&requests, nil)
	for _, id := range []uint32{1, 3} {
		fields := []hpack.HeaderField{{Name: ":method", Value: "GET"}, {Name: ":path", Value: "/x"}, {Name: ":authority", Value: "example.test"}}
		if id == 1 {
			fields = append(fields, hpack.HeaderField{Name: "content-type", Value: "application/grpc"})
		}
		block := h2Headers(fields...)
		half := len(block) / 2
		if err := w.WriteHeaders(http2.HeadersFrameParam{StreamID: id, EndStream: true, BlockFragment: block[:half]}); err != nil {
			t.Fatal(err)
		}
		if err := w.WriteContinuation(id, true, block[half:]); err != nil {
			t.Fatal(err)
		}
	}
	req := requests.Bytes()
	for i := 0; i < len(req); i += 7 {
		protocolEvent(dec, comm.NICDEgress, req[i:min(i+7, len(req))], uint64(i+1))
	}
	var responses bytes.Buffer
	w = http2.NewFramer(&responses, nil)
	for _, id := range []uint32{1, 3} {
		if err := w.WriteHeaders(http2.HeadersFrameParam{StreamID: id, EndHeaders: true, EndStream: true, BlockFragment: h2Headers(hpack.HeaderField{Name: ":status", Value: "200"})}); err != nil {
			t.Fatal(err)
		}
	}
	protocolEvent(dec, comm.NICDIngress, responses.Bytes(), 1000)
	got := dec.Export(false)
	if len(got) != 2 || got[0].L7Proto != ProtoGRPC || got[1].L7Proto != ProtoHTTP2 {
		t.Fatalf("mixed HTTP/2 stream classification: %+v", got)
	}
}
func TestHTTPEarlyRejectionHasObservedStatusAndBytes(t *testing.T) {
	dec := &httpDecPipe{}
	req := "POST /large HTTP/1.1\r\nHost: example.test\r\nContent-Length: 999\r\nExpect: 100-continue\r\n\r\n"
	httpEvent(dec, comm.NICDEgress, req, 1)
	httpEvent(dec, comm.NICDIngress, "HTTP/1.1 413 Too Large\r\nContent-Length: 0\r\n\r\n", 10)
	dec.ConnClose()
	got := dec.Export(false)
	if len(got) != 1 || got[0].KVs.Get(comm.FieldHTTPStatusCode).GetS() != "413" || got[0].KVs.Get(comm.FieldBytesWritten).GetI() != int64(len(req)) {
		t.Fatalf("early rejection: %+v", got)
	}
}

func TestHTTPEarlyCloseDelimitedRejection(t *testing.T) {
	dec := &httpDecPipe{}
	httpEvent(dec, comm.NICDEgress, "POST /x HTTP/1.1\r\nContent-Length: 100\r\n\r\n", 1)
	response := "HTTP/1.0 413 Too Large\r\n\r\nrejected"
	httpEvent(dec, comm.NICDIngress, response, 10)
	dec.ConnClose()
	got := dec.Export(false)
	if len(got) != 1 || got[0].KVs.Get(comm.FieldHTTPStatusCode).GetS() != "413" || got[0].KVs.Get(comm.FieldBytesRead).GetI() != int64(len(response)) {
		t.Fatalf("early close-delimited response: %+v", got)
	}
}

func TestMySQLPreparedStatementInvalidatesAcrossLoss(t *testing.T) {
	dec := &mysqlDecPipe{}
	protocolEvent(dec, comm.NICDEgress, mysqlPacket(0, append([]byte{ComStmtPrepare}, []byte("SELECT ?")...)), 1)
	protocolEvent(dec, comm.NICDIngress, mysqlPacket(1, []byte{0, 7, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0}), 5)
	protocolEvent(dec, comm.NICDIngress, mysqlPacket(2, []byte{3, 'd', 'e', 'f'}), 6)
	if len(dec.Export(false)) != 0 {
		t.Fatal("prepared metadata was incomplete")
	}
	protocolEvent(dec, comm.NICDIngress, mysqlPacket(3, []byte{0xfe, 0, 0, 2, 0}), 7)
	if len(dec.Export(false)) != 1 {
		t.Fatal("prepared statement not completed")
	}
	protocolEvent(dec, comm.NICDEgress, mysqlPacket(0, []byte{ComStmtExecute, 7, 0, 0, 0, 0, 1, 0, 0, 0}), 10)
	protocolEvent(dec, comm.NICDIngress, mysqlPacket(1, []byte{0, 0, 0, 2, 0, 0, 0}), 11)
	if len(dec.Export(false)) != 1 {
		t.Fatal("known prepared statement not paired")
	}
	dec.Decode(comm.NICDEgress, &comm.NetwrkData{Gap: true}, 12, nil)
	protocolEvent(dec, comm.NICDEgress, mysqlPacket(0, []byte{ComStmtExecute, 7, 0, 0, 0}), 13)
	protocolEvent(dec, comm.NICDIngress, mysqlPacket(1, []byte{0, 0, 0, 2, 0, 0, 0}), 14)
	if len(dec.Export(true)) != 0 {
		t.Fatal("stale prepared statement survived loss")
	}
}

func TestMySQLDeprecatedEOFAndMultipleResults(t *testing.T) {
	dec := &mysqlDecPipe{deprecateEOF: true}
	protocolEvent(dec, comm.NICDEgress, mysqlPacket(0, append([]byte{ComQuery}, []byte("SELECT 1;SELECT 2")...)), 1)
	parts := [][]byte{{1}, {3, 'd', 'e', 'f'}, {1, '1'}, {0xfe, 0, 0, 10, 0, 0, 0}, {1}, {3, 'd', 'e', 'f'}, {1, '2'}, {0xfe, 0, 0, 2, 0, 0, 0}}
	for i, body := range parts {
		protocolEvent(dec, comm.NICDIngress, mysqlPacket(byte(i+1), body), uint64(10+i))
		if i < len(parts)-1 && len(dec.Export(false)) != 0 {
			t.Fatal("multi-result query exported early")
		}
	}
	if len(dec.Export(false)) != 1 {
		t.Fatal("multi-result query did not complete")
	}
}

func TestHTTPWideBodyAccountingOnI386(t *testing.T) {
	dec := &httpDecPipe{}
	header := "POST /large HTTP/1.1\r\nContent-Length: 3221225472\r\n\r\n"
	httpEvent(dec, comm.NICDEgress, header, 1)
	for i := 0; i < 3; i++ {
		dec.Decode(comm.NICDEgress, &comm.NetwrkData{FnCallSize: 1 << 30, TS: uint64(i + 2), TSTail: uint64(i + 3)}, int64(i+2), nil)
	}
	httpEvent(dec, comm.NICDIngress, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n", 10)
	got := dec.Export(false)
	if len(got) != 1 || got[0].KVs.Get(comm.FieldBytesWritten).GetI() != int64(len(header))+(int64(3)<<30) {
		t.Fatal("HTTP byte count overflow on a 32-bit process")
	}
}

func TestRedisSimpleResponseAllowsUTF8AndRejectsEmbeddedLF(t *testing.T) {
	valid := &redisInfo{}
	if err := valid.parseResponse([]byte("+成功\r\n")); err != nil {
		t.Fatal(err)
	}
	invalid := &redisInfo{}
	if err := invalid.parseResponse([]byte("-ERR first\nsecond\r\n")); err == nil {
		t.Fatal("embedded LF accepted in simple error")
	}
}

func TestHTTP2PipeEmptyTrailersCompleteStreamWithoutPoisoningNext(t *testing.T) {
	dec := newH2DecPipe(ProtoHTTP2)
	var requests, responses bytes.Buffer
	requests.WriteString(http2.ClientPreface)
	requestWriter := http2.NewFramer(&requests, nil)
	for _, id := range []uint32{1, 3} {
		block := h2Headers(hpack.HeaderField{Name: ":method", Value: "GET"}, hpack.HeaderField{Name: ":path", Value: "/empty-trailers"}, hpack.HeaderField{Name: ":authority", Value: "example.test"})
		if err := requestWriter.WriteHeaders(http2.HeadersFrameParam{StreamID: id, EndStream: true, EndHeaders: true, BlockFragment: block}); err != nil {
			t.Fatal(err)
		}
	}
	protocolEvent(dec, comm.NICDEgress, requests.Bytes(), 1)
	responseWriter := http2.NewFramer(&responses, nil)
	block := h2Headers(hpack.HeaderField{Name: ":status", Value: "200"})
	if err := responseWriter.WriteHeaders(http2.HeadersFrameParam{StreamID: 1, EndHeaders: true, BlockFragment: block}); err != nil {
		t.Fatal(err)
	}
	if err := responseWriter.WriteData(1, false, []byte("ok")); err != nil {
		t.Fatal(err)
	}
	if err := responseWriter.WriteHeaders(http2.HeadersFrameParam{StreamID: 1, EndStream: true, EndHeaders: true}); err != nil {
		t.Fatal(err)
	}
	if err := responseWriter.WriteHeaders(http2.HeadersFrameParam{StreamID: 3, EndStream: true, EndHeaders: true, BlockFragment: block}); err != nil {
		t.Fatal(err)
	}
	protocolEvent(dec, comm.NICDIngress, responses.Bytes(), 100)
	got := dec.Export(false)
	if len(got) != 2 {
		t.Fatalf("empty trailers prevented stream completion or lost next response: %+v", got)
	}
	for _, record := range got {
		if record.KVs.Get(comm.FieldHTTPStatusCode).GetS() != "200" {
			t.Fatal("response status lost", record.KVs)
		}
	}
	if len(dec.Export(false)) != 0 {
		t.Fatal("completed streams exported twice")
	}
}
