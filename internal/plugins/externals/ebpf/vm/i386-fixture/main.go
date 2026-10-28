// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

// This fixture runs inside an isolated VM, including its fake DataKit endpoint.
package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"golang.org/x/sys/unix"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "nat-cross-child" {
		if err := natCrossChild(); err != nil {
			fmt.Fprintf(os.Stdout, "FIXTURE_FAILED: %v\n", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 2 && os.Args[1] == "nat-identity-child" {
		index, err := strconv.Atoi(os.Args[2])
		if err == nil {
			err = natIdentityChild(index)
		}
		if err != nil {
			fmt.Fprintf(os.Stdout, "FIXTURE_FAILED: %v\n", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "shared-child" {
		conn, err := net.FileConn(os.NewFile(3, "shared"))
		if err != nil {
			panic(err)
		}
		_, err = conn.Write(make([]byte, 64))
		if err != nil {
			panic(err)
		}
		_ = conn.Close()
		return
	}

	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "FIXTURE_FAILED:", err)
		os.Exit(1)
	}
	select {}
}

func run() error {
	started := time.Now()
	f, err := os.Create("/capture/uploads.jsonl")
	if err != nil {
		return err
	}
	if os.Getenv("LATE_ATTACH") == "1" {
		go func() {
			if err := lateAttachmentTraffic(); err != nil {
				fmt.Fprintln(os.Stdout, "FIXTURE_FAILED:", err)
			}
		}()
	}
	failRemaining, _ := strconv.Atoi(os.Getenv("FAIL_UPLOADS"))
	var failedPayload []byte
	var mu sync.Mutex
	sink, err := net.Listen("tcp4", "127.0.0.1:9529")
	if err != nil {
		return err
	}
	go http.Serve(sink, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		var rd io.Reader = r.Body
		switch r.Header.Get("Content-Encoding") {
		case "gzip", "deflate":
			var decompressor io.ReadCloser
			var err error
			if r.Header.Get("Content-Encoding") == "gzip" {
				decompressor, err = gzip.NewReader(rd)
			} else {
				decompressor, err = zlib.NewReader(rd)
			}
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			defer decompressor.Close()
			rd = decompressor
		}
		body, err := io.ReadAll(rd)
		if err == nil && r.URL.Query().Get("input") == "ebpf-net/netflow" {
			mu.Lock()
			if failRemaining > 0 {
				if failedPayload == nil {
					failedPayload = append([]byte(nil), body...)
				}
				if string(failedPayload) != string(body) {
					fmt.Fprintln(os.Stdout, "FIXTURE_FAILED: retry changed payload")
				}
				failRemaining--
				fmt.Fprintf(os.Stdout, "UPLOAD_REJECTED sha256=%x\n", sha256.Sum256(body))
				mu.Unlock()
				http.Error(w, "injected outage", http.StatusServiceUnavailable)
				return
			}
			if failedPayload != nil {
				if string(failedPayload) != string(body) {
					fmt.Fprintln(os.Stdout, "FIXTURE_FAILED: recovery changed payload")
				}
				fmt.Fprintf(os.Stdout, "UPLOAD_REPLAYED sha256=%x\n", sha256.Sum256(body))
				failedPayload = nil
			}
			mu.Unlock()
		}
		if err == nil && r.Header.Get("Content-Type") != "" {
			body, err = point.PB2LP(body)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		err = json.NewEncoder(f).Encode(map[string]string{"path": r.URL.String(), "body": string(body)})
		mu.Unlock()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	for _, addr := range []string{"10.23.0.1:18080", "[fd23::1]:18080"} {
		listener, err := net.Listen("tcp", addr)
		if err != nil {
			return err
		}
		go http.Serve(listener, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("hello-i386"))
		}))
	}
	for _, spec := range []struct{ network, addr string }{{"udp4", ":18081"}, {"udp6", "[::]:18081"}} {
		pc, err := net.ListenPacket(spec.network, spec.addr)
		if err != nil {
			return err
		}
		go func() {
			buf := make([]byte, 2048)
			for {
				n, peer, err := pc.ReadFrom(buf)
				if err != nil {
					return
				}
				if _, err := pc.WriteTo(buf[:n], peer); err != nil {
					return
				}
			}
		}()
	}
	dns, err := net.ListenPacket("udp4", "10.23.0.1:53")
	if err != nil {
		return err
	}
	go serveDNS(dns)
	if os.Getenv("NAT_FOLLOWUP") == "1" {
		for _, job := range []func() error{bootstrapNATTraffic, crossNamespaceNATTraffic} {
			go func(job func() error) {
				if err := job(); err != nil {
					fmt.Fprintln(os.Stdout, "FIXTURE_FAILED:", err)
				}
			}(job)
		}
	}
	// A fixed delay can expire before offset/probe initialization on a slow
	// native guest. Only count traffic generated after the requested L7 runtime
	// is ready; pre-attachment NAT traffic above remains intentional.
	if os.Getenv("L7_WAIT_READY") == "1" {
		if err := waitForApplicationProbes(); err != nil {
			return err
		}
	} else {
		time.Sleep(15 * time.Second)
	}

	resolver := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
		return net.Dial("udp4", "10.23.0.1:53")
	}}
	if _, err := resolver.LookupHost(context.Background(), "i386.example.test"); err != nil {
		return err
	}
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	connections, err := strconv.Atoi(os.Getenv("TCP_CONNECTIONS"))
	if err != nil || connections < 1 {
		return fmt.Errorf("invalid TCP_CONNECTIONS")
	}
	if err := basicEchoTraffic(client, connections); err != nil {
		return err
	}
	if conn, err := net.DialTimeout("tcp4", "10.23.0.1:18082", time.Second); err == nil {
		if err := conn.Close(); err != nil {
			return err
		}
		return fmt.Errorf("refused-connection test unexpectedly connected")
	}
	if os.Getenv("RETRANS_EXPECTED") == "1" {
		if conn, err := net.DialTimeout("tcp4", "10.23.0.1:18083", 4*time.Second); err == nil {
			if err := conn.Close(); err != nil {
				return err
			}
			return fmt.Errorf("dropped-SYN test unexpectedly connected")
		}
	}
	if c, err := net.DialTimeout("tcp4", "10.44.0.1:18087", time.Second); err == nil {
		_ = c.Close()
		return fmt.Errorf("unrouted destination unexpectedly reachable")
	}
	if err := reliabilityTraffic(); err != nil {
		return err
	}
	if os.Getenv("L7_ENABLED") == "1" {
		go zeroCopyShutdownTraffic()
		rounds, _ := strconv.Atoi(os.Getenv("ZERO_COPY_ROUNDS"))
		if rounds < 1 {
			rounds = 1
		}
		if rounds > 100 {
			rounds = 100
		}
		for round := 0; round < rounds; round++ {
			if err := zeroCopyHTTPTraffic(); err != nil {
				return err
			}
		}
		fmt.Fprintf(os.Stdout, "ZERO_COPY_ROUNDS_DONE rounds=%d\n", rounds)
	}
	if os.Getenv("PRESSURE") == "1" {
		// Save the early failure before the intentional storm evicts bounded history.
		if err := saveTCPEvidence(18082); err != nil {
			return err
		}
		if err := pressureTraffic(); err != nil {
			return err
		}
	}
	if os.Getenv("API_STATE_PRESSURE") == "1" {
		if err := waitForApplicationProbes(); err != nil {
			return err
		}

		if err := apiStatePressureTraffic(); err != nil {
			return err
		}
		if err := os.WriteFile("/tmp/api-pressure-done", nil, 0600); err != nil {
			return err
		}
	}
	if os.Getenv("WIDE_COUNTERS") == "1" {
		if err := wideCounterTraffic(); err != nil {
			return err
		}
	}
	// Re-query after injected capture loss. Association must recover from fresh
	// evidence; a response captured during the stopped interval is not reliable.
	if stall, _ := strconv.Atoi(os.Getenv("COLLECTOR_STALL_SECONDS")); stall > 0 {
		if wait := time.Until(started.Add(time.Duration(17+stall) * time.Second)); wait > 0 {
			time.Sleep(wait)
		}
		if _, err := resolver.LookupHost(context.Background(), "i386.example.test"); err != nil {
			return err
		}
	}
	if err := tcpDiagnosticTraffic(); err != nil {
		return err
	}
	if os.Getenv("NETWORK_DIAGNOSTICS") == "1" {
		if err := networkFaultTraffic(); err != nil {
			return err
		}
	}
	if seconds, _ := strconv.Atoi(os.Getenv("SOAK_SECONDS")); seconds > 0 {
		if err := soakTraffic(time.Duration(seconds) * time.Second); err != nil {
			return err
		}
	}
	fmt.Fprintln(os.Stdout, "FIXTURE_TRAFFIC_DONE udp=100x8 per family tcp=", connections, "per target")
	return nil
}

