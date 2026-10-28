//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package netflow

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/cilium/ebpf"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	dkebpf "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/c"
)

// Explicit opt-in: these unpinned maps never attach programs or observe traffic.
func TestNativeMapCapacityMemoryAndReadmission(t *testing.T) {
	if os.Getenv("DK_EBPF_MAP_CAPACITY_TESTS") != "1" {
		t.Skip("requires an isolated privileged Linux test environment")
	}
	require.NoError(t, unix.Setrlimit(unix.RLIMIT_MEMLOCK, &unix.Rlimit{Cur: ^uint64(0), Max: ^uint64(0)}))
	parent, err := os.ReadFile("/proc/self/cgroup")
	require.NoError(t, err)
	_, group, _ := strings.Cut(strings.TrimSpace(string(parent)), "0::")
	cg := filepath.Join("/sys/fs/cgroup", fmt.Sprintf("dk-ebpf-map-sizing-%d", os.Getpid()))
	require.NoError(t, os.Mkdir(cg, 0755))
	t.Cleanup(func() {
		require.NoError(t, os.WriteFile(filepath.Join("/sys/fs/cgroup", strings.TrimPrefix(group, "/"), "cgroup.procs"), []byte(strconv.Itoa(os.Getpid())), 0644))
		require.NoError(t, os.Remove(cg))
	})
	require.NoError(t, os.WriteFile(filepath.Join(cg, "cgroup.procs"), []byte(strconv.Itoa(os.Getpid())), 0644))
	kernelBytes := func() uint64 {
		b, e := os.ReadFile(filepath.Join(cg, "memory.stat"))
		require.NoError(t, e)
		for _, line := range strings.Split(string(b), "\n") {
			f := strings.Fields(line)
			if len(f) == 2 && f[0] == "kernel" {
				n, e := strconv.ParseUint(f[1], 10, 64)
				require.NoError(t, e)
				return n
			}
		}
		t.Fatal("memory.stat kernel unavailable")
		return 0
	}
	object, err := dkebpf.NetFlowBin()
	require.NoError(t, err)
	collection, err := ebpf.LoadCollectionSpecFromReader(bytes.NewReader(object))
	require.NoError(t, err)
	require.Equal(t, uint32(unsafe.Sizeof(kernelFlowSnapshot{})), collection.Maps["bpfmap_flows"].ValueSize)
	require.Equal(t, uint32(unsafe.Sizeof(flowFaults{})), collection.Maps["bpfmap_flow_faults"].ValueSize)
	names := []string{"bpfmap_flows", "bpfmap_flow_faults", "bpfmap_sockets", "bpfmap_udp_cork"}
	for _, capacity := range []uint32{65536, 131072, 262144} {
		t.Run(strconv.Itoa(int(capacity)), func(t *testing.T) {
			time.Sleep(100 * time.Millisecond)
			before := kernelBytes()
			var maps []*ebpf.Map
			defer func() {
				for _, m := range maps {
					require.NoError(t, m.Close())
				}
			}()
			var payload uint64
			for _, name := range names {
				// Size and flags come from the shipped BPF object, not the larger
				// userspace snapshot that also embeds the dependent fault payload.
				spec := collection.Maps[name].Copy()
				spec.MaxEntries = capacity
				m, e := ebpf.NewMap(spec)
				require.NoError(t, e)
				maps = append(maps, m)
				payload += uint64(spec.KeySize+spec.ValueSize) * uint64(capacity)
			}
			time.Sleep(100 * time.Millisecond)
			allocated := kernelBytes()
			for i, m := range maps {
				key, value := make([]byte, m.KeySize()), make([]byte, m.ValueSize())
				if names[i] == "bpfmap_flows" {
					meta := unsafe.Offsetof(flowKey{}.Conn) + unsafe.Offsetof(ConnectionInfoC{}.meta)
					binary.LittleEndian.PutUint32(key[meta:], ConnL4TCP)
				}
				for n := uint32(0); n < capacity; n++ {
					binary.LittleEndian.PutUint64(key, uint64(n))
					require.NoError(t, m.Update(key, value, ebpf.UpdateNoExist))
				}
				binary.LittleEndian.PutUint64(key, uint64(capacity))
				require.Error(t, m.Update(key, value, ebpf.UpdateNoExist), "overflow must be observable")
				binary.LittleEndian.PutUint64(key, 0)
				require.NoError(t, m.Delete(key))
				binary.LittleEndian.PutUint64(key, uint64(capacity))
				require.NoError(t, m.Update(key, value, ebpf.UpdateNoExist), "deleted capacity must be reusable")
			}
			time.Sleep(100 * time.Millisecond)
			full := kernelBytes()
			// Use the production retirement path at full capacity. Independent
			// deletes alone cannot prove dependent fault records are reclaimed.
			store := kernelFlowStore{mp: maps[0], faults: maps[1]}
			for n := uint64(1); n <= 1024; n++ {
				key := flowKey{Socket: n, Conn: ConnectionInfoC{meta: ConnL4TCP}}
				fault := faultKey{Socket: n}
				require.NoError(t, store.remove(key))
				require.ErrorIs(t, maps[0].Lookup(&key, &kernelFlowSnapshot{}), ebpf.ErrKeyNotExist)
				require.ErrorIs(t, maps[1].Lookup(&fault, &flowFaults{}), ebpf.ErrKeyNotExist)
				key.Socket, fault.Socket = uint64(capacity)+n, uint64(capacity)+n
				require.NoError(t, maps[0].Update(&key, &kernelFlowSnapshot{}, ebpf.UpdateNoExist))
				require.NoError(t, maps[1].Update(&fault, &flowFaults{}, ebpf.UpdateNoExist))
			}
			key := flowKey{Socket: uint64(capacity) + 1025, Conn: ConnectionInfoC{meta: ConnL4TCP}}
			fault := faultKey{Socket: key.Socket}
			require.Error(t, maps[0].Update(&key, &kernelFlowSnapshot{}, ebpf.UpdateNoExist), "flow table must still be at its capacity")
			require.Error(t, maps[1].Update(&fault, &flowFaults{}, ebpf.UpdateNoExist), "dependent fault table must still be at its capacity")
			t.Logf("capacity=%d maps=4 raw_payload_mib=%.2f kernel_allocated_mib=%.2f kernel_full_mib=%.2f overflow=rejected delete_then_readmit=ok production_retire_readmit=1024",
				capacity, float64(payload)/(1<<20), float64(int64(allocated)-int64(before))/(1<<20), float64(int64(full)-int64(before))/(1<<20))
		})
	}
}

