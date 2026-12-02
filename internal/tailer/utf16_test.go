// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2026-present Guance, Inc.

package tailer

import (
	"encoding/binary"
	"net"
	"path/filepath"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/stretchr/testify/require"

	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
)

func utf16LogBytes(order binary.ByteOrder, text string) []byte {
	units := utf16.Encode([]rune(text))
	data := make([]byte, len(units)*2)
	for i, unit := range units {
		order.PutUint16(data[i*2:], unit)
	}
	return data
}

func TestSingleUTF16ResumeOffset(t *testing.T) {
	path := filepath.Join(t.TempDir(), "utf16.log")
	first := utf16LogBytes(binary.LittleEndian, "A1\n")
	pending := utf16LogBytes(binary.LittleEndian, "START\nhalf")
	appendTo(t, path, string(first)+string(pending))

	sink := newCountingFeeder()
	s, err := NewTailerSingle(path, WithFromBeginning(true), WithFeeder(sink), WithCharacterEncoding("utf-16le"),
		EnableMultiline(true), WithMultilinePattern("^START"))
	require.NoError(t, err)
	defer s.closeFile()

	require.NoError(t, s.readOnce())
	_, messages := sink.snapshot()
	require.Equal(t, []string{"A1"}, messages)
	require.EqualValues(t, len(first)+len(pending), s.offset)
	require.EqualValues(t, len(first), s.resumeOffset())

	appendTo(t, path, string(utf16LogBytes(binary.LittleEndian, "-line\n")))
	s.handleContextCancellation()
	_, messages = sink.snapshot()
	require.Equal(t, []string{"A1", "START\nhalf-line"}, messages)
	require.Equal(t, s.offset, s.resumeOffset())
}

func TestSingleUTF16TailsFromCompleteCodeUnit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "utf16.log")
	old := utf16LogBytes(binary.BigEndian, "old\n")
	next := utf16LogBytes(binary.BigEndian, "new\n")
	appendTo(t, path, string(old)+string(next[:1]))

	sink := newCountingFeeder()
	s, err := NewTailerSingle(path, WithFileSizeThreshold(1), WithFeeder(sink), WithCharacterEncoding("utf-16be"))
	require.NoError(t, err)
	defer s.closeFile()

	require.EqualValues(t, len(old), s.offset)
	appendTo(t, path, string(next[1:]))
	require.NoError(t, s.readOnce())
	_, messages := sink.snapshot()
	require.Equal(t, []string{"new"}, messages)
}

func TestSocketUTF16(t *testing.T) {
	for _, tc := range []struct {
		network, encoding string
		order             binary.ByteOrder
	}{
		{"tcp", "utf-16le", binary.LittleEndian},
		{"udp", "utf-16be", binary.BigEndian},
	} {
		t.Run(tc.network, func(t *testing.T) {
			sink := dkio.NewMockedFeeder()
			sk, err := NewSocketLogging(WithSockets([]string{tc.network + "://127.0.0.1:0"}),
				WithFeeder(sink), WithCharacterEncoding(tc.encoding))
			require.NoError(t, err)
			sk.Start()
			defer sk.Close()
			var addr net.Addr
			switch srv := sk.servers[0].(type) {
			case *tcpServer:
				addr = srv.listener.Addr()
			case *udpServer:
				addr = srv.conn.LocalAddr()
			}
			conn, err := net.Dial(tc.network, addr.String())
			require.NoError(t, err)
			defer conn.Close()
			data := utf16LogBytes(tc.order, "A1\nB2\n")
			_, err = conn.Write(data)
			require.NoError(t, err)

			points, err := sink.NPoints(2, 2*time.Second)
			require.NoError(t, err)
			require.Len(t, points, 2)
			require.Equal(t, "A1", points[0].Get("message"))
			require.Equal(t, "B2", points[1].Get("message"))
		})
	}
}
