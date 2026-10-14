//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package dnsflow

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"strconv"
	"time"

	dknetflow "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netflow"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/networkdiag"
)

func (tracer *DNSFlowTracer) observeDNS(key DNSQAKey, stats DNSStats) {
	m := tracer.diagnostics
	if m == nil {
		return
	}
	typ := classifyDNS(stats)
	level := "info"
	if !stats.Timeout {
		m.Count("dns_answer", 1)
	}
	if typ == "" {
		return
	}
	protocol := "tcp"
	if key.IsUDP {
		protocol = "udp"
	}
	local := dknetflow.U32BEToIP(key.ClientIP, !key.IsV4).String()
	remote := dknetflow.U32BEToIP(key.ServerIP, !key.IsV4).String()
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s/%s/%d/%d/%d/%s", key.NetNS, local, key.ClientPort, key.TransactionID, stats.TS.UnixNano(), stats.QueryDomain)))
	sample := networkdiag.Sample{ID: hex.EncodeToString(sum[:12]), AtNS: time.Now().UnixNano(), Stage: "dns", Final: true,
		Local: net.JoinHostPort(local, strconv.Itoa(int(key.ClientPort))), Remote: net.JoinHostPort(remote, strconv.Itoa(int(key.ServerPort))),
		AgeMS: uint64(max(stats.RespTime/time.Millisecond, 0)), Detail: fmt.Sprintf("query=%s type=%s rcode=%d; capture observes plaintext DNS only", stats.QueryDomain, stats.QueryType, stats.RCODE)}
	if stats.Timeout {
		sample.Detail = fmt.Sprintf("query=%s type=%s; no matching response observed within 6s, not proof of a dropped datagram", stats.QueryDomain, stats.QueryType)
	}
	m.Observe(networkdiag.Observation{Entity: networkdiag.Entity{Scope: "dns_transaction", NetNS: key.NetNS, Protocol: protocol, Role: "client", RoleSource: "dns_query", LocalIP: local, RemoteIP: remote, ServicePort: uint32(key.ServerPort)}, Type: typ, Level: level, Count: 1, Sample: sample})
}

func classifyDNS(stats DNSStats) string {
	switch {
	case stats.Timeout:
		return "dns_no_response"
	case stats.RCODE > 0 && stats.RCODE != 3:
		return "dns_error_response"
	case stats.RespTime >= time.Second:
		return "dns_slow"
	default:
		return ""
	}
}