func serveDNS(pc net.PacketConn) {
	buf := make([]byte, 2048)
	for {
		n, peer, err := pc.ReadFrom(buf)
		if err != nil {
			return
		}

		if n < 16 || binary.BigEndian.Uint16(buf[4:6]) != 1 {
			continue
		}
		end := 12
		for end < n && buf[end] != 0 {
			end += int(buf[end]) + 1
		}
		end += 5
		if end > n {
			continue
		}
		if os.Getenv("NETWORK_DIAGNOSTICS") == "1" && bytes.Contains(buf[:end], []byte("silent")) {
			continue
		}
		answer := append([]byte(nil), buf[:end]...)
		binary.BigEndian.PutUint16(answer[2:4], 0x8180)
		binary.BigEndian.PutUint16(answer[6:8], 0)
		binary.BigEndian.PutUint16(answer[10:12], 0)
		if binary.BigEndian.Uint16(buf[end-4:end-2]) == 1 {
			binary.BigEndian.PutUint16(answer[6:8], 1)
			answer = append(answer, 0xc0, 0x0c, 0, 1, 0, 1, 0, 0, 1, 44, 0, 4, 10, 23, 0, 1)
		}
		if os.Getenv("NETWORK_DIAGNOSTICS") == "1" {
			if bytes.Contains(buf[:end], []byte("missing")) {
				binary.BigEndian.PutUint16(answer[2:4], 0x8183)
			}
			if bytes.Contains(buf[:end], []byte("failure")) {
				binary.BigEndian.PutUint16(answer[2:4], 0x8182)
			}
		}
		if _, err := pc.WriteTo(answer, peer); err != nil {
			return
		}
	}
}

