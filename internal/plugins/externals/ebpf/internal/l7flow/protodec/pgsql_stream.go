//go:build linux

package protodec

import (
	"bytes"
	"encoding/binary"
	"strconv"
	"strings"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
)

const databaseStreamLimit = 64 << 10
const databasePendingLimit = 128

type pgsqlCycle struct {
	info     *pgsqlInfo
	extended bool
	executed bool
	sealed   bool
}

func (dec *pgsqlDecPipe) resetStream(reason string) {
	if len(dec.pending) > 0 || len(dec.streams[0].buf)+len(dec.streams[1].buf) > 0 {
		exporter.IncBPFEventDrop("l7flow", "pgsql_stream", reason)
	}
	dec.pending = nil
	dec.memory.pending = 0
	dec.building = nil
	dec.streams = [2]redisStream{}
	// A missed Parse/Close can reuse a name with different SQL.
	dec.statements = nil
	dec.portals = nil
	dec.memory.dictionary = 0
}

func (dec *pgsqlDecPipe) Decode(txRx comm.NICDirection, data *comm.NetwrkData, ts int64, thrTr threadTrace) {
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
	for len(stream.buf) >= 5 {
		raw := binary.BigEndian.Uint32(stream.buf[1:5])
		if raw < 4 || raw > databaseStreamLimit-1 {
			dec.resetStream("frame_limit")
			return
		}
		n := int(raw) + 1
		if len(stream.buf) < n {
			return
		}
		tag := stream.buf[0]
		if dec.direction == comm.DUnknown {
			if tag != 'Q' && tag != 'P' {
				dec.resetStream("unknown_role")
				return
			}
			dec.direction = comm.DOut
			if txRx == comm.NICDIngress {
				dec.direction = comm.DIn
			}
		}
		request := (dec.direction == comm.DOut && txRx == comm.NICDEgress) || (dec.direction == comm.DIn && txRx == comm.NICDIngress)
		first := stream.first
		body := stream.buf[5:n]
		ok := false
		if request {
			ok = dec.requestFrame(tag, body, n, &first, data, stream.wall, thrTr)
		} else {
			ok = dec.responseFrame(tag, body, n, &first, data)
		}
		if !ok {
			dec.resetStream("invalid_sequence")
			return
		}
		stream.buf = stream.buf[n:]
		stream.first = messageStartOf(data)
		stream.first.TCPSeq += uint32(len(data.Payload) - len(stream.buf))
		stream.wall = ts
	}
}