// Run each capacity in a fresh process so a previous Go heap cannot mask RSS.
func TestNativeConnectionStateMemory(t *testing.T) {
	if os.Getenv("DK_EBPF_MAP_CAPACITY_TESTS") != "1" {
		t.Skip("explicit memory benchmark")
	}
	capacity, err := strconv.Atoi(os.Getenv("DK_EBPF_STATE_CAPACITY"))
	require.NoError(t, err)
	require.Contains(t, []int{65536, 131072, 262144}, capacity)
	rss := func() int64 {
		b, e := os.ReadFile("/proc/self/status")
		require.NoError(t, e)
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "VmRSS:") {
				v, e := strconv.ParseInt(strings.Fields(line)[1], 10, 64)
				require.NoError(t, e)
				return v * 1024
			}
		}
		t.Fatal("RSS unavailable")
		return 0
	}
	debug.FreeOSMemory()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	beforeRSS := rss()
	core := newFlowCore(2 * capacity)
	raw := flowSnapshot{Stats: ConnectionStatsC{sent_bytes: 1000, recv_bytes: 200, direction: ConnDirectionOutgoing},
		TCP: ConnectionTCPStatsC{rtt: 1000}}
	for i := 0; i < capacity; i++ {
		key, _ := testFlow(uint64(i+1), uint64(i+1), uint16(10000+i%50000), 4000)
		key.Conn.netns = uint32(100 + i%100)
		info := ReadConnInfo(&key.Conn, [4]uint32{}, 0)
		info.ProcessName, info.ServiceName = "go-biz-finance-center", "go-biz-finance-center"
		require.NoError(t, core.observe(&core.state, key, raw, info, false))
	}
	debug.FreeOSMemory()
	runtime.ReadMemStats(&after)
	afterRSS := rss()
	require.Len(t, core.state.Flows, capacity)
	t.Logf("active_connections=%d frames=%d heap_alloc_delta_mib=%.2f rss_delta_mib=%.2f rss_total_mib=%.2f",
		capacity, len(core.state.Frames), float64(int64(after.HeapAlloc)-int64(before.HeapAlloc))/(1<<20),
		float64(afterRSS-beforeRSS)/(1<<20), float64(afterRSS)/(1<<20))
	runtime.KeepAlive(core)
}
