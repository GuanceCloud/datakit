// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package netflow

import (
	"errors"
	"testing"
	"unsafe"

	"github.com/cilium/ebpf"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestSocketFailuresKeepSimultaneousTasksAndDrainOnce(t *testing.T) {
	// A timestamp is a measurement, not a unique event identity. This actual map
	// reproduces the old EEXIST before testing the production composite key.
	legacy, err := ebpf.NewMap(&ebpf.MapSpec{Type: ebpf.Hash, KeySize: 8, ValueSize: 8, MaxEntries: 3})
	if errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) {
		t.Skip("requires BPF map privilege")
	}
	require.NoError(t, err)
	defer legacy.Close() //nolint:errcheck
	stamp, v := uint64(100), uint64(1)
	require.NoError(t, legacy.Update(&stamp, &v, ebpf.UpdateNoExist))
	require.ErrorIs(t, legacy.Update(&stamp, &v, ebpf.UpdateNoExist), unix.EEXIST)

	for _, name := range []string{"bpfmap_connect_failures", "bpfmap_udp_errors"} {
		t.Run(name, func(t *testing.T) {
			mp, err := ebpf.NewMap(&ebpf.MapSpec{Type: ebpf.Hash, KeySize: uint32(unsafe.Sizeof(socketErrorKey{})), ValueSize: uint32(unsafe.Sizeof(failedConnectC{})), MaxEntries: 3})
			require.NoError(t, err)
			defer mp.Close() //nolint:errcheck
			require.Equal(t, uint32(16), mp.KeySize())
			tasks := []uint64{11<<32 | 101, 11<<32 | 102, 12<<32 | 101}
			expected := make(map[uint64]failedConnectC)
			for i, task := range tasks {
				key := socketErrorKey{At: stamp, Task: task}
				value := failedConnectC{Start: 90, End: stamp, Socket: uint64(i + 1), Errno: -111, Actor: uint32(task >> 32)}
				copy(value.Cmd[:], "event-comm")
				expected[value.Socket] = value
				require.NoError(t, mp.Update(&key, unsafe.Pointer(&value), ebpf.UpdateNoExist))
			}
			got := make(map[uint64]failedConnectC)
			drain := socketFailureDrain{disabled: true}
			drain.drain(mp, name, func(value failedConnectC) {
				require.NotContains(t, got, value.Socket)
				got[value.Socket] = value
			})
			require.Equal(t, expected, got)
			drain.drain(mp, name, func(failedConnectC) { t.Error("sample delivered twice") })
		})
	}
}
