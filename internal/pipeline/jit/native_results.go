// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2026-present Guance, Inc.

package jit

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"unicode/utf8"
)

// PPN1 is an optional in-process transport, not a Point memory layout. Its
// fixed-width descriptors refer only to offsets within this single buffer.
// Everything retained by the result owns Go memory before native free/reuse.
func decodeNativeBatchInto(input []byte, scratch *Batch) (Batch, error) {
	bad := func() (Batch, error) { return Batch{}, errors.New("invalid native result") }
	if len(input) < 32 || len(input) > maxResultBytes ||
		string(input[:4]) != "PPN1" || binary.LittleEndian.Uint16(input[4:6]) != 1 ||
		binary.LittleEndian.Uint16(input[6:8]) != 40 ||
		binary.LittleEndian.Uint64(input[24:32]) != 0 {
		return bad()
	}
	count := binary.LittleEndian.Uint32(input[8:12])
	entries := binary.LittleEndian.Uint32(input[12:16])
	offset := uint64(binary.LittleEndian.Uint32(input[16:20]))
	if count > pointWireMaxItems || entries > maxFrames || entries < count || offset < 32 || offset%8 != 0 ||
		offset+uint64(entries)*40 != uint64(len(input)) ||
		uint64(binary.LittleEndian.Uint32(input[20:24])) != uint64(len(input)) {
		return bad()
	}

	table := input[offset:]
	mutations, err := validateNativePayloadLayout(input, table, offset)
	if err != nil {
		return Batch{}, err
	}
	var batch Batch
	if scratch != nil {
		scratch.ResetForReuse()
		batch = *scratch
	}
	if cap(batch.Records) < int(count) {
		batch.Records = make([]Record, count)
	} else {
		batch.Records = batch.Records[:count]
	}
	batch.Static = nil
	batch.Protocol, batch.EncodedBytes = "native-v1", len(input)
	if cap(batch.operations) < mutations {
		batch.operations = make([]MutationOp, 0, mutations)
	}
	// Each record owns its text separately: retaining one small Point must
	// not pin strings belonging to every other record in a large batch.
	// The encoder appends payloads in record order, ending at the terminal.
	var text string
	textStart, textEnd := uint32(32), uint32(0)
	entryPosition := 0
	current := uint64(0)
	ownedText := func(start, length uint32, raw bool) (string, error) {
		end := uint64(start) + uint64(length)
		if textEnd == 0 {
			for j := entryPosition; j < int(entries); j++ {
				e := table[j*40 : (j+1)*40]
				if binary.LittleEndian.Uint64(e[:8]) == current && binary.LittleEndian.Uint16(e[8:10]) == 262 {
					textEnd = binary.LittleEndian.Uint32(e[32:36])
					break
				}
			}
			if textEnd < textStart || uint64(textEnd) > offset {
				return "", errors.New("invalid native record text boundary")
			}
		}
		if start < textStart || end > uint64(textEnd) {
			return "", errors.New("invalid native text range")
		}
		b := input[start:end]
		if !raw && !utf8.Valid(b) {
			return "", errors.New("invalid native UTF-8")
		}
		if text == "" {
			text = string(input[textStart:textEnd])
		}
		return text[start-textStart : end-uint64(textStart)], nil
	}
	payload := func(start, length uint32) ([]byte, error) {
		end := uint64(start) + uint64(length)
		if start < 32 || end > offset {
			return nil, errors.New("invalid native payload range")
		}
		return input[start:end], nil
	}
	nodes, mutationStart := 0, 0
	for i := range int(entries) {
		entryPosition = i
		e := table[i*40 : (i+1)*40]
		index := binary.LittleEndian.Uint64(e[:8])
		code := binary.LittleEndian.Uint16(e[8:10])
		kind := binary.LittleEndian.Uint16(e[10:12])
		flags := binary.LittleEndian.Uint16(e[12:14])
		codec := binary.LittleEndian.Uint16(e[14:16])
		bits := binary.LittleEndian.Uint64(e[16:24])
		keyStart, keyLen := binary.LittleEndian.Uint32(e[24:28]), binary.LittleEndian.Uint32(e[28:32])
		valueStart, valueLen := binary.LittleEndian.Uint32(e[32:36]), binary.LittleEndian.Uint32(e[36:40])
		if code == 259 && index == ^uint64(0) { // global RuntimeEvent
			if kind != 4 || flags != 0 || codec != 5 || bits != 0 || keyStart != 0 || keyLen != 0 {
				return bad()
			}
			b, err := payload(valueStart, valueLen)
			if err != nil {
				return Batch{}, err
			}
			batch.Diagnostics = append(batch.Diagnostics, append([]byte(nil), b...))
			continue
		}
		if index != current || index >= uint64(count) || batch.Records[index].Status != TerminalNone {
			return bad()
		}
		record := &batch.Records[index]
		if code >= 1 && code <= 14 {
			operation, err := decodeNativeMutation(e, &nodes, ownedText, payload)
			if err != nil {
				return Batch{}, err
			}
			batch.operations = append(batch.operations, operation)
			continue
		}
		if keyStart != 0 || keyLen != 0 || code < 256 || code > 262 {
			return bad()
		}
		b, err := payload(valueStart, valueLen)
		if err != nil {
			return Batch{}, err
		}
		switch code {
		case 258: // emitted Point
			if kind != 1 || flags != 0 || bits != 0 || (codec != PayloadPointJSON && codec != PayloadFlatPoint) {
				return bad()
			}
			record.Emitted = append(record.Emitted, append([]byte(nil), b...))
		case 260: // stdout
			if kind != 3 || flags != 0 || bits != 0 || codec != 4 {
				return bad()
			}
			batch.Diagnostics = append(batch.Diagnostics, append([]byte(nil), b...))
		case 261: // error
			if kind != 3 || flags != 0 || bits != 0 || codec != 5 || record.Error != nil || len(b) == 0 {
				return bad()
			}
			record.Error = append([]byte(nil), b...)
		case 262: // terminal, including an explicitly empty mutation prefix
			if kind != 0 || codec != 0 || valueLen != 0 || bits < uint64(TerminalOK) || bits > uint64(TerminalCancelled) ||
				(flags != 0 && (flags != indexedTerminalCommitPrefixErrorFlag || bits != uint64(TerminalError))) {
				return bad()
			}
			record.Status = TerminalStatus(bits)
			record.CommitPrefixError = flags != 0
			hasMutations := len(batch.operations) != mutationStart
			switch record.Status {
			case TerminalNone:
				return bad()
			case TerminalOK:
				if record.Error != nil || flags != 0 {
					return bad()
				}
			case TerminalError:
				if record.Error == nil || (flags == 0 && hasMutations) {
					return bad()
				}
			case TerminalDropped:
				if record.Error != nil || hasMutations || flags != 0 {
					return bad()
				}
			case TerminalCancelled:
				if record.Error == nil || hasMutations || flags != 0 {
					return bad()
				}
			}
			if record.Status == TerminalOK || record.CommitPrefixError {
				// Use a non-nil empty slice so HasMutations records a valid no-op.
				if batch.operations == nil {
					batch.operations = make([]MutationOp, 0)
				}
				record.Mutations = batch.operations[mutationStart:len(batch.operations):len(batch.operations)]
				record.mutationIndex = index
			}
			if valueStart < textStart {
				return bad()
			}
			textStart, textEnd, text = valueStart, 0, ""
			mutationStart = len(batch.operations)
			current++
		default:
			return Batch{}, fmt.Errorf("unsupported native frame %d", code)
		}
	}
	if current != uint64(count) {
		return bad()
	}
	if scratch != nil {
		*scratch = batch
	}
	return batch, nil
}

