// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package openfile

import (
	"os"
	"time"
)

func DidRotate(file *os.File, lastReadOffset int64) (bool, error) {
	current, err := OpenFile(file.Name(), false)
	if err != nil {
		return false, err
	}
	defer func() {
		_ = current.Close()
	}()

	fi1, err := current.Stat()
	if err != nil {
		return false, err
	}

	fi2, err := file.Stat()
	if err != nil {
		return true, nil //nolint:nilerr
	}

	recreated := !os.SameFile(fi1, fi2)
	truncated := fi1.Size() < lastReadOffset

	return recreated || truncated, nil
}

func FileIsActive(filename string, timeout time.Duration) bool {
	info, err := os.Stat(filename)
	if err != nil {
		return false
	}
	if 0 < timeout && timeout < time.Since(info.ModTime()) {
		return false
	}
	return true
}

func FileExists(filename string) bool {
	info, err := os.Stat(filename)
	if err != nil {
		return false
	}
	return !info.IsDir()
}
