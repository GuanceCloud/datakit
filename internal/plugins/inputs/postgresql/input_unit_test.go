// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build !test
// +build !test

package postgresql

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/logger"
	"github.com/GuanceCloud/cliutils/point"
	"github.com/araddon/dateparse"
	"github.com/coreos/go-semver/semver"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/spf13/cast"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
)

type MockCollectService struct {
	Address        string
	mockData       map[string]*interface{}
	columnError    int
	columnMapError int
	startError     int
}

//nolint:lll
var postgreFields = map[string]interface{}{
	"numbackends":              &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The number of active connections to this database."},
	"xact_commit":              &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The number of transactions that have been committed in this database."},
	"xact_rollback":            &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The number of transactions that have been rolled back in this database."},
	"blks_read":                &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The number of disk blocks read in this database."},
	"blks_hit":                 &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The number of times disk blocks were found in the buffer cache, preventing the need to read from the database."},
	"tup_returned":             &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The number of rows returned by queries in this database."},
	"tup_fetched":              &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The number of rows fetched by queries in this database."},
	"tup_inserted":             &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The number of rows inserted by queries in this database."},
	"tup_updated":              &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The number of rows updated by queries in this database."},
	"tup_deleted":              &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The number of rows deleted by queries in this database."},
	"deadlocks":                &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The number of deadlocks detected in this database."},
	"temp_bytes":               &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The amount of data written to temporary files by queries in this database."},
	"temp_files":               &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The number of temporary files created by queries in this database."},
	"database_size":            &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The disk space used by this database."},
	"wraparound":               &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The number of transactions that can occur until a transaction wraparound."},
	"session_time":             &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Time spent by database sessions in this database, in milliseconds."},
	"active_time":              &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Time spent executing SQL statements in this database, in milliseconds."},
	"idle_in_transaction_time": &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Count, Unit: inputs.NCount, Desc: "Time spent idling while in a transaction in this database, in milliseconds."},
	"sessions":                 &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Total number of sessions established to this database."},
	"sessions_abandoned":       &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Number of database sessions to this database that were terminated because connection to the client was lost."},
	"sessions_fatal":           &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Number of database sessions to this database that were terminated by fatal errors."},
	"sessions_killed":          &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Number of database sessions to this database that were terminated by operator intervention."},
}

func (m *MockCollectService) GetColumnMap(row scanner, columns []string) (map[string]*interface{}, error) {
	if m.columnMapError == 1 {
		return nil, mockError{}
	}
	return m.mockData, nil
}

func (m *MockCollectService) Query(_ context.Context, query string, args ...any) (Rows, error) {
	if query == "SHOW SERVER_VERSION;" {
		return &explainQueryRows{value: "12.0.0"}, nil
	}
	if query == "-1" {
		return nil, mockError{}
	}
	rows := &MockCollectRows{
		columnError: m.columnError,
	}
	return rows, nil
}

func (m *MockCollectService) GetConn(dbname string) (Conn, error) {
	return nil, nil
}

func (m *MockCollectService) QueryByDatabase(_ context.Context, query, database string) (Rows, error) {
	rows := &MockCollectRows{
		columnError: m.columnError,
	}
	return rows, nil
}

func (m *MockCollectService) Stop() {}
func (m *MockCollectService) Ping() error {
	if m.startError == 1 {
		return mockError{}
	}
	return nil
}

func (m *MockCollectService) Start() error {
	if m.startError == 1 {
		return mockError{}
	}
	return nil
}

func (m *MockCollectService) SetAddress(address string)           {}
func (m *MockCollectService) SetTimeout(timeout datakit.Duration) {}

type MockCollectRows struct {
	calledNext  bool
	columnError int
}

func (m *MockCollectRows) Close()     {}
func (m *MockCollectRows) Err() error { return nil }
func (m *MockCollectRows) Columns() ([]string, error) {
	if m.columnError == 1 {
		return nil, mockError{}
	}
	return []string{}, nil
}

func (m *MockCollectRows) Next() bool {
	isCall := !m.calledNext
	m.calledNext = true
	return isCall
}
func (m *MockCollectRows) Scan(...interface{}) error { return nil }

func getMockData(points map[string]interface{}) map[string]*interface{} {
	data := make(map[string]*interface{})
	for key, val := range points {
		v := new(interface{})
		*v = val
		data[key] = v
	}
	return data
}

