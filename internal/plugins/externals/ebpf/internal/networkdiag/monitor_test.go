// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package networkdiag

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/require"
)

func failure(at time.Time, id string) Observation {
	return Observation{Entity: Entity{Scope: "connection", PID: 123, NetNS: "9", Protocol: "tcp", Role: "client", RoleSource: "connect", RemoteIP: "10.0.0.2", ServicePort: 443},
		Type: "connect_refused", Level: "warn", Count: 1, Sample: Sample{ID: id, AtNS: at.UnixNano(), Stage: "connect", Errno: -111}}
}

func TestStormKeepsCountsWithinStateAndSampleBudgets(t *testing.T) {
	for _, tc := range []struct {
		name     string
		groups   int
		distinct int
		retained int
	}{
		{name: "configured_small", groups: 2, distinct: 20, retained: 2},
		{name: "busy_node_default", distinct: 8192, retained: 4096},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := New(Config{Enabled: true, MaxGroups: tc.groups}, map[string]string{"host": "test"})
			detail := strings.Repeat("x", 100000)
			now := time.Now()
			observations := max(10000, tc.distinct*4)
			for i := 0; i < observations; i++ {
				o := failure(now, fmt.Sprint(i))
				o.Entity.PID = uint32(i % tc.distinct)
				o.Sample.Detail = detail
				m.Observe(o)
			}
			require.Len(t, m.groups, tc.retained)
			require.Equal(t, uint64(observations), m.totals["connect_refused"])
			require.Positive(t, m.droppedGroups)
			require.Positive(t, m.omittedSamples)
			require.LessOrEqual(t, m.stateBytes, stateBudget)
			for _, el := range m.groups {
				g := el.Value.(*problemGroup)
				require.LessOrEqual(t, g.SampleCount, maxSamples)
				for _, s := range g.Samples[:g.SampleCount] {
					require.LessOrEqual(t, len(s.Detail), 256)
				}
			}
			m.flush(now, false)
			for _, b := range m.queue {
				if b.Category == point.Logging {
					require.NotContains(t, string(b.Payload), strings.Repeat("x", 1000))
				}
			}
		})
	}
}

func TestRepeatedConnectionEvidenceUpdatesOneSample(t *testing.T) {
	m := New(DefaultConfig(), nil)
	now := time.Now()
	for i := 0; i < 100; i++ {
		o := failure(now, "same-generation")
		o.Sample.RTOFires = uint32(i)
		m.Observe(o)
	}
	g := m.order.Front().Value.(*problemGroup)
	require.Equal(t, 1, g.SampleCount)
	require.Equal(t, uint64(100), g.Total)
	require.Equal(t, uint32(99), g.Samples[0].RTOFires)
}

func TestNoTrafficOrPartialEvidenceCannotRecover(t *testing.T) {
	m := New(DefaultConfig(), nil)
	now := time.Now()
	o := failure(now, "failed")
	m.Observe(o)
	m.flush(now, false)
	m.flush(now.Add(3*time.Minute), false)
	require.Len(t, m.groups, 1, "no traffic is not recovery")
	m.ConfirmSuccess(o.Entity, now.Add(4*time.Minute), false)
	m.flush(now.Add(4*time.Minute), false)
	require.Zero(t, m.order.Front().Value.(*problemGroup).GoodWindows)
	m.Health(map[string]int64{"connection_evidence_complete": 1}, nil)
	m.ConfirmSuccess(o.Entity, now.Add(5*time.Minute), true)
	m.flush(now.Add(5*time.Minute), false)
	require.Equal(t, 1, m.order.Front().Value.(*problemGroup).GoodWindows)
	m.Health(map[string]int64{"connection_evidence_complete": 0}, nil)
	require.Zero(t, m.order.Front().Value.(*problemGroup).GoodWindows)
	m.Health(map[string]int64{"connection_evidence_complete": 1}, nil)
	m.ConfirmSuccess(o.Entity, now.Add(6*time.Minute), true)
	m.flush(now.Add(6*time.Minute), false)
	m.ConfirmSuccess(o.Entity, now.Add(7*time.Minute), true)
	m.flush(now.Add(7*time.Minute), false)
	require.Empty(t, m.groups)
	require.Equal(t, uint64(4), m.totals["connect_success"], "known outcomes remain counted even when recovery is suppressed")
}

