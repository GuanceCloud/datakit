// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package postgresql

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPGActivityBlockingRelationships(t *testing.T) {
	rows := []map[string]any{
		{"pid": "1", "state": "idle in transaction"},
		{"pid": "2", "blocking_pids": "1,1"},
		{"pid": "3", "blocking_pids": "{1,2}"},
		{"pid": "3", "blocking_pids": "1,2"},
		{"pid": "4", "blocking_pids": "0"},
		{"pid": "5", "blocking_pids": "{}", "wait_event_type": "IO"},
		{"pid": "6", "blocking_pids": "invalid,-1"},
	}
	pts := defaultInput().collectSampleActivity(rows, time.Now())
	require.Len(t, pts, len(rows))
	for i, want := range []struct {
		blocking bool
		waiting  bool
		count    int64
	}{
		{true, false, 2},
		{true, true, 1},
		{false, true, 0},
		{false, true, 0},
		{false, true, 0},
		{false, false, 0},
		{false, false, 0},
	} {
		fields := pts[i].Fields()
		require.Equal(t, want.blocking, fields.Get("is_blocking").Raw())
		require.Equal(t, want.waiting, fields.Get("is_waiting").Raw())
		require.Equal(t, want.count, fields.Get("blockers_count").Raw())
	}
}

func TestPGActivityExecutionIdentity(t *testing.T) {
	ipt := defaultInput()
	row := map[string]any{
		"datname": "app", "pid": "1", "backend_start": int64(100),
		"query_start": int64(200), "now": int64(300), "state": "active",
		"statement": "SELECT ?",
	}
	pts := ipt.collectSampleActivity([]map[string]any{row}, time.Now())
	id := pts[0].Fields().Get("exec_id").Raw()
	require.NotEmpty(t, id)
	row["now"] = int64(500)
	row["state"] = "idle in transaction"
	row["statement"] = "ERROR: failed to obfuscate"
	pts = ipt.collectSampleActivity([]map[string]any{row}, time.Now())
	require.Equal(t, id, pts[0].Fields().Get("exec_id").Raw())
	for key, value := range map[string]any{
		"datname": "other", "pid": "2", "backend_start": int64(150), "query_start": int64(250),
	} {
		t.Run(key, func(t *testing.T) {
			original := row[key]
			row[key] = value
			pts := ipt.collectSampleActivity([]map[string]any{row}, time.Now())
			require.NotEqual(t, id, pts[0].Fields().Get("exec_id").Raw())
			row[key] = original
		})
	}
	for _, key := range []string{"pid", "backend_start", "query_start"} {
		t.Run("missing_"+key, func(t *testing.T) {
			original := row[key]
			delete(row, key)
			pts := ipt.collectSampleActivity([]map[string]any{row}, time.Now())
			require.Nil(t, pts[0].Fields().Get("exec_id"))
			row[key] = original
		})
	}
}

func TestPGActivityElapsedDuration(t *testing.T) {
	ipt := defaultInput()
	now := time.Unix(1700000000, 0)
	for _, state := range []string{"active", "idle in transaction", "idle in transaction (aborted)"} {
		t.Run(state, func(t *testing.T) {
			row := map[string]any{
				"state": state, "now": now.UnixMicro(), "query_start": now.Add(-10 * time.Second).UnixMicro(),
				"state_change": now.Add(-8 * time.Second).UnixMicro(), "xact_start": now.Add(-20 * time.Second).UnixMicro(),
			}
			pts := ipt.collectSampleActivity([]map[string]any{row}, now.Add(time.Second))
			require.Equal(t, int64(10000000), pts[0].Fields().Get("duration").Raw())
			require.Equal(t, int64(20000000), pts[0].Fields().Get("tx_duration").Raw())
			require.Equal(t, int64(8000000), pts[0].Fields().Get("wait_duration").Raw())
			delete(row, "now")
			pts = ipt.collectSampleActivity([]map[string]any{row}, now.Add(time.Second))
			require.Equal(t, int64(11000000), pts[0].Fields().Get("duration").Raw())
		})
	}
	for _, start := range []any{nil, int64(0), now.Add(time.Second).UnixMicro()} {
		pts := ipt.collectSampleActivity([]map[string]any{{"now": now.UnixMicro(), "query_start": start}}, now)
		require.Equal(t, int64(0), pts[0].Fields().Get("duration").Raw())
	}
}

type activityQueryService struct {
	SQLService
	rows *activityQueryRows
}

func (s *activityQueryService) Query(context.Context, string, ...any) (Rows, error) {
	return s.rows, nil
}

type activityQueryRows struct {
	columns []string
	values  [][]any
	index   int
}

func (r *activityQueryRows) Columns() ([]string, error) { return r.columns, nil }
func (r *activityQueryRows) Close()                     {}
func (r *activityQueryRows) Err() error                 { return nil }
func (r *activityQueryRows) Next() bool {
	r.index++
	return r.index <= len(r.values)
}

func (r *activityQueryRows) Scan(dest ...interface{}) error {
	for i, value := range r.values[r.index-1] {
		*dest[i].(*interface{}) = value
	}
	return nil
}

func TestPGActivityObfuscationFailure(t *testing.T) {
	now := time.Unix(1700000000, 0)
	queryRows := &activityQueryRows{
		columns: []string{"pid", "datname", "backend_type", "state", "query", "backend_start", "query_start", "now", "blocking_pids"},
	}
	for i, query := range []string{"SELECT 'unterminated-sensitive-value", "SELECT 42", "", "<insufficient privilege>", "SELECT 43"} {
		state := "active"
		if i == 4 {
			state = "idle"
		}
		var blockingPIDs []interface{}
		if i == 1 {
			blockingPIDs = []interface{}{int32(1)}
		}
		queryRows.values = append(queryRows.values, []any{
			int32(i + 1), "app", []byte("client backend"), state, query,
			now.Add(-time.Hour), now.Add(-time.Minute), now, blockingPIDs,
		})
	}
	ipt := defaultInput()
	ipt.version = V100
	ipt.service = &activityQueryService{rows: queryRows}
	rows, err := ipt.getNewPGStatActivityRows(PGStatActivityColumns)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Equal(t, "ERROR: failed to obfuscate", rows[0]["statement"])
	require.Empty(t, rows[0]["normalized_query_hash"])
	require.NotEmpty(t, rows[1]["normalized_query_hash"])
	pts := ipt.collectSampleActivity(rows, now)
	require.Equal(t, "ERROR: failed to obfuscate", pts[0].Tags().GetTag("message"))
	require.NotNil(t, pts[0].Fields().Get("exec_id"))
	require.Equal(t, int64(60000000), pts[0].Fields().Get("duration").Raw())
	require.Equal(t, true, pts[0].Fields().Get("is_blocking").Raw())
	require.Equal(t, int64(1), pts[0].Fields().Get("blockers_count").Raw())
	require.Equal(t, true, pts[1].Fields().Get("is_waiting").Raw())
}