func getTrueData(mockFields map[string]interface{}) map[string]interface{} {
	trueData := make(map[string]interface{})
	for k, v := range mockFields {
		if _, ok := postgreFields[k]; ok {
			switch v.(type) {
			case []uint8:
				// PASS: ignore string field
				trueData[k] = cast.ToFloat64(v)
			default:
				trueData[k] = v
			}
		}
	}

	return trueData
}

func TestCollect(t *testing.T) {
	input := defaultInput()

	input.version = &semver.Version{Major: 12}
	input.service = &MockCollectService{}
	err := input.Collect()
	if err != nil {
		assert.Fail(t, err.Error())
	}
	assert.Nil(t, input.collectCache)

	mockFields := map[string]interface{}{
		"numbackends":    float64(1),
		"invalid_fields": int64(1),
		"blks_read":      []uint8("blks_read"),
		"datname":        []uint8("datname"),
	}

	input.service = &MockCollectService{
		mockData: getMockData(mockFields),
	}

	err = input.initDB()
	assert.NoError(t, err)
	input.initCfg()
	err = input.Collect()
	assert.NoError(t, err)
	assert.Greater(t, len(input.collectCache[point.Metric]), 0, "input collectCache should has at least one measurement")

	points := input.collectCache[point.Metric][0]

	fields := points.InfluxFields()

	trueFields := getTrueData(mockFields)
	assert.True(t, reflect.DeepEqual(trueFields, fields), "not equal: %v <> %v", trueFields, fields)

	// work correctly when set IgnoredDatabases and Databases
	input.IgnoredDatabases = []string{"a"}
	assert.NoError(t, input.Collect())
	input.Databases = []string{"a"}
	input.IgnoredDatabases = []string{}
	assert.NoError(t, input.Collect())

	// when start() error
	input.service = &MockCollectService{
		startError: 1,
	}
	assert.Error(t, input.Collect())
}

func TestDatabaseQueriesDoNotExcludeDefaultDatabaseByDefault(t *testing.T) {
	input := defaultInput()
	input.version = &semver.Version{Major: 12}
	input.ptsTime = time.Now()
	input.metricQueryCache = map[string]*queryCacheItem{}
	input.collectCache = map[point.Category][]*point.Point{}
	input.service = &MockCollectService{}

	assert.NoError(t, input.getDBMetrics())
	assert.NotContains(t, input.metricQueryCache[DBMetric].q, "psd.datname not ilike 'postgres'")
	assert.Contains(t, input.metricQueryCache[DBMetric].q, "psd.datname not ilike 'template%'")

	input.metricQueryCache = map[string]*queryCacheItem{}
	input.IgnoredDatabases = []string{"postgres"}
	assert.NoError(t, input.getDBMetrics())
	assert.Contains(t, input.metricQueryCache[DBMetric].q, "AND psd.datname NOT IN ('postgres')")

	input.metricQueryCache = map[string]*queryCacheItem{}
	input.IgnoredDatabases = []string{}
	input.Databases = []string{"postgres"}
	assert.NoError(t, input.getDBMetrics())
	assert.NotContains(t, input.metricQueryCache[DBMetric].q, "psd.datname not ilike 'postgres'")
	assert.Contains(t, input.metricQueryCache[DBMetric].q, "AND psd.datname IN ('postgres')")
}

func TestBgwriterQueryByVersion(t *testing.T) {
	tests := []struct {
		name        string
		version     *semver.Version
		contains    []string
		notContains []string
	}{
		{
			name:    "postgresql-15",
			version: semver.New("15.3.0"),
			contains: []string{
				"select * FROM pg_stat_bgwriter",
			},
			notContains: []string{"pg_stat_checkpointer"},
		},
		{
			name:    "postgresql-17",
			version: semver.New("17.0.0"),
			contains: []string{
				"cp.num_timed       AS checkpoints_timed",
				"cp.num_requested   AS checkpoints_req",
				"cp.buffers_written AS buffers_checkpoint",
				"bg.buffers_clean",
				"bg.maxwritten_clean",
				"bg.buffers_alloc",
				"cp.write_time      AS checkpoint_write_time",
				"cp.sync_time       AS checkpoint_sync_time",
				"CROSS JOIN pg_stat_checkpointer AS cp",
			},
			notContains: []string{
				"buffers_backend",
				"buffers_backend_fsync",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := defaultInput()
			input.version = tt.version
			input.service = &MockCollectService{}
			input.metricQueryCache = map[string]*queryCacheItem{}
			input.collectCache = map[point.Category][]*point.Point{}

			assert.NoError(t, input.getBgwMetrics())
			query := input.metricQueryCache[BgwriterMetric].q
			for _, expected := range tt.contains {
				assert.Contains(t, query, expected)
			}
			for _, unexpected := range tt.notContains {
				assert.NotContains(t, query, unexpected)
			}
		})
	}
}

