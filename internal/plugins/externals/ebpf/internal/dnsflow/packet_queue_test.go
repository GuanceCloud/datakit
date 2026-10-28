//go:build linux

package dnsflow

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/google/gopacket/layers"
)

func TestDNSPacketBurstUsesByteBudget(t *testing.T) {
	tracer := NewDNSFlowTracer()
	ctx := context.Background()
	const transactions = 3000
	for n := 0; n < transactions; n++ {
		key := DNSQAKey{TransactionID: uint16(n), IsUDP: true,
			Question: "burst.test", QuestionType: "A"}
		ts := time.Now()
		for _, info := range []*DNSPacketInfo{
			{Key: key, TS: ts, QueryDomain: key.Question, QueryType: key.QuestionType},
			{Key: key, TS: ts.Add(time.Millisecond), QR: true, QueryDomain: key.Question, QueryType: key.QuestionType},
		} {
			if !tracer.enqueueDNSPacket(ctx, info) {
				t.Fatalf("burst rejected with byte budget available: queued=%d bytes=%d limit=%d",
					len(tracer.pInfoCh), tracer.packetQueueBytes.Load(), dnsPacketQueueByteLimit)
			}
		}
	}
	t.Logf("queued=%d bytes=%d limit=%d", len(tracer.pInfoCh), tracer.packetQueueBytes.Load(), dnsPacketQueueByteLimit)
	var agg FlowAgg
	for len(tracer.pInfoCh) > 0 {
		tracer.consumeDNSPacket(<-tracer.pInfoCh, &agg, nil)
	}
	total := 0
	for _, value := range agg.data {
		total += value.count
	}
	if total != transactions || tracer.lossEpoch.Load() != 0 || tracer.statsMap.Len() != 0 || tracer.packetQueueBytes.Load() != 0 {
		t.Fatalf("burst lost transactions or ownership: total=%d loss=%d pending=%d bytes=%d",
			total, tracer.lossEpoch.Load(), tracer.statsMap.Len(), tracer.packetQueueBytes.Load())
	}
}

