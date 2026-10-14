//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// Every fault stays in the isolated guest and uses reserved fixture endpoints.
func networkFaultTraffic() (retErr error) {
	if c, err := net.DialTimeout("tcp4", "192.0.2.10:40030", time.Second); err == nil {
		return errors.Join(fmt.Errorf("unrouted connect unexpectedly succeeded"), c.Close())
	}
	udp, err := net.Dial("udp4", "10.23.0.1:40030")
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, udp.Close()) }()
	if _, err = udp.Write([]byte("no listener")); err != nil {
		return err
	}
	if err = udp.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		return err
	}
	if _, err = udp.Read(make([]byte, 16)); !errors.Is(err, unix.ECONNREFUSED) {
		return fmt.Errorf("UDP refusal: %v", err)
	}
	if _, err = udp.Write(make([]byte, 65536)); !errors.Is(err, unix.EMSGSIZE) {
		return fmt.Errorf("UDP message size: %v", err)
	}

	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, unix.Close(fd)) }()
	if err = unix.Bind(fd, &unix.SockaddrInet4{Port: 40032, Addr: [4]byte{10, 23, 0, 1}}); err != nil {
		return err
	}
	if err = unix.Listen(fd, 1); err != nil {
		return err
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var connected []net.Conn
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := net.DialTimeout("tcp4", "10.23.0.1:40032", 500*time.Millisecond)
			if err == nil {
				mu.Lock()
				connected = append(connected, c)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	for _, c := range connected {
		if err := c.Close(); err != nil {
			return err
		}
	}

	for index, name := range []string{"missing.example.test", "failure.example.test", "silent.example.test"} {
		query := append(make([]byte, 0, 64), make([]byte, 12)...)
		binary.BigEndian.PutUint16(query[0:2], uint16(40000+index))
		binary.BigEndian.PutUint16(query[2:4], 0x0100)
		binary.BigEndian.PutUint16(query[4:6], 1)
		for _, label := range strings.Split(name, ".") {
			query = append(query, byte(len(label)))
			query = append(query, label...)
		}
		query = append(query, 0, 0, 1, 0, 1)
		c, err := net.Dial("udp4", "10.23.0.1:53")
		if err != nil {
			return err
		}
		if _, err = c.Write(query); err != nil {
			return errors.Join(err, c.Close())
		}
		if err = c.SetReadDeadline(time.Now().Add(200 * time.Millisecond)); err != nil {
			return errors.Join(err, c.Close())
		}
		_, readErr := c.Read(make([]byte, 2048))
		if err := c.Close(); err != nil {
			return err
		}
		if index < 2 && readErr != nil {
			return readErr
		}
	}
	fmt.Fprintln(os.Stdout, "NETWORK_DIAGNOSTIC_FAULTS_DONE")
	return nil
}
