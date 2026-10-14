//go:build linux

package protodec

import (
	"bytes"
	"encoding/binary"
	"errors"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
)

type amqpCall struct {
	info      *amqpInfo
	direction comm.NICDirection
}
type amqpContentKey struct {
	channel   uint16
	direction comm.NICDirection
}
type amqpContent struct {
	info      *amqpInfo
	header    bool
	remaining uint64
}

func parseAMQPFrame(payload []byte) (*amqpInfo, error) {
	if len(payload) < 8 {
		return nil, errors.New("incomplete AMQP frame")
	}
	inf := &amqpInfo{frameType: payload[0], channelID: binary.BigEndian.Uint16(payload[1:3]), size: binary.BigEndian.Uint32(payload[3:7])}
	if uint64(inf.size)+8 != uint64(len(payload)) || payload[len(payload)-1] != AMQPEnd {
		return nil, errors.New("invalid AMQP frame size or terminator")
	}
	body := payload[7 : len(payload)-1]
	switch inf.frameType {
	case AMQPFrameMethodType:
		if len(body) < 4 {
			return nil, errors.New("incomplete AMQP method")
		}
		inf.classID = binary.BigEndian.Uint16(body)
		inf.methodID = binary.BigEndian.Uint16(body[2:])
		if ok, _ := checkAMQPClassMethod(inf.classID, inf.methodID); !ok {
			return nil, errors.New("unknown AMQP method")
		}
		inf.noWait = amqpNoWait(inf.classID, inf.methodID, body[4:])
		inf.queue = inf.parseQueue(body[4:])
		inf.exchange = inf.parseExchange(body[4:])
		inf.routingKey = inf.parseRoutingKey(body[4:])
		if inf.classID == AMQPConnectionClass && inf.methodID == 40 {
			inf.vhost, _, _ = readShortStr(body[4:])
		}
	case AMQPFrameHeaderType:
		if len(body) < 14 || binary.BigEndian.Uint16(body[2:4]) != 0 {
			return nil, errors.New("invalid AMQP content header")
		}
		inf.classID = binary.BigEndian.Uint16(body)
		inf.bodySize = binary.BigEndian.Uint64(body[4:12])
	case AMQPFrameBodyType:
	case AMQPFrameHeartBeatType:
		if inf.channelID != 0 || inf.size != 0 {
			return nil, errors.New("invalid AMQP heartbeat")
		}
	default:
		return nil, errors.New("unknown AMQP frame type")
	}
	return inf, nil
}
func (dec *amqpDecPipe) resetStream(reason string) {
	if len(dec.pending)+len(dec.content) > 0 || len(dec.streams[0].buf)+len(dec.streams[1].buf) > 0 {
		exporter.IncBPFEventDrop("l7flow", "amqp_stream", reason)
	}
	dec.pending = nil
	dec.memory.pending = 0
	dec.content = nil
	dec.streams = [2]redisStream{}
}
func (dec *amqpDecPipe) Decode(txRx comm.NICDirection, data *comm.NetwrkData, ts int64, thrTr threadTrace) {
	if data == nil {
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
	if len(stream.buf)+len(data.Payload) > databaseStreamLimit {
		dec.resetStream("buffer_limit")
		return
	}
	stream.buf = append(stream.buf, data.Payload...)
	backing := stream.buf
	defer stream.finishBatch(backing)
	for len(stream.buf) >= 8 {
		if bytes.Equal(stream.buf[:8], []byte(AMQPHeader)) {
			dec.direction = comm.DOut
			if txRx == comm.NICDIngress {
				dec.direction = comm.DIn
			}
			inf := &amqpInfo{reqMethod: AMQP091, classID: AMQPVersion, isHeader: true, ts: stream.wall, readyToExport: true}
			inf.ktime = [4]uint64{stream.first.TS, stream.first.TS, stream.first.TS, data.TSTail}
			inf.meta.ReqTCPSeq = stream.first.TCPSeq
			dec.addBytes(inf, txRx, 8)
			dec.infCache = append(dec.infCache, inf)
			dec.memory.completed += amqpInfoBytes(inf)
			stream.buf = stream.buf[8:]
		} else {
			size := binary.BigEndian.Uint32(stream.buf[3:7])
			if size > databaseStreamLimit-8 {
				dec.resetStream("frame_limit")
				return
			}
			n := int(size) + 8
			if len(stream.buf) < n {
				return
			}
			inf, err := parseAMQPFrame(stream.buf[:n])
			if err != nil {
				dec.resetStream("invalid_frame")
				return
			}
			if !dec.frame(inf, txRx, &stream.first, data, stream.wall, n, thrTr) {
				dec.resetStream("invalid_sequence")
				return
			}
			stream.buf = stream.buf[n:]
		}
		stream.first = messageStartOf(data)
		stream.first.TCPSeq += uint32(len(data.Payload) - len(stream.buf))
		stream.wall = ts
	}
}
func (dec *amqpDecPipe) addBytes(inf *amqpInfo, txRx comm.NICDirection, n int) {
	request := (dec.direction == comm.DOut && txRx == comm.NICDEgress) || (dec.direction == comm.DIn && txRx == comm.NICDIngress)
	if request {
		inf.reqBytes += int64(n)
	} else {
		inf.respBytes += int64(n)
	}
}
func (dec *amqpDecPipe) ready(inf *amqpInfo) {
	inf.readyToExport = true
	dec.infCache = append(dec.infCache, inf)
	dec.memory.completed += amqpInfoBytes(inf)
}
func amqpHasContent(inf *amqpInfo) bool {
	return inf.classID == AMQPBasicClass && (inf.methodID == 40 || inf.methodID == 50 || inf.methodID == 60 || inf.methodID == 71)
}
func (dec *amqpDecPipe) frame(inf *amqpInfo, txRx comm.NICDirection, first *messageStart, last *comm.NetwrkData, ts int64, n int, thrTr threadTrace) bool {
	if inf.frameType == AMQPFrameHeartBeatType {
		return true
	}
	key := amqpContentKey{inf.channelID, txRx}
	if inf.frameType == AMQPFrameHeaderType || inf.frameType == AMQPFrameBodyType {
		content := dec.content[key]
		if content == nil {
			return false
		}
		if inf.frameType == AMQPFrameHeaderType {
			if content.header || inf.classID != content.info.classID {
				return false
			}
			content.header = true
			content.remaining = inf.bodySize
		} else {
			if !content.header || uint64(inf.size) > content.remaining {
				return false
			}
			content.remaining -= uint64(inf.size)
		}
		dec.addBytes(content.info, txRx, n)
		content.info.ktime[3] = last.TSTail
		if content.header && content.remaining == 0 {
			dec.ready(content.info)
			dec.memory.pending -= amqpContentBytes(content.info)
			delete(dec.content, key)
		}
		return true
	}
	kind := inf.checkReqResp()
	_, name := checkAMQPClassMethod(inf.classID, inf.methodID)
	if dec.direction == comm.DUnknown {
		server := name == Start || name == Secure || name == Tune || name == Deliver || name == Return || kind == AMQPPacketResponse
		dec.direction = comm.DOut
		if (txRx == comm.NICDIngress) != server {
			dec.direction = comm.DIn
		}
	}
	if inf.classID == AMQPConnectionClass && inf.methodID == 40 {
		dec.vhost = inf.vhost
	}
	inf.vhost = dec.vhost
	inf.ts = ts
	inf.reqMethod = name
	inf.meta.ReqTCPSeq = first.TCPSeq
	inf.meta.Threads[0] = first.Thread
	inf.ktime = [4]uint64{first.TS, last.TSTail, first.TS, last.TSTail}
	switch kind {
	case AMQPPacketRequest:
		if inf.noWait {
			dec.addBytes(inf, txRx, n)
			inf.ktime[1] = first.TS
			dec.ready(inf)
			return true
		}
		if len(dec.pending) >= databasePendingLimit || dec.pending[inf.channelID] != nil {
			return false
		}
		if dec.pending == nil {
			dec.pending = map[uint16]*amqpCall{}
		}
		if dec.direction == comm.DIn && thrTr != nil {
			inf.meta.InnerID = thrTr.Insert(dec.direction, int32(first.PID), first.Thread, last.TSTail)
		}
		dec.addBytes(inf, txRx, n)
		dec.pending[inf.channelID] = &amqpCall{inf, txRx}
		dec.memory.pending += amqpCallBytes(inf)
	case AMQPPacketResponse:
		call := dec.pending[inf.channelID]
		if call == nil {
			return true
		}
		expected := call.info.methodID + 1
		if call.direction == txRx || call.info.classID != inf.classID || (inf.methodID != expected && !(call.info.methodID == 70 && inf.methodID == 72)) {
			return false
		}
		if inf.classID == AMQPConnectionClass && inf.methodID == 51 {
			dec.vhost = ""
		}
		dec.memory.pending -= amqpCallBytes(call.info)
		delete(dec.pending, inf.channelID)
		result := call.info
		result.respMethod = name
		result.meta.RespTCPSeq = first.TCPSeq
		result.meta.Threads[1] = first.Thread
		result.ktime[2] = first.TS
		result.ktime[3] = last.TSTail
		dec.addBytes(result, txRx, n)
		if amqpHasContent(inf) {
			return dec.startContent(key, result)
		}
		dec.ready(result)
	case AMQPPacketSession:
		inf.ktime[1] = first.TS
		dec.addBytes(inf, txRx, n)
		if amqpHasContent(inf) {
			return dec.startContent(key, inf)
		}
		inf.ktime[1] = first.TS
		dec.ready(inf)
	default:
		return false
	}
	return true
}
func (dec *amqpDecPipe) startContent(key amqpContentKey, inf *amqpInfo) bool {
	if len(dec.content) >= databasePendingLimit || dec.content[key] != nil {
		return false
	}
	if dec.content == nil {
		dec.content = map[amqpContentKey]*amqpContent{}
	}
	dec.content[key] = &amqpContent{info: inf}
	dec.memory.pending += amqpContentBytes(inf)
	return true
}

// no-wait methods have no reply and cannot occupy the channel RPC slot.
func amqpNoWait(class, method uint16, body []byte) bool {
	offset, strings, bit := 2, 0, uint8(0)
	switch class {
	case AMQPExchangeClass:
		switch method {
		case 10:
			strings = 2
			bit = 4
		case 20:
			strings = 1
			bit = 1
		default:
			return false
		}
	case AMQPQueueClass:
		switch method {
		case 10:
			strings = 1
			bit = 4
		case 20:
			strings = 3
		case 30:
			strings = 1
		case 40:
			strings = 1
			bit = 2
		default:
			return false
		}
	case AMQPBasicClass:
		switch method {
		case 20:
			strings = 2
			bit = 3
		case 30:
			offset = 0
			strings = 1
		default:
			return false
		}
	default:
		return false
	}
	if len(body) < offset {
		return false
	}
	body = body[offset:]
	for i := 0; i < strings; i++ {
		_, rest, err := readShortStr(body)
		if err != nil {
			return false
		}
		body = rest
	}
	return len(body) > 0 && body[0]&(1<<bit) != 0
}
