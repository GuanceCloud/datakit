//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package offset

import (
	"context"
	"net"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestTCPReferenceChangeCannotAdvanceCorrectOffset(t *testing.T) {
	before := &unix.TCPInfo{Rtt: 28, Rttvar: 15, Segs_in: 2, Segs_out: 3}
	after := &unix.TCPInfo{Rtt: 29, Rttvar: 15, Segs_in: 2, Segs_out: 3}
	status := newGuessStatus()
	status.offset_tcp_sk_srtt_us, status.rtt = 1672, 28
	check := OffsetCheck{tcpSkSrttUsOk: 2}
	conn := Conninfo{Rtt: 29}
	control, controlCheck := status, check
	require.False(t, tryGuess(&control, &controlCheck, &conn, GUESS_TCP_SK_SRTT_US))
	require.Equal(t, uint64(1676), control.offset_tcp_sk_srtt_us, "unbracketed snapshots reproduce the original false rejection")
	require.False(t, tryGuessTCP(&status, &check, &conn, GUESS_TCP_SK_SRTT_US, before, after))
	require.Equal(t, uint64(1672), status.offset_tcp_sk_srtt_us)
	require.Equal(t, uint64(2), check.tcpSkSrttUsOk, "a changing reference cannot invalidate prior confirmations")
	// With a stable reference, a genuinely wrong candidate must still move.
	require.False(t, tryGuessTCP(&status, &check, &conn, GUESS_TCP_SK_SRTT_US, after, after))
	require.Equal(t, uint64(1676), status.offset_tcp_sk_srtt_us)
	require.Zero(t, check.tcpSkSrttUsOk)
	status.offset_tcp_sk_srtt_us, status.rtt = 1672, 29
	require.True(t, tryGuessTCP(&status, &check, &conn, GUESS_TCP_SK_SRTT_US, after, after))
	require.Equal(t, uint64(1672), status.offset_tcp_sk_srtt_us)
	require.Equal(t, uint64(1), check.tcpSkSrttUsOk)
}

func TestTCPGuessTrafficSeparatesInboundFromDelivered(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	port, err := runTCPServer(ctx, "tcp4", "127.0.0.2", true)
	require.NoError(t, err)
	for exchanges := 1; exchanges <= 4; exchanges++ {
		conn, err := net.DialTCP("tcp4", nil, &net.TCPAddr{IP: net.ParseIP("127.0.0.2"), Port: int(port)})
		require.NoError(t, err)
		require.NoError(t, exerciseTCPGuess(conn, exchanges))
		file, err := conn.File()
		require.NoError(t, err)
		info, err := unix.GetsockoptTCPInfo(int(file.Fd()), unix.SOL_TCP, unix.TCP_INFO)
		require.NoError(t, err)
		require.NoError(t, file.Close())
		require.NoError(t, conn.Close())
		require.Greater(t, info.Segs_in, info.Delivered, "greeting/echo must reject the delivered field as segs_in")
		// The reported native false candidate contains delivered, not segs_in.
		status := newGuessStatus()
		status.offset_tcp_segs_in = 1684
		status.segs_in = info.Delivered
		check := OffsetCheck{}
		require.False(t, tryGuessTCP(&status, &check, &Conninfo{SegsIn: info.Segs_in}, GUESS_TCP_SEGS_IN, info, info))
		require.Equal(t, uint64(1688), status.offset_tcp_segs_in, "exchanges=%d", exchanges)
	}
}

func TestAmbiguousSegmentCountersDoNotAdvanceCandidates(t *testing.T) {
	for _, which := range []int{GUESS_TCP_SEGS_IN, GUESS_TCP_SEGS_OUT} {
		info := &unix.TCPInfo{Segs_in: 5, Segs_out: 5, Delivered: 2}
		status := newGuessStatus()
		status.offset_tcp_segs_in, status.offset_tcp_segs_out = 1736, 1536
		status.segs_in, status.segs_out = 5, 5
		check := OffsetCheck{tcpSegsInOK: 2, tcpSegsOutOK: 2}
		require.False(t, tryGuessTCP(&status, &check, &Conninfo{SegsIn: 5, SegsOut: 5}, which, info, info))
		require.Equal(t, uint64(1736), status.offset_tcp_segs_in)
		require.Equal(t, uint64(1536), status.offset_tcp_segs_out)
		require.Equal(t, uint64(2), check.tcpSegsInOK)
		require.Equal(t, uint64(2), check.tcpSegsOutOK)
	}
}

// Ambiguous reference counters cannot confirm a match, but a stable mismatch
// still rules out the candidate. Waiting on that mismatch can stall discovery.
func TestMismatchedSegmentCandidateAdvancesDespiteReferenceAliases(t *testing.T) {
	for _, tc := range []struct {
		name  string
		which int
		info  unix.TCPInfo
	}{
		{"in_equals_out_receive", GUESS_TCP_SEGS_IN, unix.TCPInfo{Segs_in: 5, Segs_out: 5, Delivered: 2}},
		{"in_equals_out_send", GUESS_TCP_SEGS_OUT, unix.TCPInfo{Segs_in: 5, Segs_out: 5, Delivered: 2}},
		{"receive_equals_delivered", GUESS_TCP_SEGS_IN, unix.TCPInfo{Segs_in: 5, Segs_out: 3, Delivered: 5}},
		{"send_equals_delivered", GUESS_TCP_SEGS_OUT, unix.TCPInfo{Segs_in: 3, Segs_out: 5, Delivered: 5}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status := newGuessStatus()
			status.offset_tcp_segs_in, status.offset_tcp_segs_out = 1684, 1536
			status.segs_in, status.segs_out = 1, 1
			check := OffsetCheck{tcpSegsInOK: 2, tcpSegsOutOK: 2}
			conn := Conninfo{SegsIn: tc.info.Segs_in, SegsOut: tc.info.Segs_out}
			require.False(t, tryGuessTCP(&status, &check, &conn, tc.which, &tc.info, &tc.info))
			if tc.which == GUESS_TCP_SEGS_IN {
				require.Equal(t, uint64(1688), status.offset_tcp_segs_in)
				require.Zero(t, check.tcpSegsInOK)
			} else {
				require.Equal(t, uint64(1540), status.offset_tcp_segs_out)
				require.Zero(t, check.tcpSegsOutOK)
			}
		})
	}
}

func TestDeliveredReferenceChangeCannotConfirmOffset(t *testing.T) {
	before := unix.TCPInfo{Segs_in: 5, Segs_out: 3, Delivered: 2}
	after := before
	after.Delivered = 5
	status := newGuessStatus()
	status.offset_tcp_segs_in, status.segs_in = 1736, 5
	check := OffsetCheck{tcpSegsInOK: 2}
	require.False(t, tryGuessTCP(&status, &check, &Conninfo{SegsIn: 5}, GUESS_TCP_SEGS_IN, &before, &after))
	require.Equal(t, uint64(1736), status.offset_tcp_segs_in)
	require.Equal(t, uint64(2), check.tcpSegsInOK, "a changing disambiguation reference cannot confirm a candidate")
}
