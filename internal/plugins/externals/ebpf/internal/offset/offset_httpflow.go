//go:build linux
// +build linux

package offset

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	goruntime "runtime"
	"strconv"
	"syscall"
	"unsafe"

	"github.com/cilium/ebpf"
	"golang.org/x/sys/unix"

	bpfutil "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
)

const (
	httpTaskFilesGuessStart = 256
	httpTaskFilesGuessEnd   = 4096
	httpTaskFilesGuessStep  = int32(unsafe.Sizeof(uintptr(0)))
)

func GuessOffsetHTTPFlow(status *OffsetGuessC) ([]bpfutil.ConstantPatch, error) {
	goruntime.LockOSThread()
	defer goruntime.UnlockOSThread()

	rt, err := NewOffsetHTTPFlowRuntime(status)
	if err != nil {
		return nil, err
	}

	if err := rt.StartRuntime(); err != nil {
		return nil, err
	}
	defer rt.Shutdown() //nolint:errcheck

	m, err := BpfMapGuessHTTPInit(rt)
	if err != nil {
		return nil, err
	}

	offsetHTTP, err := readMapGuessHTTP(m)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	tcp4ServerPort, err := runTCPServer(ctx, "tcp4", listenIPv4)
	if err != nil {
		return nil, err
	}

	serverAddr := net.JoinHostPort(listenIPv4, strconv.Itoa(int(tcp4ServerPort)))

	conn, err := net.Dial("tcp4", serverAddr)
	if err != nil {
		return nil, err
	}

	defer conn.Close() //nolint:errcheck

	tcpConn, ok := conn.(*net.TCPConn)
	if !ok {
		return nil, fmt.Errorf("conv conn to tcp conn")
	}

	connFile, err := tcpConn.File()
	if err != nil {
		return nil, fmt.Errorf("get tcp file failed: %w", err)
	}
	defer connFile.Close() //nolint:errcheck

	offsetHTTP.fd = _Ctype_int(connFile.Fd())
	if laddr, ok := conn.LocalAddr().(*net.TCPAddr); ok {
		offsetHTTP.sport = _Ctype_ushort(laddr.Port)
		if ip4 := laddr.IP.To4(); ip4 != nil {
			offsetHTTP.saddr[3] = binary.LittleEndian.Uint32(ip4)
		}
	}
	if raddr, ok := conn.RemoteAddr().(*net.TCPAddr); ok {
		offsetHTTP.dport = _Ctype_ushort(raddr.Port)
		if ip4 := raddr.IP.To4(); ip4 != nil {
			offsetHTTP.daddr[3] = binary.LittleEndian.Uint32(ip4)
		}
	}

	taskFilesGuesses := taskStructFilesGuessSequence()
	if httpFlowOffsetsReady(status) {
		offsetHTTP.offset_task_struct_files = int32(status.offset_task_struct_files)
		offsetHTTP.offset_files_struct_fdt = int32(status.offset_files_struct_fdt)
		offsetHTTP.offset_socket_file = int32(status.offset_socket_file)
		offsetHTTP.offset_file_private_data = int32(status.offset_file_private_data)
		taskFilesGuesses = append([]int32{offsetHTTP.offset_task_struct_files}, taskFilesGuesses...)
	}
	if len(taskFilesGuesses) == 0 {
		return nil, fmt.Errorf("no task_struct.files guess candidates")
	}

	offsetHTTP.offset_task_struct_files = taskFilesGuesses[0]

	err = updateMapGuessHTTP(m, offsetHTTP)
	if err != nil {
		return nil, err
	}

	l.Debugf("start HTTP flow offset guess: socket_file=%d task_struct_files=%d fd=%d saddr=%#x daddr=%#x sport=%d dport=%d",
		offsetHTTP.offset_socket_file, offsetHTTP.offset_task_struct_files, offsetHTTP.fd,
		offsetHTTP.saddr[3], offsetHTTP.daddr[3], int32(offsetHTTP.sport), int32(offsetHTTP.dport))

	skipCount := 0
	candidateIdx := 0
	lastState := int32(-1)
	lastTaskFiles := offsetHTTP.offset_task_struct_files
	lastFilesFDT := offsetHTTP.offset_files_struct_fdt
	lastPrivateData := offsetHTTP.offset_file_private_data
	for round := 0; round < len(taskFilesGuesses)+32 && skipCount < 20; round++ {
		if round > 0 {
			offsetHTTP, err = readMapGuessHTTP(m)
			if err != nil {
				return nil, err
			}

			if offsetHTTP.state&0b10 == 0 {
				candidateIdx = 0
			} else if offsetHTTP.state&0b1 == 0 && candidateIdx+1 < len(taskFilesGuesses) {
				candidateIdx++
			}

			offsetHTTP.offset_task_struct_files = taskFilesGuesses[candidateIdx]
			offsetHTTP.times = 0
			if err := updateMapGuessHTTP(m, offsetHTTP); err != nil {
				return nil, err
			}
		}

		_, err = unix.GetsockoptTCPInfo(int(connFile.Fd()), syscall.SOL_TCP, syscall.TCP_INFO)
		if err != nil {
			return nil, err
		}
		offsetTmp, err := readMapGuessHTTP(m)
		if err != nil {
			return nil, err
		}

		if offsetTmp.times == 0 {
			skipCount++
			continue
		} else {
			skipCount = 0
		}

		if offsetTmp.state != lastState ||
			offsetTmp.offset_task_struct_files != lastTaskFiles ||
			offsetTmp.offset_files_struct_fdt != lastFilesFDT ||
			offsetTmp.offset_file_private_data != lastPrivateData {
			l.Debugf(
				"HTTP flow offset guess progress: round=%d state=%03b "+
					"task_struct_files=%d files_struct_fdt=%d "+
					"file_private_data=%d socket_sk=%d times=%d",
				round+1, offsetTmp.state, offsetTmp.offset_task_struct_files, offsetTmp.offset_files_struct_fdt,
				offsetTmp.offset_file_private_data, offsetTmp.offset_socket_sk, offsetTmp.times,
			)
			lastState = offsetTmp.state
			lastTaskFiles = offsetTmp.offset_task_struct_files
			lastFilesFDT = offsetTmp.offset_files_struct_fdt
			lastPrivateData = offsetTmp.offset_file_private_data
		}

		if offsetTmp.state == 0b111 {
			break
		}

		offsetTmp.times = 0
		err = updateMapGuessHTTP(m, offsetTmp)
		if err != nil {
			return nil, err
		}
	}

	if skipCount >= 20 {
		l.Warnf("HTTP flow offset guess stalled: task_struct_files=%d files_struct_fdt=%d socket_file=%d file_private_data=%d socket_sk=%d state=%03b",
			offsetHTTP.offset_task_struct_files, offsetHTTP.offset_files_struct_fdt, offsetHTTP.offset_socket_file,
			offsetHTTP.offset_file_private_data, offsetHTTP.offset_socket_sk, offsetHTTP.state)
		return nil, fmt.Errorf("skipCount >= 20")
	}

	offsetHTTP, err = readMapGuessHTTP(m)
	if err != nil {
		return nil, err
	}

	if offsetHTTP.state != 0b111 {
		l.Warnf(
			"HTTP flow offset guess failed: state=%03b task_struct_files=%d "+
				"files_struct_fdt=%d socket_file=%d file_private_data=%d "+
				"socket_sk=%d times=%d fd=%d",
			offsetHTTP.state, offsetHTTP.offset_task_struct_files, offsetHTTP.offset_files_struct_fdt,
			offsetHTTP.offset_socket_file, offsetHTTP.offset_file_private_data, offsetHTTP.offset_socket_sk,
			offsetHTTP.times, offsetHTTP.fd,
		)
		return nil, fmt.Errorf("offset httpflow: failed")
	}

	l.Infof("HTTP flow offsets guessed: task_struct_files=%d files_struct_fdt=%d socket_file=%d file_private_data=%d socket_sk=%d",
		offsetHTTP.offset_task_struct_files, offsetHTTP.offset_files_struct_fdt,
		offsetHTTP.offset_socket_file, offsetHTTP.offset_file_private_data, offsetHTTP.offset_socket_sk)

	// A second socket and FD must reproduce every pointer link. This also
	// prevents an accidental match in an adjacent task/file field being cached.
	confirmConn, err := net.Dial("tcp4", serverAddr)
	if err != nil {
		return nil, err
	}
	defer confirmConn.Close() //nolint:errcheck
	confirmFile, err := confirmConn.(*net.TCPConn).File()
	if err != nil {
		return nil, err
	}
	defer confirmFile.Close() //nolint:errcheck
	confirm := *offsetHTTP
	confirm.fd = _Ctype_int(confirmFile.Fd())
	confirm.sport = _Ctype_ushort(confirmConn.LocalAddr().(*net.TCPAddr).Port)
	confirm.state, confirm.times = 0, 0
	if err := updateMapGuessHTTP(m, &confirm); err != nil {
		return nil, err
	}
	if _, err := unix.GetsockoptTCPInfo(int(confirmFile.Fd()), syscall.SOL_TCP, syscall.TCP_INFO); err != nil {
		return nil, err
	}
	verified, err := readMapGuessHTTP(m)
	if err != nil {
		return nil, err
	}
	if verified.state != 0b111 || verified.offset_task_struct_files != confirm.offset_task_struct_files ||
		verified.offset_files_struct_fdt != confirm.offset_files_struct_fdt ||
		verified.offset_socket_file != confirm.offset_socket_file ||
		verified.offset_file_private_data != confirm.offset_file_private_data ||
		verified.offset_socket_sk != confirm.offset_socket_sk {
		return nil, fmt.Errorf("HTTP flow offsets failed independent FD confirmation")
	}
	patches := append(NewConstHTTPEditor(verified), bpfutil.ConstantPatch{
		Name: "offset_socket_sk", Value: uint64(verified.offset_socket_sk),
	})

	return patches, nil
}

