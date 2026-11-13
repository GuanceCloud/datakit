// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package postgresql

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/require"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
)

func rateTestColumns(values map[string]interface{}) map[string]*interface{} {
	columns := make(map[string]*interface{}, len(values))
	for field, value := range values {
		v := value
		columns[field] = &v
	}
	return columns
}

func TestDatabaseRates(t *testing.T) {
	start := time.Unix(1700000000, 0)
	values := map[string]interface{}{"database_size": int64(1000)}
	for _, field := range databaseRateFields {
		values[field] = int64(0)
	}
	columns := rateTestColumns(values)
	previous := addDatabaseRates(columns, nil, start)
	for i, field := range databaseRateFields {
		require.NotContains(t, columns, field+"_rate")
		values[field] = int64(i * 25)
	}

	columns = rateTestColumns(values)
	addDatabaseRates(columns, previous, start.Add(12500*time.Millisecond))
	for i, field := range databaseRateFields {
		require.Equal(t, values[field], *columns[field], "raw counter %s", field)
		require.Equal(t, float64(i*2), *columns[field+"_rate"], field)
	}
	require.NotContains(t, columns, "database_size_rate")
}

func TestDatabaseRateBaselines(t *testing.T) {
	start := time.Unix(1700000000, 0)
	for _, tc := range []struct {
		name    string
		before  interface{}
		after   interface{}
		elapsed time.Duration
		reset   bool
		rebuilt bool
	}{
		{name: "counter decreases", before: int64(100), after: int64(5), elapsed: time.Second},
		{name: "stats reset with higher counter", before: int64(100), after: int64(200), elapsed: time.Second, reset: true},
		{name: "database recreated with higher counter", before: int64(100), after: int64(200), elapsed: time.Second, rebuilt: true},
		{name: "missing previous field", after: int64(200), elapsed: time.Second},
		{name: "null current field", before: int64(100), elapsed: time.Second},
		{name: "invalid counter", before: int64(100), after: int64(-1), elapsed: time.Second},
		{name: "same timestamp", before: int64(100), after: int64(200)},
		{name: "backward timestamp", before: int64(100), after: int64(200), elapsed: -time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			columns := rateTestColumns(map[string]interface{}{
				"datid": uint32(1), "stats_reset": start, "xact_commit": tc.before,
			})
			previous := addDatabaseRates(columns, nil, start)
			values := map[string]interface{}{
				"datid": uint32(1), "stats_reset": start, "xact_commit": tc.after,
			}
			if tc.reset {
				values["stats_reset"] = start.Add(time.Second)
			}
			if tc.rebuilt {
				values["datid"] = uint32(2)
			}
			columns = rateTestColumns(values)
			next := addDatabaseRates(columns, previous, start.Add(tc.elapsed))
			if tc.reset || tc.rebuilt {
				// Match Datadog: reset metadata alone does not suppress a rate
				// when the counter has already grown past the previous value.
				require.Equal(t, float64(100), *columns["xact_commit_rate"])
			} else {
				require.NotContains(t, columns, "xact_commit_rate")
			}

			// Valid counters update the baseline; missing or invalid values
			// preserve the last valid sample and its timestamp.
			values["xact_commit"] = int64(300)
			columns = rateTestColumns(values)
			addDatabaseRates(columns, next, start.Add(tc.elapsed+10*time.Second))
			if after, ok := tc.after.(int64); ok && after >= 0 {
				require.Equal(t, float64(300-after)/10, *columns["xact_commit_rate"])
			} else if before, ok := tc.before.(int64); ok {
				require.Equal(t, float64(300-before)/(tc.elapsed+10*time.Second).Seconds(), *columns["xact_commit_rate"])
			} else {
				require.NotContains(t, columns, "xact_commit_rate")
			}
		})
	}
}

func TestDatabaseRateMissingFields(t *testing.T) {
	for _, tc := range []struct {
		name   string
		values map[string]interface{}
	}{
		{name: "absent", values: map[string]interface{}{}},
		{name: "null", values: map[string]interface{}{"xact_commit": nil}},
		{name: "invalid type", values: map[string]interface{}{"xact_commit": "invalid"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Unix(1700000000, 0)
			previous := addDatabaseRates(rateTestColumns(map[string]interface{}{
				"xact_commit": int64(100), "xact_rollback": int64(10),
			}), nil, start)

			tc.values["xact_rollback"] = int64(20)
			columns := rateTestColumns(tc.values)
			next := addDatabaseRates(columns, previous, start.Add(10*time.Second))
			require.NotContains(t, columns, "xact_commit_rate")
			require.Equal(t, float64(1), *columns["xact_rollback_rate"])
			require.Equal(t, previous["xact_commit"], next["xact_commit"])
			require.Equal(t, databaseRateSample{time: start, value: 10}, previous["xact_rollback"])

			columns = rateTestColumns(map[string]interface{}{
				"xact_commit": int64(140), "xact_rollback": int64(50),
			})
			addDatabaseRates(columns, next, start.Add(20*time.Second))
			// Each field uses the interval since its own last valid sample.
			require.Equal(t, float64(2), *columns["xact_commit_rate"])
			require.Equal(t, float64(3), *columns["xact_rollback_rate"])
		})
	}
}

func TestDatabaseRateLargeCounters(t *testing.T) {
	start := time.Unix(1700000000, 0)
	columns := rateTestColumns(map[string]interface{}{"xact_commit": int64(1 << 54)})
	previous := addDatabaseRates(columns, nil, start)
	columns = rateTestColumns(map[string]interface{}{"xact_commit": int64(1<<54 + 1)})
	addDatabaseRates(columns, previous, start.Add(time.Second))
	require.Equal(t, float64(1), *columns["xact_commit_rate"])
}

