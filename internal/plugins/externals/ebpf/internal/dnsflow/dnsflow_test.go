//go:build linux
// +build linux

package dnsflow

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestDNSPendingQueryLimitEnv(t *testing.T) {
	t.Setenv(pendingQueryLimitEnv, "")
	assert.Equal(t, defaultPendingQueryLimit, dnsPendingQueryLimit())

	t.Setenv(pendingQueryLimitEnv, "2")
	assert.Equal(t, 2, dnsPendingQueryLimit())

	t.Setenv(pendingQueryLimitEnv, "0")
	assert.Equal(t, defaultPendingQueryLimit, dnsPendingQueryLimit())

	t.Setenv(pendingQueryLimitEnv, fmt.Sprintf("%d", maxPendingQueryLimit+1))
	assert.Equal(t, maxPendingQueryLimit, dnsPendingQueryLimit())
}

func TestDNSFlowTracerDropsQueryWhenPendingLimitReached(t *testing.T) {
	t.Setenv(pendingQueryLimitEnv, "1")
	tracer := NewDNSFlowTracer()
	now := time.Now()

	tracer.updateDNSStats(&DNSPacketInfo{
		Key:         DNSQAKey{TransactionID: 1, ClientPort: 53001, ServerPort: 53},
		TS:          now,
		QueryDomain: "first.example",
	}, nil)
	tracer.updateDNSStats(&DNSPacketInfo{
		Key:         DNSQAKey{TransactionID: 2, ClientPort: 53002, ServerPort: 53},
		TS:          now,
		QueryDomain: "second.example",
	}, nil)

	if tracer.statsMap.Len() != 1 {
		t.Fatalf("pending query map len = %d, want 1", tracer.statsMap.Len())
	}
	if _, ok := tracer.statsMap.Get(DNSQAKey{TransactionID: 1, ClientPort: 53001, ServerPort: 53}); !ok {
		t.Fatal("expected first query to remain when limit is reached")
	}
}

func TestDNSFlowTracerStoresQueryWithoutEmittingStats(t *testing.T) {
	tracer := NewDNSFlowTracer()

	stats := tracer.updateDNSStats(&DNSPacketInfo{
		Key:         DNSQAKey{TransactionID: 1, ClientPort: 53001, ServerPort: 53},
		TS:          time.Now(),
		QueryDomain: "query.example",
		QueryType:   "A",
	}, nil)

	if stats != nil {
		t.Fatalf("expected query to be stored for response matching without immediate stats, got %+v", *stats)
	}
	if tracer.statsMap.Len() != 1 {
		t.Fatalf("pending query map len = %d, want 1", tracer.statsMap.Len())
	}
}

func TestDNSFlowTracerUpdateHandlesNilAndZeroValue(t *testing.T) {
	var nilTracer *DNSFlowTracer
	if got := nilTracer.updateDNSStats(nil, nil); got != nil {
		t.Fatalf("nil tracer update returned %+v, want nil", got)
	}

	var tracer DNSFlowTracer
	stats := tracer.updateDNSStats(&DNSPacketInfo{
		Key:         DNSQAKey{TransactionID: 1, ClientPort: 53001, ServerPort: 53},
		TS:          time.Now(),
		QueryDomain: "query.example",
	}, nil)
	if stats != nil {
		t.Fatalf("query update returned %+v, want nil", *stats)
	}
	if tracer.statsMap.Len() != 1 {
		t.Fatalf("zero-value tracer pending map len = %d, want 1", tracer.statsMap.Len())
	}
}

func TestDNSFlowTracerRunHandlesNilInputs(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		NewDNSFlowTracer().Run(ctx, nil, nil, nil, time.Minute)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run did not return for nil TPacket")
	}

	done = make(chan struct{})
	go func() {
		defer close(done)
		var tracer *DNSFlowTracer
		tracer.Run(ctx, nil, nil, nil, time.Minute)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run did not return for nil tracer")
	}
}

func TestDNSFlowTracerReadPacketHandlesNilInputs(t *testing.T) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		NewDNSFlowTracer().readPacket(context.Background(), nil)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("readPacket did not return for nil TPacket")
	}

	done = make(chan struct{})
	go func() {
		defer close(done)
		var tracer *DNSFlowTracer
		tracer.readPacket(context.Background(), nil)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("readPacket did not return for nil tracer")
	}
}

func TestDNSFlowTracerEmitsStatsOnResponse(t *testing.T) {
	tracer := NewDNSFlowTracer()
	key := DNSQAKey{TransactionID: 1, ClientPort: 53001, ServerPort: 53}
	start := time.Now()

	tracer.updateDNSStats(&DNSPacketInfo{
		Key:         key,
		TS:          start,
		QueryDomain: "query.example",
		QueryType:   "A",
	}, nil)
	stats := tracer.updateDNSStats(&DNSPacketInfo{
		Key:         key,
		QR:          true,
		RCODE:       0,
		TS:          start.Add(5 * time.Millisecond),
		QueryDomain: "query.example",
		QueryType:   "A",
	}, NewDNSRecord())

	if stats == nil {
		t.Fatal("expected response to emit DNS stats")
	}
	if stats.QueryDomain != "query.example" || stats.QueryType != "A" {
		t.Fatalf("unexpected DNS stats metadata: %+v", *stats)
	}
	if stats.RespTime != 5*time.Millisecond {
		t.Fatalf("unexpected response time: %s", stats.RespTime)
	}
	if tracer.statsMap.Len() != 0 {
		t.Fatalf("expected matched query to be removed, got %d pending queries", tracer.statsMap.Len())
	}
}

