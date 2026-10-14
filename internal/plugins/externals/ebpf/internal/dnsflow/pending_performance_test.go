//go:build linux

package dnsflow

import (
	"testing"
	"time"
)

func BenchmarkDNSQuestionlessFullPendingTable(b *testing.B) {
	tracer := NewDNSFlowTracer()
	now := time.Now()
	for n := 0; n < 65536; n++ {
		key := DNSQAKey{TransactionID: uint16(n), ClientPort: 1, ServerPort: 53, Question: "sample.example", QuestionType: "A"}
		tracer.updateDNSStats(&DNSPacketInfo{Key: key, TS: now, QueryDomain: key.Question, QueryType: "A"}, nil)
	}
	p := DNSPacketInfo{Key: DNSQAKey{TransactionID: 1, ClientPort: 2, ServerPort: 53}, TS: now, QR: true, RCODE: 2}
	b.ReportAllocs()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		if tracer.updateDNSStats(&p, nil) != nil {
			b.Fatal("unmatched response joined")
		}
	}
}

func BenchmarkDNSPendingCommonFill(b *testing.B) {
	now := time.Now()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		tracer := NewDNSFlowTracer()
		for n := 0; n < 65536; n++ {
			key := DNSQAKey{TransactionID: uint16(n), ClientPort: 1, ServerPort: 53, Question: "sample.example", QuestionType: "A"}
			tracer.updateDNSStats(&DNSPacketInfo{Key: key, TS: now, QueryDomain: key.Question, QueryType: "A"}, nil)
		}
	}
}