// decodeNativeMutation shares the batch's text ownership and node budget.
func decodeNativeMutation(e []byte, nodes *int,
	ownedText func(uint32, uint32, bool) (string, error),
	payload func(uint32, uint32) ([]byte, error),
) (MutationOp, error) {
	bad := func() (MutationOp, error) { return MutationOp{}, errors.New("invalid native result") }
	code := binary.LittleEndian.Uint16(e[8:10])
	kind := binary.LittleEndian.Uint16(e[10:12])
	flags := binary.LittleEndian.Uint16(e[12:14])
	codec := binary.LittleEndian.Uint16(e[14:16])
	bits := binary.LittleEndian.Uint64(e[16:24])
	keyStart, keyLen := binary.LittleEndian.Uint32(e[24:28]), binary.LittleEndian.Uint32(e[28:32])
	valueStart, valueLen := binary.LittleEndian.Uint32(e[32:36]), binary.LittleEndian.Uint32(e[36:40])
	if flags != 0 || codec != 0 {
		return bad()
	}
	if err := pointWireNode(0, nodes); err != nil {
		return MutationOp{}, err
	}
	operation := MutationOp{Kind: MutationOpKind(code)}
	hasKey := code == 1 || code == 2 || code == 3 || code == 4 || code == 13
	var err error
	if hasKey {
		operation.Key, err = ownedText(keyStart, keyLen, true)
		if err != nil {
			return MutationOp{}, err
		}
	} else if keyStart != 0 || keyLen != 0 {
		return bad()
	}
	switch code {
	case 1:
		if kind != 11 {
			if err := pointWireNode(0, nodes); err != nil {
				return MutationOp{}, err
			}
		}
		switch kind {
		case 0, 1, 2:
			if bits != 0 || valueStart != 0 || valueLen != 0 {
				return bad()
			}
			if kind != 0 {
				operation.Value = kind == 2
			}
		case 3, 4, 10:
			if valueStart != 0 || valueLen != 0 {
				return bad()
			}
			switch kind {
			case 3:
				operation.Value = int64(bits)
			case 4:
				operation.Value = math.Float64frombits(bits)
			case 10:
				operation.Value = OpaqueGoUint(bits)
			}
		case 5, 8, 9:
			if bits != 0 {
				return bad()
			}
			v, err := ownedText(valueStart, valueLen, kind != 5)
			if err != nil {
				return MutationOp{}, err
			}
			switch kind {
			case 5:
				operation.Value = v
			case 8:
				operation.Value = RawString(v)
			case 9:
				operation.Value = OpaqueGoBytes(v)
			}
		case 11:
			if bits != 0 {
				return bad()
			}
			b, err := payload(valueStart, valueLen)
			if err != nil {
				return MutationOp{}, err
			}
			c := pointCursor{data: b}
			operation.Value, err = c.value(0, nodes)
			if err != nil {
				return MutationOp{}, err
			}
			if !c.done() {
				return bad()
			}
			switch operation.Value.(type) {
			case []any, map[string]any:
			default:
				return bad()
			}
		default:
			return bad()
		}
	case 2, 4, 9, 11:
		if kind != 0 || bits != 0 || valueStart != 0 || valueLen != 0 {
			return bad()
		}
	case 3, 5, 6, 8, 13, 14:
		expected := uint16(5)
		if code == 13 || code == 14 {
			expected = 8
		}
		if kind != expected || bits != 0 {
			return bad()
		}
		operation.String, err = ownedText(valueStart, valueLen, expected == 8)
		if err != nil {
			return MutationOp{}, err
		}
	case 7:
		if kind != 3 || valueStart != 0 || valueLen != 0 {
			return bad()
		}
		operation.Time = int64(bits)
	case 10:
		if (kind != 1 && kind != 2) || bits != 0 || valueStart != 0 || valueLen != 0 {
			return bad()
		}
		operation.Dropped = kind == 2
	case 12:
		if kind != 12 || bits != 0 {
			return bad()
		}
		b, err := payload(valueStart, valueLen)
		if err != nil {
			return MutationOp{}, err
		}
		points, err := decodeFlatPointsWithNodes(b, nodes)
		if err != nil {
			return MutationOp{}, err
		}
		if len(points) != 1 {
			return bad()
		}
		operation.Point = &points[0]
	}

	return operation, nil
}

