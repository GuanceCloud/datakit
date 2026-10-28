//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l4log

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/google/gopacket/afpacket"
)

// This exercises packet socket -> shared reader -> TCP tracking -> HTTP
// ownership -> concurrent snapshots -> encoded Points. The namespace must be
// isolated so unrelated traffic cannot change the accounting oracle.
func TestNativeHTTPTransactionRoundtrip(t *testing.T) {
	runNativeHTTPTransactionRoundtrip(t, false)
}

func TestNativeHTTPDefaultGatherBurst(t *testing.T) {
	runNativeHTTPTransactionRoundtrip(t, true)
}

func runNativeHTTPTransactionRoundtrip(t *testing.T, burst bool) {
	t.Helper()
	if os.Getenv("DK_EBPF_L4_CAPTURE_INTEGRATION") != "1" {
		t.Skip("requires an isolated privileged network namespace")
	}
	if os.Geteuid() != 0 {
		t.Fatal("requires root")
	}
	oldLog, oldHTTP, oldHTTP2 := enableNetlog, enableL7HTTP, enableL7HTTP2
	enableNetlog, enableL7HTTP, enableL7HTTP2 = true, true, false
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
		count          int
		status, tx, rx int64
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
			var decoded httpLogMessage
			message, ok := pt.Get("message").(string)
			if !ok {
				return fmt.Errorf("HTTP log missing message")
			}
			if err := json.Unmarshal([]byte(message), &decoded); err != nil {
				return err
			}
			elem := decoded.HTTP
			if elem == nil {
				continue
			}
			if elem.Direction != DOutging || !strings.HasPrefix(elem.Path, "/native-transaction/") {
				continue
			}
			value := observed[elem.Path]
			value.count++
			value.status = int64(elem.StatusCode)
			value.tx, _ = pt.Get("tx_bytes").(int64)
			value.rx, _ = pt.Get("rx_bytes").(int64)
			observed[elem.Path] = value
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
	request := func(i int) string {
		return fmt.Sprintf("GET /native-transaction/%d HTTP/1.1\r\nHost: example.test\r\n\r\n", i)
	}
	response := func(i int) string { return fmt.Sprintf("HTTP/1.1 %d OK\r\nContent-Length: 4\r\n\r\nbody", 200+i%2) }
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
		reader := bufio.NewReader(conn)
		for start := 0; start < total; start += batch {
			var replies strings.Builder
			for i := start; i < start+batch; i++ {
				req, err := http.ReadRequest(reader)
				if err != nil {
					serverDone <- err
					return
				}
				if req.URL.Path != fmt.Sprintf("/native-transaction/%d", i) {
					serverDone <- fmt.Errorf("request order at %d: %s", i, req.URL.Path)
					return
				}
				if err := req.Body.Close(); err != nil {
					serverDone <- err
					return
				}
				replies.WriteString(response(i))
			}
			if _, err := io.WriteString(conn, replies.String()); err != nil {
				serverDone <- err
				return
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
	reader := bufio.NewReader(conn)
	for start := 0; start < total; start += batch {
		var requests strings.Builder
		for i := start; i < start+batch; i++ {
			requests.WriteString(request(i))
		}
		wire := requests.String()
		// A split first header followed by coalesced pipeline requests.
		for _, part := range []string{wire[:7], wire[7:]} {
			if _, err := io.WriteString(conn, part); err != nil {
				t.Fatal(err)
			}
		}
		for i := start; i < start+batch; i++ {
			resp, err := http.ReadResponse(reader, &http.Request{Method: "GET"})
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(resp.Body)
			closeErr := resp.Body.Close()
			if err != nil || closeErr != nil || string(body) != "body" || resp.StatusCode != 200+i%2 {
				t.Fatalf("response %d: status=%d body=%q read=%v close=%v", i, resp.StatusCode, body, err, closeErr)
			}
		}
		if !burst {
			deadline := time.Now().Add(3 * time.Second)
			for {
				mu.Lock()
				count := len(observed)
				mu.Unlock()
				if count >= start+batch {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("encoded transactions=%d, want at least %d", count, start+batch)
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
			if count >= total {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("default gather burst observed=%d", count)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	mu.Lock()
	var txBytes, rxBytes int64
	for i := 0; i < total; i++ {
		got := observed[fmt.Sprintf("/native-transaction/%d", i)]
		if got.count != 1 || got.status != int64(200+i%2) || got.tx != int64(len(request(i))) || got.rx != int64(len(response(i))) {
			mu.Unlock()
			t.Fatalf("transaction %d: %+v", i, got)
		}
		txBytes += got.tx
		rxBytes += got.rx
	}
	mu.Unlock()
	_, stats, err := h.SocketStats()
	if err != nil {
		t.Fatal(err)
	}
	if stats.Drops() != 0 {
		t.Fatalf("packet ring dropped %d of %d packets", stats.Drops(), stats.Packets())
	}
	c.gatherMu.Lock()
	defer c.gatherMu.Unlock()
	c.conns.Lock()
	pending := 0
	for _, pool := range []*connsMaps{&c.conns.pool, &c.conns.twoMSLPool} {
		for _, m := range pool.maps {
			for _, v := range m.m {
				pending += len(v.httpInfo.requests) + len(v.httpInfo.elems)
			}
		}
	}
	c.conns.Unlock()
	if retained := c.completedBudget.used.Load(); retained != 0 {
		t.Fatalf("completed payload reservation leaked: %d bytes", retained)
	}
	if pending != 0 {
		t.Fatalf("completed HTTP ownership retained %d records", pending)
	}
	t.Logf("observed_completed_retention_high_water=%d bytes budget=%d", peakRetained, completedL7Bytes)
	t.Logf("transactions=%d tx_bytes=%d rx_bytes=%d ring_packets=%d drops=%d pending=%d", total, txBytes, rxBytes, stats.Packets(), stats.Drops(), pending)
}
