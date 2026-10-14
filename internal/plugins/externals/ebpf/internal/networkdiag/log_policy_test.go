// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package networkdiag

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func clue(at time.Time, typ, id string, count uint64) Observation {
	o := failure(at, id)
	o.Type, o.Level, o.Count = typ, "info", count
	o.Sample = Sample{ID: id, AtNS: at.UnixNano(), SampleAtNS: at.UnixNano(),
		Stage: "transfer", State: "ESTABLISHED", FaultValuesAvailable: true, QueueValuesAvailable: true}
	return o
}

func TestIsolatedCluesKeepCountersWithoutLogs(t *testing.T) {
	for _, typ := range []string{"tcp_retransmit", "tcp_rto", "tcp_zero_window_probe", "tcp_active_reset", "tcp_received_reset", "listener_queue_full", "tcp_receive_backlog", "tcp_srtt_elevated", "connect_canceled", "connect_unknown"} {
		t.Run(typ, func(t *testing.T) {
			config := DefaultConfig()
			config.FullMetrics = true
			m := New(config, nil)
			now := time.Now()
			o := clue(now, typ, "single", 1)
			o.Sample.UnreadBytes, o.Sample.SRTTUS = 65536, 200000
			m.Observe(o)
			m.flush(now, false)
			m.flush(now.Add(time.Minute), false)
			m.flush(now.Add(2*time.Minute), true)
			require.Zero(t, queuedLogs(m), "shutdown must not turn a weak clue into a log")
			require.Equal(t, int64(1), m.metricPoints(now)[0].Get(typ+"_total"))
			require.Zero(t, m.limitedLogs, "policy suppression is not an output budget failure")
			m.flush(now.Add(31*time.Minute), false)
			require.Empty(t, m.groups)
			require.Zero(t, m.limitedLogs)
			if typ == "connect_canceled" || typ == "connect_unknown" {
				require.Zero(t, m.stateBytes, "count-only outcomes must not occupy the group table")
			}
		})
	}
}

func TestBurstQualificationUsesRecentCountsAndFiveMinuteUpdates(t *testing.T) {
	for _, tc := range []struct {
		typ       string
		threshold uint64
	}{{"tcp_retransmit", 5}, {"tcp_rto", 5}, {"tcp_zero_window_probe", 5}, {"tcp_active_reset", 10}, {"tcp_received_reset", 10}, {"listener_queue_full", 3}} {
		t.Run(tc.typ, func(t *testing.T) {
			m := New(DefaultConfig(), nil)
			now := time.Now()
			m.Observe(clue(now, tc.typ, "one", tc.threshold-1))
			m.flush(now, false)
			require.Zero(t, queuedLogs(m))
			later := now.Add(65 * time.Second)
			m.Observe(clue(later, tc.typ, "two", 1))
			m.flush(later, false)
			require.Zero(t, queuedLogs(m), "sparse lifetime counts must not cross a recent-window threshold")
			m.Observe(clue(later.Add(time.Second), tc.typ, "three", tc.threshold-1))
			m.flush(later.Add(time.Second), false)
			require.Equal(t, 1, queuedLogs(m))
			g := m.order.Front().Value.(*problemGroup)
			require.Equal(t, 2*tc.threshold-1, g.Reported)
			m.Observe(clue(later.Add(time.Minute), tc.typ, "four", tc.threshold))
			m.flush(later.Add(time.Minute), false)
			require.Equal(t, 1, queuedLogs(m), "ordinary clue updates must wait five minutes")
			m.flush(later.Add(5*time.Minute+time.Second), false)
			require.Equal(t, 2, queuedLogs(m))
			m.flush(later.Add(10*time.Minute), false)
			require.Equal(t, 2, queuedLogs(m), "no new observations means no repeat log")
			require.Equal(t, 3*tc.threshold-1, m.totals[tc.typ])
		})
	}
}

func TestPersistentHandshakeAndACKStallKeepLowCountRetransmissions(t *testing.T) {
	for _, tc := range []struct {
		name  string
		state string
		stale bool
		queue bool
		ack   time.Duration
		want  int
	}{
		{"handshake", "SYN_SENT", false, true, 0, 1},
		{"stale_handshake", "SYN_SENT", true, true, 0, 0},
		{"missing_queues", "SYN_SENT", false, false, 0, 0},
		{"old_rto_on_healthy_connection", "ESTABLISHED", false, true, 0, 0},
		{"ack_stalled", "ESTABLISHED", false, true, 15 * time.Second, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := New(DefaultConfig(), nil)
			now := time.Now()
			o := clue(now, "tcp_retransmit", "same", 1)
			o.Sample.State, o.Sample.AgeMS, o.Sample.RTOFires = tc.state, 15000, 4
			o.Sample.QueueValuesAvailable, o.Sample.UnackedBytes = tc.queue, 1
			o.Sample.ACKProgressAtNS = now.Add(-tc.ack).UnixNano()
			if tc.stale {
				o.Sample.SampleAtNS = now.Add(-11 * time.Second).UnixNano()
			}
			m.Observe(o)
			m.flush(now, false)
			require.Equal(t, tc.want, queuedLogs(m))
			require.Equal(t, uint64(1), m.totals[o.Type])
		})
	}
}

