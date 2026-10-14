// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2026-present Guance, Inc.

package jit

import (
	"encoding/binary"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
)

type nativeTestEntry struct {
	record                   uint64
	code, kind, flags, codec uint16
	bits                     uint64
	key, value               []byte
}

func nativeTestBatch(count uint32, entries ...nativeTestEntry) []byte {
	b := make([]byte, 0, 32)
	b = append(b, make([]byte, 32)...)
	copy(b, "PPN1")
	binary.LittleEndian.PutUint16(b[4:6], 1)
	binary.LittleEndian.PutUint16(b[6:8], 40)
	binary.LittleEndian.PutUint32(b[8:12], count)
	binary.LittleEndian.PutUint32(b[12:16], uint32(len(entries)))
	table := make([]byte, 40*len(entries))
	for i, e := range entries {
		d := table[i*40 : (i+1)*40]
		binary.LittleEndian.PutUint64(d[:8], e.record)
		binary.LittleEndian.PutUint16(d[8:10], e.code)
		binary.LittleEndian.PutUint16(d[10:12], e.kind)
		binary.LittleEndian.PutUint16(d[12:14], e.flags)
		binary.LittleEndian.PutUint16(d[14:16], e.codec)
		binary.LittleEndian.PutUint64(d[16:24], e.bits)
		if e.key != nil {
			binary.LittleEndian.PutUint32(d[24:28], uint32(len(b)))
			binary.LittleEndian.PutUint32(d[28:32], uint32(len(e.key)))
			b = append(b, e.key...)
		}
		if e.value != nil || e.code >= 256 {
			binary.LittleEndian.PutUint32(d[32:36], uint32(len(b)))
			binary.LittleEndian.PutUint32(d[36:40], uint32(len(e.value)))
			b = append(b, e.value...)
		}
	}
	for len(b)%8 != 0 {
		b = append(b, 0)
	}
	binary.LittleEndian.PutUint32(b[16:20], uint32(len(b)))
	b = append(b, table...)
	binary.LittleEndian.PutUint32(b[20:24], uint32(len(b)))
	return b
}
func TestNativeResultValuesOwnMemory(t *testing.T) {
	input := nativeTestBatch(1,
		nativeTestEntry{code: 1, kind: 5, key: []byte("text"), value: []byte("hello")},
		nativeTestEntry{code: 1, kind: 8, key: []byte{255}, value: []byte{254}},
		nativeTestEntry{code: 1, kind: 3, key: []byte("int"), bits: math.MaxUint64},
		nativeTestEntry{code: 1, kind: 4, key: []byte("float"), bits: math.Float64bits(1.5)},
		nativeTestEntry{code: 1, kind: 9, key: []byte("bytes"), value: []byte{253}},
		nativeTestEntry{code: 1, kind: 10, key: []byte("uint"), bits: math.MaxUint64},
		nativeTestEntry{code: 262, bits: 1})
	b, err := decodeNativeBatchInto(input, nil)
	if err != nil {
		t.Fatal(err)
	}
	ops := b.Records[0].Mutations
	clear(input)
	expected := []any{"hello", RawString(string([]byte{254})), int64(-1), 1.5, OpaqueGoBytes(string([]byte{253})), OpaqueGoUint(math.MaxUint64)}
	for i, v := range expected {
		if !reflect.DeepEqual(ops[i].Value, v) {
			t.Fatalf("value %d: %#v", i, ops[i].Value)
		}
	}
	if ops[0].Key != "text" || ops[1].Key != string([]byte{255}) {
		t.Fatal("retained native keys")
	}
}
func TestNativeResultAllMutationAndTerminalKinds(t *testing.T) {
	pt, err := EncodeFlatPoints([]Point{{Version: 1, Category: "logging", Measurement: "child"}})
	if err != nil {
		t.Fatal(err)
	}
	b := nativeTestBatch(2,
		nativeTestEntry{code: 2, key: []byte("field")},
		nativeTestEntry{code: 4, key: []byte("tag")},
		nativeTestEntry{code: 3, kind: 5, key: []byte("tag"), value: []byte("v")},
		nativeTestEntry{code: 13, kind: 8, key: []byte("raw"), value: []byte{255}},
		nativeTestEntry{code: 5, kind: 5, value: []byte("logging")},
		nativeTestEntry{code: 6, kind: 5, value: []byte("name")},
		nativeTestEntry{code: 14, kind: 8, value: []byte{255}},
		nativeTestEntry{code: 7, kind: 3, bits: 123},
		nativeTestEntry{code: 8, kind: 5, value: []byte("status")},
		nativeTestEntry{code: 9},
		nativeTestEntry{code: 10, kind: 2},
		nativeTestEntry{code: 11},
		nativeTestEntry{code: 12, kind: 12, value: pt},
		nativeTestEntry{code: 261, kind: 3, codec: 5, value: []byte("{}")},
		nativeTestEntry{code: 262, bits: 3, flags: 1},
		nativeTestEntry{record: 1, code: 262, bits: 2})
	result, err := decodeNativeBatchInto(b, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Records[0].Mutations) != 13 || !result.Records[0].CommitPrefixError || result.Records[1].Status != TerminalDropped {
		t.Fatal(result)
	}
}
func TestNativeResultRejectsMalformedBoundsAndLifecycle(t *testing.T) {
	good := nativeTestBatch(1, nativeTestEntry{code: 1, kind: 5, key: []byte("k"), value: []byte("v")}, nativeTestEntry{code: 262, bits: 1})
	for i := 0; i < len(good); i++ {
		if _, err := decodeNativeBatchInto(good[:i], nil); err == nil {
			t.Fatalf("accepted truncation %d", i)
		}
	}
	cases := [][]byte{
		nativeTestBatch(1, nativeTestEntry{code: 262, bits: 3}),
		nativeTestBatch(1, nativeTestEntry{code: 1, kind: 3, key: []byte("k")}, nativeTestEntry{code: 262, bits: 2}),
		nativeTestBatch(1, nativeTestEntry{code: 262, bits: 1}, nativeTestEntry{code: 262, bits: 1}),
		nativeTestBatch(1, nativeTestEntry{code: 1, kind: 5, key: []byte("k"), value: []byte{255}}, nativeTestEntry{code: 262, bits: 1}),
		nativeTestBatch(1, nativeTestEntry{code: 1, kind: 99, key: []byte("k")}, nativeTestEntry{code: 262, bits: 1}),
	}
	for i, b := range cases {
		if _, err := decodeNativeBatchInto(b, nil); err == nil {
			t.Fatalf("accepted malformed case %d", i)
		}
	}
	off := binary.LittleEndian.Uint32(good[16:20])
	for _, field := range []int{24, 28, 32, 36} {
		b := append([]byte(nil), good...)
		binary.LittleEndian.PutUint32(b[int(off)+field:int(off)+field+4], math.MaxUint32)
		if _, err := decodeNativeBatchInto(b, nil); err == nil {
			t.Fatalf("accepted invalid descriptor offset %d", field)
		}
	}
}
func TestNativeResultScratchValuesSurviveReuse(t *testing.T) {
	var scratch Batch
	b, err := decodeNativeBatchInto(nativeTestBatch(1, nativeTestEntry{code: 1, kind: 5, key: []byte("key"), value: []byte(strings.Repeat("a", 9000))}, nativeTestEntry{code: 262, bits: 1}), &scratch)
	if err != nil {
		t.Fatal(err)
	}
	value := b.Records[0].Mutations[0].Value
	_, err = decodeNativeBatchInto(nativeTestBatch(1, nativeTestEntry{code: 262, bits: 1}), &scratch)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(value, strings.Repeat("a", 9000)) {
		t.Fatal("scratch reuse invalidated text")
	}
}