func TestParseUrl(t *testing.T) {
	uri := "postgres://postgres@localhost/test?sslmode=disable"
	parsedUri, err := parseURL(uri)
	assert.NoError(t, err)
	assert.NotNil(t, parsedUri)

	uri = "postgres://postgres@localhost:[]/test?sslmode=disable"
	parsedUri, err = parseURL(uri)
	assert.Error(t, err)
	assert.Equal(t, parsedUri, "")

	parsedUri, err = parseURL("我们")
	assert.Error(t, err)
	assert.Equal(t, parsedUri, "")

	parsedUri, err = parseURL("postgres://postgres@localhost:8888/test?sslmode=disable")
	assert.NoError(t, err)
	assert.NotEmpty(t, parsedUri)
}

func TestInput(t *testing.T) {
	input := defaultInput()
	input.version = &semver.Version{Major: 12}
	input.initCfg()
	sampleMeasurements := input.SampleMeasurement()
	assert.Greater(t, len(sampleMeasurements), 0)
	m, ok := sampleMeasurements[0].(*postgresqlMeasurement)
	if !ok {
		t.Error("expect to be *postgresqlMeasurement")
		return
	}

	info := m.Info()
	assert.Equal(t, info.Name, measurementPostgreSQL)
	for _, fieldName := range []string{"total_calls", "delta_total_calls", "dbm_qps"} {
		fieldInfo, ok := info.Fields[fieldName].(*inputs.FieldInfo)
		assert.True(t, ok)
		assert.Empty(t, fieldInfo.Taggedby)
	}
	callsFieldInfo, ok := info.Fields["calls"].(*inputs.FieldInfo)
	assert.True(t, ok)
	assert.ElementsMatch(t, []string{
		"db",
		"normalized_query_hash",
		"query_signature",
		"query_text",
		"query_truncated",
		"queryid",
		"rolname",
	}, callsFieldInfo.Taggedby)

	assert.Equal(t, input.Catalog(), catalogName)
	assert.Equal(t, input.SampleConfig(), sampleConfig)
	assert.Equal(t, input.AvailableArchs(), datakit.AllOSWithElection)

	assert.Equal(t, input.PipelineConfig()["postgresql"], pipelineCfg)

	t.Run("executeQuery", func(t *testing.T) {
		var err error
		input.service = &MockCollectService{}
		err = input.executeQuery(&queryCacheItem{q: "sql"})
		assert.NoError(t, err)

		// when rows.Columns() error
		input.service = &MockCollectService{
			columnError: 1,
		}
		err = input.executeQuery(&queryCacheItem{q: "sql"})
		assert.Error(t, err)

		// when GetColumnMap() error
		input.service = &MockCollectService{
			columnMapError: 1,
		}
		err = input.executeQuery(&queryCacheItem{q: "sql"})
		assert.Error(t, err)
	})
}

func TestSanitizedAddress(t *testing.T) {
	input := &Input{}

	input.Address = "postgres://xxxxx"
	transAddress, err := input.SanitizedAddress()
	assert.NoError(t, err)
	assert.Equal(t, transAddress, "host=xxxxx")

	address := "address"
	input.Outputaddress = address
	transAddress, err = input.SanitizedAddress()
	assert.NoError(t, err)
	assert.Equal(t, transAddress, address)

	input.Address = "postgres://:888localhost"
	input.Outputaddress = ""
	transAddress, err = input.SanitizedAddress()
	assert.Error(t, err)
	assert.Equal(t, transAddress, "")
}

type DbMock struct{}

