//go:build linux

package protodec

import (
	"bytes"
	"errors"
	"strconv"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
)

const redisBufferLimit = 64 << 10

var errRESPIncomplete = errors.New("incomplete RESP frame")
var errRESPInvalid = errors.New("invalid or excessive RESP frame")

type redisStream struct {
	buf   []byte
	first messageStart
	wall  int64
}

// Bounds nesting and aggregate work before the existing value decoder runs.
func respFrameLen(data []byte, depth int, work *int) (int, error) {
	if len(data) == 0 {
		return 0, errRESPIncomplete
	}
	*work++
	if depth > 16 || *work > 4096 {
		return 0, errRESPInvalid
	}
	end := bytes.Index(data, []byte("\r\n"))
	if end < 0 {
		return 0, errRESPIncomplete
	}
	if end == 0 {
		return 0, errRESPInvalid
	}
	at := end + 2
	switch data[0] {
	case '+', '-', ':', ',', '(', '_', '#':
		return at, nil
	case '$', '!', '=':
		length, err := strconv.ParseInt(string(data[1:end]), 10, 32)
		if err != nil || length < -1 || length > redisBufferLimit {
			return 0, errRESPInvalid
		}
		if length == -1 {
			return at, nil
		}
		tail := at + int(length)
		if tail+2 > len(data) {
			return 0, errRESPIncomplete
		}
		if !bytes.Equal(data[tail:tail+2], []byte("\r\n")) {
			return 0, errRESPInvalid
		}
		return tail + 2, nil
	case '*', '~', '>', '%', '|':
		count, err := strconv.ParseInt(string(data[1:end]), 10, 32)
		if err != nil || count < -1 || count > 4096 {
			return 0, errRESPInvalid
		}
		if data[0] == '%' || data[0] == '|' {
			count *= 2
		}
		for i := int64(0); i < count; i++ {
			n, err := respFrameLen(data[at:], depth+1, work)
			if err != nil {
				return 0, err
			}
			at += n
		}
		return at, nil
	default:
		return 0, errRESPInvalid
	}
}

func (dec *redisDecPipe) resetStream(reason string) {
	exporter.IncBPFEventDrop("l7flow", "redis_stream", reason)
	dec.pending = nil
	dec.memory.pending = 0
	dec.streams = [2]redisStream{}
}
func (dec *redisDecPipe) Decode(txRx comm.NICDirection, data *comm.NetwrkData, ts int64, thrTr threadTrace) {
	if data == nil || dec.unsupported {
		return
	}
	if data.Gap || data.IOBytes() != len(data.Payload) {
		dec.resetStream("capture_gap")
		return
	}
	i := 0
	if txRx == comm.NICDIngress {
		i = 1
	} else if txRx != comm.NICDEgress {
		return
	}
	stream := &dec.streams[i]
	if len(stream.buf) == 0 {
		stream.first = messageStartOf(data)
		stream.wall = ts
	}
	if len(stream.buf)+len(data.Payload) > redisBufferLimit {
		dec.resetStream("buffer_limit")
		return
	}
	stream.buf = append(stream.buf, data.Payload...)
	backing := stream.buf
	defer stream.finishBatch(backing)
	for len(stream.buf) > 0 {
		work := 0
		n, err := respFrameLen(stream.buf, 0, &work)
		if errors.Is(err, errRESPIncomplete) {
			return
		}
		if err != nil {
			dec.resetStream("invalid_frame")
			return
		}
		frame := stream.buf[:n]
		request := (dec.direction == comm.DOut && txRx == comm.NICDEgress) || (dec.direction == comm.DIn && txRx == comm.NICDIngress)
		inf := &redisInfo{}
		if dec.direction == comm.DUnknown {
			if inf.parseRequest(frame) != nil {
				dec.resetStream("response_before_request")
				return
			}
			request = true
			if txRx == comm.NICDIngress {
				dec.direction = comm.DIn
			} else {
				dec.direction = comm.DOut
			}
		}
		if request {
			if len(dec.pending) >= 128 || inf.parseRequest(frame) != nil {
				dec.resetStream("request_limit_or_invalid")
				return
			}
			switch inf.cmd {
			case "SUBSCRIBE", "PSUBSCRIBE", "SSUBSCRIBE", "MONITOR":
				dec.resetStream("push_mode")
				dec.unsupported = true
				return
			}
			inf.resource = string(inf.stringify())
			inf.resourceType = inf.cmd
			inf.payload = nil
			inf.meta.Threads[0] = stream.first.Thread
			inf.meta.ReqTCPSeq = stream.first.TCPSeq
			inf.ts = stream.wall
			inf.reqBytes = int64(n)
			inf.dur[0] = stream.first.TS
			inf.ktime[0] = stream.first.TSTail
			inf.ktime[1] = data.TSTail
			if dec.direction == comm.DIn && thrTr != nil {
				inf.meta.InnerID = thrTr.Insert(dec.direction, int32(data.Conn.Pid), data.Thread, data.TSTail)
			}
			dec.pending = append(dec.pending, inf)
			dec.memory.pending += redisInfoBytes(inf)
		} else if frame[0] != '>' && frame[0] != '|' {
			if len(dec.pending) == 0 {
				dec.resetStream("unmatched_response")
				return
			}
			inf = dec.pending[0]
			before := redisInfoBytes(inf)
			if inf.parseResponse(frame) != nil {
				dec.resetStream("invalid_response")
				return
			}
			inf.statusCode = statusOK
			if frame[0] == '-' || frame[0] == '!' {
				inf.errMsg = string(inf.payload)
				inf.statusCode = statusError
			} else if frame[0] == '+' {
				inf.statusMsg = string(inf.payload)
			}
			inf.respBytes = int64(n)
			inf.meta.Threads[1] = stream.first.Thread
			inf.meta.RespTCPSeq = stream.first.TCPSeq
			inf.dur[1] = stream.first.TS
			inf.ktime[2] = stream.first.TSTail
			inf.ktime[3] = data.TSTail
			dec.infCache = append(dec.infCache, inf)
			dec.memory.pending -= before
			dec.memory.completed += redisInfoBytes(inf)
			dec.pending[0] = nil
			dec.pending = dec.pending[1:]
		}
		stream.buf = stream.buf[n:]
		stream.first = messageStartOf(data)
		stream.first.TCPSeq += uint32(len(data.Payload) - len(stream.buf))
		stream.wall = ts
	}
}
