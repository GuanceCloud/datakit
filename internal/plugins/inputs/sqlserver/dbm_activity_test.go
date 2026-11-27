// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package sqlserver

import (
	"context"
	"database/sql"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/util"
)

func TestDbmActivityPercentComplete(t *testing.T) {
	normalizer := util.NewSQLStatementNormalizer(util.SQLDatabaseSQLServer)
	for _, tc := range []struct {
		name    string
		value   interface{}
		want    float64
		missing bool
	}{
		{name: "fractional progress", value: float64(42.5), want: 42.5},
		{name: "zero", value: float64(0)},
		{name: "integer", value: int64(42), want: 42},
		{name: "null"},
		{name: "missing", missing: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			columns := map[string]*interface{}{
				"statement_text": strPtr("BACKUP DATABASE testdb TO DISK = 'test.bak'"),
			}
			if !tc.missing {
				columns["percent_complete"] = &tc.value
			}
			row, err := buildDbmActivityRow(columns, normalizer)
			require.NoError(t, err)
			require.NotNil(t, row)
			points := defaultInput().buildActivityPoints([]*dbmActivityRow{row}, time.Now())
			require.Len(t, points, 1)
			require.Equal(t, tc.want, points[0].Get("percent_complete"))
		})
	}
}

func TestCollectDbmActivityBlocking(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close() //nolint:errcheck
	ipt := defaultInput()
	ipt.db = db
	ipt.MajorVersion = 2019
	ipt.Dbm.Activity.Enabled = true
	feeder := dkio.NewMockedFeeder()
	ipt.feeder = feeder
	ipt.dbmColumnsCache["sys.dm_exec_requests"] = expectedDbmActivityColumns

	query, err := ipt.buildActivityQueryWithColumns(context.Background(), ipt.Dbm.Activity.DmExecSessionsRowLimit)
	require.NoError(t, err)
	// Two requests in session 20 count as one waiter. Rows without SQL remain excluded.
	active := sqlmock.NewRows([]string{"id", "statement_text", "blocking_session_id", "request_status"}).
		AddRow(20, "SELECT 1", 10, "suspended").
		AddRow(20, "SELECT 2", 10, "suspended").
		AddRow(30, "SELECT 3", 20, "suspended").
		AddRow(40, nil, 10, "suspended").
		AddRow(50, "SELECT 5", 0, "running").
		AddRow(60, "SELECT 6", -2, "suspended").
		AddRow(70, "SELECT 7", -3, "suspended").
		AddRow(80, "SELECT 8", -4, "suspended").
		AddRow(90, "SELECT 9", -5, "suspended")
	mock.ExpectQuery(regexp.QuoteMeta(dbmConnectionQuery)).WillReturnRows(sqlmock.NewRows([]string{"connections"}))
	mock.ExpectQuery(regexp.QuoteMeta(query)).WillReturnRows(active)
	idle := sqlmock.NewRows([]string{
		"now", "user_name", "last_request_start_time", "id", "database_name", "session_status",
		"statement_text", "schema_name", "procedure_name", "sqlserver_host", "client_port", "client_address",
		"host_name", "program_name", "is_user_process", "client_interface_name",
	}).AddRow("2026-10-27T10:00:00Z", "user", time.Date(2026, 10, 27, 9, 0, 0, 0, time.UTC),
		10, "testdb", "sleeping", "UPDATE users SET name = 'test'", nil, nil, "server", nil, nil, nil, nil, true, nil)
	mock.ExpectQuery(regexp.QuoteMeta(ipt.buildIdleBlockingSessionsQuery([]int64{10}))).WillReturnRows(idle)

	pts, err := ipt.collectDbmActivity(time.Second, time.Now())
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
	require.Len(t, pts, 9)
	sessionPoints, err := feeder.AnyPoints(time.Second)
	require.NoError(t, err)
	want := map[string]int64{}
	for _, pt := range pts {
		want[pt.GetTag("database_name")]++
	}
	got := map[string]int64{}
	for _, pt := range sessionPoints {
		require.Equal(t, metricNameSQLServerDbmSession, pt.Name())
		count, ok := pt.Get("session_group_count").(int64)
		require.True(t, ok)
		got[pt.GetTag("database_name")] += count
	}
	require.Equal(t, want, got)
	for _, pt := range pts {
		fields := pt.Fields()
		sid := fields.Get("session_id").Raw().(int64)
		var count int64
		switch sid {
		case 10:
			count = 1
		case 20:
			count = 1
		}
		assert.Equal(t, count, fields.Get("blockers_count").Raw(), "session %d", sid)
		assert.Equal(t, count > 0, fields.Get("is_blocking").Raw(), "session %d", sid)
		assert.Equal(t, sid == 20 || sid == 30, fields.Get("is_waiting").Raw(), "session %d", sid)
		assert.NotEqual(t, int64(40), sid)
		if sid == 10 {
			require.NotNil(t, fields.Get("exec_id"))
			assert.NotEmpty(t, fields.Get("exec_id").GetS())
		}
	}
}