func (DbMock) SetMaxOpenConns(n int)            {}
func (DbMock) SetMaxIdleConns(n int)            {}
func (DbMock) SetConnMaxLifetime(time.Duration) {}
func (DbMock) Close() error {
	return nil
}

func (DbMock) Query(query string, args ...interface{}) (*sql.Rows, error) {
	if query == "-1" {
		return nil, mockError{}
	}
	return nil, nil
}

type mockError struct{}

func (e mockError) Error() string {
	return "error"
}

type RowScanner struct {
	data []int
}

func (r RowScanner) Scan(dest ...interface{}) error {
	for i := 0; i < len(r.data); i++ {
		d, ok := dest[i].(*interface{})
		if r.data[i] == -1 { // mock error
			return mockError{}
		}
		if ok {
			*d = r.data[i]
		}
	}
	return nil
}

func TestTime(t *testing.T) {
	_, err := dateparse.ParseIn("2014-12-16 06:20:00 UTC", time.Local)
	assert.NoError(t, err)
}

func TestIsParameterizedQuery(t *testing.T) {
	testCases := []struct {
		name      string
		statement string
		expected  bool
	}{
		{
			name:      "basic_parameterized",
			statement: "SELECT * FROM users WHERE id = $1",
			expected:  true,
		},
		{
			name:      "multiple_parameters",
			statement: "UPDATE products SET price = $10 WHERE id = $2",
			expected:  true,
		},
		{
			name:      "parameter_with_string_literal",
			statement: "DELETE FROM orders WHERE user_id = $3 AND status = 'pending'",
			expected:  true,
		},
		{
			name:      "parameter_in_subquery",
			statement: "WITH data AS (SELECT $4) SELECT * FROM data",
			expected:  true,
		},

		{
			name:      "no_parameter",
			statement: "SELECT * FROM users",
			expected:  false,
		},
		{
			name:      "parameter_in_single_quotes",
			statement: "SELECT * FROM users WHERE name = '$1'",
			expected:  false,
		},
		{
			name:      "parameter_in_string_literal",
			statement: "UPDATE products SET desc = 'Value is $200'",
			expected:  false,
		},
		{
			name:      "dollar_sign_without_digits",
			statement: "SELECT $foo FROM table",
			expected:  false,
		},
		{
			name:      "only_dollar_sign",
			statement: "SELECT $ FROM table",
			expected:  false,
		},

		{
			name:      "mixed_valid_and_invalid",
			statement: "SELECT $1, '$2'",
			expected:  true,
		},
		{
			name:      "parameter_after_quote",
			statement: "'$1' AND $2",
			expected:  true,
		},
		{
			name:      "unclosed_quote_before_parameter",
			statement: "SELECT * FROM t WHERE col = '$5",
			expected:  false,
		},
		{
			name:      "parameter_before_quote",
			statement: "SELECT * FROM t WHERE col = $6'",
			expected:  false,
		},
		{
			name:      "parameter_in_comment",
			statement: "SELECT $7 /* '$8' */",
			expected:  true,
		},
		{name: "parameter_after_literal", statement: "SELECT 'abc', $1::int", expected: true},
		{name: "quoted_multiple_digits", statement: "SELECT '$12'", expected: false},
		{name: "single_digit_at_literal_end", statement: "SELECT 'value $1'", expected: false},
		{name: "parameter_after_numeric_literal", statement: "SELECT 'value $200', $1::int", expected: true},
		// Document known false positives of the adjacent-quote heuristic.
		{name: "embedded_parameter_in_literal", statement: "SELECT 'cost $1 here'", expected: true},
		{name: "comment_only_parameter", statement: "SELECT 1 /* $1 */", expected: true},
		{name: "dollar_quoted_parameter", statement: "SELECT $$value $1$$", expected: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result := isParameterizedQuery(tc.statement)
			if result != tc.expected {
				t.Errorf("statement: %q\n expected: %v, got: %v", tc.statement, tc.expected, result)
			}
		})
	}
}

