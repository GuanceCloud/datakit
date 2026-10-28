//go:build linux

package protodec

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
)

func TestAuditHTTPBytesUseCompletedIO(t *testing.T) {
	dec := &httpDecPipe{}
	header := []byte("POST /one HTTP/1.1\r\nHost: example.com\r\nContent-Length: 4000\r\n\r\n")
	full := append(header, bytes.Repeat([]byte("a"), 4000)...)
	req := full[:256]
	dec.Decode(comm.NICDEgress, &comm.NetwrkData{Payload: req, CaptureSize: len(req), FnCallSize: len(full), TS: 1, TSTail: 2}, 1, nil)
	if dec.inf.reqBytes != int64(len(full)) {
		t.Fatalf("completed I/O bytes=%d, captured=%d, reported=%d", len(full), len(req), dec.inf.reqBytes)
	}
}
func TestAuditHTTPPipelinePreservesRequests(t *testing.T) {
	dec := &httpDecPipe{}
	for i, payload := range []string{"GET /one HTTP/1.1\r\nHost: example.com\r\n\r\n", "GET /two HTTP/1.1\r\nHost: example.com\r\n\r\n", "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n", "HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\n\r\n"} {
		dir := comm.NICDEgress
		if i > 1 {
			dir = comm.NICDIngress
		}
		dec.Decode(dir, &comm.NetwrkData{Payload: []byte(payload), CaptureSize: len(payload), FnCallSize: len(payload), TS: uint64(i + 1), TSTail: uint64(i + 2)}, int64(i+1), nil)
	}
	got := dec.Export(true)
	if len(got) != 2 {
		t.Fatalf("two pipelined requests/responses: exported=%d, remaining request=%s", len(got), got[0].KVs.Get(comm.FieldHTTPRoute).GetS())
	}
}

