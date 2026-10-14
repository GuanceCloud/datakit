// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package oracle

import (
	"errors"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"

	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
)

func TestCollectOracleDataGuard(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	t.Cleanup(func() {
		mock.ExpectClose()
		require.NoError(t, db.Close())
	})
	feeder := dkio.NewMockedFeeder()
	ipt := &Input{
		db:              sqlx.NewDb(db, "sqlmock"),
		feeder:          feeder,
		timeoutDuration: time.Second,
		mergedTags:      map[string]string{"server": "standby:1521"},
	}
	ptsTime := time.Date(2026, 9, 24, 10, 0, 0, 0, time.UTC)
	rows := func() *sqlmock.Rows { return sqlmock.NewRows([]string{"NAME", "VALUE"}) }
	for _, tc := range []struct {
		name string
		rows *sqlmock.Rows
		err  error
		want map[string]interface{}
	}{
		{name: "initial values", rows: rows().AddRow("transport lag", "+00 00:00:00").AddRow("apply lag", "+01 00:00:02.5"),
			want: map[string]interface{}{"transport_lag_seconds": float64(0), "apply_lag_seconds": 86402.5}},
		{name: "updated values", rows: rows().AddRow("transport lag", "+00 00:00:00").AddRow("apply lag", "+00 00:00:01"),
			want: map[string]interface{}{"transport_lag_seconds": float64(0), "apply_lag_seconds": float64(1)}},
		{name: "all metrics", rows: rows().AddRow("transport lag", "+00 00:00:00").AddRow("apply lag", "+00 00:00:05").
			AddRow("apply finish time", "+00 00:00:02.125"),
			want: map[string]interface{}{"transport_lag_seconds": float64(0), "apply_lag_seconds": float64(5), "apply_finish_time_seconds": 2.125}},
		{name: "zero apply finish time", rows: rows().AddRow("apply finish time", "+00 00:00:00.000"),
			want: map[string]interface{}{"apply_finish_time_seconds": float64(0)}},
		{name: "null apply finish time", rows: rows().AddRow("apply finish time", nil).AddRow("apply lag", "+00 00:00:05"),
			want: map[string]interface{}{"apply_lag_seconds": float64(5)}},
		{name: "invalid apply finish time", rows: rows().AddRow("apply finish time", "UNKNOWN").AddRow("apply lag", "+00 00:00:05"),
			want: map[string]interface{}{"apply_lag_seconds": float64(5)}},
		{name: "primary or no data", rows: rows()},
		{name: "null values", rows: rows().AddRow("transport lag", nil).AddRow("apply lag", nil)},
		{name: "invalid value does not drop valid sibling", rows: rows().AddRow("transport lag", "invalid").AddRow("apply lag", "+00 00:00:05"),
			want: map[string]interface{}{"apply_lag_seconds": float64(5)}},
		{name: "all invalid", rows: rows().AddRow("transport lag", "").AddRow("apply lag", "UNKNOWN")},
		{name: "fractional second", rows: rows().AddRow("apply lag", "+00 00:00:00.000000001"), want: map[string]interface{}{"apply_lag_seconds": 1e-9}},
		{name: "partial values", rows: rows().AddRow("transport lag", nil).AddRow("apply lag", "+00 00:00:05"),
			want: map[string]interface{}{"apply_lag_seconds": float64(5)}},
		{name: "query failure", err: errors.New("ORA-00942")},
		{name: "values after absence", rows: rows().AddRow("transport lag", "+00 00:00:00"),
			want: map[string]interface{}{"transport_lag_seconds": float64(0)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			expect := mock.ExpectQuery(sqlDataGuardStats)
			if tc.err != nil {
				expect.WillReturnError(tc.err)
			} else {
				expect.WillReturnRows(tc.rows).RowsWillBeClosed()
			}
			ipt.collectOracleDataGuard(ptsTime)
			if tc.want == nil {
				pts, err := feeder.AnyPoints(time.Millisecond)
				require.ErrorIs(t, err, dkio.ErrTimeout)
				require.Empty(t, pts)
			} else {
				pts, err := feeder.AnyPoints(time.Second)
				require.NoError(t, err)
				require.Len(t, pts, 1)
				require.Equal(t, metricNameDataGuard, pts[0].Name())
				require.Equal(t, ptsTime.UnixNano(), pts[0].Time().UnixNano())
				require.Equal(t, "standby:1521", pts[0].GetTag("server"))
				require.Equal(t, len(tc.want), pts[0].KVs().FieldCount())
				for field, value := range tc.want {
					require.Equal(t, value, pts[0].Get(field), field)
				}
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
		ptsTime = ptsTime.Add(10 * time.Second)
	}

	t.Run("excluded metric", func(t *testing.T) {
		ipt.MetricExcludeList = []string{metricNameDataGuard}
		ipt.collectOracleDataGuard(ptsTime)
		pts, err := feeder.AnyPoints(time.Millisecond)
		require.ErrorIs(t, err, dkio.ErrTimeout)
		require.Empty(t, pts)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestDataGuardConfig(t *testing.T) {
	ipt := defaultInput()
	require.False(t, ipt.DataGuard.Enable)
	require.Equal(t, 10*time.Second, ipt.DataGuard.Interval.Duration)
	_, err := toml.Decode("[dataguard]\nenabled = true\ninterval = '30s'", ipt)
	require.NoError(t, err)
	require.True(t, ipt.DataGuard.Enable)
	require.Equal(t, 30*time.Second, ipt.DataGuard.Interval.Duration)
}

func TestDataGuardMeasurementScope(t *testing.T) {
	fields := (&oracleMeasurement{}).getDataGuardFields()
	require.Len(t, fields, 3)
	for _, name := range []string{"transport_lag_seconds", "apply_lag_seconds", "apply_finish_time_seconds"} {
		require.Contains(t, fields, name)
	}
}

func TestParseDataGuardInterval(t *testing.T) {
	for _, tc := range []struct {
		value   string
		want    float64
		invalid bool
	}{
		{value: "+00 00:00:00"},
		{value: "+02 03:04:05.125", want: 183845.125},
		{value: "+2   03:04:05.125", want: 183845.125},
		{value: "2\t03:04:05.125", want: 183845.125},
		{value: " 00 00:00:00.000000001 ", want: 1e-9},
		{value: "+999999999 23:59:59", want: 86399999999999},
		{value: "", invalid: true},
		{value: "UNKNOWN", invalid: true},
		{value: "-00 00:00:01", invalid: true},
		{value: "+1000000000 00:00:00", invalid: true},
		{value: "+00 00:00:00.1234567890", invalid: true},
		{value: "+00 24:00:00", invalid: true},
		{value: "+00 00:60:00", invalid: true},
		{value: "+00 00:00:60", invalid: true},
		{value: "+00 00:00:NaN", invalid: true},
		{value: "+00 00:00:01suffix", invalid: true},
	} {
		t.Run(tc.value, func(t *testing.T) {
			got, err := parseDataGuardInterval(tc.value)
			if tc.invalid {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}
