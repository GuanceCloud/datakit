// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package oracle

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/GuanceCloud/cliutils/point"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/util"
)

func TestSampleSessionObfuscationFailure(t *testing.T) {
	const invalidSQL = "SELECT 'unterminated-sensitive-value"
	normalizer := util.NewSQLStatementNormalizer(util.SQLDatabaseOracle)
	_, err := normalizer.Normalize(invalidSQL)
	require.Error(t, err, "fixture must trigger a real obfuscation failure")
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() {
		mock.ExpectClose()
		require.NoError(t, db.Close())
	})
	ipt := defaultInput()
	ipt.db = sqlx.NewDb(db, "sqlmock")
	ipt.dbVersion = "19.0"
	ipt.Dbm.Activity.IncludeAllSessions = true
	ipt.Dbm.Activity.DBRowsLimit = 1000
	const now = "2026-10-27T10:00:06Z"
	const start = "2026-10-27T10:00:00Z"
	rows := sqlmock.NewRows([]string{
		"NOW", "SID", "SERIAL#", "STATUS", "SQL_ID", "SQL_EXEC_START", "SQL_FULLTEXT",
		"PREV_SQL_ID", "PREV_SQL_EXEC_START", "PREV_SQL_FULLTEXT", "BLOCKING_SESSION",
	}).AddRow(now, 10, 1, "INACTIVE", nil, nil, nil, "previous-sql", start, invalidSQL, nil).
		AddRow(now, 20, 2, "ACTIVE", "current-sql", start, invalidSQL, nil, nil, nil, 10).
		AddRow(now, 30, 3, "ACTIVE", "valid-sql", start, "SELECT 1 FROM dual", nil, nil, nil, nil)
	mock.ExpectQuery("SELECT").WithArgs(4000, 4000, 1000).WillReturnRows(rows)
	samples, err := ipt.sampleSession(context.Background())
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
	require.Len(t, samples, 3)
	assert.True(t, samples[0].PreviousSQL)
	pts := ipt.buildDbmActivityPoints(samples, time.Unix(0, 0))
	require.Len(t, pts, 3)
	for i, pt := range pts {
		fields := pt.Fields()
		if i < 2 {
			assert.Equal(t, "ERROR: failed to obfuscate", fields.Get("message").GetS())
			assert.Empty(t, pt.Tags().GetTag("normalized_query_hash"))
		} else {
			expected, err := normalizer.Normalize("SELECT 1 FROM dual")
			require.NoError(t, err)
			assert.Equal(t, expected.Text, fields.Get("message").GetS())
			assert.Equal(t, expected.Hash, pt.Tags().GetTag("normalized_query_hash"))
		}
		assert.Equal(t, i == 0, fields.Get("is_blocking").Raw())
		assert.Equal(t, i == 1, fields.Get("is_waiting").Raw())
		assert.Equal(t, int64(6000000), fields.Get("duration").Raw())
		require.NotNil(t, fields.Get("exec_id"))
	}
	assert.Equal(t, int64(1), pts[0].Fields().Get("blockers_count").Raw())
}

