// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package oceanbase

import (
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/config"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/external"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/util"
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

func TestObfuscateSQL(t *testing.T) {
	cases := []struct {
		name string
		sql  string
		want string
	}{
		{
			name: "obfuscate_sql",
			sql: `select * 
			from t1 
			where a=1`,
			want: "select * from t1 where a = ?",
		},
		{
			name: "obfuscate_sql_with_comment",
			sql: `
			select * 
			from t1
			-- comment
			where a=1
			`,
			want: "select * from t1 where a = ?",
		},
	}

	for _, tc := range cases {
		assert.Equal(t, tc.want, util.ObfuscateSQL(tc.sql))
	}
}

func TestOBVersionGreaterOrEqualThan(t *testing.T) {
	cases := []struct {
		name      string
		version   string
		target    string
		wantMatch bool
	}{
		{
			name:      "v4 matches",
			version:   "4.2.1.11",
			target:    "4.0.0",
			wantMatch: true,
		},
		{
			name:      "v3 does not match",
			version:   "3.2.4.3",
			target:    "4.0.0",
			wantMatch: false,
		},
		{
			name:      "empty version",
			version:   "",
			target:    "4.0.0",
			wantMatch: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ipt := &Input{obVersion: tc.version}
			assert.Equal(t, tc.wantMatch, ipt.isOBVersionGreaterOrEqualThan(tc.target))
		})
	}
}

func TestVersionedSQL(t *testing.T) {
	v3 := &Input{obVersion: "3.2.4.3"}
	assert.Equal(t, sqlTenantNamesV3, v3.tenantNamesSQL())
	assert.Equal(t, SQLPlanCacheV3, v3.planCacheSQL())
	assert.Equal(t, SQLClogV3, v3.clogSQL())

	v4 := &Input{obVersion: "4.2.1.11"}
	assert.Equal(t, sqlTenantNamesV4, v4.tenantNamesSQL())
	assert.Equal(t, SQLPlanCacheV4, v4.planCacheSQL())
	assert.Equal(t, SQLClogV4, v4.clogSQL())
}
