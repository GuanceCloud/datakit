// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package mysql

import (
	"database/sql"
	"database/sql/driver"
	"strconv"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/DataDog/datadog-agent/pkg/obfuscate"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/util"
)

func TestHasSampledSinceCompletion(t *testing.T) {
	tests := []struct {
		name             string
		row              eventRow
		eventTimestampMs int64
		windowMs         int64
		want             bool
	}{
		{
			name: "invalid end_event_id should not skip",
			row: eventRow{
				endEventID: sql.NullInt64{Int64: 0, Valid: false},
			},
			eventTimestampMs: 1_000_000,
			windowMs:         60_000,
			want:             false,
		},
		{
			name: "cannot calculate end time should not skip",
			row: eventRow{
				endEventID: sql.NullInt64{Int64: 1, Valid: true},
				now:        sql.NullInt64{Int64: 1_000, Valid: true},
				// missing uptime/timerEnd makes calculateTimerEndMs return false
			},
			eventTimestampMs: 1_000_000,
			windowMs:         60_000,
			want:             false,
		},
		{
			name: "within window should not skip",
			row: eventRow{
				endEventID: sql.NullInt64{Int64: 1, Valid: true},
				now:        sql.NullInt64{Int64: 1_000, Valid: true},
				uptime:     sql.NullString{String: "100", Valid: true},
				// queryEndMs = (1000 - 100 + 50) * 1000 = 950000
				timerEnd: sql.Null[uint64]{V: 50_000_000_000_000, Valid: true}, // 50s in picoseconds
			},
			eventTimestampMs: 980_000,
			windowMs:         40_000,
			want:             false,
		},
		{
			name: "past window should skip",
			row: eventRow{
				endEventID: sql.NullInt64{Int64: 1, Valid: true},
				now:        sql.NullInt64{Int64: 1_000, Valid: true},
				uptime:     sql.NullString{String: "100", Valid: true},
				// queryEndMs = 950000
				timerEnd: sql.Null[uint64]{V: 50_000_000_000_000, Valid: true},
			},
			eventTimestampMs: 1_020_001,
			windowMs:         70_000,
			want:             true,
		},
		{
			name: "absolute diff applies when event time earlier",
			row: eventRow{
				endEventID: sql.NullInt64{Int64: 1, Valid: true},
				now:        sql.NullInt64{Int64: 1_000, Valid: true},
				uptime:     sql.NullString{String: "100", Valid: true},
				// queryEndMs = 950000
				timerEnd: sql.Null[uint64]{V: 50_000_000_000_000, Valid: true},
			},
			eventTimestampMs: 870_000,
			windowMs:         70_000,
			want:             true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := hasSampledSinceCompletion(tc.row, tc.eventTimestampMs, tc.windowMs)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestComputePlanSignature(t *testing.T) {
	sig1 := ComputeSQLPlanSignature(`{"plan":"a"}`)
	sig2 := ComputeSQLPlanSignature(`{"plan":"a"}`)
	sig3 := ComputeSQLPlanSignature(`{"plan":"b"}`)

	assert.Equal(t, sig1, sig2)
	assert.NotEqual(t, sig1, sig3)
	assert.Len(t, sig1, 16) // %016x
}

func TestGeneratePlanCacheKey(t *testing.T) {
	key1 := generatePlanCacheKey("query-1", "plan-1")
	key2 := generatePlanCacheKey("query-1", "plan-1")
	key3 := generatePlanCacheKey("query-2", "plan-1")

	assert.Equal(t, key1, key2)
	assert.NotEqual(t, key1, key3)
	assert.Len(t, key1, 16)
}

func TestMySQLPlanQuerySignatureMatchesMetricPath(t *testing.T) {
	o := obfuscate.NewObfuscator(obfuscate.Config{})
	digestText := "SELECT * FROM orders WHERE id = 42"
	legacy, err := o.ObfuscateSQLString(digestText)
	require.NoError(t, err)

	normalized, err := util.NewSQLStatementNormalizer(util.SQLDatabaseMySQL).Normalize(digestText)
	require.NoError(t, err)

	require.NotEmpty(t, normalized.Text)
	assert.Equal(t, legacy.Query, normalized.Text)
	assert.Equal(t,
		generateQuerySignature("app", legacy.Query),
		generateQuerySignature("app", normalized.Text),
	)
}

func TestCalculateTimerEndMs(t *testing.T) {
	t.Run("valid row should return calculated ms", func(t *testing.T) {
		row := eventRow{
			now:      sql.NullInt64{Int64: 1_000, Valid: true},
			uptime:   sql.NullString{String: "100", Valid: true},
			timerEnd: sql.Null[uint64]{V: 50_000_000_000_000, Valid: true}, // 50s
		}
		got, ok := calculateTimerEndMs(row)
		assert.True(t, ok)
		assert.Equal(t, int64(950_000), got)
	})

	t.Run("invalid row should return false", func(t *testing.T) {
		row := eventRow{
			now:      sql.NullInt64{Int64: 1_000, Valid: true},
			uptime:   sql.NullString{String: "", Valid: false},
			timerEnd: sql.Null[uint64]{V: 1, Valid: true},
		}
		got, ok := calculateTimerEndMs(row)
		assert.False(t, ok)
		assert.Equal(t, int64(0), got)
	})
}

func TestStatementSampleUnsignedTimers(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close() //nolint:errcheck
	ipt := defaultInput()
	ipt.db = db
	ipt.timeoutDuration = time.Second
	ipt.dbmSampleCache.globalStatusTable = "performance_schema.global_status"
	mock.ExpectExec("SET @uptime").WillReturnResult(sqlmock.NewResult(0, 0))
	columns := []string{
		"current_schema", "sql_text", "digest", "digest_text", "end_event_id", "timer_start",
		"uptime", "now", "timer_end", "timer_wait_ns", "lock_time_ns", "rows_affected", "rows_sent",
		"rows_examined", "select_full_join", "select_full_range_join", "select_range", "select_range_check",
		"select_scan", "sort_merge_passes", "sort_range", "sort_rows", "sort_scan", "no_index_used",
		"no_good_index_used", "processlist_user", "processlist_host", "processlist_db",
	}
	values := make([]driver.Value, len(columns))
	for i := range values {
		values[i] = int64(0)
	}
	const timer = uint64(10038632935564634000)
	values[0], values[1], values[2], values[3] = "app", "SELECT 42", "digest", "SELECT ?"
	values[5], values[8] = []byte(strconv.FormatUint(timer, 10)), []byte(strconv.FormatUint(timer, 10))
	values[6], values[7] = "10038633", int64(1800000000)
	rows := sqlmock.NewRows(columns).AddRow(values...)
	values[5], values[8] = "18446744073709551615", "18446744073709551615"
	rows.AddRow(values...)
	values[5], values[8] = nil, nil
	rows.AddRow(values...)
	mock.ExpectQuery("SELECT .*current_schema").WillReturnRows(rows).RowsWillBeClosed()

	got, err := getNewEventsStatements(ipt, "events_statements_current", 10)
	require.NoError(t, err)
	require.Len(t, got, 3)
	require.Equal(t, timer, got[0].timerStart.V)
	require.Equal(t, timer, got[0].timerEnd.V)
	ts, ok := calculateTimerEndMs(got[0])
	require.True(t, ok)
	require.InDelta(t, int64(1799999999935), ts, 1)
	require.False(t, hasSampledSinceCompletion(got[0], 1800000000000, 60000))
	require.True(t, hasSampledSinceCompletion(got[0], 1800000100000, 60000))
	require.Equal(t, ^uint64(0), got[1].timerEnd.V)
	require.False(t, got[2].timerEnd.Valid)
	_, ok = calculateTimerEndMs(got[2])
	require.False(t, ok)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestIsTruncated(t *testing.T) {
	assert.True(t, isTruncated("SELECT * FROM t ..."))
	assert.False(t, isTruncated("SELECT * FROM t"))
}

func TestCheckLimitRate(t *testing.T) {
	ipt := &Input{
		DbmSample: dbmSample{
			ExplainCacheTTL: datakit.Duration{Duration: time.Minute},
		},
	}

	assert.True(t, checkLimitRate(ipt, "k1"))
	assert.False(t, checkLimitRate(ipt, "k1")) // same key should be rate-limited
	assert.True(t, checkLimitRate(ipt, "k2"))
}

func TestCheckPlanSignatureRate(t *testing.T) {
	ipt := &Input{
		DbmSample: dbmSample{
			PlanCacheTTL: datakit.Duration{Duration: time.Minute},
		},
	}

	assert.False(t, checkPlanSignatureRate(ipt, ""))

	assert.True(t, checkPlanSignatureRate(ipt, "p1"))
	ipt.recordReportedPlanSignature("p1")
	assert.False(t, checkPlanSignatureRate(ipt, "p1"))

	assert.True(t, checkPlanSignatureRate(ipt, "p2"))
}
