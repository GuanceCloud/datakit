// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package mysql

import (
	"database/sql"
	"database/sql/driver"
	"fmt"
	"math"
	"strconv"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/util"
)

func TestMapMysqlWaitEventToGroup(t *testing.T) {
	cases := []struct {
		name      string
		waitEvent string
		want      string
	}{
		{name: "cpu exact", waitEvent: "CPU", want: "CPU"},
		{name: "lock path", waitEvent: "wait/lock/table/sql/handler", want: "Lock"},
		{name: "sync prefix", waitEvent: "wait/synch/mutex/sql/LOCK_table_cache", want: "Concurrency"},
		{name: "table handler", waitEvent: "wait/io/table/sql/handler", want: "Concurrency"},
		{name: "network socket", waitEvent: "wait/io/socket/sql/client_connection", want: "Network"},
		{name: "redo log", waitEvent: "wait/io/file/innodb/innodb_log_file", want: "Commit/Log"},
		{name: "io generic", waitEvent: "wait/io/file/sql/binlog", want: "Commit/Log"},
		{name: "memory", waitEvent: "innodb_buffer_pool", want: "Memory"},
		{name: "idle", waitEvent: "idle", want: "Other"},
		{name: "sleep", waitEvent: "User sleep", want: "Other"},
		{name: "unknown", waitEvent: "some/custom/event", want: "Other"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := mapMysqlWaitEventToGroup(tc.waitEvent)
			assert.Equal(t, tc.want, got)
		})
	}
}

func mysqlActivityTestInput(t *testing.T, version string) (*Input, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, mock.ExpectationsWereMet())
		mock.ExpectClose()
		require.NoError(t, db.Close())
	})
	ipt := defaultInput()
	ipt.db = db
	ipt.Version = &mysqlVersion{version: version}
	ipt.DbmActivity.Limit = 1000
	ipt.timeoutDuration = time.Second
	return ipt, mock
}

func mysqlActivityTestValues(thread, blocker string, start int64) []driver.Value {
	var blockingID driver.Value
	if blocker != "" {
		blockingID = blocker
	}
	return []driver.Value{
		thread, thread, "app_user", "client", "app", "Query", "executing", "SELECT 42", nil,
		start, start + 1000000000000, int64(0), "app", "1", nil, "wait/io/file/sql/data", "read",
		int64(1), int64(2), nil, nil, nil, nil, nil, blockingID, blockingID,
	}
}

func expectMySQLActivityRows(mock sqlmock.Sqlmock, ipt *Input, values ...[]driver.Value) {
	rows := sqlmock.NewRows([]string{
		"thread_id", "processlist_id", "processlist_user", "processlist_host", "processlist_db",
		"processlist_command", "processlist_state", "sql_text", "digest_text", "event_timer_start",
		"event_timer_end", "lock_time", "current_schema", "event_id", "end_event_id", "wait_event",
		"operation", "wait_timer_start", "wait_timer_end", "object_schema", "object_name", "index_name",
		"object_type", "source", "blocking_thread_id", "blocking_processlist_id",
	})
	for _, value := range values {
		rows.AddRow(value...)
	}
	mock.ExpectQuery(fmt.Sprintf(getActivityQuery(ipt), ipt.DbmActivity.Limit)).WillReturnRows(rows).RowsWillBeClosed()
}

