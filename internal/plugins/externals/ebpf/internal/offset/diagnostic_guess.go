//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package offset

import (
	"encoding/binary"
	"fmt"
	"os"
	"reflect"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cilium/ebpf"
	"github.com/google/gopacket/afpacket"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
	"golang.org/x/sys/unix"
)

const diagnosticScanBytes = 4096

type diagnosticControl struct {
	PIDTGID uint64
	Port    uint32
	Bytes   uint32
	Socket  uint64
}
type diagnosticSnapshot struct {
	Calls uint64
	Error int64
	Bytes [diagnosticScanBytes]byte
}
type diagnosticPacket struct{ Seq, ACK, Window, Scale, Seen uint32 }

// A candidate must be unique after independent sockets and changed values.
// Matching a zero-filled area or one idle handshake is insufficient evidence.
type diagnosticCandidate struct {
	offsets []int
	samples int
	values  map[uint32]bool
}

func (c *diagnosticCandidate) observe(data []byte, value uint32) {
	if c.samples == 0 {
		for at := 4; at+4 <= len(data); at += 4 {
			c.offsets = append(c.offsets, at)
		}
		c.values = map[uint32]bool{}
	}
	kept := c.offsets[:0]
	for _, at := range c.offsets {
		if at+4 <= len(data) && binary.LittleEndian.Uint32(data[at:at+4]) == value {
			kept = append(kept, at)
		}
	}
	c.offsets = kept
	c.samples++
	c.values[value] = true
}
func (c *diagnosticCandidate) offset() uint64 {
	if c.samples >= 6 && len(c.values) >= 3 && len(c.offsets) == 1 {
		return uint64(c.offsets[0])
	}
	return 0
}

type diagnosticGuesser struct {
	control, snapshots, packets, syn *ebpf.Map
	candidates                       map[string]*diagnosticCandidate
	tid                              uint64
	deadline                         time.Time
	scanBytes                        uint32
}

func (g *diagnosticGuesser) observe(s diagnosticSnapshot, expected map[string]uint32) {
	for name, value := range expected {
		c := g.candidates[name]
		if c == nil {
			c = &diagnosticCandidate{}
			g.candidates[name] = c
		}
		c.observe(s.Bytes[:g.scanBytes], value)
	}
}
func (g *diagnosticGuesser) port(port int) error {
	zero := uint32(0)
	if err := g.control.Update(zero, diagnosticControl{PIDTGID: g.tid, Port: uint32(port), Bytes: g.scanBytes}, ebpf.UpdateAny); err != nil {
		return err
	}
	if err := g.syn.Update(zero, diagnosticSnapshot{}, ebpf.UpdateAny); err != nil {
		return err
	}
	for i := uint32(0); i < 2; i++ {
		if err := g.packets.Update(i, diagnosticPacket{}, ebpf.UpdateAny); err != nil {
			return err
		}
	}
	return nil
}
func (g *diagnosticGuesser) packet() (diagnosticPacket, error) {
	var p diagnosticPacket
	if err := g.packets.Lookup(uint32(1), &p); err != nil {
		return p, err
	}
	if p.Seen&3 != 3 {
		return p, fmt.Errorf("private TCP handshake/window not observed")
	}
	return p, nil
}
func (g *diagnosticGuesser) snapshot(fd int) (diagnosticSnapshot, error) {
	if time.Now().After(g.deadline) {
		return diagnosticSnapshot{}, fmt.Errorf("private TCP self-test deadline exceeded")
	}
	var before, after diagnosticSnapshot
	zero := uint32(0)
	if err := g.snapshots.Lookup(zero, &before); err != nil {
		return after, err
	}
	if _, err := unix.GetsockoptTCPInfo(fd, unix.SOL_TCP, unix.TCP_INFO); err != nil {
		return after, err
	}
	if err := g.snapshots.Lookup(zero, &after); err != nil {
		return after, err
	}
	if after.Error != 0 || after.Calls != before.Calls+1 {
		return after, fmt.Errorf("private socket snapshot was not read: calls=%d error=%d", after.Calls-before.Calls, after.Error)
	}
	return after, nil
}

