// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package postgresql

import (
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/config"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
)

func TestPausedInputDefersDatabaseConnection(t *testing.T) {
	for _, resume := range []bool{false, true} {
		t.Run(map[bool]string{false: "stop while paused", true: "connect after resume"}[resume], func(t *testing.T) {
			originalProtectMode := config.Cfg.ProtectMode
			config.Cfg.ProtectMode = false
			t.Cleanup(func() { config.Cfg.ProtectMode = originalProtectMode })
			listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			require.NoError(t, err)
			service := &SQLService{}
			input := NewInput(service)
			input.Address = "postgres://test@" + listener.Addr().String() + "/postgres?sslmode=disable"
			input.Timeout.Duration = 100 * time.Millisecond
			input.Interval.Duration = 20 * time.Millisecond
			feeder := dkio.NewMockedFeeder()
			input.feeder = feeder
			require.NoError(t, input.Pause())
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
					service.Stop()
				case <-time.After(5 * time.Second):
					t.Error("input did not stop")
				}
			})
			require.NoError(t, listener.SetDeadline(time.Now().Add(150*time.Millisecond)))
			connection, err = listener.Accept()
			require.Error(t, err, "paused input must not connect to the database")
			if resume {
				require.NoError(t, input.Resume())
				require.NoError(t, listener.SetDeadline(time.Now().Add(5*time.Second)))
				connection, err = listener.Accept()
				require.NoError(t, err, "resumed input must start database initialization")
			} else {
				input.Terminate()
				select {
				case <-done:
					require.Empty(t, feeder.LastErrors())
				case <-time.After(time.Second):
					t.Fatal("paused input did not stop promptly")
				}
			}
		})
	}
}