// These cases exercise the collector against the actual native kernel, not a
// mocked BPF helper: wildcard/plain recv, PEEK, zero datagrams, low client ports,
// high server ports, sendfile and an inherited socket in a different process.
func reliabilityTraffic() error {
	for _, spec := range []struct{ network, bind, target string }{{"udp4", ":18084", "10.23.0.1:18084"}, {"udp6", "[::]:18084", "[fd23::1]:18084"}} {
		server, err := net.ListenUDP(spec.network, mustUDPAddr(spec.network, spec.bind))
		if err != nil {
			return err
		}
		raw, err := server.SyscallConn()
		if err != nil {
			return err
		}
		done := make(chan error, 1)
		go func() {
			defer server.Close()
			buf := make([]byte, 64)
			// Peek the first datagram without consuming it.
			var readErr error
			if err := raw.Read(func(fd uintptr) bool {
				_, _, readErr = unix.Recvfrom(int(fd), buf, unix.MSG_PEEK)
				return readErr != unix.EAGAIN
			}); err != nil {
				done <- err
				return
			}
			if readErr != nil {
				done <- readErr
				return
			}
			total := 0
			for i := 0; i < 11; i++ {
				n := 0
				if err := raw.Read(func(fd uintptr) bool { n, readErr = unix.Read(int(fd), buf); return readErr != unix.EAGAIN }); err != nil {
					done <- err
					return
				}
				if readErr != nil {
					done <- readErr
					return
				}
				total += n
			}
			if total != 80 {
				done <- fmt.Errorf("plain UDP bytes %d", total)
				return
			}
			if err := raw.Read(func(fd uintptr) bool {
				n, _, e := unix.Recvfrom(int(fd), buf[:4], unix.MSG_TRUNC)
				readErr = e
				if e == nil && n != 16 {
					readErr = fmt.Errorf("trunc returned %d", n)
				}
				return e != unix.EAGAIN
			}); err != nil {
				done <- err
				return
			}
			done <- readErr
		}()
		client, err := net.Dial(spec.network, spec.target)
		if err != nil {
			return err
		}
		for i := 0; i < 10; i++ {
			if _, err = client.Write([]byte("udp-i386")); err != nil {
				return err
			}
		}
		if _, err = client.Write([]byte{}); err != nil {
			return err
		}
		if _, err = client.Write(make([]byte, 16)); err != nil {
			return err
		}
		_ = client.Close()
		select {
		case err := <-done:
			if err != nil {
				return err
			}
		case <-time.After(3 * time.Second):
			return fmt.Errorf("plain UDP timeout")
		}
	}
	for _, network := range []string{"udp4", "udp6"} {
		server, err := net.ListenUDP(network, &net.UDPAddr{Port: 18086})
		if err != nil {
			return err
		}
		if err = server.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
			return err
		}
		family := unix.AF_INET
		var target unix.Sockaddr = &unix.SockaddrInet4{Port: 18086, Addr: [4]byte{10, 23, 0, 1}}
		if network == "udp6" {
			family = unix.AF_INET6
			var ip [16]byte
			copy(ip[:], net.ParseIP("fd23::1").To16())
			target = &unix.SockaddrInet6{Port: 18086, Addr: ip}
		}
		fd, err := unix.Socket(family, unix.SOCK_DGRAM, 0)
		if err != nil {
			return err
		}
		if err = unix.Sendto(fd, []byte("abc"), unix.MSG_MORE, target); err != nil {
			return err
		}
		if err = unix.Sendto(fd, []byte("defg"), 0, target); err != nil {
			return err
		}
		data := make([]byte, 32)
		n, _, err := server.ReadFromUDP(data)
		if err != nil {
			return err
		}
		if string(data[:n]) != "abcdefg" {
			return fmt.Errorf("UDP cork payload %q", data[:n])
		}
		if err = unix.Close(fd); err != nil {
			return err
		}
		if err = server.Close(); err != nil {
			return err
		}
	}
	for _, spec := range []struct {
		port, sourcePort, bytes int
		shared                  bool
	}{{40000, 20000, 64, false}, {40002, 20002, 4096, false}, {40004, 20004, 64, true}} {
		server, err := net.Listen("tcp4", fmt.Sprintf("10.23.0.1:%d", spec.port))
		if err != nil {
			return err
		}
		done := make(chan error, 1)
		go func() {
			defer server.Close()
			conn, err := server.Accept()
			if err != nil {
				done <- err
				return
			}
			defer conn.Close()
			buf := make([]byte, spec.bytes)
			if _, err = io.ReadFull(conn, buf); err != nil {
				done <- err
				return
			}
			_, err = conn.Write(make([]byte, 32))
			done <- err
		}()
		dialer := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP("10.23.0.1"), Port: spec.sourcePort}, Timeout: 2 * time.Second}
		conn, err := dialer.Dial("tcp4", fmt.Sprintf("10.23.0.1:%d", spec.port))
		if err != nil {
			return err
		}
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
		if spec.shared {
			file, err := conn.(*net.TCPConn).File()
			if err != nil {
				return err
			}
			cmd := exec.Command("/fixture", "shared-child")
			cmd.ExtraFiles = []*os.File{file}
			err = cmd.Run()
			_ = file.Close()
			if err != nil {
				return err
			}
		} else if spec.bytes == 4096 {
			f, err := os.CreateTemp("/tmp", "sendfile-")
			if err != nil {
				return err
			}
			if _, err = f.Write(make([]byte, spec.bytes)); err != nil {
				return err
			}
			_, _ = f.Seek(0, 0)
			if _, err = io.Copy(conn, f); err != nil {
				return err
			}
			_ = f.Close()
			_ = os.Remove(f.Name())
		} else {
			if _, err = conn.Write(make([]byte, spec.bytes)); err != nil {
				return err
			}
		}
		raw, err := conn.(*net.TCPConn).SyscallConn()
		if err != nil {
			return err
		}
		var readErr error
		peek := make([]byte, 32)
		if err = raw.Read(func(fd uintptr) bool {
			_, _, readErr = unix.Recvfrom(int(fd), peek, unix.MSG_PEEK)
			return readErr != unix.EAGAIN
		}); err != nil {
			return err
		}
		if readErr != nil {
			return readErr
		}
		if _, err = io.ReadFull(conn, make([]byte, 32)); err != nil {
			return err
		}
		_ = conn.Close()
		if err = <-done; err != nil {
			return err
		}
	}
	if os.Getenv("NAT_IDENTITY") == "1" {
		if err := natIdentityTraffic(); err != nil {
			return err
		}
	}
	if err := lateAcceptHalfCloseTraffic(); err != nil {
		return err
	}
	fmt.Fprintln(os.Stdout, "RELIABILITY_TRAFFIC_DONE")
	return nil
}

// Wait for the peer's FIN to be acknowledged before accept, so the first
// owned server snapshot is CLOSE_WAIT rather than ESTABLISHED.
func lateAcceptHalfCloseTraffic() error {
	for _, spec := range []struct{ network, addr string }{{"tcp4", "10.23.0.1:40034"}, {"tcp6", "[fd23::1]:40034"}} {
		listener, err := net.Listen(spec.network, spec.addr)
		if err != nil {
			return err
		}
		for i := 0; i < 8; i++ {
			if err = lateAcceptHalfCloseCase(listener, spec.network, spec.addr); err != nil {
				_ = listener.Close()
				return err
			}
		}
		if err = listener.Close(); err != nil {
			return err
		}
	}
	fmt.Fprintln(os.Stdout, "LATE_ACCEPT_HALF_CLOSE_DONE connections_per_family=8 bytes_per_connection=8")
	return nil
}