func TestBuildDbmActivityPoints(t *testing.T) {
	ipt := &Input{
		Object: oracleObject{
			name: "testhost:1521",
		},
		cdbName: "TESTCDB",
	}

	tests := []struct {
		name     string
		rows     []*OracleActivityRow
		wantLen  int
		validate func(t *testing.T, pts []*point.Point)
	}{
		{
			name:    "empty rows",
			rows:    []*OracleActivityRow{},
			wantLen: 0,
		},
		{
			name: "single row with all fields",
			rows: []*OracleActivityRow{
				{
					SessionID:             123,
					SessionSerial:         456,
					User:                  "testuser",
					PdbName:               "TESTPDB",
					Status:                "ACTIVE",
					Type:                  "USER",
					WaitEventClass:        "CPU",
					WaitEvent:             "CPU",
					WaitTimeMicro:         1000,
					BlockingSession:       100,
					FinalBlockingSession:  100,
					BlockingInstance:      1,
					FinalBlockingInstance: 1,
					Statement:             "SELECT * FROM users",
					QuerySignature:        "abc123def456",
					NormalizedQueryHash:   "normalized-hash",
					OracleSQLRow: OracleSQLRow{
						SQLID:                  "abc123",
						SQLPlanHashValue:       987654321,
						ForceMatchingSignature: 1234567890,
						SQLExecStart:           "2024-01-01T00:01:00Z",
					},
					Port:             "1521",
					Process:          "12345",
					ClientInfo:       "test_client",
					ClientIdentifier: "test_identifier",
					LogonTime:        "2024-01-01T00:00:00Z",
					CommandName:      "SELECT",
				},
			},
			wantLen: 1,
			validate: func(t *testing.T, pts []*point.Point) {
				t.Helper()
				assert.Len(t, pts, 1)
				pt := pts[0]
				tags := pt.Tags()
				fields := pt.Fields()

				assert.Equal(t, "TESTCDB", tags.GetTag("cdb_name"))
				assert.Equal(t, "TESTPDB", tags.GetTag("pdb_name"))
				assert.Equal(t, "abc123def456", tags.GetTag("query_signature"))
				assert.Equal(t, "normalized-hash", tags.GetTag("normalized_query_hash"))
				assert.Equal(t, "abc123", tags.GetTag("sql_id"))
				assert.Equal(t, "987654321", tags.GetTag("plan_hash_value"))
				assert.Equal(t, "1234567890", tags.GetTag("force_matching_signature"))
				assert.Equal(t, "ACTIVE", tags.GetTag("session_status"))
				assert.Equal(t, "USER", tags.GetTag("session_type"))
				assert.Equal(t, "CPU", tags.GetTag("wait_class"))

				if message := fields.Get("message"); message != nil {
					assert.Equal(t, "SELECT * FROM users", message.GetS())
				}
				if sessionID := fields.Get("session_id"); sessionID != nil {
					assert.Equal(t, int64(123), sessionID.Raw())
				}
				if waitTime := fields.Get("wait_time"); waitTime != nil {
					assert.Equal(t, int64(1000), waitTime.Raw())
				}
				if blockingSession := fields.Get("blocking_session_id"); blockingSession != nil {
					assert.Equal(t, int64(100), blockingSession.Raw())
				}
			},
		},
		{
			name: "row with zero blocking_session_id",
			rows: []*OracleActivityRow{
				{
					SessionID:     123,
					SessionSerial: 456,
					User:          "testuser",
					PdbName:       "TESTPDB",
					Status:        "ACTIVE",
					Statement:     "SELECT 1",
					OracleSQLRow: OracleSQLRow{
						SQLID: "test-sql-id",
					},
					BlockingSession:       0,
					FinalBlockingSession:  0,
					BlockingInstance:      0,
					FinalBlockingInstance: 0,
				},
			},
			wantLen: 1,
			validate: func(t *testing.T, pts []*point.Point) {
				t.Helper()
				assert.Len(t, pts, 1)
				pt := pts[0]
				fields := pt.Fields()
				if blockingSession := fields.Get("blocking_session_id"); blockingSession != nil {
					assert.Equal(t, int64(0), blockingSession.Raw())
				}
			},
		},
		{
			name: "row with empty statement",
			rows: []*OracleActivityRow{
				{
					SessionID:     123,
					SessionSerial: 456,
					User:          "testuser",
					PdbName:       "TESTPDB",
					Status:        "INACTIVE",
					Statement:     "",
				},
			},
			// Rows without SQLID or statement should be filtered out and not produce points.
			wantLen: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ptsTime := time.Now()
			pts := ipt.buildDbmActivityPoints(tt.rows, ptsTime)
			assert.Len(t, pts, tt.wantLen)
			if tt.validate != nil {
				tt.validate(t, pts)
			}
		})
	}
}

func TestBuildDbmActivityPoints_OptionalFields(t *testing.T) {
	ipt := &Input{
		Object: oracleObject{
			name: "testhost:1521",
		},
		cdbName: "TESTCDB",
	}

	rows := []*OracleActivityRow{
		{
			SessionID:     123,
			SessionSerial: 456,
			User:          "testuser",
			PdbName:       "TESTPDB",
			Status:        "ACTIVE",
			Statement:     "SELECT 1",
			// Optional fields not set in OracleSQLRow
			OracleSQLRow: OracleSQLRow{
				SQLID:                  "abc123",
				SQLPlanHashValue:       0,
				ForceMatchingSignature: 0,
			},
		},
	}

	pts := ipt.buildDbmActivityPoints(rows, time.Now())
	assert.Len(t, pts, 1)
	pt := pts[0]
	tags := pt.Tags()

	// Optional tags should not be set when empty (plan_hash_value),
	// but sql_id should be set when present.
	assert.Equal(t, "abc123", tags.GetTag("sql_id"))
	assert.Empty(t, tags.GetTag("plan_hash_value"))
	// force_matching_signature is always set, even when 0 (it will be "0")
	assert.Equal(t, "0", tags.GetTag("force_matching_signature"))
}

