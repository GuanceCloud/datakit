// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package networkdiag

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/require"
)

func connectionIssue(at time.Time, id, phase string, retrans uint64) Observation {
	o := failure(at, id)
	o.Type, o.Sample.Phase, o.Sample.Reason = ConnectionIssue, phase, "ack_stall"
	o.Sample.Stage, o.Sample.State = "transfer", "ESTABLISHED"
	o.Sample.RetransmitCounterAvailable, o.Sample.RetransmitsSinceObserved = true, retrans
	o.Sample.FaultValuesAvailable = true
	return o
}

func logCount(m *Monitor) int {
	count := 0
	for _, b := range m.queue {
		if b.Category == point.Logging {
			count += b.Points
		}
	}
	return count
}

func TestFifteenSevereConnectionsKeepOwnStartChangesAndEnd(t *testing.T) {
	m := New(DefaultConfig(), nil)
	now := time.Now()
	for i := 0; i < 15; i++ {
		m.Observe(connectionIssue(now, fmt.Sprint(i), "started", 1))
	}
	require.Len(t, m.groups, 15, "connections at the same endpoint cannot replace each other's evidence")
	m.flush(now, false)
	require.Equal(t, 15, logCount(m))
	totalLogs, totalBytes := 15, 0
	for _, b := range m.queue {
		if b.Category == point.Logging {
			totalBytes += len(b.Payload)
		}
	}
	for len(m.queue) > 0 {
		m.ack(false)
	}
	for minute := 1; minute <= 16; minute++ {
		for i := 0; i < 15; i++ {
			m.Observe(connectionIssue(now.Add(time.Duration(minute)*time.Minute), fmt.Sprint(i), "updated", uint64(2*minute)))
		}
		m.flush(now.Add(time.Duration(minute)*time.Minute), false)
		expected := 0
		if minute%5 == 0 {
			expected = 15
		}
		require.Equal(t, expected, logCount(m))
		totalLogs += logCount(m)
		for _, b := range m.queue {
			if b.Category == point.Logging {
				totalBytes += len(b.Payload)
			}
		}
		for len(m.queue) > 0 {
			m.ack(false)
		}
	}
	require.Zero(t, logCount(m), "intermediate observations coalesce for five minutes")
	closedAt := now.Add(967 * time.Second)
	for i := 0; i < 15; i++ {
		o := connectionIssue(closedAt, fmt.Sprint(i), "closed", 33)
		o.Sample.Reason, o.Sample.SocketErrno, o.Sample.State, o.Sample.Final = "socket_error", -110, "CLOSE", true
		m.Observe(o)
	}
	for _, el := range m.groups {
		g := el.Value.(*problemGroup)
		require.Len(t, g.Samples[:g.SampleCount], 3)
		require.Equal(t, "started", g.Samples[0].Phase)
		require.Equal(t, now.UnixNano(), g.Samples[0].AtNS)
		require.Equal(t, uint64(32), g.Samples[1].RetransmitsSinceObserved)
		require.Equal(t, "closed", g.Samples[2].Phase)
		require.Equal(t, int32(-110), g.Samples[2].SocketErrno)
		pt, err := m.eventPoint(g, closedAt, "closed")
		require.NoError(t, err)
		var doc eventDocument
		require.NoError(t, json.Unmarshal([]byte(pt.Get("message").(string)), &doc))
		require.Equal(t, g.Key.Entity.ConnectionID, pt.Get("connection_id"))
		require.Equal(t, g.Key.Entity.ConnectionID, doc.Samples[0].ID)
		require.False(t, doc.Partial)
	}
	m.flush(closedAt, false)
	require.Equal(t, 15, logCount(m), "final evidence bypasses the intermediate report interval")
	for _, b := range m.queue {
		if b.Category != point.Logging {
			continue
		}
		lp, err := point.PB2LP(b.Payload)
		require.NoError(t, err)
		require.Contains(t, string(lp), "tcp_connection_issue")
		require.Contains(t, string(lp), "socket_error")
		require.Contains(t, string(lp), "closed")
		require.Contains(t, string(lp), "started")
	}
	require.Empty(t, m.groups)
	require.Zero(t, m.stateBytes, "queued final payloads no longer need live incident groups")
	require.Zero(t, m.droppedGroups)
	require.Zero(t, m.omittedSamples)
	totalLogs += logCount(m)
	for _, b := range m.queue {
		if b.Category == point.Logging {
			totalBytes += len(b.Payload)
		}
	}
	require.Equal(t, 75, totalLogs)
	t.Logf("15 connection timelines over 967 simulated seconds: logs=%d protobuf_bytes=%d", totalLogs, totalBytes)
}

