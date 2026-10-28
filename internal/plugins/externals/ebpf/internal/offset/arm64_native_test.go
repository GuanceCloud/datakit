//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package offset

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func nativeARM64Offsets(t *testing.T) (*OffsetGuessC, func()) {
	t.Helper()
	if runtime.GOARCH != "arm64" || os.Getenv("DK_EBPF_NATIVE_ARM64_OFFSETS") != "1" {
		t.Skip("requires explicit opt-in on a temporary privileged ARM64 host")
	}
	runtime.LockOSThread()
	t.Cleanup(runtime.UnlockOSThread)
	seed, _, err := GetKernelOffsetGuessFromBTF()
	require.NoError(t, err)
	status := newGuessStatus()
	copyOffset(seed, &status)
	rt, err := NewGuessRuntime(&status, false)
	require.NoError(t, err)
	require.NoError(t, rt.StartRuntime())
	t.Cleanup(func() { require.NoError(t, rt.Shutdown()) })
	return &status, func() {
		require.NoError(t, guessIPv6Cork(rt, &status))
		t.Logf("verified IPv6 cork offset=%d", status.offset_inet_cork_fl)
	}
}

func TestNativeARM64IPv6CorkArguments(t *testing.T) {
	_, check := nativeARM64Offsets(t)
	check()
}

func TestNativeARM64TCPOffsetSnapshot(t *testing.T) {
	if runtime.GOARCH != "arm64" || os.Getenv("DK_EBPF_NATIVE_ARM64_OFFSETS") != "1" {
		t.Skip("requires explicit opt-in on a temporary privileged ARM64 host")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	seed, _, err := GetKernelOffsetGuessFromBTF()
	require.NoError(t, err)
	status := newGuessStatus()
	copyOffset(seed, &status)
	rt, err := NewGuessRuntime(&status, false)
	require.NoError(t, err)
	require.NoError(t, rt.StartRuntime())
	defer func() { require.NoError(t, rt.Shutdown()) }()
	m, err := BpfMapGuessInit(rt)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	port, err := runTCPServer(ctx, "tcp4", "127.0.0.2")
	require.NoError(t, err)
	conn, err := net.DialTCP("tcp4", nil, &net.TCPAddr{IP: net.ParseIP("127.0.0.2"), Port: int(port)})
	require.NoError(t, err)
	defer conn.Close() //nolint:errcheck
	_, err = conn.Write([]byte("offset"))
	require.NoError(t, err)
	file, err := conn.File()
	require.NoError(t, err)
	defer file.Close() //nolint:errcheck
	status.conn_type = ConnL3IPv4 | ConnL4TCP
	require.NoError(t, updateMapGuessStatus(m, &status))
	info, err := unix.GetsockoptTCPInfo(int(file.Fd()), unix.SOL_TCP, unix.TCP_INFO)
	require.NoError(t, err)
	actual, err := readMapGuessStatus(m)
	require.NoError(t, err)
	t.Logf("offsets srtt=%d mdev=%d segs_in=%d segs_out=%d socket_sk=%d; BPF rtt=%d rttvar=%d segs_in=%d segs_out=%d socket_port=%d; TCP_INFO rtt=%d rttvar=%d segs_in=%d segs_out=%d; state=%d process=%q", status.offset_tcp_sk_srtt_us, status.offset_tcp_sk_mdev_us, status.offset_tcp_segs_in, status.offset_tcp_segs_out, status.offset_socket_sk, actual.rtt, actual.rtt_var, actual.segs_in, actual.segs_out, actual.sport_skt, info.Rtt, info.Rttvar, info.Segs_in, info.Segs_out, actual.state, guessProcessName(actual))
	require.NotZero(t, actual.state)
	require.Equal(t, info.Rtt, actual.rtt, "SRTT offset confirmation")
	require.Equal(t, info.Rttvar, actual.rtt_var)
}

func TestNativeARM64KernelOffsetConfirmation(t *testing.T) {
	if runtime.GOARCH != "arm64" || os.Getenv("DK_EBPF_NATIVE_ARM64_OFFSETS") != "1" {
		t.Skip("requires explicit opt-in on a temporary privileged ARM64 host")
	}
	plan, err := ResolveKernelOffsets(nil, false, false)
	require.NoError(t, err)
	require.NotNil(t, plan)
}

func TestNativeARM64ColdKernelOffsetsMatchBTF(t *testing.T) {
	if runtime.GOARCH != "arm64" || os.Getenv("DK_EBPF_NATIVE_ARM64_OFFSETS") != "1" {
		t.Skip("requires explicit opt-in on a temporary privileged ARM64 host")
	}
	expected, _, err := GetKernelOffsetGuessFromBTF()
	require.NoError(t, err)
	t.Setenv(DisableKernelBTFEnv, "1")
	for round := 0; round < 10; round++ {
		seed := newGuessStatus()
		plan, err := confirmKernelOffsets(&seed, false, false)
		require.NoError(t, err, "round %d", round)
		wantValue, gotValue := reflect.ValueOf(*expected), reflect.ValueOf(*plan.Guess)
		fields := 0
		for i := 0; i < wantValue.NumField(); i++ {
			name := wantValue.Type().Field(i).Name
			if strings.HasPrefix(name, "offset_") {
				require.Equal(t, wantValue.Field(i).Uint(), gotValue.Field(i).Uint(), "round %d: %s", round, name)
				fields++
			}
		}
		t.Logf("cold round=%d segs_in=%d segs_out=%d all %d offset fields match BTF", round, plan.Guess.offset_tcp_segs_in, plan.Guess.offset_tcp_segs_out, fields)
	}
}

func TestNativeARM64OldOffsetCacheAccepted(t *testing.T) {
	path := os.Getenv("DK_EBPF_NATIVE_OLD_CACHE")
	if runtime.GOARCH != "arm64" || os.Getenv("DK_EBPF_NATIVE_ARM64_OFFSETS") != "1" || path == "" {
		t.Skip("requires explicit ARM64 opt-in and the preserved old cache artifact")
	}
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "externals"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "externals", "datakit-ebpf.offset"), data, 0600))
	loaded, err := LoadOffset(dir)
	require.NoError(t, err, "old cache must pass architecture/kernel/release/version checks")
	require.Equal(t, uint64(1684), loaded.offset_tcp_segs_in)
	t.Log("old version5 ARM64 cache accepted as seed with segs_in=1684; final startup must correct it to1736")
}

func TestNativeARM64ConntrackOffsetsMatchBTF(t *testing.T) {
	if runtime.GOARCH != "arm64" || os.Getenv("DK_EBPF_NATIVE_ARM64_OFFSETS") != "1" {
		t.Skip("requires explicit opt-in in a private ARM64 network namespace with conntrack active")
	}
	expected, source, err := GetConntrackOffsetFromBTF()
	require.NoError(t, err)
	t.Logf("current BTF %s ct_net=%d ns_inum=%d origin=%d reply=%d", source, expected.offset_ct_net, expected.offset_ct_ns_common_inum, expected.offset_ct_origin_tuple, expected.offset_ct_reply_tuple)
	t.Setenv(DisableKernelBTFEnv, "1")
	_, actual, err := GuessOffsetConntrack(expected)
	require.NoError(t, err)
	require.Equal(t, expected.offset_ct_net, actual.offset_ct_net)
	require.Equal(t, expected.offset_ct_ns_common_inum, actual.offset_ct_ns_common_inum)
	require.Equal(t, expected.offset_ct_origin_tuple, actual.offset_ct_origin_tuple)
	require.Equal(t, expected.offset_ct_reply_tuple, actual.offset_ct_reply_tuple)
}
