// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package oracle

import (
	"database/sql"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/config"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/external"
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
			address, ok := listener.Addr().(*net.TCPAddr)
			require.True(t, ok)
			input.Host, input.Port = "127.0.0.1", address.Port
			input.Service = "test"
			input.Timeout = "1s"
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

func TestNeedElectionFlag(t *testing.T) {
	type args struct {
		name string
	}
	tests := []struct {
		name string
		args args
		want bool
	}{
		{
			name: "check_election",
			args: args{name: inputName},
			want: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := external.NeedElectionFlag(tt.args.name); got != tt.want {
				t.Errorf("NeedElectionFlag() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestParseResourceLimitValue(t *testing.T) {
	tests := []struct {
		name  string
		value sql.NullString
		want  int64
		ok    bool
	}{
		{
			name:  "numeric value with leading spaces",
			value: sql.NullString{String: "       472", Valid: true},
			want:  472,
			ok:    true,
		},
		{
			name:  "unlimited value",
			value: sql.NullString{String: " UNLIMITED", Valid: true},
			ok:    false,
		},
		{
			name:  "null value",
			value: sql.NullString{},
			ok:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parseResourceLimitValue(tt.value)
			if ok != tt.ok {
				t.Fatalf("parseResourceLimitValue() ok = %v, want %v", ok, tt.ok)
			}
			if got != tt.want {
				t.Fatalf("parseResourceLimitValue() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestOracleCollectorSQLCacheConcurrent(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	mock.MatchExpectationsInOrder(false)
	t.Cleanup(func() {
		// Concurrent queries can leave multiple pooled connections to close.
		for i := 0; i < db.Stats().OpenConnections; i++ {
			mock.ExpectClose()
		}
		require.NoError(t, db.Close())
	})
	ipt := &Input{
		db:              sqlx.NewDb(db, "sqlmock"),
		feeder:          dkio.NewMockedFeeder(),
		timeoutDuration: time.Second,
	}

	// Exercise concurrent cache writes on the first collection and reads on the next.
	for i := 0; i < 2; i++ {
		mock.ExpectQuery(SQLTableSpace).WillDelayFor(time.Millisecond).
			WillReturnRows(sqlmock.NewRows([]string{"TABLESPACE_NAME"}))
		mock.ExpectQuery(SQLProcess).WillDelayFor(time.Millisecond).
			WillReturnRows(sqlmock.NewRows([]string{"PROGRAM"}))
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			ipt.collectOracleTableSpace(time.Now())
		}()
		go func() {
			defer wg.Done()
			<-start
			ipt.collectOracleProcess(time.Now())
		}()
		close(start)
		wg.Wait()
		require.NoError(t, mock.ExpectationsWereMet())
		require.Equal(t, SQLTableSpace, ipt.tablespaceSQL)
		require.Equal(t, SQLProcess, ipt.processSQL)
	}
}