func TestConnectionEvidenceRespectsBudgetAndMarksMissingStart(t *testing.T) {
	m := New(Config{Enabled: true, MaxGroups: 2}, nil)
	now := time.Now()
	for i := 0; i < 20; i++ {
		m.Observe(connectionIssue(now, fmt.Sprint(i), "started", 1))
	}
	require.Len(t, m.groups, 2)
	require.Equal(t, uint64(18), m.droppedGroups)
	require.LessOrEqual(t, m.stateBytes, stateBudget)
	m.tokens, m.pointTokens, m.tokenAt = 0, 0, now
	m.Observe(connectionIssue(now, "0", "closed", 9))
	m.flush(now, false)
	require.Len(t, m.groups, 2, "budget exhaustion retains pending final evidence")
	m.tokens, m.pointTokens = 1<<20, 100
	m.flush(now, false)
	require.Equal(t, 2, logCount(m))
	require.Len(t, m.groups, 1)
	m.Observe(connectionIssue(now.Add(time.Second), "new-final-only", "closed", 9))
	var final *problemGroup
	for _, el := range m.groups {
		g := el.Value.(*problemGroup)
		if g.Key.Entity.ConnectionID == "new-final-only" {
			final = g
		}
	}
	require.NotNil(t, final)
	require.True(t, final.Partial, "a final observation cannot invent missing start history")
	m.Health(map[string]int64{"connection_evidence_complete": 0}, nil)
	for _, el := range m.groups {
		require.True(t, el.Value.(*problemGroup).Partial)
	}
}

func TestConnectionIdentitySurvivesMetadataEnrichment(t *testing.T) {
	m := New(DefaultConfig(), nil)
	now := time.Now()
	first := connectionIssue(now, "same-generation", "started", 1)
	first.Entity.Process, first.Entity.Service, first.Entity.Role = "", "", "unknown"
	m.Observe(first)
	next := connectionIssue(now.Add(time.Minute), "same-generation", "updated", 2)
	next.Entity.Process, next.Entity.Service, next.Entity.Role = "go-service", "payment", "client"
	m.Observe(next)
	require.Len(t, m.groups, 1)
	g := m.order.Front().Value.(*problemGroup)
	require.Equal(t, now.UnixNano(), g.Samples[0].AtNS)
	require.Equal(t, "payment", g.Key.Entity.Service)
	require.Equal(t, "client", g.Key.Entity.Role)
	next.Entity.Process, next.Entity.Service, next.Entity.Role = "", "", "unknown"
	next.Sample.Phase = "closed"
	next.Sample.AtNS = now.Add(2 * time.Minute).UnixNano()
	m.Observe(next)
	require.Equal(t, "payment", g.Key.Entity.Service, "process exit cannot erase known metadata")
	require.Equal(t, "client", g.Key.Entity.Role)
	m.flush(now.Add(2*time.Minute), false)
	require.Empty(t, m.groups, "canonical identity must also be used when retiring groups")
	require.Zero(t, m.stateBytes)
}

func TestConnectionPodAttributionSurvivesProcessAndPodExit(t *testing.T) {
	m := New(DefaultConfig(), nil)
	now := time.Now()
	first := connectionIssue(now, "pod-generation", "started", 1)
	first.Entity.K8sPodName, first.Entity.K8sNamespace, first.Entity.K8sWorkloadName = "payment-7f8d-abc", "production", "payment"
	m.Observe(first)
	next := connectionIssue(now.Add(time.Minute), "pod-generation", "updated", 9)
	m.Observe(next)
	require.Len(t, m.groups, 1)
	g := m.order.Front().Value.(*problemGroup)
	require.Equal(t, first.Entity.K8sPodName, g.Key.Entity.K8sPodName)
	// Reused metadata must not replace the workload captured for this socket.
	next.Entity.K8sPodName, next.Entity.K8sNamespace, next.Entity.K8sWorkloadName = "other-pod", "other-ns", "other-workload"
	next.Sample.Phase = "closed"
	m.Observe(next)
	pt, err := m.eventPoint(g, now.Add(2*time.Minute), "closed")
	require.NoError(t, err)
	require.Equal(t, first.Entity.K8sPodName, pt.Get("k8s_pod_name"))
	require.Equal(t, first.Entity.K8sNamespace, pt.Get("k8s_namespace"))
	require.Equal(t, first.Entity.K8sWorkloadName, pt.Get("k8s_workload_name"))
	require.Empty(t, pt.GetTag("k8s_pod_name"), "Pod identity is a log field, not a metric dimension")
	var doc eventDocument
	require.NoError(t, json.Unmarshal([]byte(pt.Get("message").(string)), &doc))
	require.Equal(t, first.Entity.K8sPodName, doc.Entity.K8sPodName)
	require.Equal(t, first.Entity.K8sNamespace, doc.Entity.K8sNamespace)
	require.Len(t, m.groups, 1, "metadata cannot split a connection timeline")
}
