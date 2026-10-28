//go:build linux

package dnsflow

import (
	"context"
	"net"
	"os"
	"sync"
	"testing"
	"time"
)

func TestDNSExportStallDoesNotStopMatching(t *testing.T) {
	tracer := NewDNSFlowTracer()
	ctx, cancel := context.WithCancel(context.Background())
	readerDone := make(chan struct{})
	close(readerDone)
	started, unblock, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(unblock) }) }
	total, batches := 0, 0
	go func() {
		defer close(done)
		tracer.runPackets(ctx, readerDone, nil, time.Millisecond, func(snapshot FlowAgg) {
			if batches == 0 {
				close(started)
				<-unblock
			}
			batches++
			for _, value := range snapshot.data {
				total += value.count
			}
		})
	}()
	defer func() {
		cancel()
		release()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("DNS export worker leaked")
		}
	}()
	waitDrained := func() {
		t.Helper()
		deadline := time.Now().Add(time.Second)
		for tracer.packetQueueBytes.Load() > 0 {
			if time.Now().After(deadline) {
				t.Fatal("blocked export stopped DNS packet matching")
			}
			time.Sleep(time.Millisecond)
		}
	}
	send := func(id int) {
		t.Helper()
		key := DNSQAKey{TransactionID: uint16(id), IsUDP: true, IsV4: true,
			ClientIP: [4]uint32{0, 0, 0, 0x0100000a}, ServerIP: [4]uint32{0, 0, 0, 0x0200000a},
			ClientPort: 12345, ServerPort: 53, Question: "stall.test", QuestionType: "A"}
		ts := time.Now()
		for _, info := range []*DNSPacketInfo{
			{Key: key, TS: ts, QueryDomain: key.Question, QueryType: "A"},
			{Key: key, TS: ts.Add(time.Millisecond), QR: true, QueryDomain: key.Question, QueryType: "A"},
		} {
			if !tracer.enqueueDNSPacket(ctx, info) {
				t.Fatal("paced DNS packet was dropped")
			}
		}
	}
	send(0)
	waitDrained()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("export did not start")
	}
	const transactions = 4096
	for n := 1; n <= transactions; n++ {
		send(n)
		if n%16 == 0 {
			waitDrained()
		}
	}
	waitDrained()
	if tracer.lossEpoch.Load() != 0 {
		t.Fatal("export stall became capture loss")
	}
	cancel()
	release()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown did not drain both windows")
	}
	if total != transactions+1 || tracer.statsMap.Len() != 0 || tracer.packetQueueBytes.Load() != 0 {
		t.Fatalf("DNS windows lost/doubled data or retained ownership: count=%d batches=%d pending=%d bytes=%d",
			total, batches, tracer.statsMap.Len(), tracer.packetQueueBytes.Load())
	}
}

// Run in a disposable network namespace with 10.88.0.1/32 and 10.88.0.2/32
// on loopback. The capture socket and decoder are real; only the export sink
// is deliberately stalled, keeping the application workload identical.
func TestNativeDNSExportBackpressure(t *testing.T) {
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
	go func() {
		buf := make([]byte, 512)
		for {
			n, peer, err := server.ReadFromUDP(buf)
			if err != nil {
				return
			}
			if n < 12 {
				continue
			}
			buf[2], buf[3] = 0x81, 0x80
			if _, err := server.WriteToUDP(buf[:n], peer); err != nil {
				return
			}
		}
	}()
	client, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(10, 88, 0, 1)})
	if err != nil {
		socket.Close()
		t.Fatal(err)
	}
	defer client.Close()
	tracer := NewDNSFlowTracer()
	ctx, cancel := context.WithCancel(context.Background())
	readerDone, done, started, unblock := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() { defer close(readerDone); tracer.readPacket(ctx, socket) }()
	total, batches := 0, 0
	var once sync.Once
	release := func() { once.Do(func() { close(unblock) }) }
	go func() {
		defer close(done)
		tracer.runPackets(ctx, readerDone, nil, 20*time.Millisecond, func(snapshot FlowAgg) {
			if batches == 0 {
				close(started)
				<-unblock
			}
			batches++
			for _, v := range snapshot.data {
				total += v.count
			}
		})
	}()
	defer func() {
		cancel()
		release()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("native DNS shutdown stalled")
		}
	}()
	request := []byte{0, 0, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0, 5, 's', 't', 'a', 'l', 'l', 4, 't', 'e', 's', 't', 0, 0, 1, 0, 1}
	response := make([]byte, 512)
	send := func(id int) {
		t.Helper()
		request[0], request[1] = byte(id>>8), byte(id)
		if err := client.SetDeadline(time.Now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		if _, err := client.WriteToUDP(request, server.LocalAddr().(*net.UDPAddr)); err != nil {
			t.Fatal(err)
		}
		if _, _, err := client.ReadFromUDP(response); err != nil {
			t.Fatal(err)
		}
	}
	send(0)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("native capture did not reach sink")
	}
	const transactions = 1500
	for n := 1; n <= transactions; n++ {
		send(n)
		time.Sleep(500 * time.Microsecond)
	}
	cancel()
	release()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("native capture drain stalled")
	}
	t.Logf("application_responses=%d captured_transactions=%d capture_loss_epoch=%d pending=%d queue_bytes=%d", transactions+1, total, tracer.lossEpoch.Load(), tracer.statsMap.Len(), tracer.packetQueueBytes.Load())
	if total != transactions+1 || tracer.lossEpoch.Load() != 0 || tracer.statsMap.Len() != 0 || tracer.packetQueueBytes.Load() != 0 {
		t.Fatal("export stall lost real DNS transactions")
	}
}