func TestMakePointsNumeric(t *testing.T) {
	tests := []struct {
		name string
		text string
		want float64
		skip bool
	}{
		{name: "decimal", text: "1.5", want: 1.5},
		{name: "zero", text: "0", want: 0},
		{name: "negative", text: "-123.456", want: -123.456},
		{name: "integer", text: "123456789", want: 123456789},
		{name: "large finite", text: "1" + strings.Repeat("0", 100), want: 1e100},
		{name: "precision rounded to float64", text: "9007199254740993", want: 9007199254740992},
		{name: "null", skip: true},
		{name: "nan", text: "NaN", skip: true},
		{name: "positive infinity", text: "Infinity", skip: true},
		{name: "negative infinity", text: "-Infinity", skip: true},
		{name: "overflow", text: "1" + strings.Repeat("0", 1000), skip: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			originalLogger := l
			l = logger.SLogger(inputName)
			l.SetSugar(zap.New(zapcore.NewCore(zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig()),
				zapcore.AddSync(&logs), zap.WarnLevel)).Sugar())
			t.Cleanup(func() { l = originalLogger })

			m := pgtype.NewMap()
			var numeric pgtype.Numeric
			if tt.text != "" {
				require.NoError(t, m.Scan(pgtype.NumericOID, pgtype.TextFormatCode, []byte(tt.text), &numeric))
			}
			for _, format := range []int16{pgtype.TextFormatCode, pgtype.BinaryFormatCode} {
				data, err := m.Encode(pgtype.NumericOID, format, numeric, nil)
				require.NoError(t, err)
				var decoded any
				require.NoError(t, m.Scan(pgtype.NumericOID, format, data, &decoded))
				for _, mixed := range []bool{false, true} {
					values := map[string]any{"tag_col": "demo", "numeric_field": decoded}
					expected := map[string]any{}
					if !tt.skip {
						expected["numeric_field"] = tt.want
					}
					if mixed {
						values["int_field"] = int32(1)
						values["float_field"] = float64(1.5)
						expected["int_field"] = float64(1)
						expected["float_field"] = float64(1.5)
					}
					columns := map[string]*interface{}{}
					for k, v := range values {
						v := v
						columns[k] = &v
					}
					ipt := &Input{}
					pt := ipt.makePoints(columns, &inputs.MeasurementInfo{
						Name: "numeric_repro", Cat: point.Metric,
						Tags:   map[string]interface{}{"tag_col": nil},
						Fields: map[string]interface{}{"numeric_field": nil, "int_field": nil, "float_field": nil},
					})
					if len(expected) == 0 {
						require.Nil(t, pt, "format=%d mixed=%v", format, mixed)
						continue
					}
					require.NotNil(t, pt)
					require.Equal(t, expected, pt.InfluxFields(), "format=%d mixed=%v", format, mixed)
					require.Equal(t, map[string]string{"tag_col": "demo"}, pt.MapTags())
					require.Empty(t, pt.Warns())
					_, err = pt.LPPoint()
					require.NoError(t, err)
				}
			}
			if tt.skip && tt.text != "" {
				require.NotEmpty(t, logs.String())
				require.Contains(t, logs.String(), "numeric_repro")
				require.Contains(t, logs.String(), "numeric_field")
				require.Contains(t, logs.String(), "pgtype.Numeric")
				require.Contains(t, logs.String(), "cannot convert to finite float64")
			} else {
				require.Empty(t, logs.String())
			}
		})
	}
}

func TestConnectionParseErrorsDoNotExposeCredentials(t *testing.T) {
	for _, address := range []string{
		"postgres://user:secret%zzTail@localhost/db",
		"postgres://user:secret/Tail@localhost/db",
		"postgres://user:secret?Tail@localhost/db",
		"postgres://user:secret#Tail@localhost/db",
		"postgres://user:secret Tail@localhost/db",
		"postgresql://user:secretTail@localhost:bad/db",
		"postgres://user:secretTail@localhost/db?connect_timeout=secretTail",
		"postgres://localhost/db?password=secretTail&pool_max_conns=bad",
		"host=localhost password='secret Tail",
		`host=localhost password='secret\' Tail' port=bad`,
		"postgres://user:secret@Tail/fragment@localhost/db?connect_timeout=bad",
		"postgres://user:secret@Tail?fragment@localhost/db&connect_timeout=bad",
	} {
		input := NewInput(&SQLService{})
		input.Address = address
		service := &SQLService{Address: address}
		for _, err := range []error{input.initDB(), service.Start()} {
			require.Error(t, err)
			require.Nil(t, errors.Unwrap(err))
			require.NotContains(t, err.Error(), "secret")
			require.NotContains(t, err.Error(), "Tail")
			require.NotContains(t, err.Error(), "fragment")
		}
	}
}