func TestCollectConnectionsWithoutActivity(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close() //nolint:errcheck
	ipt := defaultInput()
	ipt.db = db
	ipt.MajorVersion = 2019
	ipt.Dbm.Activity.Enabled = true
	feeder := dkio.NewMockedFeeder()
	ipt.feeder = feeder
	ipt.dbmColumnsCache["sys.dm_exec_requests"] = expectedDbmActivityColumns
	query, err := ipt.buildActivityQueryWithColumns(context.Background(), ipt.Dbm.Activity.DmExecSessionsRowLimit)
	require.NoError(t, err)
	mock.ExpectQuery(regexp.QuoteMeta(dbmConnectionQuery)).WillReturnRows(
		sqlmock.NewRows([]string{"database_name", "user_name", "status", "connections"}).
			AddRow("master", "app", "sleeping", 10).
			AddRow("orders", "app", "sleeping", 3))
	mock.ExpectQuery(regexp.QuoteMeta(query)).WillReturnRows(sqlmock.NewRows([]string{"id"}))

	activity, err := ipt.collectDbmActivity(time.Second, time.Now())
	require.NoError(t, err)
	require.Empty(t, activity)
	require.NoError(t, mock.ExpectationsWereMet())
	pts, err := feeder.AnyPoints(time.Second)
	require.NoError(t, err)
	require.Len(t, pts, 2)
	assert.Equal(t, metricNameSQLServerDbmConnection, pts[0].Name())
	assert.Equal(t, "master", pts[0].GetTag("database_name"))
	assert.Equal(t, int64(10), pts[0].Get("connection_count"))
}