func TestBacklogAndRTTRequireFreshContinuousEvidenceOnSameConnection(t *testing.T) {
	for _, typ := range []string{"tcp_receive_backlog", "tcp_srtt_elevated"} {
		for _, tc := range []struct {
			name string
			at   []time.Duration
			ids  []string
			bad  bool
			want int
		}{
			{"continuous", []time.Duration{0, 10 * time.Second, 30 * time.Second}, []string{"a", "a", "a"}, false, 1},
			{"short", []time.Duration{0, 20 * time.Second}, []string{"a", "a"}, false, 0},
			{"different_connections", []time.Duration{0, 35 * time.Second}, []string{"a", "b"}, false, 0},
			{"long_gap", []time.Duration{0, 91 * time.Second, 120 * time.Second}, []string{"a", "a", "a"}, false, 0},
			{"stale_snapshot", []time.Duration{0, 35 * time.Second}, []string{"a", "a"}, true, 0},
		} {
			t.Run(typ+"/"+tc.name, func(t *testing.T) {
				m := New(DefaultConfig(), nil)
				now := time.Now()
				for i, elapsed := range tc.at {
					o := clue(now.Add(elapsed), typ, tc.ids[i], 1)
					o.Sample.UnreadBytes, o.Sample.SRTTUS = 65536, 200000
					if tc.bad && i > 0 {
						o.Sample.SampleAtNS -= int64(11 * time.Second)
					}
					m.Observe(o)
					m.flush(now.Add(elapsed), false)
				}
				require.Equal(t, tc.want, queuedLogs(m))
				require.Equal(t, uint64(len(tc.at)), m.totals[typ])
			})
		}
	}
}

func TestPendingHandshakeWaitsTenSecondsAndHardErrorsStayImmediate(t *testing.T) {
	now := time.Now()
	m := New(DefaultConfig(), nil)
	o := clue(now, "connect_pending", "pending", 1)
	o.Sample.State, o.Sample.Stage, o.Sample.AgeMS = "SYN_SENT", "connect", 9000
	m.Observe(o)
	m.flush(now, false)
	require.Zero(t, queuedLogs(m))
	o.Sample.AtNS, o.Sample.AgeMS = now.Add(time.Second).UnixNano(), 10000
	m.Observe(o)
	m.flush(now.Add(time.Second), false)
	require.Equal(t, 1, queuedLogs(m))
	for _, typ := range []string{"connect_refused", "connect_timeout", "io_reset", "capture_loss", "map_pressure", "output_backlog", "tcp_ack_stall", "tcp_close_wait"} {
		t.Run(typ, func(t *testing.T) {
			m := New(DefaultConfig(), nil)
			o := clue(now, typ, "important", 1)
			if typ == "connect_refused" || typ == "connect_timeout" || typ == "io_reset" {
				o.Level = "warn"
			}
			m.Observe(o)
			m.flush(now, false)
			require.Equal(t, 1, queuedLogs(m))
		})
	}
}

func TestQualifiedClueSurvivesQueueRejection(t *testing.T) {
	now := time.Now()
	m := New(DefaultConfig(), nil)
	m.tokenAt = now
	m.Observe(clue(now, "tcp_retransmit", "burst", 5))
	bytes, points := m.tokens, m.pointTokens
	m.queueBytes = queueBudget
	m.flush(now, false)
	require.Zero(t, queuedLogs(m))
	require.Equal(t, bytes, m.tokens)
	require.Equal(t, points, m.pointTokens)
	m.queueBytes = 0
	m.flush(now.Add(2*time.Minute), false)
	require.Equal(t, 1, queuedLogs(m), "qualification survives the count window while delivery is blocked")
	require.Equal(t, uint64(5), m.order.Front().Value.(*problemGroup).Reported)
}

func TestHardErrorStillLogsWhenItsSampleCannotBeRetained(t *testing.T) {
	now := time.Now()
	m := New(DefaultConfig(), nil)
	m.Observe(failure(now, "first"))
	m.flush(now, false)
	m.stateBytes = stateBudget
	o := failure(now.Add(time.Minute), "second")
	o.Sample.Detail = "new sample cannot fit"
	m.Observe(o)
	m.flush(now.Add(time.Minute), false)
	require.Equal(t, 2, queuedLogs(m))
	require.Equal(t, uint64(2), m.totals[o.Type])
	require.Positive(t, m.omittedSamples)
}

func TestBusyNodeTransientCluesDoNotGenerateLogStorm(t *testing.T) {
	now := time.Now()
	m := New(DefaultConfig(), nil)
	m.tokenAt = now
	logs := 0
	for minute := 0; minute < 10; minute++ {
		at := now.Add(time.Duration(minute) * time.Minute)
		for process := 0; process < 100; process++ {
			for _, typ := range []string{"tcp_retransmit", "tcp_active_reset", "tcp_receive_backlog"} {
				o := clue(at, typ, fmt.Sprintf("%d-%d", minute, process), 1)
				o.Entity.PID = uint32(process + 1)
				o.Sample.UnreadBytes = 65536
				m.Observe(o)
			}
		}
		m.flush(at, false)
		logs += queuedLogs(m)
		// Model a healthy sender, so queue capacity cannot mask log volume.
		m.queue, m.queueBytes = nil, 0
	}
	require.Zero(t, logs, "isolated retransmits, resets and transient receive bursts should remain counters")
	for _, typ := range []string{"tcp_retransmit", "tcp_active_reset", "tcp_receive_backlog"} {
		require.Equal(t, uint64(1000), m.totals[typ])
	}
	require.LessOrEqual(t, m.stateBytes, stateBudget)
	require.Len(t, m.groups, 300)
	m.Observe(failure(now.Add(10*time.Minute), "real-failure"))
	m.flush(now.Add(10*time.Minute), false)
	require.Equal(t, 1, queuedLogs(m), "a hard failure still gets a log during the transient workload")
}
