// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package ddtrace

import (
	"errors"

	"github.com/tinylib/msgp/msgp"
)

const (
	// The container budget admits a 4096-span batch with metadata while bounding
	// memory reserved from length headers independently of HTTP body size.
	maxMsgpackElements       = 1 << 20
	maxMsgpackContainerBytes = 16 << 20
	maxMsgpackDepth          = 64
	arrayElementBytes        = 24
	mapEntryBytes            = 64
)

var errMsgpackStructureLimit = errors.New("msgpack structure exceeds DDTrace decode limit")

// validateMsgpackStructure walks one MsgPack value before the decoders allocate
// slices or maps from untrusted length headers. Its fixed stack also bounds the
// recursion depth of msgp.Skip calls in generated decoders.
func validateMsgpackStructure(bts []byte) error {
	var remaining [maxMsgpackDepth]uint64
	remaining[0] = 1
	depth := 0
	pending := uint64(1)
	var elements, containerBytes uint64

	for pending > 0 {
		if remaining[depth] == 0 {
			depth--
			continue
		}
		if len(bts) == 0 {
			return msgp.ErrShortBytes
		}
		remaining[depth]--
		pending--
		elements++

		var count, minBytes, slotBytes uint64
		kind := msgp.NextType(bts)
		if kind == msgp.ArrayType {
			n, rest, err := msgp.ReadArrayHeaderBytes(bts)
			if err != nil {
				return err
			}
			bts = rest
			count, minBytes, slotBytes = uint64(n), 1, arrayElementBytes
		} else if kind == msgp.MapType {
			n, rest, err := msgp.ReadMapHeaderBytes(bts)
			if err != nil {
				return err
			}
			bts = rest
			count, minBytes, slotBytes = uint64(n), 2, mapEntryBytes
		} else {
			var err error
			bts, err = msgp.Skip(bts)
			if err != nil {
				return err
			}
			continue
		}

		if count > uint64(len(bts))/minBytes {
			return msgp.ErrShortBytes
		}
		children := count * minBytes // Map keys and values are separate MsgPack elements.
		estimatedBytes := count * slotBytes
		if elements+pending+children > maxMsgpackElements ||
			containerBytes+estimatedBytes > maxMsgpackContainerBytes {
			return errMsgpackStructureLimit
		}
		pending += children
		containerBytes += estimatedBytes
		if children > 0 {
			if depth+1 == maxMsgpackDepth {
				return errMsgpackStructureLimit
			}
			depth++
			remaining[depth] = children
		}
	}
	return nil
}