func TestDbmActivityExecutionID(t *testing.T) {
	normalizer := util.NewSQLStatementNormalizer(util.SQLDatabaseSQLServer)
	newColumns := func() map[string]*interface{} {
		return map[string]*interface{}{
			"id":             intPtr(int64(10)),
			"query_start":    strPtr("2026-10-27T10:00:00.123+08:00"),
			"database_name":  strPtr("testdb"),
			"statement_text": strPtr("SELECT 1"),
		}
	}
	base, err := buildDbmActivityRow(newColumns(), normalizer)
	require.NoError(t, err)
	require.NotEmpty(t, base.execID)

	tests := []struct {
		name    string
		column  string
		value   *interface{}
		same    bool
		missing bool
	}{
		{name: "later sample", column: "now", value: strPtr("2026-10-27T11:00:00+08:00"), same: true},
		{name: "equivalent timezone", column: "query_start", value: strPtr("2026-10-27T02:00:00.123Z"), same: true},
		{name: "full fractional precision", column: "query_start", value: strPtr("2026-10-27T10:00:00.1230000+08:00"), same: true},
		{name: "new session", column: "id", value: intPtr(int64(11))},
		{name: "next request", column: "query_start", value: strPtr("2026-10-27T10:00:00.127+08:00")},
		{name: "another database", column: "database_name", value: strPtr("otherdb")},
		{name: "another SQL", column: "statement_text", value: strPtr("SELECT name FROM users")},
		{name: "another procedure", column: "procedure_name", value: strPtr("otherproc")},
		{name: "same normalized SQL", column: "statement_text", value: strPtr("SELECT 2"), same: true},
		{name: "missing start time", column: "query_start", missing: true},
		{name: "invalid start time", column: "query_start", value: strPtr("invalid"), missing: true},
		{name: "missing session", column: "id", missing: true},
	}
	ipt := &Input{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			columns := newColumns()
			if tt.value == nil {
				delete(columns, tt.column)
			} else {
				columns[tt.column] = tt.value
			}
			row, err := buildDbmActivityRow(columns, normalizer)
			require.NoError(t, err)
			pts := ipt.buildActivityPoints([]*dbmActivityRow{row}, time.Unix(0, 0))
			require.Len(t, pts, 1)
			id := pts[0].Fields().Get("exec_id")
			if tt.missing {
				assert.Nil(t, id)
				return
			}
			require.NotNil(t, id)
			if tt.same {
				assert.Equal(t, base.execID, id.GetS())
			} else {
				assert.NotEqual(t, base.execID, id.GetS())
			}
		})
	}
}

func TestIdleDbmActivityExecutionID(t *testing.T) {
	normalizer := util.NewSQLStatementNormalizer(util.SQLDatabaseSQLServer)
	base := rawIdleBlockingSessionRow{
		ID:                   sql.NullInt64{Int64: 10, Valid: true},
		Now:                  sql.NullString{String: "2026-10-27T10:01:00+08:00", Valid: true},
		LastRequestStartTime: sql.NullTime{Time: time.Date(2026, 10, 27, 10, 0, 0, 123000000, time.UTC), Valid: true},
		DatabaseName:         sql.NullString{String: "testdb", Valid: true},
		StatementText:        sql.NullString{String: "SELECT 1", Valid: true},
	}
	active, err := buildDbmActivityRow(map[string]*interface{}{
		"id": intPtr(int64(10)), "database_name": strPtr("testdb"),
		"query_start": strPtr("2026-10-27T10:00:00.123+08:00"), "statement_text": strPtr("SELECT 1"),
	}, normalizer)
	require.NoError(t, err)
	require.NotEmpty(t, active.execID)
	tests := []struct {
		name    string
		change  func(*rawIdleBlockingSessionRow)
		same    bool
		missing bool
	}{
		{name: "same SQL becomes idle", change: func(r *rawIdleBlockingSessionRow) {}, same: true},
		{name: "later sample", change: func(r *rawIdleBlockingSessionRow) { r.Now.String = "2026-10-27T11:00:00+08:00" }, same: true},
		{name: "next request", change: func(r *rawIdleBlockingSessionRow) {
			r.LastRequestStartTime.Time = r.LastRequestStartTime.Time.Add(time.Second)
		}},
		{name: "another session", change: func(r *rawIdleBlockingSessionRow) { r.ID.Int64++ }},
		{name: "another SQL", change: func(r *rawIdleBlockingSessionRow) { r.StatementText.String = "SELECT name FROM users" }},
		{name: "missing start", change: func(r *rawIdleBlockingSessionRow) { r.LastRequestStartTime = sql.NullTime{} }, missing: true},
		{name: "zero start", change: func(r *rawIdleBlockingSessionRow) { r.LastRequestStartTime.Time = time.Time{} }, missing: true},
		{name: "invalid now", change: func(r *rawIdleBlockingSessionRow) { r.Now.String = "invalid" }, missing: true},
		{name: "zero session", change: func(r *rawIdleBlockingSessionRow) { r.ID.Int64 = 0 }, missing: true},
	}
	ipt := &Input{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raw := base
			tt.change(&raw)
			row, err := buildIdleBlockingActivityRow(&raw, normalizer)
			require.NoError(t, err)
			pts := ipt.buildActivityPoints([]*dbmActivityRow{row}, time.Unix(0, 0))
			require.Len(t, pts, 1)
			id := pts[0].Fields().Get("exec_id")
			if tt.missing {
				assert.Nil(t, id)
				return
			}
			require.NotNil(t, id)
			if tt.same {
				assert.Equal(t, active.execID, id.GetS())
			} else {
				assert.NotEqual(t, active.execID, id.GetS())
			}
		})
	}
}

