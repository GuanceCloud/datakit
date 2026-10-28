//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package dnsflow

import (
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	dknetflow "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netflow"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/pkg/cli"
)

type dnsPodFixture struct {
	tags  map[string]*cli.K8sTag
	calls int
}

func (f *dnsPodFixture) QueryPodInfo(_ int, ip string, _ int, _ string) (*cli.K8sTag, bool) {
	f.calls++
	tag, ok := f.tags[ip]
	return tag, ok
}

func serviceDNSKey(client string) DNSQAKey {
	return DNSQAKey{IsV4: true, IsUDP: true, ClientIP: conv2arr(net.ParseIP(client).To4()),
		ServerIP: conv2arr(net.ParseIP("192.0.2.53").To4()), ClientPort: 40000, ServerPort: 53}
}

func TestDNSNormalQueriesAggregateByWorkload(t *testing.T) {
	pods := &dnsPodFixture{tags: make(map[string]*cli.K8sTag)}
	agg := FlowAgg{pods: pods}
	for pod := 0; pod < 100; pod++ {
		ip := fmt.Sprintf("10.1.0.%d", pod+1)
		pods.tags[ip] = &cli.K8sTag{NS: "business", Kind: cli.De, WorkloadName: fmt.Sprintf("app-%d", pod/10), PodName: fmt.Sprintf("pod-%d", pod)}
		key := serviceDNSKey(ip)
		for domain := 0; domain < 20; domain++ {
			for _, typ := range []string{"A", "AAAA"} {
				key.ClientPort++
				require.NoError(t, agg.Append(key, DNSStats{QueryDomain: fmt.Sprintf("host-%d.test", domain), QueryType: typ, RespTime: time.Duration(domain+1) * time.Millisecond}))
			}
		}
	}
	require.Equal(t, 100, pods.calls) // One in-memory lookup per Pod, not per query.
	require.Equal(t, 20, agg.Len())   // 4,000 old Pod/domain/type buckets become 20.
	pts := agg.ToPoint(nil, nil)
	require.Len(t, pts, 20)
	var total int64
	for _, pt := range pts {
		fields := pt.InfluxFields()
		require.Equal(t, "service", pt.GetTag("aggregation_scope"))
		require.Equal(t, "*", pt.GetTag("client_ip"))
		require.Equal(t, "*", pt.GetTag("client_k8s_pod_name"))
		require.Equal(t, "business", pt.GetTag("client_k8s_namespace"))
		require.NotEmpty(t, pt.GetTag("client_k8s_workload_name"))
		require.Equal(t, "*", fields["query_domain"])
		require.Equal(t, int64(200), fields["count"])
		require.Equal(t, int64(10500*time.Microsecond), fields["latency"])
		require.Equal(t, int64(20*time.Millisecond), fields["latency_max"])
		total += fields["count"].(int64)
	}
	require.Equal(t, int64(4000), total)
	agg.Clean()
	require.Empty(t, agg.services)
	require.NoError(t, agg.Append(serviceDNSKey("10.1.0.1"), DNSStats{}))
	require.Equal(t, 101, pods.calls) // Metadata is refreshed with the next window.
}

func TestDNSAbnormalQueriesKeepClientsAndDomains(t *testing.T) {
	pods := &dnsPodFixture{tags: map[string]*cli.K8sTag{
		"10.1.0.1": {NS: "business", Kind: cli.De, WorkloadName: "app"},
		"10.1.0.2": {NS: "business", Kind: cli.De, WorkloadName: "app"},
	}}
	for _, tc := range []struct {
		name  string
		stats DNSStats
	}{
		{"server failure", DNSStats{RCODE: 2}},
		{"refused", DNSStats{RCODE: 5}},
		{"slow", DNSStats{RespTime: time.Second}},
		{"timeout", DNSStats{RCODE: -1, Timeout: true}},
		{"slow name miss", DNSStats{RCODE: 3, RespTime: time.Second}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agg := FlowAgg{pods: pods}
			for _, ip := range []string{"10.1.0.1", "10.1.0.2"} {
				for _, domain := range []string{"one.test", "two.test"} {
					stats := tc.stats
					stats.QueryDomain, stats.QueryType = domain, "A"
					require.NoError(t, agg.Append(serviceDNSKey(ip), stats))
				}
			}
			pts := agg.ToPoint(nil, nil)
			require.Len(t, pts, 4)
			for _, pt := range pts {
				require.Equal(t, "query", pt.GetTag("aggregation_scope"))
				require.Contains(t, []string{"10.1.0.1", "10.1.0.2"}, pt.GetTag("client_ip"))
				require.Contains(t, []any{"one.test", "two.test"}, pt.InfluxFields()["query_domain"])
				require.Equal(t, int64(1), pt.InfluxFields()["count"])
			}
		})
	}
}

