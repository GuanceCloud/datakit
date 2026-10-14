// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package main

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"time"
)

// Each process is cloned into a private network namespace before Go starts.
// Both namespaces reuse the same addresses and TCP/UDP client four-tuples.
func natIdentityTraffic() error {
	var wg sync.WaitGroup
	failures := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			cmd := exec.Command(os.Args[0], "nat-identity-child", strconv.Itoa(index))
			cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWNET}
			output, err := cmd.CombinedOutput()
			fmt.Fprint(os.Stdout, string(output))
			if err != nil {
				failures <- fmt.Errorf("NAT namespace %d: %w", index, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		return err
	}
	return nil
}

func natIdentityChild(index int) error {
	tcpPort, udpPort := 18089+index, 18189+index
	commands := [][]string{
		{"/bin/ip", "link", "set", "lo", "up"},
		{"/bin/ip", "addr", "add", "10.23.0.1/24", "dev", "lo"},
		{"/bin/ip", "addr", "add", "10.23.0.2/32", "dev", "lo"},
		{"/usr/sbin/iptables-legacy", "-t", "nat", "-A", "OUTPUT", "-d", "10.23.0.2", "-p", "tcp", "--dport", "19089", "-j", "DNAT", "--to-destination", fmt.Sprintf("10.23.0.1:%d", tcpPort)},
		{"/usr/sbin/iptables-legacy", "-t", "nat", "-A", "OUTPUT", "-d", "10.23.0.2", "-p", "udp", "--dport", "19089", "-j", "DNAT", "--to-destination", fmt.Sprintf("10.23.0.1:%d", udpPort)},
	}
	for _, args := range commands {
		if err := natCommand(args...); err != nil {
			return err
		}
	}
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.ParseIP("10.23.0.1"), Port: tcpPort})
	if err != nil {
		return err
	}
	defer listener.Close()
	packet, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("10.23.0.1"), Port: udpPort})
	if err != nil {
		return err
	}
	defer packet.Close()
	completed := make(chan error, 2)
	go func() {
		conn, e := listener.AcceptTCP()
		if e != nil {
			completed <- e
			return
		}
		defer conn.Close()
		if e = conn.SetDeadline(time.Now().Add(15 * time.Second)); e != nil {
			completed <- e
			return
		}
		_, e = io.CopyN(conn, conn, 32)
		completed <- e
	}()
	go func() {
		if e := packet.SetDeadline(time.Now().Add(15 * time.Second)); e != nil {
			completed <- e
			return
		}
		buf := make([]byte, 64)
		for i := 0; i < 2; i++ {
			n, peer, e := packet.ReadFromUDP(buf)
			if e != nil {
				completed <- e
				return
			}
			if _, e = packet.WriteToUDP(buf[:n], peer); e != nil {
				completed <- e
				return
			}
		}
		completed <- nil
	}()
	tcp, err := net.DialTCP("tcp4", &net.TCPAddr{IP: net.ParseIP("10.23.0.1"), Port: 20008}, &net.TCPAddr{IP: net.ParseIP("10.23.0.2"), Port: 19089})
	if err != nil {
		return err
	}
	defer tcp.Close()
	udp, err := net.DialUDP("udp4", &net.UDPAddr{IP: net.ParseIP("10.23.0.1"), Port: 20008}, &net.UDPAddr{IP: net.ParseIP("10.23.0.2"), Port: 19089})
	if err != nil {
		return err
	}
	defer udp.Close()
	for i := 0; i < 2; i++ {
		if err = tcp.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			return err
		}
		if err = udp.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			return err
		}
		tcpPayload := bytes.Repeat([]byte{byte('a' + index)}, 16)
		udpPayload := bytes.Repeat([]byte{byte('A' + index)}, 8)
		if _, err = tcp.Write(tcpPayload); err != nil {
			return err
		}
		if _, err = udp.Write(udpPayload); err != nil {
			return err
		}
		received := make([]byte, 16)
		if _, err = io.ReadFull(tcp, received); err != nil || !bytes.Equal(received, tcpPayload) {
			return fmt.Errorf("TCP response: %v %x", err, received)
		}
		received = make([]byte, 8)
		if n, e := udp.Read(received); e != nil || n != 8 || !bytes.Equal(received, udpPayload) {
			return fmt.Errorf("UDP response: %v %x", e, received)
		}
		time.Sleep(500 * time.Millisecond)
	}
	for i := 0; i < 2; i++ {
		if err = <-completed; err != nil {
			return err
		}
	}
	// Keep both owners alive across namespace scanning and conntrack observation.
	time.Sleep(12 * time.Second)
	namespace, err := os.Readlink("/proc/self/ns/net")
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stdout, "NAT_IDENTITY_CASE index=%d netns=%s tcp_backend=%d udp_backend=%d\n", index, namespace, tcpPort, udpPort)
	return nil
}