func httpEvent(dec *httpDecPipe, dir comm.NICDirection, payload string, ts uint64) {
	dec.Decode(dir, &comm.NetwrkData{Payload: []byte(payload), CaptureSize: len(payload), FnCallSize: len(payload), TS: ts, TSTail: ts + 1}, int64(ts), nil)
}
func TestHTTPStreamSplitAndCoalescedMessages(t *testing.T) {
	dec := &httpDecPipe{}
	httpEvent(dec, comm.NICDEgress, "GE", 1)
	httpEvent(dec, comm.NICDEgress, "T /one HTTP/1.1\r\nHost: example.com\r\n\r\nGET /two HTTP/1.1\r\nHost: example.com\r\n\r\n", 2)
	httpEvent(dec, comm.NICDIngress, "HTTP/1.1 200 OK\r\nContent-Length: 3\r\n\r\nabcHTTP/1.1 404 Not Found\r\nContent-Length: 0\r\n\r\n", 10)
	got := dec.Export(false)
	if len(got) != 2 {
		t.Fatalf("coalesced pipeline: got=%d", len(got))
	}
	if got[0].KVs.Get(comm.FieldHTTPRoute).GetS() != "/one" || got[1].KVs.Get(comm.FieldHTTPRoute).GetS() != "/two" {
		t.Fatal("wrong pairing")
	}
	if got[0].KVs.Get(comm.FieldHTTPStatusCode).GetS() != "200" || got[1].KVs.Get(comm.FieldHTTPStatusCode).GetS() != "404" {
		t.Fatal("wrong status")
	}
}
func TestHTTPStreamInterimChunkedAndHead(t *testing.T) {
	dec := &httpDecPipe{}
	httpEvent(dec, comm.NICDEgress, "GET /one HTTP/1.1\r\nHost: example.com\r\n\r\nHEAD /two HTTP/1.1\r\nHost: example.com\r\n\r\n", 1)
	httpEvent(dec, comm.NICDIngress, "HTTP/1.1 103 Early Hints\r\n\r\nHTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n3\r\na", 2)
	httpEvent(dec, comm.NICDIngress, "bc\r\n0\r\nX-Test: yes\r\n\r\nHTTP/1.1 200 OK\r\nContent-Length: 999\r\n\r\n", 3)
	if got := dec.Export(false); len(got) != 2 {
		t.Fatalf("chunked/head pipeline got=%d", len(got))
	}
}
func TestHTTPStreamGapDropsStalePair(t *testing.T) {
	dec := &httpDecPipe{}
	httpEvent(dec, comm.NICDEgress, "GET /old HTTP/1.1\r\nHost: example.com\r\n\r\n", 1)
	resp := "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n"
	dec.Decode(comm.NICDIngress, &comm.NetwrkData{Payload: []byte(resp), FnCallSize: len(resp), Gap: true}, 2, nil)
	httpEvent(dec, comm.NICDEgress, "GET /new HTTP/1.1\r\nHost: example.com\r\n\r\n", 3)
	httpEvent(dec, comm.NICDIngress, resp, 4)
	got := dec.Export(false)
	if len(got) != 0 {
		t.Fatalf("stale pair after loss: %+v", got)
	}
}
func TestHTTPStreamTruncatedHeaderNeverExports(t *testing.T) {
	dec := &httpDecPipe{}
	dec.Decode(comm.NICDEgress, &comm.NetwrkData{Payload: []byte("GET /old HTTP/1.1\r\nHo"), FnCallSize: 400}, 1, nil)
	httpEvent(dec, comm.NICDIngress, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n", 2)
	if got := dec.Export(true); len(got) != 0 {
		t.Fatalf("exported incomplete capture: %+v", got)
	}
}

func TestHTTPFramingLossCannotResumeAtNewRequest(t *testing.T) {
	dec := &httpDecPipe{}
	httpEvent(dec, comm.NICDEgress, "GET /old HTTP/1.1\r\nHost: example\r\n\r\n", 1)
	httpEvent(dec, comm.NICDIngress, "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\ninvalid-size\r\n", 2)
	httpEvent(dec, comm.NICDEgress, "GET /new HTTP/1.1\r\nHost: example\r\n\r\n", 3)
	httpEvent(dec, comm.NICDIngress, "HTTP/1.1 404 OldResponse\r\nContent-Length: 0\r\n\r\n", 4)
	if got := dec.Export(true); len(got) != 0 {
		t.Fatal("old response attributed to a new request after framing loss")
	}
}

func TestPossibleHTTPStartPreservesFragmentedAndResponsePrefixes(t *testing.T) {
	for _, prefix := range []string{"G", "GET /", "OPT", "HTTP/1.1 200 OK", "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n"} {
		if !PossibleHTTPStart([]byte(prefix)) {
			t.Fatalf("valid prefix excluded: %q", prefix)
		}
	}
	if PossibleHTTPStart(make([]byte, 128)) {
		t.Fatal("opaque binary stream admitted as HTTP candidate")
	}
}

func TestHTTPStreamOwnsFirstEventMetadata(t *testing.T) {
	dec := &httpDecPipe{}
	threads := &comm.ThreadTrace{}
	first := &comm.NetwrkData{Conn: comm.ConnectionInfo{Pid: 123, ProcessName: "original"}, Thread: [2]uint64{11, 12}, TCPSeq: 99, TS: 7, TSTail: 13, Payload: []byte("GET /split HTTP/1.1\r\nHo")}
	dec.Decode(comm.NICDIngress, first, 23, threads)
	// The producer can immediately reset and reuse its pooled event.
	*first = comm.NetwrkData{}
	dec.Decode(comm.NICDIngress, &comm.NetwrkData{Payload: []byte("st: example.com\r\n\r\n"), TS: 40, TSTail: 41}, 40, threads)
	inf := dec.inf
	if inf == nil || threads.Stats().Keys != 1 || threads.GetInnerID(123, [2]uint64{11, 12}, 41) != inf.meta.InnerID {
		t.Fatal("split header lost the original process and thread identity")
	}
	if inf == nil || inf.meta.Threads[0] != [2]uint64{11, 12} || inf.meta.ReqTCPSeq != 99 || inf.ktime[0] != 13 || inf.dur[0] != 7 || inf.ts != 23 {
		t.Fatalf("message start changed after event reuse: %+v", inf)
	}
	httpEvent(dec, comm.NICDEgress, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n", 50)
	if got := dec.Export(false); len(got) != 1 {
		t.Fatalf("split request after producer reuse: exported=%d", len(got))
	}
}

func TestHTTPHeaderDelimiterSplitsAndBorrowedPayloadReuse(t *testing.T) {
	const request = "GET /owned HTTP/1.1\r\nHost: example.com\r\n\r\n"
	for cut := 1; cut < len(request); cut++ {
		dec := &httpDecPipe{}
		first := []byte(request[:cut])
		second := []byte(request[cut:])
		dec.Decode(comm.NICDEgress, &comm.NetwrkData{Payload: first, TS: 1, TSTail: 2}, 1, nil)
		clear(first)
		dec.Decode(comm.NICDEgress, &comm.NetwrkData{Payload: second, TS: 3, TSTail: 4}, 3, nil)
		clear(second)
		httpEvent(dec, comm.NICDIngress, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n", 5)
		got := dec.Export(false)
		if len(got) != 1 || got[0].KVs.Get(comm.FieldHTTPRoute).GetS() != "/owned" {
			t.Fatalf("split=%d lost owned request metadata", cut)
		}
	}
	dec := &httpDecPipe{}
	payload := []byte(request)
	dec.Decode(comm.NICDEgress, &comm.NetwrkData{Payload: payload, TS: 1, TSTail: 2}, 1, nil)
	clear(payload)
	httpEvent(dec, comm.NICDIngress, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n", 3)
	if got := dec.Export(false); len(got) != 1 || got[0].KVs.Get(comm.FieldHTTPRoute).GetS() != "/owned" {
		t.Fatal("complete borrowed header retained event backing bytes")
	}
}

func TestHTTPHeaderLimitChecksHeaderWithoutChargingBody(t *testing.T) {
	const prefix = "POST /limit HTTP/1.1\r\nHost: example.com\r\nContent-Length: 8192\r\nX-Pad: "
	for _, extra := range []int{0, 1} {
		header := prefix + strings.Repeat("x", httpHeaderLimit-len(prefix)-4+extra) + "\r\n\r\n"
		dec := &httpDecPipe{}
		payload := append([]byte(header), bytes.Repeat([]byte("a"), 8192)...)
		dec.Decode(comm.NICDEgress, &comm.NetwrkData{Payload: payload, TS: 1, TSTail: 2}, 1, nil)
		httpEvent(dec, comm.NICDIngress, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n", 3)
		got := dec.Export(false)
		if extra == 0 && len(got) != 1 {
			t.Fatal("valid full-size header rejected because of body")
		}
		if extra == 1 && (!dec.desynced || len(got) != 0) {
			t.Fatal("oversized header bypassed the framing limit")
		}
	}
}

func TestHTTPResponseCompletionBeforeRequestCompletion(t *testing.T) {
	request := "GET /delayed HTTP/1.1\r\nHost: example\r\n\r\n"
	response := "HTTP/1.1 201 OK\r\nContent-Length: 3\r\n\r\nabc"
	for split := 0; split <= len(response); split++ {
		dec := &httpDecPipe{}
		first, second := []byte(response[:split]), []byte(response[split:])
		dec.Decode(comm.NICDIngress, &comm.NetwrkData{Payload: first, TS: 8, TSTail: 9}, 9, nil)
		dec.Decode(comm.NICDIngress, &comm.NetwrkData{Payload: second, TS: 9, TSTail: 10}, 10, nil)
		clear(first)
		clear(second)
		dec.Decode(comm.NICDEgress, &comm.NetwrkData{Payload: []byte(request), TS: 1, TSTail: 12}, 12, nil)
		got := dec.Export(false)
		if dec.desynced || len(got) != 1 || got[0].HTTP.Path != "/delayed" || got[0].HTTP.Status != 201 || got[0].HTTP.ReadBytes != int64(len(response)) || got[0].HTTP.WrittenBytes != int64(len(request)) {
			t.Fatalf("split=%d: response/request reordered: got=%v desynced=%v pending=%d", split, got, dec.desynced, len(dec.deferredResponses))
		}
		if dec.deferredBytes != 0 || dec.deferredResponses != nil || dec.memory.pending != 0 {
			t.Fatal("completed displaced response retained memory")
		}
	}
}
func TestHTTPPartialRequestPipelineAndEarlyResponseBurst(t *testing.T) {
	dec := &httpDecPipe{}
	var requests, responses strings.Builder
	for i := 0; i < 128; i++ {
		fmt.Fprintf(&requests, "GET /burst-%d HTTP/1.1\r\nHost: example\r\n\r\n", i)
		fmt.Fprintf(&responses, "HTTP/1.1 %d Test\r\nContent-Length: 0\r\n\r\n", 200+i%4)
	}
	allRequests, allResponses := requests.String(), responses.String()
	// Only request 0 is initially available; one receive contains many replies.
	first := strings.Index(allRequests, "\r\n\r\n") + 4
	dec.Decode(comm.NICDEgress, &comm.NetwrkData{Payload: []byte(allRequests[:first]), TCPSeq: 1000, TS: 1, TSTail: 2}, 2, nil)
	for start := 0; start < len(allResponses); start += 128 {
		end := min(start+128, len(allResponses))
		dec.Decode(comm.NICDIngress, &comm.NetwrkData{Payload: []byte(allResponses[start:end]), TS: 5, TSTail: 6}, 6, nil)
	}
	if dec.BufferedBytes() < dec.deferredBytes || dec.deferredBytes > httpDeferredResponseLimit {
		t.Fatal("unaccounted response backlog")
	}
	offset := first
	for offset < len(allRequests) {
		next := offset + strings.Index(allRequests[offset:], "\r\n\r\n") + 4
		dec.Decode(comm.NICDEgress, &comm.NetwrkData{Payload: []byte(allRequests[offset:next]), TCPSeq: 1000 + uint32(offset), TS: 1, TSTail: 10}, 10, nil)
		offset = next
	}
	got := dec.Export(false)
	if len(got) != 128 || dec.desynced {
		t.Fatalf("burst lost transactions: %d desynced=%v", len(got), dec.desynced)
	}
	for i, item := range got {
		if item.HTTP.Path != fmt.Sprintf("/burst-%d", i) || item.HTTP.Status != 200+i%4 {
			t.Fatal("wrong pipeline pairing", i, item.HTTP)
		}
	}
	if dec.deferredBytes != 0 || dec.deferredResponses != nil {
		t.Fatal("response backlog retained after drain")
	}
}
func TestHTTPDisplacedResponseNeedsRequestCausality(t *testing.T) {
	dec := &httpDecPipe{}
	httpEvent(dec, comm.NICDIngress, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n", 1)
	httpEvent(dec, comm.NICDEgress, "GET /later HTTP/1.1\r\nHost: example\r\n\r\n", 10)
	if got := dec.Export(true); len(got) != 0 || !dec.desynced {
		t.Fatal("old unmatched response attributed to a later request")
	}
}
func TestHTTPResponseReorderBudgetAndClose(t *testing.T) {
	dec := &httpDecPipe{}
	httpEvent(dec, comm.NICDIngress, "HTTP/1.1 200 OK\r\nContent-Length: 1000000\r\n\r\n", 1)
	for i := 0; i < 200 && !dec.desynced; i++ {
		httpEvent(dec, comm.NICDIngress, strings.Repeat("x", 1024), 2)
	}
	if !dec.desynced || dec.deferredBytes != 0 || dec.deferredResponses != nil {
		t.Fatal("orphan response backlog was not bounded")
	}
	dec = &httpDecPipe{}
	httpEvent(dec, comm.NICDIngress, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n", 1)
	dec.ConnClose()
	if got := dec.Export(false); len(got) != 0 || dec.deferredBytes != 0 || dec.deferredResponses != nil {
		t.Fatal("close retained or misreported orphan responses")
	}
}

func TestHTTPServerSplitHeaderUsesCompletingReader(t *testing.T) {
	dec := &httpDecPipe{}
	threads := &comm.ThreadTrace{}
	const pid = 123
	peek, handler := [2]uint64{11, 12}, [2]uint64{21, 22}
	for i, fragment := range []string{"G", "ET /split HTTP/1.1\r\nHost: example.com\r\n\r\n"} {
		actor := peek
		if i > 0 {
			actor = handler
		}
		dec.Decode(comm.NICDIngress, &comm.NetwrkData{
			Conn: comm.ConnectionInfo{Pid: pid}, Thread: actor,
			Payload: []byte(fragment), TCPSeq: uint32(99 + i),
			TS: uint64(7 + i), TSTail: uint64(13 + i),
		}, int64(23+i), threads)
	}
	inf := dec.inf
	if inf == nil || inf.meta.Threads[0] != handler ||
		threads.GetInnerID(pid, handler, 15) != inf.meta.InnerID {
		t.Fatal("background keepalive reader owns the handler's outgoing calls")
	}
	if inf.meta.ReqTCPSeq != 99 || inf.ktime[0] != 13 || inf.dur[0] != 7 || inf.ts != 23 {
		t.Fatal("completing reader replaced the request's start evidence")
	}
	httpEvent(dec, comm.NICDEgress, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n", 50)
	if got := dec.Export(false); len(got) != 1 {
		t.Fatalf("split request exported=%d", len(got))
	}
}