func lateAcceptHalfCloseCase(listener net.Listener, network, addr string) error {
	const tcpFinWait2, tcpCloseWait = 5, 8 // Linux include/net/tcp_states.h
	conn, err := net.DialTimeout(network, addr, time.Second)
	if err != nil {
		return err
	}
	client := conn.(*net.TCPConn)
	defer client.Close()
	if err = client.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	if _, err = client.Write([]byte("late-fin")); err != nil {
		return err
	}
	if err = client.CloseWrite(); err != nil {
		return err
	}
	until := time.Now().Add(2 * time.Second)
	for {
		state, e := fixtureTCPState(client)
		if e != nil {
			return e
		}
		if state == tcpFinWait2 {
			break
		}
		if time.Now().After(until) {
			return fmt.Errorf("late accept FIN not acknowledged: state=%d", state)
		}
		time.Sleep(time.Millisecond)
	}
	accepted, err := listener.Accept()
	if err != nil {
		return err
	}
	defer accepted.Close()
	state, err := fixtureTCPState(accepted.(*net.TCPConn))
	if err != nil {
		return err
	}
	if state != tcpCloseWait {
		return fmt.Errorf("late accept state=%d", state)
	}
	if err = accepted.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	data, err := io.ReadAll(accepted)
	if err != nil {
		return err
	}
	if string(data) != "late-fin" {
		return fmt.Errorf("late accept payload %q", data)
	}
	if _, err = accepted.Write(data); err != nil {
		return err
	}
	reply := make([]byte, len(data))
	if _, err = io.ReadFull(client, reply); err != nil {
		return err
	}
	if !bytes.Equal(reply, data) {
		return fmt.Errorf("late accept reply %q", reply)
	}
	return nil
}

func fixtureTCPState(conn *net.TCPConn) (uint8, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, err
	}
	var info *unix.TCPInfo
	var readErr error
	if err = raw.Control(func(fd uintptr) { info, readErr = unix.GetsockoptTCPInfo(int(fd), unix.IPPROTO_TCP, unix.TCP_INFO) }); err != nil {
		return 0, err
	}
	if readErr != nil {
		return 0, readErr
	}
	return info.State, nil
}

func mustUDPAddr(network, addr string) *net.UDPAddr {
	v, err := net.ResolveUDPAddr(network, addr)
	if err != nil {
		panic(err)
	}
	return v
}

// The collector is stopped by the VM supervisor while the first burst runs.
// Final HASH records fill the small map; a later burst proves reclaim/admission.
func pressureTraffic() error {
	fmt.Fprintln(os.Stdout, "PRESSURE_READY")
	time.Sleep(2 * time.Second)
	for _, spec := range []struct {
		port, count int
		delay       time.Duration
	}{{40006, 3000, 0}, {40008, 20, 25 * time.Second}} {
		time.Sleep(spec.delay)
		listener, err := net.Listen("tcp4", fmt.Sprintf("10.23.0.1:%d", spec.port))
		if err != nil {
			return err
		}
		done := make(chan error, 1)
		go func() {
			for i := 0; i < spec.count; i++ {
				c, err := listener.Accept()
				if err != nil {
					done <- err
					return
				}
				buf := make([]byte, 8)
				_, err = io.ReadFull(c, buf)
				if err == nil {
					_, err = c.Write(buf)
				}
				_ = c.Close()
				if err != nil {
					done <- err
					return
				}
			}
			done <- nil
		}()
		for i := 0; i < spec.count; i++ {
			c, err := net.DialTimeout("tcp4", fmt.Sprintf("10.23.0.1:%d", spec.port), time.Second)
			if err != nil {
				return err
			}
			_, err = c.Write(make([]byte, 8))
			if err == nil {
				_, err = io.ReadFull(c, make([]byte, 8))
			}
			_ = c.Close()
			if err != nil {
				return err
			}
		}
		if err := <-done; err != nil {
			return err
		}
		_ = listener.Close()
	}
	fmt.Fprintln(os.Stdout, "PRESSURE_RECOVERY_DONE")
	return nil
}

// Complete a substantial exchange before the collector attaches, then resume
// the same sockets. Old segment counters must not be replayed as new traffic.
func lateAttachmentTraffic() error {
	listener, err := net.Listen("tcp4", "10.23.0.1:10010")
	if err != nil {
		return err
	}
	defer listener.Close()
	dialer := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP("10.23.0.1"), Port: 30010}}
	client, err := dialer.Dial("tcp4", "10.23.0.1:10010")
	if err != nil {
		return err
	}
	defer client.Close()
	server, err := listener.Accept()
	if err != nil {
		return err
	}
	defer server.Close()
	exchange := func(count int) error {
		done := make(chan error, 1)
		go func() {
			data := make([]byte, 32)
			for i := 0; i < count; i++ {
				if _, e := io.ReadFull(server, data); e != nil {
					done <- e
					return
				}
				if _, e := server.Write(data); e != nil {
					done <- e
					return
				}
			}
			done <- nil
		}()
		data := make([]byte, 32)
		for i := 0; i < count; i++ {
			if _, e := client.Write(data); e != nil {
				return e
			}
			if _, e := io.ReadFull(client, data); e != nil {
				return e
			}
		}
		return <-done
	}
	info := func(conn net.Conn) (*unix.TCPInfo, error) {
		raw, e := conn.(*net.TCPConn).SyscallConn()
		if e != nil {
			return nil, e
		}
		var v *unix.TCPInfo
		var readErr error
		e = raw.Control(func(fd uintptr) { v, readErr = unix.GetsockoptTCPInfo(int(fd), unix.IPPROTO_TCP, unix.TCP_INFO) })
		if e != nil {
			return nil, e
		}
		return v, readErr
	}
	if err = exchange(200); err != nil {
		return err
	}
	// Wait for any delayed ACK before taking the pre-attachment baseline.
	time.Sleep(200 * time.Millisecond)
	beforeC, err := info(client)
	if err != nil {
		return err
	}
	beforeS, err := info(server)
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stdout, "LATE_ATTACH_READY")
	time.Sleep(15 * time.Second)
	if err = exchange(20); err != nil {
		return err
	}
	time.Sleep(200 * time.Millisecond)
	afterC, err := info(client)
	if err != nil {
		return err
	}
	afterS, err := info(server)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stdout, "LATE_ATTACH_DONE client_in=%d client_out=%d server_in=%d server_out=%d\n", afterC.Segs_in-beforeC.Segs_in, afterC.Segs_out-beforeC.Segs_out, afterS.Segs_in-beforeS.Segs_in, afterS.Segs_out-beforeS.Segs_out)
	return nil
}

