//go:build linux
// +build linux

package netflow

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/pkg/cli"
)

func TestNormalizeDirectionAndPorts(t *testing.T) {
	tcases := []struct {
		name      string
		direction string
		sport     uint32
		dport     uint32
		wantDir   string
		wantSPort uint32
		wantDPort uint32
	}{
		{
			name:      "keep outgoing client ephemeral port rollup",
			direction: DirectionOutgoing,
			sport:     43210,
			dport:     80,
			wantDir:   DirectionOutgoing,
			wantSPort: math.MaxUint32,
			wantDPort: 80,
		},
		{
			name:      "preserve known outgoing despite source service port",
			direction: DirectionOutgoing,
			sport:     80,
			dport:     43210,
			wantDir:   DirectionOutgoing,
			wantSPort: math.MaxUint32,
			wantDPort: 43210,
		},
		{
			name:      "unknown high client port is not role evidence",
			direction: DirectionUnknown,
			sport:     52345,
			dport:     6379,
			wantDir:   DirectionUnknown,
			wantSPort: math.MaxUint32,
			wantDPort: math.MaxUint32,
		},
		{
			name:      "unknown low ports do not create service dimensions",
			direction: DirectionUnknown,
			sport:     8080,
			dport:     9090,
			wantDir:   DirectionUnknown,
			wantSPort: math.MaxUint32,
			wantDPort: math.MaxUint32,
		},
	}

	for _, tc := range tcases {
		t.Run(tc.name, func(t *testing.T) {
			gotDir, gotSPort, gotDPort := NormalizeDirectionAndPorts(tc.direction, tc.sport, tc.dport)
			if gotDir != tc.wantDir || gotSPort != tc.wantSPort || gotDPort != tc.wantDPort {
				t.Fatalf("NormalizeDirectionAndPorts(%q, %d, %d) = (%q, %d, %d), want (%q, %d, %d)",
					tc.direction, tc.sport, tc.dport,
					gotDir, gotSPort, gotDPort,
					tc.wantDir, tc.wantSPort, tc.wantDPort)
			}
		})
	}
}

func TestAddClientServerInfIncomingUsesSourceIPType(t *testing.T) {
	tags, fields := AddClientServerInf(map[string]string{
		"direction":   DirectionIncoming,
		"src_ip":      "10.0.0.1",
		"src_ip_type": "other",
		"src_port":    "80",
		"dst_ip":      "10.0.0.2",
		"dst_ip_type": "private",
		"dst_port":    "*",
	}, map[string]any{
		"bytes_read":    int64(10),
		"bytes_written": int64(20),
	})

	if got := tags["server_ip_type"]; got != "other" {
		t.Fatalf("unexpected server_ip_type %q", got)
	}
	if got := tags["client_port"]; got != "*" {
		t.Fatalf("unexpected client_port %q", got)
	}
	if got := fields["client_sent"]; got != int64(10) {
		t.Fatalf("unexpected client_sent %v", got)
	}
	if got := fields["server_sent"]; got != int64(20) {
		t.Fatalf("unexpected server_sent %v", got)
	}
}

func TestNetflowAggregateClientPortCardinality(t *testing.T) {
	for _, direction := range []uint8{ConnDirectionIncoming, ConnDirectionOutgoing} {
		for _, service := range []uint32{8080, 45000} {
			var agg FlowAgg
			for _, first := range []uint32{10000, 50000} {
				for port := first; port < first+1000; port++ {
					info := ConnectionInfo{Saddr: [4]uint32{0, 0, 0, 0x0100170a}, Daddr: [4]uint32{0, 0, 0, 0x0200170a}, Sport: port, Dport: service, Meta: ConnL4TCP | ConnL3IPv4, Pid: 42, Netns: 9}
					if direction == ConnDirectionIncoming {
						info.Sport, info.Dport = info.Dport, info.Sport
					} else {
						info.NATDaddr = [4]uint32{0, 0, 0, 0x0300170a}
						info.NATDport = 8443
					}
					stats := ConnFullStats{Stats: ConnectionStats{Direction: direction, SentBytes: 128, RecvBytes: 64}, TotalEstablished: 1, TotalClosed: 1}
					if err := agg.Append(info, stats); err != nil {
						t.Fatal(err)
					}
				}
			}
			if agg.Len() != 1 {
				t.Fatalf("direction %d service %d: got %d rows", direction, service, agg.Len())
			}
			for k, v := range agg.data {
				sp, cp := k.dPort, k.sPort
				if direction == ConnDirectionIncoming {
					sp, cp = k.sPort, k.dPort
				}
				if sp != service || cp != math.MaxUint32 || v.bytesRead != 128000 || v.bytesWritten != 256000 || v.tcpClosed != 2000 || v.tcpEstablished != 2000 {
					t.Fatalf("bad aggregation: %+v %+v", k, v)
				}
				if direction == ConnDirectionOutgoing && k.dnatPort != 8443 {
					t.Fatalf("NAT service port changed: %+v", k)
				}
			}
		}
	}
}

