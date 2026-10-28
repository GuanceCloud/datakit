//go:build linux
// +build linux

package dnsflow

import (
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	dknetflow "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netflow"
)

func TestFlowAgg_QueryMeta(t *testing.T) {
	var agg FlowAgg

	err := agg.Append(DNSQAKey{
		IsUDP:      true,
		IsV4:       true,
		ClientPort: 43210,
		ServerPort: 53,
		ClientIP:   [4]uint32{0, 0, 0, 0x0a00000a},
		ServerIP:   [4]uint32{0, 0, 0, 0x08080808},
	}, DNSStats{
		RCODE:       2,
		RespTime:    5 * time.Millisecond,
		QueryDomain: "example.com",
		QueryType:   "A",
	})
	require.NoError(t, err)
	require.Len(t, agg.data, 1)

	for key := range agg.data {
		require.Equal(t, "example.com", key.queryDomain)
		require.Equal(t, "A", key.queryType)
	}

	pts := agg.ToPoint(nil, nil)
	require.Len(t, pts, 1)

	fields := pts[0].InfluxFields()
	require.Equal(t, "example.com", fields["query_domain"])
	require.Equal(t, "A", pts[0].GetTag("query_type"))
}

func TestDNSAggregateAddressFieldsRemainCompatible(t *testing.T) {
	for _, ipv4 := range []bool{true, false} {
		for _, udp := range []bool{true, false} {
			for _, incoming := range []bool{false, true} {
				t.Run(fmt.Sprintf("ipv4=%t/udp=%t/incoming=%t", ipv4, udp, incoming), func(t *testing.T) {
					client, server := "198.18.0.1", "198.18.0.2"
					family, transport, side, direction := "IPv4", "tcp", "client", dknetflow.DirectionOutgoing
					clientIP, serverIP := net.ParseIP(client).To4(), net.ParseIP(server).To4()
					if !ipv4 {
						client, server, family = "2001:db8::1", "2001:db8::2", "IPv6"
						clientIP, serverIP = net.ParseIP(client), net.ParseIP(server)
					}
					if udp {
						transport = "udp"
					}
					key := DNSQAKey{IsV4: ipv4, IsUDP: udp, ClientIP: conv2arr(clientIP), ServerIP: conv2arr(serverIP), ClientPort: 40000, ServerPort: 53}
					recorder := dknetflow.SrcIPPortRecorder
					recorder.Lock()
					previous, existed := recorder.Record[key.ServerIP]
					delete(recorder.Record, key.ServerIP)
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
					if incoming {
						recorder.InsertAndUpdate(key.ServerIP)
						side, direction = "server", dknetflow.DirectionIncoming
					}
					agg := FlowAgg{}
					stats := DNSStats{QueryDomain: "contract.test", QueryType: "AAAA", RespTime: 5 * time.Millisecond, RCODE: 2}
					require.NoError(t, agg.Append(key, stats))
					key.ClientPort++ // The existing wildcard aggregation remains unchanged.
					require.NoError(t, agg.Append(key, stats))
					pts := agg.ToPoint(map[string]string{"host": "fixture"}, nil)
					require.Len(t, pts, 1)
					pt := pts[0]
					require.Equal(t, family, pt.GetTag("family"))
					require.Equal(t, transport, pt.GetTag("transport"))
					require.Equal(t, direction, pt.GetTag("direction"))
					require.Equal(t, side, pt.GetTag("conn_side"))
					require.Equal(t, client, pt.GetTag("client_ip"))
					require.Equal(t, server, pt.GetTag("server_ip"))
					require.Equal(t, "*", pt.GetTag("client_port"))
					require.Equal(t, "53", pt.GetTag("server_port"))
					local, remote := client, server
					if incoming {
						local, remote = server, client
					}
					require.Equal(t, local, pt.GetTag("src_ip"))
					require.Equal(t, remote, pt.GetTag("dst_ip"))
					fields := pt.InfluxFields()
					require.Equal(t, int64(2), fields["count"])
					require.Equal(t, int64(2), fields["rcode"])
					require.Equal(t, int64(5*time.Millisecond), fields["latency"])
					require.Equal(t, "contract.test", fields["query_domain"])
				})
			}
		}
	}
}