func TestDbmActivityDuration(t *testing.T) {
	tests := []struct {
		name    string
		idle    bool
		now     string
		start   string
		want    int64
		present bool
	}{
		{name: "active", now: "2026-10-27T10:00:06+08:00", start: "2026-10-27T10:00:00+08:00", want: 6000000, present: true},
		{name: "different offsets", now: "2026-10-27T02:00:06Z", start: "2026-10-27T10:00:00+08:00", want: 6000000, present: true},
		{name: "fractional seconds", now: "2026-10-27T10:00:00.1234567Z", start: "2026-10-27T10:00:00Z", want: 123456, present: true},
		{name: "zero elapsed", now: "2026-10-27T10:00:00Z", start: "2026-10-27T10:00:00Z", present: true},
		{name: "missing now", start: "2026-10-27T10:00:00Z"},
		{name: "invalid now", now: "invalid", start: "2026-10-27T10:00:00Z"},
		{name: "missing start", now: "2026-10-27T10:00:06Z"},
		{name: "invalid start", now: "2026-10-27T10:00:06Z", start: "invalid"},
		{name: "reversed times", now: "2026-10-27T10:00:00Z", start: "2026-10-27T10:00:06Z"},
		{name: "idle includes idle time", idle: true, now: "2026-10-27T10:20:00+08:00", start: "2026-10-27T10:00:00", want: 1200000000, present: true},
		{name: "idle negative offset", idle: true, now: "2026-10-27T10:00:06-05:00", start: "2026-10-27T10:00:00", want: 6000000, present: true},
		{name: "idle missing now", idle: true, start: "2026-10-27T10:00:00"},
		{name: "idle invalid now", idle: true, now: "invalid", start: "2026-10-27T10:00:00"},
		{name: "idle missing start", idle: true, now: "2026-10-27T10:00:06Z"},
		{name: "idle reversed times", idle: true, now: "2026-10-27T10:00:00+08:00", start: "2026-10-27T10:00:06"},
	}
	ipt := &Input{}
	normalizer := util.NewSQLStatementNormalizer(util.SQLDatabaseSQLServer)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var row *dbmActivityRow
			var err error
			var wantElapsed int64
			if tt.idle {
				var last sql.NullTime
				if tt.start != "" {
					last.Time, err = time.Parse("2006-01-02T15:04:05", tt.start)
					require.NoError(t, err)
					last.Valid = true
				}
				row, err = buildIdleBlockingActivityRow(&rawIdleBlockingSessionRow{
					ID:                   sql.NullInt64{Int64: 10, Valid: true},
					Now:                  sql.NullString{String: tt.now, Valid: tt.now != ""},
					StatementText:        sql.NullString{String: "SELECT 1", Valid: true},
					LastRequestStartTime: last,
				}, normalizer)
			} else {
				wantElapsed = 200
				row, err = buildDbmActivityRow(map[string]*interface{}{
					"id": intPtr(int64(10)), "statement_text": strPtr("SELECT 1"),
					"now": strPtr(tt.now), "query_start": strPtr(tt.start),
					"last_request_start_time": timePtr(time.Date(2026, 10, 27, 9, 0, 0, 0, time.UTC)),
					"total_elapsed_time":      intPtr(wantElapsed),
				}, normalizer)
			}
			require.NoError(t, err)
			// Duration uses database sampling time, not the point timestamp.
			pts := ipt.buildActivityPoints([]*dbmActivityRow{row}, time.Unix(0, 0))
			require.Len(t, pts, 1)
			fields := pts[0].Fields()
			assert.Equal(t, wantElapsed, fields.Get("total_elapsed_time").Raw())
			duration := fields.Get("duration")
			if tt.present {
				require.NotNil(t, duration)
				assert.Equal(t, tt.want, duration.Raw())
			} else {
				assert.Nil(t, duration)
			}
		})
	}
}

