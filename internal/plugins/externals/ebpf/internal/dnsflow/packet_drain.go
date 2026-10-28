//go:build linux

package dnsflow

import (
	"context"
	"errors"
	"time"

	"github.com/google/gopacket"
	"github.com/google/gopacket/afpacket"
	"golang.org/x/net/bpf"
	"golang.org/x/sys/unix"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
)

type dnsDrainSocket interface {
	SetBPF([]bpf.RawInstruction) error
	ZeroCopyReadPacketData() ([]byte, gopacket.CaptureInfo, error)
}

// Stop fresh admissions before draining frames already accepted into the ring.
// The consumer drains this metadata queue after reader completion. A full queue
// remains an explicit capture gap rather than blocking collector shutdown.
// Allow the final partial V3 block to retire before the bounded drain ends.
// A final read can additionally wait for the socket poll timeout.
func (tracer *DNSFlowTracer) drainDNSPackets(socket dnsDrainSocket, reader *dnsPacketReader) {
	if err := socket.SetBPF([]bpf.RawInstruction{{Op: unix.BPF_RET | unix.BPF_K}}); err != nil {
		tracer.lossEpoch.Add(1)
		exporter.IncBPFEventDrop("dnsflow", "packet", "stop_error")
		return
	}
	deadline := time.Now().Add(dnsCaptureBlockTimeout + 200*time.Millisecond)
	for time.Now().Before(deadline) {
		data, ci, err := socket.ZeroCopyReadPacketData()
		if err != nil {
			if !errors.Is(err, afpacket.ErrTimeout) {
				tracer.lossEpoch.Add(1)
				exporter.IncBPFEventDrop("dnsflow", "packet", "drain_error")
			}
			return
		}
		epoch := tracer.lossEpoch.Load()
		infos := reader.Decode(data, ci.Timestamp)
		if tracer.lossEpoch.Load() != epoch {
			reader = tracer.newPacketReader()
			continue
		}
		for _, info := range infos {
			info.LossEpoch = epoch
			if !tracer.enqueueDNSPacket(context.Background(), info) {
				reader = tracer.newPacketReader()
				break
			}
		}
	}
	tracer.lossEpoch.Add(1)
	exporter.IncBPFEventDrop("dnsflow", "packet", "drain_deadline")
}
func (tracer *DNSFlowTracer) finalDNSPacketStats(tp dnsCaptureSocket) {
	if _, stats, err := tp.SocketStats(); err == nil {
		drops := uint64(stats.Drops())
		if packetStatsDelta(drops, tracer.lastTPacketStats.drops) > 0 {
			tracer.lossEpoch.Add(1)
		}
		tracer.lastTPacketStats.observe("dnsflow", uint64(stats.Packets()), drops, uint64(stats.QueueFreezes()))
	} else {
		exporter.IncBPFMapObserveError("dnsflow", "packet_socket", "final_stats")
	}
}
