//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package netflow

import (
	"encoding/binary"
	"math"
	"net"
	"os"
	"testing"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netrole"

	"github.com/cilium/ebpf"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/conntrack"
	"golang.org/x/sys/unix"
)

func TestNativePacketDirectionRequiresAliasAndSocketLifetime(t *testing.T) {
	if os.Getenv("DK_EBPF_NATIVE_NAT_TESTS") != "1" {
		t.Skip("disposable native VM only")
	}
	require.NoError(t, unix.Setrlimit(unix.RLIMIT_MEMLOCK, &unix.Rlimit{Cur: math.MaxUint64, Max: math.MaxUint64}))
	newMap := func(key, value uint32) *ebpf.Map {
		t.Helper()
		m, err := ebpf.NewMap(&ebpf.MapSpec{Type: ebpf.Hash, KeySize: key, ValueSize: value, MaxEntries: 4})
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, m.Close()) })
		return m
	}
	index, owners, revisions := newMap(44, 64), newMap(8, 152), newMap(44, 32)
	conntrack.SetTupleMap(index, owners, revisions)
	t.Cleanup(func() { conntrack.SetTupleMap(nil) })
	info, err := newConn(ConnL3IPv4, "10.23.0.2", "172.16.161.45", 40000, 30126, 42)
	require.NoError(t, err)
	info.Netns = 7
	flow := flowLedger{Info: *info, Birth: 100, Last: ConnFullStats{Stats: ConnectionStats{Direction: ConnDirectionOutgoing}}}
	key, id := tupleForFlow(flow), flowKey{Socket: 8, Birth: 100}
	diagnosticCache.Lock()
	old := diagnosticCache.State
	diagnosticCache.State = diagnosticState{ClockOffset: 1000, Rows: map[flowKey]diagnosticEntry{id: {Flow: newDiagnosticFlow(flow)}}, Index: map[diagnosticTuple][]flowKey{key: {id}}}
	diagnosticCache.Unlock()
	t.Cleanup(func() { diagnosticCache.Lock(); diagnosticCache.State = old; diagnosticCache.Unlock() })
	// Private CT ABI is asserted independently in TestNATPrivateABI. The real
	// maps here exercise the production marshaler, revision checks and cache.
	tuple := [44]byte{}
	record := [152]byte{}
	value := [64]byte{}
	revision := [32]byte{}
	put16, put32, put64 := binary.LittleEndian.PutUint16, binary.LittleEndian.PutUint32, binary.LittleEndian.PutUint64
	source := diagnosticAddress(net.ParseIP("10.24.0.1"))
	target := diagnosticAddress(net.ParseIP("10.24.0.2"))
	putAddress := func(dst []byte, words [4]uint32) {
		for i, w := range words {
			put32(dst[4*i:], w)
		}
	}
	putAddress(tuple[:], source)
	putAddress(tuple[16:], target)
	put16(tuple[32:], 2967)
	put16(tuple[34:], 45000)
	put32(tuple[36:], 9)
	put16(tuple[40:], unix.AF_INET)
	tuple[42], tuple[43] = unix.IPPROTO_TCP, 1
	put64(record[16:], 110)
	put64(record[24:], 180)
	putAddress(record[32:], info.Saddr)
	putAddress(record[48:], info.Daddr)
	put16(record[64:], 40000)
	put16(record[66:], 30126)
	put32(record[68:], 9)
	put16(record[72:], unix.AF_INET)
	record[74] = unix.IPPROTO_TCP
	put32(record[76:], 1)
	putAddress(record[80:], target)
	put16(record[96:], 45000)
	put32(record[100:], 7)
	put64(record[120:], 10)
	putAddress(record[128:], source)
	put16(record[144:], 2967)
	put64(value[:], 9)
	put64(value[8:], 110)
	putAddress(value[40:], target)
	put16(value[56:], 45000)
	put32(value[60:], 9)
	put64(revision[:], 10)
	put64(revision[16:], 2)
	put64(revision[24:], 1)
	require.NoError(t, owners.Update(uint64(9), &record, ebpf.UpdateAny))
	require.NoError(t, revisions.Update(&tuple, &revision, ebpf.UpdateAny))
	require.NoError(t, index.Update(&tuple, &value, ebpf.UpdateAny))
	lookup := func() (string, bool) {
		return ResolvePacketDirection("10.24.0.1", "10.24.0.2", 2967, 45000, "9", 1120, 1150)
	}
	_, ok := ResolveSocketDirection("10.24.0.1", "10.24.0.2", 2967, 45000, "9", 1150)
	require.False(t, ok)
	role, ok := lookup()
	require.True(t, ok)
	require.Equal(t, DirectionOutgoing, role)
	diagnosticCache.Lock()
	entry := diagnosticCache.State.Rows[id]
	entry.Flow.Last.Stats.Direction = ConnDirectionUnknown
	diagnosticCache.State.Rows[id] = entry
	diagnosticCache.Unlock()
	_, ok = lookup()
	require.False(t, ok, "NAT mapping is identity evidence, not an observed role")
	// The same unique NAT alias may carry a separately disclosed listener hint.
	netrole.TCP.Update(7, []*netrole.TCPListener{{IP: "0.0.0.0", Port: 40000}}, time.Now())
	t.Cleanup(func() { netrole.TCP.Retain(nil) })
	diagnosticCache.Lock()
	entry.Flow.Info.listenerRole = true
	diagnosticCache.State.Rows[id] = entry
	diagnosticCache.Unlock()
	role, sourceKind := ResolvePacketRole("10.24.0.1", "10.24.0.2", 2967, 45000, "9", 1120, 1150)
	require.Equal(t, DirectionIncoming, role)
	require.Equal(t, netrole.Listener, sourceKind)
	_, ok = lookup()
	require.False(t, ok, "NAT listener inference cannot masquerade as connect/accept")
	netrole.TCP.Retain(nil)

	diagnosticCache.Lock()
	entry.Flow.Last.Stats.Direction = ConnDirectionOutgoing
	entry.Flow.Destroy = 140
	diagnosticCache.State.Rows[id] = entry
	diagnosticCache.Unlock()
	_, ok = lookup()
	require.False(t, ok, "retired socket lifetime matched a later packet")
	diagnosticCache.Lock()
	entry.Flow.Destroy = 0
	diagnosticCache.State.Rows[id] = entry
	diagnosticCache.Unlock()
	put64(revision[16:], 4)
	put64(revision[24:], 2)
	require.NoError(t, revisions.Update(&tuple, &revision, ebpf.UpdateAny))
	_, ok = lookup()
	require.False(t, ok, "cached alias survived a zone or owner collision")
}
