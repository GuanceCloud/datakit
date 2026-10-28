//go:build linux

package dnsflow

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/gopacket"
	"github.com/google/gopacket/afpacket"
	"github.com/google/gopacket/layers"
	"golang.org/x/net/bpf"
)

type dnsDrainFixture struct {
	packets   [][]byte
	stopped   bool
	stopError error
}

func (socket *dnsDrainFixture) SetBPF(_ []bpf.RawInstruction) error {
	socket.stopped = true
	return socket.stopError
}
func (socket *dnsDrainFixture) ZeroCopyReadPacketData() ([]byte, gopacket.CaptureInfo, error) {
	if len(socket.packets) == 0 {
		return nil, gopacket.CaptureInfo{}, afpacket.ErrTimeout
	}
	packet := socket.packets[0]
	socket.packets = socket.packets[1:]
	return packet, gopacket.CaptureInfo{Timestamp: time.Now()}, nil
}
func dnsShutdownResponse(t *testing.T) []byte {
	t.Helper()
	eth := &layers.Ethernet{SrcMAC: net.HardwareAddr{1, 2, 3, 4, 5, 6}, DstMAC: net.HardwareAddr{6, 5, 4, 3, 2, 1}, EthernetType: layers.EthernetTypeIPv4}
	ip := &layers.IPv4{Version: 4, IHL: 5, TTL: 64, Protocol: layers.IPProtocolUDP, SrcIP: net.IPv4(10, 0, 0, 2), DstIP: net.IPv4(10, 0, 0, 1)}
	udp := &layers.UDP{SrcPort: 53, DstPort: 12345}
	if err := udp.SetNetworkLayerForChecksum(ip); err != nil {
		t.Fatal(err)
	}
	payload := make([]byte, 12)
	binary.BigEndian.PutUint16(payload, 42)
	payload[2] = 0x80
	payload[3] = 2
	buffer := gopacket.NewSerializeBuffer()
	if err := gopacket.SerializeLayers(buffer, gopacket.SerializeOptions{FixLengths: true, ComputeChecksums: true}, eth, ip, udp, gopacket.Payload(payload)); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}
func TestDNSShutdownDrainsCapturedResponse(t *testing.T) {
	tracer := NewDNSFlowTracer()
	reader := tracer.newPacketReader()
	key := DNSQAKey{NetNS: reader.netns, IsUDP: true, IsV4: true, TransactionID: 42, ClientPort: 12345, ServerPort: 53,
		ClientIP: conv2arr(net.IPv4(10, 0, 0, 1).To4()), ServerIP: conv2arr(net.IPv4(10, 0, 0, 2).To4()), Question: "tail.test", QuestionType: "A", QuestionClass: 1}
	tracer.updateDNSStats(&DNSPacketInfo{Key: key, TS: time.Now(), QueryDomain: key.Question, QueryType: "A"}, nil)
	socket := &dnsDrainFixture{packets: [][]byte{dnsShutdownResponse(t)}}
	tracer.drainDNSPackets(socket, reader)
	if !socket.stopped || len(tracer.pInfoCh) != 1 || tracer.packetQueueBytes.Load() == 0 {
		t.Fatal("captured tail lost")
	}
	var agg FlowAgg
	tracer.consumeDNSPacket(<-tracer.pInfoCh, &agg, nil)
	if tracer.statsMap.Len() != 0 || tracer.packetQueueBytes.Load() != 0 || agg.Len() != 1 {
		t.Fatal("shutdown response not handed off", agg.Len())
	}
}
func TestDNSShutdownFilterFailureCreatesGap(t *testing.T) {
	tracer := NewDNSFlowTracer()
	key := DNSQAKey{TransactionID: 42}
	tracer.statsMap.Set(key, DNSStats{TS: time.Now().Add(-time.Minute)})
	tracer.drainDNSPackets(&dnsDrainFixture{stopError: errors.New("cannot stop capture")}, tracer.newPacketReader())
	if tracer.lossEpoch.Load() == 0 || len(tracer.checkTimeoutDNSQuery()) != 0 {
		t.Fatal("stop failure became timeout")
	}
}

