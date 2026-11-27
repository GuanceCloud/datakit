// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package sqlserver

import (
	"errors"
	"net"
	"net/url"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/GuanceCloud/cliutils/point"
	"github.com/GuanceCloud/pipeline-go/lang"
	"github.com/GuanceCloud/pipeline-go/lang/platypus"
	"github.com/GuanceCloud/pipeline-go/ptinput"
	_ "github.com/microsoft/go-mssqldb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/config"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
)

func TestDatabaseFileSpaceUsed(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close() //nolint:errcheck
	ipt := defaultInput()
	ipt.db = db
	ipt.Database = "reporting"
	ipt.ptsTime = time.Unix(1700000000, 123)
	ipt.timeoutDuration = time.Second
	rows := sqlmock.NewRows([]string{"file_id", "file_type_code", "size", "space_used"}).
		AddRow(1, 0, 100, 30).
		AddRow(2, 1, 80, 0).
		AddRow(3, 0, 20, nil)
	mock.ExpectQuery(`(?i)use \[reporting\];.*FILEPROPERTY\(name, 'SpaceUsed'\).*from sys\.database_files`).
		WillReturnRows(rows)
	require.NoError(t, ipt.getDatabaseFilesMetrics())
	require.NoError(t, mock.ExpectationsWereMet())
	require.Len(t, ipt.collectCache, 3)
	for _, pt := range ipt.collectCache {
		assert.Equal(t, ipt.ptsTime, pt.Time())
	}
	assert.Equal(t, int64(800), ipt.collectCache[0].Get("size"))
	assert.Equal(t, int64(240), ipt.collectCache[0].Get("space_used"))
	assert.Equal(t, "1", ipt.collectCache[1].GetTag("file_type_code"))
	assert.Equal(t, int64(0), ipt.collectCache[1].Get("space_used"))
	assert.Equal(t, int64(160), ipt.collectCache[2].Get("size"))
	assert.Nil(t, ipt.collectCache[2].Get("space_used"))
}

