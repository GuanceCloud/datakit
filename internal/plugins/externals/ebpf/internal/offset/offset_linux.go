//go:build linux
// +build linux

// Package offset guess c struct offset
package offset

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	goruntime "runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/cilium/ebpf"
	"golang.org/x/sys/unix"

	bpfutil "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
)

const (
	ConnL3Mask = 0xFF // 0xFF
	ConnL3IPv4 = 0x00 // 0x00
	ConnL3IPv6 = 0x01 // 0x01

	ConnL4Mask           = 0xFF00 // 0xFF00
	ConnL4TCP            = 0x0000 // 0x00 << 8
	ConnL4UDP            = 0x0100 // 0x01 << 8
	MAXOFFSET            = 2048
	MINSUCCESS           = 5
	maxKernelGuessRounds = 128
)

var (
	listenIPv4    = "127.0.0.2"
	listenIPv4Arr = [4]uint32{0, 0, 0, 0x0200007F}
)

type Conninfo struct {
	Saddr [4]uint32
	Daddr [4]uint32

	Sport uint16
	Dport uint16

	Meta uint32

	NetNS uint32

	Rtt     uint32
	RttVar  uint32
	SegsIn  uint32
	SegsOut uint32
}

const minKernelVersionB16 = 0x0004000400000000

func NewConstHTTPEditor(offsetHTTP *OffsetHTTPFlowC) []bpfutil.ConstantPatch {
	return []bpfutil.ConstantPatch{
		{
			Name:  "offset_task_struct_files",
			Value: uint64(offsetHTTP.offset_task_struct_files),
		},
		{
			Name:  "offset_files_struct_fdt",
			Value: uint64(offsetHTTP.offset_files_struct_fdt),
		},
		{
			Name:  "offset_socket_file",
			Value: uint64(offsetHTTP.offset_socket_file),
		},
		{
			Name:  "offset_file_private_data",
			Value: uint64(offsetHTTP.offset_file_private_data),
		},
	}
}

func HTTPFlowPatchesFromGuess(offset *OffsetGuessC) []bpfutil.ConstantPatch {
	if offset == nil {
		return nil
	}

	patches := []bpfutil.ConstantPatch{
		{
			Name:  "offset_task_struct_files",
			Value: offset.offset_task_struct_files,
		},
		{
			Name:  "offset_files_struct_fdt",
			Value: offset.offset_files_struct_fdt,
		},
		{
			Name:  "offset_socket_file",
			Value: offset.offset_socket_file,
		},
		{
			Name:  "offset_file_private_data",
			Value: offset.offset_file_private_data,
		},
	}

	if offset.offset_socket_sk != 0 {
		patches = append(patches, bpfutil.ConstantPatch{
			Name:  "offset_socket_sk",
			Value: offset.offset_socket_sk,
		})
	}

	return patches
}

func ApplyConstantPatches(dst *OffsetGuessC, patches []bpfutil.ConstantPatch) {
	if dst == nil || len(patches) == 0 {
		return
	}

	for _, patch := range patches {
		value, ok := patchUint64(patch.Value)
		if !ok {
			continue
		}

		switch patch.Name {
		case "offset_socket_sk":
			dst.offset_socket_sk = value
		case "offset_task_struct_files":
			dst.offset_task_struct_files = value
		case "offset_files_struct_fdt":
			dst.offset_files_struct_fdt = value
		case "offset_socket_file":
			dst.offset_socket_file = value
		case "offset_file_private_data":
			dst.offset_file_private_data = value
		case "offset_ct_net":
			dst.offset_ct_net = value
		case "offset_ct_ns_common_inum":
			dst.offset_ct_ns_common_inum = value
		case "offset_ct_origin_tuple":
			dst.offset_origin_tuple = value
		case "offset_ct_reply_tuple":
			dst.offset_reply_tuple = value
		}
	}
}

