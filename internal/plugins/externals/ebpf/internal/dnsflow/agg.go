//go:build linux
// +build linux

package dnsflow

import (
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/GuanceCloud/cliutils/point"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/ntp"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
	dknetflow "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netflow"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/pkg/cli"
)

type aggKey struct {
	summary       bool
	clientService dnsService
	SAddr, DAddr  [4]uint32
	SPort, DPort  uint32
	Transport     string

	sType string
	dType string

	rcode int

	queryDomain string
	queryType   string

	family string
}

type aggValue struct {
	latencyMax   int64
	latencyTotal int64
	count        int
}

func avgLatency(total int64, count int) int64 {
	if count <= 0 {
		return 0
	}
	return total / int64(count)
}

func kv2point(key *aggKey, value *aggValue, pTime time.Time,
	addTags map[string]string, k8sNetInfo *cli.K8sInfo,
) (*point.Point, error) {
	base := dknetflow.BaseKey{SAddr: dknetflow.U32BEToIP(key.SAddr, key.family == "IPv6").String(),
		DAddr: dknetflow.U32BEToIP(key.DAddr, key.family == "IPv6").String(),
		SPort: key.SPort, DPort: key.DPort, Transport: key.Transport}
	// Keep the aggregation key in client/server order. Local-address discovery
	// may complete during a window; project its current side only when exporting.
	// This also avoids a shared recorder lock and a missing-address error per query.
	direction := dknetflow.DirectionOutgoing
	sType, dType := key.sType, key.dType
	if key.clientService.name != "" {
		base.SAddr = "*"
	}
	if _, err := dknetflow.SrcIPPortRecorder.Query(key.DAddr); err == nil {
		direction = dknetflow.DirectionIncoming
		base.SAddr, base.DAddr = base.DAddr, base.SAddr
		base.SPort, base.DPort = base.DPort, base.SPort
		sType, dType = dType, sType
	}
	scope := "query"
	if key.summary {
		scope = "endpoint"
		if key.clientService.name != "" {
			scope = "service"
		}
	}
	tags := map[string]string{
		"aggregation_scope": scope,
		"family":            key.family,

		"direction": direction,
		"transport": key.Transport,

		"src_ip": base.SAddr,
		"dst_ip": base.DAddr,

		"src_ip_type": sType,
		"dst_ip_type": dType,
	}
	if key.queryType != "" {
		tags["query_type"] = key.queryType
	}
	sPort := strconv.FormatInt(int64(base.SPort), 10)
	dPort := strconv.FormatInt(int64(base.DPort), 10)

	if base.SPort == math.MaxUint32 {
		sPort = "*"
		tags["src_port"] = "*"
	} else {
		tags["src_port"] = sPort
	}

	if base.DPort == math.MaxUint32 {
		dPort = "*"
		tags["dst_port"] = "*"
	} else {
		tags["dst_port"] = dPort
	}

	switch direction {
	case dknetflow.DirectionIncoming:
		tags["client_port"] = dPort
		tags["server_port"] = sPort
		tags["client_ip"] = base.DAddr
		tags["server_ip"] = base.SAddr
		tags["conn_side"] = "server"
	case dknetflow.DirectionOutgoing:
		tags["client_port"] = sPort
		tags["server_port"] = dPort
		tags["client_ip"] = base.SAddr
		tags["server_ip"] = base.DAddr
		tags["conn_side"] = "client"
	}

	for k, v := range addTags {
		if _, ok := tags[k]; !ok {
			tags[k] = v
		}
	}

	fields := map[string]any{
		"rcode":       key.rcode,
		"latency":     avgLatency(value.latencyTotal, value.count),
		"latency_max": value.latencyMax,
		"count":       value.count,
	}
	if key.queryDomain != "" {
		fields["query_domain"] = key.queryDomain
	}

	tags = dknetflow.AddK8sTags2Map(k8sNetInfo, &base, tags)
	if key.clientService.name != "" {
		key.clientService.addTags(tags, direction)
	}

	kvs := point.NewTags(tags)
	kvs = append(kvs, point.NewKVs(fields)...)

	pt := point.NewPoint(srcNameM, kvs, append(point.CommonLoggingOptions(), point.WithTime(pTime))...)
	return pt, nil
}

type FlowAgg struct {
	pods     dnsPodLookup
	services map[dnsClient]dnsService
	data     map[aggKey]*aggValue
	limit    int
}