// A window combines transactions across ports and namespaces, while retaining
// the query dimensions and latency statistics used for diagnosis.
func TestDNSAggregateWindowCombinesTransactions(t *testing.T) {
	var agg FlowAgg
	key := DNSQAKey{IsV4: true, IsUDP: true, NetNS: "1", TransactionID: 1,
		ClientIP: [4]uint32{0, 0, 0, 0x0100000a}, ServerIP: [4]uint32{0, 0, 0, 0x0200000a},
		ClientPort: 40000, ServerPort: 53}
	stats := DNSStats{QueryDomain: "window.test", QueryType: "A", RespTime: 2 * time.Millisecond, RCODE: 2}
	require.NoError(t, agg.Append(key, stats))
	key.NetNS, key.TransactionID, key.ClientPort = "2", 2, 41000
	stats.RespTime = 4 * time.Millisecond
	require.NoError(t, agg.Append(key, stats))
	pts := agg.ToPoint(nil, nil)
	require.Len(t, pts, 1)
	fields := pts[0].InfluxFields()
	require.Equal(t, int64(2), fields["count"])
	require.Equal(t, int64(3*time.Millisecond), fields["latency"])
	require.Equal(t, int64(4*time.Millisecond), fields["latency_max"])
	require.Equal(t, "*", pts[0].GetTag("client_port"))
	for _, change := range []func(){
		func() { stats.QueryType = "AAAA" },
		func() { stats.RCODE = 5 },
		func() { stats.QueryDomain = "other.test" },
		func() { key.ClientIP[3]++ },
		func() { key.ServerIP[3]++ },
	} {
		change()
		require.NoError(t, agg.Append(key, stats))
	}
	require.Equal(t, 6, agg.Len())
	agg.Clean()
	require.NoError(t, agg.Append(key, stats))
	pts = agg.ToPoint(nil, nil)
	require.Len(t, pts, 1)
	require.Equal(t, int64(1), pts[0].InfluxFields()["count"])
}

func BenchmarkDNSAggregateExport(b *testing.B) {
	agg := FlowAgg{}
	key := DNSQAKey{IsV4: true, IsUDP: true, ClientIP: [4]uint32{0, 0, 0, 0x0100000a},
		ServerIP: [4]uint32{0, 0, 0, 0x0200000a}, ClientPort: 40000, ServerPort: 53}
	for i := 0; i < 4096; i++ {
		if err := agg.Append(key, DNSStats{QueryDomain: fmt.Sprintf("host-%d.test", i), QueryType: "A", RespTime: time.Millisecond, RCODE: 2}); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if pts := agg.ToPoint(nil, nil); len(pts) != 4096 {
			b.Fatal(len(pts))
		}
	}
}

func TestDNSLocalAddressDiscoveryDoesNotSplitWindow(t *testing.T) {
	key := DNSQAKey{IsV4: true, IsUDP: true, ClientIP: [4]uint32{0, 0, 0, 0x010012c6},
		ServerIP: [4]uint32{0, 0, 0, 0x020012c6}, ClientPort: 40000, ServerPort: 53}
	recorder := dknetflow.SrcIPPortRecorder
	recorder.Lock()
	previous, existed := recorder.Record[key.ServerIP]
	delete(recorder.Record, key.ServerIP)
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
	agg := FlowAgg{}
	stats := DNSStats{QueryDomain: "side.test", QueryType: "A", RespTime: time.Millisecond}
	require.NoError(t, agg.Append(key, stats))
	before := agg.ToPoint(nil, nil)
	require.Equal(t, "client", before[0].GetTag("conn_side"))
	recorder.InsertAndUpdate(key.ServerIP)
	key.ClientPort++
	require.NoError(t, agg.Append(key, stats))
	require.Equal(t, 1, agg.Len())
	for i := 0; i < 2; i++ {
		pts := agg.ToPoint(nil, nil)
		require.Len(t, pts, 1)
		require.Equal(t, int64(2), pts[0].InfluxFields()["count"])
		require.Equal(t, "server", pts[0].GetTag("conn_side"))
		require.Equal(t, "*", pts[0].GetTag("client_port"))
		require.Equal(t, "53", pts[0].GetTag("server_port"))
		require.Equal(t, before[0].GetTag("server_ip"), pts[0].GetTag("server_ip"))
	}
	require.Equal(t, "client", before[0].GetTag("conn_side"))
}