func patchUint64(v interface{}) (uint64, bool) {
	switch value := v.(type) {
	case uint64:
		return value, true
	case uint32:
		return uint64(value), true
	case uint16:
		return uint64(value), true
	case uint8:
		return uint64(value), true
	case uint:
		return uint64(value), true
	case int64:
		if value < 0 {
			return 0, false
		}
		return uint64(value), true
	case int32:
		if value < 0 {
			return 0, false
		}
		return uint64(value), true
	case int:
		if value < 0 {
			return 0, false
		}
		return uint64(value), true
	default:
		rv := reflect.ValueOf(v)
		if !rv.IsValid() {
			return 0, false
		}
		kind := rv.Kind()
		if kind >= reflect.Uint && kind <= reflect.Uint64 {
			return rv.Uint(), true
		}
		if kind >= reflect.Int && kind <= reflect.Int64 {
			if rv.Int() < 0 {
				return 0, false
			}
			return uint64(rv.Int()), true
		}
		return 0, false
	}
}

func NewConstEditor(offsetGuess *OffsetGuessC) []bpfutil.ConstantPatch {
	kernelVersion, err := getLinuxKernelVesion()
	if err != nil {
		l.Error(err)
		kernelVersion = minKernelVersionB16
	}
	return []bpfutil.ConstantPatch{
		{Name: "offset_tcp_segs_in", Value: offsetGuess.offset_tcp_segs_in},
		{Name: "offset_tcp_segs_out", Value: offsetGuess.offset_tcp_segs_out},
		{Name: "offset_inet_cork_fl", Value: offsetGuess.offset_inet_cork_fl},
		{
			Name:  "kernel_version",
			Value: kernelVersion,
		},
		{
			Name:  "offset_sk_num",
			Value: offsetGuess.offset_sk_num,
		},
		{
			Name:  "offset_inet_sport",
			Value: offsetGuess.offset_inet_sport,
		},
		{
			Name:  "offset_sk_family",
			Value: offsetGuess.offset_sk_family,
		},
		{
			Name:  "offset_sk_rcv_saddr",
			Value: offsetGuess.offset_sk_rcv_saddr,
		},
		{
			Name:  "offset_sk_daddr",
			Value: offsetGuess.offset_sk_daddr,
		},
		{
			Name:  "offset_sk_v6_rcv_saddr",
			Value: offsetGuess.offset_sk_v6_rcv_saddr,
		},
		{
			Name:  "offset_sk_v6_daddr",
			Value: offsetGuess.offset_sk_v6_daddr,
		},
		{
			Name:  "offset_sk_dport",
			Value: offsetGuess.offset_sk_dport,
		},
		{
			Name:  "offset_tcp_sk_srtt_us",
			Value: offsetGuess.offset_tcp_sk_srtt_us,
		},
		{
			Name:  "offset_tcp_sk_mdev_us",
			Value: offsetGuess.offset_tcp_sk_mdev_us,
		},
		{
			Name:  "offset_flowi4_saddr",
			Value: offsetGuess.offset_flowi4_saddr,
		},
		{
			Name:  "offset_flowi4_daddr",
			Value: offsetGuess.offset_flowi4_daddr,
		},
		{
			Name:  "offset_flowi4_sport",
			Value: offsetGuess.offset_flowi4_sport,
		},
		{
			Name:  "offset_flowi4_dport",
			Value: offsetGuess.offset_flowi4_dport,
		},
		{
			Name:  "offset_flowi6_saddr",
			Value: offsetGuess.offset_flowi6_saddr,
		},
		{
			Name:  "offset_flowi6_daddr",
			Value: offsetGuess.offset_flowi6_daddr,
		},
		{
			Name:  "offset_flowi6_sport",
			Value: offsetGuess.offset_flowi6_sport,
		},
		{
			Name:  "offset_flowi6_dport",
			Value: offsetGuess.offset_flowi6_dport,
		},
		{
			Name:  "offset_sk_net",
			Value: offsetGuess.offset_sk_net,
		},
		{
			Name:  "offset_ns_common_inum",
			Value: offsetGuess.offset_ns_common_inum,
		},
		{
			Name:  "offset_socket_sk",
			Value: offsetGuess.offset_socket_sk,
		},
	}
}