func TestDatabaseFilesFiltered(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close() //nolint:errcheck

	ipt := defaultInput()
	ipt.db = db
	ipt.Database = "reporting"
	ipt.dbFilterMap["reporting"] = struct{}{}

	require.NoError(t, ipt.getDatabaseFilesMetrics())
	require.Empty(t, ipt.collectCache)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDatabaseFilesAutodiscovery(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close() //nolint:errcheck

	ipt := defaultInput()
	ipt.db = db
	ipt.Database = "master"
	ipt.DatabaseAutodiscovery = true
	ipt.dbFilterMap["excluded"] = struct{}{}
	ipt.ptsTime = time.Unix(1700000000, 123)
	ipt.timeoutDuration = time.Second

	mock.ExpectQuery(regexp.QuoteMeta(sqlServerDiscoverDatabases)).WillReturnRows(
		sqlmock.NewRows([]string{"database_name"}).AddRow("master").AddRow("excluded").AddRow("unavailable").AddRow("sales]2026"),
	)
	mock.ExpectQuery(`(?i)use \[master\];.*from sys\.database_files`).WillReturnRows(
		sqlmock.NewRows([]string{"file_id", "file_type_code", "size", "space_used"}).AddRow(1, 0, 100, 30),
	)
	mock.ExpectQuery(`(?i)use \[unavailable\];.*from sys\.database_files`).
		WillReturnError(errors.New("database is no longer accessible"))
	mock.ExpectQuery(`(?i)use \[sales\]\]2026\];.*from sys\.database_files`).WillReturnRows(
		sqlmock.NewRows([]string{"file_id", "file_type_code", "size", "space_used"}).AddRow(2, 1, 80, 15),
	)

	require.NoError(t, ipt.getDatabaseFilesMetrics())
	require.NoError(t, mock.ExpectationsWereMet())
	require.Len(t, ipt.collectCache, 2)
	assert.Equal(t, "master", ipt.collectCache[0].GetTag("database_name"))
	assert.Equal(t, "sales]2026", ipt.collectCache[1].GetTag("database_name"))
	assert.Equal(t, int64(120), ipt.collectCache[1].Get("space_used"))
	for _, pt := range ipt.collectCache {
		assert.Equal(t, ipt.ptsTime, pt.Time())
	}
}

func TestDatabaseFilesAutodiscoveryInterval(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close() //nolint:errcheck

	ipt := defaultInput()
	ipt.db = db
	ipt.DatabaseAutodiscovery = true
	ipt.DatabaseAutodiscoveryInterval = 60
	ipt.timeoutDuration = time.Second

	for _, round := range []struct {
		database string
		elapsed  time.Duration
		refresh  bool
	}{
		{database: "master", refresh: true},
		{database: "master", elapsed: 30 * time.Second},
		{database: "reporting", elapsed: time.Minute, refresh: true},
	} {
		if round.elapsed > 0 {
			ipt.lastDatabaseDiscovery = time.Now().Add(-round.elapsed)
		}
		if round.refresh {
			mock.ExpectQuery(regexp.QuoteMeta(sqlServerDiscoverDatabases)).
				WillReturnRows(sqlmock.NewRows([]string{"database_name"}).AddRow(round.database))
		}
		mock.ExpectQuery(regexp.QuoteMeta("use [" + round.database + "];")).
			WillReturnRows(sqlmock.NewRows([]string{"file_id", "size"}).AddRow(1, 100))

		ipt.collectCache = nil
		require.NoError(t, ipt.getDatabaseFilesMetrics())
		require.NoError(t, mock.ExpectationsWereMet())
		require.Len(t, ipt.collectCache, 1)
		assert.Equal(t, round.database, ipt.collectCache[0].GetTag("database_name"))
	}
}

func TestDatabaseFilesAutodiscoveryTimeout(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close() //nolint:errcheck

	ipt := defaultInput()
	ipt.db = db
	ipt.DatabaseAutodiscovery = true
	ipt.timeoutDuration = 300 * time.Millisecond

	mock.ExpectQuery(regexp.QuoteMeta(sqlServerDiscoverDatabases)).WillDelayFor(125 * time.Millisecond).
		WillReturnRows(sqlmock.NewRows([]string{"database_name"}).AddRow("master").AddRow("slow").AddRow("skipped"))
	mock.ExpectQuery(`(?i)use \[master\];.*from sys\.database_files`).
		WillReturnRows(sqlmock.NewRows([]string{"file_id", "size"}).AddRow(1, 100))
	mock.ExpectQuery(`(?i)use \[slow\];.*from sys\.database_files`).WillDelayFor(250 * time.Millisecond).
		WillReturnRows(sqlmock.NewRows([]string{"file_id", "size"}).AddRow(1, 100))

	require.NoError(t, ipt.getDatabaseFilesMetrics())
	require.NoError(t, mock.ExpectationsWereMet())
	require.Len(t, ipt.collectCache, 1)
	assert.Equal(t, "master", ipt.collectCache[0].GetTag("database_name"))
}

func TestCollectDatabaseStats(t *testing.T) {
	const measurement = "sqlserver_database_stats"
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close() //nolint:errcheck
	ipt := defaultInput()
	ipt.db = db
	ipt.timeoutDuration = time.Second
	ipt.ptsTime = time.Unix(1700000000, 123)
	ipt.dbFilterMap["excluded"] = struct{}{}
	rows := sqlmock.NewRows([]string{
		"measurement", "database_name", "database_status", "recovery_model", "user_access",
		"database_state", "is_sync_with_backup", "is_read_only", "is_in_standby",
	}).
		AddRow(measurement, "excluded", "ONLINE", "SIMPLE", 0, 0, 0, 0, 0).
		AddRow(measurement, "reporting", "ONLINE", "FULL", 2, 0, 1, 1, 0).
		AddRow(measurement, "archive", "OFFLINE", nil, nil, 6, nil, nil, nil)
	mock.ExpectQuery(regexp.QuoteMeta(sqlServerDatabaseStats)).WillReturnRows(rows)
	ipt.handRow(measurement, query[measurement], false)
	require.NoError(t, mock.ExpectationsWereMet())
	require.Len(t, ipt.collectCache, 2)
	for _, pt := range ipt.collectCache {
		assert.Equal(t, ipt.ptsTime, pt.Time())
	}
	online := ipt.collectCache[0]
	assert.Equal(t, measurement, online.Name())
	assert.Equal(t, "reporting", online.GetTag("database_name"))
	assert.Equal(t, "FULL", online.GetTag("recovery_model"))
	assert.Equal(t, int64(2), online.Get("user_access"))
	assert.Equal(t, int64(1), online.Get("is_sync_with_backup"))
	assert.Equal(t, int64(1), online.Get("is_read_only"))
	assert.Equal(t, int64(0), online.Get("is_in_standby"))
	offline := ipt.collectCache[1]
	assert.Equal(t, "OFFLINE", offline.GetTag("database_status"))
	assert.Equal(t, int64(6), offline.Get("database_state"))
	assert.Nil(t, offline.Get("user_access"))
	assert.Nil(t, offline.Get("is_sync_with_backup"))
	assert.Nil(t, offline.Get("is_read_only"))
}

func TestPerformanceCounterRates(t *testing.T) {
	for _, tc := range []struct {
		name    string
		value   float64
		delta   float64
		missing bool
	}{
		{name: "growth", value: 150, delta: 50},
		{name: "unchanged", value: 100},
		{name: "reset", value: 10},
		{name: "reset to zero"},
		{name: "missing", missing: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer db.Close() //nolint:errcheck
			ipt := defaultInput()
			ipt.db = db
			ipt.timeoutDuration = time.Second
			previousTime := time.Now().Add(-10 * time.Second)
			ipt.objectMetric = &objectMertric{
				Transactions:  &metricValue{LastValue: 100, LastTime: previousTime, Value: 20},
				BatchRequests: &metricValue{LastValue: 100, LastTime: previousTime, Value: 20},
			}
			rows := sqlmock.NewRows([]string{"counter_name", "counter_instance", "cntr_value", "counter_type"})
			if !tc.missing {
				rows.AddRow("Transactions/sec", "Total", tc.value, counterTypeBulkCount).
					AddRow("Batch Requests/sec", "", tc.value, counterTypeBulkCount)
			}
			mock.ExpectQuery(regexp.QuoteMeta(sqlServerPerformanceCounters)).WillReturnRows(rows)

			ipt.getPerformanceCounters()

			for _, metric := range []*metricValue{ipt.objectMetric.Transactions, ipt.objectMetric.BatchRequests} {
				if tc.missing {
					require.Equal(t, float64(20), metric.Value)
					require.Equal(t, float64(100), metric.LastValue)
					require.Equal(t, previousTime, metric.LastTime)
				} else {
					require.Equal(t, tc.value, metric.LastValue)
					require.True(t, metric.LastTime.After(previousTime))
					require.Equal(t, tc.delta/metric.LastTime.Sub(previousTime).Seconds(), metric.Value)
				}
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestTransactionCounterTotal(t *testing.T) {
	type counter struct {
		instance string
		value    float64
	}
	for _, tc := range []struct {
		name     string
		counters []counter
		want     float64
	}{
		{name: "total first", counters: []counter{{"Total", 120}, {"db1", 60}, {"db2", 40}}, want: 120},
		{name: "total last", counters: []counter{{"db1", 60}, {"db2", 40}, {"Total", 120}}, want: 120},
		{name: "total in middle", counters: []counter{{"db1", 60}, {"Total", 120}, {"db2", 40}}, want: 120},
		{name: "no total", counters: []counter{{"db1", 60}, {"db2", 40}}, want: 100},
		{name: "zero total", counters: []counter{{"db1", 60}, {"Total", 0}, {"db2", 40}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer db.Close() //nolint:errcheck
			ipt := defaultInput()
			ipt.db = db
			ipt.timeoutDuration = time.Second
			ipt.objectMetric = &objectMertric{}
			rows := sqlmock.NewRows([]string{"counter_name", "counter_instance", "cntr_value", "counter_type"})
			for _, c := range tc.counters {
				rows.AddRow("Transactions/sec", c.instance, c.value, counterTypeBulkCount)
			}
			mock.ExpectQuery(regexp.QuoteMeta(sqlServerPerformanceCounters)).WillReturnRows(rows)

			ipt.getPerformanceCounters()

			require.NotNil(t, ipt.objectMetric.Transactions)
			require.Equal(t, tc.want, ipt.objectMetric.Transactions.LastValue)
			require.Len(t, ipt.collectCache, len(tc.counters))
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestInitDBParseErrorOmitsCredentials(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		host                 string
		connectionParameters string
		wantReason           string
	}{
		{
			name:                 "invalid connection parameter",
			host:                 "127.0.0.1:1433",
			connectionParameters: "encrypt=invalid",
			wantReason:           "invalid encrypt 'invalid'",
		},
		{
			name:       "invalid URL port",
			host:       "127.0.0.1:abc",
			wantReason: `invalid port ":abc" after host`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ipt := defaultInput()
			ipt.Host = tc.host
			ipt.User = "collector-user"
			ipt.Password = "test-secret@:/?#%"
			ipt.ConnectionParameters = tc.connectionParameters

			err := ipt.initDB()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.host)
			assert.Contains(t, err.Error(), tc.wantReason)
			assert.NotContains(t, err.Error(), ipt.User)
			assert.NotContains(t, err.Error(), ipt.Password)
			assert.NotContains(t, err.Error(), url.QueryEscape(ipt.Password))
			assert.NotContains(t, err.Error(), "sqlserver://")
		})
	}
}

func TestPausedInputDefersDatabaseConnection(t *testing.T) {
	for _, tc := range []struct {
		name   string
		paused bool
		resume bool
	}{
		{name: "stop while paused", paused: true},
		{name: "connect after resume", paused: true, resume: true},
		{name: "connect without pause"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			originalProtectMode := config.Cfg.ProtectMode
			config.Cfg.ProtectMode = false
			t.Cleanup(func() { config.Cfg.ProtectMode = originalProtectMode })
			listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			require.NoError(t, err)
			input := defaultInput()
			input.Host = listener.Addr().String()
			input.Timeout = "100ms"
			input.User = "test"
			input.Password = "test"
			input.Interval.Duration = 20 * time.Millisecond
			feeder := dkio.NewMockedFeeder()
			input.feeder = feeder
			if tc.paused {
				require.NoError(t, input.Pause())
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				input.Run()
			}()
			var connection net.Conn
			t.Cleanup(func() {
				input.Terminate()
				require.NoError(t, listener.Close())
				if connection != nil {
					require.NoError(t, connection.Close())
				}
				select {
				case <-done:
				case <-time.After(5 * time.Second):
					t.Error("input did not stop")
				}
			})
			if tc.paused {
				require.NoError(t, listener.SetDeadline(time.Now().Add(150*time.Millisecond)))
				connection, err = listener.Accept()
				require.Error(t, err, "paused input must not connect to the database")
			}
			if tc.resume {
				require.NoError(t, input.Resume())
			}
			if !tc.paused || tc.resume {
				require.NoError(t, listener.SetDeadline(time.Now().Add(5*time.Second)))
				connection, err = listener.Accept()
				require.NoError(t, err, "active input must start database initialization")
			} else {
				input.Terminate()
				select {
				case <-done:
					require.Empty(t, feeder.LastErrors())
					_, err := feeder.AnyPoints(10 * time.Millisecond)
					require.ErrorIs(t, err, dkio.ErrTimeout, "paused input must not report failure points")
				case <-time.After(time.Second):
					t.Fatal("paused input did not stop promptly")
				}
			}
		})
	}
}

func TestCon(t *testing.T) {
	n := Input{
		Host:     "10.100.64.109:1433",
		User:     "_",
		Password: "_",
	}
	if err := n.initDB(); err != nil {
		l.Error(err.Error())
		return
	}

	n.getMetric()
	for _, v := range n.collectCache {
		t.Log(v.LineProto())
	}
}

func TestServerTag(t *testing.T) {
	cases := []struct {
		name       string
		host       string
		tags       map[string]string
		server     string
		objectName string
	}{
		{
			name:       "default port with nil tags",
			host:       "db.example.com",
			server:     "db.example.com:1433",
			objectName: "db.example.com:1433",
		},
		{
			name:       "explicit connection port",
			host:       "127.0.0.1:11433",
			tags:       map[string]string{},
			server:     "127.0.0.1:11433",
			objectName: "127.0.0.1:11433",
		},
		{
			name:       "explicit empty server is preserved",
			host:       "127.0.0.1:11433",
			tags:       map[string]string{"server": ""},
			server:     "",
			objectName: "127.0.0.1:11433",
		},
		{
			name: "custom server through proxy",
			host: "127.0.0.1:11433",
			tags: map[string]string{
				"server": "db.example.com:1433",
				"host":   "db.example.com",
				"env":    "production",
			},
			server:     "db.example.com:1433",
			objectName: "127.0.0.1:11433",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ipt := defaultInput()
			ipt.Host = tc.host
			ipt.Tags = tc.tags
			ipt.init()

			// A reporting address must not change the connection target.
			assert.Equal(t, tc.host, ipt.Host)
			assert.Equal(t, tc.server, ipt.Tags["server"])

			row := &dbmStatementRow{
				querySignature: "query-signature",
				queryPlanHash:  "plan-hash",
			}
			ptsTime := time.Now()
			planKey := generatePlanCacheKey(row.querySignature, row.queryPlanHash)
			metrics := ipt.buildStatementPoints([]*dbmStatementRow{row}, ptsTime)
			require.Len(t, metrics, 1)
			assert.Equal(t, tc.server, metrics[0].GetTag("server"))

			// Preserve existing object identities when overriding the server tag.
			for _, instance := range []string{"", "sql-instance"} {
				ipt.databaseInstance = instance
				plans := ipt.buildAndFeedDatabasePlanObjects([]*statementRowWithPlan{{dbmStatementRow: row}}, ptsTime)
				require.Len(t, plans, 1)
				assert.Equal(t, tc.server, plans[0].GetTag("server"))
				expectedName := tc.objectName
				if instance != "" {
					expectedName += "-" + instance
				}
				assert.Equal(t, expectedName+"-"+planKey, plans[0].GetTag("name"))
			}

			if tc.name == "custom server through proxy" {
				assert.Equal(t, "127.0.0.1", ipt.Object.host)
				assert.Equal(t, "11433", ipt.Object.port)
				assert.Equal(t, "db.example.com", metrics[0].GetTag("host"))
				assert.Equal(t, "production", metrics[0].GetTag("env"))
			}
		})
	}
}

func TestFilterDBInstance(t *testing.T) {
	testCases := []struct {
		name              string
		tags              map[string]string
		dbFilter          []string
		expectedFilterOut bool
	}{
		{
			"filter out",
			map[string]string{
				"database_name": "db1",
				"some_tag":      "some_tag_val",
			},
			[]string{"db1", "db2", "db3"},
			true,
		},
		{
			"not filter out",
			map[string]string{
				"database_name": "db4",
				"hello":         "world",
			},
			[]string{"db1", "db2", "db3"},
			false,
		},
		{
			"database_name tag not present",
			map[string]string{
				"hello":       "world",
				"object_name": "Rebecca",
			},
			[]string{"db1", "db2", "db3"},
			false,
		},
		{
			"empty filter",
			map[string]string{
				"database_name": "db-1",
				"hello":         "world",
				"object_name":   "Rebecca",
			},
			[]string{},
			false,
		},
		{
			"blank database_name tag",
			map[string]string{
				"database_name": "",
			},
			[]string{},
			false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			n := Input{}
			n.DBFilter = tc.dbFilter
			n.initDBFilterMap()
			assert.Equal(t, tc.expectedFilterOut, n.filterOutDBName(tc.tags["database_name"]))
		})
	}
}

func Test_setHostTagIfNotLoopback(t *testing.T) {
	type args struct {
		tags      map[string]string
		ipAndPort string
	}
	tests := []struct {
		name     string
		args     args
		expected map[string]string
	}{
		{
			name: "loopback",
			args: args{
				tags:      map[string]string{},
				ipAndPort: "localhost:1234",
			},
			expected: map[string]string{},
		},
		{
			name: "loopback",
			args: args{
				tags:      map[string]string{},
				ipAndPort: "127.0.0.1:1234",
			},
			expected: map[string]string{},
		},
		{
			name: "normal",
			args: args{
				tags:      map[string]string{},
				ipAndPort: "192.168.1.1:1234",
			},
			expected: map[string]string{
				"host": "192.168.1.1",
			},
		},
		{
			name: "error not ip:port",
			args: args{
				tags:      map[string]string{},
				ipAndPort: "http://192.168.1.1:1234",
			},
			expected: map[string]string{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if host := getHostTagIfNotLoopback(tt.args.ipAndPort); host != "" {
				tt.args.tags["host"] = host
			}
			assert.Equal(t, tt.expected, tt.args.tags)
		})
	}
}

func TestPipeline(t *testing.T) {
	source := `sqlserver`

	t.Run("pl-sqlserver-logging", func(t *testing.T) {
		// sqlserver log examples
		logs := []string{
			`2020-01-01 00:00:01.00 spid28s     Server is listening on [ ::1 <ipv6> 1431] accept sockets 1.`,
			`2020-01-01 00:00:02.00 Server      Common language runtime (CLR) functionality initialized.`,
		}

		expected := []*point.Point{
			func() *point.Point {
				opts := point.CommonLoggingOptions()
				opts = append(opts, point.WithTime(time.Date(2020, 1, 1, 0, 0, 1, 0, time.UTC)))
				fields := map[string]any{
					`message`: logs[0],
					`msg`:     `Server is listening on [ ::1 <ipv6> 1431] accept sockets 1.`,
					`origin`:  `spid28s`,
					`status`:  `info`,
				}
				return point.NewPoint(source,
					point.NewKVs(fields),
					opts...)
			}(),

			func() *point.Point {
				opts := point.CommonLoggingOptions()
				opts = append(opts, point.WithTime(time.Date(2020, 1, 1, 0, 0, 2, 0, time.UTC)))
				fields := map[string]any{
					`message`: logs[1],
					`msg`:     `Common language runtime (CLR) functionality initialized.`,
					`origin`:  `Server`,
					`status`:  `info`,
				}
				return point.NewPoint(source,
					point.NewKVs(fields),
					opts...)
			}(),
		}

		pl, errs := platypus.NewScripts(
			map[string]string{
				"test.p": pScrpit,
			},
			lang.WithCat(point.Logging),
			lang.WithCache(),
			lang.WithPtWindow(),
			lang.WithAggBkt(func(point.Category, string, any) error { return nil }, nil),
			lang.WithNS(""),
		)

		if len(errs) > 0 {
			t.Fatal(errs)
		}

		if len(pl) == 0 {
			t.Fatal("no script")
		}

		p := pl["test.p"]

		for idx, ln := range logs {
			kvs := point.NewKVs(map[string]any{"message": ln})
			opt := point.DefaultLoggingOptions()
			pt := point.NewPoint(source, kvs, opt...)

			ptD := ptinput.PtWrap(point.Logging, pt)
			err := p.Run(ptD, nil, nil)
			assert.NoError(t, err)
			assert.False(t, ptD.Dropped())

			assert.Equal(t, expected[idx].MustLPPoint().String(), ptD.Point().MustLPPoint().String())
		}
	})
}
