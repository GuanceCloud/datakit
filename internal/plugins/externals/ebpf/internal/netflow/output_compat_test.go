//go:build linux

package netflow

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// Lock the external schema, types, endpoint roles, defaults and port rollup.
// The PID tag is restored to match the existing per-process aggregation key.
func TestNetflowOutputCompatibility(t *testing.T) {
	oldUDP := enableUDP
	enableUDP = true
	defer func() { enableUDP = oldUDP }()
	for _, tcp := range []bool{true, false} {
		k, info := testFlow(10, 100, 40000, 80)
		info.ProcessName = "fixture"
		transport := transportTCP
		if !tcp {
			info.Meta = ConnL4UDP
			k.Conn.meta = ConnL4UDP
			transport = transportUDP
		}
		stats := ConnFullStats{Stats: ConnectionStats{SentBytes: 200, RecvBytes: 100, SentPackets: 5, RecvPackets: 3, Direction: ConnDirectionOutgoing}, TCPStats: ConnectionTCPStats{Rtt: 1200, RttVar: 300, Retransmits: 2, ConnectAttempts: 4, ConnectFailures: 1, CloseWait: 1, LastAck: 1, TimeWait: 1}, TotalClosed: 1, TotalEstablished: 3}
		agg := FlowAgg{}
		require.NoError(t, agg.Append(info, stats))
		pts := agg.ToPoint(map[string]string{"host": "test"}, nil)
		require.Len(t, pts, 1)
		pt := pts[0]
		require.Equal(t, "netflow", pt.Name())
		require.Equal(t, map[string]string{
			"family": "IPv4", "direction": "outgoing", "transport": transport, "src_ip": "10.23.0.1", "dst_ip": "10.23.0.2",
			"src_ip_type": "private", "dst_ip_type": "private", "netns": "9", "dst_nat_ip": NoValue, "dst_nat_port": NoValue,
			"pid": "42", "process_name": "fixture", "src_port": "*", "dst_port": "80", "conn_side": "client", "server_ip": "10.23.0.2",
			"server_ip_type": "private", "server_port": "80", "client_ip": "10.23.0.1", "client_ip_type": "private", "client_port": "*", "host": "test",
		}, pt.MapTags())
		fields := map[string]any{"bytes_written": int64(200), "bytes_read": int64(100), "packets_written": int64(5), "packets_read": int64(3), "client_sent": int64(200), "server_sent": int64(100)}
		if tcp {
			for key, value := range map[string]int64{"rtt": 1200, "rtt_var": 300, "retransmits": 2, "tcp_connect_attempts": 4, "tcp_connect_failures": 1, "tcp_closed": 1, "tcp_established": 3, "tcp_close_wait": 1, "tcp_last_ack": 1, "tcp_time_wait": 1} {
				fields[key] = value
			}
		}
		actual := pt.InfluxFields()
		for name, value := range fields {
			require.Equal(t, value, actual[name], name)
		}
		extra := map[string]any{}
		(networkSummary{}).fields(extra, tcp)
		for name, value := range extra {
			require.Equal(t, value, actual[name], name)
		}
		require.Len(t, actual, len(fields)+len(extra))
	}
}
func TestZeroDatagramHasCompatiblePacketFields(t *testing.T) {
	oldUDP := enableUDP
	enableUDP = true
	defer func() { enableUDP = oldUDP }()
	_, info := testFlow(10, 100, 40000, 80)
	info.Meta = ConnL4UDP
	agg := FlowAgg{}
	require.NoError(t, agg.Append(info, ConnFullStats{Stats: ConnectionStats{SentPackets: 1, Direction: ConnDirectionOutgoing}}))
	pts := agg.ToPoint(nil, nil)
	require.Len(t, pts, 1)
	require.Equal(t, int64(1), pts[0].Get("packets_written"))
	require.Equal(t, int64(0), pts[0].Get("bytes_written"))
}

func TestNetflowObservedRoleIsOneStringField(t *testing.T) {
	for _, tc := range []struct {
		name  string
		roles [3]uint64
		want  string
	}{
		{"no_new_observation", [3]uint64{}, ""},
		{"client", [3]uint64{100, 0, 0}, "client"},
		{"server", [3]uint64{0, 2, 0}, "server"},
		{"unknown", [3]uint64{0, 0, 1}, "unknown"},
		{"partially_known", [3]uint64{80, 0, 20}, "mixed"},
		{"multiple_roles", [3]uint64{1, 1, 1}, "mixed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, info := testFlow(10, 100, 40000, 80)
			summary := networkSummary{Roles: tc.roles}
			agg := FlowAgg{}
			require.NoError(t, agg.Append(info, ConnFullStats{Extra: &summary, Stats: ConnectionStats{SentBytes: 1, Direction: ConnDirectionOutgoing}}))
			points := agg.ToPoint(nil, nil)
			require.Len(t, points, 1)
			fields := points[0].InfluxFields()
			if tc.want == "" {
				require.NotContains(t, fields, "tcp_role_observed")
			} else {
				require.Equal(t, tc.want, fields["tcp_role_observed"])
			}
			for _, old := range []string{"tcp_role_observed_client", "tcp_role_observed_server", "tcp_role_observed_unknown"} {
				require.NotContains(t, fields, old)
			}
			require.NotContains(t, points[0].MapTags(), "tcp_role_observed")
			require.Equal(t, DirectionOutgoing, points[0].MapTags()["direction"])
		})
	}
}

func TestNetflowDiagnosticFieldsAreSparseWithoutLosingZeroSamples(t *testing.T) {
	fields := map[string]any{"bytes_written": int64(0)}
	(networkSummary{}).fields(fields, true)
	require.Equal(t, map[string]any{"bytes_written": int64(0)}, fields)
	summary := networkSummary{Outcomes: [4]uint64{0, 1, 0, 0}, SendErrors: 2, Errors: [8]uint64{1},
		ConnectDurationCount: 1, SRTTSamples: 1}
	summary.fields(fields, true)
	require.Equal(t, int64(1), fields["tcp_connect_result_failure"])
	require.Equal(t, int64(2), fields["io_send_errors"])
	require.NotContains(t, fields, "tcp_connect_result_success")
	require.NotContains(t, fields, "tcp_rto_timer_fires")
	require.NotContains(t, fields, "io_recv_errors")
	// Sub-microsecond measurements can be real zero values after conversion.
	for _, name := range []string{"tcp_connect_success_duration_sum_us", "tcp_connect_success_duration_max_us", "tcp_srtt_snapshot_max_us"} {
		require.Equal(t, int64(0), fields[name], name)
	}
	udp := map[string]any{}
	summary.fields(udp, false)
	require.Empty(t, udp)
}