func NewConstEditorTCPSeq(offset *OffsetTCPSeqC) []bpfutil.ConstantPatch {
	return []bpfutil.ConstantPatch{
		{
			Name:  "offset_copied_seq",
			Value: uint64(offset.offset_copied_seq),
		},
		{
			Name:  "offset_write_seq",
			Value: uint64(offset.offset_write_seq),
		},
	}
}

func SetTCPSeqOffset(dst *OffsetGuessC, src *OffsetTCPSeqC) {
	dst.offset_copied_seq = _Ctype_ulonglong(src.offset_copied_seq)
	dst.offset_write_seq = _Ctype_ulonglong(src.offset_write_seq)
}

func GetTCPSeqOffset(offset *OffsetGuessC) *OffsetTCPSeqC {
	return &OffsetTCPSeqC{
		offset_copied_seq: _Ctype_int(offset.offset_copied_seq),
		offset_write_seq:  _Ctype_int(offset.offset_write_seq),
	}
}

// GuessOffset guess the offset of the structure field, such as tcp_sock.srtt_us.
func GuessOffset(rt *bpfutil.Runtime, guessed *OffsetGuessC, ipv6Disabled bool) (*OffsetGuessC, error) {
	goruntime.LockOSThread()
	defer goruntime.UnlockOSThread()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ebpfMapGuess, err := BpfMapGuessInit(rt)
	if err != nil {
		return nil, err
	}

	var s syscall.Stat_t
	var netns uint32 = 0
	if err := syscall.Stat("/proc/self/ns/net", &s); err != nil {
		l.Error(err)
	} else {
		netns = uint32(s.Ino)
	}
	status := newGuessStatus()
	if guessed != nil {
		copyOffset(guessed, &status)
		copySupplementalOffsets(guessed, &status)
	}
	status.pid_tgid = uint64(unix.Getpid())<<32 | uint64(unix.Gettid())

	needTCP4 := true
	needUDP4 := true
	needTCP6 := !ipv6Disabled

	var (
		serverAddr    string
		serverAddrUDP string
		serverAddr6   string
		conninfo      Conninfo
		conninfoUDP   Conninfo
		conninfo6     Conninfo
	)

	if needTCP4 {
		tcp4ServerPort, err := runTCPServer(ctx, "tcp4", listenIPv4, true)
		if err != nil {
			return nil, err
		}
		serverAddr = fmt.Sprintf("%s:%d", listenIPv4, tcp4ServerPort)
		conninfo = Conninfo{
			Dport: tcp4ServerPort,
			Daddr: listenIPv4Arr,
			Meta:  ConnL4TCP | ConnL3IPv4,
			NetNS: netns,
		}
		status.meta = conninfo.Meta
	}

	if needUDP4 {
		udp4ServerPort, err := runUDPServer(ctx, "udp4", listenIPv4)
		if err != nil {
			return nil, err
		}
		serverAddrUDP = fmt.Sprintf("%s:%d", listenIPv4, udp4ServerPort)
		conninfoUDP = Conninfo{
			Dport: udp4ServerPort,
			Daddr: listenIPv4Arr,
			Meta:  ConnL4UDP | ConnL3IPv4,
		}
	}

	if needTCP6 {
		daddr6, ip6 := generateRandomIPv6Address()
		conninfo6 = Conninfo{
			Dport: 57391,
			Daddr: daddr6,
			Meta:  ConnL3IPv6 | ConnL4TCP,
		}
		serverAddr6 = fmt.Sprintf("[%s]:%d", ip6.String(), conninfo6.Dport)
	}

	if err := updateMapGuessStatus(ebpfMapGuess, &status); err != nil {
		return nil, err
	}

	offsetCheck := OffsetCheck{}
	for round := 0; round < maxKernelGuessRounds; round++ {
		if needTCP4 {
			err := guessTCP4(serverAddr, conninfo, ebpfMapGuess, &offsetCheck, &status, round)
			if err != nil {
				return nil, err
			}
		}

		if needTCP6 {
			err = guessTCP6(serverAddr6, conninfo6, ebpfMapGuess, &offsetCheck, &status)
			if err != nil {
				return nil, err
			}
		}

		if needUDP4 {
			err = guessUDP4(serverAddrUDP, conninfoUDP, ebpfMapGuess, &offsetCheck, &status)
			if err != nil {
				return nil, err
			}
		}

		if kernelGuessRequiredReady(&offsetCheck, needTCP4, needUDP4, needTCP6) &&
			kernelGuessOptionalReady(&offsetCheck, needTCP4, needTCP6) {
			newStatus := finalizeKernelGuess(&status)
			clearUnconfirmedKernelOffsets(newStatus, &offsetCheck, needTCP4)
			return newStatus, nil
		}
	}

	l.Warnf(
		"kernel offset guess exhausted after %d rounds: progress[%s] "+
			"status[state=%d err=%s(%d) pid_tgid=%d proc=%q "+
			"inet_sport=%d sk_dport=%d sk_daddr=%d sk_family=%d sk_net=%d "+
			"ns_inum=%d flowi4_saddr=%d flowi4_daddr=%d flowi4_dport=%d socket_sk=%d]",
		maxKernelGuessRounds,
		kernelGuessProgress(&offsetCheck),
		status.state,
		guessErrorString(status.err),
		status.err,
		status.pid_tgid,
		guessProcessName(&status),
		status.offset_inet_sport,
		status.offset_sk_dport,
		status.offset_sk_daddr,
		status.offset_sk_family,
		status.offset_sk_net,
		status.offset_ns_common_inum,
		status.offset_flowi4_saddr,
		status.offset_flowi4_daddr,
		status.offset_flowi4_dport,
		status.offset_socket_sk,
	)

	return nil, fmt.Errorf("guess kernel offsets: exceeded %d rounds", maxKernelGuessRounds)
}