func TestCounterBaselineResetAndStaleSample(t *testing.T) {
	config := DefaultConfig()
	config.FullMetrics = true
	m := New(config, nil)
	now := time.Now()
	require.Zero(t, m.Counter("9", "Udp.InErrors", 100, now))
	require.Equal(t, uint64(2), m.Counter("9", "Udp.InErrors", 102, now.Add(time.Second)))
	require.Zero(t, m.Counter("9", "Udp.InErrors", 500, now))
	require.Zero(t, m.Counter("9", "Udp.InErrors", 1, now.Add(2*time.Second)))
	pts := m.metricPoints(now.Add(3 * time.Second))
	require.Len(t, pts, 2)
	require.Equal(t, int64(1), pts[1].Get("udp_receive_errors_total"))
	require.Equal(t, int64(2), pts[1].Get("udp_receive_errors_delta"))
	m.flush(now.Add(3*time.Second), false)
	require.Equal(t, int64(0), m.metricPoints(now.Add(4 * time.Second))[1].Get("udp_receive_errors_delta"))
}

func TestFullMetricsRenameKernelSourcesWithoutChangingValues(t *testing.T) {
	config := DefaultConfig()
	config.FullMetrics = true
	m := New(config, map[string]string{"host": "test"})
	now := time.Now()
	sources := map[string]string{
		"Icmp6.InDestUnreachs": "icmpv6_receive_destination_unreachable",
		"Icmp6.InPktTooBigs":   "icmpv6_receive_packet_too_big",
		"TcpExt.ListenDrops":   "tcp_listen_drops",
		"Tcp.InErrors":         "tcp_receive_errors",
		"Udp6.RcvbufErrors":    "udpv6_receive_buffer_errors",
		"Ip.InDiscards":        "ipv4_receive_discards",
	}
	for source := range sources {
		require.Zero(t, m.Counter("9", source, 100, now))
		require.Equal(t, uint64(3), m.Counter("9", source, 103, now.Add(time.Second)))
	}
	m.Counter("9", "Icmp6.FutureCounter", 100, now)
	pts := m.metricPoints(now.Add(2 * time.Second))
	require.Len(t, pts, 2)
	require.Equal(t, "namespace", pts[1].GetTag("scope"))
	require.Equal(t, "9", pts[1].GetTag("netns"))
	for source, name := range sources {
		require.Equal(t, int64(103), pts[1].Get(name+"_total"))
		require.Equal(t, int64(3), pts[1].Get(name+"_delta"))
		require.Nil(t, pts[1].Get(strings.ReplaceAll(source, ".", "_")+"_total"))
	}
	require.Len(t, pts[1].TimeSeriesHash(), len(sources)*2+2, "no aliases or unknown-source timelines")
	m.flush(now.Add(2*time.Second), false)
	for _, name := range sources {
		require.Equal(t, int64(0), m.metricPoints(now.Add(3 * time.Second))[1].Get(name+"_delta"))
	}
}

func TestLogWireBudgetAndOutputQueueAreIndependent(t *testing.T) {
	for _, budget := range []int{4096, DefaultLogBytesPerMinute} {
		t.Run(fmt.Sprint(budget), func(t *testing.T) {
			m := New(Config{Enabled: true, MaxGroups: DefaultGroups, LogBytesPerMinute: budget}, nil)
			now := time.Now()
			for i := 0; i < 2000; i++ {
				o := failure(now, fmt.Sprint(i))
				o.Entity.PID = uint32(i)
				m.Observe(o)
			}
			m.flush(now, false)
			logBytes := 0
			for _, b := range m.queue {
				if b.Category == point.Logging {
					logBytes += len(b.Payload)
				}
			}
			require.LessOrEqual(t, logBytes, 4*budget)
			require.Positive(t, m.limitedLogs)
			require.LessOrEqual(t, m.queueBytes, queueBudget)
			oldTokens := m.tokens
			oldPointTokens := m.pointTokens
			m.queueBytes = queueBudget
			m.flush(now.Add(time.Minute), false)
			require.Positive(t, m.droppedPoints)
			require.GreaterOrEqual(t, m.tokens, oldTokens, "queue rejection must not consume the log wire budget")
			require.GreaterOrEqual(t, m.pointTokens, oldPointTokens, "queue rejection must not consume log record tokens")
		})
	}
}

