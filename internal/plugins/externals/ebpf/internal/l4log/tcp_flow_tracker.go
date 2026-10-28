//go:build linux
// +build linux

package l4log

// Both directions share the connection lifetime, so keep their state in one allocation.
type tcpFlowTracker struct {
	tx streamReassembler
	rx streamReassembler
}

func newTCPFlowTracker(maxBuffered int, maxWindow uint32) *tcpFlowTracker {
	return &tcpFlowTracker{
		tx: *newStreamReassembler(maxBuffered, maxWindow, true),
		rx: *newStreamReassembler(maxBuffered, maxWindow, true),
	}
}

func (ft *tcpFlowTracker) direction(txrx int8) *streamReassembler {
	switch txrx {
	case directionTX:
		return &ft.tx
	case directionRX:
		return &ft.rx
	default:
		return nil
	}
}

func (ft *tcpFlowTracker) Push(txrx int8, seq uint32, flags TCPFlag, payload []byte, ts int64, chunkID ...int64) streamPushResult {
	dir := ft.direction(txrx)
	if dir == nil || dir.maxBufferedSegments == 0 {
		return streamPushResult{}
	}

	return dir.Push(seq, flags, payload, ts, chunkID...)
}