func TestBuildDbmActivityPointsBlocking(t *testing.T) {
	newRow := func(sid, blocker, finalBlocker uint64) *OracleActivityRow {
		return &OracleActivityRow{
			SessionID: sid, BlockingSession: blocker, FinalBlockingSession: finalBlocker,
			Statement: "SELECT 1 FROM dual", OracleSQLRow: OracleSQLRow{SQLID: "sql-id"},
		}
	}
	root := newRow(1, 0, 0)
	root.Status = "INACTIVE"
	root.PreviousSQL = true
	rows := []*OracleActivityRow{
		root, newRow(2, 1, 1), newRow(3, 2, 1), newRow(3, 2, 1), newRow(5, 0, 0),
		// A final blocker alone marks a waiter but does not establish a direct blocking edge.
		newRow(6, 0, 1), newRow(7, 6, 1),
		// Missing SQL text must not hide this observed waiter from its blocker's count.
		{SessionID: 4, BlockingSession: 1},
	}
	ipt := &Input{}
	pts := ipt.buildDbmActivityPoints(rows, time.Unix(0, 0))
	require.Len(t, pts, 7)
	wants := map[int64]struct {
		blocking bool
		waiting  bool
		count    int64
	}{
		1: {blocking: true, waiting: false, count: 2},
		2: {blocking: true, waiting: true, count: 1},
		3: {blocking: false, waiting: true, count: 0},
		5: {blocking: false, waiting: false, count: 0},
		6: {blocking: true, waiting: true, count: 1},
		7: {blocking: false, waiting: true, count: 0},
	}
	for _, pt := range pts {
		fields := pt.Fields()
		sid := fields.Get("session_id").Raw().(int64)
		want := wants[sid]
		for name, value := range map[string]interface{}{
			"is_blocking": want.blocking, "is_waiting": want.waiting, "blockers_count": want.count,
		} {
			field := fields.Get(name)
			require.NotNil(t, field, "session %d: %s", sid, name)
			assert.Equal(t, value, field.Raw(), "session %d: %s", sid, name)
		}
	}
}

func TestBuildDbmActivityPointsExecutionID(t *testing.T) {
	ipt := &Input{}
	base := OracleActivityRow{
		SessionID: 10, SessionSerial: 20, PdbName: "APP", Status: "ACTIVE",
		Now: "2026-10-14T10:01:00+08:00", Statement: "SELECT 1 FROM dual",
		OracleSQLRow: OracleSQLRow{SQLID: "sql-id", SQLExecStart: "2026-10-14T10:00:00+08:00"},
	}
	pts := ipt.buildDbmActivityPoints([]*OracleActivityRow{&base}, time.Unix(0, 0))
	require.Len(t, pts, 1)
	require.NotNil(t, pts[0].Fields().Get("exec_id"))
	baseID := pts[0].Fields().Get("exec_id").GetS()
	require.NotEmpty(t, baseID)

	cases := []struct {
		name    string
		change  func(*OracleActivityRow)
		same    bool
		missing bool
	}{
		{name: "later sample", change: func(r *OracleActivityRow) { r.Now = "2026-10-14T10:02:00+08:00" }, same: true},
		{name: "same execution shown as previous SQL", change: func(r *OracleActivityRow) { r.Status = "INACTIVE"; r.PreviousSQL = true }, same: true},
		{name: "equivalent timezone", change: func(r *OracleActivityRow) { r.SQLExecStart = "2026-10-14T02:00:00Z" }, same: true},
		{name: "next execution", change: func(r *OracleActivityRow) { r.SQLExecStart = "2026-10-14T10:00:01+08:00" }},
		{name: "another session", change: func(r *OracleActivityRow) { r.SessionID++ }},
		{name: "reused SID", change: func(r *OracleActivityRow) { r.SessionSerial++ }},
		{name: "another SQL", change: func(r *OracleActivityRow) { r.SQLID = "another-sql" }},
		{name: "missing SID", change: func(r *OracleActivityRow) { r.SessionID = 0 }, missing: true},
		{name: "missing serial", change: func(r *OracleActivityRow) { r.SessionSerial = 0 }, missing: true},
		{name: "missing start", change: func(r *OracleActivityRow) { r.SQLExecStart = "" }, missing: true},
		{name: "invalid start", change: func(r *OracleActivityRow) { r.SQLExecStart = "invalid" }, missing: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			row := base
			tc.change(&row)
			pts := ipt.buildDbmActivityPoints([]*OracleActivityRow{&row}, time.Unix(100, 0))
			require.Len(t, pts, 1)
			id := pts[0].Fields().Get("exec_id")
			if tc.missing {
				assert.Nil(t, id)
				return
			}
			require.NotNil(t, id)
			if tc.same {
				assert.Equal(t, baseID, id.GetS())
			} else {
				assert.NotEqual(t, baseID, id.GetS())
			}
		})
	}
}