func readMapGuessHTTP(m *ebpf.Map) (*OffsetHTTPFlowC, error) {
	value := OffsetHTTPFlowC{}
	key := uint64(0)
	if err := m.Lookup(&key, unsafe.Pointer(&value)); err != nil { //nolint:gosec
		return nil, err
	} else {
		return &value, nil
	}
}

func updateMapGuessHTTP(m *ebpf.Map, offset *OffsetHTTPFlowC) error {
	key := uint64(0)
	return m.Update(&key, offset, ebpf.UpdateAny)
}

func taskStructFilesGuessSequence() []int32 {
	kernelVersion, err := bpfutil.CurrentKernelVersion()
	if err != nil {
		l.Debugf("read kernel version for HTTP guess ordering failed: %v", err)
	}

	return taskStructFilesGuessSequenceForKernel(kernelVersion)
}

func taskStructFilesGuessSequenceForKernel(kernelVersion uint64) []int32 {
	const (
		start = httpTaskFilesGuessStart
		end   = httpTaskFilesGuessEnd
		step  = httpTaskFilesGuessStep
	)

	anchors := []int32{1880, 2704, 2048, 1536}
	switch {
	case kernelVersion != 0 && kernelVersion < (4<<48):
		anchors = []int32{1880, 2048, 1536, 2704}
	case kernelVersion >= (4<<48|15<<32) && kernelVersion < (5<<48):
		anchors = []int32{2704, 2688, 2720, 1880, 2048}
	}

	sequence := make([]int32, 0, (end-start)/step+1)
	seen := make(map[int32]struct{}, (end-start)/step+1)
	add := func(v int32) {
		if v < start || v >= end || v%step != 0 {
			return
		}
		if _, ok := seen[v]; ok {
			return
		}
		seen[v] = struct{}{}
		sequence = append(sequence, v)
	}

	if step == 4 {
		anchors = []int32{1024, 768, 1280, 1536}
	}
	deltas := []int32{0, -step, step, -2 * step, 2 * step, -4 * step, 4 * step, -8 * step, 8 * step, -64, 64, -128, 128}
	for _, anchor := range anchors {
		for _, delta := range deltas {
			add(anchor + delta)
		}
	}

	for candidate := int32(start); candidate < end; candidate += step {
		add(candidate)
	}

	return sequence
}
