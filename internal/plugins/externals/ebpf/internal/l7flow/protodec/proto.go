//go:build linux
// +build linux

package protodec

import (
	"strconv"
	"strings"

	"github.com/GuanceCloud/cliutils/point"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/pkg/cli"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/pkg/spanid"
)

type L7Protocol int

const (
	DirectionOutgoing = "outgoing"
	DirectionIncoming = "incoming"
	DirectionUnknown  = "unknown"

	NoValue = "N/A"
)

const (
	ProtoUnknown L7Protocol = iota
	ProtoHTTP
	ProtoHTTP2
	ProtoGRPC
	ProtoMySQL
	ProtoRedis
	ProtoAMQP
	ProtoPgsql
)

var _protoSet = &ProtoSet{
	protoDect:  map[L7Protocol]protoDectFn{},
	protoOrder: []L7Protocol{},
	protoAgg:   map[L7Protocol](func(L7Protocol) AggPool){},
}

type AggPool interface {
	Proto() L7Protocol
	Obs(conn *comm.ConnectionInfo, data *ProtoData)
	Export(tags map[string]string, k8sInfo *cli.K8sInfo) []*point.Point
	Cleanup()
}

type protoDectFn func([]byte, int) (L7Protocol, ProtoDecPipe, bool)

type ProtoSet struct {
	protoDect  map[L7Protocol]protoDectFn
	protoOrder []L7Protocol
	protoAgg   map[L7Protocol](func(L7Protocol) AggPool)
}

func (p *ProtoSet) RegisterDetector(proto L7Protocol, fnDect protoDectFn) {
	if _, ok := p.protoDect[proto]; !ok {
		p.protoOrder = append(p.protoOrder, proto)
	}
	p.protoDect[proto] = fnDect
}

func (p *ProtoSet) RegisterAggregator(proto L7Protocol, fn func(L7Protocol) AggPool) {
	p.protoAgg[proto] = fn
}

func (p *ProtoSet) ProtoDetector(data []byte, actSize int) (L7Protocol, ProtoDecPipe, bool) {
	for _, protoID := range p.protoOrder {
		fn, ok := p.protoDect[protoID]
		if !ok {
			continue
		}
		proto, pipe, ok := fn(data, actSize)
		if ok {
			return proto, pipe, ok
		}
	}
	return ProtoUnknown, nil, false
}

func (p *ProtoSet) NewProtoAggregators() map[L7Protocol]AggPool {
	r := make(map[L7Protocol]AggPool)
	for k, v := range p.protoAgg {
		r[k] = v(k)
	}
	return r
}

func SubProtoSet(protos ...L7Protocol) *ProtoSet {
	newP := &ProtoSet{
		protoDect:  map[L7Protocol]protoDectFn{},
		protoOrder: []L7Protocol{},
		protoAgg:   map[L7Protocol](func(L7Protocol) AggPool){},
	}
	for _, proto := range protos {
		if d, ok := _protoSet.protoDect[proto]; ok {
			newP.RegisterDetector(proto, d)
		}
		if a, ok := _protoSet.protoAgg[proto]; ok {
			newP.protoAgg[proto] = a
		}
	}
	return newP
}

func (p L7Protocol) StringLower() string {
	switch p { //nolint:exhaustive
	case ProtoHTTP:
		return "http"
	case ProtoHTTP2:
		return "http2"
	case ProtoGRPC:
		return "grpc"
	case ProtoMySQL:
		return "mysql"
	case ProtoRedis:
		return "redis"
	case ProtoAMQP:
		return "amqp"
	case ProtoPgsql:
		return "postgresql"
	default:
		return "unknown"
	}
}

func (p L7Protocol) String() string {
	switch p { //nolint:exhaustive
	case ProtoHTTP:
		return "HTTP"
	case ProtoHTTP2:
		return "HTTP2"
	case ProtoGRPC:
		return "gRPC"
	case ProtoMySQL:
		return "MySQL"
	case ProtoRedis:
		return "Redis"
	case ProtoAMQP:
		return "AMQP"
	case ProtoPgsql:
		return "PostgreSQL"
	default:
		return "unknown"
	}
}

func ProtocalNum(p string) L7Protocol {
	p = strings.ToLower(p)
	switch p { //nolint:exhaustive
	case "http":
		return ProtoHTTP
	case "http2":
		return ProtoHTTP2
	case "grpc":
		return ProtoGRPC
	case "mysql":
		return ProtoMySQL
	case "redis":
		return ProtoRedis
	case "amqp":
		return ProtoAMQP
	case "postgresql":
		return ProtoPgsql
	default:
		return ProtoUnknown
	}
}

var AllProtos = []L7Protocol{ProtoHTTP, ProtoHTTP2, ProtoGRPC, ProtoMySQL, ProtoRedis, ProtoPgsql, ProtoAMQP}