func (agg *FlowAgg) Len() int {
	if agg == nil {
		return 0
	}
	return len(agg.data)
}

const (
	dnsAggLimitEnv     = "DK_EBPF_DNSFLOW_AGG_LIMIT"
	defaultDNSAggLimit = 32_768
	maxDNSAggLimit     = 1_000_000
)

func dnsAggLimit() int {
	raw := strings.TrimSpace(os.Getenv(dnsAggLimitEnv))
	if raw == "" {
		return defaultDNSAggLimit
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit <= 0 {
		l.Warnf("invalid %s=%q, use default %d", dnsAggLimitEnv, raw, defaultDNSAggLimit)
		return defaultDNSAggLimit
	}
	if limit > maxDNSAggLimit {
		return maxDNSAggLimit
	}
	return limit
}

func (agg *FlowAgg) entryLimit() int {
	if agg == nil {
		return defaultDNSAggLimit
	}
	if agg.limit <= 0 {
		agg.limit = dnsAggLimit()
	}
	return agg.limit
}

func (agg *FlowAgg) Append(dnsKey DNSQAKey, stats DNSStats) error {
	if agg.data == nil {
		agg.data = map[aggKey]*aggValue{}
	}

	var key aggKey

	key.rcode = stats.RCODE
	key.queryDomain = stats.QueryDomain
	key.queryType = stats.QueryType
	// transport
	if dnsKey.IsUDP {
		key.Transport = "udp"
	} else {
		key.Transport = "tcp"
	}

	// port
	key.SPort = uint32(dnsKey.ClientPort)
	key.DPort = uint32(dnsKey.ServerPort)
	if key.SPort != 53 {
		key.SPort = math.MaxUint32
	}
	if key.DPort != 53 {
		key.DPort = math.MaxUint32
	}

	// ip
	key.SAddr, key.DAddr = dnsKey.ClientIP, dnsKey.ServerIP
	if dnsKey.IsV4 {
		key.SAddr, key.DAddr = [4]uint32{0, 0, 0, dnsKey.ClientIP[3]}, [4]uint32{0, 0, 0, dnsKey.ServerIP[3]}
	}

	// ip type
	if dnsKey.IsV4 {
		key.family = "IPv4"
		key.sType = dknetflow.ConnIPv4Type(dnsKey.ClientIP[3])
		key.dType = dknetflow.ConnIPv4Type(dnsKey.ServerIP[3])
	} else {
		key.family = "IPv6"
		key.sType = dknetflow.ConnIPv6Type(dnsKey.ClientIP)
		key.dType = dknetflow.ConnIPv6Type(dnsKey.ServerIP)
	}

	if key.sType == "loopback" || key.dType == "loopback" {
		return nil
	}

	// Keep diagnosis separate from routine volume: normal name misses are not
	// failures, but their rcode remains distinct in the summary.
	key.summary = stats.RCODE >= 0 && classifyDNS(stats) == ""
	if key.summary {
		key.SPort = math.MaxUint32
		key.queryDomain = "*"
		key.clientService = agg.clientService(key.SAddr, dnsKey.IsV4)
		if key.clientService.name != "" {
			key.SAddr = [4]uint32{}
			key.sType = "*"
		}
	}

	// agg latency and count ++
	latency := stats.RespTime.Nanoseconds()
	if v, ok := agg.data[key]; ok {
		v.count++
		if latency > v.latencyMax {
			v.latencyMax = latency
		}
		v.latencyTotal += latency
	} else {
		if len(agg.data) >= agg.entryLimit() {
			exporter.IncBPFEventDrop("dnsflow", "agg", "limit")
			return nil
		}
		agg.data[key] = &aggValue{
			count:        1,
			latencyMax:   latency,
			latencyTotal: latency,
		}
	}

	return nil
}

func (agg *FlowAgg) ToPoint(tags map[string]string, k8sInfo *cli.K8sInfo) []*point.Point {
	result := make([]*point.Point, 0, len(agg.data))

	pTime := ntp.Now()
	for k, v := range agg.data {
		if pt, err := kv2point(&k, v, pTime, tags, k8sInfo); err != nil {
			l.Debug(err)
		} else {
			result = append(result, pt)
		}
	}

	return result
}

func (agg *FlowAgg) Clean() {
	agg.data = nil
	agg.services = nil
}
