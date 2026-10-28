//go:build linux
// +build linux

package dnsflow

import (
	"net"
	"testing"
	"time"

	"github.com/google/gopacket/layers"
)

func TestDNSAnswerRecordLookupAndCleanup(t *testing.T) {
	record := NewDNSRecord()
	record.addRecord(&DNSPacketInfo{
		Answers: []dnsAnswer{
			{
				recordType: layers.DNSTypeA, ttl: 60,
				name: "Example.COM.",
				ip:   "10.1.2.3",
			},
		},
	})

	if got := record.LookupAddr("10.1.2.3"); got != "example.com" {
		t.Fatalf("LookupAddr = %q, want example.com", got)
	}

	record.record["10.9.8.7"] = dnsAnswerEntry{
		domain: "old.example.com",
		ts:     time.Now().Add(-dnsAnswerRecordTTL - time.Second),
	}
	record.Cleanup()

	if got := record.LookupAddr("10.9.8.7"); got != "" {
		t.Fatalf("expired LookupAddr = %q, want empty", got)
	}
}

func TestDNSAnswerRecordAddCleanupIsRateLimited(t *testing.T) {
	record := NewDNSRecord()
	record.record["10.9.8.7"] = dnsAnswerEntry{
		domain: "old.example.com",
		ts:     time.Now().Add(-dnsAnswerRecordTTL - time.Second),
	}
	record.lastCleanup = time.Now()

	record.addRecord(&DNSPacketInfo{
		Answers: []dnsAnswer{
			{
				recordType: layers.DNSTypeA, ttl: 60,
				name: "Example.COM.",
				ip:   "10.1.2.3",
			},
		},
	})

	if _, ok := record.record["10.9.8.7"]; !ok {
		t.Fatal("expected addRecord cleanup to be skipped inside cleanup interval")
	}

	record.lastCleanup = time.Now().Add(-dnsAnswerRecordCleanupInterval - time.Second)
	record.addRecord(&DNSPacketInfo{
		Answers: []dnsAnswer{
			{
				recordType: layers.DNSTypeA, ttl: 60,
				name: "Other.COM.",
				ip:   "10.1.2.4",
			},
		},
	})

	if _, ok := record.record["10.9.8.7"]; ok {
		t.Fatal("expected addRecord cleanup after cleanup interval")
	}
}

func TestDNSAnswerRecordLimitDropsNewIPsAndKeepsExisting(t *testing.T) {
	record := &DNSAnswerRecord{
		record: map[string]dnsAnswerEntry{},
		limit:  1,
	}

	record.addRecord(&DNSPacketInfo{
		Answers: []dnsAnswer{
			{
				recordType: layers.DNSTypeA, ttl: 60,
				name: "First.COM.",
				ip:   "10.1.2.3",
			},
		},
	})
	record.addRecord(&DNSPacketInfo{
		Answers: []dnsAnswer{
			{
				recordType: layers.DNSTypeA, ttl: 60,
				name: "Second.COM.",
				ip:   "10.1.2.4",
			},
		},
	})

	if got := record.LookupAddr("10.1.2.4"); got != "" {
		t.Fatalf("over-limit LookupAddr = %q, want empty", got)
	}

	record.addRecord(&DNSPacketInfo{
		Answers: []dnsAnswer{
			{
				recordType: layers.DNSTypeA, ttl: 60,
				name: "First-New.COM.",
				ip:   "10.1.2.3",
			},
		},
	})
	if got := record.LookupAddr("10.1.2.3"); got != "" {
		t.Fatalf("existing LookupAddr = %q, want first-new.com", got)
	}
}

func TestDNSAnswerRecordZeroValueIsUsable(t *testing.T) {
	var record DNSAnswerRecord
	record.addRecord(&DNSPacketInfo{
		Answers: []dnsAnswer{
			{
				recordType: layers.DNSTypeA, ttl: 60,
				name: "Example.COM.",
				ip:   "10.1.2.3",
			},
		},
	})

	if got := record.LookupAddr("10.1.2.3"); got != "example.com" {
		t.Fatalf("LookupAddr = %q, want example.com", got)
	}
}

