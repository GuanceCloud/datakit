//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

type lookupAttr struct {
	fd, pad           uint32
	key, value, flags uint64
}

func main() {
	next := flag.String("next", "", "exec target for the isolated metadata test")
	mode := flag.String("mode", "verify", "verify GoID or benchmark scheduling")
	loops := flag.Int("loops", 128, "iterations per goroutine")
	workers := flag.Int("workers", 32, "concurrent goroutines")
	hold := flag.Bool("hold", false, "keep process alive until stdin closes after verification")
	flag.Parse()
	runtime.GOMAXPROCS(4)
	fmt.Fprintln(os.Stdout, "GOID_READY")
	input := bufio.NewReader(os.Stdin)
	if _, err := input.ReadString('\n'); err != nil {
		panic(err)
	}
	if *mode == "exec" {
		if *next == "" {
			panic("missing exec target")
		}
		if err := unix.Exec(*next, []string{*next, "-mode=bench", "-loops=1", "-workers=1"}, os.Environ()); err != nil {
			panic(err)
		}
	}
	var failures, checks, firstExpected, firstActual, firstErrno atomic.Uint64
	var wg sync.WaitGroup
	start := time.Now()
	var before, after unix.Rusage
	if err := unix.Getrusage(unix.RUSAGE_SELF, &before); err != nil {
		panic(err)
	}
	for n := 0; n < *workers; n++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var expected uint64
			if *mode == "verify" || *mode == "rawverify" || *mode == "cgoverify" {
				runtime.LockOSThread()
				defer runtime.UnlockOSThread()
				var stack [96]byte
				n := runtime.Stack(stack[:], false)
				text := string(stack[:n])
				end := 10
				for end < len(text) && text[end] >= '0' && text[end] <= '9' {
					end++
				}
				id, err := strconv.ParseUint(text[10:end], 10, 64)
				if err != nil {
					panic(err)
				}
				expected = id
			}
			for step := 0; step < *loops; step++ {
				if *mode == "syscall" {
					_ = unix.Getpid()
				} else {
					runtime.Gosched()
				}
				if *mode != "verify" && *mode != "rawverify" && *mode != "cgoverify" {
					continue
				}
				// Production tracking is tied to I/O syscalls, not our BPF lookup.
				if *mode == "cgoverify" {
					if !writeCGO() {
						panic("C I/O unavailable or failed")
					}
				} else if *mode == "rawverify" {
					var byteValue byte = 1
					if _, _, errno := unix.RawSyscall(unix.SYS_WRITE, 4, uintptr(unsafe.Pointer(&byteValue)), 1); errno != 0 {
						panic(errno)
					}
					runtime.KeepAlive(&byteValue)
				} else if _, err := unix.Write(4, []byte{1}); err != nil {
					panic(err)
				}
				key := uint64(uint32(unix.Getpid()))<<32 | uint64(uint32(unix.Gettid()))
				var value uint64
				attr := lookupAttr{fd: 3, key: uint64(uintptr(unsafe.Pointer(&key))), value: uint64(uintptr(unsafe.Pointer(&value)))}
				_, _, err := unix.Syscall(unix.SYS_BPF, unix.BPF_MAP_LOOKUP_ELEM, uintptr(unsafe.Pointer(&attr)), unsafe.Sizeof(attr))
				runtime.KeepAlive(&key)
				runtime.KeepAlive(&value)
				runtime.KeepAlive(&attr)
				checks.Add(1)
				if err != 0 || value != expected {
					if failures.Add(1) == 1 {
						firstExpected.Store(expected)
						firstActual.Store(value)
						firstErrno.Store(uint64(err))
					}
				}
			}
		}()
	}
	wg.Wait()
	if err := unix.Getrusage(unix.RUSAGE_SELF, &after); err != nil {
		panic(err)
	}
	cpu := func(v unix.Timeval) int64 {
		return int64(time.Duration(v.Sec)*time.Second + time.Duration(v.Usec)*time.Microsecond)
	}
	result := map[string]any{"mode": *mode, "checks": checks.Load(), "failures": failures.Load(), "first_expected": firstExpected.Load(), "first_actual": firstActual.Load(), "first_errno": firstErrno.Load(), "switches": *workers * *loops, "wall_ns": time.Since(start).Nanoseconds(), "cpu_ns": cpu(after.Utime) + cpu(after.Stime) - cpu(before.Utime) - cpu(before.Stime)}
	if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
		panic(err)
	}
	if *hold {
		_, _ = input.ReadString('\n')
	}
	if failures.Load() != 0 {
		os.Exit(1)
	}
}
