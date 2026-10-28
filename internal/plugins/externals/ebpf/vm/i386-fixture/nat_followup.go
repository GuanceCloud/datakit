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
	"syscall"
	"time"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

func natCommand(args ...string) error {
	if len(args) > 0 && args[0] == "/usr/sbin/iptables-legacy" {
		args = append([]string{args[0], "-w", "5"}, args[1:]...)
	}
	out, err := exec.Command(args[0], args[1:]...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %w %s", args, err, out)
	}
	return nil
}
func bootstrapNATTraffic() error {
	if os.Getenv("SOAK_IPVS") == "1" {
		if err := addIPVSService(unix.IPPROTO_TCP, 19088, 18288); err != nil {
			return err
		}
		fmt.Fprintln(os.Stdout, "IPVS_PREEXISTING_SERVICE")
	} else if err := natCommand("/usr/sbin/iptables-legacy", "-t", "nat", "-A", "OUTPUT", "-d", "10.23.0.2", "-p", "tcp", "--dport", "19088", "-j", "DNAT", "--to-destination", "10.23.0.1:18288"); err != nil {
		return err
	}
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.ParseIP("10.23.0.1"), Port: 18288})
	if err != nil {
		return err
	}
	defer listener.Close()
	done := make(chan error, 1)
	go func() {
		conn, err := listener.AcceptTCP()
		if err != nil {
			done <- err
			return
		}
		defer conn.Close()
		_, err = io.CopyN(conn, conn, 32)
		done <- err
	}()
	conn, err := net.DialTCP("tcp4", &net.TCPAddr{IP: net.ParseIP("10.23.0.1"), Port: 20011}, &net.TCPAddr{IP: net.ParseIP("10.23.0.2"), Port: 19088})
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := os.WriteFile("/tmp/nat-preexisting", []byte("ready"), 0600); err != nil {
		return err
	}
	fmt.Fprintln(os.Stdout, "NAT_PREEXISTING_CONNECTED")
	time.Sleep(40 * time.Second)
	if os.Getenv("SOAK_IPVS") == "1" {
		if err := warmIPVSSkbLayout(); err != nil {
			return err
		}
	}
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return err
	}
	payload := bytes.Repeat([]byte("n"), 32)
	if _, err := conn.Write(payload); err != nil {
		return err
	}
	response := make([]byte, 32)
	if _, err := io.ReadFull(conn, response); err != nil {
		return err
	}
	if !bytes.Equal(payload, response) {
		return fmt.Errorf("bootstrap payload mismatch")
	}
	if err := <-done; err != nil {
		return err
	}
	fmt.Fprintln(os.Stdout, "NAT_PREEXISTING_DONE bytes_per_direction=32 backend=18288")
	return nil
}
func crossNamespaceNATTraffic() error {
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.ParseIP("10.23.0.1"), Port: 18289})
	if err != nil {
		return err
	}
	defer listener.Close()
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("10.23.0.1"), Port: 18389})
	if err != nil {
		return err
	}
	defer udp.Close()
	done := make(chan error, 2)
	go func() {
		conn, err := listener.AcceptTCP()
		if err != nil {
			done <- err
			return
		}
		defer conn.Close()
		_, err = io.CopyN(conn, conn, 64)
		done <- err
	}()
	go func() {
		buf := make([]byte, 64)
		for i := 0; i < 22; i++ {
			n, peer, err := udp.ReadFromUDP(buf)
			if err != nil {
				done <- err
				return
			}
			if _, err = udp.WriteToUDP(buf[:n], peer); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	child := exec.Command(os.Args[0], "nat-cross-child")
	child.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWNET}
	child.Stdout, child.Stderr = os.Stdout, os.Stdout
	if err := child.Start(); err != nil {
		return err
	}
	defer func() {
		if child.ProcessState == nil {
			child.Process.Kill()
			child.Wait()
		}
	}()
	time.Sleep(time.Second)
	if err := netlink.LinkAdd(&netlink.Veth{LinkAttrs: netlink.LinkAttrs{Name: "dknat0"}, PeerName: "dkpod0"}); err != nil {
		return err
	}
	peer, err := netlink.LinkByName("dkpod0")
	if err != nil {
		return err
	}
	if err := netlink.LinkSetNsPid(peer, child.Process.Pid); err != nil {
		return err
	}
	commands := [][]string{
		{"/bin/ip", "addr", "add", "10.24.0.1/24", "dev", "dknat0"},
		{"/bin/ip", "link", "set", "dknat0", "up"},
		{"/usr/sbin/iptables-legacy", "-t", "nat", "-A", "PREROUTING", "-i", "dknat0", "-d", "10.23.0.2", "-p", "tcp", "--dport", "19091", "-j", "DNAT", "--to-destination", "10.23.0.1:18289"},
		{"/usr/sbin/iptables-legacy", "-t", "nat", "-A", "PREROUTING", "-i", "dknat0", "-d", "10.23.0.2", "-p", "udp", "--dport", "19091", "-j", "DNAT", "--to-destination", "10.23.0.1:18389"},
	}
	for _, args := range commands {
		if os.Getenv("SOAK_IPVS") == "1" && args[0] == "/usr/sbin/iptables-legacy" {
			continue
		}
		if err := natCommand(args...); err != nil {
			return err
		}
	}
	if os.Getenv("SOAK_IPVS") == "1" {
		if err := addIPVSService(unix.IPPROTO_TCP, 19091, 18289); err != nil {
			return err
		}
		if err := addIPVSService(unix.IPPROTO_UDP, 19091, 18389); err != nil {
			return err
		}
		fmt.Fprintln(os.Stdout, "IPVS_CROSS_SERVICES")
	}
	if err := os.WriteFile("/tmp/nat-cross-ready", []byte("ready"), 0600); err != nil {
		return err
	}
	if err := child.Wait(); err != nil {
		return err
	}
	for i := 0; i < 2; i++ {
		if err := <-done; err != nil {
			return err
		}
	}
	return nil
}
func natCrossChild() error {
	for i := 0; i < 100; i++ {
		if _, err := os.Stat("/tmp/nat-cross-ready"); err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	commands := [][]string{{"/bin/ip", "link", "set", "lo", "up"}, {"/bin/ip", "addr", "add", "10.24.0.2/24", "dev", "dkpod0"}, {"/bin/ip", "link", "set", "dkpod0", "up"}, {"/bin/ip", "route", "add", "default", "via", "10.24.0.1"}}
	for _, args := range commands {
		if err := natCommand(args...); err != nil {
			return err
		}
	}
	time.Sleep(35 * time.Second)
	tcp, err := net.DialTCP("tcp4", &net.TCPAddr{IP: net.ParseIP("10.24.0.2"), Port: 20010}, &net.TCPAddr{IP: net.ParseIP("10.23.0.2"), Port: 19091})
	if err != nil {
		return err
	}
	defer tcp.Close()
	udp, err := net.DialUDP("udp4", &net.UDPAddr{IP: net.ParseIP("10.24.0.2"), Port: 20010}, &net.UDPAddr{IP: net.ParseIP("10.23.0.2"), Port: 19091})
	if err != nil {
		return err
	}
	defer udp.Close()
	for i := 0; i < 2; i++ {
		if err := tcp.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
			return err
		}
		if err := udp.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
			return err
		}
		payload := bytes.Repeat([]byte("v"), 32)
		if _, err := tcp.Write(payload); err != nil {
			return err
		}
		response := make([]byte, 32)
		if _, err := io.ReadFull(tcp, response); err != nil || !bytes.Equal(response, payload) {
			return fmt.Errorf("cross TCP response: %v", err)
		}
		if _, err := udp.Write(payload[:16]); err != nil {
			return err
		}
		n, err := udp.Read(response)
		if err != nil || n != 16 || !bytes.Equal(response[:n], payload[:16]) {
			return fmt.Errorf("cross UDP response: %v", err)
		}
		time.Sleep(5 * time.Second)
	}
	// Reuse the exact tuple while the kernel retains its UDP conntrack owner.
	// Every new socket must receive fresh packet evidence, including packets
	// within the same throttling second.
	for i := 0; i < 20; i++ {
		reused, err := net.DialUDP("udp4", &net.UDPAddr{IP: net.ParseIP("10.24.0.2"), Port: 20012}, &net.UDPAddr{IP: net.ParseIP("10.23.0.2"), Port: 19091})
		if err != nil {
			return err
		}
		if err := reused.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
			reused.Close()
			return err
		}
		payload := bytes.Repeat([]byte("r"), 16)
		if _, err := reused.Write(payload); err != nil {
			reused.Close()
			return err
		}
		response := make([]byte, 16)
		n, err := reused.Read(response)
		reused.Close()
		if err != nil || n != 16 || !bytes.Equal(payload, response) {
			return fmt.Errorf("reused UDP response: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	ns, err := os.Readlink("/proc/self/ns/net")
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stdout, "NAT_CROSS_DONE netns=%s tcp_backend=18289 udp_backend=18389\n", ns)
	time.Sleep(15 * time.Second)
	return nil
}