func TestMySQLActivityBlockingAndObfuscation(t *testing.T) {
	for _, version := range []string{"5.7.44", "8.0.40"} {
		t.Run(version, func(t *testing.T) {
			ipt, mock := mysqlActivityTestInput(t, version)
			root := mysqlActivityTestValues("10", "", 1000000000000)
			root[5] = "Sleep"
			failed := mysqlActivityTestValues("60", "10", 6000000000000)
			failed[7] = "SELECT 'unterminated-sensitive-value"
			untimed := mysqlActivityTestValues("50", "", 0)
			untimed[9], untimed[10] = nil, nil
			noSQL := mysqlActivityTestValues("70", "10", 7000000000000)
			noSQL[7] = nil
			expectMySQLActivityRows(mock, ipt,
				root, mysqlActivityTestValues("20", "10", 2000000000000),
				mysqlActivityTestValues("20", "10", 2000000000000),
				mysqlActivityTestValues("30", "20", 3000000000000),
				mysqlActivityTestValues("30", "10", 3000000000000),
				mysqlActivityTestValues("40", "", 4000000000000), untimed, failed, noSQL)
			pts, rows := ipt.metricCollectMysqlDbmActivity(nil, time.Now())
			require.Len(t, pts, 9)
			require.Len(t, rows, 9)
			for _, pt := range pts {
				fields := pt.Fields()
				id := fields.Get("thread_id").GetS()
				var count int64
				switch id {
				case "10":
					count = 4
				case "20":
					count = 1
				}
				require.Equal(t, count, fields.Get("blockers_count").Raw(), id)
				require.Equal(t, count > 0, fields.Get("is_blocking").Raw(), id)
				require.Equal(t, id == "20" || id == "30" || id == "60" || id == "70", fields.Get("is_waiting").Raw(), id)
				if id == "50" {
					require.Nil(t, fields.Get("exec_id"))
				} else {
					require.NotNil(t, fields.Get("exec_id"))
				}
				if id == "60" {
					require.Equal(t, "ERROR: failed to obfuscate", fields.Get("message").GetS())
					require.Equal(t, "ERROR: failed to obfuscate", fields.Get("sql_text").GetS())
					require.Empty(t, fields.Get("digest_text").GetS())
					require.Empty(t, pt.Tags().GetTag("normalized_query_hash"))
				}
			}
		})
	}
}

func TestMySQLDBMCollectionTime(t *testing.T) {
	ipt, mock := mysqlActivityTestInput(t, "8.0.40")
	baseTime := time.Unix(1700000000, 0)
	ipt.ptsTime = baseTime

	// Model the main collector updating its timestamp independently of DBM.
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 1000; i++ {
			ipt.ptsTime = baseTime.Add(time.Duration(i) * time.Minute)
		}
	}()
	t.Cleanup(func() { <-done })

	connections := []connectionRow{{connections: sql.NullInt64{Int64: 1, Valid: true}}}
	for _, offset := range []time.Duration{10 * time.Second, 20 * time.Second} {
		ptsTime := baseTime.Add(offset)
		expectMySQLActivityRows(mock, ipt, mysqlActivityTestValues("10", "", 1000000000000))
		activityPts, rows := ipt.metricCollectMysqlDbmActivity(connections, ptsTime)
		connectionPts := ipt.metricCollectMysqlDbmConnections(connections, ptsTime)
		sessionPts := ipt.metricCollectMysqlDbmSession(rows, ptsTime)
		for _, pts := range [][]*point.Point{activityPts, connectionPts, sessionPts} {
			require.Len(t, pts, 1)
			require.Equal(t, ptsTime.UnixNano(), pts[0].Time().UnixNano())
		}
	}
}

func TestMySQLActivityUnsignedTimers(t *testing.T) {
	for _, start := range []uint64{10038632935564634000, math.MaxUint64 - 1000000} {
		t.Run(strconv.FormatUint(start, 10), func(t *testing.T) {
			ipt, mock := mysqlActivityTestInput(t, "8.0.40")
			end := start + 1000000
			values := mysqlActivityTestValues("10", "", 0)
			values[9], values[10] = []byte(strconv.FormatUint(start, 10)), []byte(strconv.FormatUint(end, 10))
			values[17], values[18], values[11] = values[9], values[10], values[9]
			expectMySQLActivityRows(mock, ipt, values)
			pts, rows := ipt.metricCollectMysqlDbmActivity(nil, time.Now())
			require.Len(t, pts, 1)
			require.Len(t, rows, 1)
			require.Equal(t, start, rows[0].EventTimerStart.V)
			for _, field := range []string{"event_timer_start", "wait_timer_start", "lock_time"} {
				require.Equal(t, int64(start/1000), pts[0].Get(field), field)
			}
			for _, field := range []string{"event_timer_end", "wait_timer_end"} {
				require.Equal(t, int64(end/1000), pts[0].Get(field), field)
			}
			for _, field := range []string{"event_duration", "wait_duration"} {
				require.Equal(t, int64(1000), pts[0].Get(field), field)
			}
			require.Equal(t, generateQuerySignature("", fmt.Sprintf("10:%d", start)), pts[0].Get("exec_id"))

			// An unfinished statement has NULL end timers; it must not underflow.
			values[10], values[18] = nil, nil
			expectMySQLActivityRows(mock, ipt, values)
			pts, _ = ipt.metricCollectMysqlDbmActivity(nil, time.Now())
			require.Len(t, pts, 1)
			require.EqualValues(t, 0, pts[0].Get("event_duration"))
			require.EqualValues(t, 0, pts[0].Get("wait_duration"))
		})
	}
}

