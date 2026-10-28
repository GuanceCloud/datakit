//go:build linux
// +build linux

package l4log

import "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"

type tpacketStatsSnapshot struct {
	packets uint64
	drops   uint64
	freezes uint64
}

func tpacketStatsDelta(last *tpacketStatsSnapshot, packets, drops, freezes uint64) tpacketStatsSnapshot {
	if last == nil {
		return tpacketStatsSnapshot{
			packets: packets,
			drops:   drops,
			freezes: freezes,
		}
	}

	delta := tpacketStatsSnapshot{
		packets: uint64(uint32(packets) - uint32(last.packets)),
		drops:   uint64(uint32(drops) - uint32(last.drops)),
		freezes: uint64(uint32(freezes) - uint32(last.freezes)),
	}

	last.packets = packets
	last.drops = drops
	last.freezes = freezes

	return delta
}

func observeTPacketStatsDelta(component string, last *tpacketStatsSnapshot, packets, drops, freezes uint64) {
	delta := tpacketStatsDelta(last, packets, drops, freezes)
	exporter.AddTPacketStats(component, delta.packets, delta.drops, delta.freezes)
}

func finalTPacketStats(component string, last *tpacketStatsSnapshot, socket captureSocket) {
	if _, stats, err := socket.SocketStats(); err == nil {
		observeTPacketStatsDelta(component, last, uint64(stats.Packets()), uint64(stats.Drops()), uint64(stats.QueueFreezes()))
	} else {
		exporter.IncBPFMapObserveError(component, "packet_socket", "final_stats")
	}
}