func TestUnknownAggregatePreservesTotalsWithoutServiceIdentity(t *testing.T) {
	var agg FlowAgg
	for _, ns := range []uint32{9, 10} {
		for port := uint32(1024); port < 6024; port++ {
			info := ConnectionInfo{Saddr: [4]uint32{0, 0, 0, 0x0100170a}, Daddr: [4]uint32{0, 0, 0, 0x0200170a}, Sport: port, Dport: 3306, Pid: 42, Netns: ns}
			require.NoError(t, agg.Append(info, ConnFullStats{Stats: ConnectionStats{Direction: ConnDirectionUnknown, SentBytes: 128, RecvBytes: 64}, TotalEstablished: 1, TotalClosed: 1}))
		}
	}
	require.Len(t, agg.data, 2, "namespace identities must remain separate")
	for k, v := range agg.data {
		pt, err := kv2point(&k, v, time.Unix(1, 0), nil, nil)
		require.NoError(t, err)
		require.Equal(t, "unknown", pt.GetTag("direction"))
		require.Equal(t, "unknown", pt.GetTag("conn_side"))
		require.Equal(t, "*", pt.GetTag("src_port"))
		require.Equal(t, "*", pt.GetTag("dst_port"))
		require.Equal(t, int64(5000*128), pt.Get("bytes_written"))
		require.Equal(t, int64(5000*64), pt.Get("bytes_read"))
		require.Equal(t, int64(5000), pt.Get("tcp_established"))
		require.Equal(t, int64(5000), pt.Get("tcp_closed"))
		for _, name := range []string{"client_ip", "server_ip", "client_port", "server_port", "client_sent", "server_sent"} {
			require.Nil(t, pt.Get(name), name)
		}
	}
}

func TestUnknownKubernetesTagsDoNotInventRoles(t *testing.T) {
	for _, direction := range []string{"", DirectionUnknown, DirectionIncoming, DirectionOutgoing} {
		tags := map[string]string{"direction": direction}
		addPodTag(true, &cli.K8sTag{NS: "source", PodName: "source-pod"}, tags)
		addNoValueK8s(false, tags)
		require.Equal(t, "source", tags["src_k8s_namespace"])
		require.Equal(t, NoValue, tags["dst_k8s_namespace"])
		if direction == DirectionIncoming {
			require.Equal(t, "source", tags["server_k8s_namespace"])
		} else if direction == DirectionOutgoing {
			require.Equal(t, "source", tags["client_k8s_namespace"])
		} else {
			require.NotContains(t, tags, "client_k8s_namespace")
			require.NotContains(t, tags, "server_k8s_namespace")
		}
	}
}

func TestLateRoleRefinesUnknownAggregateWithoutRecounting(t *testing.T) {
	c := newFlowCore(4096)
	const connections = 1000
	for i := 0; i < connections; i++ {
		key, info := testFlow(uint64(i+1), 100, 45000, uint16(10000+i))
		raw := flowSnapshot{Stats: ConnectionStatsC{sent_bytes: 100, recv_bytes: 50, direction: ConnDirectionUnknown}}
		require.NoError(t, c.observe(&c.state, key, raw, info, false))
	}
	require.Len(t, c.state.Frames, 1)
	for _, frame := range c.state.Frames {
		require.Equal(t, uint8(ConnDirectionUnknown), frame.Stats.Stats.Direction)
		require.Equal(t, uint32(math.MaxUint32), frame.Info.Sport)
		require.Equal(t, uint32(math.MaxUint32), frame.Info.Dport)
	}
	for i := 0; i < connections; i++ {
		key, info := testFlow(uint64(i+1), 100, 45000, uint16(10000+i))
		raw := flowSnapshot{Stats: ConnectionStatsC{sent_bytes: 150, recv_bytes: 75, direction: ConnDirectionIncoming}, Lifecycle: 3}
		require.NoError(t, c.observe(&c.state, key, raw, info, true))
	}
	require.Len(t, c.state.Frames, 1)
	for _, frame := range c.state.Frames {
		require.Equal(t, uint8(ConnDirectionIncoming), frame.Stats.Stats.Direction)
		require.Equal(t, uint32(45000), frame.Info.Sport)
		require.Equal(t, uint32(math.MaxUint32), frame.Info.Dport)
		require.Equal(t, uint64(connections*150), frame.Stats.Stats.SentBytes)
		require.Equal(t, uint64(connections*75), frame.Stats.Stats.RecvBytes)
		require.Equal(t, int64(connections), frame.Stats.TotalClosed)
	}
}
