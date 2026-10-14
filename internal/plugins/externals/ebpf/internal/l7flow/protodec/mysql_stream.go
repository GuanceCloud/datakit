//go:build linux

package protodec

import (
	"encoding/binary"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
)

type mysqlStatement struct{ resource, resourceType, comment string }

func (dec *mysqlDecPipe) resetStream(reason string) {
	if dec.inf != nil || len(dec.streams[0].buf)+len(dec.streams[1].buf) > 0 {
		exporter.IncBPFEventDrop("l7flow", "mysql_stream", reason)
	}
	dec.inf = nil
	// A missed PREPARE/CLOSE can reuse a statement ID with different SQL.
	dec.statements = nil
	dec.memory.dictionary = 0
	dec.streams = [2]redisStream{}
	dec.responsePhase = 0
	dec.columns = 0
	dec.prepareRemaining = 0
}

func mysqlLenenc(data []byte) (uint64, int, bool) {
	if len(data) == 0 {
		return 0, 0, false
	}
	switch data[0] {
	case 0xfc:
		if len(data) < 3 {
			return 0, 0, false
		}
		return uint64(binary.LittleEndian.Uint16(data[1:])), 3, true
	case 0xfd:
		if len(data) < 4 {
			return 0, 0, false
		}
		return uint64(data[1]) | uint64(data[2])<<8 | uint64(data[3])<<16, 4, true
	case 0xfe:
		if len(data) < 9 {
			return 0, 0, false
		}
		return binary.LittleEndian.Uint64(data[1:]), 9, true
	case 0xfb, 0xff:
		return 0, 0, false
	default:
		return uint64(data[0]), 1, true
	}
}
func mysqlStatus(data []byte) (uint16, bool) {
	if len(data) == 5 && data[0] == 0xfe {
		return binary.LittleEndian.Uint16(data[3:]), true
	}
	if len(data) < 7 || data[0] != 0 && data[0] != 0xfe {
		return 0, false
	}
	_, n, ok := mysqlLenenc(data[1:])
	if !ok {
		return 0, false
	}
	_, m, ok := mysqlLenenc(data[1+n:])
	at := 1 + n + m
	if !ok || at+4 > len(data) {
		return 0, false
	}
	return binary.LittleEndian.Uint16(data[at:]), true
}