// The entry probe and TCP_INFO are different snapshots. An ACK between them
// must not advance a correct candidate. Keep the existing bounded retry loop.
func tryGuessTCP(status *OffsetGuessC, check *OffsetCheck, conn *Conninfo, which int, before, after *unix.TCPInfo) bool {
	if before.Rtt != after.Rtt || before.Rttvar != after.Rttvar ||
		before.Segs_in != after.Segs_in || before.Segs_out != after.Segs_out || before.Delivered != after.Delivered {
		return false
	}
	if which == GUESS_TCP_SEGS_IN && status.segs_in == before.Segs_in && (before.Segs_in == before.Segs_out || before.Segs_in == before.Delivered) ||
		which == GUESS_TCP_SEGS_OUT && status.segs_out == before.Segs_out && (before.Segs_out == before.Segs_in || before.Segs_out == before.Delivered) {
		// Equal counters cannot confirm a matching field. A stable mismatch
		// still rules out its candidate and must continue the bounded search.
		return false
	}
	return tryGuess(status, check, conn, which)
}

func guessTCP4(serverAddr string, conninfo Conninfo, ebpfMapGuess *ebpf.Map,
	offsetCheck *OffsetCheck, status *OffsetGuessC, round int,
) error {
	if kernelGuessOptionalReady(offsetCheck, true, false) && offsetCheck.skDportOk > MINSUCCESS &&
		offsetCheck.skDaddrOk > MINSUCCESS && offsetCheck.skFamilyOk > MINSUCCESS {
		return nil
	}
	conn, err := net.Dial("tcp4", serverAddr)
	if err != nil {
		return err
	}
	defer conn.Close() //nolint:errcheck
	tcpConn, ok := conn.(*net.TCPConn)
	if !ok {
		return fmt.Errorf("convert connection to TCP")
	}
	conninfo.Sport, err = portFromAddr(tcpConn.LocalAddr())
	if err != nil {
		return err
	}
	// Receiving a greeting before the echo exchanges distinguishes inbound
	// segments from delivered outbound segments, even when both count ACKs.
	// Rotate independently of confirmations, including after an ambiguous sample.
	if err := exerciseTCPGuess(tcpConn, round%4+1); err != nil {
		return err
	}
	connFile, err := tcpConn.File()
	if err != nil {
		return err
	}
	defer connFile.Close() //nolint:errcheck

	// Several candidates can be inspected synchronously on the same socket. A
	// match is counted at most once per socket, so confirmation still requires
	// independent connections with different ports and RTT values.
	// Scan enough candidates on every native ABI. Ending early on 64-bit
	// kernels used to publish zero namespace/RTT offsets and header guesses.
	attempts := 64
	matched := map[int]bool{}
	fields := []struct {
		which     int
		confirmed *uint64
	}{
		{GUESS_INET_SPORT, &offsetCheck.inetSportOk},
		{GUESS_SK_DPORT, &offsetCheck.skDportOk},
		{GUESS_TCP_SK_SRTT_US, &offsetCheck.tcpSkSrttUsOk},
		{GUESS_TCP_SK_MDEV_US, &offsetCheck.tcpSkMdevUsOk},
		{GUESS_SK_DADDR, &offsetCheck.skDaddrOk},
		{GUESS_NS_COMMON_INUM, &offsetCheck.netnsInumOk},
		{GUESS_SK_FAMILY, &offsetCheck.skFamilyOk},
		{GUESS_SOCKET_SK, &offsetCheck.socketSkOK},
		{GUESS_TCP_SEGS_IN, &offsetCheck.tcpSegsInOK},
		{GUESS_TCP_SEGS_OUT, &offsetCheck.tcpSegsOutOK},
	}
	for attempt := 0; attempt < attempts; attempt++ {
		before, err := unix.GetsockoptTCPInfo(int(connFile.Fd()), syscall.SOL_TCP, syscall.TCP_INFO)
		if err != nil {
			return err
		}
		status.conn_type = ConnL3IPv4 | ConnL4TCP
		if err := updateMapGuessStatus(ebpfMapGuess, status); err != nil {
			return err
		}
		tcpInfo, err := unix.GetsockoptTCPInfo(int(connFile.Fd()), syscall.SOL_TCP, syscall.TCP_INFO)
		if err != nil {
			return err
		}
		conninfo.Rtt, conninfo.RttVar = tcpInfo.Rtt, tcpInfo.Rttvar
		conninfo.SegsIn, conninfo.SegsOut = tcpInfo.Segs_in, tcpInfo.Segs_out
		actual, err := readMapGuessStatus(ebpfMapGuess)
		if err != nil {
			return err
		}
		if actual.state == 0 {
			return fmt.Errorf("TCP offset probe missed event: pid_tgid=%d process=%q; check probe availability and hostPID/--pid=host for container deployment", actual.pid_tgid, guessProcessName(actual))
		}
		pending := false
		for _, field := range fields {
			if *field.confirmed > MINSUCCESS || matched[field.which] {
				continue
			}
			if tryGuessTCP(actual, offsetCheck, &conninfo, field.which, before, tcpInfo) {
				matched[field.which] = true
			} else {
				pending = true
			}
		}
		copyOffset(actual, status)
		if status.offset_sk_dport > MAXOFFSET || status.offset_sk_daddr > MAXOFFSET ||
			status.offset_sk_family > MAXOFFSET || status.offset_socket_sk > MAXOFFSET ||
			status.offset_inet_sport > MAXOFFSET || status.offset_tcp_sk_srtt_us > MAXOFFSET ||
			status.offset_tcp_sk_mdev_us > MAXOFFSET || status.offset_sk_net > MAXOFFSET ||
			status.offset_tcp_segs_in > MAXOFFSET || status.offset_tcp_segs_out > MAXOFFSET {
			return fmt.Errorf("TCP offset discovery exceeded %d bytes: progress[%s] offsets[sport=%d dport=%d daddr=%d family=%d socket_sk=%d srtt=%d mdev=%d net=%d segs_in=%d segs_out=%d]", MAXOFFSET, kernelGuessProgress(offsetCheck), status.offset_inet_sport, status.offset_sk_dport, status.offset_sk_daddr, status.offset_sk_family, status.offset_socket_sk, status.offset_tcp_sk_srtt_us, status.offset_tcp_sk_mdev_us, status.offset_sk_net, status.offset_tcp_segs_in, status.offset_tcp_segs_out)
		}
		if !pending {
			break
		}
	}
	return nil
}

