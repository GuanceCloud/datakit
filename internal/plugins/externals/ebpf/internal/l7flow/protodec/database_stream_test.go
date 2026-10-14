//go:build linux

package protodec

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"testing"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
)

func pgsqlFrame(tag byte, body string) []byte {
	out := make([]byte, 5+len(body))
	out[0] = tag
	binary.BigEndian.PutUint32(out[1:], uint32(len(body)+4))
	copy(out[5:], body)
	return out
}
func TestPgsqlSplitPipelineAndMultiStatementTerminal(t *testing.T) {
	dec := &pgsqlDecPipe{}
	first := pgsqlFrame('Q', "SELECT 1;SELECT 2\x00")
	second := pgsqlFrame('Q', "DELETE FROM t\x00")
	req := append(append([]byte{}, first...), second...)
	protocolEvent(dec, comm.NICDEgress, req[:3], 1)
	protocolEvent(dec, comm.NICDEgress, req[3:], 2)
	replies := append(pgsqlFrame('C', "SELECT 1\x00"), pgsqlFrame('C', "SELECT 2\x00")...)
	protocolEvent(dec, comm.NICDIngress, replies, 10)
	if len(dec.Export(false)) != 0 {
		t.Fatal("CommandComplete ended a multi-statement query early")
	}
	response := append(pgsqlFrame('Z', "I"), pgsqlFrame('C', "DELETE 3\x00")...)
	response = append(response, pgsqlFrame('Z', "I")...)
	for i := 0; i < len(response); i += 2 {
		protocolEvent(dec, comm.NICDIngress, response[i:min(i+2, len(response))], uint64(11+i))
	}
	got := dec.Export(false)
	if len(got) != 2 || got[0].KVs.Get(comm.FieldBytesWritten).GetI() != int64(len(first)) || got[1].KVs.Get(comm.FieldBytesWritten).GetI() != int64(len(second)) {
		t.Fatal("pipeline requests overwritten or bytes merged")
	}
	if got[0].KVs.Get(comm.FieldPgsqlAffectedRow).GetI() != 3 || got[1].KVs.Get(comm.FieldPgsqlAffectedRow).GetI() != 3 {
		t.Fatal("affected rows missing")
	}
}
func TestPgsqlErrorFieldOrderAndNoForcedSuccess(t *testing.T) {
	dec := &pgsqlDecPipe{}
	protocolEvent(dec, comm.NICDEgress, pgsqlFrame('Q', "SELECT missing\x00"), 1)
	protocolEvent(dec, comm.NICDIngress, pgsqlFrame('E', "Mrelation missing\x00C42P01\x00SERROR\x00\x00"), 3)
	if len(dec.Export(false)) != 0 {
		t.Fatal("error exported before ReadyForQuery")
	}
	protocolEvent(dec, comm.NICDIngress, pgsqlFrame('Z', "I"), 4)
	got := dec.Export(false)
	if len(got) != 1 || got[0].KVs.Get(comm.FieldPgsqlStatusCode).GetS() != "42P01" || got[0].KVs.Get(comm.FieldPgsqlMsg).GetS() != "relation missing" {
		t.Fatal("error fields depend on wire ordering")
	}
	protocolEvent(dec, comm.NICDEgress, pgsqlFrame('Q', "SELECT 1\x00"), 5)
	dec.ConnClose()
	if len(dec.Export(true)) != 0 {
		t.Fatal("incomplete query fabricated a success")
	}
}
func TestPgsqlPreparedPortalAndGapInvalidation(t *testing.T) {
	dec := &pgsqlDecPipe{}
	req := append(pgsqlFrame('P', "s\x00SELECT 1\x00\x00\x00"), pgsqlFrame('B', "p\x00s\x00\x00\x00\x00\x00\x00\x00")...)
	req = append(req, pgsqlFrame('E', "p\x00\x00\x00\x00\x00")...)
	req = append(req, pgsqlFrame('S', "")...)
	protocolEvent(dec, comm.NICDEgress, req, 1)
	resp := append(pgsqlFrame('1', ""), pgsqlFrame('2', "")...)
	resp = append(resp, pgsqlFrame('C', "SELECT 1\x00")...)
	resp = append(resp, pgsqlFrame('Z', "I")...)
	protocolEvent(dec, comm.NICDIngress, resp, 10)
	if len(dec.Export(false)) != 1 {
		t.Fatal("prepared cycle missing")
	}
	cached := append(pgsqlFrame('E', "p\x00\x00\x00\x00\x00"), pgsqlFrame('S', "")...)
	protocolEvent(dec, comm.NICDEgress, cached, 20)
	protocolEvent(dec, comm.NICDIngress, append(pgsqlFrame('C', "SELECT 1\x00"), pgsqlFrame('Z', "I")...), 30)
	if len(dec.Export(false)) != 1 {
		t.Fatal("cached portal execution missing")
	}
	dec.Decode(comm.NICDIngress, &comm.NetwrkData{Gap: true}, 40, nil)
	protocolEvent(dec, comm.NICDEgress, cached, 41)
	protocolEvent(dec, comm.NICDIngress, resp, 50)
	if len(dec.Export(true)) != 0 {
		t.Fatal("stale prepared name survived loss")
	}
}
func amqpFrame(kind byte, channel uint16, body []byte) []byte {
	out := make([]byte, len(body)+8)
	out[0] = kind
	binary.BigEndian.PutUint16(out[1:3], channel)
	binary.BigEndian.PutUint32(out[3:7], uint32(len(body)))
	copy(out[7:], body)
	out[len(out)-1] = AMQPEnd
	return out
}
func amqpMethod(channel, class, method uint16, args ...byte) []byte {
	body := make([]byte, 4+len(args))
	binary.BigEndian.PutUint16(body, class)
	binary.BigEndian.PutUint16(body[2:], method)
	copy(body[4:], args)
	return amqpFrame(AMQPFrameMethodType, channel, body)
}
func TestAMQPSplitMultiplexedChannelsPairIndependently(t *testing.T) {
	dec := &amqpDecPipe{}
	a := amqpMethod(1, AMQPQueueClass, 10, 0, 0, 1, 'a', 0, 0, 0, 0, 0)
	b := amqpMethod(2, AMQPQueueClass, 10, 0, 0, 1, 'b', 0, 0, 0, 0, 0)
	req := append(append([]byte{}, a...), b...)
	protocolEvent(dec, comm.NICDEgress, req[:5], 1)
	protocolEvent(dec, comm.NICDEgress, req[5:], 2)
	response := append(amqpMethod(2, AMQPQueueClass, 11, 1, 'b', 0, 0, 0, 0, 0, 0, 0, 0), amqpMethod(1, AMQPQueueClass, 11, 1, 'a', 0, 0, 0, 0, 0, 0, 0, 0)...)
	for i := 0; i < len(response); i += 3 {
		protocolEvent(dec, comm.NICDIngress, response[i:min(i+3, len(response))], uint64(10+i))
	}
	got := dec.Export(false)
	if len(got) != 2 || got[0].KVs.Get(comm.FieldAMQPQueue).GetS() != "b" || got[1].KVs.Get(comm.FieldAMQPQueue).GetS() != "a" {
		t.Fatal("AMQP channels cross-paired")
	}
	if got[0].KVs.Get(comm.FieldBytesWritten).GetI() != int64(len(b)) || got[1].KVs.Get(comm.FieldBytesWritten).GetI() != int64(len(a)) {
		t.Fatal("AMQP counted syscall bytes instead of frame bytes")
	}
}
func TestAMQPContentNoWaitHeartbeatAndLoss(t *testing.T) {
	dec := &amqpDecPipe{direction: comm.DOut}
	publish := amqpMethod(1, AMQPBasicClass, 40, 0, 0, 0, 1, 'k', 0)
	header := make([]byte, 14)
	binary.BigEndian.PutUint16(header, AMQPBasicClass)
	binary.BigEndian.PutUint64(header[4:], 6)
	frames := append(publish, amqpFrame(AMQPFrameHeaderType, 1, header)...)
	frames = append(frames, amqpFrame(AMQPFrameBodyType, 1, []byte("abc"))...)
	protocolEvent(dec, comm.NICDEgress, frames, 1)
	if len(dec.Export(false)) != 0 {
		t.Fatal("AMQP publish exported before declared content completed")
	}
	tail := amqpFrame(AMQPFrameBodyType, 1, []byte("def"))
	protocolEvent(dec, comm.NICDEgress, tail, 4)
	got := dec.Export(false)
	if len(got) != 1 || got[0].KVs.Get(comm.FieldBytesWritten).GetI() != int64(len(frames)+len(tail)) {
		t.Fatal("AMQP content bytes missing")
	}
	protocolEvent(dec, comm.NICDEgress, amqpFrame(AMQPFrameHeartBeatType, 0, nil), 5)
	if len(dec.Export(false)) != 0 {
		t.Fatal("heartbeat produced a transaction")
	}
	noWait := amqpMethod(2, AMQPQueueClass, 30, 0, 0, 1, 'q', 1)
	protocolEvent(dec, comm.NICDEgress, noWait, 6)
	if len(dec.Export(false)) != 1 || len(dec.pending) != 0 {
		t.Fatal("no-wait RPC occupied reply slot")
	}
	protocolEvent(dec, comm.NICDEgress, publish, 7)
	dec.Decode(comm.NICDIngress, &comm.NetwrkData{Gap: true}, 8, nil)
	protocolEvent(dec, comm.NICDEgress, tail, 9)
	if len(dec.Export(true)) != 0 {
		t.Fatal("AMQP content paired across loss")
	}
	if dec.BufferedBytes() > databaseStreamLimit {
		t.Fatal("AMQP failed to release buffers")
	}
}
func TestDatabaseStreamBounds(t *testing.T) {
	for _, dec := range []ProtoDecPipe{&pgsqlDecPipe{}, &amqpDecPipe{}} {
		protocolEvent(dec, comm.NICDEgress, bytes.Repeat([]byte{1}, databaseStreamLimit+1), 1)
		if len(dec.Export(true)) != 0 {
			t.Fatal("oversized input fabricated an operation")
		}
	}
}