// Save evidence while it is recent, independently of the bounded final history.
func saveTCPEvidence(port int) error {
	// A deliberately stopped collector must resume and finish its recovery scan
	// before the fixture judges a local snapshot. Empty stale rows prove nothing.
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()
	client := &http.Client{Timeout: 2 * time.Second}
	expected := 2
	if port == 18082 || port == 18083 || port == 40018 {
		expected = 1
	}
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:6060/debug/netflow?port=%d&limit=1000", port), nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err == nil {
			data, readErr := io.ReadAll(resp.Body)
			closeErr := resp.Body.Close()
			if readErr != nil {
				return readErr
			}
			if closeErr != nil {
				return closeErr
			}
			if resp.StatusCode != http.StatusOK {
				return fmt.Errorf("diagnostics HTTP %d", resp.StatusCode)
			}
			var rows struct {
				Connections []struct {
					Role  string `json:"role"`
					Final bool   `json:"final"`
					TCP   struct {
						CloseWaitDuration uint64 `json:"close_wait_duration_ns"`
						Probe0Calls       uint32 `json:"probe0_calls"`
						RTOFires          uint32 `json:"rto_timer_fires"`
						ActiveResets      uint32 `json:"active_reset_calls"`
						ReceivedResets    uint32 `json:"received_resets"`
					} `json:"tcp"`
				} `json:"connections"`
			}
			if err := json.Unmarshal(data, &rows); err != nil {
				return err
			}
			ready := len(rows.Connections) >= expected
			evidence := false
			clientReset, serverReset := false, false
			for _, row := range rows.Connections {
				switch port {
				case 40010:
					clientReset = clientReset || (row.Role == "client" && row.TCP.ActiveResets == 1)
					serverReset = serverReset || (row.Role == "server" && row.TCP.ReceivedResets == 1)
					evidence = clientReset && serverReset
				case 40012:
					evidence = evidence || (row.Role == "server" && row.TCP.CloseWaitDuration >= 900_000_000)
				case 40016:
					evidence = evidence || (row.Role == "client" && row.TCP.Probe0Calls > 0)
				case 18083:
					evidence = evidence || (row.Role == "client" && row.TCP.RTOFires > 0)
				default:
					evidence = evidence || row.Final
				}
			}
			if ready && evidence {
				fmt.Fprintf(os.Stdout, "TCP_DIAGNOSTICS port=%d %s\n", port, data)
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("diagnostics for port %d did not become current: %w", port, ctx.Err())
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func fastOpenHandshakeFailure() error {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM|unix.SOCK_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer func() {
		if fd >= 0 {
			_ = unix.Close(fd)
		}
	}()
	payload := []byte("fast-open-syn-data")
	n, err := unix.SendmsgN(fd, payload, nil, &unix.SockaddrInet4{Port: 40018, Addr: [4]byte{10, 23, 0, 1}}, unix.MSG_FASTOPEN)
	if err != nil || n != len(payload) {
		return fmt.Errorf("Fast Open did not queue SYN data: bytes=%d err=%v", n, err)
	}
	info, err := unix.GetsockoptTCPInfo(fd, unix.IPPROTO_TCP, unix.TCP_INFO)
	if err != nil || info.State != 2 { // Linux TCP_SYN_SENT
		return fmt.Errorf("Fast Open was not in SYN_SENT: info=%+v err=%v", info, err)
	}
	if err := unix.Close(fd); err != nil {
		return err
	}
	fd = -1
	if err := saveTCPEvidence(40018); err != nil {
		return err
	}
	fmt.Fprintf(os.Stdout, "FAST_OPEN_CASE_OK queued_bytes=%d state=SYN_SENT\n", n)
	return nil
}

func tcpDiagnosticTraffic() error {
	if os.Getenv("FAST_OPEN") == "1" {
		if err := fastOpenHandshakeFailure(); err != nil {
			return err
		}
	}
	// Abort an established socket with SO_LINGER=0 and observe its peer's reset.
	listener, err := net.Listen("tcp4", "10.23.0.1:40010")
	if err != nil {
		return err
	}
	client, err := net.DialTimeout("tcp4", listener.Addr().String(), 2*time.Second)
	if err != nil {
		return err
	}
	server, err := listener.Accept()
	if err != nil {
		return err
	}
	_ = client.(*net.TCPConn).SetLinger(0)
	_ = client.Close()
	_ = server.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, err = server.Read(make([]byte, 1))
	if err == nil || err == io.EOF {
		return fmt.Errorf("expected connection reset, got %v", err)
	}
	_ = server.Close()
	_ = listener.Close()
	if err = saveTCPEvidence(40010); err != nil {
		return err
	}
	// Keep the accepted socket in CLOSE_WAIT for a known interval.
	listener, err = net.Listen("tcp4", "10.23.0.1:40012")
	if err != nil {
		return err
	}
	client, err = net.DialTimeout("tcp4", listener.Addr().String(), 2*time.Second)
	if err != nil {
		return err
	}
	server, err = listener.Accept()
	if err != nil {
		return err
	}
	_ = client.(*net.TCPConn).CloseWrite()
	_, err = server.Read(make([]byte, 1))
	if err != io.EOF {
		return fmt.Errorf("expected FIN, got %v", err)
	}
	time.Sleep(time.Second)
	_ = server.Close()
	_ = client.Close()
	_ = listener.Close()
	if err = saveTCPEvidence(40012); err != nil {
		return err
	}
	// Delay reads while the small receive window fills and data stays queued.
	listenConfig := net.ListenConfig{Control: func(_, _ string, raw syscall.RawConn) error {
		var sockErr error
		err := raw.Control(func(fd uintptr) {
			sockErr = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_RCVBUF, 4096)
			if sockErr == nil {
				sockErr = unix.SetsockoptInt(int(fd), unix.IPPROTO_TCP, unix.TCP_MAXSEG, 1024)
			}
		})
		if err != nil {
			return err
		}
		return sockErr
	}}
	listener, err = listenConfig.Listen(context.Background(), "tcp4", "10.23.0.1:40016")
	if err != nil {
		return err
	}
	client, err = net.DialTimeout("tcp4", listener.Addr().String(), 2*time.Second)
	if err != nil {
		return err
	}
	server, err = listener.Accept()
	if err != nil {
		return err
	}
	_ = client.(*net.TCPConn).SetWriteBuffer(1 << 20)
	_ = client.SetWriteDeadline(time.Now().Add(10 * time.Second))
	done := make(chan error, 1)
	go func() { _, e := client.Write(make([]byte, 512<<10)); done <- e }()
	time.Sleep(4 * time.Second)
	if err = saveTCPEvidence(40016); err != nil {
		return err
	}
	_ = server.SetReadDeadline(time.Now().Add(30 * time.Second))
	if _, err = io.ReadFull(server, make([]byte, 512<<10)); err != nil {
		return err
	}
	if err = <-done; err != nil {
		return err
	}
	_ = client.Close()
	_ = server.Close()
	_ = listener.Close()
	if os.Getenv("PRESSURE") != "1" {
		if err = saveTCPEvidence(18082); err != nil {
			return err
		}
	}
	if os.Getenv("RETRANS_EXPECTED") == "1" {
		if err = saveTCPEvidence(18083); err != nil {
			return err
		}
	}
	fmt.Fprintln(os.Stdout, "TCP_DIAGNOSTIC_TRAFFIC_DONE")
	return nil
}

// Concurrent sockets rotate throughout multiple output intervals. Expected
// totals come from completed application exchanges, not collector observations.
func soakTraffic(duration time.Duration) error {
	httpTraffic := os.Getenv("SOAK_HTTP") == "1"
	request, response := soakMessages(httpTraffic)
	destination := "10.23.0.1:40014"
	if os.Getenv("SOAK_NAT") == "1" {
		if os.Getenv("SOAK_IPVS") == "1" {
			if err := addIPVSService(unix.IPPROTO_TCP, 40015, 40014); err != nil {
				return err
			}
			fmt.Fprintln(os.Stdout, "SOAK_IPVS backend=40014 destination=40015")
		} else if err := natCommand("/usr/sbin/iptables-legacy", "-t", "nat", "-A", "OUTPUT", "-d", "10.23.0.2", "-p", "tcp", "--dport", "40015", "-j", "DNAT", "--to-destination", destination); err != nil {
			return err
		}
		destination = "10.23.0.2:40015"
		fmt.Fprintln(os.Stdout, "SOAK_NAT backend=40014 destination=40015")
	}
	listener, err := net.Listen("tcp4", "10.23.0.1:40014")
	if err != nil {
		return err
	}
	defer listener.Close()
	if httpTraffic {
		fmt.Fprintln(os.Stdout, "SOAK_HTTP_BEGIN")
	}
	go func() {
		for {
			c, e := listener.Accept()
			if e != nil {
				return
			}
			go serveSoakConnection(c, request, response, httpTraffic)
		}
	}()
	concurrency, _ := strconv.Atoi(os.Getenv("SOAK_CONCURRENCY"))
	if concurrency < 1 {
		concurrency = 16
	}
	end := time.Now().Add(duration)
	type counts struct {
		rounds, connections int
		err                 error
	}
	completed := make(chan counts, concurrency)
	for i := 0; i < concurrency; i++ {
		go func() {
			var result counts
			for time.Now().Before(end) {
				c, e := net.DialTimeout("tcp4", destination, 2*time.Second)
				if e != nil {
					result.err = e
					break
				}
				result.connections++
				for round := 0; round < 50 && time.Now().Before(end); round++ {
					_ = c.SetDeadline(time.Now().Add(3 * time.Second))
					var written int
					written, e = c.Write(request)
					if e == nil && written != len(request) {
						e = io.ErrShortWrite
					}
					if e == nil {
						reply := make([]byte, len(response))
						_, e = io.ReadFull(c, reply)
						if e == nil && !bytes.Equal(reply, response) {
							e = fmt.Errorf("soak response mismatch")
						}
					}
					if e != nil {
						result.err = e
						break
					}
					result.rounds++
					time.Sleep(20 * time.Millisecond)
				}
				_ = c.Close()
				if result.err != nil {
					break
				}
			}
			completed <- result
		}()
	}
	var total counts
	for i := 0; i < concurrency; i++ {
		result := <-completed
		if result.err != nil {
			return result.err
		}
		total.rounds += result.rounds
		total.connections += result.connections
	}
	fmt.Fprintf(os.Stdout, "SOAK_DONE seconds=%d concurrency=%d connections=%d bytes=%d\n", int(duration/time.Second), concurrency, total.connections, total.rounds*128)
	if httpTraffic {
		fmt.Fprintf(os.Stdout, "SOAK_HTTP_DONE requests=%d bytes=%d\n", total.rounds, total.rounds*128)
	}
	return nil
}

// Cross 2^32 on one live socket while one-second snapshots run on other CPUs.
func wideCounterTraffic() error {
	const expected = int64(4097) * (1 << 20)
	listener, err := net.Listen("tcp4", "10.23.0.1:40018")
	if err != nil {
		return err
	}
	defer listener.Close()
	done := make(chan error, 1)
	go func() {
		server, err := listener.Accept()
		if err != nil {
			done <- err
			return
		}
		defer server.Close()
		n, err := io.CopyBuffer(io.Discard, server, make([]byte, 128<<10))
		if err == nil && n != expected {
			err = fmt.Errorf("wide counter server bytes %d", n)
		}
		if err == nil {
			_, err = server.Write(make([]byte, 32))
		}
		done <- err
	}()
	client, err := net.DialTimeout("tcp4", listener.Addr().String(), 2*time.Second)
	if err != nil {
		return err
	}
	defer client.Close()
	if err = client.SetDeadline(time.Now().Add(90 * time.Second)); err != nil {
		return err
	}
	buf := make([]byte, 1<<20)
	for i := 0; i < 4097; i++ {
		if _, err = client.Write(buf); err != nil {
			return err
		}
	}
	if err = client.(*net.TCPConn).CloseWrite(); err != nil {
		return err
	}
	if _, err = io.ReadFull(client, make([]byte, 32)); err != nil {
		return err
	}
	if err = <-done; err != nil {
		return err
	}
	fmt.Fprintf(os.Stdout, "WIDE_COUNTER_DONE bytes=%d\n", expected)
	return nil
}

// Keep both endpoints live after partial HTTP I/O, exceeding the 1024-entry
// identity map. Subsequent OpenSSL traffic must recover after all sockets close.
func apiStatePressureTraffic() error {
	const count = 600
	listener, err := net.Listen("tcp4", "10.23.0.1:40020")
	if err != nil {
		return err
	}
	defer listener.Close()
	servers := make([]net.Conn, 0, count)
	clients := make([]net.Conn, 0, count)
	defer func() {
		for _, c := range servers {
			_ = c.Close()
		}
		for _, c := range clients {
			_ = c.Close()
		}
	}()
	request := []byte("GET /incomplete HTTP/1.1\r\nHost: partial")
	for i := 0; i < count; i++ {
		client, err := net.DialTimeout("tcp4", listener.Addr().String(), time.Second)
		if err != nil {
			return err
		}
		clients = append(clients, client)
		server, err := listener.Accept()
		if err != nil {
			return err
		}
		servers = append(servers, server)
		if _, err := client.Write(request); err != nil {
			return err
		}
		if err := server.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
			return err
		}
		if _, err := io.ReadFull(server, make([]byte, len(request))); err != nil {
			return err
		}
	}
	fmt.Fprintln(os.Stdout, "API_STATE_PRESSURE_DONE")
	return nil
}