func guessTCP6(serverAddr6 string, conninfo6 Conninfo, ebpfMapGuess *ebpf.Map,
	offsetCheck *OffsetCheck, status *OffsetGuessC,
) error {
	if offsetCheck.skV6DaddrOk > MINSUCCESS && offsetCheck.skFamilyOk > MINSUCCESS {
		return nil
	}
	status.conn_type = ConnL3IPv6 | ConnL4TCP
	if err := updateMapGuessStatus(ebpfMapGuess, status); err != nil {
		return err
	}
	time.Sleep(time.Millisecond * 10)

	if conn, err := net.DialTimeout("tcp6", serverAddr6, time.Millisecond*10); err == nil {
		tcpConn, ok := conn.(*net.TCPConn)
		if !ok {
			return fmt.Errorf("conv conn to tcp conn")
		}
		if err := tcpConn.SetLinger(0); err != nil {
			return err
		}
		if err := conn.Close(); err != nil {
			return err
		}
	}

	var err error
	statusAct, err := readMapGuessStatus(ebpfMapGuess)
	if err != nil {
		return err
	}

	if statusAct.state == 0 { // lost
		l.Warnf(
			"kernel offset guess tcp6 probe missed event: pid_tgid=%d proc=%q conn=%s err=%s(%d) offsets[sk_v6_daddr=%d sk_family=%d]",
			statusAct.pid_tgid,
			guessProcessName(statusAct),
			serverAddr6,
			guessErrorString(statusAct.err),
			statusAct.err,
			status.offset_sk_v6_daddr,
			status.offset_sk_family,
		)
		time.Sleep(time.Millisecond * 20)
		return nil
	}
	tryGuess(statusAct, offsetCheck, &conninfo6, GUESS_SK_V6_DADDR)
	tryGuess(statusAct, offsetCheck, &conninfo6, GUESS_SK_FAMILY)
	copyOffset(statusAct, status)
	if status.offset_sk_v6_daddr > MAXOFFSET ||
		status.offset_sk_family > MAXOFFSET {
		l.Error(status)
		return fmt.Errorf("guesss tcp6: offset > MAXOFFSET")
	}
	if err = updateMapGuessStatus(ebpfMapGuess, status); err != nil {
		return err
	}

	return nil
}