func TestDNSPacketQueueBytesAndLossBoundary(t *testing.T) {
	tracer := NewDNSFlowTracer()
	key := DNSQAKey{TransactionID: 42, Question: "original.test", QuestionType: "A"}
	tracer.updateDNSStats(&DNSPacketInfo{Key: key, TS: time.Now()}, nil)
	large := strings.Repeat("x", 255)
	accepted := 0
	for n := 0; n < 1024; n++ {
		info := &DNSPacketInfo{Answers: make([]dnsAnswer, 4096)}
		for i := range info.Answers {
			info.Answers[i].name = large
			info.Answers[i].cname = large
		}
		if !tracer.enqueueDNSPacket(context.Background(), info) {
			break
		}
		accepted++
	}
	if accepted == 0 || accepted >= 1024 || tracer.packetQueueBytes.Load() > dnsPacketQueueByteLimit || tracer.lossEpoch.Load() != 1 {
		t.Fatal("queue budget did not bound retained answer metadata", accepted, tracer.packetQueueBytes.Load(), tracer.lossEpoch.Load())
	}
	if len(tracer.checkTimeoutDNSQuery()) != 0 || tracer.statsMap.Len() != 0 {
		t.Fatal("loss became DNS timeout")
	}
	for len(tracer.pInfoCh) > 0 {
		tracer.releaseDNSPacket(<-tracer.pInfoCh)
	}
	if tracer.packetQueueBytes.Load() != 0 {
		t.Fatal("queue charge leaked", tracer.packetQueueBytes.Load())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if tracer.enqueueDNSPacket(ctx, &DNSPacketInfo{}) || tracer.packetQueueBytes.Load() != 0 {
		t.Fatal("cancellation retained charge")
	}
	if !tracer.enqueueDNSPacket(context.Background(), &DNSPacketInfo{Key: key, LossEpoch: tracer.lossEpoch.Load(), TS: time.Now()}) {
		t.Fatal("admission did not recover")
	}
	var agg FlowAgg
	tracer.consumeDNSPacket(<-tracer.pInfoCh, &agg, nil)
	if tracer.packetQueueBytes.Load() != 0 || tracer.statsMap.Len() != 1 {
		t.Fatal("consumer ownership not released")
	}
}

func TestDNSFullQueueAndOversizedPacketRelease(t *testing.T) {
	tracer := NewDNSFlowTracer()
	tracer.pInfoCh = make(chan *DNSPacketInfo, 1)
	if !tracer.enqueueDNSPacket(context.Background(), &DNSPacketInfo{}) {
		t.Fatal("first packet rejected")
	}
	first := tracer.packetQueueBytes.Load()
	if tracer.enqueueDNSPacket(context.Background(), &DNSPacketInfo{}) || tracer.packetQueueBytes.Load() != first {
		t.Fatal("failed send kept byte charge")
	}
	tracer.releaseDNSPacket(<-tracer.pInfoCh)
	info := &DNSPacketInfo{QueryDomain: strings.Repeat("x", dnsPacketQueueByteLimit+1)}
	if tracer.enqueueDNSPacket(context.Background(), info) || tracer.packetQueueBytes.Load() != 0 {
		t.Fatal("oversized packet admitted")
	}
}

func TestDNSSaturationTimeoutsReachAggregation(t *testing.T) {
	tracer := NewDNSFlowTracer()
	tracer.pendingQueryLimit = 1
	key := DNSQAKey{TransactionID: 1, Question: "expired.test", QuestionType: "A"}
	tracer.statsMap.Set(key, DNSStats{TS: time.Now().Add(-time.Minute), QueryDomain: key.Question, QueryType: "A"})
	seen := 0
	tracer.timeoutSink = func(got DNSQAKey, stats DNSStats) {
		if got != key || !stats.Timeout {
			t.Fatal("wrong expiration")
		}
		seen++
	}
	tracer.updateDNSStats(&DNSPacketInfo{Key: DNSQAKey{TransactionID: 2, Question: "new.test"}, TS: time.Now()}, nil)
	if seen != 1 || tracer.statsMap.Len() != 1 || len(tracer.checkTimeoutDNSQuery()) != 0 {
		t.Fatal("expiration disappeared or replayed", seen)
	}
}

func TestDNSLostEpochRejectsStagedTimeout(t *testing.T) {
	tracer := NewDNSFlowTracer()
	key := DNSQAKey{TransactionID: 1}
	tracer.statsMap.Set(key, DNSStats{TS: time.Now().Add(-time.Minute)})
	tracer.lossEpoch.Add(1)
	if tracer.commitTimeoutDNSStats(0, map[DNSQAKey]DNSStats{key: {Timeout: true, Responded: true}}) || tracer.statsMap.Len() != 0 {
		t.Fatal("stale timeout committed")
	}
}

func TestDNSAddressCacheRequiresSuccessfulInternetAnswer(t *testing.T) {
	answers := []layers.DNSResourceRecord{
		{Type: layers.DNSTypeA, Class: layers.DNSClassIN, Name: []byte("good.test"), IP: net.IPv4(10, 0, 0, 1), TTL: 60},
		{Type: layers.DNSTypeA, Class: layers.DNSClassCH, Name: []byte("chaos.test"), IP: net.IPv4(10, 0, 0, 2), TTL: 60},
	}
	if got := snapshotDNSAnswers(answers); len(got) != 1 || got[0].name != "good.test" {
		t.Fatal("non-IN address cached", got)
	}
	tracer := NewDNSFlowTracer()
	records := NewDNSRecord()
	now := time.Now()
	key := DNSQAKey{NetNS: "17", IsUDP: true, TransactionID: 42, ClientPort: 12345, ServerPort: 53,
		Question: "good.test", QuestionType: "A", QuestionClass: 1, ClientIP: conv2arr(net.IPv4(10, 1, 0, 1).To4())}
	tracer.updateDNSStats(&DNSPacketInfo{Key: key, TS: now, QueryDomain: key.Question}, records)
	p := DNSPacketInfo{Key: key, QR: true, RCODE: 2, TS: now.Add(time.Second), QueryDomain: key.Question, Answers: snapshotDNSAnswers(answers)}
	if tracer.updateDNSStats(&p, records) == nil {
		t.Fatal("error response lost")
	}
	if got := records.LookupScoped("10.0.0.1", "10.1.0.1", "17"); got != "" {
		t.Fatal("error response polluted domain attribution", got)
	}
}

func TestDNSSaturationDoesNotReadmitPacketAcrossLoss(t *testing.T) {
	tracer := NewDNSFlowTracer()
	tracer.pendingQueryLimit = 1
	tracer.statsMap.Set(DNSQAKey{TransactionID: 1}, DNSStats{TS: time.Now().Add(-time.Minute)})
	tracer.timeoutSink = func(_ DNSQAKey, _ DNSStats) { tracer.lossEpoch.Add(1); tracer.applyCaptureLoss() }
	tracer.updateDNSStats(&DNSPacketInfo{Key: DNSQAKey{TransactionID: 2}, TS: time.Now(), LossEpoch: 0}, nil)
	if tracer.statsMap.Len() != 0 {
		t.Fatal("stale packet readmitted after loss was applied")
	}
}