// Keep headers in userspace, then transfer fixed-length bodies through sendfile
// and TCP->pipe->TCP splice. A later request proves body credits preserve framing.
func zeroCopyHTTPTraffic() error {
	const bodySize = 4096
	response := "HTTP/1.1 200 OK\r\nContent-Length: 4096\r\n\r\n"
	if err := zeroCopyHTTPCase(40020, func(c net.Conn) error {
		for i := 0; i < 3; i++ {
			if err := readHTTPHeader(c); err != nil {
				return err
			}
			if _, err := io.WriteString(c, response); err != nil {
				return err
			}
			if _, err := io.CopyN(c, c, bodySize); err != nil {
				return err
			}
		}
		return nil
	}, func(c net.Conn) error {
		f, err := os.CreateTemp("/tmp", "zero-copy-body-")
		if err != nil {
			return err
		}
		defer f.Close()
		defer os.Remove(f.Name())
		body := bytes.Repeat([]byte("x"), bodySize)
		if _, err := f.Write(body); err != nil {
			return err
		}
		for i := 0; i < 3; i++ {
			header := fmt.Sprintf("POST /zerocopy-body-%d HTTP/1.1\r\nHost: native.test\r\nContent-Length: 4096\r\n\r\n", i)
			if _, err := io.WriteString(c, header); err != nil {
				return err
			}
			if _, err := f.Seek(0, io.SeekStart); err != nil {
				return err
			}
			if _, err := io.CopyN(c, f, bodySize); err != nil {
				return err
			}
			if err := readHTTPHeader(c); err != nil {
				return err
			}
			got := make([]byte, bodySize)
			if _, err := io.ReadFull(c, got); err != nil || !bytes.Equal(got, body) {
				return fmt.Errorf("zero-copy body mismatch: %v", err)
			}
		}
		return nil
	}); err != nil {
		return err
	}
	// Packet recovery must capture a wholly sendfile-transferred header and
	// preserve framing for the next ordinary request on the same socket.
	if err := zeroCopyHTTPCase(40022, func(c net.Conn) error {
		for i := 0; i < 2; i++ {
			if err := readHTTPHeader(c); err != nil {
				return err
			}
			if _, err := io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n"); err != nil {
				return err
			}
		}
		return nil
	}, func(c net.Conn) error {
		f, err := os.CreateTemp("/tmp", "zero-copy-header-")
		if err != nil {
			return err
		}
		defer f.Close()
		defer os.Remove(f.Name())
		header := "GET /zerocopy-hidden HTTP/1.1\r\nHost: native.test\r\n\r\n"
		if _, err := io.WriteString(f, header); err != nil {
			return err
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
		if _, err := io.CopyN(c, f, int64(len(header))); err != nil {
			return err
		}
		if err := readHTTPHeader(c); err != nil {
			return err
		}
		if _, err := io.WriteString(c, strings.ReplaceAll(header, "hidden", "later")); err != nil {
			return err
		}
		return readHTTPHeader(c)
	}); err != nil {
		return err
	}
	if err := zeroCopyChunkedTraffic(); err != nil {
		return err
	}
	listener, err := net.Listen("tcp", "[::]:40026")
	if err != nil {
		return err
	}
	defer listener.Close()
	if err := zeroCopyHTTPWithListener(listener, "10.23.0.1:40026", func(c net.Conn) error {
		if err := readHTTPHeader(c); err != nil {
			return err
		}
		return sendFileText(c, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
	}, func(c net.Conn) error {
		if err := sendFileText(c, "GET /zerocopy-mapped HTTP/1.1\r\nHost: native.test\r\n\r\n"); err != nil {
			return err
		}
		return readHTTPHeader(c)
	}); err != nil {
		return err
	}
	fmt.Fprintln(os.Stdout, "ZERO_COPY_HTTP_DONE fixed_body_requests=3 hidden_header_requests=2 chunked_requests=2 mapped_header_requests=1")
	return nil
}

func zeroCopyHTTPCase(port int, server, client func(net.Conn) error) error {
	listener, err := net.Listen("tcp4", fmt.Sprintf("10.23.0.1:%d", port))
	if err != nil {
		return err
	}
	defer listener.Close()
	return zeroCopyHTTPWithListener(listener, listener.Addr().String(), server, client)
}

func zeroCopyHTTPWithListener(listener net.Listener, address string, server, client func(net.Conn) error) error {
	done := make(chan error, 1)
	go func() {
		c, err := listener.Accept()
		if err != nil {
			done <- err
			return
		}
		defer c.Close()
		if err := c.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
			done <- err
			return
		}
		done <- server(c)
	}()
	c, err := net.Dial("tcp", address)
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return err
	}
	if err := client(c); err != nil {
		return err
	}
	return <-done
}

