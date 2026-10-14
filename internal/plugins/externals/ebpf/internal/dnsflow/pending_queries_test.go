//go:build linux

package dnsflow

import (
	"math/rand"
	"testing"
	"time"
	"unsafe"
)

func TestDNSPendingTableMatchesFlatOracle(t *testing.T) {
	var table dnsPendingQueries
	oracle := map[DNSQAKey]DNSStats{}
	random := rand.New(rand.NewSource(42))
	keys := make([]DNSQAKey, 64)
	for i := range keys {
		keys[i] = DNSQAKey{NetNS: []string{"host", "pod"}[i%2], IsUDP: i%2 == 0,
			TransactionID: uint16(i % 3), ClientPort: 30000, ServerPort: 53,
			Question:     []string{"a.test", "b.test", "c.test", "d.test"}[i%4],
			QuestionType: []string{"A", "AAAA"}[i%2], QuestionClass: uint16(i%3 + 1),
			ClientIP: [4]uint32{uint32(i % 2)}, ServerIP: [4]uint32{53}}
	}
	for n := 0; n < 5000; n++ {
		key := keys[random.Intn(len(keys))]
		switch random.Intn(3) {
		case 0:
			stats := DNSStats{TS: time.Unix(int64(n), 0), RCODE: n % 5}
			table.Set(key, stats)
			oracle[key] = stats
		case 1:
			table.Delete(key)
			delete(oracle, key)
		case 2:
			if got, ok := table.Get(key); got != oracle[key] || ok != (oracle[key] != DNSStats{}) {
				t.Fatal("lookup differs", key, got, ok, oracle[key])
			}
		}
		if table.Len() != len(oracle) {
			t.Fatal("count differs", table.Len(), len(oracle))
		}
		questionless := key
		questionless.Question = ""
		questionless.QuestionType = ""
		questionless.QuestionClass = 0
		var single DNSQAKey
		matches := 0
		for candidate := range oracle {
			if dnsTransaction(candidate) == dnsTransaction(key) {
				single = candidate
				matches++
			}
		}
		got, ok := table.Unique(questionless)
		if ok != (matches == 1) || ok && got != single {
			t.Fatal("ambiguous transaction joined", got, ok, single, matches)
		}
	}
	seen := map[DNSQAKey]DNSStats{}
	table.Range(func(key DNSQAKey, stats DNSStats) { seen[key] = stats; table.Delete(key) })
	if table.Len() != 0 || len(seen) != len(oracle) {
		t.Fatal("delete during expiration skipped keys")
	}
	for key, stats := range oracle {
		if seen[key] != stats {
			t.Fatal("expiration differs", key)
		}
	}
	table.Reset()
	if table.transactions != nil || table.Len() != 0 {
		t.Fatal("reset retained transaction state")
	}
	if unsafe.Sizeof(dnsPendingBucket{}) > 128 {
		t.Fatal("common bucket would allocate per entry")
	}
}

func TestDNSQuestionClassKeepsTransactionsSeparate(t *testing.T) {
	tracer := NewDNSFlowTracer()
	now := time.Now()
	key := DNSQAKey{NetNS: "17", IsUDP: true, TransactionID: 42, ClientPort: 12345, ServerPort: 53,
		Question: "same.test", QuestionType: "A", QuestionClass: 1}
	other := key
	other.QuestionClass = 3
	for _, k := range []DNSQAKey{key, other} {
		tracer.updateDNSStats(&DNSPacketInfo{Key: k, TS: now, QueryDomain: k.Question, QueryType: "A"}, nil)
	}
	missing := key
	missing.Question = ""
	missing.QuestionType = ""
	missing.QuestionClass = 0
	if tracer.updateDNSStats(&DNSPacketInfo{Key: missing, QR: true, RCODE: 2, TS: now.Add(time.Second)}, nil) != nil {
		t.Fatal("questionless response guessed class")
	}
	if tracer.updateDNSStats(&DNSPacketInfo{Key: other, QR: true, TS: now.Add(time.Second)}, nil) == nil {
		t.Fatal("known question not matched")
	}
	p := DNSPacketInfo{Key: missing, QR: true, RCODE: 2, TS: now.Add(2 * time.Second)}
	if tracer.updateDNSStats(&p, nil) == nil || p.Key != key || tracer.statsMap.Len() != 0 {
		t.Fatal("remaining singleton not restored", p.Key)
	}
}

func TestDNSRootQuestionUsesExplicitType(t *testing.T) {
	tracer := NewDNSFlowTracer()
	now := time.Now()
	root := DNSQAKey{NetNS: "17", IsUDP: true, TransactionID: 42, ClientPort: 12345, ServerPort: 53,
		QuestionType: "NS", QuestionClass: 1}
	other := root
	other.Question = "other.test"
	other.QuestionType = "A"
	for _, key := range []DNSQAKey{root, other} {
		tracer.updateDNSStats(&DNSPacketInfo{Key: key, TS: now, QueryType: key.QuestionType}, nil)
	}
	if tracer.updateDNSStats(&DNSPacketInfo{Key: root, QR: true, TS: now.Add(time.Second)}, nil) == nil || tracer.statsMap.Len() != 1 {
		t.Fatal("root question confused with omitted question")
	}
}