func pgsqlCString(body []byte) (string, []byte, bool) {
	i := bytes.IndexByte(body, 0)
	if i < 0 {
		return "", nil, false
	}
	return string(body[:i]), body[i+1:], true
}
func (dec *pgsqlDecPipe) newCycle(first *messageStart, last *comm.NetwrkData, ts int64, extended bool, thrTr threadTrace) *pgsqlCycle {
	if len(dec.pending) >= databasePendingLimit {
		return nil
	}
	inf := &pgsqlInfo{ts: ts, direction: clientToServer}
	inf.meta.ReqTCPSeq = first.TCPSeq
	inf.meta.Threads[0] = first.Thread
	inf.ktime[0] = first.TS
	inf.ktime[1] = last.TSTail
	if dec.direction == comm.DIn && thrTr != nil {
		inf.meta.InnerID = thrTr.Insert(dec.direction, int32(first.PID), first.Thread, last.TSTail)
	}
	cycle := &pgsqlCycle{info: inf, extended: extended}
	dec.pending = append(dec.pending, cycle)
	dec.memory.pending += pgsqlCycleBytes(inf)
	return cycle
}
func (dec *pgsqlDecPipe) requestFrame(tag byte, body []byte, n int, first *messageStart, last *comm.NetwrkData, ts int64, thrTr threadTrace) bool {
	if tag == 'X' {
		return len(body) == 0
	}
	if tag == 'Q' {
		if dec.building != nil {
			return false
		}
		c := dec.newCycle(first, last, ts, false, thrTr)
		if c == nil {
			return false
		}
		before := pgsqlCycleBytes(c.info)
		defer func() { dec.memory.pending += pgsqlCycleBytes(c.info) - before }()
		if ok, err := c.info.parseRequest(body, tag); err != nil || !ok {
			return false
		}
		c.executed = true
		c.sealed = true
		c.info.reqBytes = int64(n)
		return true
	}
	if !strings.ContainsRune("PBEDHSCdcf", rune(tag)) {
		return false
	}
	c := dec.building
	if c == nil {
		c = dec.newCycle(first, last, ts, true, thrTr)
		if c == nil {
			return false
		}
		dec.building = c
	}
	before := pgsqlCycleBytes(c.info)
	defer func() { dec.memory.pending += pgsqlCycleBytes(c.info) - before }()
	c.info.reqBytes += int64(n)
	c.info.ktime[1] = last.TSTail
	switch tag {
	case 'P':
		name, rest, ok := pgsqlCString(body)
		if !ok {
			return false
		}
		inf := &pgsqlInfo{}
		if ok, err := inf.parseRequest(body, 'P'); err != nil || !ok {
			return false
		}
		_, types, ok := pgsqlCString(rest)
		if !ok || len(types) < 2 || len(types) != 2+4*int(binary.BigEndian.Uint16(types)) {
			return false
		}
		if dec.statements == nil {
			dec.statements = map[string]mysqlStatement{}
		}
		if len(dec.statements) >= databasePendingLimit {
			if _, exists := dec.statements[name]; !exists {
				return false
			}
		}
		stmt := mysqlStatement{inf.resource, inf.resourceType, inf.comment}
		dec.memory.dictionary += namedStatementDelta(dec.statements, name, stmt)
		dec.statements[name] = stmt
		if !c.executed {
			c.info.resource = inf.resource
			c.info.resourceType = inf.resourceType
			c.info.comment = inf.comment
			c.info.reqType = 'P'
		}
	case 'B':
		portal, rest, ok := pgsqlCString(body)
		if !ok {
			return false
		}
		name, _, ok := pgsqlCString(rest)
		if !ok {
			return false
		}
		stmt, ok := dec.statements[name]
		if !ok {
			return false
		}
		if dec.portals == nil {
			dec.portals = map[string]mysqlStatement{}
		}
		if len(dec.portals) >= databasePendingLimit {
			if _, exists := dec.portals[portal]; !exists {
				return false
			}
		}
		dec.memory.dictionary += namedStatementDelta(dec.portals, portal, stmt)
		dec.portals[portal] = stmt
	case 'E':
		portal, rest, ok := pgsqlCString(body)
		if !ok || len(rest) != 4 {
			return false
		}
		stmt, ok := dec.portals[portal]
		if !ok {
			return false
		}
		// Multiple Execute messages need distinct response ownership; do not collapse them into one legacy row.
		if c.executed {
			exporter.IncBPFEventDrop("l7flow", "pgsql_stream", "multiple_execute_cycle")
			return false
		}
		c.info.resource = stmt.resource
		c.info.resourceType = stmt.resourceType
		c.info.comment = stmt.comment
		if c.info.reqType == 0 {
			c.info.reqType = 'P'
		}
		c.executed = true
	case 'C':
		if len(body) < 2 {
			return false
		}
		name, rest, ok := pgsqlCString(body[1:])
		if !ok || len(rest) != 0 {
			return false
		}
		if body[0] == 'S' {
			if old, exists := dec.statements[name]; exists {
				dec.memory.dictionary -= len(name) + statementBytes(old)
				delete(dec.statements, name)
			}
		} else if body[0] == 'P' {
			if old, exists := dec.portals[name]; exists {
				dec.memory.dictionary -= len(name) + statementBytes(old)
				delete(dec.portals, name)
			}
		} else {
			return false
		}
	case 'S':
		if len(body) != 0 {
			return false
		}
		c.sealed = true
		dec.building = nil
	}
	return true
}
func (dec *pgsqlDecPipe) responseFrame(tag byte, body []byte, n int, first *messageStart, last *comm.NetwrkData) bool {
	// Notices and asynchronous notifications do not belong to a query response.
	if tag == 'N' || tag == 'A' || tag == 'S' || tag == 'K' {
		return true
	}
	if len(dec.pending) == 0 {
		return true
	}
	c := dec.pending[0]
	inf := c.info
	before := pgsqlCycleBytes(inf)
	removed := false
	defer func() {
		if removed {
			dec.memory.pending -= before
		} else {
			dec.memory.pending += pgsqlCycleBytes(inf) - before
		}
	}()
	if inf.ktime[2] == 0 {
		inf.ktime[2] = first.TS
		inf.meta.RespTCPSeq = first.TCPSeq
		inf.meta.Threads[1] = first.Thread
	}
	inf.ktime[3] = last.TSTail
	inf.respBytes += int64(n)
	switch tag {
	case 'C':
		if len(body) < 1 || body[len(body)-1] != 0 {
			return false
		}
		parts := strings.Fields(string(body[:len(body)-1]))
		if len(parts) == 0 {
			return false
		}
		inf.respType = 'C'
		if len(parts) > 1 {
			if rows, err := strconv.ParseInt(parts[len(parts)-1], 10, 64); err == nil && rows >= 0 {
				inf.affectedRow += rows
			}
		}
	case 'E':
		inf.respType = 'E'
		if inf.resource != "" {
			c.executed = true
		}
		dec.statements = nil
		dec.portals = nil
		dec.memory.dictionary = 0
		found := false
		for len(body) > 1 {
			key := body[0]
			value, rest, ok := pgsqlCString(body[1:])
			if !ok {
				return false
			}
			body = rest
			if key == 'C' {
				inf.statusCode = value
				inf.errMsg, inf.status = code2Msg(value)
				found = true
			}
			if key == 'M' {
				inf.msg = value
			}
		}
		if !found {
			return false
		}
	case 'Z':
		if len(body) != 1 || !bytes.ContainsAny(body, "ITE") || !c.sealed {
			return false
		}
		if c.executed && inf.respType != 0 {
			inf.readyToExport = true
			dec.infCache = append(dec.infCache, inf)
			dec.memory.completed += pgsqlInfoBytes(inf)
		}
		removed = true
		dec.pending[0] = nil
		dec.pending = dec.pending[1:]
	case 'I':
		inf.respType = 'I'
	case '1', '2', '3', 'T', 'n', 't', 'D', 'G', 'H', 'W', 'd', 'c', 's':
	default:
		return false
	}
	return true
}
