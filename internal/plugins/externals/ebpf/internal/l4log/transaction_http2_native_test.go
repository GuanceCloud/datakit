//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l4log

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/google/gopacket/afpacket"
	"golang.org/x/net/http2"
)

func TestNativeHTTP2BidirectionalCancellation(t *testing.T) {
	runNativeHTTP2BidirectionalCancellation(t, false)
}

func TestNativeHTTP2DefaultGatherBurst(t *testing.T) {
	runNativeHTTP2BidirectionalCancellation(t, true)
}

func runNativeHTTP2BidirectionalCancellation(t *testing.T, burst bool) {
	t.Helper()
	if os.Getenv("DK_EBPF_L4_CAPTURE_INTEGRATION") != "1" {
		t.Skip("requires an isolated privileged network namespace")
	}
	if os.Geteuid() != 0 {
		t.Fatal("requires root")
	}
	oldLog, oldHTTP, oldHTTP2 := enableNetlog, enableL7HTTP, enableL7HTTP2
	enableNetlog, enableL7HTTP, enableL7HTTP2 = true, false, true
	t.Cleanup(func() { enableNetlog, enableL7HTTP, enableL7HTTP2 = oldLog, oldHTTP, oldHTTP2 })
	nic, err := net.InterfaceByName("lo")
	if err != nil {
		t.Fatal(err)
	}
	h, err := newRawsocket(newBPFFilter(), afpacket.OptInterface("lo"), afpacket.OptNumBlocks(8))
	if err != nil {
		t.Fatal(err)
	}
	c := NewTCPConns(nil, "", "42", [2]string{"lo", "00:00:00:00:00:00"}, nil, nil, nil)
	c.hostNetwork, c.trustLocal = true, true
	ctx, cancel := context.WithCancel(context.Background())
	shared := &hostPeerSharedCapture{ctx: ctx, cancel: cancel, h: h, ns: "42", routes: map[int]*TCPConns{nic.Index: c}, done: make(chan struct{})}
	type observation struct {
		count, status   int
		reqSeq, respSeq string
	}
	var mu sync.Mutex
	var peakRetained int64
	observed := map[string]observation{}
	c.feed = func(_ string, _ point.Category, pts []*point.Point) error {
		if burst {
			time.Sleep(time.Millisecond)
		}
		mu.Lock()
		defer mu.Unlock()
		peakRetained = max(peakRetained, c.completedBudget.used.Load())
		for _, pt := range pts {
			if pt.Name() != "bpf_net_l7_log" {
				continue
			}
			var decoded http2LogMessage
			text, ok := pt.Get("message").(string)
			if !ok {
				return fmt.Errorf("missing HTTP/2 message")
			}
			if err := json.Unmarshal([]byte(text), &decoded); err != nil {
				return err
			}
			elem := decoded.HTTP2
			if elem == nil || elem.Path != "/request" {
				continue
			}
			key := fmt.Sprintf("%s/%d", elem.Direction, elem.StreamID)
			value := observed[key]
			value.count++
			value.status = elem.StatusCode
			value.reqSeq, _ = pt.Get("req_seq").(string)
			value.respSeq, _ = pt.Get("resp_seq").(string)
			observed[key] = value
		}
		return nil
	}
	go shared.run()
	gatherDone := make(chan struct{})
	go func() {
		defer close(gatherDone)
		if burst {
			c.Gather(ctx, []string{"127.0.0.1"}, time.Minute)
			return
		}
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				c._Gather([]string{"127.0.0.1"})
			}
		}
	}()
	t.Cleanup(func() { cancel(); <-gatherDone; shared.stop() })
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close() //nolint:errcheck
	total := 2048
	if burst {
		total = 4096
	}
	const batch = 32
	serverDone := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			serverDone <- err
			return
		}
		defer conn.Close() //nolint:errcheck
		if err := conn.SetDeadline(time.Now().Add(45 * time.Second)); err != nil {
			serverDone <- err
			return
		}
		framer := http2.NewFramer(conn, conn)
		if err := framer.WriteSettings(); err != nil {
			serverDone <- err
			return
		}
		preface := make([]byte, len(http2.ClientPreface))
		if _, err := io.ReadFull(conn, preface); err != nil {
			serverDone <- err
			return
		}
		if string(preface) != http2.ClientPreface {
			serverDone <- fmt.Errorf("invalid client preface")
			return
		}
		count := 0
		for count < total {
			frame, err := framer.ReadFrame()
			if err != nil {
				serverDone <- err
				return
			}
			header, ok := frame.(*http2.HeadersFrame)
			if !ok {
				continue
			}
			count++
			if header.StreamID%4 == 3 {
				if err := framer.WriteHeaders(http2.HeadersFrameParam{StreamID: header.StreamID, EndHeaders: true, EndStream: true, BlockFragment: []byte{0x88}}); err != nil {
					serverDone <- err
					return
				}
			}
		}
		serverDone <- nil
	}()
	conn, err := net.Dial("tcp4", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close() //nolint:errcheck
	if err := conn.SetDeadline(time.Now().Add(45 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(conn, http2.ClientPreface[:5]); err != nil {
		t.Fatal(err)
	}
	framer := http2.NewFramer(conn, conn)
	frame, err := framer.ReadFrame()
	if err != nil {
		t.Fatal(err)
	}
	if frame.Header().Type != http2.FrameSettings {
		t.Fatal("server did not send SETTINGS")
	}
	var initial bytes.Buffer
	initial.WriteString(http2.ClientPreface[5:])
	initialFramer := http2.NewFramer(&initial, nil)
	if err := initialFramer.WriteSettings(); err != nil {
		t.Fatal(err)
	}
	if err := initialFramer.WriteSettingsAck(); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write(initial.Bytes()); err != nil {
		t.Fatal(err)
	}
	w := newTransactionH2Writer()
	for start := 0; start < total; start += batch {
		var wire bytes.Buffer
		writer := http2.NewFramer(&wire, nil)
		for i := start; i < start+batch; i++ {
			id := uint32(2*i + 1)
			wire.Write(w.request(t, id))
			if i%2 == 0 {
				if err := writer.WriteRSTStream(id, http2.ErrCodeCancel); err != nil {
					t.Fatal(err)
				}
			}
		}
		if _, err := conn.Write(wire.Bytes()); err != nil {
			t.Fatal(err)
		}
		for remaining := batch / 2; remaining > 0; {
			frame, err := framer.ReadFrame()
			if err != nil {
				t.Fatal(err)
			}
			if header, ok := frame.(*http2.HeadersFrame); ok {
				if header.StreamID%4 != 3 {
					t.Fatalf("canceled stream received a response: %d", header.StreamID)
				}
				remaining--
			}
		}
		if !burst {
			deadline := time.Now().Add(3 * time.Second)
			for {
				mu.Lock()
				count := len(observed)
				mu.Unlock()
				if count >= (start+batch)*2 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("bidirectional records=%d, expected %d", count, (start+batch)*2)
				}
				time.Sleep(5 * time.Millisecond)
			}
		}
	}
	if err := <-serverDone; err != nil {
		t.Fatal(err)
	}
	if burst {
		deadline := time.Now().Add(12 * time.Second)
		for {
			mu.Lock()
			count := len(observed)
			mu.Unlock()
			if count >= total*2 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("default gather burst observed=%d", count)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	mu.Lock()
	for i := 0; i < total; i++ {
		id := 2*i + 1
		client, server := observed[fmt.Sprintf("%s/%d", DOutging, id)], observed[fmt.Sprintf("%s/%d", DIncoming, id)]
		status := 200
		if i%2 == 0 {
			status = 0
		}
		if client.count != 1 || server.count != 1 || client.status != status || server.status != status || client.reqSeq == "" || client.reqSeq == "0" || client.reqSeq != server.reqSeq || client.respSeq != server.respSeq {
			mu.Unlock()
			t.Fatalf("stream=%d client=%+v server=%+v", id, client, server)
		}
	}
	mu.Unlock()
	_, stats, err := h.SocketStats()
	if err != nil {
		t.Fatal(err)
	}
	if stats.Drops() != 0 {
		t.Fatalf("packet ring drops=%d", stats.Drops())
	}
	c.gatherMu.Lock()
	defer c.gatherMu.Unlock()
	c.conns.Lock()
	pending := 0
	for _, pool := range []*connsMaps{&c.conns.pool, &c.conns.twoMSLPool} {
		for _, m := range pool.maps {
			for _, v := range m.m {
				pending += len(v.http2Info.active) + len(v.http2Info.elems)
			}
		}
	}
	c.conns.Unlock()
	if retained := c.completedBudget.used.Load(); retained != 0 {
		t.Fatalf("completed payload reservation leaked: %d bytes", retained)
	}
	if pending != 0 {
		t.Fatalf("HTTP/2 owners retained after closure: %d", pending)
	}
	t.Logf("observed_completed_retention_high_water=%d bytes budget=%d", peakRetained, completedL7Bytes)
	t.Logf("streams=%d canceled=%d successful=%d encoded_both_sides=%d ring_packets=%d drops=%d pending=%d", total, total/2, total/2, total*2, stats.Packets(), stats.Drops(), pending)
}