type databaseRateTestService struct {
	SQLService
	data     [][]any
	queryErr error
	rowsErr  error
}

func (s *databaseRateTestService) QueryByDatabase(context.Context, string, string) (Rows, error) {
	if s.queryErr != nil {
		return nil, s.queryErr
	}
	return &replicationTestRows{
		columns: []string{"db", "datid", "stats_reset", "xact_commit"}, data: s.data, err: s.rowsErr,
	}, nil
}

func TestCollectDatabaseRates(t *testing.T) {
	s := &databaseRateTestService{data: [][]any{
		{"app", uint32(1), nil, int64(100)},
		{"postgres", uint32(2), nil, int64(900)},
	}}
	ipt := defaultInput()
	ipt.service = s
	ipt.metricQueryCache = map[string]*queryCacheItem{}
	ipt.collectCache = map[point.Category][]*point.Point{}
	ipt.mergedTags = map[string]string{"server": "localhost:5432"}
	ipt.ptsTime = time.Unix(1700000000, 0)
	require.NoError(t, ipt.getDBMetrics())
	require.Len(t, ipt.collectCache[point.Metric], 2)
	for _, pt := range ipt.collectCache[point.Metric] {
		require.Nil(t, pt.Get("xact_commit_rate"))
	}

	// Use a deliberately different point timestamp and sample timestamp:
	// rates must use actual elapsed time, not the aligned timestamp/interval.
	for _, counters := range ipt.databaseRateCache {
		for field, sample := range counters {
			sample.time = time.Now().Add(-12500 * time.Millisecond)
			counters[field] = sample
		}
	}
	baseline := ipt.databaseRateCache
	ipt.collectCache[point.Metric] = nil
	s.data = [][]any{{"app", uint32(1), nil, int64(125)}}

	// A failed query must preserve the baselines and emit no points.
	s.queryErr = errors.New("query failed")
	require.Error(t, ipt.getDBMetrics())
	require.Equal(t, baseline, ipt.databaseRateCache)
	require.Empty(t, ipt.collectCache[point.Metric])

	s.queryErr = nil
	// Iteration errors before the first row or after partial results must
	// neither publish partial points nor replace or mutate either baseline.
	appBaseline := baseline["app"]["xact_commit"]
	postgresBaseline := baseline["postgres"]["xact_commit"]
	s.rowsErr = errors.New("connection lost while reading rows")
	for _, data := range [][][]any{nil, {{"app", uint32(1), nil, int64(125)}}} {
		s.data = data
		require.ErrorIs(t, ipt.getDBMetrics(), s.rowsErr)
		require.Equal(t, baseline, ipt.databaseRateCache)
		require.Equal(t, appBaseline, ipt.databaseRateCache["app"]["xact_commit"])
		require.Equal(t, postgresBaseline, ipt.databaseRateCache["postgres"]["xact_commit"])
		require.Empty(t, ipt.collectCache[point.Metric])
	}
	s.rowsErr = nil
	s.data = [][]any{
		{"app", uint32(1), nil, int64(125)},
		{"postgres", uint32(2), nil, int64(950)},
	}
	require.NoError(t, ipt.getDBMetrics())
	pts := ipt.collectCache[point.Metric]
	require.Len(t, pts, 2)
	for i, db := range []string{"app", "postgres"} {
		elapsed := ipt.databaseRateCache[db]["xact_commit"].time.Sub(baseline[db]["xact_commit"].time).Seconds()
		require.Equal(t, float64((i+1)*25)/elapsed, pts[i].Get("xact_commit_rate"))
		require.Equal(t, db, pts[i].GetTag("db"))
		require.Equal(t, "localhost:5432", pts[i].GetTag("server"))
	}
	require.Equal(t, float64(125), pts[0].Get("xact_commit"))

	// A successful empty snapshot prunes removed databases. Reappearance
	// starts fresh, and independent collector instances never share baselines.
	s.data = nil
	require.NoError(t, ipt.getDBMetrics())
	require.Empty(t, ipt.databaseRateCache)
	ipt.collectCache[point.Metric] = nil
	s.data = [][]any{{"app", uint32(1), nil, int64(200)}}
	require.NoError(t, ipt.getDBMetrics())
	require.Nil(t, ipt.collectCache[point.Metric][0].Get("xact_commit_rate"))

	other := defaultInput()
	other.service = s
	other.metricQueryCache = map[string]*queryCacheItem{}
	other.collectCache = map[point.Category][]*point.Point{}
	require.NoError(t, other.getDBMetrics())
	require.Nil(t, other.collectCache[point.Metric][0].Get("xact_commit_rate"))
}

func TestDatabaseRateMeasurementFields(t *testing.T) {
	for _, info := range []*inputs.MeasurementInfo{inputMeasurement{}.Info(), (&postgresqlMeasurement{}).Info()} {
		for _, field := range databaseRateFields {
			rate, ok := info.Fields[field+"_rate"].(*inputs.FieldInfo)
			require.True(t, ok, "%s: %s", info.Name, field)
			require.Equal(t, inputs.Float, rate.DataType)
			require.Equal(t, inputs.Gauge, rate.Type)
		}
		require.Equal(t, inputs.BytesPerSec, info.Fields["temp_bytes_rate"].(*inputs.FieldInfo).Unit)
	}
}