func guessUDP4(serverAddrUDP string, conninfoUDP Conninfo, ebpfMapGuess *ebpf.Map,
	offsetCheck *OffsetCheck, status *OffsetGuessC,
) error {
	if offsetCheck.flowi4DaddrOk > MINSUCCESS &&
		offsetCheck.flowi4SaddrOk > MINSUCCESS &&
		offsetCheck.flowi4DportOk > MINSUCCESS {
		return nil
	}
	status.conn_type = ConnL3IPv4 | ConnL4UDP
	if err := updateMapGuessStatus(ebpfMapGuess, status); err != nil {
		return err
	}
	time.Sleep(time.Millisecond * 10)
	conn, err := net.Dial("udp4", serverAddrUDP)
	if err != nil {
		return err
	}

	srcIP := net.ParseIP(strings.Split(conn.LocalAddr().String(), ":")[0])
	if srcIP != nil {
		srcIP = srcIP.To16()
	}
	if srcIP == nil {
		return fmt.Errorf("src ip: %s", conn.LocalAddr().String())
	}

	ip4arr := *(*[4]uint32)(unsafe.Pointer(&srcIP[0])) //nolint:gosec
	conninfoUDP.Saddr = [4]uint32{0, 0, 0, ip4arr[3]}
	_, err = conn.Write([]byte("guess flowi4"))
	if err != nil {
		return err
	}
	if err = conn.Close(); err != nil {
		return err
	}
	statusAct, err := readMapGuessStatus(ebpfMapGuess)
	if err != nil {
		return err
	}
	if statusAct.state == 0 { // lost
		l.Warnf(
			"kernel offset guess udp4 probe missed event: pid_tgid=%d proc=%q conn=%s err=%s(%d) offsets[flowi4_saddr=%d flowi4_daddr=%d flowi4_dport=%d]",
			statusAct.pid_tgid,
			guessProcessName(statusAct),
			serverAddrUDP,
			guessErrorString(statusAct.err),
			statusAct.err,
			status.offset_flowi4_saddr,
			status.offset_flowi4_daddr,
			status.offset_flowi4_dport,
		)
		time.Sleep(time.Millisecond * 20)
		return nil
	}

	tryGuess(statusAct, offsetCheck, &conninfoUDP, GUESS_FLOWI4_DADDR)
	tryGuess(statusAct, offsetCheck, &conninfoUDP, GUESS_FLOWI4_SADDR)
	tryGuess(statusAct, offsetCheck, &conninfoUDP, GUESS_FLOWI4_DPORT)
	copyOffset(statusAct, status)
	if status.offset_flowi4_daddr > MAXOFFSET ||
		status.offset_flowi4_saddr > MAXOFFSET ||
		status.offset_flowi4_dport > MAXOFFSET {
		l.Error(status)
		return fmt.Errorf("guess upd4: offset > MAXOFFSET")
	}
	if err = updateMapGuessStatus(ebpfMapGuess, status); err != nil {
		return err
	}
	return nil
}

