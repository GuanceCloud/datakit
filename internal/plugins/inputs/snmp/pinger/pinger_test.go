// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package pinger

import (
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// This opt-in test needs permission to open ICMP sockets, including on loopback.
func TestRunPingLoopback(t *testing.T) {
	if os.Getenv("SNMP_PING_INTEGRATION") != "1" {
		t.Skip("set SNMP_PING_INTEGRATION=1 to test real ICMP sockets")
	}
	p, err := New(Config{
		Count: 2, Interval: 10 * time.Millisecond, Timeout: time.Second,
		UseRawSocket: runtime.GOOS == "windows",
	})
	require.NoError(t, err)
	for _, host := range []string{"127.0.0.1", "::1"} {
		t.Run(host, func(t *testing.T) {
			t.Parallel()
			result, err := p.Ping(host)
			require.NoError(t, err)
			require.True(t, result.CanConnect)
			require.Zero(t, result.PacketLoss)
			require.Positive(t, result.AvgRtt)
		})
	}
}

func TestInvalidConfig(t *testing.T) {
	for _, cfg := range []Config{
		{},
		{Count: -1, Interval: time.Millisecond, Timeout: time.Second},
		{Count: 2, Interval: -time.Millisecond, Timeout: time.Second},
		{Count: 2, Interval: time.Millisecond, Timeout: -time.Second},
	} {
		_, err := New(cfg)
		require.Error(t, err)
	}
}

func TestInvalidTarget(t *testing.T) {
	p, err := New(Config{Count: 2, Interval: time.Millisecond, Timeout: time.Second})
	require.NoError(t, err)
	for _, host := range []string{"", "example.invalid", "127.0.0.1; echo test"} {
		result, err := p.Ping(host)
		require.ErrorContains(t, err, "invalid ping IP address")
		require.Nil(t, result)
	}
}
