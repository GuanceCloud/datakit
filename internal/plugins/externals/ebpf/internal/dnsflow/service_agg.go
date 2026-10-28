//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package dnsflow

import (
	dknetflow "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netflow"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/pkg/cli"
)

type dnsPodLookup interface {
	QueryPodInfo(int, string, int, string) (*cli.K8sTag, bool)
}

// Workload identity is stable across replicas and keeps namespaces distinct.
// An empty identity means the client IP must remain in the aggregate key.
type dnsService struct {
	namespace string
	name      string
	kind      cli.Kind
}

type dnsClient struct {
	ip   [4]uint32
	ipv4 bool
}

func (agg *FlowAgg) clientService(ip [4]uint32, ipv4 bool) dnsService {
	if agg.pods == nil {
		return dnsService{}
	}
	client := dnsClient{ip, ipv4}
	if service, ok := agg.services[client]; ok {
		return service
	}
	var service dnsService
	// No PID or known application port is available for a DNS client. A lookup
	// without a protocol deliberately declines ambiguous host-network attribution.
	if tag, ok := agg.pods.QueryPodInfo(0, dknetflow.U32BEToIP(ip, !ipv4).String(), 0, ""); ok && tag != nil &&
		tag.NS != "" && tag.WorkloadName != "" && tag.Kind != cli.UN && tag.Kind != cli.Pd {
		service = dnsService{namespace: tag.NS, name: tag.WorkloadName, kind: tag.Kind}
	}
	// Cache only this window, including misses; metadata lookup never scans proc
	// or enters namespaces. Bound the cache by the existing aggregate limit.
	if len(agg.services) < agg.entryLimit() {
		if agg.services == nil {
			agg.services = make(map[dnsClient]dnsService)
		}
		agg.services[client] = service
	}
	return service
}

func (service dnsService) addTags(tags map[string]string, direction string) {
	prefix := "src_"
	if direction == dknetflow.DirectionIncoming {
		prefix = "dst_"
	}
	for _, p := range []string{prefix, "client_"} {
		tags[p+"k8s_namespace"] = service.namespace
		tags[p+"k8s_workload_name"] = service.name
		tags[p+"k8s_deployment_name"] = service.name
		tags[p+"k8s_workload_type"] = service.kind.String()
		// These aggregates cover replicas and domains, not one representative Pod.
		tags[p+"k8s_pod_name"] = "*"
		tags[p+"k8s_service_name"] = "*"
	}
	tags["sub_source"] = "K8s"
}