const tcpGuessPayload = "offset"

// More than the maximum IPv4 TCP MSS makes the inbound challenge asymmetric
// even on loopback, whose MSS can exceed an ordinary ethernet packet.
const tcpGuessGreetingBytes = 192 << 10

func exerciseTCPGuess(conn *net.TCPConn, exchanges int) error {
	// Bound the new reads on these private startup sockets. Normal traffic
	// never enters this path.
	if err := conn.SetDeadline(time.Now().Add(8 * time.Second)); err != nil {
		return err
	}
	defer conn.SetDeadline(time.Time{}) //nolint:errcheck
	raw, err := conn.SyscallConn()
	if err != nil {
		return err
	}
	var optionErr error
	if err := raw.Control(func(fd uintptr) {
		optionErr = unix.SetsockoptInt(int(fd), unix.IPPROTO_TCP, unix.TCP_QUICKACK, 0)
	}); err != nil {
		return err
	}
	if optionErr != nil {
		return optionErr
	}
	if _, err := io.CopyN(io.Discard, conn, tcpGuessGreetingBytes); err != nil {
		return err
	}
	var reply [len(tcpGuessPayload)]byte
	for i := 0; i < exchanges; i++ {
		if _, err := io.WriteString(conn, tcpGuessPayload); err != nil {
			return err
		}
		if _, err := io.ReadFull(conn, reply[:]); err != nil {
			return err
		}
	}
	return nil
}

