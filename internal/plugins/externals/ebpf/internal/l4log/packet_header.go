//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l4log

import "strconv"

// Capture buffers retain numeric MAC references and direction codes. Keeping
// packet arrays free of pointers reduces both live bytes and GC scanning; JSON
// still contains the existing string columns and their original values.
type packetTCPHeader struct {
	TS               int64
	TCPPayloadSize   int64
	Seq, AckSeq, Win uint32
	SrcMAC, DstMAC   uint32
	Flags            TCPFlag
	TXRX             int8
}

func appendPacketMACIndex(buf []byte, index uint32) []byte {
	buf = append(buf, '"')
	if index != 0 {
		buf = strconv.AppendUint(buf, uint64(index), 10)
	}
	return append(buf, '"')
}

func (f packetTCPHeader) appendJSON(buf []byte) []byte {
	direction := ""
	switch f.TXRX {
	case directionTX:
		direction = "tx"
	case directionRX:
		direction = "rx"
	}
	buf = append(buf, '[')
	buf = strconv.AppendQuote(buf, direction)
	buf = append(buf, ',')
	buf = appendPacketMACIndex(buf, f.SrcMAC)
	buf = append(buf, ',')
	buf = appendPacketMACIndex(buf, f.DstMAC)
	buf = append(buf, ',')
	buf = strconv.AppendQuote(buf, f.Flags.String())
	buf = append(buf, ',')
	buf = strconv.AppendUint(buf, uint64(f.Seq), 10)
	buf = append(buf, ',')
	buf = strconv.AppendUint(buf, uint64(f.AckSeq), 10)
	buf = append(buf, ',')
	buf = strconv.AppendInt(buf, f.TCPPayloadSize, 10)
	buf = append(buf, ',')
	buf = strconv.AppendUint(buf, uint64(f.Win), 10)
	buf = append(buf, ',')
	buf = strconv.AppendInt(buf, f.TS, 10)
	return append(buf, ']')
}

func (f packetTCPHeader) MarshalJSON() ([]byte, error) {
	return f.appendJSON(make([]byte, 0, 96)), nil
}