func TestURLParseLogsDoNotExposeCredentials(t *testing.T) {
	var output bytes.Buffer
	log := &logger.Logger{}
	encoder := zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig())
	log.SetSugar(zap.New(zapcore.NewCore(encoder, zapcore.AddSync(&output), zapcore.DebugLevel)).Sugar())
	previous := l
	l = log
	t.Cleanup(func() { l = previous })
	for _, address := range []string{
		"postgres://user:secret%zzTail@localhost/db",
		"postgres://user:secret/Tail@localhost/db",
		"postgres://user:secret?Tail@localhost/db",
		"postgres://user:secret#Tail@localhost/db",
		"postgres://user:secret Tail@localhost/db",
		"postgres://user:secretTail@localhost:bad/db",
	} {
		output.Reset()
		input := &Input{Address: address, host: "known-db", port: 5432}
		require.Empty(t, input.getUpInstance())
		require.Empty(t, input.getCoPointByColErr())
		pts, err := input.collectCustomerObjectMeasurement()
		require.NoError(t, err)
		require.Empty(t, pts)
		require.Equal(t, 3, bytes.Count(output.Bytes(), []byte("Failed to parse address")))
		require.Contains(t, output.String(), "known-db")
		require.NotContains(t, output.String(), "secret")
		require.NotContains(t, output.String(), "Tail")
	}
}

type versionTestService struct {
	SQLService
	rawVersion string
	queryErr   error
	scanErr    error
	rowsErr    error
	empty      bool
}

func (s *versionTestService) Query(_ context.Context, query string, _ ...any) (Rows, error) {
	if query != "SHOW SERVER_VERSION;" {
		return &activityQueryRows{}, nil
	}
	if s.queryErr != nil {
		return nil, s.queryErr
	}
	return &versionTestRows{
		explainQueryRows: explainQueryRows{value: s.rawVersion, read: s.empty},
		scanErr:          s.scanErr, rowsErr: s.rowsErr,
	}, nil
}

type versionTestRows struct {
	explainQueryRows
	scanErr error
	rowsErr error
}

func (r *versionTestRows) Err() error { return r.rowsErr }
func (r *versionTestRows) Scan(dest ...interface{}) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	return r.explainQueryRows.Scan(dest...)
}

func TestSetVersion(t *testing.T) {
	for raw, want := range map[string]string{
		"9.6.24": "9.6.24", "16.3": "16.3.0", "17": "17.0.0",
		"16.3 (Debian 16.3-1)": "16.3.0", "11beta3": "11.0.0-beta.3",
	} {
		t.Run(raw, func(t *testing.T) {
			ipt := NewInput(&versionTestService{rawVersion: raw})
			previous := semver.New("12.0.0")
			ipt.version = previous
			require.NoError(t, ipt.setVersion())
			require.Equal(t, want, ipt.getVersion().String())
			require.Equal(t, "12.0.0", previous.String(), "published snapshots must not be modified")
		})
	}
}

func TestSetVersionFailureKeepsPrevious(t *testing.T) {
	failure := errors.New("version query interrupted")
	for name, service := range map[string]*versionTestService{
		"query error":     {queryErr: failure},
		"scan error":      {scanErr: failure},
		"iteration error": {rawVersion: "17.2", rowsErr: failure},
		"no rows":         {empty: true},
		"empty version":   {},
		"invalid version": {rawVersion: "invalid"},
	} {
		t.Run(name, func(t *testing.T) {
			ipt := NewInput(service)
			require.Error(t, ipt.setVersion())
			require.Nil(t, ipt.getVersion())
			previous := semver.New("16.3.0")
			ipt.version = previous
			require.Error(t, ipt.setVersion())
			require.Same(t, previous, ipt.getVersion())
		})
	}
}

func TestVersionRefreshConcurrentWithActivity(t *testing.T) {
	ipt := NewInput(&versionTestService{rawVersion: "16.3"})
	require.NoError(t, ipt.setVersion())
	var wg sync.WaitGroup
	start := make(chan struct{})
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < 1000; i++ {
			if err := ipt.setVersion(); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < 1000; i++ {
			if _, err := ipt.getNewPGStatActivityRows([]string{"query"}); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	close(start)
	wg.Wait()
}
