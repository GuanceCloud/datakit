// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package sqlserver

import (
	"net"
	"testing"
	"time"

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
