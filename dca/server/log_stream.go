// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package server

import (
	"bytes"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/sensitive"
)

const maxLogLineBytes = 2 << 20

type logStreamError struct{ code, message string }

func (e *logStreamError) Error() string { return e.message }

type logStreamFrame struct {
	Protocol string  `json:"protocol"`
	Kind     string  `json:"kind"`
	Text     string  `json:"text,omitempty"`
	Code     string  `json:"code,omitempty"`
	File     string  `json:"file,omitempty"`
	Start    int64   `json:"start,omitempty"`
	End      int64   `json:"end,omitempty"`
	Offsets  []int64 `json:"offsets,omitempty"`
	HasMore  bool    `json:"hasMore,omitempty"`
	Limited  bool    `json:"limited,omitempty"`
}

// The agent transmits byte blocks. Redact only after joining a complete line:
// a UTF-8 character or credential can span multiple WebSocket messages.
type logLineFramer struct{ pending []byte }

func (f *logLineFramer) push(data []byte) (string, error) {
	last := bytes.LastIndexByte(data, '\n')
	if last < 0 {
		if len(f.pending)+len(data) > maxLogLineBytes {
			return "", &logStreamError{code: "log.line.too.large", message: "log line exceeds 2 MiB"}
		}
		f.pending = append(f.pending, data...)
		return "", nil
	}
	complete := append(f.pending, data[:last+1]...)
	for _, line := range bytes.Split(complete, []byte{'\n'}) {
		if len(line) > maxLogLineBytes {
			return "", &logStreamError{code: "log.line.too.large", message: "log line exceeds 2 MiB"}
		}
	}
	f.pending = append([]byte(nil), data[last+1:]...)
	return sensitive.RedactLogString(string(complete)), nil
}

// Offset positions are measured on original UTF-8 bytes before masking.
func (f *logLineFramer) pushAt(data []byte, start int64) (string, []int64, error) {
	base := start - int64(len(f.pending))
	combined := append(append([]byte(nil), f.pending...), data...)
	offsets := []int64{}
	position := base
	for i, b := range combined {
		if b == '\n' {
			offsets = append(offsets, position)
			position = base + int64(i+1)
		}
	}
	text, err := f.push(data)
	return text, offsets, err
}
