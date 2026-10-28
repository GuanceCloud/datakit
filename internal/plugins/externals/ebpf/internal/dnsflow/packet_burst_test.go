//go:build linux

package dnsflow

import (
	"context"
	"net"
	"os"
	"testing"
	"time"
)

// Use the same isolated namespace as TestNativeDNSExportBackpressure. Delaying
// the consumer makes the scheduling burst reproducible without changing capture.
func TestNativeDNSPacketBurst(t *testing.T) {
	if os.Getenv("DK_EBPF_DNS_EXPORT_STALL_TEST") != "1" {
		t.Skip("requires isolated privileged network namespace")
	}
	socket, err := NewTPacketDNS()
	if err != nil {
		t.Fatal(err)
	}
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(10, 88, 0, 2), Port: 53})
	if err != nil {
		socket.Close()
		t.Fatal(err)
	}
	defer server.Close()
	client, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(10, 88, 0, 1)})
	if err != nil {
		socket.Close()
		t.Fatal(err)
	}
	defer client.Close()
	deadline := time.Now().Add(10 * time.Second)
	if err := server.SetDeadline(deadline); err != nil {
		socket.Close()
		t.Fatal(err)
	}
	if err := client.SetDeadline(deadline); err != nil {
		socket.Close()
		t.Fatal(err)
	}
	tracer := NewDNSFlowTracer()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); tracer.readPacket(ctx, socket) }()
	stop := func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("native DNS reader did not stop")
		}
	}
	defer stop()
	request := []byte{0, 0, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0, 5, 'b', 'u', 'r', 's', 't', 4, 't', 'e', 's', 't', 0, 0, 1, 0, 1}
	response := make([]byte, 512)
	const transactions = 3000
	for n := 0; n < transactions; n++ {
		request[0], request[1] = byte(n>>8), byte(n)
		if _, err := client.WriteToUDP(request, server.LocalAddr().(*net.UDPAddr)); err != nil {
			t.Fatal(err)
		}
		count, peer, err := server.ReadFromUDP(response)
		if err != nil {
			t.Fatal(err)
		}
		response[2], response[3] = 0x81, 0x80
		if _, err := server.WriteToUDP(response[:count], peer); err != nil {
			t.Fatal(err)
		}
		if _, _, err := client.ReadFromUDP(response); err != nil {
			t.Fatal(err)
		}
	}
	stop()
	queued, bytes := len(tracer.pInfoCh), tracer.packetQueueBytes.Load()
	var agg FlowAgg
	for len(tracer.pInfoCh) > 0 {
		tracer.consumeDNSPacket(<-tracer.pInfoCh, &agg, nil)
	}
	total := 0
	for _, value := range agg.data {
		total += value.count
	}
	t.Logf("application_responses=%d captured_transactions=%d queued=%d queue_bytes=%d loss_epoch=%d",
		transactions, total, queued, bytes, tracer.lossEpoch.Load())
	if total != transactions || tracer.lossEpoch.Load() != 0 || tracer.statsMap.Len() != 0 || tracer.packetQueueBytes.Load() != 0 {
		t.Fatal("native DNS burst lost transactions or retained ownership")
	}
}
