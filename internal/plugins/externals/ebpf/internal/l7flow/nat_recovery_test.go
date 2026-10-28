//go:build linux

package l7flow

import (
	"context"
	"testing"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/protodec"
)

func TestSocketNATProofPreservesSyscallHTTP(t *testing.T) {
	for _, lateProof := range []bool{false, true} {
		name := "immediate"
		if lateProof {
			name = "delayed"
		}
		t.Run(name, func(t *testing.T) { testSocketNATProofSyscall(t, lateProof) })
	}
}

func testSocketNATProofSyscall(t *testing.T, lateProof bool) {
	t.Helper()
	protodec.Init()
	ctx, cancel := context.WithCancel(context.Background())
	tracer := newTracer(ctx, &apiTracerConfig{protos: map[protodec.L7Protocol]struct{}{protodec.ProtoHTTP: {}}, selfPid: -1})
	defer func() { cancel(); tracer.connWatcher.finish() }()
	conn := comm.ConnectionInfo{Netns: 42, Saddr: [4]uint32{0, 0, 0, 1}, Daddr: [4]uint32{0, 0, 0, 2}, Sport: 50000, Dport: 8080,
		NATDaddr: [4]uint32{0, 0, 0, 3}, NATDport: 80, NATState: comm.NATProven}
	req := []byte("GET /nat-recovery HTTP/1.1\r\nHost: example\r\n\r\n")
	resp := []byte("HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
	id := CUniID{id: 1, ktime: 1}
	for i := 0; i < 2; i++ {
		for j := 0; j < 2; j++ {
			d := &comm.NetwrkData{Conn: conn, Timeline: true, WireSeq: true, WireBase: [2]uint32{2000, 1000},
				TS: uint64(100 + i*200 + j*100), TSTail: uint64(101 + i*200 + j*100)}
			if j == 0 {
				d.Fn, d.FnCallSize, d.TCPSeq = comm.FnSysWrite, len(req), 1000+uint32(i*len(req))
				d.Payload = append([]byte(nil), req...)
			} else {
				d.Fn, d.FnCallSize, d.TCPSeq, d.Payload = comm.FnSysRead, len(resp), 2000+uint32(i*len(resp)), append([]byte(nil), resp...)
			}
			// Once proven, an unavailable later lookup cannot erase the binding.
			if i != 0 || lateProof && i == 0 && j == 0 {
				d.Conn.NATState, d.Conn.NATDaddr, d.Conn.NATDport = comm.NATUnknown, [4]uint32{}, 0
			}
			d.CaptureSize = len(d.Payload)
			tracer.connWatcher.handle(time.Now().UnixNano(), id, d)
		}
	}
	cancel()
	tracer.connWatcher.finish()
	pts := tracer.aggPool[protodec.ProtoHTTP].Export(nil, nil)
	if len(pts) != 1 || pts[0].Get("count") != int64(2) ||
		pts[0].Get("client_sent") != int64(2*len(req)) || pts[0].Get("server_sent") != int64(2*len(resp)) ||
		pts[0].Get("dst_nat_port") != "80" {
		t.Fatalf("syscall events lost HTTP/NAT accounting: %v", pts)
	}
}

func TestReadMetaUsesOnlyProvenSocketNAT(t *testing.T) {
	var event CNetEventComm
	event.meta.nat_daddr, event.meta.nat_dport = [4]uint32{0, 0, 0, 3}, 80
	for _, state := range []uint16{comm.NATUnknown, comm.NATProven, comm.NATConflict} {
		event.meta.nat_state = state
		conn := comm.ConnectionInfo{NATDport: 1234}
		readMeta(&event, &conn)
		if conn.NATState != state || (conn.NATDport == 80) != (state == comm.NATProven) {
			t.Fatalf("state %d exported unproven endpoint: %+v", state, conn)
		}
	}
}