func TestDbmActivityObfuscationFailure(t *testing.T) {
	const invalidSQL = "SELECT 'unterminated-sensitive-value"
	normalizer := util.NewSQLStatementNormalizer(util.SQLDatabaseSQLServer)
	_, err := normalizer.Normalize(invalidSQL)
	require.Error(t, err, "fixture must trigger a real obfuscation failure")

	t.Run("active request", func(t *testing.T) {
		row, err := buildDbmActivityRow(map[string]*interface{}{
			"id": intPtr(int64(20)), "blocking_session_id": intPtr(int64(10)),
			"statement_text": strPtr(invalidSQL),
			"now":            strPtr("2026-10-27T10:00:06Z"), "query_start": strPtr("2026-10-27T10:00:00Z"),
		}, normalizer)
		require.NoError(t, err)
		require.NotNil(t, row)
		ipt := &Input{}
		pts := ipt.buildActivityPoints([]*dbmActivityRow{row}, time.Unix(0, 0))
		require.Len(t, pts, 1)
		fields := pts[0].Fields()
		assert.Equal(t, "ERROR: failed to obfuscate", fields.Get("message").GetS())
		assert.Equal(t, true, fields.Get("is_waiting").Raw())
		assert.Equal(t, int64(10), fields.Get("blocking_session_id").Raw())
		assert.Equal(t, int64(6000000), fields.Get("duration").Raw())
		assert.Empty(t, pts[0].Tags().GetTag("normalized_query_hash"))
	})

	t.Run("idle blocker", func(t *testing.T) {
		row, err := buildIdleBlockingActivityRow(&rawIdleBlockingSessionRow{
			ID:                   sql.NullInt64{Int64: 10, Valid: true},
			StatementText:        sql.NullString{String: invalidSQL, Valid: true},
			Now:                  sql.NullString{String: "2026-10-27T10:00:06Z", Valid: true},
			LastRequestStartTime: sql.NullTime{Time: time.Date(2026, 10, 27, 10, 0, 0, 0, time.UTC), Valid: true},
		}, normalizer)
		require.NoError(t, err)
		require.NotNil(t, row)
		row.blockersCount = 1
		ipt := &Input{}
		pts := ipt.buildActivityPoints([]*dbmActivityRow{row}, time.Unix(0, 0))
		require.Len(t, pts, 1)
		fields := pts[0].Fields()
		assert.Equal(t, "ERROR: failed to obfuscate", fields.Get("message").GetS())
		assert.Equal(t, true, fields.Get("is_blocking").Raw())
		assert.Equal(t, int64(1), fields.Get("blockers_count").Raw())
		assert.Equal(t, int64(6000000), fields.Get("duration").Raw())
		assert.Empty(t, pts[0].Tags().GetTag("normalized_query_hash"))
	})

	t.Run("procedure failure preserves current statement", func(t *testing.T) {
		row, err := buildDbmActivityRow(map[string]*interface{}{
			"statement_text": strPtr("SELECT 1"),
			"procedure_name": strPtr("testproc"), "text": strPtr(invalidSQL),
		}, normalizer)
		require.NoError(t, err)
		require.NotNil(t, row)
		expected, err := normalizer.Normalize("SELECT 1")
		require.NoError(t, err)
		assert.Equal(t, expected.Text, row.obfuscatedText)
		assert.Equal(t, expected.Hash, row.normalizedQueryHash)
		assert.Empty(t, row.procedureText)
	})
}
