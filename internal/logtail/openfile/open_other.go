// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build !windows
// +build !windows

// Package openfile wrap process file state on systems
package openfile

import (
	"os"
	"syscall"
)

func OpenFile(path string, nonblocking bool) (*os.File, error) {
	flag := os.O_RDONLY
	if nonblocking {
		// A sidecar glob can match a FIFO with no writer.
		flag |= syscall.O_NONBLOCK
	}
	perm := os.FileMode(0)
	return os.OpenFile(path, flag, perm) //nolint:gosec
}
