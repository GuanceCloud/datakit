//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l4log

import (
	"bytes"
	"testing"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
)

func TestH2NegotiatedHeaderTableSize(t *testing.T) {
	dec := NewH2Dec()
	var settings, ack, block, wire bytes.Buffer
	if err := http2.NewFramer(&settings, nil).WriteSettings(http2.Setting{ID: http2.SettingHeaderTableSize, Val: 8192}); err != nil {
		t.Fatal(err)
	}
	if _, err := dec.Decode(false, settings.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := http2.NewFramer(&ack, nil).WriteSettingsAck(); err != nil {
		t.Fatal(err)
	}
	if _, err := dec.Decode(true, ack.Bytes()); err != nil {
		t.Fatal(err)
	}
	encoder := hpack.NewEncoder(&block)
	encoder.SetMaxDynamicTableSizeLimit(8192)
	encoder.SetMaxDynamicTableSize(8192)
	for _, header := range []hpack.HeaderField{{Name: ":method", Value: "GET"}, {Name: ":scheme", Value: "http"}, {Name: ":authority", Value: "review.test"}, {Name: ":path", Value: "/review"}} {
		if err := encoder.WriteField(header); err != nil {
			t.Fatal(err)
		}
	}
	if err := http2.NewFramer(&wire, nil).WriteHeaders(http2.HeadersFrameParam{StreamID: 1, EndStream: true, EndHeaders: true, BlockFragment: block.Bytes()}); err != nil {
		t.Fatal(err)
	}
	frames, err := dec.Decode(true, wire.Bytes())
	t.Logf("negotiated_table=8192 decode_error=%v permanent_failure=%v", err, dec.failed)
	if err != nil || dec.failed || frames == nil || len(frames.Fr) != 1 {
		t.Error("valid negotiated table update disables HTTP2 collection")
	}
}

func TestH2SettingsDirectionAndAckOrdering(t *testing.T) {
	for _, tx := range []bool{false, true} {
		dec := NewH2Dec()
		var block, wire bytes.Buffer
		encoder := hpack.NewEncoder(&block)
		settings := func(direction bool, ack bool, values ...http2.Setting) {
			t.Helper()
			wire.Reset()
			var err error
			if ack {
				err = http2.NewFramer(&wire, nil).WriteSettingsAck()
			} else {
				err = http2.NewFramer(&wire, nil).WriteSettings(values...)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err = dec.Decode(direction, wire.Bytes()); err != nil {
				t.Fatal(err)
			}
		}
		headers := func(size uint32, id uint32) {
			t.Helper()
			block.Reset()
			encoder.SetMaxDynamicTableSizeLimit(size)
			encoder.SetMaxDynamicTableSize(size)
			if err := encoder.WriteField(hpack.HeaderField{Name: ":path", Value: "/same-dictionary"}); err != nil {
				t.Fatal(err)
			}
			wire.Reset()
			if err := http2.NewFramer(&wire, nil).WriteHeaders(http2.HeadersFrameParam{StreamID: id, EndHeaders: true, EndStream: true, BlockFragment: block.Bytes()}); err != nil {
				t.Fatal(err)
			}
			if _, err := dec.Decode(tx, wire.Bytes()); err != nil {
				t.Fatalf("tx=%v table=%d stream=%d: %v", tx, size, id, err)
			}
		}
		baseline := dec.BufferedBytes()
		settings(!tx, false, http2.Setting{ID: http2.SettingHeaderTableSize, Val: 8192})
		settings(tx, true)
		headers(8192, 1)
		// A peer reduction cannot invalidate headers sent before its ACK.
		settings(!tx, false, http2.Setting{ID: http2.SettingHeaderTableSize, Val: 0})
		settings(!tx, false) // even settings without a table change own one ACK
		settings(!tx, false, http2.Setting{ID: http2.SettingHeaderTableSize, Val: 16384})
		headers(8192, 3)
		settings(tx, true)
		headers(0, 5)
		settings(tx, true)
		headers(0, 7)
		settings(tx, true)
		headers(16384, 9)
		headers(16384, 11) // indexed fields must still use the same dictionary
		index := 0
		if !tx {
			index = 1
		}
		if dec.tableBudget[index] != 16384 || dec.tableBudget[1-index] != 4096 || dec.BufferedBytes() < baseline+12288 {
			t.Fatal("settings ACK order/direction or retained table accounting changed")
		}
	}
}

func TestH2AdvertisedTableSizeDoesNotAllocateUnboundedState(t *testing.T) {
	dec := NewH2Dec()
	var wire bytes.Buffer
	if err := http2.NewFramer(&wire, nil).WriteSettings(http2.Setting{ID: http2.SettingHeaderTableSize, Val: ^uint32(0)}); err != nil {
		t.Fatal(err)
	}
	if _, err := dec.Decode(false, wire.Bytes()); err != nil {
		t.Fatal(err)
	}
	if dec.tableBudget[0] != 4096 {
		t.Fatal("advertisement reserved an unbounded table")
	}
	wire.Reset()
	if err := http2.NewFramer(&wire, nil).WriteSettingsAck(); err != nil {
		t.Fatal(err)
	}
	if _, err := dec.Decode(true, wire.Bytes()); err != nil {
		t.Fatal(err)
	}
	if dec.tableBudget[0] != 4096 {
		t.Fatal("advertisement or ACK allocated a table")
	}
	var block bytes.Buffer
	encoder := hpack.NewEncoder(&block)
	encoder.SetMaxDynamicTableSizeLimit(8192)
	encoder.SetMaxDynamicTableSize(8192)
	if err := encoder.WriteField(hpack.HeaderField{Name: ":method", Value: "GET"}); err != nil {
		t.Fatal(err)
	}
	wire.Reset()
	if err := http2.NewFramer(&wire, nil).WriteHeaders(http2.HeadersFrameParam{StreamID: 1, EndHeaders: true, BlockFragment: block.Bytes()}); err != nil {
		t.Fatal(err)
	}
	if _, err := dec.Decode(true, wire.Bytes()); err != nil {
		t.Fatal("large advertisement with a small real table lost valid headers:", err)
	}
}

func TestH2SettingsHistoryDoesNotRetainState(t *testing.T) {
	dec := NewH2Dec()
	var wire bytes.Buffer
	if err := http2.NewFramer(&wire, nil).WriteSettings(); err != nil {
		t.Fatal(err)
	}
	before := dec.BufferedBytes()
	for i := 0; i < 16384; i++ {
		if _, err := dec.Decode(false, wire.Bytes()); err != nil {
			t.Fatal(err)
		}
	}
	if dec.BufferedBytes() != before {
		t.Fatal("SETTINGS without observed ACKs retained a history queue")
	}
}

func TestH2ActualTableUpdateIsBounded(t *testing.T) {
	dec := NewH2Dec()
	var block, wire bytes.Buffer
	encoder := hpack.NewEncoder(&block)
	encoder.SetMaxDynamicTableSizeLimit(2 * http2HeaderBytes)
	encoder.SetMaxDynamicTableSize(2 * http2HeaderBytes)
	if err := encoder.WriteField(hpack.HeaderField{Name: ":path", Value: "/bounded"}); err != nil {
		t.Fatal(err)
	}
	if err := http2.NewFramer(&wire, nil).WriteHeaders(http2.HeadersFrameParam{StreamID: 1, EndHeaders: true, BlockFragment: block.Bytes()}); err != nil {
		t.Fatal(err)
	}
	if _, err := dec.Decode(true, wire.Bytes()); err == nil || !dec.failed || dec.BufferedBytes() != 0 {
		t.Fatal("encoded table escaped its resource bound or retained failed state")
	}
}

func TestH2TableUpdateSurvivesCompletionReordering(t *testing.T) {
	dec := NewH2Dec()
	var wire bytes.Buffer
	// A reader may complete before the writer of the peer's SETTINGS.
	if err := http2.NewFramer(&wire, nil).WriteSettingsAck(); err != nil {
		t.Fatal(err)
	}
	if _, err := dec.Decode(true, wire.Bytes()); err != nil {
		t.Fatal(err)
	}
	wire.Reset()
	if err := http2.NewFramer(&wire, nil).WriteSettings(http2.Setting{ID: http2.SettingHeaderTableSize, Val: 8192}); err != nil {
		t.Fatal(err)
	}
	if _, err := dec.Decode(false, wire.Bytes()); err != nil {
		t.Fatal(err)
	}
	var block bytes.Buffer
	encoder := hpack.NewEncoder(&block)
	encoder.SetMaxDynamicTableSizeLimit(8192)
	encoder.SetMaxDynamicTableSize(8192)
	if err := encoder.WriteField(hpack.HeaderField{Name: ":path", Value: "/reordered"}); err != nil {
		t.Fatal(err)
	}
	wire.Reset()
	if err := http2.NewFramer(&wire, nil).WriteHeaders(http2.HeadersFrameParam{StreamID: 1, EndHeaders: true, BlockFragment: block.Bytes()}); err != nil {
		t.Fatal(err)
	}
	if _, err := dec.Decode(true, wire.Bytes()); err != nil || dec.tableBudget[0] != 8192 {
		t.Fatal("capture completion order lost the actual table update:", err)
	}
}

func TestH2GoAwayReleasesRejectedStreams(t *testing.T) {
	for _, direction := range []int8{directionTX, directionRX} {
		h := NewH2Log()
		w := newTransactionH2Writer()
		seq := map[int8]uint32{directionTX: 100, directionRX: 10000}
		send := func(dir int8, payload []byte) {
			h.Handle(dir, payload, int64(len(payload)), &PktTCPHdr{Seq: seq[dir], TS: 1}, nil, 0, 1)
			seq[dir] += uint32(len(payload))
		}
		send(direction, transactionH2Settings(t))
		for _, id := range []uint32{1, 3} {
			send(direction, w.request(t, id))
		}
		var goaway bytes.Buffer
		if err := http2.NewFramer(&goaway, nil).WriteGoAway(1, http2.ErrCodeNo, nil); err != nil {
			t.Fatal(err)
		}
		peer := directionTX
		if direction == directionTX {
			peer = directionRX
		}
		send(peer, goaway.Bytes())
		if len(h.active) != 1 || h.active[1] == nil || !h.elems[1].hFinished {
			t.Fatal("GOAWAY did not release the rejected stream")
		}
		send(direction, w.request(t, 5))
		if h.findStream(5) != nil || h.h2dec.failed || len(h.active) != 1 {
			t.Fatal("in-flight rejected stream changed accepted ownership after GOAWAY")
		}
	}
}

func TestH2TableBudgetBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name    string
		block   []byte
		want    uint32
		invalid bool
	}{
		{name: "no update", block: []byte{0x82}},
		{name: "zero", block: []byte{0x20}},
		{name: "two updates", block: []byte{0x20, 0x3f, 0xe1, 0x3f, 0x82}, want: 8192},
		{name: "limit", block: []byte{0x3f, 0xe1, 0xff, 0x03}, want: 65536},
		{name: "over limit", block: []byte{0x3f, 0xe2, 0xff, 0x03}, invalid: true},
		{name: "truncated", block: []byte{0x3f, 0x80}, invalid: true},
		{name: "overlong", block: []byte{0x3f, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0}, invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := hpackTableBudget(tc.block)
			if (err != nil) != tc.invalid || got != tc.want {
				t.Fatalf("budget=%d err=%v, want=%d invalid=%v", got, err, tc.want, tc.invalid)
			}
		})
	}
}