func TestDNSAnswerRecordLimitEnv(t *testing.T) {
	t.Setenv(dnsAnswerRecordLimitEnv, "bad")
	if got := dnsAnswerRecordLimit(); got != defaultDNSAnswerRecordLimit {
		t.Fatalf("invalid answer record limit = %d, want %d", got, defaultDNSAnswerRecordLimit)
	}

	t.Setenv(dnsAnswerRecordLimitEnv, "9999999")
	if got := dnsAnswerRecordLimit(); got != maxDNSAnswerRecordLimit {
		t.Fatalf("clamped answer record limit = %d, want %d", got, maxDNSAnswerRecordLimit)
	}
}

func TestAccuracyAuditZeroTTLCannotResurrectLegacyDomain(t *testing.T) {
	record := NewDNSRecord()
	packet := &DNSPacketInfo{QueryDomain: "example.com", Answers: []dnsAnswer{{recordType: layers.DNSTypeA, ttl: 60, name: "example.com", ip: "10.1.2.3"}}}
	record.addRecord(packet)
	if got := record.LookupAddr("10.1.2.3"); got != "example.com" {
		t.Fatalf("fixture cached %q", got)
	}
	packet.Answers[0].ttl = 0
	record.addRecord(packet)
	if got := record.LookupAddr("10.1.2.3"); got != "" {
		t.Fatalf("zero TTL resurrected stale domain: got=%q", got)
	}
}

func TestQuestionlessResponseKeepsQueryAnswerScope(t *testing.T) {
	for _, transport := range []string{"udp", "tcp"} {
		t.Run(transport, func(t *testing.T) {
			tracer, record := NewDNSFlowTracer(), NewDNSRecord()
			now := time.Now().Add(-time.Second)
			key := DNSQAKey{NetNS: "17", TransactionID: 42, Question: "query.test", QuestionType: "A", QuestionClass: 1,
				IsUDP: transport == "udp", IsV4: true, ClientPort: 40000, ServerPort: 53,
				ClientIP: [4]uint32{0, 0, 0, 0x0100000a}, ServerIP: [4]uint32{0, 0, 0, 0x0200000a}}
			if !key.IsUDP {
				key.TCPGeneration = 7
			}
			tracer.updateDNSStats(&DNSPacketInfo{Key: key, TS: now, QueryDomain: key.Question, QueryType: key.QuestionType}, record)
			replyKey := key
			replyKey.Question, replyKey.QuestionType, replyKey.QuestionClass = "", "", 0
			response := &DNSPacketInfo{Key: replyKey, TS: now.Add(time.Millisecond), QR: true, Answers: []dnsAnswer{
				{recordType: layers.DNSTypeCNAME, name: "query.test", cname: "alias.test", ttl: 60},
				{recordType: layers.DNSTypeA, name: "alias.test", ip: "10.1.2.3", ttl: 60},
				{recordType: layers.DNSTypeA, name: "unrelated.test", ip: "10.9.8.7", ttl: 60},
			}}
			stats := tracer.updateDNSStats(response, record)
			if stats == nil || stats.QueryDomain != key.Question || stats.QueryType != key.QuestionType || stats.RespTime != time.Millisecond || tracer.statsMap.Len() != 0 {
				t.Fatalf("unique response did not complete its original query: %+v", stats)
			}
			if got := record.LookupScoped("10.1.2.3", "10.0.0.1", key.NetNS); got != key.Question {
				t.Errorf("CNAME answer attributed to %q, want original query %q", got, key.Question)
			}
			if got := record.LookupScoped("10.9.8.7", "10.0.0.1", key.NetNS); got != "" {
				t.Errorf("unrelated answer entered the query cache as %q", got)
			}
			if response.QueryDomain != key.Question || response.QueryType != key.QuestionType {
				t.Error("matched response metadata lost the query identity")
			}
		})
	}
}