func readHTTPHeader(c net.Conn) error {
	var header []byte
	var one [1]byte
	for len(header) < 4096 {
		if _, err := io.ReadFull(c, one[:]); err != nil {
			return err
		}
		header = append(header, one[0])
		if bytes.HasSuffix(header, []byte("\r\n\r\n")) {
			return nil
		}
	}
	return fmt.Errorf("HTTP header exceeds fixture limit")
}

func zeroCopyChunkedTraffic() error {
	chunks := "800\r\n" + strings.Repeat("c", 2048) + "\r\n800\r\n" + strings.Repeat("d", 2048) + "\r\n0\r\nTrace-End: yes\r\n\r\n"
	request := "POST /zerocopy-chunked HTTP/1.1\r\nHost: native.test\r\nTransfer-Encoding: chunked\r\n\r\n" + chunks
	response := "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n" + chunks
	return zeroCopyHTTPCase(40024, func(c net.Conn) error {
		reader := bufio.NewReader(c)
		r, err := http.ReadRequest(reader)
		if err != nil {
			return err
		}
		n, err := io.Copy(io.Discard, r.Body)
		if err != nil || n != 4096 {
			return fmt.Errorf("chunked server body %d: %v", n, err)
		}
		if err := r.Body.Close(); err != nil {
			return err
		}
		if err := sendFileText(c, response); err != nil {
			return err
		}
		r, err = http.ReadRequest(reader)
		if err != nil {
			return err
		}
		if err := r.Body.Close(); err != nil {
			return err
		}
		_, err = io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
		return err
	}, func(c net.Conn) error {
		if err := sendFileText(c, request); err != nil {
			return err
		}
		reader := bufio.NewReader(c)
		r, err := http.ReadResponse(reader, &http.Request{Method: "POST"})
		if err != nil {
			return err
		}
		n, err := io.Copy(io.Discard, r.Body)
		if err != nil || n != 4096 {
			return fmt.Errorf("chunked client body %d: %v", n, err)
		}
		if err := r.Body.Close(); err != nil {
			return err
		}
		if _, err := io.WriteString(c, "GET /zerocopy-after-chunk HTTP/1.1\r\nHost: native.test\r\n\r\n"); err != nil {
			return err
		}
		r, err = http.ReadResponse(reader, &http.Request{Method: "GET"})
		if err != nil {
			return err
		}
		return r.Body.Close()
	})
}

