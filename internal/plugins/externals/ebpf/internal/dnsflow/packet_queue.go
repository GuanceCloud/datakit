//go:build linux

package dnsflow

import (
	"context"
	"unsafe"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
)

const (
	dnsPacketQueueByteLimit = 16 << 20
	// Every non-nil message is charged at least its struct size. Let the byte
	// budget govern burst admission instead of rejecting a small batch while
	// almost all of that budget is free. Slots only retain pointers.
	dnsPacketQueueSlots = dnsPacketQueueByteLimit / int(unsafe.Sizeof(DNSPacketInfo{}))
)

// Count retained metadata and capacity, including the item being processed.
// Shared strings are conservatively charged per reference. Decoding and the
// transport ring have separate bounds; this is not a total RSS limit.
func dnsPacketQueueCost(info *DNSPacketInfo) int64 {
	if info == nil {
		return 0
	}
	cost := int64(unsafe.Sizeof(*info)) + int64(cap(info.Answers))*int64(unsafe.Sizeof(dnsAnswer{}))
	cost += int64(len(info.Key.NetNS) + len(info.Key.Question) + len(info.Key.QuestionType) + len(info.QueryDomain) + len(info.QueryType))
	for _, answer := range info.Answers {
		cost += int64(len(answer.name) + len(answer.ip) + len(answer.cname))
	}
	return cost
}
func (tracer *DNSFlowTracer) releaseDNSPacket(info *DNSPacketInfo) {
	if info != nil && info.queuedBytes != 0 {
		tracer.packetQueueBytes.Add(-info.queuedBytes)
		info.queuedBytes = 0
	}
}
func (tracer *DNSFlowTracer) enqueueDNSPacket(ctx context.Context, info *DNSPacketInfo) bool {
	if info == nil || ctx.Err() != nil {
		return false
	}
	cost := dnsPacketQueueCost(info)
	for {
		used := tracer.packetQueueBytes.Load()
		if cost > dnsPacketQueueByteLimit-used {
			tracer.lossEpoch.Add(1)
			exporter.IncBPFEventDrop("dnsflow", "packet", "queue_bytes")
			return false
		}
		if tracer.packetQueueBytes.CompareAndSwap(used, used+cost) {
			break
		}
	}
	info.queuedBytes = cost
	select {
	case <-ctx.Done():
		tracer.releaseDNSPacket(info)
		return false
	case tracer.pInfoCh <- info:
		return true
	default:
		tracer.releaseDNSPacket(info)
		tracer.lossEpoch.Add(1)
		exporter.IncBPFEventDrop("dnsflow", "packet", "queue_full")
		return false
	}
}
func (tracer *DNSFlowTracer) consumeDNSPacket(info *DNSPacketInfo, agg *FlowAgg, records *DNSAnswerRecord) {
	if info == nil {
		exporter.IncBPFEventDrop("dnsflow", "packet", "nil_info")
		return
	}
	defer tracer.releaseDNSPacket(info)
	if stats := tracer.updateDNSStats(info, records); stats != nil {
		if err := agg.Append(info.Key, *stats); err != nil {
			l.Debug(err)
		}
	}
}