func TestDNSServiceIdentitySeparatesNamespacesAndFallsBackSafely(t *testing.T) {
	pods := &dnsPodFixture{tags: map[string]*cli.K8sTag{
		"10.1.0.1": {NS: "one", Kind: cli.De, WorkloadName: "app"},
		"10.1.0.2": {NS: "two", Kind: cli.De, WorkloadName: "app"},
		"10.1.0.3": {NS: "one", Kind: cli.St, WorkloadName: "app"},
		"10.1.0.4": {NS: "one", Kind: cli.UN, WorkloadName: "app"},
	}}
	agg := FlowAgg{pods: pods}
	for i := 1; i <= 6; i++ {
		for _, domain := range []string{"one.test", "two.test"} {
			require.NoError(t, agg.Append(serviceDNSKey(fmt.Sprintf("10.1.0.%d", i)), DNSStats{QueryDomain: domain, RCODE: 3}))
		}
	}
	require.Equal(t, 6, agg.Len())
	require.Equal(t, 6, pods.calls)
	for _, pt := range agg.ToPoint(nil, nil) {
		if pt.GetTag("aggregation_scope") == "endpoint" {
			require.NotEqual(t, "*", pt.GetTag("client_ip"))
		}
		require.Equal(t, int64(3), pt.InfluxFields()["rcode"])
		require.Equal(t, int64(2), pt.InfluxFields()["count"])
	}
}

func TestDNSServiceLookupCacheIsBounded(t *testing.T) {
	pods := &dnsPodFixture{}
	agg := FlowAgg{pods: pods, limit: 2}
	for i := 1; i <= 10; i++ {
		require.NoError(t, agg.Append(serviceDNSKey(fmt.Sprintf("10.1.0.%d", i)), DNSStats{}))
	}
	require.Len(t, agg.services, 2)
	require.Equal(t, 2, agg.Len())
}

func TestDNSNormalAndAbnormalCountsAreDisjoint(t *testing.T) {
	agg := FlowAgg{}
	key := serviceDNSKey("10.1.0.1")
	for _, stats := range []DNSStats{{QueryDomain: "one.test"}, {QueryDomain: "two.test"}, {RCODE: 2, QueryDomain: "one.test"}, {RespTime: time.Second, QueryDomain: "one.test"}} {
		require.NoError(t, agg.Append(key, stats))
	}
	require.Equal(t, 3, agg.Len())
	var normal, abnormal int64
	for _, pt := range agg.ToPoint(nil, nil) {
		if pt.GetTag("aggregation_scope") == "query" {
			abnormal += pt.InfluxFields()["count"].(int64)
		} else {
			normal += pt.InfluxFields()["count"].(int64)
		}
	}
	require.Equal(t, int64(2), normal)
	require.Equal(t, int64(2), abnormal)
}

func TestDNSServiceSummariesKeepResolverAndResultDimensions(t *testing.T) {
	pods := &dnsPodFixture{tags: map[string]*cli.K8sTag{"10.1.0.1": {NS: "business", Kind: cli.De, WorkloadName: "app"}}}
	agg := FlowAgg{pods: pods}
	for _, resolver := range []string{"192.0.2.53", "192.0.2.54"} {
		for _, typ := range []string{"A", "AAAA"} {
			for _, rcode := range []int{0, 3} {
				for _, udp := range []bool{false, true} {
					key := serviceDNSKey("10.1.0.1")
					key.IsUDP = udp
					key.ServerIP = conv2arr(net.ParseIP(resolver).To4())
					require.NoError(t, agg.Append(key, DNSStats{QueryDomain: "one.test", QueryType: typ, RCODE: rcode}))
				}
			}
		}
	}
	require.Equal(t, 16, agg.Len())
	for _, pt := range agg.ToPoint(nil, nil) {
		require.Equal(t, "service", pt.GetTag("aggregation_scope"))
	}
}

