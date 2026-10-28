//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package protodec

import (
	"bytes"
	"testing"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
)

func TestH2PushDoesNotBlockNormalRequests(t *testing.T) {
	dec := newH2DecPipe(ProtoHTTP2).(*h2DecPipe)
	req, resp := newH2PipeWriter(), newH2PipeWriter()
	seq := [2]uint32{100, 10000}
	send := func(dir comm.NICDirection, payload []byte) {
		index := 0
		if dir == comm.NICDIngress {
			index = 1
		}
		dec.Decode(dir, &comm.NetwrkData{Payload: payload, TCPSeq: seq[index], TS: 1, TSTail: 2}, 3, nil)
		seq[index] += uint32(len(payload))
	}
	send(comm.NICDEgress, []byte(http2.ClientPreface))
	send(comm.NICDEgress, req.headers(t, 1, true))
	for i := 0; i < defaultH2StreamLimit-1; i++ {
		id := uint32(2*i + 2)
		resp.block.Reset()
		resp.wire.Reset()
		for _, field := range []hpack.HeaderField{{Name: ":method", Value: "GET"}, {Name: ":scheme", Value: "http"}, {Name: ":authority", Value: "review.test"}, {Name: ":path", Value: "/push"}} {
			if err := resp.encoder.WriteField(field); err != nil {
				t.Fatal(err)
			}
		}
		if err := http2.NewFramer(&resp.wire, nil).WritePushPromise(http2.PushPromiseParam{StreamID: 1, PromiseID: id, EndHeaders: true, BlockFragment: resp.block.Bytes()}); err != nil {
			t.Fatal(err)
		}
		send(comm.NICDIngress, append([]byte(nil), resp.wire.Bytes()...))
		send(comm.NICDIngress, resp.headers(t, id, false))
		dec.Export(false)
	}
	retained := len(dec.index)
	send(comm.NICDEgress, req.headers(t, 3, true))
	send(comm.NICDIngress, resp.headers(t, 3, false))
	healthy := len(dec.Export(false))
	t.Logf("completed_pushes=%d retained=%d healthy_exports=%d", defaultH2StreamLimit-1, retained, healthy)
	if retained != 1 || healthy != 1 {
		t.Fatal("server push responses retain active capacity and block normal HTTP2")
	}
}
func TestH2ResetBeforeRequestDoesNotReopen(t *testing.T) {
	dec := newH2DecPipe(ProtoHTTP2).(*h2DecPipe)
	req, resp := newH2PipeWriter(), newH2PipeWriter()
	seq := [2]uint32{100, 10000}
	send := func(dir comm.NICDirection, payload []byte, stamp uint64) {
		index := 0
		if dir == comm.NICDIngress {
			index = 1
		}
		dec.Decode(dir, &comm.NetwrkData{Payload: payload, TCPSeq: seq[index], TS: 1, TSTail: stamp}, int64(stamp), nil)
		seq[index] += uint32(len(payload))
	}
	send(comm.NICDEgress, []byte(http2.ClientPreface), 1)
	send(comm.NICDEgress, req.headers(t, 1, true), 2)
	send(comm.NICDIngress, resp.headers(t, 1, false), 3)
	if len(dec.Export(false)) != 1 {
		t.Fatal("healthy warmup control failed")
	}
	for i := 0; i < defaultH2StreamLimit; i++ {
		id := uint32(2*i + 3)
		var b bytes.Buffer
		if err := http2.NewFramer(&b, nil).WriteRSTStream(id, http2.ErrCodeRefusedStream); err != nil {
			t.Fatal(err)
		}
		// The peer consumed the request while its sender was descheduled before
		// syscall return; the reply completion is observed first.
		send(comm.NICDIngress, b.Bytes(), uint64(2*i+4))
		send(comm.NICDEgress, req.headers(t, id, true), uint64(2*i+5))
		dec.Export(false)
	}
	retained := len(dec.index)
	id := uint32(defaultH2StreamLimit*2 + 3)
	send(comm.NICDEgress, req.headers(t, id, true), 100000)
	send(comm.NICDIngress, resp.headers(t, id, false), 100001)
	healthy := len(dec.Export(false))
	t.Logf("canceled=%d retained=%d healthy_exports=%d", defaultH2StreamLimit, retained, healthy)
	if retained != 0 || healthy != 1 {
		t.Fatal("reset before delayed request completion filled active capacity")
	}
}

