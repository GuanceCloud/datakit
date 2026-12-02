// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2026-present Guance, Inc.

package reader

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
	"unicode/utf16"

	"github.com/stretchr/testify/require"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/encoding"
)

func TestUTF16Reader(t *testing.T) {
	for _, tc := range []struct {
		encoding string
		order    binary.ByteOrder
	}{
		{"utf-16le", binary.LittleEndian},
		{"utf-16be", binary.BigEndian},
	} {
		t.Run(tc.encoding, func(t *testing.T) {
			sep := LineSeparatorForEncoding(tc.encoding)
			order := tc.order
			decoder, err := encoding.NewDecoder(tc.encoding)
			require.NoError(t, err)
			for _, tc := range []struct {
				name, text       string
				bufSize, maxLine int
				want             []string
				pending          int
			}{
				// The first four code units contain unaligned LF byte pairs in
				// both byte orders. The next real LF crosses a three-byte read.
				{"aligned newline", "\u0a41\u4200\u4100\u0a42\nB\nC", 3, 32, []string{"\u0a41\u4200\u4100\u0a42", "B"}, 2},
				{"long line", "A😀\n", 5, 3, []string{"A", "😀"}, 0},
			} {
				t.Run(tc.name, func(t *testing.T) {
					units := utf16.Encode([]rune(tc.text))
					data := make([]byte, len(units)*2)
					for i, unit := range units {
						order.PutUint16(data[i*2:], unit)
					}
					r := NewReader(bytes.NewReader(data), WithLineSeparator(sep), WithBufSize(tc.bufSize), WithMaxLineLength(tc.maxLine))
					var got []string
					read := 0
					for {
						lines, n, err := r.ReadLines()
						read += n
						if errors.Is(err, ErrReadEmpty) {
							break
						}
						require.NoError(t, err)
						for _, line := range lines {
							if len(line) == 0 {
								continue
							}
							text, err := decoder.Bytes(line)
							require.NoError(t, err)
							got = append(got, string(text))
						}
					}
					require.Equal(t, len(data), read)
					require.Equal(t, tc.pending, r.PendingBytes())
					require.Equal(t, tc.want, got)
				})
			}
		})
	}
}
