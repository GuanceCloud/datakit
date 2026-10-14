//go:build linux

package protodec

import (
	"bytes"
	"testing"
	"unsafe"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
)

func BenchmarkDecoderMemoryPending(b *testing.B) {
	for _, proto := range []string{"http", "redis", "pgsql", "http2"} {
		b.Run(proto, func(b *testing.B) {
			var pipe interface{ BufferedBytes() int }
			switch proto {
			case "http":
				dec := &httpDecPipe{}
				protocolEvent(dec, comm.NICDEgress, bytes.Repeat([]byte("GET /x HTTP/1.1\r\nHost: example.test\r\n\r\n"), 128), 1)
				pipe = dec
			case "redis":
				dec := &redisDecPipe{}
				protocolEvent(dec, comm.NICDEgress, bytes.Repeat([]byte("*1\r\n$4\r\nPING\r\n"), 128), 1)
				pipe = dec
			case "pgsql":
				dec := &pgsqlDecPipe{}
				protocolEvent(dec, comm.NICDEgress, bytes.Repeat(pgsqlFrame('Q', "SELECT 1\x00"), 128), 1)
				pipe = dec
			case "http2":
				dec := newH2DecPipe(ProtoHTTP2).(*h2DecPipe)
				for i := uint32(1); i <= 1000; i++ {
					dec.GetElem(i)
				}
				pipe = dec
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				decoderMemoryBenchmarkSink = benchmarkBufferedBytes(pipe)
			}
		})
	}
}

var decoderMemoryBenchmarkSink int

func BenchmarkRedisPipeline64(b *testing.B) {
	req := bytes.Repeat([]byte("*1\r\n$4\r\nPING\r\n"), 64)
	resp := bytes.Repeat([]byte("+OK\r\n"), 64)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		dec := &redisDecPipe{}
		protocolEvent(dec, comm.NICDEgress, req, 1)
		protocolEvent(dec, comm.NICDIngress, resp, 2)
		dec.Export(false)
	}
}
func BenchmarkMySQLResult100Rows(b *testing.B) {
	req := mysqlPacket(0, append([]byte{ComQuery}, []byte("SELECT x FROM t")...))
	resp := append(mysqlPacket(1, []byte{1}), mysqlPacket(2, []byte{3, 'd', 'e', 'f'})...)
	resp = append(resp, mysqlPacket(3, []byte{0xfe, 0, 0, 2, 0})...)
	for i := 0; i < 100; i++ {
		resp = append(resp, mysqlPacket(byte(i+4), []byte{1, '1'})...)
	}
	resp = append(resp, mysqlPacket(104, []byte{0xfe, 0, 0, 2, 0})...)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		dec := &mysqlDecPipe{}
		protocolEvent(dec, comm.NICDEgress, req, 1)
		protocolEvent(dec, comm.NICDIngress, resp, 2)
		if len(dec.Export(false)) != 1 {
			b.Fatal("missing result")
		}
	}
}

func BenchmarkHTTP2Lookup1000Streams(b *testing.B) {
	dec := newH2DecPipe(ProtoHTTP2).(*h2DecPipe)
	for id := uint32(1); id <= 1000; id++ {
		dec.GetElem(id)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if dec.GetElem(uint32(i%1000)+1) == nil {
			b.Fatal("missing stream")
		}
	}
}

//go:noinline
func benchmarkBufferedBytes(pipe interface{ BufferedBytes() int }) int { return pipe.BufferedBytes() }

func TestDecoderStructSizes(t *testing.T) {
	t.Logf("stream=%d http=%d redis=%d mysql=%d pgsql=%d amqp=%d h2=%d", unsafe.Sizeof(redisStream{}), unsafe.Sizeof(httpDecPipe{}), unsafe.Sizeof(redisDecPipe{}), unsafe.Sizeof(mysqlDecPipe{}), unsafe.Sizeof(pgsqlDecPipe{}), unsafe.Sizeof(amqpDecPipe{}), unsafe.Sizeof(h2DecPipe{}))
}
