// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"time"

	"golang.org/x/sys/unix"
)

// The legacy IPVS userspace ABI supports the IPv4 disposable fixture without
// installing ipvsadm. It never runs in the collector or against a host cluster.
func addIPVSService(protocol, servicePort, backendPort uint16) (err error) {
	const base = 64 + 1024 + 64
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.IPPROTO_RAW)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unix.Close(fd)) }()
	service := make([]byte, 44)
	binary.LittleEndian.PutUint16(service, protocol)
	copy(service[4:], []byte{10, 23, 0, 2})
	binary.BigEndian.PutUint16(service[8:], servicePort)
	copy(service[16:], "rr")
	binary.BigEndian.PutUint32(service[40:], 0xffffffff)
	if err = unix.SetsockoptString(fd, unix.IPPROTO_IP, base+2, string(service)); err != nil {
		return fmt.Errorf("IPVS service: %w", err)
	}
	dest := make([]byte, 24)
	copy(dest, []byte{10, 23, 0, 1})
	binary.BigEndian.PutUint16(dest[4:], backendPort)
	binary.LittleEndian.PutUint32(dest[12:], 1) // weight; forwarding method zero is NAT
	command := make([]byte, len(service)+len(dest))
	copy(command, service)
	copy(command[len(service):], dest)
	if err = unix.SetsockoptString(fd, unix.IPPROTO_IP, base+7, string(command)); err != nil {
		return fmt.Errorf("IPVS destination: %w", err)
	}
	return nil
}

func warmIPVSSkbLayout() (err error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var previous, one unix.CPUSet
	if err = unix.SchedGetaffinity(0, &previous); err != nil {
		return err
	}
	one.Set(0)
	if err = unix.SchedSetaffinity(0, &one); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unix.SchedSetaffinity(0, &previous)) }()
	if err = addIPVSService(unix.IPPROTO_TCP, 19086, 18286); err != nil {
		return err
	}
	listener, err := net.Listen("tcp4", "10.23.0.1:18286")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, listener.Close()) }()
	done := make(chan error, 2)
	go func() {
		for i := 0; i < 2; i++ {
			c, e := listener.Accept()
			if e != nil {
				done <- e
				continue
			}
			go func() { _, e := io.CopyN(c, c, 1); done <- errors.Join(e, c.Close()) }()
		}
	}()
	for i := 0; i < 2; i++ {
		c, e := net.DialTimeout("tcp4", "10.23.0.2:19086", 5*time.Second)
		if e != nil {
			return e
		}
		defer func() { err = errors.Join(err, c.Close()) }()
		if e = c.SetDeadline(time.Now().Add(5 * time.Second)); e != nil {
			return e
		}
		if _, e = c.Write([]byte("w")); e != nil {
			return e
		}
		if _, e = io.ReadFull(c, make([]byte, 1)); e != nil {
			return e
		}
	}
	for i := 0; i < 2; i++ {
		if e := <-done; e != nil {
			return e
		}
	}
	fmt.Fprintln(os.Stdout, "IPVS_LAYOUT_WARMED connections=2")
	return nil
}