func TestNativeDNSCaptureShutdownTail(t *testing.T) {
	if os.Getenv("DK_EBPF_NATIVE_TEST") != "1" {
		t.Skip("isolated native VM only")
	}
	tracer := NewDNSFlowTracer()
	reader := tracer.newPacketReader()
	socket, err := NewTPacketDNS()
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 53})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	client, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	key := DNSQAKey{NetNS: reader.netns, IsUDP: true, IsV4: true, TransactionID: 42,
		ClientPort: uint16(client.LocalAddr().(*net.UDPAddr).Port), ServerPort: 53,
		ClientIP: conv2arr(net.IPv4(127, 0, 0, 1).To4()), ServerIP: conv2arr(net.IPv4(127, 0, 0, 1).To4()),
		Question: "native-tail.test", QuestionType: "A", QuestionClass: 1}
	tracer.updateDNSStats(&DNSPacketInfo{Key: key, TS: time.Now(), QueryDomain: key.Question, QueryType: "A"}, nil)
	payload := make([]byte, 12)
	binary.BigEndian.PutUint16(payload, 42)
	payload[2] = 0x80
	payload[3] = 2
	if _, err := server.WriteToUDP(payload, client.LocalAddr().(*net.UDPAddr)); err != nil {
		t.Fatal(err)
	}
	if err := client.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := client.ReadFromUDP(make([]byte, 64)); err != nil {
		t.Fatal(err)
	}
	tracer.drainDNSPackets(socket, reader)
	tracer.finalDNSPacketStats(socket)
	if len(tracer.pInfoCh) == 0 {
		t.Fatal("native ring tail not drained")
	}
	matched := 0
	for len(tracer.pInfoCh) > 0 {
		info := <-tracer.pInfoCh
		if stats := tracer.updateDNSStats(info, nil); stats != nil {
			if stats.RCODE != 2 || stats.QueryDomain != "native-tail.test" {
				t.Fatal("wrong native response", stats)
			}
			matched++
		}
		tracer.releaseDNSPacket(info)
	}
	// Normal DNS aggregation intentionally filters loopback; verify the actual
	// response handoff and ownership here, independently of that output policy.
	if tracer.statsMap.Len() != 0 || tracer.packetQueueBytes.Load() != 0 || matched != 1 {
		t.Fatal("native tail handoff inaccurate", matched, tracer.statsMap.Len(), tracer.lossEpoch.Load())
	}
}

func TestNativeDNSCaptureCancelsContinuousInvalidTraffic(t *testing.T) {
	if os.Getenv("DK_EBPF_NATIVE_TEST") != "1" {
		t.Skip("isolated native VM only")
	}
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 53})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	client, err := net.DialUDP("udp4", nil, server.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	socket, err := NewTPacketDNS()
	if err != nil {
		t.Fatal(err)
	}
	tracer := NewDNSFlowTracer()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); tracer.readPacket(ctx, socket) }()
	stop, writerDone := make(chan struct{}), make(chan struct{})
	var sent atomic.Int64
	go func() {
		defer close(writerDone)
		for {
			select {
			case <-stop:
				return
			default:
			}
			for range 32 {
				if _, err := client.Write([]byte{0xde, 0xad, 0xbe, 0xef}); err != nil {
					return
				}
				sent.Add(1)
			}
			time.Sleep(time.Millisecond)
		}
	}()
	drainDone := make(chan struct{})
	go func() {
		defer close(drainDone)
		var buf [64]byte
		for {
			if _, err := server.Read(buf[:]); err != nil {
				return
			}
		}
	}()
	defer func() {
		cancel()
		close(stop)
		client.Close()
		server.Close()
		<-writerDone
		<-drainDone
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("reader did not terminate after traffic stopped")
		}
	}()
	deadline := time.Now().Add(time.Second)
	for sent.Load() < 1024 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if sent.Load() < 1024 {
		t.Fatal("continuous invalid DNS workload did not start")
	}
	_, stats, err := socket.SocketStats()
	if err != nil || stats.Packets() == 0 {
		t.Fatal("native packet socket did not capture invalid traffic", err)
	}
	cancel()
	// Keep traffic running through the assertion: cancellation must not depend
	// on a valid DNS message or an idle poll timeout.
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("continuous successful reads ignored cancellation")
	}
	if len(tracer.pInfoCh) != 0 {
		t.Fatal("invalid packets unexpectedly became DNS records")
	}
}

func TestPacketStatsWrapStillInvalidatesDNSLossEpoch(t *testing.T) {
	if got := packetStatsDelta(2, 0xffffffff); got != 3 {
		t.Fatalf("wrapped drop delta = %d, want 3", got)
	}
	if got := packetStatsDelta(2, 2); got != 0 {
		t.Fatalf("unchanged drop delta = %d, want 0", got)
	}
}
