//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package protodec

import (
	"bytes"
	"encoding/binary"
	"reflect"
	"strconv"
	"testing"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
)

type databaseWireCase struct {
	name              string
	newDecoder        func() ProtoDecPipe
	request, response []byte
}

func databaseWireCases(bodySize int) []databaseWireCase {
	body := bytes.Repeat([]byte("x"), bodySize)
	mysqlReply := append(mysqlPacket(1, []byte{1}), mysqlPacket(2, []byte{3, 'd', 'e', 'f'})...)
	mysqlReply = append(mysqlReply, mysqlPacket(3, []byte{0xfe, 0, 0, 2, 0})...)
	row := []byte{0xfc, byte(bodySize), byte(bodySize >> 8)}
	row = append(row, body...)
	mysqlReply = append(mysqlReply, mysqlPacket(4, row)...)
	mysqlReply = append(mysqlReply, mysqlPacket(5, []byte{0xfe, 0, 0, 2, 0})...)
	pgRow := make([]byte, 6+bodySize)
	binary.BigEndian.PutUint16(pgRow, 1)
	binary.BigEndian.PutUint32(pgRow[2:], uint32(bodySize))
	copy(pgRow[6:], body)
	pgReply := append(pgsqlFrame('D', string(pgRow)), pgsqlFrame('C', "SELECT 1\x00")...)
	pgReply = append(pgReply, pgsqlFrame('Z', "I")...)
	amqpHeader := make([]byte, 14)
	binary.BigEndian.PutUint16(amqpHeader, AMQPBasicClass)
	binary.BigEndian.PutUint64(amqpHeader[4:], uint64(bodySize))
	publish := amqpMethod(1, AMQPBasicClass, 40, 0, 0, 1, 'e', 1, 'k', 0)
	publish = append(publish, amqpFrame(AMQPFrameHeaderType, 1, amqpHeader)...)
	publish = append(publish, amqpFrame(AMQPFrameBodyType, 1, body)...)
	redisReply := []byte("$" + strconv.Itoa(bodySize) + "\r\n")
	redisReply = append(redisReply, body...)
	redisReply = append(redisReply, '\r', '\n')
	return []databaseWireCase{
		{"redis", func() ProtoDecPipe { return &redisDecPipe{} }, []byte("*2\r\n$3\r\nGET\r\n$3\r\nkey\r\n"), redisReply},
		{"mysql", func() ProtoDecPipe { return &mysqlDecPipe{} }, mysqlPacket(0, append([]byte{ComQuery}, []byte("SELECT body FROM test")...)), mysqlReply},
		{"pgsql", func() ProtoDecPipe { return &pgsqlDecPipe{} }, pgsqlFrame('Q', "SELECT body FROM test\x00"), pgReply},
		{"amqp", func() ProtoDecPipe { return &amqpDecPipe{} }, publish, nil},
	}
}

// Model a pooled event buffer that is overwritten immediately after Decode.
// Stable event times allow exact comparison with an unfragmented transaction.
func decodeDatabaseWire(t *testing.T, tc databaseWireCase, cuts []byte, recycle bool) []*ProtoData {
	t.Helper()
	dec := tc.newDecoder()
	scratch := make([]byte, max(len(tc.request), len(tc.response))+32)
	feed := func(direction comm.NICDirection, wire []byte, base uint32) {
		for at, index := 0, 0; at < len(wire); index++ {
			n := len(wire) - at
			if len(cuts) > 0 {
				n = min(n, int(cuts[index%len(cuts)]%64)+1)
			}
			payload := wire[at : at+n]
			if recycle {
				copy(scratch, payload)
				payload = scratch[:n]
			}
			dec.Decode(direction, &comm.NetwrkData{
				Payload: payload, CaptureSize: n, TCPSeq: base + uint32(at),
				TS: uint64(base), TSTail: uint64(base) + 1,
			}, int64(base), nil)
			checkMemoryState(t, dec)
			if recycle {
				if !bytes.Equal(payload, wire[at:at+n]) {
					t.Fatal("decoder mutated its borrowed event")
				}
				for i := range scratch {
					scratch[i] = 0xee
				}
			}
			at += n
		}
	}
	feed(comm.NICDEgress, tc.request, 100)
	feed(comm.NICDIngress, tc.response, 1000)
	got := dec.Export(false)
	checkMemoryState(t, dec)
	if len(got) != 1 {
		t.Fatalf("%s: exported %d transactions, want 1", tc.name, len(got))
	}
	if got[0].KVs.Get(comm.FieldBytesWritten).GetI() != int64(len(tc.request)) ||
		got[0].KVs.Get(comm.FieldBytesRead).GetI() != int64(len(tc.response)) {
		t.Fatalf("%s: incorrect request/response byte accounting", tc.name)
	}
	return got
}

func TestDatabaseRecycledInputKeepsTransactions(t *testing.T) {
	for _, tc := range databaseWireCases(64) {
		t.Run(tc.name, func(t *testing.T) {
			want := decodeDatabaseWire(t, tc, nil, false)
			for _, cuts := range [][]byte{nil, {0}, {2}, {6}, {31}, {1, 7, 63, 2}} {
				got := decodeDatabaseWire(t, tc, cuts, true)
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("cuts=%v changed transaction: got=%+v want=%+v", cuts, got, want)
				}
			}
		})
	}
}

func FuzzDatabaseRecycledInput(f *testing.F) {
	f.Add([]byte{0})
	f.Add([]byte{1, 7, 63, 2})
	cases := databaseWireCases(64)
	f.Fuzz(func(t *testing.T, cuts []byte) {
		if len(cuts) == 0 || len(cuts) > 64 {
			return
		}
		for _, tc := range cases {
			want := decodeDatabaseWire(t, tc, nil, false)
			got := decodeDatabaseWire(t, tc, cuts, true)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("%s: cuts=%v changed transaction", tc.name, cuts)
			}
		}
	})
}

func BenchmarkDatabaseBodyDecode(b *testing.B) {
	for _, tc := range databaseWireCases(32 << 10) {
		b.Run(tc.name, func(b *testing.B) {
			for _, split := range []bool{false, true} {
				name := "whole"
				if split {
					name = "fragmented"
				}
				b.Run(name, func(b *testing.B) {
					b.ReportAllocs()
					b.SetBytes(int64(len(tc.request) + len(tc.response)))
					for b.Loop() {
						dec := tc.newDecoder()
						for _, packet := range []struct {
							direction comm.NICDirection
							wire      []byte
						}{
							{comm.NICDEgress, tc.request}, {comm.NICDIngress, tc.response},
						} {
							step := len(packet.wire)
							if split {
								step = 1024
							}
							for at := 0; at < len(packet.wire); at += step {
								protocolEvent(dec, packet.direction, packet.wire[at:min(at+step, len(packet.wire))], 1)
							}
						}
						if len(dec.Export(false)) != 1 {
							b.Fatal("missing transaction")
						}
					}
				})
			}
		})
	}
}
