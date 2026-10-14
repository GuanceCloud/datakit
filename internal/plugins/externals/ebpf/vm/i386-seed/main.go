// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package main

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

func main() {
	if err := seedEntropy(); err != nil {
		fmt.Fprintln(os.Stderr, "seed guest entropy:", err)
		os.Exit(1)
	}
}

func seedEntropy() error {
	b, err := os.ReadFile("/entropy")
	if err != nil {
		return err
	}
	if len(b) != 32 {
		return fmt.Errorf("entropy contains %d bytes, expected 32", len(b))
	}
	var seed struct {
		Bits   int32
		Length int32
		Data   [32]byte
	}
	seed.Bits = 256
	seed.Length = 32
	copy(seed.Data[:], b)
	f, err := os.OpenFile("/dev/random", os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), 0x40085203, uintptr(unsafe.Pointer(&seed)))
	closeErr := f.Close()
	if errno != 0 {
		return errno
	}
	return closeErr
}
