//go:build linux

package protodec

import (
	"bytes"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
)

func messageStartOf(data *comm.NetwrkData) messageStart {
	return messageStart{TS: data.TS, TSTail: data.TSTail, Thread: data.Thread, TCPSeq: data.TCPSeq, PID: data.Conn.Pid}
}

// Borrow an event for this Decode call when there is no incomplete frame.
// A nil backing marks the borrowed view: finishBatch must own any remaining tail
// before the caller recycles the event. Parsed fields must own their values.
func (s *redisStream) startBatch(payload []byte) []byte {
	if len(s.buf) == 0 {
		s.buf = payload
		return nil
	}
	s.buf = append(s.buf, payload...)
	return s.buf
}

// Parsing advances a view without copying the rest of every pipelined frame.
// Move an incomplete tail once, so capacity accounts for the entire allocation
// and the next append can reuse the consumed prefix. Empty batches release it.
func (s *redisStream) finishBatch(backing []byte) {
	if len(s.buf) == 0 {
		s.buf = nil
		return
	}
	if backing == nil {
		s.buf = bytes.Clone(s.buf)
		return
	}
	copy(backing, s.buf)
	s.buf = backing[:len(s.buf)]
}
