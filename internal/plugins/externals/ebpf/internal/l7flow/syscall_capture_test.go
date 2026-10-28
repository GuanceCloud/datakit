// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package l7flow

import (
	"strings"
	"testing"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/protodec"
)

// The same socket carries another transaction after a bounded body capture.
// No packet cache is available to fill the deliberately absent bytes.
func TestSyscallHTTPTruncationPreservesTransactionBoundaries(t *testing.T) {
	for _, bodyReadFailure := range []bool{false, true} {
		name := "inline_body_truncated"
		if bodyReadFailure {
			name = "body_memory_unreadable"
		}
		t.Run(name, func(t *testing.T) {
			protodec.Init()
			trace := &NetTrace{enabledProto: map[protodec.L7Protocol]struct{}{protodec.ProtoHTTP: {}}, protoSet: protodec.SubProtoSet(protodec.ProtoHTTP)}
			pipe := &FlowPipe{}
			pipe.sort.finishing = true
			seq := [2]uint32{9000, 1000}
			var source uint64
			var results []*protodec.ProtoData
			feed := func(fn comm.FnID, payload string, completed int, flags uint32) {
				source++
				dir := 0
				if comm.FnInOut(fn) == comm.NICDEgress {
					dir = 1
				}
				d := &comm.NetwrkData{Fn: fn, Payload: []byte(payload), CaptureSize: len(payload), FnCallSize: completed,
					Timeline: true, WireSeq: true, WireBase: [2]uint32{9000, 1000}, TCPSeq: seq[dir],
					SourceSeq: source, TS: source * 10, TSTail: source*10 + 1, Gap: eventPayloadGap(flags)}
				seq[dir] += uint32(completed)
				result, _ := trace.processPipe(int64(d.TSTail), pipe, d)
				if result != nil {
					results = append(results, result.protoData...)
				}
			}
			header := "POST /first HTTP/1.1\r\nHost: example\r\nContent-Length: 4096\r\n\r\n"
			if bodyReadFailure {
				feed(comm.FnSysWrite, header, len(header), 1|4)
				feed(comm.FnSysWrite, "", 4096, 1|4|8)
			} else {
				feed(comm.FnSysWrite, header+"ab", len(header)+4096, 1|4)
			}
			request := "GET /second HTTP/1.1\r\nHost: example\r\n\r\n"
			feed(comm.FnSysWrite, request, len(request), 1|4)
			response := "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n"
			feed(comm.FnSysRead, response, len(response), 1|4)
			feed(comm.FnSysRead, response, len(response), 1|4)
			if len(results) != 2 {
				t.Fatalf("bounded syscall capture lost transactions: got=%d", len(results))
			}
			for i, route := range []string{"/first", "/second"} {
				if got := results[i].PointFields().Get(comm.FieldHTTPRoute).GetS(); got != route {
					t.Fatalf("transaction %d paired with %q", i, got)
				}
			}
			if pipe.desynchronized || len(pipe.sort.li) != 0 {
				t.Fatal("known body length left a gap or backlog")
			}
		})
	}
}

func TestSyscallMissingFramingNeverPairsLaterResponse(t *testing.T) {
	for _, capture := range []string{"GET /missing HTTP/1.1\r\nHo", "GET /missing HTTP/1.1\r\nHost: example\r\n\r\n"} {
		t.Run(strings.Split(capture, "\r\n")[1], func(t *testing.T) {
			protodec.Init()
			trace := &NetTrace{enabledProto: map[protodec.L7Protocol]struct{}{protodec.ProtoHTTP: {}}, protoSet: protodec.SubProtoSet(protodec.ProtoHTTP)}
			pipe := &FlowPipe{}
			pipe.sort.finishing = true
			// The uncaptured suffix could contain another request, so a later
			// response cannot safely be attributed even if the prefix has headers.
			data := &comm.NetwrkData{Fn: comm.FnSysWrite, Payload: []byte(capture), CaptureSize: len(capture), FnCallSize: len(capture) + 200, Timeline: true, SourceSeq: 1, TS: 1, TSTail: 2}
			trace.processPipe(2, pipe, data)
			response := "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n"
			result, _ := trace.processPipe(4, pipe, &comm.NetwrkData{Fn: comm.FnSysRead, Payload: []byte(response), FnCallSize: len(response), Timeline: true, SourceSeq: 2, TS: 3, TSTail: 4})
			if result != nil && len(result.protoData) != 0 {
				t.Fatal("uncaptured framing manufactured a completed transaction")
			}
		})
	}
}