func TestH2EarlyTerminalAcrossExportAndResponseOrder(t *testing.T) {
	dec := newH2DecPipe(ProtoHTTP2).(*h2DecPipe)
	dec.limit = 1
	req, resp := newH2PipeWriter(), newH2PipeWriter()
	send := func(tx bool, payload []byte) {
		t.Helper()
		dir := comm.NICDIngress
		if tx {
			dir = comm.NICDEgress
		}
		dec.Decode(dir, &comm.NetwrkData{Payload: payload, TS: 1, TSTail: 2}, 3, nil)
	}
	send(true, []byte(http2.ClientPreface))
	var reset bytes.Buffer
	if err := http2.NewFramer(&reset, nil).WriteRSTStream(3, http2.ErrCodeCancel); err != nil {
		t.Fatal(err)
	}
	send(false, reset.Bytes())
	dec.Export(false)
	send(false, resp.headers(t, 3, false)) // response already in flight when reset was observed
	if len(dec.elems) != 0 || dec.pendingResets != 1 {
		t.Fatal("gather/late response erased the early terminal")
	}
	send(true, req.headers(t, 1, true))
	send(false, resp.headers(t, 1, false))
	if got := dec.Export(false); len(got) != 1 || dec.pendingResets != 1 {
		t.Fatal("early terminal used live capacity or suppressed a lower request")
	}
	send(true, req.headers(t, 3, true))
	dec.Export(false)
	if len(dec.index) != 0 || dec.pendingResets != 0 {
		t.Fatal("initiating HEADERS did not reclaim terminal identity")
	}
	send(false, resp.headers(t, 7, false)) // a higher response cannot retire a lower unseen request
	send(true, req.headers(t, 5, true))    // active limit is already occupied by stream 7: intentionally rejected
	send(true, req.headers(t, 7, true))
	if got := dec.Export(false); len(got) != 1 {
		t.Fatal("response-first stream failed to complete")
	}
	dec.limit = 2
	send(false, resp.headers(t, 11, false))
	send(true, req.headers(t, 9, true))
	send(false, resp.headers(t, 9, false))
	send(true, req.headers(t, 11, true))
	if got := dec.Export(false); len(got) != 2 {
		t.Fatal("response-first higher ID retired an earlier request")
	}
	if !dec.retireStream(99) {
		t.Fatal("terminal admission")
	}
	dec.Export(true)
	if dec.pendingResets != 0 || len(dec.index) != 0 || dec.memory.pending != 0 {
		t.Fatal("final close retained terminal metadata")
	}
}

func TestH2EarlyTerminalLimitIsVisibleAndReleasesState(t *testing.T) {
	dec := newH2DecPipe(ProtoHTTP2).(*h2DecPipe)
	dec.limit = 1
	send := func(dir comm.NICDirection, payload []byte) {
		t.Helper()
		dec.Decode(dir, &comm.NetwrkData{Payload: payload, TS: 1, TSTail: 2}, 3, nil)
	}
	send(comm.NICDEgress, []byte(http2.ClientPreface))
	send(comm.NICDEgress, newH2PipeWriter().headers(t, 1, true))
	send(comm.NICDIngress, newH2PipeWriter().headers(t, 1, false))
	for _, id := range []uint32{3, 3, 5} {
		var wire bytes.Buffer
		if err := http2.NewFramer(&wire, nil).WriteRSTStream(id, http2.ErrCodeCancel); err != nil {
			t.Fatal(err)
		}
		send(comm.NICDIngress, wire.Bytes())
	}
	if len(dec.index) != 0 || dec.pendingResets != 0 || dec.dec.BufferedBytes() != 0 {
		t.Fatal("terminal overflow retained uncertain parser state")
	}
	if got := dec.Export(false); len(got) != 1 || got[0].HTTP.Status != 200 || dec.memory.pending != 0 {
		t.Fatal("terminal overflow erased previously completed output")
	}
}