// validateNativePayloadLayout bounds total copied data before decoding records.
func validateNativePayloadLayout(input, table []byte, offset uint64) (int, error) {
	bad := func() (int, error) { return 0, errors.New("invalid native result") }
	mutations := 0
	// The encoder appends each key and payload once, in descriptor order.
	// Require that canonical layout before copying any data: in-bounds aliases
	// alone do not bound the amount of memory a malformed table can request.
	payloadEnd := uint64(32)
	for i := range len(table) / 40 {
		e := table[i*40 : (i+1)*40]
		for _, field := range [2]int{24, 32} {
			start := uint64(binary.LittleEndian.Uint32(e[field : field+4]))
			length := uint64(binary.LittleEndian.Uint32(e[field+4 : field+8]))
			if start == 0 {
				if length != 0 {
					return bad()
				}
				continue // no slice for this key or scalar value
			}
			end := start + length
			if start != payloadEnd || end > offset {
				return bad()
			}
			payloadEnd = end
		}
		code := binary.LittleEndian.Uint16(e[8:10])
		if code >= 1 && code <= 14 {
			mutations++
		}
	}
	if (payloadEnd+7)&^uint64(7) != offset {
		return bad()
	}
	for _, value := range input[payloadEnd:offset] {
		if value != 0 {
			return bad()
		}
	}
	return mutations, nil
}