func sendFileText(c net.Conn, text string) error {
	f, err := os.CreateTemp("/tmp", "zero-copy-text-")
	if err != nil {
		return err
	}
	defer f.Close()
	defer os.Remove(f.Name())
	if _, err := io.WriteString(f, text); err != nil {
		return err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	_, err = io.CopyN(c, f, int64(len(text)))
	return err
}

func zeroCopyShutdownTraffic() {
	for {
		if _, err := os.Stat("/tmp/zero-copy-shutdown"); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	err := zeroCopyHTTPCase(40028, func(c net.Conn) error {
		if err := readHTTPHeader(c); err != nil {
			return err
		}
		return sendFileText(c, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
	}, func(c net.Conn) error {
		if err := sendFileText(c, "GET /zerocopy-shutdown HTTP/1.1\r\nHost: native.test\r\n\r\n"); err != nil {
			return err
		}
		return readHTTPHeader(c)
	})
	if err != nil {
		fmt.Fprintln(os.Stdout, "FIXTURE_FAILED: zero-copy shutdown:", err)
		return
	}
	fmt.Fprintln(os.Stdout, "ZERO_COPY_SHUTDOWN_DONE")
	if err := os.WriteFile("/tmp/zero-copy-shutdown.done", nil, 0o600); err != nil {
		fmt.Fprintln(os.Stdout, "FIXTURE_FAILED: shutdown marker:", err)
	}
}

func basicEchoTraffic(client *http.Client, connections int) error {
	for _, addr := range []string{"10.23.0.1:18081", "[fd23::1]:18081"} {
		conn, err := net.Dial("udp", addr)
		if err != nil {
			return err
		}
		for i := 0; i < 100; i++ {
			if err := conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
				return err
			}
			if _, err := conn.Write([]byte("udp-i386")); err != nil {
				return err
			}
			buf := make([]byte, 16)
			n, err := conn.Read(buf)
			if err != nil || string(buf[:n]) != "udp-i386" {
				return fmt.Errorf("UDP echo %s: %q %v", addr, buf[:n], err)
			}
		}
		if err := conn.Close(); err != nil {
			return err
		}
	}
	targets := []string{"10.23.0.1:18080", "[fd23::1]:18080"}
	if os.Getenv("NAT_EXPECTED") == "1" {
		targets = append(targets, "10.23.0.2:19080")
	}
	for _, addr := range targets {
		for i := 0; i < connections; i++ {
			resp, err := client.Get("http://" + addr + "/")
			if err != nil {
				return err
			}
			body, err := io.ReadAll(resp.Body)
			closeErr := resp.Body.Close()
			if err != nil || closeErr != nil || string(body) != "hello-i386" {
				return fmt.Errorf("HTTP response %s: %q %v %v", addr, body, err, closeErr)
			}
		}
	}
	return nil
}

func waitForApplicationProbes() error {
	deadline := time.Now().Add(120 * time.Second)
	for {
		if _, err := os.Stat("/tmp/l7-ready"); err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("application probes not ready for fixture traffic")
		}
		time.Sleep(100 * time.Millisecond)
	}
}
