// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package postgresql

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/coreos/go-semver/semver"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
)

type replicationTestService struct {
	SQLService
	recovery, promoteAfterStats, statsError bool
	queries                                 []string
}

func (s *replicationTestService) QueryByDatabase(_ context.Context, q, _ string) (Rows, error) {
	s.queries = append(s.queries, q)
	role, status := "master", "disconnected"
	if s.recovery {
		role, status = "standby", "streaming"
	}
	switch q {
	case replicationStatsQuery:
		if s.statsError {
			return nil, fmt.Errorf("stats unavailable")
		}
		if s.promoteAfterStats {
			s.recovery = false
		}
		return &replicationTestRows{
			columns: []string{"wal_app_name", "wal_state", "wal_sync_state", "wal_client_addr", "slot_name", "wal_write_lag", "replay_lsn_delay", "replication_role"},
			data: [][]any{
				{"replica-a", "streaming", "sync", "10.0.0.2", nil, 0.125, float64(12), role},
				{"replica-b", "catchup", "async", "10.0.0.3", "slot_b", float64(0), nil, role},
			},
		}, nil
	case walReceiverQuery:
		return &replicationTestRows{
			columns: []string{"status", "wal_receiver_connected", "wal_receiver_last_msg_receipt_age", "replication_role"},
			data:    [][]any{{status, int32(1), nil, role}},
		}, nil
	default:
		if !strings.Contains(q, "AS replication_delay") {
			return nil, fmt.Errorf("unexpected query: %s", q)
		}
		rows := &replicationTestRows{columns: []string{"replication_delay", "replication_delay_bytes"}}
		if s.recovery {
			rows.data = [][]any{{0.5, float64(64)}}
		}
		return rows, nil
	}
}

type replicationTestRows struct {
	columns []string
	data    [][]any
	index   int
	err     error
}

func (r *replicationTestRows) Close()                     {}
func (r *replicationTestRows) Err() error                 { return r.err }
func (r *replicationTestRows) Columns() ([]string, error) { return r.columns, nil }
func (r *replicationTestRows) Next() bool {
	if r.index >= len(r.data) {
		return false
	}
	r.index++
	return true
}
func (r *replicationTestRows) Scan(dest ...interface{}) error {
	for i, d := range dest {
		switch v := d.(type) {
		case *interface{}:
			*v = r.data[r.index-1][i]
		default:
			return fmt.Errorf("unsupported destination %T", d)
		}
	}
	return nil
}
func newReplicationTestInput(s *replicationTestService, version *semver.Version) *Input {
	ipt := defaultInput()
	ipt.service, ipt.version = s, version
	ipt.metricQueryCache = map[string]*queryCacheItem{}
	ipt.collectCache = map[point.Category][]*point.Point{}
	ipt.ptsTime = time.Now()
	return ipt
}

// Preserve legacy samples while mapping separate downstream connections and
// receiver state, including promotion between the sender and receiver queries.
func TestReplicationMetrics(t *testing.T) {
	s := &replicationTestService{recovery: true}
	ipt := newReplicationTestInput(s, V100)
	require.NoError(t, ipt.getReplicationMetrics())
	pts := ipt.collectCache[point.Metric]
	require.Len(t, pts, 4)
	require.Equal(t, 0.5, pts[0].Get("replication_delay"))
	require.Empty(t, pts[0].GetTag("replication_role"))
	require.Equal(t, "replica-a", pts[1].GetTag("wal_app_name"))
	require.Equal(t, 0.125, pts[1].Get("wal_write_lag"))
	require.Nil(t, pts[1].Get("slot_name"))
	require.Equal(t, "replica-b", pts[2].GetTag("wal_app_name"))
	require.Nil(t, pts[2].Get("replay_lsn_delay"))
	require.Equal(t, "streaming", pts[3].GetTag("status"))
	require.Equal(t, float64(1), pts[3].Get("wal_receiver_connected"))
	require.Nil(t, pts[3].Get("wal_receiver_last_msg_receipt_age"))

	s.promoteAfterStats = true
	ipt.collectCache[point.Metric] = nil
	require.NoError(t, ipt.getReplicationMetrics())
	pts = ipt.collectCache[point.Metric]
	require.Equal(t, "standby", pts[1].GetTag("replication_role"))
	require.Equal(t, "master", pts[3].GetTag("replication_role"))
	require.Equal(t, "disconnected", pts[3].GetTag("status"))
	require.Equal(t, float64(1), pts[3].Get("wal_receiver_connected"))

	s.statsError = true
	ipt.collectCache[point.Metric] = nil
	require.ErrorContains(t, ipt.getReplicationMetrics(), "stats unavailable")
	pts = ipt.collectCache[point.Metric]
	require.Len(t, pts, 1)
	require.Equal(t, "postgresql_wal_receiver", pts[0].Name())
}

// Old versions and excluded groups must not execute unsupported/unwanted SQL.
func TestReplicationSelection(t *testing.T) {
	for _, tc := range []struct {
		name     string
		version  *semver.Version
		aurora   bool
		excluded []string
		queries  int
	}{
		{"9.0", V90, false, nil, 0}, {"9.1", V91, false, nil, 1},
		{"9.2", V92, false, nil, 1}, {"10", V100, false, nil, 3},
		{"aurora", V100, true, nil, 1},
		{"no sender", V100, false, []string{"postgresql_replication_stats"}, 2},
		{"no receiver", V100, false, []string{"postgresql_wal_receiver"}, 2},
		{"legacy only", V100, false, []string{"postgresql_replication_stats", "postgresql_wal_receiver"}, 1},
		{"all excluded", V100, false, []string{"postgresql_replication"}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &replicationTestService{recovery: true}
			ipt := newReplicationTestInput(s, tc.version)
			ipt.isAurora, ipt.MetricExcludeList = tc.aurora, tc.excluded
			ipt.initCfg()
			s.queries = nil
			if collect, ok := ipt.collectFuncs["postgresql_replication"]; ok {
				require.NoError(t, collect())
			}
			require.Len(t, s.queries, tc.queries)
			for _, pt := range ipt.collectCache[point.Metric] {
				require.NotContains(t, tc.excluded, pt.Name())
			}
		})
	}
}

func TestReplicationMetricSchema(t *testing.T) {
	info := (&postgresqlMeasurement{}).Info()
	for _, measurement := range []inputs.Measurement{replicationStatsMeasurement{}, walReceiverMeasurement{}} {
		for name := range measurement.Info().Fields {
			field, ok := info.Fields[name].(*inputs.FieldInfo)
			require.True(t, ok, name)
			require.Contains(t, field.Taggedby, "replication_role", name)
		}
	}
	require.Contains(t, info.Fields["wal_write_lag"].(*inputs.FieldInfo).Taggedby, "wal_app_name")
	require.Contains(t, info.Fields["wal_receiver_connected"].(*inputs.FieldInfo).Taggedby, "status")
	require.NotContains(t, info.Fields["replication_delay"].(*inputs.FieldInfo).Taggedby, "replication_role")
}