func (dec *mysqlDecPipe) Decode(txRx comm.NICDirection, data *comm.NetwrkData, ts int64, thrTr threadTrace) {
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
	if len(stream.buf)+len(data.Payload) > dec.mysqlPendingLimit() {
		dec.resetStream("buffer_limit")
		return
	}
	stream.buf = append(stream.buf, data.Payload...)
	backing := stream.buf
	defer stream.finishBatch(backing)
	for len(stream.buf) >= 4 {
		length := int(stream.buf[0]) | int(stream.buf[1])<<8 | int(stream.buf[2])<<16
		if length < 1 || length+4 > dec.mysqlPendingLimit() {
			dec.resetStream("packet_limit")
			return
		}
		if len(stream.buf) < length+4 {
			return
		}
		sequence := stream.buf[3]
		body := stream.buf[4 : length+4]
		request := (dec.direction == comm.DOut && txRx == comm.NICDEgress) || (dec.direction == comm.DIn && txRx == comm.NICDIngress)
		if dec.direction == comm.DUnknown {
			if sequence == 0 && body[0] == 10 {
				if txRx == comm.NICDEgress {
					dec.direction = comm.DIn
				} else {
					dec.direction = comm.DOut
				}
			}
			if sequence == 0 && body[0] != 10 {
				if txRx == comm.NICDEgress {
					dec.direction = comm.DOut
				} else {
					dec.direction = comm.DIn
				}
				request = true
			}
		}
		if request && sequence == 1 && dec.inf == nil && len(body) >= 32 {
			flags := binary.LittleEndian.Uint32(body)
			dec.deprecateEOF = flags&(1<<24) != 0
			if flags&(1<<5|1<<26) != 0 {
				dec.unsupported = true
				dec.resetStream("compressed_protocol")
				return
			}
		} else if request && sequence == 0 {
			if dec.inf != nil {
				dec.resetStream("overlapping_command")
				return
			}
			command := body[0]
			if command == ComStmtClose && len(body) >= 5 {
				id := binary.LittleEndian.Uint32(body[1:])
				if old, ok := dec.statements[id]; ok {
					dec.memory.dictionary -= statementBytes(old)
					delete(dec.statements, id)
				}
			} else {
				inf := &mysqlInfo{command: command}
				if command == ComStmtExecute && len(body) >= 5 {
					statement, ok := dec.statements[binary.LittleEndian.Uint32(body[1:])]
					if !ok {
						dec.resetStream("unknown_statement")
						return
					}
					inf.resource, inf.resourceType, inf.comment = statement.resource, statement.resourceType, statement.comment
				} else if _, err := inf.parseRequest(body); err != nil {
					dec.resetStream("unsupported_command")
					return
				}
				if command == ComQuit || command == ComStmtSendLongData {
					dec.resetStream("no_response_command")
					return
				}
				inf.meta.Threads[0] = stream.first.Thread
				inf.meta.ReqTCPSeq = stream.first.TCPSeq
				inf.ts = stream.wall
				inf.reqBytes = int64(length + 4)
				inf.dur[0] = stream.first.TS
				inf.ktime[0], inf.ktime[1] = stream.first.TSTail, data.TSTail
				if dec.direction == comm.DIn && thrTr != nil {
					inf.meta.InnerID = thrTr.Insert(dec.direction, int32(data.Conn.Pid), data.Thread, data.TSTail)
				}
				dec.inf = inf
				dec.sequence = 1
				dec.responsePhase = 0
			}
		} else if !request && dec.inf != nil {
			if sequence != dec.sequence {
				dec.resetStream("packet_sequence_gap")
				return
			}
			dec.sequence++
			inf := dec.inf
			inf.respBytes += int64(length + 4)
			inf.ktime[3] = data.TSTail
			if inf.ktime[2] == 0 {
				inf.ktime[2] = stream.first.TSTail
				inf.dur[1] = stream.first.TS
				inf.meta.Threads[1] = stream.first.Thread
				inf.meta.RespTCPSeq = stream.first.TCPSeq
			}
			done := false
			var flags uint16
			switch {
			case body[0] == 0xff:
				if len(body) < 3 || inf.parseResponse(body) != nil {
					dec.resetStream("invalid_error")
					return
				}
				done = true
			case dec.prepareRemaining > 0:
				dec.prepareRemaining--
				done = dec.prepareRemaining == 0
			case dec.responsePhase == 0 && inf.command == ComStmtPrepare && body[0] == 0:
				if len(body) < 12 {
					dec.resetStream("invalid_prepare")
					return
				}
				id := binary.LittleEndian.Uint32(body[1:])
				columns := int(binary.LittleEndian.Uint16(body[5:]))
				params := int(binary.LittleEndian.Uint16(body[7:]))
				if columns+params > 4096 || len(dec.statements) >= 128 {
					dec.resetStream("statement_limit")
					return
				}
				if dec.statements == nil {
					dec.statements = map[uint32]mysqlStatement{}
				}
				stmt := mysqlStatement{inf.resource, inf.resourceType, inf.comment}
				if old, ok := dec.statements[id]; ok {
					dec.memory.dictionary -= statementBytes(old)
				}
				dec.statements[id] = stmt
				dec.memory.dictionary += statementBytes(stmt)
				dec.prepareRemaining = columns + params
				if !dec.deprecateEOF {
					if columns > 0 {
						dec.prepareRemaining++
					}
					if params > 0 {
						dec.prepareRemaining++
					}
				}
				done = dec.prepareRemaining == 0
				inf.responseCode = 0
			case dec.responsePhase == 0 && body[0] == 0:
				var ok bool
				flags, ok = mysqlStatus(body)
				if !ok {
					dec.resetStream("invalid_ok")
					return
				}
				inf.responseCode = 0
				done = true
			case dec.responsePhase == 0:
				count, _, ok := mysqlLenenc(body)
				if !ok || count == 0 || count > 4096 {
					dec.resetStream("unsupported_result")
					return
				}
				dec.columns = int(count)
				dec.responsePhase = 1
			case dec.responsePhase == 1:
				dec.columns--
				if dec.columns == 0 {
					dec.responsePhase = 2
				}
			case dec.responsePhase == 2 && body[0] == 0xfe && !dec.deprecateEOF:
				if _, ok := mysqlStatus(body); !ok {
					dec.resetStream("invalid_metadata_eof")
					return
				}
				dec.responsePhase = 3
			default:
				dec.responsePhase = 3
				if body[0] == 0xfe {
					var ok bool
					flags, ok = mysqlStatus(body)
					if !ok {
						dec.resetStream("invalid_result_eof")
						return
					}
					inf.responseCode = 0xfe
					done = true
				}
			}
			if done && flags&8 != 0 {
				dec.responsePhase = 0
				done = false
			}
			if done {
				inf.readyToExport = true
				dec.infCache = append(dec.infCache, inf)
				dec.memory.completed += mysqlInfoBytes(inf)
				dec.inf = nil
				dec.responsePhase = 0
			}
		}
		stream.buf = stream.buf[length+4:]
		stream.first = messageStartOf(data)
		stream.first.TCPSeq += uint32(len(data.Payload) - len(stream.buf))
		stream.wall = ts
	}
}
