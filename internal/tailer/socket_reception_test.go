// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2026-present Guance, Inc.

package tailer

import (
	"encoding/binary"
	"io"
	"net"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
)

func TestSocketTCPTailOnEOF(t *testing.T) {
	for _, tc := range []struct {
		name, wire string
		opts       []Option
		want       []string
	}{
		{name: "unterminated", wire: "one\ntwo", want: []string{"one", "two"}},
		{
			name: "unterminated UTF-16LE",
			wire: string(utf16LogBytes(binary.LittleEndian, "one\n尾行")),
			opts: []Option{WithCharacterEncoding("utf-16le")},
			want: []string{"one", "尾行"},
		},
		{name: "terminated", wire: "one\ntwo\n", want: []string{"one", "two"}},
		{name: "multiline", wire: "START\ntwo", opts: []Option{EnableMultiline(true), WithMultilinePattern("^START")}, want: []string{"START\ntwo"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sink := dkio.NewMockedFeeder()
			opts := append(tc.opts, WithSockets([]string{"tcp4://127.0.0.1:0"}), WithFeeder(sink))
			sk, err := NewSocketLogging(opts...)
			require.NoError(t, err)
			sk.Start()
			t.Cleanup(sk.Close)
			addr := sk.servers[0].(*tcpServer).listener.Addr().(*net.TCPAddr)
			conn, err := net.DialTCP("tcp4", nil, addr)
			require.NoError(t, err)
			t.Cleanup(func() { _ = conn.Close() })
			_, err = io.WriteString(conn, tc.wire)
			require.NoError(t, err)
			require.NoError(t, conn.CloseWrite())
			require.NoError(t, conn.SetReadDeadline(time.Now().Add(2*time.Second)))
			_, err = conn.Read(make([]byte, 1))
			require.ErrorIs(t, err, io.EOF)

			pts, err := sink.NPoints(len(tc.want), time.Second)
			require.NoError(t, err)
			require.Len(t, pts, len(tc.want))
			for i, want := range tc.want {
				require.Equal(t, want, pts[i].Get("message"))
				require.Equal(t, "127.0.0.1", pts[i].GetTag(collectorSourceIPTag))
			}
		})
	}
}

func TestSocketUDPMultilineSourceChange(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("uses two addresses in Linux's loopback range")
	}
	sink := dkio.NewMockedFeeder()
	sk, err := NewSocketLogging(WithSockets([]string{"udp4://127.0.0.1:0"}), WithFeeder(sink),
		EnableMultiline(true), WithMultilinePattern("^START"))
	require.NoError(t, err)
	sk.Start()
	t.Cleanup(sk.Close)
	addr := sk.servers[0].(*udpServer).conn.LocalAddr().(*net.UDPAddr)

	send := func(ip, text string) {
		conn, err := net.DialUDP("udp4", &net.UDPAddr{IP: net.ParseIP(ip)}, addr)
		require.NoError(t, err)
		defer conn.Close()
		_, err = io.WriteString(conn, text)
		require.NoError(t, err)
	}

	send("127.0.0.1", "START-A")
	send("127.0.0.1", "from-A")
	send("127.0.0.2", "B-001")
	pts, err := sink.NPoints(2, 2*time.Second)
	require.NoError(t, err)
	require.Len(t, pts, 2)
	require.Equal(t, "START-A\nfrom-A", pts[0].Get("message"))
	require.Equal(t, "127.0.0.1", pts[0].GetTag(collectorSourceIPTag))
	require.Equal(t, "B-001", pts[1].Get("message"))
	require.Equal(t, "127.0.0.2", pts[1].GetTag(collectorSourceIPTag))
}
