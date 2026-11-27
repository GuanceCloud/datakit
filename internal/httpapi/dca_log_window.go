// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package httpapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
)

var errLogFileChanged = errors.New("log file has changed; reload the log view")

type logFileToken struct {
	Length int    `json:"n"`
	Hash   string `json:"h"`
}
type logPage struct {
	Protocol string  `json:"protocol"`
	Kind     string  `json:"kind"`
	Text     string  `json:"text"`
	File     string  `json:"file"`
	Start    int64   `json:"start"`
	End      int64   `json:"end"`
	Offsets  []int64 `json:"offsets"`
	HasMore  bool    `json:"hasMore"`
	Limited  bool    `json:"limited"`
}
type agentLogChunk struct {
	Protocol string `json:"protocol"`
	Kind     string `json:"kind"`
	Start    int64  `json:"start"`
	Data     []byte `json:"data"`
}

func logFileHash(file *os.File, length int) (string, error) {
	identity, err := logFileIdentity(file)
	if err != nil {
		return "", err
	}
	data := make([]byte, length)
	if _, err := file.ReadAt(data, 0); err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	h := sha256.New()
	if _, err := h.Write([]byte(file.Name())); err != nil {
		return "", err
	}
	// The path and prefix alone cannot distinguish an empty file or a rotated
	// replacement with the same initial records. Identity stays stable on append.
	if _, err := h.Write([]byte("\x00" + identity + "\x00")); err != nil {
		return "", err
	}
	if _, err := h.Write(data); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
func identifyLogFile(file *os.File, size int64, token string) (string, error) {
	identity := logFileToken{Length: int(min(size, 256))}
	if token != "" {
		if len(token) > 256 {
			return "", errLogFileChanged
		}
		raw, err := base64.RawURLEncoding.DecodeString(token)
		if err != nil || json.Unmarshal(raw, &identity) != nil || identity.Length < 0 || identity.Length > 256 || int64(identity.Length) > size {
			return "", errLogFileChanged
		}
		hash, err := logFileHash(file, identity.Length)
		if err != nil {
			return "", err
		}
		if identity.Hash != hash {
			return "", errLogFileChanged
		}
		return token, nil
	}
	hash, err := logFileHash(file, identity.Length)
	if err != nil {
		return "", err
	}
	identity.Hash = hash
	raw, err := json.Marshal(identity)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// Read a bounded snapshot ending at a complete-line boundary. The returned
// offsets refer to original bytes, so redaction cannot shift pagination.
func readLogPage(file *os.File, limit int, before *int64, token string) (*logPage, error) {
	if limit < 1 || limit > ws.MaxLogPageLines {
		return nil, fmt.Errorf("limit must be between 1 and %d", ws.MaxLogPageLines)
	}
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	identity, err := identifyLogFile(file, info.Size(), token)
	if err != nil {
		return nil, err
	}
	end := info.Size()
	if before != nil {
		if token == "" || *before < 0 || *before > end {
			return nil, errLogFileChanged
		}
		end = *before
		if end > 0 {
			b := []byte{0}
			if _, err := file.ReadAt(b, end-1); err != nil {
				return nil, err
			}
			if b[0] != '\n' {
				return nil, errLogFileChanged
			}
		}
	}
	start := max(int64(0), end-ws.MaxLogPageBytes)
	readStart := max(int64(0), start-1)
	data := make([]byte, end-readStart)
	n, err := file.ReadAt(data, readStart)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if n != len(data) {
		return nil, errLogFileChanged
	}
	if start > 0 {
		if data[0] == '\n' {
			data = data[1:]
		} else {
			idx := bytes.IndexByte(data[1:], '\n')
			if idx < 0 {
				return nil, fmt.Errorf("log record exceeds the 4 MiB page read limit")
			}
			start += int64(idx + 1)
			data = data[idx+2:]
		}
	}
	// An incomplete final record belongs to the following live stream.
	if len(data) > 0 && data[len(data)-1] != '\n' {
		last := bytes.LastIndexByte(data, '\n')
		data = data[:last+1]
	}
	end = start + int64(len(data))
	count := 0
	for i := len(data) - 2; i >= 0; i-- {
		if data[i] == '\n' {
			count++
			if count == limit {
				start += int64(i + 1)
				data = data[i+1:]
				break
			}
		}
	}
	offsets := []int64{}
	position := start
	for i, b := range data {
		if b == '\n' {
			offsets = append(offsets, position)
			position = start + int64(i+1)
		}
	}
	return &logPage{Protocol: "dca-log-v1", Kind: "page", Text: string(data), File: identity, Start: start, End: end, Offsets: offsets, HasMore: start > 0, Limited: start > 0 && len(offsets) < limit}, nil
}