// This runtime exists only during bounded startup self-tests. Snapshot memory
// never leaves this function, is never cached, and is destroyed before tracing.
func guessNetworkDiagnostics(kernel []bpfutil.ConstantPatch, full, wantRetransmit bool) (map[string]uint64, error) {
	scanBytes, err := diagnosticObjectSize()
	if err != nil {
		return nil, err
	}
	probes := []*bpfutil.HookSpec{
		{ID: bpfutil.HookID{EBPFFuncName: "kprobe__tcp_getsockopt_diagnostics", UID: "network_diagnostic_guess"}, KernelSymbol: "tcp_getsockopt"},
	}
	if full {
		raw, err := afpacket.NewTPacket(afpacket.OptInterface("lo"), afpacket.OptFrameSize(4096), afpacket.OptBlockSize(1<<20), afpacket.OptNumBlocks(1))
		if err != nil {
			return nil, err
		}
		defer raw.Close()
		fd := int(reflect.ValueOf(raw).Elem().FieldByName("fd").Int())
		probes = append(probes, &bpfutil.HookSpec{ID: bpfutil.HookID{EBPFFuncName: "socket__diagnostic_header"}, SocketFD: fd})
		for _, symbol := range []string{"__tcp_transmit_skb", "tcp_transmit_skb"} {
			if found, err := bpfutil.HasKernelSymbol(symbol); err == nil && found {
				probes = append(probes, &bpfutil.HookSpec{ID: bpfutil.HookID{EBPFFuncName: "kprobe__diagnostic_syn", UID: "network_diagnostic_syn"}, KernelSymbol: symbol})
				break
			}
		}
	}
	if wantRetransmit {
		if found, err := bpfutil.HasKernelSymbol("tcp_retransmit_skb"); err == nil && found {
			probes = append(probes, &bpfutil.HookSpec{ID: bpfutil.HookID{EBPFFuncName: "kprobe__diagnostic_retransmit"}, KernelSymbol: "tcp_retransmit_skb"})
		} else {
			wantRetransmit = false
		}
	}
	rt, err := newTCPGuessRuntime(kernel, probes)
	if err != nil {
		return nil, err
	}
	defer rt.Shutdown() //nolint:errcheck
	if err := rt.StartRuntime(); err != nil {
		return nil, err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	g := &diagnosticGuesser{candidates: map[string]*diagnosticCandidate{}, tid: uint64(os.Getpid())<<32 | uint64(unix.Gettid()), deadline: time.Now().Add(8 * time.Second), scanBytes: scanBytes}
	for name, dst := range map[string]**ebpf.Map{"bpfmap_diagnostic_control": &g.control, "bpfmap_diagnostic_snapshot": &g.snapshots, "bpfmap_diagnostic_packets": &g.packets, "bpfmap_diagnostic_syn": &g.syn} {
		m, err := rt.LookupMap(name)
		if err != nil {
			return nil, err
		}
		*dst = m
	}
	if err := g.port(0); err != nil {
		return nil, err
	}
	// Incomplete workloads cannot publish a field confirmed on only one socket.
	if full {
		g.challenge("listener", g.listeners, "offset_sk_ack_backlog", "offset_sk_max_ack_backlog")
		g.challenge("TCP queue", g.tcpQueues, "offset_write_seq", "offset_copied_seq", "offset_tcp_snd_una", "offset_tcp_snd_nxt", "offset_tcp_rcv_nxt", "offset_tcp_snd_wnd")
		g.challenge("socket error", g.socketErrors, "offset_sk_err")
	}
	if wantRetransmit {
		g.challenge("TCP retransmit", g.tcpRetransmits, "offset_tcp_total_retrans")
	}
	result := map[string]uint64{}
	names := []string{}
	for name, c := range g.candidates {
		if offset := c.offset(); offset != 0 {
			result[name] = offset
			names = append(names, name)
		} else {
			l.Debugf("diagnostic field %s unresolved: candidates=%v samples=%d distinct_values=%d", name, c.offsets, c.samples, len(c.values))
		}
	}
	sort.Strings(names)
	l.Infof("network diagnostic offsets verified on private sockets: %v", names)
	return result, nil
}

// Both sources describe the TCP allocation, so scanning cannot cross into the
// next socket even on kernels whose tcp_sock is smaller than the buffer.
func diagnosticObjectSize() (uint32, error) {
	if value, err := bpfutil.ReadFileLimit("/sys/kernel/slab/TCP/object_size", 128); err == nil {
		return parseDiagnosticObjectSize(string(value))
	}
	if data, err := bpfutil.ReadFileLimit("/proc/slabinfo", 1<<20); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 4 && fields[0] == "TCP" {
				return parseDiagnosticObjectSize(fields[3])
			}
		}
	}
	return 0, fmt.Errorf("TCP allocation size metadata unavailable")
}
func parseDiagnosticObjectSize(value string) (uint32, error) {
	n, err := strconv.ParseUint(strings.TrimSpace(value), 10, 32)
	if err != nil || n < 512 || n%4 != 0 {
		return 0, fmt.Errorf("unsupported TCP allocation size %q", strings.TrimSpace(value))
	}
	// Leave the aligned last word outside the mask's wrap point.
	return uint32(min(n, diagnosticScanBytes-4)), nil
}

