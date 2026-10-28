//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l4log

import (
	"bytes"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/net/http2"
)

func TestCaptureHandshakeKeepsApplicationStateLazy(t *testing.T) {
	oldHTTP, oldH2 := enableL7HTTP, enableL7HTTP2
	enableL7HTTP, enableL7HTTP2 = true, true
	t.Cleanup(func() { enableL7HTTP, enableL7HTTP2 = oldHTTP, oldH2 })
	c, key, ts := newGenerationFixture()
	sendGenerationHandshake(c, key, 100, 500, ts)
	_, v, ok := c.conns.pool.getMapAndV(key)
	require.True(t, ok)
	require.Nil(t, v.httpInfo)
	require.Nil(t, v.http2Info)
	require.Nil(t, v.tlsSNI)
	request := "GET /ready HTTP/1.1\r\nHost: example.com\r\n\r\n"
	sendGenerationPacket(c, key, generationPacket{directionTX, 101, 501, TCPACK, request}, ts+3)
	require.NotNil(t, v.httpInfo)
	require.True(t, v.httpInfo.isHTTP)
	require.Nil(t, v.http2Info, "HTTP/1 must not create an HTTP/2 parser")
	require.Nil(t, v.tlsSNI, "completed negative TLS probe must release its state")
	require.True(t, v.tlsSNIDone)
}

func TestLazyHTTP2ProbePreservesAdmissionBudget(t *testing.T) {
	for _, count := range []int{0, http2ProbePacketBudget - 1, http2ProbePacketBudget} {
		var direct HTTP2Log
		var v PValue
		for i := 0; i < count; i++ {
			payload := []byte("not h2")
			require.False(t, direct.ShouldHandle(directionTX, payload, 0))
			require.Nil(t, v.http2ForPacket(payload))
		}
		payload := []byte(H2MagicStr[:3])
		expected := direct.ShouldHandle(directionTX, payload, 0)
		h := v.http2ForPacket(payload)
		require.Equal(t, expected, h != nil, "probe packets=%d", count)
		if h != nil {
			require.True(t, h.ShouldHandle(directionTX, payload, 0))
		}
	}
}

func TestPlaintextDoesNotAllocateTLSProbe(t *testing.T) {
	var v PValue
	key := PMeta{DstIP: "10.0.0.2", DstPort: 80}
	v.observeTLSSNI(directionTX, []byte("G"), &key, "42")
	require.Nil(t, v.tlsSNI)
	require.True(t, v.tlsSNIDone)
}

func TestTLSProbeReleasesStateAfterFragmentedHello(t *testing.T) {
	var v PValue
	key := PMeta{SrcIP: "10.0.0.1", DstIP: "10.0.0.2", DstPort: 443}
	hello := mustBuildTLSClientHello("lazy.example.com")
	v.observeTLSSNI(directionTX, hello[:4], &key, "42")
	require.NotNil(t, v.tlsSNI)
	require.False(t, v.tlsSNIDone)
	v.observeTLSSNI(directionTX, hello[4:], &key, "42")
	require.Nil(t, v.tlsSNI)
	require.True(t, v.tlsSNIDone)
	v.observeTLSSNI(directionTX, hello, &key, "42")
	require.Nil(t, v.tlsSNI, "later packets must not restart the completed probe")
}

func TestTCPChunkReuseKeepsDetachedSnapshotIndependent(t *testing.T) {
	t.Setenv(envNetlogMaxChunksPerConn, "2")
	netlogMemoryConfigOnce = sync.Once{}
	t.Cleanup(func() { netlogMemoryConfigOnce = sync.Once{} })
	old := enableNetlog
	enableNetlog = true
	t.Cleanup(func() { enableNetlog = old })
	key, v, c, _, _ := benchmarkConnContext()
	now := time.Now().UnixNano()
	oldest := v.tcpInfo.GetPktChunk(true, false)
	oldest.TimePos = 1
	oldest.TCPSreries = append(oldest.TCPSreries, packetTCPHeader{TS: 1, Seq: 91})
	tail := v.tcpInfo.GetPktChunk(true, true)
	tail.TimePos = now
	tail.TCPSreries = append(tail.TCPSreries, packetTCPHeader{TS: 0})
	snapshot := c.detachNetworkLog(key, v, false, now, nil)
	require.Len(t, snapshot.chunks, 1)
	require.Same(t, oldest, snapshot.chunks[0])
	first := v.tcpInfo.GetPktChunk(true, true)
	var reused *PktChunk
	for i := 0; i < 100; i++ {
		reused = v.tcpInfo.GetPktChunk(true, true)
		require.True(t, reused == tail || reused == first)
		require.Zero(t, reused.TimePos)
		require.Empty(t, reused.TCPSreries)
		reused.TimePos = int64(i + 10)
		reused.TCPSreries = append(reused.TCPSreries, packetTCPHeader{TS: int64(i + 1)})
	}
	require.Equal(t, int64(1), oldest.TimePos)
	require.Equal(t, uint32(91), oldest.TCPSreries[0].Seq)
	require.Equal(t, int64(1), oldest.ChunkID)
}

func BenchmarkTCPChunkRollover(b *testing.B) {
	var log TCPLog
	for i := 0; i < netlogMaxChunksPerConn()+2; i++ {
		chunk := log.GetPktChunk(true, true)
		for range tcpPktLimitPerChunk {
			chunk.TCPSreries = append(chunk.TCPSreries, packetTCPHeader{TS: 1})
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		chunk := log.GetPktChunk(true, true)
		for range tcpPktLimitPerChunk {
			chunk.TCPSreries = append(chunk.TCPSreries, packetTCPHeader{TS: 1})
		}
	}
}

func TestOversizedInitialHTTP2HeaderRejectsAndReleasesState(t *testing.T) {
	for _, kind := range []http2.FrameType{http2.FrameHeaders, http2.FramePushPromise} {
		for _, truncated := range []bool{false, true} {
			name := kind.String()
			if truncated {
				name += "/truncated"
			}
			t.Run(name, func(t *testing.T) {
				var wire bytes.Buffer
				frame := http2.NewFramer(&wire, nil)
				block := make([]byte, 512<<10)
				var err error
				if kind == http2.FramePushPromise {
					err = frame.WritePushPromise(http2.PushPromiseParam{StreamID: 1, PromiseID: 2, BlockFragment: block})
				} else {
					err = frame.WriteHeaders(http2.HeadersFrameParam{StreamID: 1, BlockFragment: block})
				}
				if err != nil {
					t.Fatal(err)
				}
				payload := wire.Bytes()
				if truncated {
					payload = payload[:9]
				}
				dec := NewH2Dec()
				if _, err = dec.Decode(true, payload); err == nil {
					t.Fatal("oversized first fragment bypassed the header limit")
				}
				if !dec.failed || dec.BufferedBytes() != 0 || dec.h2Framer != nil {
					t.Fatal("rejected frame retained parser backing")
				}
			})
		}
	}
}