func TestMetricLabelsDoNotIncludeConnectionsOrProcesses(t *testing.T) {
	m := New(DefaultConfig(), map[string]string{"host": "test"})
	m.Observe(failure(time.Now(), "socket-generation"))
	pt := m.metricPoints(time.Now())[0]
	require.Equal(t, map[string]string{"host": "test"}, pt.MapTags())
	require.NotContains(t, pt.InfluxFields(), "pid")
	require.NotContains(t, pt.InfluxFields(), "connection_id")
}

func TestWorkerRetriesIdenticalPayloadAndShutdownCancelsRequest(t *testing.T) {
	m := New(DefaultConfig(), nil)
	m.sendCtx, m.sendCancel = context.WithCancel(context.Background())
	requests := make(chan []byte, 8)
	m.post = func(ctx context.Context, b batch) error {
		requests <- append([]byte(nil), b.Payload...)
		if len(b.Payload) == 1 {
			return errors.New("temporary")
		}
		<-ctx.Done()
		return ctx.Err()
	}
	m.queue = []batch{{Category: point.Logging, Payload: []byte("x"), Points: 1, At: time.Now()}}
	m.queueBytes = 1
	go m.run()
	m.wake()
	first := <-requests
	time.Sleep(1100 * time.Millisecond)
	m.wake()
	select {
	case second := <-requests:
		require.Equal(t, first, second)
	case <-time.After(2 * time.Second):
		t.Fatal("retry did not resume")
	}
	start := time.Now()
	m.Close()
	require.Less(t, time.Since(start), 6*time.Second)
	require.Zero(t, m.queueBytes)
	require.Positive(t, m.droppedPoints)
}

func TestDefaultTimelineCountSurvivesNamespaceAndProcessChurn(t *testing.T) {
	now := time.Now()
	m := New(DefaultConfig(), map[string]string{"host": "busy-node", "service": "ebpf"})
	before := m.metricPoints(now)
	require.Len(t, before, 1)
	require.Len(t, before[0].TimeSeriesHash(), 41)
	for i := 0; i < 1000; i++ {
		ns := fmt.Sprint(i)
		m.Counter(ns, "TcpExt.ListenOverflows", 100, now)
		require.Equal(t, uint64(2), m.Counter(ns, "TcpExt.ListenOverflows", 102, now.Add(time.Second)))
		m.InterfaceCounter(ns, "eth0", "rx_dropped", 10, now)
		m.InterfaceCounter(ns, "eth0", "rx_dropped", 11, now.Add(time.Second))
		o := failure(now, ns)
		o.Entity.NetNS, o.Entity.PID = ns, uint32(i+1)
		m.Observe(o)
	}
	m.Health(map[string]int64{"connection_evidence_complete": 1, "namespace_samples": 1000, "map_flow_entries": 2000}, map[string]bool{"tcp_queue_snapshots": true, "some_future_capability": true})
	after := m.metricPoints(now.Add(2 * time.Second))
	require.Len(t, after, 1)
	require.ElementsMatch(t, before[0].TimeSeriesHash(), after[0].TimeSeriesHash())
	require.Equal(t, map[string]string{"host": "busy-node", "service": "ebpf"}, after[0].MapTags())
	require.Equal(t, int64(1000), after[0].Get("connect_refused_total"))
	require.Equal(t, int64(1000), after[0].Get("namespace_samples"))
	require.Equal(t, true, after[0].Get("tcp_queue_snapshots_available"))
	require.Equal(t, int64(0), after[0].Get("connect_timeout_total"))
	require.Equal(t, false, after[0].Get("dns_capture_available"))
	require.NotContains(t, after[0].InfluxFields(), "map_flow_entries")
	require.Len(t, m.counters, 2000, "source baselines remain for fault attribution")
}

