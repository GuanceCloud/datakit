//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l4log

import (
	"encoding/json"
	"reflect"
	"strconv"
	"testing"
	"unsafe"

	"github.com/stretchr/testify/require"
)

func TestCompactPacketHeaderPreservesJSON(t *testing.T) {
	for _, direction := range []int8{0, directionTX, directionRX} {
		for _, mac := range []uint32{0, 1, 2, 257, ^uint32(0)} {
			compact := packetTCPHeader{TXRX: direction, SrcMAC: mac, DstMAC: mac, Seq: ^uint32(0), AckSeq: 0, Win: 65535, Flags: TCPACK | TCPPSH, TS: -100, TCPPayloadSize: 131072}
			legacy := PktTCPHdr{Seq: compact.Seq, AckSeq: compact.AckSeq, Win: compact.Win, Flags: compact.Flags, TS: compact.TS, TCPPayloadSize: int(compact.TCPPayloadSize)}
			switch direction {
			case directionTX:
				legacy.TXRX = "tx"
			case directionRX:
				legacy.TXRX = "rx"
			}
			if mac != 0 {
				legacy.SrcMAC = strconv.FormatUint(uint64(mac), 10)
				legacy.DstMAC = legacy.SrcMAC
			}
			want, err := json.Marshal(legacy)
			require.NoError(t, err)
			got, err := json.Marshal(compact)
			require.NoError(t, err)
			require.Equal(t, string(want), string(got))
		}
	}
	require.Less(t, unsafe.Sizeof(packetTCPHeader{}), unsafe.Sizeof(PktTCPHdr{}))
	typ := reflect.TypeOf(packetTCPHeader{})
	for i := 0; i < typ.NumField(); i++ {
		require.Contains(t, []reflect.Kind{reflect.Int64, reflect.Int8, reflect.Uint32, reflect.Uint8}, typ.Field(i).Type.Kind())
	}
}

func TestDirtyScratchDoesNotRetainRemovedConnections(t *testing.T) {
	cm := newConnMap()
	for i := 0; i < 4096; i++ {
		key := PMeta{SrcIP: "10.0.0.1", SrcPort: uint16(i)}
		cm.insert(key, &PValue{})
		cm.markDirty(key)
	}
	clear(cm.m)
	cm.clearDirty()
	require.Nil(t, cm.dirty)
	require.Nil(t, cm.dirtySet)
}