func TestNativeResultTextIsBoundedByItsRecord(t *testing.T) {
	input := nativeTestBatch(2,
		nativeTestEntry{code: 1, kind: 5, key: []byte("large"), value: []byte(strings.Repeat("a", 1<<20))},
		nativeTestEntry{code: 262, bits: 1},
		nativeTestEntry{record: 1, code: 1, kind: 5, key: []byte("small"), value: []byte("kept")},
		nativeTestEntry{record: 1, code: 262, bits: 1})
	batch, err := decodeNativeBatchInto(input, nil)
	if err != nil {
		t.Fatal(err)
	}
	kept := batch.Records[1].Mutations[0].Value
	table := int(binary.LittleEndian.Uint32(input[16:20]))
	malformed := append([]byte(nil), input...)
	// A later record must not borrow an earlier record's data owner.
	first := binary.LittleEndian.Uint32(input[table+32 : table+36])
	binary.LittleEndian.PutUint32(malformed[table+2*40+32:table+2*40+36], first)
	if _, err := decodeNativeBatchInto(malformed, nil); err == nil {
		t.Fatal("accepted cross-record text range")
	}
	clear(input)
	if kept != "kept" {
		t.Fatal("retained text changed")
	}
}

func TestNativeResultSubpointsShareBatchNodeBudget(t *testing.T) {
	items := make([]any, 10_000)
	for i := range items {
		items[i] = int64(1)
	}
	child, err := EncodeFlatPoints([]Point{{Version: 1, Category: "logging", Measurement: "child", Fields: map[string]any{"items": items}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, count := range []int{99, 101} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			entries := make([]nativeTestEntry, count+1)
			for i := range count {
				entries[i] = nativeTestEntry{code: 12, kind: 12, value: child}
			}
			entries[count] = nativeTestEntry{code: 262, bits: uint64(TerminalOK)}
			result, err := decodeNativeBatchInto(nativeTestBatch(1, entries...), nil)
			if count == 99 {
				if err != nil {
					t.Fatal(err)
				}
				if len(result.Records[0].Mutations) != count {
					t.Fatal("lost subpoints")
				}
			} else if err == nil {
				t.Fatal("accepted child Points exceeding the cumulative node budget")
			} else if !strings.Contains(err.Error(), "node") {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestNativeResultRejectsAliasedPayloadBeforeScratchReset(t *testing.T) {
	child, err := EncodeFlatPoints([]Point{{Version: 1, Category: "logging", Measurement: "child", Fields: map[string]any{"message": strings.Repeat("x", 1<<20)}}})
	if err != nil {
		t.Fatal(err)
	}
	entries := make([]nativeTestEntry, 81)
	for i := 0; i < 80; i++ {
		entries[i] = nativeTestEntry{code: 258, kind: 1, codec: PayloadFlatPoint, value: []byte{}}
	}
	entries[0].value = child
	entries[80] = nativeTestEntry{code: 262, bits: uint64(TerminalOK)}
	input := nativeTestBatch(1, entries...)
	table := int(binary.LittleEndian.Uint32(input[16:20]))
	start := binary.LittleEndian.Uint32(input[table+32 : table+36])
	for i := 1; i < 80; i++ {
		binary.LittleEndian.PutUint32(input[table+i*40+32:table+i*40+36], start)
		binary.LittleEndian.PutUint32(input[table+i*40+36:table+i*40+40], uint32(len(child)))
	}
	var scratch Batch
	initial, err := decodeNativeBatchInto(nativeTestBatch(1, nativeTestEntry{code: 1, kind: 5, key: []byte("k"), value: []byte("kept")}, nativeTestEntry{code: 262, bits: 1}), &scratch)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodeNativeBatchInto(input, &scratch); err == nil {
		t.Fatal("accepted alias expansion")
	}
	if initial.Records[0].Mutations[0].Value != "kept" {
		t.Fatal("allocated or reset scratch before rejecting invalid ranges")
	}
	if _, err := decodeNativeBatchInto(nativeTestBatch(1, nativeTestEntry{code: 262, bits: 1}), &scratch); err != nil {
		t.Fatal(err)
	}
}

func TestNativeResultPayloadRangesAreCanonical(t *testing.T) {
	good := nativeTestBatch(1,
		nativeTestEntry{code: 1, kind: 5, key: []byte("first"), value: []byte("abc")},
		nativeTestEntry{code: 1, kind: 5, key: []byte("second"), value: []byte("def")},
		nativeTestEntry{code: 262, bits: 1})
	table := int(binary.LittleEndian.Uint32(good[16:20]))
	for _, field := range []int{24, 32} {
		input := append([]byte(nil), good...)
		// The second descriptor reuses an earlier key/string rather than
		// consuming its own data. Both slices individually fit in the buffer.
		previous := binary.LittleEndian.Uint32(input[table+field : table+field+4])
		binary.LittleEndian.PutUint32(input[table+40+field:table+40+field+4], previous)
		if _, err := decodeNativeBatchInto(input, nil); err == nil {
			t.Fatal("accepted overlapping key/value")
		}
	}
	if _, err := decodeNativeBatchInto(good, nil); err != nil {
		t.Fatal(err)
	}
	empty := nativeTestBatch(1,
		nativeTestEntry{code: 1, kind: 5, key: []byte(""), value: []byte("")},
		nativeTestEntry{code: 262, bits: 1})
	if _, err := decodeNativeBatchInto(empty, nil); err != nil {
		t.Fatal("rejected contiguous zero-length slices:", err)
	}
	// The table alignment is the only unreferenced data, and must be zero.
	padding := nativeTestBatch(1, nativeTestEntry{code: 1, kind: 5, key: []byte("k"), value: []byte("v")}, nativeTestEntry{code: 262, bits: 1})
	table = int(binary.LittleEndian.Uint32(padding[16:20]))
	padding[table-1] = 1
	if _, err := decodeNativeBatchInto(padding, nil); err == nil {
		t.Fatal("accepted non-zero alignment padding")
	}
}