func TestMetricModesRetainSourceDeltasAndLogEvidence(t *testing.T) {
	now := time.Now()
	var documents []eventDocument
	for _, full := range []bool{false, true} {
		config := DefaultConfig()
		config.FullMetrics = full
		m := New(config, map[string]string{"host": "test"})
		require.Zero(t, m.Counter("9", "TcpExt.ListenOverflows", 100, now))
		delta := m.Counter("9", "TcpExt.ListenOverflows", 102, now.Add(time.Second))
		require.Equal(t, uint64(2), delta)
		m.Observe(Observation{Entity: Entity{Scope: "namespace", NetNS: "9"}, Type: "listener_overflow", Level: "warn", Count: delta, Sample: Sample{AtNS: now.UnixNano(), Stage: "network_stack"}})
		m.Health(map[string]int64{"connection_evidence_complete": 1}, map[string]bool{"tcp_queue_snapshots": true})
		pts := m.metricPoints(now.Add(2 * time.Second))
		require.Equal(t, int64(2), pts[0].Get("listener_overflow_total"))
		if full {
			require.Len(t, pts, 2)
			require.Equal(t, "9", pts[1].GetTag("netns"))
			require.Equal(t, int64(102), pts[1].Get("tcp_listen_overflows_total"))
			require.Equal(t, int64(2), pts[1].Get("tcp_listen_overflows_delta"))
		} else {
			require.Len(t, pts, 1)
		}
		pt, err := m.eventPoint(m.order.Front().Value.(*problemGroup), now.Add(2*time.Second), "observed")
		require.NoError(t, err)
		var doc eventDocument
		require.NoError(t, json.Unmarshal([]byte(pt.Get("message").(string)), &doc))
		doc.Session = ""
		documents = append(documents, doc)
		m.flush(now.Add(2*time.Second), false)
		require.Zero(t, m.counters[counterKey{"9", "", "TcpExt.ListenOverflows"}].Delta)
		require.Equal(t, uint64(1), m.Counter("9", "TcpExt.ListenOverflows", 103, now.Add(3*time.Second)))
		m.metricPoints(now.Add(retention + 4*time.Second))
		require.Empty(t, m.counters, "node mode must also retire expired source baselines")
		require.Zero(t, m.Counter("9", "TcpExt.ListenOverflows", 500, now.Add(retention+5*time.Second)))
	}
	require.Equal(t, documents[0], documents[1], "metric selection must not change fault attribution or samples")
}

func TestFullMetricsOnlyEmitInterfacesWithNewErrors(t *testing.T) {
	now := time.Now()
	config := DefaultConfig()
	config.FullMetrics = true
	m := New(config, nil)
	for _, name := range []string{"rx_errors", "rx_dropped", "tx_errors", "tx_dropped"} {
		m.InterfaceCounter("9", "eth0", name, 10, now)
	}
	require.Len(t, m.metricPoints(now), 1)
	require.Equal(t, uint64(2), m.InterfaceCounter("9", "eth0", "rx_dropped", 12, now.Add(time.Second)))
	pts := m.metricPoints(now.Add(time.Second))
	require.Len(t, pts, 2)
	require.Equal(t, "interface", pts[1].GetTag("scope"))
	require.Equal(t, "eth0", pts[1].GetTag("interface"))
	require.Len(t, pts[1].TimeSeriesHash(), 10)
	require.Equal(t, int64(2), pts[1].Get("interface_receive_drops_delta"))
	m.flush(now.Add(time.Second), false)
	require.Len(t, m.metricPoints(now.Add(2*time.Second)), 1)
}

func queuedLogs(m *Monitor) int {
	count := 0
	for _, b := range m.queue {
		if b.Category == point.Logging {
			count += b.Points
		}
	}
	return count
}

func TestLogRecordBudgetRefillsAndCapsBursts(t *testing.T) {
	now := time.Now()
	m := New(Config{Enabled: true, LogBytesPerMinute: 1 << 20, LogPointsPerMinute: 2}, nil)
	m.tokenAt = now
	for i := 0; i < 20; i++ {
		o := failure(now, fmt.Sprint(i))
		o.Entity.PID = uint32(i + 1)
		m.Observe(o)
	}
	m.flush(now, false)
	require.Equal(t, 8, queuedLogs(m), "initial burst allows four minutes of records")
	require.Zero(t, m.pointTokens)
	require.Positive(t, m.limitedLogs)
	m.flush(now, false)
	require.Equal(t, 8, queuedLogs(m), "no elapsed time means no new record tokens")
	m.flush(now.Add(time.Minute), false)
	require.Equal(t, 10, queuedLogs(m), "one minute replenishes two records")
	m.flush(now.Add(10*time.Minute), false)
	require.Equal(t, 18, queuedLogs(m), "idle time does not accumulate more than four minutes of burst")
	require.Zero(t, m.pointTokens)
	require.Equal(t, uint64(20), m.totals["connect_refused"], "rate limiting preserves observed counts")
}