func TestDNSFlowTracerEmitsStatsOnResponseWithoutDNSRecord(t *testing.T) {
	tracer := NewDNSFlowTracer()
	key := DNSQAKey{TransactionID: 1, ClientPort: 53001, ServerPort: 53}
	start := time.Now()

	tracer.updateDNSStats(&DNSPacketInfo{
		Key:         key,
		TS:          start,
		QueryDomain: "query.example",
		QueryType:   "A",
	}, nil)
	stats := tracer.updateDNSStats(&DNSPacketInfo{
		Key:         key,
		QR:          true,
		RCODE:       0,
		TS:          start.Add(5 * time.Millisecond),
		QueryDomain: "query.example",
		QueryType:   "A",
	}, nil)

	if stats == nil {
		t.Fatal("expected response to emit DNS stats without DNS record cache")
	}
}

func TestDNSFlowAggAccumulatesLatencyWithoutSamples(t *testing.T) {
	agg := FlowAgg{}
	key := DNSQAKey{
		TransactionID: 1,
		IsUDP:         true,
		IsV4:          true,
		ClientPort:    53001,
		ServerPort:    53,
		ClientIP:      [4]uint32{0, 0, 0, 0x0100000A},
		ServerIP:      [4]uint32{0, 0, 0, 0x08080808},
	}

	if err := agg.Append(key, DNSStats{RCODE: 0, RespTime: time.Millisecond}); err != nil {
		t.Fatalf("append first dns stat: %v", err)
	}
	if err := agg.Append(key, DNSStats{RCODE: 0, RespTime: 3 * time.Millisecond}); err != nil {
		t.Fatalf("append second dns stat: %v", err)
	}

	if len(agg.data) != 1 {
		t.Fatalf("agg len = %d, want 1", len(agg.data))
	}
	for _, value := range agg.data {
		if value.count != 2 {
			t.Fatalf("count = %d, want 2", value.count)
		}
		if value.latencyTotal != int64(4*time.Millisecond) {
			t.Fatalf("latencyTotal = %d, want %d", value.latencyTotal, int64(4*time.Millisecond))
		}
		if value.latencyMax != int64(3*time.Millisecond) {
			t.Fatalf("latencyMax = %d, want %d", value.latencyMax, int64(3*time.Millisecond))
		}
	}
}

func TestDNSFlowAggLimitDropsNewKeysAndKeepsExisting(t *testing.T) {
	agg := FlowAgg{limit: 1}
	first := DNSQAKey{
		TransactionID: 1,
		IsUDP:         true,
		IsV4:          true,
		ClientPort:    53001,
		ServerPort:    53,
		ClientIP:      [4]uint32{0, 0, 0, 0x0100000A},
		ServerIP:      [4]uint32{0, 0, 0, 0x08080808},
	}
	second := first
	second.TransactionID = 2
	second.ClientPort = 53002
	second.ClientIP[3]++

	if err := agg.Append(first, DNSStats{RCODE: 0, RespTime: time.Millisecond, QueryDomain: "first.example"}); err != nil {
		t.Fatalf("append first dns stat: %v", err)
	}
	if err := agg.Append(second, DNSStats{RCODE: 0, RespTime: 2 * time.Millisecond, QueryDomain: "second.example"}); err != nil {
		t.Fatalf("append second dns stat: %v", err)
	}
	if err := agg.Append(first, DNSStats{RCODE: 0, RespTime: 3 * time.Millisecond, QueryDomain: "first.example"}); err != nil {
		t.Fatalf("append first dns stat again: %v", err)
	}

	if got := agg.Len(); got != 1 {
		t.Fatalf("agg len = %d, want 1", got)
	}
	for _, value := range agg.data {
		if value.count != 2 {
			t.Fatalf("existing DNS agg key should continue aggregating at limit, got %+v", value)
		}
	}
}

func TestDNSAggLimitEnv(t *testing.T) {
	t.Setenv(dnsAggLimitEnv, "bad")
	if got := dnsAggLimit(); got != defaultDNSAggLimit {
		t.Fatalf("invalid agg limit = %d, want %d", got, defaultDNSAggLimit)
	}

	t.Setenv(dnsAggLimitEnv, fmt.Sprintf("%d", maxDNSAggLimit+1))
	if got := dnsAggLimit(); got != maxDNSAggLimit {
		t.Fatalf("clamped agg limit = %d, want %d", got, maxDNSAggLimit)
	}
}

