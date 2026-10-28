//go:build linux

package l7flow

import (
	"errors"
	"unsafe"

	"github.com/cilium/ebpf"
)

// A missing key returns a zero identity; a map error is distinct from a closed
// socket. Only the immutable generation is read from the mutable kernel value.
type socketLifetimeReader struct {
	lookup     func(uint64) (CUniID, error)
	maxEntries uint32
}

func newSocketLifetimeReader(socketMap *ebpf.Map) *socketLifetimeReader {
	return &socketLifetimeReader{maxEntries: socketMap.MaxEntries(), lookup: func(socket uint64) (CUniID, error) {
		var state cSkInf
		// Generated LP64 layout is checked on both word sizes. Direct lookup also
		// avoids binary.Read reflection into the generated unexported fields.
		if err := socketMap.Lookup(unsafe.Pointer(&socket), unsafe.Pointer(&state)); err != nil {
			if errors.Is(err, ebpf.ErrKeyNotExist) {
				return CUniID{}, nil
			}
			return CUniID{}, err
		}
		return state.uni_id, nil
	}}
}