func (g *diagnosticGuesser) challenge(name string, run func() error, fields ...string) {
	if err := run(); err != nil {
		l.Warnf("%s diagnostic self-test: %v", name, err)
		for _, field := range fields {
			delete(g.candidates, field)
		}
	}
}

func diagnosticSocket() (int, error) {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, 0)
	if err != nil {
		return -1, err
	}
	return fd, nil
}
func diagnosticListener(backlog, buffer int) (int, int, error) {
	fd, err := diagnosticSocket()
	if err != nil {
		return -1, 0, err
	}
	fail := func(err error) (int, int, error) { _ = unix.Close(fd); return -1, 0, err }
	if err := unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_RCVBUF, buffer); err != nil {
		return fail(err)
	}
	if err := unix.Bind(fd, &unix.SockaddrInet4{Addr: [4]byte{127, 0, 0, 2}}); err != nil {
		return fail(err)
	}
	if err := unix.Listen(fd, backlog); err != nil {
		return fail(err)
	}
	sa, err := unix.Getsockname(fd)
	if err != nil {
		return fail(err)
	}
	addr, ok := sa.(*unix.SockaddrInet4)
	if !ok {
		return fail(fmt.Errorf("private listener is not IPv4"))
	}
	return fd, addr.Port, nil
}
func diagnosticPoll(fd int, events int16, deadline time.Time) error {
	timeout := min(int64(1000), time.Until(deadline).Milliseconds())
	if timeout <= 0 {
		return fmt.Errorf("private TCP self-test deadline exceeded")
	}
	p := []unix.PollFd{{Fd: int32(fd), Events: events}}
	if n, err := unix.Poll(p, int(timeout)); err != nil {
		return err
	} else if n != 1 {
		return fmt.Errorf("private TCP self-test timed out")
	}
	return nil
}
func diagnosticConnect(port int, deadline time.Time) (int, error) {
	fd, err := diagnosticSocket()
	if err != nil {
		return -1, err
	}
	err = unix.Connect(fd, &unix.SockaddrInet4{Port: port, Addr: [4]byte{127, 0, 0, 2}})
	if err != nil && err != unix.EINPROGRESS {
		_ = unix.Close(fd)
		return -1, err
	}
	if err := diagnosticPoll(fd, unix.POLLOUT, deadline); err != nil {
		_ = unix.Close(fd)
		return -1, err
	}
	return fd, nil
}
func (g *diagnosticGuesser) listeners() error {
	for _, backlog := range []int{17, 29, 43} {
		if err := g.listener(backlog); err != nil {
			return err
		}
	}
	return nil
}
func (g *diagnosticGuesser) listener(backlog int) error {
	listener, port, err := diagnosticListener(backlog, 8192)
	if err != nil {
		return err
	}
	defer unix.Close(listener) //nolint:errcheck
	clients := []int{}
	defer func() {
		for _, fd := range clients {
			_ = unix.Close(fd)
		}
	}()
	for n := 0; n <= 3; n++ {
		if n > 0 {
			fd, err := diagnosticConnect(port, g.deadline)
			if err != nil {
				return err
			}
			clients = append(clients, fd)
		}
		time.Sleep(10 * time.Millisecond)
		s, err := g.snapshot(listener)
		if err != nil {
			return err
		}
		g.observe(s, map[string]uint32{"offset_sk_ack_backlog": uint32(n), "offset_sk_max_ack_backlog": uint32(backlog)})
	}
	return nil
}

type diagnosticQueues struct{ Out, Unsent, In uint32 }

