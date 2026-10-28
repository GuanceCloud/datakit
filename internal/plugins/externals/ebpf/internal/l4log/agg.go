//go:build linux
// +build linux

package l4log

import (
	"math"
	"strconv"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/ntp"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netflow"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/pkg/cli"
)

type aggKey struct {
	netflow.BaseKey
	family      string
	direction   string
	processName string
}

type aggValue struct {
	bytesRead    int64
	bytesWritten int64

	retransmits    int64
	rtt            int64
	rttVar         int64
	tcpClosed      int64
	tcpEstablished int64

	count int
}

// Destination and server are different endpoints on an accepted connection.
func flowDomains(key *netflow.BaseKey, direction string) (destination, server string) {
	destination = netflow.LookupPeerDomain(key.DAddr, key.DPort, key.Transport, key.NetNS)
	switch direction {
	case netflow.DirectionOutgoing:
		server = destination
	case netflow.DirectionIncoming:
		server = netflow.LookupPeerDomain(key.SAddr, key.SPort, key.Transport, key.NetNS)
	}
	return destination, server
}

func kv2point(key *aggKey, value *aggValue, pTime time.Time,
	addTags map[string]string, k8sNetInfo *cli.K8sInfo,
) (*point.Point, error) {
	tags := map[string]string{
		"family": key.family,

		"direction": key.direction,
		"transport": key.Transport,

		"src_ip": key.SAddr,
		"dst_ip": key.DAddr,

		"netns": key.NetNS,
	}

	tags["process_name"] = key.processName

	if key.SPort == math.MaxUint32 {
		tags["src_port"] = "*"
	} else {
		tags["src_port"] = strconv.FormatInt(int64(key.SPort), 10)
	}

	if key.DPort == math.MaxUint32 {
		tags["dst_port"] = "*"
	} else {
		tags["dst_port"] = strconv.FormatInt(int64(key.DPort), 10)
	}

	destination, server := flowDomains(&key.BaseKey, key.direction)
	if destination != "" {
		tags["dst_domain"] = destination
	}
	if server != "" {
		tags["server_domain"] = server
	}

	for k, v := range addTags {
		if _, ok := tags[k]; !ok {
			tags[k] = v
		}
	}

	fields := map[string]any{
		"bytes_read":      value.bytesRead,
		"bytes_written":   value.bytesWritten,
		"retransmits":     value.retransmits,
		"tcp_closed":      value.tcpClosed,
		"tcp_established": value.tcpEstablished,
	}

	if value.count != 0 {
		fields["rtt"] = value.rtt / int64(value.count)
		// fields["rtt_var"] = value.rttVar / int64(value.count)
	}

	tags = netflow.AddK8sTags2Map(k8sNetInfo, &key.BaseKey, tags)

	kvs := point.NewTags(tags)
	kvs = append(kvs, point.NewKVs(fields)...)
	pt := point.NewPoint("netflow", kvs, append(
		point.CommonLoggingOptions(), point.WithTime(pTime))...)

	return pt, nil
}

type FlowAggTCP struct {
	data  map[aggKey]*aggValue
	limit int
}

func (agg *FlowAggTCP) Len() int {
	if agg == nil {
		return 0
	}
	return len(agg.data)
}

func (agg *FlowAggTCP) Append(info *PMeta, stats *TCPMetrics, netns string,
	dir conndirection, v6, macEQ bool, nicIPList []string,
) {
	if info == nil || stats == nil || !macEQ {
		return
	}

	var keep bool
	for _, v := range nicIPList {
		if info.SrcIP == v {
			keep = true
			break
		}
	}
	if !keep {
		return
	}

	if stats.BytesRead == 0 && stats.BytesWritten == 0 && stats.Retransmits == 0 &&
		!stats.recEstab && !stats.recClose[1] {
		return
	}

	if agg.data == nil {
		agg.data = map[aggKey]*aggValue{}
	}

	var fm string
	if v6 {
		fm = "IPv6"
	} else {
		fm = "IPv4"
	}
	key := aggKey{
		BaseKey: netflow.BaseKey{
			SAddr:     info.SrcIP,
			DAddr:     info.DstIP,
			SPort:     uint32(info.SrcPort),
			DPort:     uint32(info.DstPort),
			Transport: "tcp",
			NetNS:     netns,
		},
		family: fm,
	}

	key.direction = dir.String()

	key.direction, key.SPort, key.DPort = netflow.NormalizeDirectionAndPorts(key.direction, key.SPort, key.DPort)

	var value *aggValue
	// agg latency and count ++
	if v, ok := agg.data[key]; ok {
		v.count++
		value = v
	} else {
		if len(agg.data) >= agg.entryLimit() {
			exporter.IncBPFEventDrop("l4log", "netflow_agg", "limit")
			resetTCPAggStats(stats)
			return
		}
		value = &aggValue{
			count: 1,
		}
		agg.data[key] = value
	}

	value.bytesRead += stats.BytesRead
	value.bytesWritten += stats.BytesWritten

	value.rtt += stats.RTT
	value.rttVar += stats.RTTVar
	value.retransmits += int64(stats.Retransmits)

	if stats.recEstab {
		value.tcpEstablished++
	}

	if stats.recClose[1] {
		value.tcpClosed++
	}

	resetTCPAggStats(stats)
}

func (agg *FlowAggTCP) ToPoint(tags map[string]string,
	k8sInfo *cli.K8sInfo,
) []*point.Point {
	var result []*point.Point

	pTime := ntp.Now()
	for k, v := range agg.data {
		if pt, err := kv2point(&k, v, pTime, tags, k8sInfo); err != nil {
			log.Debug(err)
		} else {
			result = append(result, pt)
		}
	}

	return result
}

func (agg *FlowAggTCP) Clean() {
	agg.data = make(map[aggKey]*aggValue)
}

func resetTCPAggStats(stats *TCPMetrics) {
	if stats == nil {
		return
	}
	stats.BytesRead = 0
	stats.BytesWritten = 0
	stats.Retransmits = 0
	stats.recEstab = false
	stats.recClose[1] = false
}