func TestMySQLActivityUnsignedTimerDeduplication(t *testing.T) {
	const start = uint64(10038632935564634000)
	older := activityRow{
		ThreadID:        sql.NullString{String: "10", Valid: true},
		EventTimerStart: sql.Null[uint64]{V: start, Valid: true},
		EventTimerEnd:   sql.Null[uint64]{V: start + 1000, Valid: true},
	}
	newer := older
	newer.EventTimerStart.V = start + 2000
	newer.EventTimerEnd.V = start + 3000
	untimed := activityRow{ThreadID: sql.NullString{String: "20", Valid: true}}
	rows := getNormalLizeActivityRows(activityRowSlice{untimed, newer, older})
	require.Len(t, rows, 2)
	require.Equal(t, newer.EventTimerStart, rows[0].EventTimerStart)
	require.Equal(t, "20", rows[1].ThreadID.String)
}

func TestMySQLActivityExecutionIdentity(t *testing.T) {
	ipt, mock := mysqlActivityTestInput(t, "8.0.40")
	collect := func(values []driver.Value) *point.Point {
		t.Helper()
		expectMySQLActivityRows(mock, ipt, values)
		pts, _ := ipt.metricCollectMysqlDbmActivity(nil, time.Now())
		require.Len(t, pts, 1)
		return pts[0]
	}
	values := mysqlActivityTestValues("10", "", 1000000000000)
	pt := collect(values)
	id := pt.Fields().Get("exec_id").GetS()
	require.NotEmpty(t, id)
	// Existing event_duration remains nanoseconds.
	require.Equal(t, int64(1000000000), pt.Fields().Get("event_duration").Raw())
	values[10], values[13] = int64(4000000000000), "2"
	require.Equal(t, id, collect(values).Fields().Get("exec_id").GetS())
	values[5], values[4], values[12] = "Sleep", "other", "other"
	require.Equal(t, id, collect(values).Fields().Get("exec_id").GetS())
	values[7] = "SELECT 'unterminated-sensitive-value"
	require.Equal(t, id, collect(values).Fields().Get("exec_id").GetS())
	for _, changed := range [][]driver.Value{
		mysqlActivityTestValues("11", "", 1000000000000),
		mysqlActivityTestValues("10", "", 2000000000000),
	} {
		require.NotEqual(t, id, collect(changed).Fields().Get("exec_id").GetS())
	}
	for _, field := range []int{0, 9} {
		missing := mysqlActivityTestValues("10", "", 1000000000000)
		missing[field] = nil
		require.Nil(t, collect(missing).Fields().Get("exec_id"))
	}
}

func TestMySQLActivityPartialObfuscationFailure(t *testing.T) {
	const invalidSQL = "SELECT 'unterminated-sensitive-value"
	normalizer := util.NewSQLStatementNormalizer(util.SQLDatabaseMySQL)
	normalized, err := normalizer.Normalize("SELECT 42")
	require.NoError(t, err)
	for _, tt := range []struct {
		name, sqlText, digestText, wantSQL, wantDigest string
		wantHash                                       bool
	}{
		{"sql fails", invalidSQL, "SELECT ?", "ERROR: failed to obfuscate", normalized.Text, true},
		{"digest fails", "SELECT 42", invalidSQL, normalized.Text, "", true},
		{"both fail", invalidSQL, invalidSQL, "ERROR: failed to obfuscate", "", false},
		{"sql fails without digest", invalidSQL, "", "ERROR: failed to obfuscate", "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			row := obfuscateRow(activityRow{
				CurrentSchema: sql.NullString{String: "app", Valid: true},
				SQLText:       sql.NullString{String: tt.sqlText, Valid: true},
				DigestText:    sql.NullString{String: tt.digestText, Valid: tt.digestText != ""},
			}, normalizer)
			require.Equal(t, tt.wantSQL, row.SQLText.String)
			require.Equal(t, tt.wantDigest, row.DigestText.String)
			if tt.wantHash {
				require.Equal(t, normalized.Hash, row.NormalizedQueryHash)
				require.Equal(t, generateQuerySignature("app", normalized.Text), row.QuerySignature)
			} else {
				require.Empty(t, row.QuerySignature)
				require.Empty(t, row.NormalizedQueryHash)
			}
		})
	}
}