func TestDNSConnectionLookupUsesOnlyLocalCaptureAndExactClient(t *testing.T) {
	r := NewDNSRecord()
	r.captureNS = "host"
	add := func(ns, client, name string, ttl uint32) {
		r.addRecord(&DNSPacketInfo{Key: DNSQAKey{NetNS: ns, IsV4: true, ClientIP: conv2arr(net.ParseIP(client).To4())}, QueryDomain: name,
			Answers: []dnsAnswer{{recordType: layers.DNSTypeA, name: name, ip: "10.2.0.8", ttl: ttl}}})
	}
	add("host", "10.1.0.4", "db.example.com", 60)
	if got := r.LookupForConnection("10.2.0.8", "10.1.0.4", "pod"); got != "db.example.com" {
		t.Fatal(got)
	}
	if r.LookupScoped("10.2.0.8", "10.1.0.4", "pod") != "" {
		t.Fatal("strict namespace lookup changed")
	}
	add("host", "127.0.0.1", "loopback.example.com", 60)
	for _, client := range []string{"10.1.0.5", "", "127.0.0.1", "::1"} {
		if r.LookupForConnection("10.2.0.8", client, "pod") != "" {
			t.Fatalf("unrelated client %s borrowed a DNS answer", client)
		}
	}
	if r.LookupForConnection("10.2.0.8", "10.1.0.4", "") != "" {
		t.Fatal("unknown socket namespace borrowed a capture")
	}
	add("pod", "10.1.0.4", "pod-a.example.com", 60)
	add("pod", "10.1.0.4", "pod-b.example.com", 60)
	if r.LookupForConnection("10.2.0.8", "10.1.0.4", "pod") != "" {
		t.Fatal("ambiguous exact scope fell back to the host")
	}
	delete(r.record, dnsRecordKey("pod", "10.1.0.4", "10.2.0.8"))
	add("other", "10.1.0.9", "other.example.com", 60)
	if r.LookupForConnection("10.2.0.8", "10.1.0.9", "pod") != "" {
		t.Fatal("arbitrary namespace fallback")
	}
	add("host", "10.1.0.4", "alias.example.com", 60)
	if r.LookupForConnection("10.2.0.8", "10.1.0.4", "pod") != "" {
		t.Fatal("ambiguous capture invented a name")
	}
	add("host", "10.1.0.4", "alias.example.com", 0)
	v := r.record[dnsRecordKey("host", "10.1.0.4", "10.2.0.8")]
	life := v.domains["db.example.com"]
	life.expiresNS = time.Now().Add(-time.Second).UnixNano()
	v.domains["db.example.com"] = life
	if r.LookupForConnection("10.2.0.8", "10.1.0.4", "pod") != "" {
		t.Fatal("expired capture reused")
	}
}

func TestDNSWireTimeAndAsOfConnectionLookup(t *testing.T) {
	r := NewDNSRecord()
	r.captureNS = "host"
	key := DNSQAKey{IsV4: true, NetNS: "host", ClientIP: conv2arr(net.IP{10, 1, 0, 4})}
	base := time.Now().Add(-90 * time.Second)
	add := func(name string, at time.Time, ttl uint32) {
		r.addRecord(&DNSPacketInfo{Key: key, TS: at, QueryDomain: name, Answers: []dnsAnswer{{recordType: layers.DNSTypeA, name: name, ip: "10.2.0.8", ttl: ttl}}})
	}
	add("before.example.com", base, 60)
	if r.LookupForConnection("10.2.0.8", "10.1.0.4", "pod") != "" {
		t.Fatal("delayed consumption renewed an expired TTL")
	}
	born := base.Add(time.Second)
	if got := r.LookupForConnectionAt("10.2.0.8", "10.1.0.4", "pod", born); got != "before.example.com" {
		t.Fatal(got)
	}
	add("later.example.com", base.Add(80*time.Second), 60)
	if got := r.LookupForConnectionAt("10.2.0.8", "10.1.0.4", "pod", born); got != "before.example.com" {
		t.Fatal("future DNS changed an older connection:", got)
	}
	if got := r.LookupForConnection("10.2.0.8", "10.1.0.4", "pod"); got != "later.example.com" {
		t.Fatal(got)
	}
	if r.LookupForConnectionAt("10.2.0.8", "10.1.0.4", "pod", base.Add(-time.Second)) != "" {
		t.Fatal("answer used before it was observed")
	}
	v := r.record[dnsRecordKey("host", "10.1.0.4", "10.2.0.8")]
	for name, life := range v.domains {
		life.expiresNS = time.Now().Add(-dnsAnswerRecordCleanupInterval - time.Second).UnixNano()
		v.domains[name] = life
	}
	r.Cleanup()
	if len(r.record) != 0 {
		t.Fatal("historical lookup grace pinned expired state")
	}
}