func TestLogQueueFailureDoesNotSpendEitherBudget(t *testing.T) {
	now := time.Now()
	m := New(Config{Enabled: true, LogBytesPerMinute: 1 << 20, LogPointsPerMinute: 2}, nil)
	m.tokenAt = now
	m.Observe(failure(now, "first"))
	bytes, points := m.tokens, m.pointTokens
	m.queueBytes = queueBudget
	m.flush(now, false)
	require.Equal(t, bytes, m.tokens)
	require.Equal(t, points, m.pointTokens)
	require.Zero(t, queuedLogs(m))
	require.Zero(t, m.order.Front().Value.(*problemGroup).Reported)
	m.queueBytes = 0
	m.flush(now, false)
	require.Equal(t, 1, queuedLogs(m))
	require.Less(t, m.tokens, bytes)
	require.Equal(t, points-1, m.pointTokens)
	require.Equal(t, uint64(1), m.order.Front().Value.(*problemGroup).Reported)
}

func TestLogRecordBudgetDefaultsAndClamp(t *testing.T) {
	for _, tc := range []struct {
		configured, want int
	}{{0, DefaultLogPointsPerMinute}, {-1, DefaultLogPointsPerMinute}, {1, 1}, {100000, DefaultGroups}} {
		m := New(Config{Enabled: true, LogPointsPerMinute: tc.configured}, nil)
		require.Equal(t, tc.want, m.config.LogPointsPerMinute)
		require.Equal(t, float64(tc.want*4), m.pointTokens)
	}
}

func TestOversizedLogIsRejectedOnceWithoutLosingCounts(t *testing.T) {
	now := time.Now()
	tags := map[string]string{"host": "test"}
	for i := 0; i < 20; i++ {
		tags[fmt.Sprintf("tag_%d", i)] = strings.Repeat("x", 1024)
	}
	m := New(DefaultConfig(), tags)
	m.tokenAt = now
	m.Observe(failure(now, "first"))
	bytes, points := m.tokens, m.pointTokens
	m.flush(now, false)
	require.Zero(t, queuedLogs(m))
	require.Equal(t, uint64(1), m.rejectedPoints)
	require.Equal(t, bytes, m.tokens)
	require.Equal(t, points, m.pointTokens)
	require.Zero(t, m.order.Front().Value.(*problemGroup).Reported)
	m.flush(now.Add(5*time.Second), false)
	require.Equal(t, uint64(1), m.rejectedPoints, "the same oversized facts must not be rejected repeatedly")
	m.tags = map[string]string{"host": "test"}
	m.Observe(failure(now.Add(10*time.Second), "second"))
	m.flush(now.Add(10*time.Second), false)
	require.Equal(t, 1, queuedLogs(m))
	require.Equal(t, uint64(2), m.totals["connect_refused"])
	require.Equal(t, uint64(2), m.order.Front().Value.(*problemGroup).Reported)
	for _, b := range m.queue {
		if b.Category == point.Logging {
			require.LessOrEqual(t, len(b.Payload), maxLogBytes)
		}
	}
}

func TestFaultEvidenceMessageSurvivesQueuedProtobuf(t *testing.T) {
	m := New(DefaultConfig(), map[string]string{"host": "test-node"})
	now := time.Now()
	m.Observe(failure(now, "known-connection"))
	m.flush(now.Add(time.Second), false)
	count := 0
	for _, b := range m.queue {
		if b.Category != point.Logging {
			continue
		}
		lp, err := point.PB2LP(b.Payload)
		require.NoError(t, err)
		text := string(lp)
		require.Contains(t, text, "message=")
		require.Contains(t, text, "ebpf_network_event/v1")
		require.Contains(t, text, "known-connection")
		require.Contains(t, text, "connect_refused")
		count++
	}
	require.Equal(t, 1, count)
}
