//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package netflow

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type bindingDNSRecord struct {
	domain string
	calls  int
}

func (r *bindingDNSRecord) LookupAddr(string) string { return "unscoped.invalid" }
func (r *bindingDNSRecord) LookupForConnection(ip, client, ns string) string {
	r.calls++
	return r.domain
}

func TestDNSBindingSurvivesExpiryAndEndsWithSocketGeneration(t *testing.T) {
	previous := dnsRecord
	defer func() { dnsRecord = previous }()
	record := &bindingDNSRecord{domain: "tidb.example.com"}
	dnsRecord = record
	core := newFlowCore(16)
	key, info := testFlow(10, 100, 40000, 4000)
	raw := flowSnapshot{Stats: ConnectionStatsC{sent_bytes: 100, direction: ConnDirectionOutgoing}}
	require.NoError(t, core.observe(&core.state, key, raw, info, false))
	require.Equal(t, "tidb.example.com", core.state.Flows[key].Info.dnsDomain)
	// A later report must use the connection's binding, not an expired or replaced RR.
	for _, name := range []string{"", "different.example.com"} {
		record.domain = name
		core.state.Period++
		core.state.Frames = map[frameKey]flowFrame{}
		raw.Stats.sent_bytes += 10
		require.NoError(t, core.observe(&core.state, key, raw, info, false))
		require.Equal(t, "tidb.example.com", core.state.Flows[key].Info.dnsDomain)
		agg := FlowAgg{}
		for _, frame := range core.state.Frames {
			require.NoError(t, agg.Append(frame.Info, frame.Stats))
		}
		points := agg.ToPoint(nil, nil)
		require.Len(t, points, 1)
		require.Equal(t, "tidb.example.com", points[0].Get("server_domain"))
	}
	require.Equal(t, 1, record.calls, "unchanged bindings need no repeated cache lookup")
	record.domain = ""
	key.Birth++
	require.NoError(t, core.observe(&core.state, key, raw, info, false))
	require.Empty(t, core.state.Flows[key].Info.dnsDomain, "socket reuse cannot inherit the previous name")
	require.Equal(t, 2, record.calls)
	record.domain = "future.example.com"
	raw.Stats.sent_bytes++
	require.NoError(t, core.observe(&core.state, key, raw, info, false))
	require.Empty(t, core.state.Flows[key].Info.dnsDomain, "a missing initial name cannot be guessed from future DNS")
	require.Equal(t, 2, record.calls)
}

func TestMixedDNSBindingsDoNotSplitAggregationOrLoseBytes(t *testing.T) {
	previous := dnsRecord
	defer func() { dnsRecord = previous }()
	record := &bindingDNSRecord{domain: "first.example.com"}
	dnsRecord = record
	core := newFlowCore(16)
	key, info := testFlow(10, 100, 40000, 4000)
	raw := flowSnapshot{Stats: ConnectionStatsC{sent_bytes: 100, direction: ConnDirectionOutgoing}}
	require.NoError(t, core.observe(&core.state, key, raw, info, false))
	record.domain = "second.example.com"
	other, otherInfo := testFlow(11, 101, 40001, 4000)
	require.NoError(t, core.observe(&core.state, other, raw, otherInfo, false))
	require.Len(t, core.state.Frames, 1, "DNS must not increase aggregation cardinality")
	for _, frame := range core.state.Frames {
		require.Empty(t, frame.Info.dnsDomain)
		require.Equal(t, uint64(200), frame.Stats.Stats.SentBytes)
		agg := FlowAgg{}
		require.NoError(t, agg.Append(frame.Info, frame.Stats))
		pts := agg.ToPoint(nil, nil)
		require.Len(t, pts, 1)
		require.Empty(t, pts[0].Get("server_domain"))
		require.Equal(t, int64(200), pts[0].Get("bytes_written"))
	}
	// The final aggregation layer must handle mixed candidates the same way.
	agg := FlowAgg{}
	info.dnsDomain, info.dnsBound = "first.example.com", true
	otherInfo.dnsDomain, otherInfo.dnsBound = "second.example.com", true
	stats := ConnFullStats{Stats: ConnectionStats{SentBytes: 100, Direction: ConnDirectionOutgoing}}
	require.NoError(t, agg.Append(info, stats))
	require.NoError(t, agg.Append(otherInfo, stats))
	require.Equal(t, 1, agg.Len())
	for k, v := range agg.data {
		pt, err := kv2point(&k, v, time.Now(), nil, nil)
		require.NoError(t, err)
		require.Empty(t, pt.Get("server_domain"))
		require.Equal(t, int64(200), pt.Get("bytes_written"))
	}
}

type timedBindingDNSRecord struct {
	ready bool
	seen  time.Time
	calls int
}

func (r *timedBindingDNSRecord) LookupAddr(string) string { return "unscoped.invalid" }
func (r *timedBindingDNSRecord) LookupForConnectionAt(ip, client, ns string, at time.Time) string {
	r.calls++
	if !r.ready || r.seen.After(at) {
		return ""
	}
	return "before-connect.example.com"
}

func TestLateDNSConsumptionRetriesAtReportWithoutUsingFutureAnswers(t *testing.T) {
	previous := dnsRecord
	defer func() { dnsRecord = previous }()
	base := time.Now()
	record := &timedBindingDNSRecord{seen: base.Add(-2 * time.Second)}
	dnsRecord = record
	core := newFlowCore(16)
	core.clockMono, core.clockWall = uint64(2*time.Minute), base
	key, info := testFlow(10, core.clockMono-uint64(time.Second), 40000, 4000)
	raw := flowSnapshot{Stats: ConnectionStatsC{sent_bytes: 100, direction: ConnDirectionOutgoing}}
	require.NoError(t, core.observe(&core.state, key, raw, info, false))
	require.Empty(t, core.state.Flows[key].Info.dnsDomain)
	record.ready = true
	raw.Stats.sent_bytes++
	require.NoError(t, core.observe(&core.state, key, raw, info, false))
	require.Equal(t, 1, record.calls, "no extra lookup on every I/O or map scan")
	core.state.Period++
	core.state.Frames = map[frameKey]flowFrame{}
	core.clockMono += uint64(time.Minute)
	core.clockWall = base.Add(time.Minute)
	require.NoError(t, core.observe(&core.state, key, raw, info, false))
	require.Equal(t, "before-connect.example.com", core.state.Flows[key].Info.dnsDomain)
	require.Equal(t, 2, record.calls)
	// A separate old socket must not borrow an answer captured after its birth.
	other, otherInfo := testFlow(11, key.Birth, 40001, 4000)
	record.seen = base
	require.NoError(t, core.observe(&core.state, other, raw, otherInfo, false))
	require.Empty(t, core.state.Flows[other].Info.dnsDomain)
	core.state.Period++
	require.NoError(t, core.observe(&core.state, other, raw, otherInfo, false))
	require.Empty(t, core.state.Flows[other].Info.dnsDomain)
}
