//go:build linux

package protodec

import "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"

func messageStartOf(data *comm.NetwrkData) messageStart {
	return messageStart{TS: data.TS, TSTail: data.TSTail, Thread: data.Thread, TCPSeq: data.TCPSeq, PID: data.Conn.Pid}
}

// Parsing advances a view without copying the rest of every pipelined frame.
// Move an incomplete tail once, so capacity accounts for the entire allocation
// and the next append can reuse the consumed prefix. Empty batches release it.
func (s *redisStream) finishBatch(backing []byte) {
	if len(s.buf) == 0 {
		s.buf = nil
		return
	}
	copy(backing, s.buf)
	s.buf = backing[:len(s.buf)]
}
