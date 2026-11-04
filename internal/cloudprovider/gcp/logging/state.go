// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package logging

import (
	"bufio"
	"container/heap"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

const (
	MaxSeenEntries = 100000
	MaxSeenBytes   = 16 << 20
	// Account for map/heap entries as well as key bytes. This is a conservative
	// accounting budget, not a bound on the entire process heap.
	seenEntryOverhead = 96
	maxStateFileBytes = 128 << 20
)

type State struct {
	Watermark time.Time        `json:"watermark"`
	Seen      map[string]int64 `json:"seen"`
	Evicted   uint64           `json:"-"`
	order     seenHeap
	bytes     int
}

type seenEntry struct {
	key string
	at  int64
}
type seenHeap []seenEntry

func (h seenHeap) Len() int           { return len(h) }
func (h seenHeap) Less(i, j int) bool { return h[i].at < h[j].at }
func (h seenHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *seenHeap) Push(x any)        { *h = append(*h, x.(seenEntry)) }
func (h *seenHeap) Pop() any {
	n := len(*h) - 1
	v := (*h)[n]
	(*h)[n] = seenEntry{}
	*h = (*h)[:n]
	return v
}

func (s *State) Remember(key string, at int64) {
	if s.Seen == nil {
		s.Seen = make(map[string]int64)
	}
	if _, ok := s.Seen[key]; ok {
		return
	}
	size := len(key) + seenEntryOverhead
	if size > MaxSeenBytes {
		s.Evicted++
		return
	}
	for len(s.Seen) >= MaxSeenEntries || s.bytes+size > MaxSeenBytes {
		s.removeOldest()
		s.Evicted++
	}
	s.Seen[key] = at
	s.bytes += size
	heap.Push(&s.order, seenEntry{key: key, at: at})
}
func (s *State) removeOldest() {
	entry := heap.Pop(&s.order).(seenEntry)
	delete(s.Seen, entry.key)
	s.bytes -= len(entry.key) + seenEntryOverhead
}
func (s *State) Prune(now time.Time, overlap time.Duration) {
	cutoff := now.Add(-overlap * 2).Unix()
	for len(s.order) > 0 && s.order[0].at < cutoff {
		s.removeOldest()
	}
}
func AdvanceWatermark(s *State, now time.Time) {
	if s != nil && now.After(s.Watermark) {
		s.Watermark = now
	}
}

func LoadState(path string) (State, error) {
	state := State{Seen: map[string]int64{}}
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	defer f.Close() //nolint:errcheck
	info, err := f.Stat()
	if err != nil {
		return State{}, err
	}
	if info.Size() > maxStateFileBytes {
		return State{}, fmt.Errorf("cloud logging state exceeds %d bytes", maxStateFileBytes)
	}
	d := newBoundedDecoder(io.LimitReader(f, maxStateFileBytes+1))
	if err := d.delim('{'); err != nil {
		return State{}, err
	}
	for d.more() {
		key, err := d.token()
		if err != nil {
			return State{}, err
		}
		switch key {
		case "watermark":
			if err := d.decode(&state.Watermark); err != nil {
				return State{}, err
			}
		case "seen":
			token, err := d.token()
			if err != nil {
				return State{}, err
			}
			if token == nil {
				continue
			}
			if token != json.Delim('{') {
				return State{}, fmt.Errorf("cloud logging seen state must be an object")
			}
			for d.more() {
				key, err := d.token()
				if err != nil {
					return State{}, err
				}
				text, ok := key.(string)
				if !ok {
					return State{}, fmt.Errorf("invalid cloud logging state key")
				}
				var at int64
				if err := d.decode(&at); err != nil {
					return State{}, err
				}
				state.Remember(text, at)
			}
			if err := d.delim('}'); err != nil {
				return State{}, err
			}
		default:
			var ignored json.RawMessage
			if err := d.decode(&ignored); err != nil {
				return State{}, err
			}
		}
	}
	if err := d.delim('}'); err != nil {
		return State{}, err
	}
	if err := d.finish(); err != nil {
		return State{}, err
	}
	return state, nil
}

// SaveState keeps the existing JSON schema but serializes one key at a time.
// The old file remains usable if writing or closing its replacement fails.
func SaveState(path string, state State) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".gcp-cloud-logging-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) //nolint:errcheck
	w := bufio.NewWriterSize(f, 32*1024)
	err = writeState(w, state)
	if err == nil {
		err = w.Flush()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
func writeState(w *bufio.Writer, state State) error {
	enc := json.NewEncoder(w)
	_, _ = w.WriteString(`{"watermark":`)
	if err := enc.Encode(state.Watermark); err != nil {
		return err
	}
	_, _ = w.WriteString(`,"seen":{`)
	first := true
	for key, at := range state.Seen {
		if !first {
			_ = w.WriteByte(',')
		}
		first = false
		if err := enc.Encode(key); err != nil {
			return err
		}
		_ = w.WriteByte(':')
		if err := enc.Encode(at); err != nil {
			return err
		}
	}
	_, err := w.WriteString(`}}`)
	return err
}