func readDiagnosticQueues(fd int) (diagnosticQueues, error) {
	var q diagnosticQueues
	for request, dst := range map[uint]*uint32{unix.TIOCOUTQ: &q.Out, unix.SIOCOUTQNSD: &q.Unsent, unix.TIOCINQ: &q.In} {
		value, err := unix.IoctlGetInt(fd, request)
		if err != nil {
			return q, err
		}
		if value < 0 {
			return q, fmt.Errorf("negative TCP self-test queue")
		}
		*dst = uint32(value)
	}
	return q, nil
}
func diagnosticWrite(fd, n int) error {
	return diagnosticSend(fd, n, 0)
}
func diagnosticSend(fd, n, flags int) error {
	data := make([]byte, n)
	if written, err := unix.SendmsgN(fd, data, nil, nil, flags); err != nil {
		return err
	} else if written != n {
		return fmt.Errorf("short private write %d/%d", written, n)
	}
	return nil
}
func diagnosticRead(fd, n int, deadline time.Time) error {
	data := make([]byte, n)
	for left := n; left > 0; {
		if err := diagnosticPoll(fd, unix.POLLIN, deadline); err != nil {
			return err
		}
		got, err := unix.Read(fd, data[:left])
		if err != nil {
			return err
		}
		if got == 0 {
			return fmt.Errorf("private TCP self-test closed early")
		}
		left -= got
	}
	return nil
}
func (g *diagnosticGuesser) tcpQueues() error {
	for _, buffer := range []int{4096, 6144, 8192} {
		if err := g.tcpQueue(buffer); err != nil {
			return err
		}
	}
	return nil
}
func (g *diagnosticGuesser) tcpQueue(buffer int) error {
	listener, port, err := diagnosticListener(17, buffer)
	if err != nil {
		return err
	}
	defer unix.Close(listener) //nolint:errcheck
	if err := g.port(port); err != nil {
		return err
	}
	client, err := diagnosticConnect(port, g.deadline)
	if err != nil {
		return err
	}
	defer unix.Close(client) //nolint:errcheck
	if err := diagnosticPoll(listener, unix.POLLIN, g.deadline); err != nil {
		return err
	}
	server, _, err := unix.Accept4(listener, unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK)
	if err != nil {
		return err
	}
	defer unix.Close(server) //nolint:errcheck
	time.Sleep(20 * time.Millisecond)
	var handshake diagnosticPacket
	if err := g.packets.Lookup(uint32(0), &handshake); err != nil {
		return err
	}
	if handshake.Seen&3 != 3 || handshake.ACK == 0 || handshake.Seq == 0 {
		return fmt.Errorf("private initial TCP sequences unavailable")
	}
	sendBase, recvBase := handshake.Seq, handshake.ACK
	var syn diagnosticSnapshot
	if err := g.syn.Lookup(uint32(0), &syn); err != nil {
		return err
	}
	if syn.Calls == 0 || syn.Error != 0 {
		return fmt.Errorf("private pre-transmit SYN snapshot unavailable")
	}
	g.observe(syn, map[string]uint32{"offset_write_seq": sendBase, "offset_tcp_snd_una": sendBase - 1})
	written, received, read := uint32(0), uint32(0), uint32(0)
	sample := func() error {
		for retry := 0; retry < 5; retry++ {
			before, err := readDiagnosticQueues(client)
			if err != nil {
				return err
			}
			p, err := g.packet()
			if err != nil {
				return err
			}
			s, err := g.snapshot(client)
			if err != nil {
				return err
			}
			after, err := readDiagnosticQueues(client)
			if err != nil {
				return err
			}
			last, err := g.packet()
			if err != nil {
				return err
			}
			if before != after || p.Window != last.Window || before.In != received-read {
				time.Sleep(5 * time.Millisecond)
				continue
			}
			if before.Unsent > before.Out || before.Out > written {
				return fmt.Errorf("inconsistent private TCP queue")
			}
			g.observe(s, map[string]uint32{
				"offset_write_seq": sendBase + written, "offset_copied_seq": recvBase + read,
				"offset_tcp_snd_una": sendBase + written - before.Out, "offset_tcp_snd_nxt": sendBase + written - before.Unsent,
				"offset_tcp_rcv_nxt": recvBase + received, "offset_tcp_snd_wnd": p.Window,
			})
			return nil
		}
		return fmt.Errorf("private TCP snapshot did not settle")
	}
	if err := sample(); err != nil {
		return err
	}
	for _, size := range []int{337, 911} {
		if err := unix.SetsockoptInt(client, unix.SOL_TCP, unix.TCP_QUICKACK, 0); err != nil {
			return err
		}
		if err := diagnosticWrite(server, size); err != nil {
			return err
		}
		received += uint32(size)
		if err := diagnosticPoll(client, unix.POLLIN, g.deadline); err != nil {
			return err
		}
		if err := sample(); err != nil {
			return err
		}
		if err := diagnosticRead(client, size/3, g.deadline); err != nil {
			return err
		}
		read += uint32(size / 3)
		if err := sample(); err != nil {
			return err
		}
		time.Sleep(60 * time.Millisecond)
		if err := sample(); err != nil {
			return err
		}
	}
	if err := unix.SetsockoptInt(client, unix.SOL_TCP, unix.TCP_CORK, 1); err != nil {
		return err
	}
	if err := diagnosticSend(client, 713, unix.MSG_MORE); err != nil {
		return err
	}
	written += 713
	if err := sample(); err != nil {
		return err
	}
	if err := unix.SetsockoptInt(server, unix.SOL_TCP, unix.TCP_QUICKACK, 0); err != nil {
		return err
	}
	if err := unix.SetsockoptInt(client, unix.SOL_TCP, unix.TCP_CORK, 0); err != nil {
		return err
	}
	if err := sample(); err != nil {
		return err
	}
	time.Sleep(60 * time.Millisecond)
	if err := sample(); err != nil {
		return err
	}
	// A full peer window separates snd_nxt from write_seq/pushed_seq even when
	// loopback ACKs are immediate. This also validates a changing advertised window.
	if err := diagnosticWrite(client, 24593); err != nil {
		return err
	}
	written += 24593
	time.Sleep(60 * time.Millisecond)
	if err := sample(); err != nil {
		return err
	}
	// The urgent pointer normally follows snd_una. A private out-of-band byte
	// while the peer window is closed separates these unrelated fields.
	if err := unix.SetsockoptInt(server, unix.SOL_SOCKET, unix.SO_OOBINLINE, 1); err != nil {
		return err
	}
	if err := diagnosticSend(client, 1, unix.MSG_OOB); err != nil {
		return err
	}
	written++
	if err := sample(); err != nil {
		return err
	}
	if err := diagnosticRead(server, int(written), g.deadline); err != nil {
		return err
	}
	time.Sleep(60 * time.Millisecond)
	return sample()
}
func (g *diagnosticGuesser) socketErrors() error {
	for i := 0; i < 3; i++ {
		if err := g.socketError(i%2 == 0); err != nil {
			return err
		}
	}
	return nil
}
func (g *diagnosticGuesser) socketError(reset bool) error {
	listener, port, err := diagnosticListener(17, 8192)
	if err != nil {
		return err
	}
	if !reset {
		_ = unix.Close(listener)
		listener = -1
	}
	defer func() {
		if listener >= 0 {
			_ = unix.Close(listener)
		}
	}()
	client, err := diagnosticConnect(port, g.deadline)
	if err != nil {
		return err
	}
	defer unix.Close(client) //nolint:errcheck
	if reset {
		if err := diagnosticPoll(listener, unix.POLLIN, g.deadline); err != nil {
			return err
		}
		server, _, err := unix.Accept4(listener, unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK)
		if err != nil {
			return err
		}
		s, err := g.snapshot(client)
		if err != nil {
			_ = unix.Close(server)
			return err
		}
		g.observe(s, map[string]uint32{"offset_sk_err": 0})
		err = unix.SetsockoptLinger(server, unix.SOL_SOCKET, unix.SO_LINGER, &unix.Linger{Onoff: 1})
		_ = unix.Close(server)
		if err != nil {
			return err
		}
	}
	if err := diagnosticPoll(client, unix.POLLERR, g.deadline); err != nil {
		return err
	}
	s, err := g.snapshot(client)
	if err != nil {
		return err
	}
	code, err := unix.GetsockoptInt(client, unix.SOL_SOCKET, unix.SO_ERROR)
	if err != nil {
		return err
	}
	expected := int(unix.ECONNREFUSED)
	if reset {
		expected = int(unix.ECONNRESET)
	}
	if code != expected {
		return fmt.Errorf("private error challenge returned %d, expected %d", code, expected)
	}
	g.observe(s, map[string]uint32{"offset_sk_err": uint32(code)})
	s, err = g.snapshot(client)
	if err != nil {
		return err
	}
	g.observe(s, map[string]uint32{"offset_sk_err": 0})
	return nil
}
