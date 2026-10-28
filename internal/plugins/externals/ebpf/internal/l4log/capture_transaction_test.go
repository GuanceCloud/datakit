//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l4log

import "testing"

func TestHTTP2CaptureDispatchesPayloadlessTermination(t *testing.T) {
	oldHTTP2, oldHTTP := enableL7HTTP2, enableL7HTTP
	enableL7HTTP2, enableL7HTTP = true, false
	defer func() { enableL7HTTP2, enableL7HTTP = oldHTTP2, oldHTTP }()
	for _, flag := range []TCPFlag{TCPFIN, TCPRST} {
		c := NewTCPConns(nil, "", "42", [2]string{"lo", "00:00:00:00:00:00"}, nil, nil, nil)
		c.hostNetwork, c.trustLocal = true, true
		key := PMeta{SrcIP: "127.0.0.1", DstIP: "127.0.0.1", SrcPort: 49152, DstPort: 18080}
		push := func(direction int8, seq uint32, flags TCPFlag, payload []byte) {
			t.Helper()
			k := key
			if direction == directionRX {
				k.SrcPort, k.DstPort = k.DstPort, k.SrcPort
			}
			c.update(direction, &k, &PktTCPHdr{Seq: seq, Flags: flags, TS: 100, SrcMAC: "00:00:00:00:00:00", DstMAC: "00:00:00:00:00:00"}, int64(len(payload)+40), int64(len(payload)), payload, 1, false)
		}
		push(directionTX, 100, TCPSYN, nil)
		push(directionRX, 999, TCPSYN|TCPACK, nil)
		w := newTransactionH2Writer()
		payload := append(transactionH2Settings(t), w.request(t, 1)...)
		push(directionTX, 101, TCPACK, payload)
		_, v, ok := c.conns.pool.getMapAndV(key)
		if !ok || len(v.http2Info.active) != 1 {
			t.Fatal("request did not reach production capture dispatcher")
		}
		push(directionRX, 1000, flag|TCPACK, nil)
		if len(v.http2Info.active) != 0 {
			t.Fatalf("flag=%v: payloadless termination never reached HTTP/2 state", flag)
		}
		if flag == TCPRST && !v.http2Info.h2dec.failed {
			t.Fatal("TCP reset retained compression state")
		}
	}
}

func TestHTTP2CaptureAcceptsServerSidePreface(t *testing.T) {
	oldHTTP2, oldHTTP := enableL7HTTP2, enableL7HTTP
	enableL7HTTP2, enableL7HTTP = true, false
	defer func() { enableL7HTTP2, enableL7HTTP = oldHTTP2, oldHTTP }()
	c := NewTCPConns(nil, "", "42", [2]string{"lo", "00:00:00:00:00:00"}, nil, nil, nil)
	c.hostNetwork, c.trustLocal = true, true
	key := PMeta{SrcIP: "127.0.0.1", DstIP: "127.0.0.1", SrcPort: 18080, DstPort: 49152}
	push := func(direction int8, seq uint32, flags TCPFlag, payload []byte) {
		k := key
		if direction == directionRX {
			k.SrcPort, k.DstPort = k.DstPort, k.SrcPort
		}
		c.update(direction, &k, &PktTCPHdr{Seq: seq, Flags: flags, TS: 100, SrcMAC: "00:00:00:00:00:00", DstMAC: "00:00:00:00:00:00"}, int64(len(payload)+40), int64(len(payload)), payload, 1, false)
	}
	push(directionRX, 100, TCPSYN, nil)
	push(directionTX, 999, TCPSYN|TCPACK, nil)
	w := newTransactionH2Writer()
	request := append(transactionH2Settings(t), w.request(t, 1)...)
	push(directionRX, 101, TCPACK, request)
	_, v, ok := c.conns.pool.getMapAndV(key)
	if !ok || len(v.http2Info.active) != 1 || v.http2Info.elems[0].Direction != DIncoming {
		t.Fatal("server-side preface did not admit the incoming HTTP/2 request")
	}
	push(directionTX, 1000, TCPRST, nil)
	if len(v.http2Info.active) != 0 || !v.http2Info.h2dec.failed {
		t.Fatal("incoming HTTP/2 stream did not process termination")
	}
}

func TestHTTP2SplitPrefaceIgnoresOppositeSettings(t *testing.T) {
	for _, direction := range []int8{directionTX, directionRX} {
		h := NewH2Log()
		w := newTransactionH2Writer()
		prefix := transactionH2Settings(t)
		h.Handle(direction, prefix[:5], 5, &PktTCPHdr{Seq: 100, TS: 1}, nil, 0, 1)
		opposite := directionRX
		if direction == directionRX {
			opposite = directionTX
		}
		settings := prefix[len(H2MagicStr):]
		if h.ShouldHandle(opposite, settings, 0) {
			t.Fatal("opposite SETTINGS was admitted as a split preface")
		}
		h.Handle(direction, append(prefix[5:], w.request(t, 1)...), int64(len(prefix)-5), &PktTCPHdr{Seq: 105, TS: 2}, nil, 0, 2)
		if len(h.elems) != 1 || h.elems[0].reqSeq != 133 {
			t.Fatalf("direction=%d split preface lost request origin", direction)
		}
		if h.ShouldHandle(direction, nil, TCPACK) {
			t.Fatal("pure ACK unnecessarily entered HTTP/2 decoding")
		}
	}
}

func TestHTTP2PrefaceResolvesTCPRoleWithoutSYN(t *testing.T) {
	oldHTTP2, oldHTTP := enableL7HTTP2, enableL7HTTP
	enableL7HTTP2, enableL7HTTP = true, false
	defer func() { enableL7HTTP2, enableL7HTTP = oldHTTP2, oldHTTP }()
	for _, dir := range []int8{directionTX, directionRX} {
		c := NewTCPConns(nil, "", "42", [2]string{"eth0", "00:00:00:00:00:00"}, &portListen{}, nil, nil)
		c.hostNetwork, c.trustLocal = true, true
		key := PMeta{SrcIP: "10.23.0.1", DstIP: "10.23.0.2", SrcPort: 12000, DstPort: 45000}
		want := directionOutgoing
		if dir == directionRX {
			key.SrcPort, key.DstPort = key.DstPort, key.SrcPort
			want = directionIncoming
		}
		wire := append(transactionH2Settings(t), newTransactionH2Writer().request(t, 1)...)
		packet := key
		if dir == directionRX {
			packet.SrcIP, packet.DstIP = packet.DstIP, packet.SrcIP
			packet.SrcPort, packet.DstPort = packet.DstPort, packet.SrcPort
		}
		c.update(dir, &packet, &PktTCPHdr{Seq: 100, Flags: TCPACK, TS: 100, SrcMAC: "00:00:00:00:00:00", DstMAC: "00:00:00:00:00:00"}, int64(len(wire)+40), int64(len(wire)), wire, 1, false)
		_, value, ok := c.conns.pool.getMapAndV(key)
		if !ok || value.tcpInfo.direction != want {
			t.Fatalf("request direction=%d: missing HTTP/2 role: %+v", dir, value)
		}
	}
}