func TestDNSServiceTagsFollowTheObservationSide(t *testing.T) {
	key := serviceDNSKey("10.1.0.1")
	recorder := dknetflow.SrcIPPortRecorder
	recorder.Lock()
	previous, existed := recorder.Record[key.ServerIP]
	recorder.Unlock()
	t.Cleanup(func() {
		recorder.Lock()
		defer recorder.Unlock()
		if existed {
			recorder.Record[key.ServerIP] = previous
		} else {
			delete(recorder.Record, key.ServerIP)
		}
	})
	pods := &dnsPodFixture{tags: map[string]*cli.K8sTag{"10.1.0.1": {NS: "business", Kind: cli.De, WorkloadName: "app", PodName: "replica"}}}
	agg := FlowAgg{pods: pods}
	require.NoError(t, agg.Append(key, DNSStats{}))
	recorder.InsertAndUpdate(key.ServerIP)
	pts := agg.ToPoint(nil, nil)
	require.Len(t, pts, 1)
	pt := pts[0]
	require.Equal(t, "server", pt.GetTag("conn_side"))
	require.Equal(t, "*", pt.GetTag("client_ip"))
	require.Equal(t, "*", pt.GetTag("dst_ip"))
	require.Equal(t, "192.0.2.53", pt.GetTag("server_ip"))
	require.Equal(t, "192.0.2.53", pt.GetTag("src_ip"))
	require.Equal(t, "53", pt.GetTag("server_port"))
	require.Equal(t, "business", pt.GetTag("dst_k8s_namespace"))
	require.Equal(t, "app", pt.GetTag("client_k8s_workload_name"))
	require.Equal(t, "*", pt.GetTag("dst_k8s_pod_name"))
}

func BenchmarkDNSWorkloadWindow(b *testing.B) {
	pods := &dnsPodFixture{tags: make(map[string]*cli.K8sTag)}
	type transaction struct {
		key   DNSQAKey
		stats DNSStats
	}
	queries := make([]transaction, 0, 4000)
	for pod := 0; pod < 100; pod++ {
		ip := fmt.Sprintf("10.1.0.%d", pod+1)
		pods.tags[ip] = &cli.K8sTag{NS: "business", Kind: cli.De, WorkloadName: fmt.Sprintf("app-%d", pod/10)}
		for domain := 0; domain < 20; domain++ {
			for _, typ := range []string{"A", "AAAA"} {
				queries = append(queries, transaction{serviceDNSKey(ip), DNSStats{QueryDomain: fmt.Sprintf("host-%d.test", domain), QueryType: typ, RespTime: time.Millisecond}})
			}
		}
	}
	for _, scope := range []string{"service", "query"} {
		b.Run(scope, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				agg := FlowAgg{pods: pods}
				for _, q := range queries {
					stats := q.stats
					if scope == "query" {
						stats.RCODE = 2
					}
					if err := agg.Append(q.key, stats); err != nil {
						b.Fatal(err)
					}
				}
				pts := agg.ToPoint(nil, nil)
				want := 20
				if scope == "query" {
					want = 4000
				}
				if len(pts) != want {
					b.Fatal(len(pts))
				}
			}
		})
	}
}

func TestDNSIPv6ReplicasAndClientPortsShareAServiceSummary(t *testing.T) {
	pods := &dnsPodFixture{tags: map[string]*cli.K8sTag{
		"2001:db8::1": {NS: "business", Kind: cli.De, WorkloadName: "app"},
		"2001:db8::2": {NS: "business", Kind: cli.De, WorkloadName: "app"},
	}}
	agg := FlowAgg{pods: pods}
	for i, ip := range []string{"2001:db8::1", "2001:db8::2"} {
		key := DNSQAKey{ClientIP: conv2arr(net.ParseIP(ip)), ServerIP: conv2arr(net.ParseIP("2001:db8::53")),
			ClientPort: []uint16{53, 40000}[i], ServerPort: 53, IsUDP: true}
		require.NoError(t, agg.Append(key, DNSStats{QueryDomain: ip, QueryType: "AAAA"}))
	}
	pts := agg.ToPoint(nil, nil)
	require.Len(t, pts, 1)
	require.Equal(t, "IPv6", pts[0].GetTag("family"))
	require.Equal(t, "2001:db8::53", pts[0].GetTag("server_ip"))
	require.Equal(t, "*", pts[0].GetTag("client_ip"))
	require.Equal(t, "*", pts[0].GetTag("client_port"))
	require.Equal(t, int64(2), pts[0].InfluxFields()["count"])
}
