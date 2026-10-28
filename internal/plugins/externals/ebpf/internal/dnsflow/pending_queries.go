//go:build linux

package dnsflow

// Questionless errors can identify the transport transaction but not a query.
// Most transactions have one question, stored inline without a second index or
// per-query allocation. Only colliding transaction IDs allocate a question map.
type dnsTransactionKey struct {
	TCPGeneration                         uint64
	NetNS                                 string
	TransactionID, ClientPort, ServerPort uint16
	IsUDP, IsV4                           bool
	ClientIP, ServerIP                    [4]uint32
}
type dnsQuestionKey struct {
	Name, Type string
	Class      uint16
}
type dnsPendingBucket struct {
	question dnsQuestionKey
	stats    DNSStats
	multiple map[dnsQuestionKey]DNSStats
}
type dnsPendingQueries struct {
	transactions map[dnsTransactionKey]dnsPendingBucket
	count        int
}

func dnsTransaction(key DNSQAKey) dnsTransactionKey {
	return dnsTransactionKey{key.TCPGeneration, key.NetNS, key.TransactionID, key.ClientPort, key.ServerPort,
		key.IsUDP, key.IsV4, key.ClientIP, key.ServerIP}
}
func pendingQuestion(key DNSQAKey) dnsQuestionKey {
	return dnsQuestionKey{key.Question, key.QuestionType, key.QuestionClass}
}
func (key dnsTransactionKey) query(question dnsQuestionKey) DNSQAKey {
	return DNSQAKey{TCPGeneration: key.TCPGeneration, NetNS: key.NetNS, Question: question.Name, QuestionType: question.Type, QuestionClass: question.Class,
		TransactionID: key.TransactionID, ClientPort: key.ClientPort, ServerPort: key.ServerPort,
		IsUDP: key.IsUDP, IsV4: key.IsV4, ClientIP: key.ClientIP, ServerIP: key.ServerIP}
}
func (pending *dnsPendingQueries) Len() int { return pending.count }
func (pending *dnsPendingQueries) Get(key DNSQAKey) (DNSStats, bool) {
	bucket, ok := pending.transactions[dnsTransaction(key)]
	if !ok {
		return DNSStats{}, false
	}
	question := pendingQuestion(key)
	if bucket.multiple != nil {
		stats, found := bucket.multiple[question]
		return stats, found
	}
	if question != bucket.question {
		return DNSStats{}, false
	}
	return bucket.stats, true
}
func (pending *dnsPendingQueries) Set(key DNSQAKey, stats DNSStats) {
	if pending.transactions == nil {
		pending.transactions = make(map[dnsTransactionKey]dnsPendingBucket)
	}
	txn, question := dnsTransaction(key), pendingQuestion(key)
	bucket, exists := pending.transactions[txn]
	if !exists {
		pending.transactions[txn] = dnsPendingBucket{question: question, stats: stats}
		pending.count++
		return
	}
	if bucket.multiple != nil {
		if _, exists := bucket.multiple[question]; !exists {
			pending.count++
		}
		bucket.multiple[question] = stats
		return
	}
	if question == bucket.question {
		bucket.stats = stats
	} else {
		bucket.multiple = map[dnsQuestionKey]DNSStats{bucket.question: bucket.stats, question: stats}
		bucket.question, bucket.stats = dnsQuestionKey{}, DNSStats{}
		pending.count++
	}
	pending.transactions[txn] = bucket
}
func (pending *dnsPendingQueries) Delete(key DNSQAKey) {
	txn, question := dnsTransaction(key), pendingQuestion(key)
	bucket, exists := pending.transactions[txn]
	if !exists {
		return
	}
	if bucket.multiple == nil {
		if bucket.question != question {
			return
		}
		delete(pending.transactions, txn)
	} else {
		if _, exists := bucket.multiple[question]; !exists {
			return
		}
		delete(bucket.multiple, question)
		if len(bucket.multiple) == 1 {
			for q, stats := range bucket.multiple {
				bucket.question, bucket.stats = q, stats
			}
			bucket.multiple = nil
		}
		pending.transactions[txn] = bucket
	}
	pending.count--
}
func (pending *dnsPendingQueries) Unique(key DNSQAKey) (DNSQAKey, bool) {
	txn := dnsTransaction(key)
	bucket, exists := pending.transactions[txn]
	if !exists || bucket.multiple != nil {
		return DNSQAKey{}, false
	}
	return txn.query(bucket.question), true
}
func (pending *dnsPendingQueries) Range(visit func(DNSQAKey, DNSStats)) {
	for txn, bucket := range pending.transactions {
		if bucket.multiple == nil {
			visit(txn.query(bucket.question), bucket.stats)
			continue
		}
		for question, stats := range bucket.multiple {
			visit(txn.query(question), stats)
		}
	}
}
func (pending *dnsPendingQueries) Reset() { *pending = dnsPendingQueries{} }
