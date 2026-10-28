//go:build linux

package l4log

import (
	"context"
	"io"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/google/gopacket/afpacket"
)

// Run as root in an isolated network namespace with its loopback interface up.
func TestNativeSharedCaptureProgressWhileOutputStalls(t *testing.T) {
	if os.Getenv("DK_EBPF_L4_CAPTURE_INTEGRATION") != "1" {
		t.Skip("requires isolated privileged network namespace")
	}
	if os.Geteuid() != 0 {
		t.Fatal("requires root")
	}
	old := enableNetlog
	enableNetlog = true
	// Registered first, restored after the later worker cleanup joins.
	t.Cleanup(func() { enableNetlog = old })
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
	entered, release := make(chan struct{}), make(chan struct{})
	var once, releaseOnce sync.Once
	c.feed = func(_ string, _ point.Category, pts []*point.Point) error {
		if len(pts) > maxFeedCount {
			t.Errorf("unbounded batch: %d", len(pts))
		}
		once.Do(func() { close(entered); <-release })
		return nil
	}
	go shared.run()
	gatherDone := make(chan struct{})
	go func() {
		defer close(gatherDone)
		ticker := time.NewTicker(50 * time.Millisecond)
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
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }); cancel(); <-gatherDone; shared.stop() })
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close() //nolint:errcheck
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = io.Copy(io.Discard, conn)
	}() //nolint:errcheck
	conn, err := net.Dial("tcp4", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	writerDone, writerStop := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(writerDone)
		body := make([]byte, 256)
		for {
			select {
			case <-writerStop:
				return
			default:
			}
			if _, err := conn.Write(body); err != nil {
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	t.Cleanup(func() { close(writerStop); _ = conn.Close(); <-writerDone; _ = listener.Close(); <-serverDone })
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("native capture produced no packet logs")
	}
	observed := func() int {
		c.conns.Lock()
		defer c.conns.Unlock()
		total := 0
		for _, pool := range []*connsMaps{&c.conns.pool, &c.conns.twoMSLPool} {
			for _, m := range pool.maps {
				for _, v := range m.m {
					total += int(v.tcpInfo.metric.BytesRead + v.tcpInfo.metric.BytesWritten)
				}
			}
		}
		return total
	}
	before := observed()
	deadline := time.Now().Add(time.Second)
	after := before
	for time.Now().Before(deadline) {
		after = observed()
		if after-before >= 16<<10 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if after-before < 16<<10 {
		t.Fatalf("shared reader stopped behind output: before=%d after=%d", before, after)
	}
	_, stats, err := h.SocketStats()
	if err != nil {
		t.Fatal(err)
	}
	if stats.Drops() != 0 {
		t.Fatalf("native ring dropped %d of %d packets", stats.Drops(), stats.Packets())
	}
	releaseOnce.Do(func() { close(release) })
	t.Logf("output stalled; shared reader advanced %d bytes; ring packets=%d drops=%d", after-before, stats.Packets(), stats.Drops())
}
