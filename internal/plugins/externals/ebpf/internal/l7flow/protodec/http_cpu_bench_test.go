//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package protodec

import (
	"bytes"
	"strings"
	"testing"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
)

func BenchmarkCPUHTTPTransaction(b *testing.B) {
	for _, c := range []struct {
		name            string
		extra, fragment int
	}{{"small", 0, 0}, {"header4k", 4096, 0}, {"fragmented", 0, 8}} {
		b.Run(c.name, func(b *testing.B) {
			req := []byte("POST /api/value?x=123 HTTP/1.1\r\nHost: example.com\r\nContent-Length: 4096\r\ntraceparent: 00-0123456789abcdef0123456789abcdef-0123456789abcdef-01\r\nX-Pad: " + strings.Repeat("x", c.extra) + "\r\n\r\n")
			resp := []byte("HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				dec := &httpDecPipe{aggregateOnly: true}
				if c.fragment == 0 {
					dec.Decode(comm.NICDEgress, &comm.NetwrkData{Payload: append(req[:len(req):len(req)], bytes.Repeat([]byte("b"), 16)...), FnCallSize: len(req) + 4096, TS: 1, TSTail: 2}, 1, nil)
				} else {
					for at := 0; at < len(req); at += c.fragment {
						end := min(at+c.fragment, len(req))
						size := end - at
						if end == len(req) {
							size += 4096
						}
						dec.Decode(comm.NICDEgress, &comm.NetwrkData{Payload: req[at:end], FnCallSize: size, TS: 1, TSTail: 2}, 1, nil)
					}
				}
				dec.Decode(comm.NICDIngress, &comm.NetwrkData{Payload: resp, FnCallSize: len(resp), TS: 3, TSTail: 4}, 3, nil)
				got := dec.Export(false)
				if len(got) != 1 || got[0].Meta.TraceID.Zero() || !got[0].Meta.SampledSpan || got[0].HTTP.ReadBytes != int64(len(resp)) || got[0].HTTP.WrittenBytes != int64(len(req)+4096) {
					b.Fatal("transaction accounting mismatch")
				}
			}
		})
	}
}
