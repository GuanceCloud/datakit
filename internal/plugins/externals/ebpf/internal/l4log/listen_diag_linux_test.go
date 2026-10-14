//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l4log

import (
	"encoding/binary"
	"net"
	"testing"
	"time"

	"github.com/vishvananda/netns"
	"golang.org/x/sys/unix"
)

func TestListenDiagWireFilteringAndV6Only(t *testing.T) {
	request := listenDiagRequest(unix.AF_INET6, 7)
	if binary.NativeEndian.Uint32(request[20:]) != 1<<10 {
		t.Fatal("dump included established sockets")
	}
	data := make([]byte, 80)
	data[0], data[1] = unix.AF_INET6, 10
	copy(data[8:], net.ParseIP("::1"))
	binary.BigEndian.PutUint16(data[4:], 8080)
	binary.NativeEndian.PutUint16(data[72:], 5)
	binary.NativeEndian.PutUint16(data[74:], 11)
	data[76] = 1
	record, err := parseListenDiag(data, unix.AF_INET6)
	if err != nil || record.Port != 8080 || record.IP != "::1" || !record.V6 {
		t.Fatal("IPv6-only listener metadata lost", record, err)
	}
	data[1] = 1
	if _, err := parseListenDiag(data, unix.AF_INET6); err == nil {
		t.Fatal("established socket accepted")
	}
	if _, err := parseListenDiag(data[:20], unix.AF_INET6); err == nil {
		t.Fatal("truncated record accepted")
	}
}
func TestListenDiagNativeSocketWithEstablishedConnections(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close() //nolint:errcheck
	const total = 32
	clients := make([]net.Conn, 0, total)
	servers := make([]net.Conn, 0, total)
	defer func() {
		for _, c := range clients {
			_ = c.Close()
		}
		for _, c := range servers {
			_ = c.Close()
		}
	}()
	for i := 0; i < total; i++ {
		client, err := net.Dial("tcp4", listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		clients = append(clients, client)
		server, err := listener.Accept()
		if err != nil {
			t.Fatal(err)
		}
		servers = append(servers, server)
	}
	ns, err := netns.Get()
	if err != nil {
		t.Fatal(err)
	}
	defer ns.Close() //nolint:errcheck
	nns := newNetNsHandle(true, false, ns)
	records, err := nns.listenDiag()
	if err != nil {
		t.Skipf("inet_diag capability unavailable: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	matches := 0
	for _, record := range records {
		if record.Port == port && record.IP == "127.0.0.1" {
			matches++
		}
	}
	if matches != 1 {
		t.Fatalf("listener count=%d, included established sockets or lost listener", matches)
	}
}

func TestListenDiagNativeProcFallback(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close() //nolint:errcheck
	ns, err := netns.Get()
	if err != nil {
		t.Fatal(err)
	}
	defer ns.Close() //nolint:errcheck
	nns := newNetNsHandle(true, false, ns)
	nns.diagUnavailableUntil = time.Now().Add(time.Minute)
	records, err := nns.tcpPortListen(nil)
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	found := false
	for _, record := range records {
		if record.Port == port && record.IP == "127.0.0.1" {
			found = true
		}
	}
	if !found {
		t.Fatal("proc fallback lost listener")
	}
}