func TestPgsqlAffectedRowsRemainWideOnI386(t *testing.T) {
	dec := &pgsqlDecPipe{}
	protocolEvent(dec, comm.NICDEgress, pgsqlFrame('Q', "DELETE FROM t\x00"), 1)
	protocolEvent(dec, comm.NICDIngress, append(pgsqlFrame('C', "DELETE 3221225472\x00"), pgsqlFrame('Z', "I")...), 2)
	got := dec.Export(false)
	if len(got) != 1 || got[0].KVs.Get(comm.FieldPgsqlAffectedRow).GetI() != 3221225472 {
		t.Fatal("affected-row count overflowed on i386")
	}
}

// Correlation sequence numbers belong to the first byte of each frame, even
// when a read ends in the following frame's header or contains several frames.
func TestDatabaseFrameSequencesAcrossPayloadSplits(t *testing.T) {
	pgReply := append(pgsqlFrame('C', "SELECT 1\x00"), pgsqlFrame('Z', "I")...)
	cases := []struct {
		name                string
		newDecoder          func() ProtoDecPipe
		requests, responses [][]byte
	}{
		{"pgsql", func() ProtoDecPipe { return &pgsqlDecPipe{} },
			[][]byte{pgsqlFrame('Q', "SELECT 1\x00"), pgsqlFrame('Q', "SELECT 2\x00")},
			[][]byte{pgReply, pgReply}},
		{"amqp", func() ProtoDecPipe { return &amqpDecPipe{} },
			[][]byte{amqpMethod(1, AMQPQueueClass, 10, 0, 0, 1, 'a', 0, 0, 0, 0, 0), amqpMethod(2, AMQPQueueClass, 10, 0, 0, 1, 'b', 0, 0, 0, 0, 0)},
			[][]byte{amqpMethod(1, AMQPQueueClass, 11, 1, 'a', 0, 0, 0, 0, 0, 0, 0, 0), amqpMethod(2, AMQPQueueClass, 11, 1, 'b', 0, 0, 0, 0, 0, 0, 0, 0)}},
	}
	for _, tc := range cases {
		req := bytes.Join(tc.requests, nil)
		resp := bytes.Join(tc.responses, nil)
		for split := 0; split <= max(len(req), len(resp)); split++ {
			for _, requestDirection := range []comm.NICDirection{comm.NICDEgress, comm.NICDIngress} {
				t.Run(fmt.Sprintf("%s/split_%d/direction_%d", tc.name, split, requestDirection), func(t *testing.T) {
					dec := tc.newDecoder()
					feed := func(direction comm.NICDirection, payload []byte, base uint32) {
						at := min(split, len(payload))
						for _, end := range []int{at, len(payload)} {
							start := 0
							if end == len(payload) && at != len(payload) {
								start = at
							}
							if end <= start {
								continue
							}
							dec.Decode(direction, &comm.NetwrkData{Payload: payload[start:end], CaptureSize: end - start,
								TCPSeq: base + uint32(start), TS: uint64(base) + uint64(start) + 1, TSTail: uint64(base) + uint64(end) + 1}, 1, nil)
							if at == len(payload) {
								break
							}
						}
					}
					feed(requestDirection, req, 100)
					responseDirection := comm.NICDIngress
					if requestDirection == comm.NICDIngress {
						responseDirection = comm.NICDEgress
					}
					feed(responseDirection, resp, 200)
					got := dec.Export(false)
					if len(got) != 2 {
						t.Fatalf("exported %d transactions, want 2", len(got))
					}
					for i, row := range got {
						wantReq, wantResp := uint32(100), uint32(200)
						if i == 1 {
							wantReq += uint32(len(tc.requests[0]))
							wantResp += uint32(len(tc.responses[0]))
						}
						if row.Meta.ReqTCPSeq != wantReq || row.Meta.RespTCPSeq != wantResp {
							t.Errorf("transaction %d sequences %d/%d, want %d/%d", i, row.Meta.ReqTCPSeq, row.Meta.RespTCPSeq, wantReq, wantResp)
						}
					}
				})
			}
		}
	}
}