type ProtoMeta struct {
	TraceID      spanid.ID128
	ParentSpanID spanid.ID64
	SpanHexEnc   bool
	SampledSpan  bool

	ReqTCPSeq  uint32
	RespTCPSeq uint32
	InnerID    int64

	// req, resp ;; sys_thread, user_thread
	Threads [2][2]uint64
}

type ProtoData struct {
	Meta      ProtoMeta
	KVs       point.KVs
	HTTP      *HTTPTransaction
	Cost      int64
	Duration  int64
	Direction comm.Direcion
	L7Proto   L7Protocol
	Time      int64
	KTime     uint64
}

type threadTrace interface {
	Insert(d comm.Direcion, pid int32, thrID [2]uint64, ts0_1 uint64) (id int64)
	GetInnerID(pid int32, thrID [2]uint64, ts uint64) int64
}

// GapRecoverer advances only missing ranges whose framing was already known.
// Returning false leaves the caller's conservative stream quarantine intact.
type GapRecoverer interface {
	RecoverGap(direction comm.NICDirection, bytes uint32) bool
}

type ProtoDecPipe interface {
	Proto() L7Protocol

	// TODO: 线程跟踪放到外面，由函数返回当前数据是 req/resp/data/error/... 状态
	Decode(txRx comm.NICDirection, data *comm.NetwrkData, ts int64, thrTr threadTrace)

	Export(force bool) []*ProtoData
	ConnClose()
}

func Init() {
	// HTTP
	_protoSet.RegisterDetector(ProtoHTTP, HTTPProtoDetect)
	// HTTP2 and gRPC
	_protoSet.RegisterDetector(ProtoHTTP2, H2ProtoDetect)
	_protoSet.RegisterDetector(ProtoGRPC, H2ProtoDetect)

	_protoSet.RegisterDetector(ProtoAMQP, AMQPProtoDetect)

	_protoSet.RegisterDetector(ProtoRedis, RedisProtoDetect)

	_protoSet.RegisterDetector(ProtoMySQL, MysqlProtoDetect)

	_protoSet.RegisterDetector(ProtoPgsql, PgsqlProtoDetect)

	_protoSet.RegisterAggregator(ProtoHTTP, newHTTPAggP)
}

// HTTPTransaction is the numeric/string summary consumed by aggregation.
// Point fields are optional and created only for detailed output.
type HTTPTransaction struct {
	Method, Path, Host, Version string
	Status                      int
	ReadBytes, WrittenBytes     int64
	GRPCStatus                  int
	GRPCMessage                 string
}

func (h *HTTPTransaction) Fields(proto L7Protocol) point.KVs {
	kvs := make(point.KVs, 0, 12)
	kvs = appendKV(kvs, comm.FieldBytesRead, h.ReadBytes)
	kvs = appendKV(kvs, comm.FieldBytesWritten, h.WrittenBytes)
	kvs = appendKV(kvs, comm.FieldHTTPMethod, h.Method)
	kvs = appendKV(kvs, comm.FieldHTTPRoute, h.Path)
	if h.Host != "" {
		kvs = appendKV(kvs, comm.FieldHTTPHost, h.Host)
	}
	if proto == ProtoHTTP {
		kvs = appendKV(kvs, comm.FieldHTTPVersion, h.Version)
	}
	kvs = appendKV(kvs, comm.FieldHTTPStatusCode, strconv.Itoa(h.Status))
	kvs = appendKV(kvs, comm.FieldStatus, httpCode2Status(h.Status))
	if proto == ProtoGRPC {
		if h.GRPCMessage != "" {
			kvs = appendKV(kvs, comm.FieldGRPCMessage, h.GRPCMessage)
		}
		kvs = appendKV(kvs, comm.FieldGRPCStatusCode, strconv.Itoa(h.GRPCStatus))
	}
	kvs = appendKV(kvs, comm.FieldOperation, proto.String())
	return appendKV(kvs, comm.FieldResource, h.Method+" "+h.Path)
}

func (data *ProtoData) PointFields() point.KVs {
	if data.KVs == nil && data.HTTP != nil {
		data.KVs = data.HTTP.Fields(data.L7Proto)
	}
	return data.KVs
}

// PossibleHTTPStart preserves split method, response and HTTP/2 preface
// prefixes. It is an exclusion hint only when no other decoder is enabled.
func PossibleHTTPStart(prefix []byte) bool {
	for _, start := range []string{"GET ", "POST ", "PUT ", "HEAD ", "PATCH ", "DELETE ", "OPTIONS ", "CONNECT ", "TRACE ", "HTTP/", "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n"} {
		n := min(len(prefix), len(start))
		if string(prefix[:n]) == start[:n] {
			return true
		}
	}
	return false
}