// Verify elapsed time uses database timestamps, including time after previous SQL ended.
func TestBuildDbmActivityPointsDuration(t *testing.T) {
	const (
		startTime  = "2026-10-14T10:00:00+08:00"
		sampleTime = "2026-10-14T10:00:03+08:00"
	)
	tests := []struct {
		name        string
		now         string
		start       string
		status      string
		previousSQL bool
		want        int64
		wantPresent bool
	}{
		{name: "active query including waits", now: sampleTime, start: startTime, status: "ACTIVE", want: 3000000, wantPresent: true},
		{name: "UTC timestamps", now: "2026-10-14T02:00:03Z", start: "2026-10-14T02:00:00Z", status: "ACTIVE", want: 3000000, wantPresent: true},
		{name: "different offsets", now: "2026-10-14T02:00:03Z", start: startTime, status: "ACTIVE", want: 3000000, wantPresent: true},
		{name: "fractional seconds", now: "2026-10-14T10:00:00.123456789+08:00", start: startTime, status: "ACTIVE", want: 123456, wantPresent: true},
		{name: "zero elapsed time", now: startTime, start: startTime, status: "ACTIVE", wantPresent: true},
		{name: "previous SQL", now: sampleTime, start: startTime, status: "ACTIVE", previousSQL: true, want: 3000000, wantPresent: true},
		{name: "inactive session", now: sampleTime, start: startTime, status: "INACTIVE", want: 3000000, wantPresent: true},
		{name: "inactive previous SQL including idle time", now: "2026-10-14T10:20:00+08:00", start: startTime, status: "INACTIVE", previousSQL: true, want: 1200000000, wantPresent: true},
		{name: "missing status", now: sampleTime, start: startTime, want: 3000000, wantPresent: true},
		{name: "missing sample time", start: startTime, status: "ACTIVE"},
		{name: "missing start time", now: sampleTime, status: "ACTIVE"},
		{name: "invalid sample time", now: "invalid", start: startTime, status: "ACTIVE"},
		{name: "invalid start time", now: sampleTime, start: "invalid", status: "ACTIVE"},
		{name: "negative elapsed time", now: startTime, start: sampleTime, status: "ACTIVE"},
	}

	ipt := &Input{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			row := &OracleActivityRow{
				Now:            tt.now,
				Status:         tt.status,
				PreviousSQL:    tt.previousSQL,
				Statement:      "SELECT 1 FROM dual",
				WaitEventClass: "Application",
				OracleSQLRow: OracleSQLRow{
					SQLID:        "test-sql-id",
					SQLExecStart: tt.start,
				},
			}
			// The point timestamp must not replace the database sampling timestamp.
			pts := ipt.buildDbmActivityPoints([]*OracleActivityRow{row}, time.Unix(0, 0))
			require.Len(t, pts, 1)
			fields := pts[0].Fields()
			require.NotNil(t, fields.Get("message"))
			assert.Equal(t, row.Statement, fields.Get("message").GetS())
			duration := fields.Get("duration")
			if tt.wantPresent {
				require.NotNil(t, duration)
				assert.Equal(t, tt.want, duration.Raw())
			} else {
				assert.Nil(t, duration)
			}
		})
	}
}
