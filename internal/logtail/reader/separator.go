// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2026-present Guance, Inc.

package reader

// LineSeparator describes the encoding of LF in the bytes being read.
// Its zero value uses a single byte LF.
type LineSeparator string

const (
	LineFeed  LineSeparator = ""
	utf16LELF LineSeparator = "\n\x00"
	utf16BELF LineSeparator = "\x00\n"
)

func LineSeparatorForEncoding(encoding string) LineSeparator {
	switch encoding {
	case "utf-16le":
		return utf16LELF
	case "utf-16be":
		return utf16BELF
	default:
		return LineFeed
	}
}

// Width is the size of a separator in the original input bytes.
func (s LineSeparator) Width() int {
	return max(1, len(s))
}

func (s LineSeparator) Split(data []byte) [][]byte {
	if s == LineFeed {
		return SplitLines(data)
	}

	var lines [][]byte
	start := 0
	for i := 0; i+1 < len(data); i += 2 {
		if data[i] == s[0] && data[i+1] == s[1] {
			lines = append(lines, data[start:i])
			start = i + 2
		}
	}
	return append(lines, data[start:])
}

// completeUTF16Prefix keeps an unfinished code unit or surrogate pair buffered
// when a long physical line needs to be split.
func (s LineSeparator) completeUTF16Prefix(data []byte) int {
	end := len(data) &^ 1
	if end >= 2 {
		highByte := data[end-2]
		if s == utf16LELF {
			highByte = data[end-1]
		}
		if highByte&0xfc == 0xd8 {
			end -= 2
		}
	}
	return end
}
