//go:build linux

package protodec

import (
	"testing"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
)

func TestHTTPKnownBodyGapPreservesLaterTransactions(t *testing.T) {
	for _, side := range []string{"request", "response", "chunked_response"} {
		t.Run(side, func(t *testing.T) {
			dec := &httpDecPipe{}
			stamp := uint64(10)
			send := func(fn comm.FnID, payload string) {
				stamp++
				dec.Decode(comm.FnInOut(fn), &comm.NetwrkData{Fn: fn, Payload: []byte(payload), CaptureSize: len(payload), FnCallSize: len(payload), TS: stamp, TSTail: stamp + 1}, int64(stamp), nil)
			}
			request := "GET /affected HTTP/1.1\r\nHost: example\r\n\r\n"
			if side == "request" {
				request = "POST /affected HTTP/1.1\r\nHost: example\r\nContent-Length: 8\r\n\r\nab"
			}
			send(comm.FnSysWrite, request)
			if side == "request" {
				if !dec.RecoverGap(comm.NICDEgress, 4) {
					t.Fatal("known request body not recoverable")
				}
				send(comm.FnSysWrite, "gh")
				send(comm.FnSysRead, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
			} else {
				head := "HTTP/1.1 200 OK\r\nContent-Length: 8\r\n\r\nab"
				tail := "gh"
				if side == "chunked_response" {
					head = "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n8\r\nab"
					tail = "gh\r\n0\r\n\r\n"
				}
				send(comm.FnSysRead, head)
				if !dec.RecoverGap(comm.NICDIngress, 4) {
					t.Fatal("known response body not recoverable")
				}
				send(comm.FnSysRead, tail)
			}
			send(comm.FnSysWrite, "GET /later HTTP/1.1\r\nHost: example\r\n\r\n")
			send(comm.FnSysRead, "HTTP/1.1 201 Created\r\nContent-Length: 0\r\n\r\n")
			got := dec.Export(false)
			if dec.desynced || len(got) != 1 || got[0].HTTP.Path != "/later" || got[0].HTTP.Status != 201 {
				t.Fatalf("gap damaged later transaction or fabricated affected transaction: %+v", got)
			}
			if dec.memory.pending != 0 || len(dec.requests) != 0 {
				t.Fatal("incomplete transaction retained state")
			}
		})
	}
}

func TestHTTPGapRecoveryRejectsUnprovenBoundaries(t *testing.T) {
	for _, payload := range []string{
		"POST / HTTP/1.1\r\nContent-Len",
		"POST / HTTP/1.1\r\nContent-Length: 8\r\n\r\nab",
		"POST / HTTP/1.1\r\nTransfer-Encoding: chunked\r\n\r\n",
	} {
		dec := &httpDecPipe{}
		dec.Decode(comm.NICDEgress, &comm.NetwrkData{Fn: comm.FnSysWrite, Payload: []byte(payload), FnCallSize: len(payload)}, 1, nil)
		if dec.RecoverGap(comm.NICDEgress, 7) {
			t.Fatal("recovered header, unknown chunk size, or range extending past body")
		}
	}
}

func TestHTTPGapEndingAtBodyBoundaryPreservesPipelinedAlignment(t *testing.T) {
	dec := &httpDecPipe{}
	send := func(fn comm.FnID, p string) {
		dec.Decode(comm.FnInOut(fn), &comm.NetwrkData{Fn: fn, Payload: []byte(p), FnCallSize: len(p)}, 1, nil)
	}
	send(comm.FnSysWrite, "GET /affected HTTP/1.1\r\n\r\nGET /later HTTP/1.1\r\n\r\n")
	send(comm.FnSysRead, "HTTP/1.1 200 OK\r\nContent-Length: 4\r\n\r\na")
	if !dec.RecoverGap(comm.NICDIngress, 3) {
		t.Fatal("known exact body end rejected")
	}
	send(comm.FnSysRead, "HTTP/1.1 404 Missing\r\nContent-Length: 0\r\n\r\n")
	got := dec.Export(false)
	if len(got) != 1 || got[0].HTTP.Path != "/later" || got[0].HTTP.Status != 404 {
		t.Fatalf("pipelined response mispaired: %+v", got)
	}
}
