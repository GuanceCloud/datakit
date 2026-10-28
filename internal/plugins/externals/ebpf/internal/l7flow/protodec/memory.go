//go:build linux

package protodec

import (
	"unsafe"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
)

// A conservative admission charge, not an RSS measurement. Objects move
// between queues without duplicate charges. SQL strings shared by statement,
// portal and request values remain conservatively charged to each owner.
type decoderMemory struct{ pending, completed, dictionary int }

const pointerBytes = int(unsafe.Sizeof(uintptr(0)))

func httpInfoBytes(r *httpInfo) int {
	return 512 + len(r.path) + len(r.method) + len(r.host) + len(r.httpVersion)
}
func redisInfoBytes(r *redisInfo) int {
	return 512 + len(r.resource) + len(r.resourceType) + len(r.cmd) + len(r.errMsg) + len(r.statusMsg) + cap(r.payload)
}
func mysqlInfoBytes(r *mysqlInfo) int {
	if r == nil {
		return 0
	}
	n := 512 + len(r.resource) + len(r.resourceType) + len(r.errMsg) + len(r.comment)
	if r.reader != nil {
		n += r.reader.Cap()
	}
	return n
}
func statementBytes(r mysqlStatement) int {
	return 128 + len(r.resource) + len(r.resourceType) + len(r.comment)
}
func namedStatementDelta(items map[string]mysqlStatement, key string, value mysqlStatement) int {
	n := statementBytes(value) + len(key)
	if old, ok := items[key]; ok {
		n -= statementBytes(old) + len(key)
	}
	return n
}
func pgsqlInfoBytes(r *pgsqlInfo) int {
	return 512 + len(r.resource) + len(r.resourceType) + len(r.comment) + len(r.msg) + len(r.errMsg) + len(r.statusCode)
}
func pgsqlCycleBytes(r *pgsqlInfo) int { return pgsqlInfoBytes(r) + int(unsafe.Sizeof(pgsqlCycle{})) }
func amqpInfoBytes(r *amqpInfo) int {
	return 512 + len(r.queue) + len(r.exchange) + len(r.routingKey) + len(r.vhost) + len(r.reqMethod) + len(r.respMethod)
}
func amqpCallBytes(r *amqpInfo) int    { return amqpInfoBytes(r) + int(unsafe.Sizeof(amqpCall{})) }
func amqpContentBytes(r *amqpInfo) int { return amqpInfoBytes(r) + int(unsafe.Sizeof(amqpContent{})) }
func h2InfoBytes(r *h2Info) int {
	return 512 + len(r.method) + len(r.path) + len(r.host) + len(r.grpcMessage)
}

func (dec *httpDecPipe) complete(inf *httpInfo) {
	dec.memory.pending -= httpInfoBytes(inf)
	if inf.incomplete {
		exporter.IncBPFEventDrop("l7flow", "http_stream", "incomplete_transaction")
		if dec.inf == inf {
			dec.inf = nil
		}
		return
	}
	dec.memory.completed += httpInfoBytes(inf)
	dec.infCache = append(dec.infCache, inf)
}
func (dec *httpDecPipe) BufferedBytes() int {
	return int(unsafe.Sizeof(*dec)) + dec.memory.pending + dec.memory.completed + dec.deferredBytes + cap(dec.streams[0].header) + cap(dec.streams[1].header) + pointerBytes*(cap(dec.requests)+cap(dec.infCache)) + int(unsafe.Sizeof(httpResponseFragment{}))*cap(dec.deferredResponses)
}
func (dec *redisDecPipe) BufferedBytes() int {
	return int(unsafe.Sizeof(*dec)) + dec.memory.pending + dec.memory.completed + cap(dec.streams[0].buf) + cap(dec.streams[1].buf) + pointerBytes*(cap(dec.pending)+cap(dec.infCache))
}
func (dec *mysqlDecPipe) BufferedBytes() int {
	return int(unsafe.Sizeof(*dec)) + mysqlInfoBytes(dec.inf) + dec.memory.completed + dec.memory.dictionary + cap(dec.streams[0].buf) + cap(dec.streams[1].buf) + pointerBytes*cap(dec.infCache)
}
func (dec *h2DecPipe) BufferedBytes() int {
	return int(unsafe.Sizeof(*dec)) + dec.dec.BufferedBytes() + dec.memory.pending + pointerBytes*cap(dec.elems) + 64*dec.indexPeak
}
func (dec *pgsqlDecPipe) BufferedBytes() int {
	return int(unsafe.Sizeof(*dec)) + dec.memory.pending + dec.memory.completed + dec.memory.dictionary + cap(dec.streams[0].buf) + cap(dec.streams[1].buf) + pointerBytes*(cap(dec.pending)+cap(dec.infCache))
}
func (dec *amqpDecPipe) BufferedBytes() int {
	return int(unsafe.Sizeof(*dec)) + len(dec.vhost) + dec.memory.pending + dec.memory.completed + cap(dec.streams[0].buf) + cap(dec.streams[1].buf) + pointerBytes*cap(dec.infCache)
}