func runTCPServer(ctx context.Context, network, address string, echo ...bool) (uint16, error) {
	if ctx == nil {
		return 0, fmt.Errorf("nil context")
	}

	netListen, err := net.Listen(network, address+":0")
	if err != nil {
		return 0, err
	}

	addr := netListen.Addr().String()

	l.Debug("start the tcp server to guess the offset: ", addr)
	serverPort, err := portFromAddr(netListen.Addr())
	if err != nil {
		_ = netListen.Close()
		return 0, err
	}

	go func() {
		<-ctx.Done()
		if err := netListen.Close(); err != nil {
			l.Error(err)
		}
	}()

	var greeting []byte
	if len(echo) != 0 && echo[0] {
		greeting = make([]byte, tcpGuessGreetingBytes)
	}
	go func() {
		for {
			conn, err := netListen.Accept()
			if err != nil {
				return
			}

			if tp, ok := conn.(*net.TCPConn); ok {
				// send RST to avoid generating a lot of TIME_WAIT
				if err := tp.SetLinger(0); err != nil {
					_ = conn.Close()
					l.Error(err)
					continue
				}
				if len(echo) != 0 && echo[0] {
					if _, err := tp.Write(greeting); err == nil {
						_, _ = io.Copy(tp, tp)
					}
				} else {
					// Other offset fixtures retain the original discard behavior.
					_, _ = io.Copy(io.Discard, tp)
				}
			}

			if err = conn.Close(); err != nil {
				l.Error(err)
				return
			}
		}
	}()

	return serverPort, nil
}

func runUDPServer(ctx context.Context, network, addr string) (uint16, error) {
	if ctx == nil {
		return 0, fmt.Errorf("nil context")
	}

	netListen, err := net.ListenPacket(network, net.JoinHostPort(addr, "0"))
	if err != nil {
		return 0, err
	}
	serverPort, err := portFromAddr(netListen.LocalAddr())
	if err != nil {
		_ = netListen.Close()
		return 0, err
	}
	go func() {
		<-ctx.Done()
		if err := netListen.Close(); err != nil {
			l.Error(err)
		}
	}()

	go func() {
		p := make([]byte, 2048)
		for {
			// Closing the socket on cancellation wakes this blocking read.
			// Short polling deadlines kept a CPU busy during offset discovery.
			if _, _, err := netListen.ReadFrom(p); err != nil {
				return
			}
		}
	}()

	return serverPort, nil
}

func portFromAddr(addr net.Addr) (uint16, error) {
	if addr == nil {
		return 0, fmt.Errorf("nil local address")
	}
	_, portStr, err := net.SplitHostPort(addr.String())
	if err != nil {
		return 0, err
	}
	port, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil {
		return 0, err
	}
	return uint16(port), nil
}

func DumpOffset(dir string, offset *OffsetGuessC) error {
	dirpath := filepath.Join(dir, "externals")
	offsetPath := filepath.Join(dirpath, "datakit-ebpf.offset")

	offsetStr, err := dumpOffset(*offset)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(dirpath, 0o750); err != nil {
		return err
	}

	if existing, err := bpfutil.ReadFileLimit(offsetPath, 64<<10); err == nil && string(existing) == offsetStr { //nolint:gosec
		return nil
	}

	fp, err := os.CreateTemp(dirpath, "datakit-ebpf.offset.*")
	if err != nil {
		return err
	}
	tmpPath := fp.Name()
	defer func() {
		if err := os.Remove(tmpPath); err != nil && !os.IsNotExist(err) {
			l.Error(err)
		}
	}()

	if _, err := fp.Write([]byte(offsetStr)); err != nil {
		if closeErr := fp.Close(); closeErr != nil {
			l.Error(closeErr)
		}
		return err
	}
	if err := fp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, offsetPath); err != nil {
		return err
	}
	return nil
}

func LoadOffset(dir string) (*OffsetGuessC, error) {
	dirpath := filepath.Join(dir, "externals")
	offsetPath := filepath.Join(dirpath, "datakit-ebpf.offset")
	offsetByte, err := bpfutil.ReadFileLimit(offsetPath, 64<<10) //nolint:gosec
	if err != nil {
		return nil, err
	}
	offset, err := loadOffset(string(offsetByte))
	if err != nil {
		return nil, err
	}
	return &offset, err
}
