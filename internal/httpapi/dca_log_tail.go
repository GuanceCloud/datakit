// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package httpapi

import (
	"bytes"
	"io"
	"os"
)

// Read the preceding byte as well: the window may already start at a line boundary.
func seekCompleteLogTail(file *os.File, size, window int64) error {
	start := size - window
	if start <= 0 {
		_, err := file.Seek(0, io.SeekStart)
		return err
	}
	data := make([]byte, window+1)
	n, err := file.ReadAt(data, start-1)
	if err != nil && err != io.EOF {
		return err
	}
	if n > 0 && data[0] != '\n' {
		if end := bytes.IndexByte(data[1:n], '\n'); end >= 0 {
			start += int64(end + 1)
		} else {
			start = size
		}
	}
	_, err = file.Seek(start, io.SeekStart)
	return err
}