func TestDNSFlowTracerClearsTimedOutQueriesBeforeApplyingLimit(t *testing.T) {
	t.Setenv(pendingQueryLimitEnv, "1")
	tracer := NewDNSFlowTracer()
	now := time.Now()
	expiredKey := DNSQAKey{TransactionID: 1, ClientPort: 53001, ServerPort: 53}
	newKey := DNSQAKey{TransactionID: 2, ClientPort: 53002, ServerPort: 53}

	tracer.updateDNSStats(&DNSPacketInfo{
		Key:         expiredKey,
		TS:          now.Add(-DNSTIMEOUT - time.Second),
		QueryDomain: "expired.example",
	}, nil)
	tracer.updateDNSStats(&DNSPacketInfo{
		Key:         newKey,
		TS:          now,
		QueryDomain: "new.example",
	}, nil)

	if tracer.statsMap.Len() != 1 {
		t.Fatalf("pending query map len = %d, want 1", tracer.statsMap.Len())
	}
	if _, ok := tracer.statsMap.Get(expiredKey); ok {
		t.Fatal("expected expired query to be evicted before enforcing limit")
	}
	if _, ok := tracer.statsMap.Get(newKey); !ok {
		t.Fatal("expected new query to be accepted after expired query eviction")
	}
}

func TestDNSFullTableExpirySweepIsRateLimited(t *testing.T) {
	tracer := NewDNSFlowTracer()
	tracer.pendingQueryLimit = 1
	oldKey := DNSQAKey{TransactionID: 1, ClientPort: 53001, ServerPort: 53}
	tracer.statsMap.Set(oldKey, DNSStats{TS: time.Now()})
	packet := &DNSPacketInfo{Key: DNSQAKey{TransactionID: 2, ClientPort: 53002, ServerPort: 53}, TS: time.Now(), QueryDomain: "next.example"}
	tracer.updateDNSStats(packet, nil)
	firstSweep := tracer.nextLimitSweep
	tracer.statsMap.Set(oldKey, DNSStats{TS: time.Now().Add(-time.Minute)})
	tracer.updateDNSStats(packet, nil)
	if tracer.nextLimitSweep != firstSweep || tracer.statsMap.Len() != 1 {
		t.Fatal("full table scanned on every rejected request")
	}
	if _, old := tracer.statsMap.Get(oldKey); !old {
		t.Fatal("sweep did not respect rate limit")
	}
	tracer.nextLimitSweep = time.Now().Add(-time.Second)
	tracer.updateDNSStats(packet, nil)
	if _, fresh := tracer.statsMap.Get(packet.Key); !fresh {
		t.Fatal("expiration did not reopen admission on next sweep")
	}
}

func BenchmarkDNSFullPendingTable(b *testing.B) {
	tracer := NewDNSFlowTracer()
	tracer.pendingQueryLimit = 65536
	for n := 0; n < 65536; n++ {
		tracer.statsMap.Set(DNSQAKey{TransactionID: uint16(n), ClientPort: 1, ServerPort: 53}, DNSStats{TS: time.Now()})
	}
	packet := &DNSPacketInfo{Key: DNSQAKey{TransactionID: 0, ClientPort: 2, ServerPort: 53}, TS: time.Now(), QueryDomain: "rejected.example"}
	b.ReportAllocs()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		tracer.updateDNSStats(packet, nil)
	}
}

func TestDNSReportingUsesConfiguredInterval(t *testing.T) {
	tracer := NewDNSFlowTracer()
	ctx, cancel := context.WithCancel(context.Background())
	readerDone, done := make(chan struct{}), make(chan struct{})
	close(readerDone)
	snapshots := make(chan FlowAgg, 2)
	key := DNSQAKey{IsUDP: true, IsV4: true, ClientPort: 40000, ServerPort: 53,
		ClientIP: [4]uint32{0, 0, 0, 0x0100000a}, ServerIP: [4]uint32{0, 0, 0, 0x0200000a},
		Question: "interval.test", QuestionType: "A"}
	now := time.Now()
	for id := uint16(1); id <= 2; id++ {
		key.Question = fmt.Sprintf("interval-%d.test", id)
		key.TransactionID = id
		key.ClientPort++
		for _, info := range []*DNSPacketInfo{
			{Key: key, TS: now, QueryDomain: key.Question, QueryType: key.QuestionType},
			{Key: key, TS: now.Add(time.Millisecond), QR: true, QueryDomain: key.Question, QueryType: key.QuestionType},
		} {
			if !tracer.enqueueDNSPacket(ctx, info) {
				t.Fatal("fixture packet dropped")
			}
		}
	}
	const interval = 100 * time.Millisecond
	started := time.Now()
	go func() {
		defer close(done)
		tracer.runPackets(ctx, readerDone, nil, interval, func(snapshot FlowAgg) { snapshots <- snapshot })
	}()
	defer func() { cancel(); <-done }()
	select {
	case snapshot := <-snapshots:
		if time.Since(started) < interval || snapshot.Len() != 1 {
			t.Fatal("incorrect reporting interval or split aggregate")
		}
		for _, value := range snapshot.data {
			if value.count != 2 {
				t.Fatal("window lost transactions", value.count)
			}
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reporting ignored configured interval")
	}
	cancel()
	<-done
	select {
	case <-snapshots:
		t.Fatal("shutdown replayed exported window")
	default:
	}
}