func TestDNSRefreshAndReorderedZeroTTL(t *testing.T) {
	r := NewDNSRecord()
	key := DNSQAKey{IsV4: true, NetNS: "42", ClientIP: conv2arr(net.IP{10, 1, 0, 4})}
	base := time.Now().Add(-30 * time.Second)
	add := func(at time.Time, ttl uint32) {
		r.addRecord(&DNSPacketInfo{Key: key, TS: at, QueryDomain: "db.example.com", Answers: []dnsAnswer{{recordType: layers.DNSTypeA, name: "db.example.com", ip: "10.2.0.8", ttl: ttl}}})
	}
	add(base, 60)
	add(base.Add(20*time.Second), 60)
	add(base.Add(10*time.Second), 0)
	if got := r.LookupScoped("10.2.0.8", "10.1.0.4", "42"); got != "db.example.com" {
		t.Fatal("older zero TTL erased a newer refresh:", got)
	}
	if got := r.LookupForConnectionAt("10.2.0.8", "10.1.0.4", "42", base.Add(time.Second)); got != "db.example.com" {
		t.Fatal("refresh lost the earlier continuous interval:", got)
	}
	add(base.Add(29*time.Second), 0)
	if r.LookupScoped("10.2.0.8", "10.1.0.4", "42") != "" {
		t.Fatal("new zero TTL remained live")
	}
	if got := r.LookupForConnectionAt("10.2.0.8", "10.1.0.4", "42", base.Add(time.Second)); got != "db.example.com" {
		t.Fatal("zero TTL rewrote past evidence:", got)
	}
	old := dnsAnswerLifetime{firstNS: base.UnixNano(), latestNS: base.UnixNano(), expiresNS: base.Add(time.Second).UnixNano()}
	newer := mergeDNSLifetime(old, base.Add(3*time.Second), base.Add(60*time.Second))
	if newer.firstNS != base.Add(3*time.Second).UnixNano() {
		t.Fatal("a DNS gap was treated as continuous validity")
	}
}

func TestDNSCachePressurePrefersCurrentAnswersAndBoundsSweeps(t *testing.T) {
	r := &DNSAnswerRecord{limit: 1, record: map[string]dnsAnswerEntry{}}
	add := func(ip string, at time.Time) {
		r.addRecord(&DNSPacketInfo{TS: at, QueryDomain: "db.example.com", Answers: []dnsAnswer{{recordType: layers.DNSTypeA, name: "db.example.com", ip: ip, ttl: 60}}})
	}
	add("10.2.0.8", time.Now().Add(-80*time.Second))
	if len(r.record) != 1 {
		t.Fatal("historical lookup fixture missing")
	}
	r.lastCleanup = time.Now().Add(-2 * time.Second)
	add("10.2.0.9", time.Now())
	if r.LookupAddr("10.2.0.9") != "db.example.com" || len(r.record) != 1 {
		t.Fatal("expired history blocked a current answer")
	}
	last := r.lastCleanup
	for i := 0; i < 1000; i++ {
		add("10.2.0.10", time.Now())
	}
	if r.lastCleanup != last {
		t.Fatal("cache admission failure triggered repeated full-table scans")
	}
}

func TestDNSRecordRejectsExpiredDelayedAnswer(t *testing.T) {
	r := NewDNSRecord()
	r.addRecord(&DNSPacketInfo{TS: time.Now().Add(-2 * time.Minute), QueryDomain: "expired.example.com", Answers: []dnsAnswer{{recordType: layers.DNSTypeA, name: "expired.example.com", ip: "10.2.0.8", ttl: 60}}})
	if got := r.LookupAddr("10.2.0.8"); got != "" {
		t.Fatal("expired wire answer became fresh at consumption:", got)
	}
}
