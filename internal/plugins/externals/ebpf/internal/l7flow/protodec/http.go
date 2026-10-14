//go:build linux
// +build linux

package protodec

import (
	"bytes"
	"regexp"
	"strconv"

	"github.com/GuanceCloud/cliutils/logger"
	"github.com/GuanceCloud/cliutils/point"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
)

var _ ProtoDecPipe = (*httpDecPipe)(nil)

var (
	RequestPrefixHTTP  = regexp.MustCompile(`^(?:GET|PUT|POST|HEAD|PATCH|DELETE|OPTIONS|CONNECT|TRACE) `)
	ResponsePrefixHTTP = regexp.MustCompile(`^HTTP/\d.\d \d{3}`)
)

var log = logger.SLogger("decoder")

const (
	HTTPMethodUnknown = 0x00 + iota
	HTTPMethodGET
	HTTPMethodPOST
	HTTPMethodPUT
	HTTPMethodDELETE
	HTTPMethodHEAD
	HTTPMethodOPTIONS
	HTTPMethodPATCH

	HTTPMethodCONNECT
	HTTPMethodTRACE
)

func HTTPMethodInt(method int) string {
	switch method {
	case HTTPMethodGET:
		return "GET"
	case HTTPMethodPOST:
		return "POST"
	case HTTPMethodPUT:
		return "PUT"
	case HTTPMethodDELETE:
		return "DELETE"
	case HTTPMethodHEAD:
		return "HEAD"
	case HTTPMethodOPTIONS:
		return "OPTIONS"
	case HTTPMethodPATCH:
		return "PATCH"
	case HTTPMethodCONNECT:
		return "CONNECT"
	case HTTPMethodTRACE:
		return "TRACE"
	default:
		return ""
	}
}

// func HTTPMethodString(method string) int {
// 	switch method {
// 	case "GET":
// 		return HTTPMethodGET
// 	case "POST":
// 		return HTTPMethodPOST
// 	case "PUT":
// 		return HTTPMethodPUT
// 	case "DELETE":
// 		return HTTPMethodDELETE
// 	case "HEAD":
// 		return HTTPMethodHEAD
// 	case "OPTIONS":
// 		return HTTPMethodOPTIONS
// 	case "PATCH":
// 		return HTTPMethodPATCH
// 	default:
// 		return HTTPMethodUnknown
// 	}
// }

func FindHTTPURI(payload []byte) string {
	idx := bytes.Index(payload, []byte(" "))

	if idx == -1 || idx+1 >= len(payload) {
		return ""
	}

	uri := payload[idx+1:]

	idx2 := bytes.Index(uri, []byte(" "))
	if idx2 != -1 {
		uri = uri[:idx2]
	}

	startOffset := -1
	switch {
	case len(uri) > 8 && (string(uri[:8]) == "https://"):
		off := bytes.Index(uri[8:], []byte("/"))
		if off == -1 {
			return "/"
		}
		startOffset = 8 + off
	case len(uri) > 7 && (string(uri[:7]) == "http://"):
		off := bytes.Index(uri[7:], []byte("/"))
		if off == -1 {
			return "/"
		}
		startOffset = 7 + off
	case (len(uri) > 0) && (string(uri[:1]) == "/"):
		startOffset = 0
	}

	if startOffset == -1 {
		return ""
	}

	endOffset := bytes.Index(uri, []byte("?"))
	if endOffset > 0 && startOffset < endOffset {
		return string(uri[startOffset:endOffset])
	}
	return string(uri[startOffset:])
}

func HTTPProtoDetect(data []byte, actSize int) (L7Protocol, ProtoDecPipe, bool) {
	// A response syscall may complete before the request syscall returns. The
	// decoder retains displaced responses and reports only matched requests.
	if RequestPrefixHTTP.Match(data) || ResponsePrefixHTTP.Match(data) {
		return ProtoHTTP, newHTTPDecPipe(ProtoHTTP), true
	}

	return ProtoUnknown, nil, false
}

type httpInfo struct {
	meta ProtoMeta

	method string
	path   string
	host   string

	httpVersion string

	statusCode int

	reqBytes  int64
	respBytes int64

	ktime    [4]uint64
	ts       int64
	dur      [2]uint64
	reqDone  bool
	respDone bool
}

type httpDecPipe struct {
	memory            decoderMemory
	direction         comm.Direcion
	infCache          []*httpInfo
	inf               *httpInfo
	connClosed        bool
	aggregateOnly     bool
	streams           [2]httpStream
	requests          []*httpInfo
	desynced          bool
	upgraded          bool
	deferredResponses []httpResponseFragment
	deferredBytes     int
	deferredHead      int
}

func (dec *httpDecPipe) Proto() L7Protocol {
	return ProtoHTTP
}

func (dec *httpDecPipe) Export(force bool) []*ProtoData {
	if force {
		dec.finishClose()
	}

	var result []*ProtoData

	for _, inf := range dec.infCache {
		if inf == nil {
			continue
		}

		summary := &HTTPTransaction{Method: inf.method, Path: inf.path, Host: inf.host, Version: inf.httpVersion, Status: inf.statusCode}
		if dec.direction == comm.DIn {
			summary.ReadBytes, summary.WrittenBytes = inf.reqBytes, inf.respBytes
		} else {
			summary.ReadBytes, summary.WrittenBytes = inf.respBytes, inf.reqBytes
		}
		var kvs point.KVs
		if !dec.aggregateOnly {
			kvs = summary.Fields(ProtoHTTP)
		}

		dur := elapsed(inf.ktime[3], inf.ktime[0])
		cost := elapsed(inf.ktime[2], inf.ktime[1])
		result = append(result, &ProtoData{
			Meta:      inf.meta,
			Time:      inf.ts,
			KVs:       kvs,
			HTTP:      summary,
			Cost:      cost,
			Duration:  dur,
			Direction: dec.direction,
			L7Proto:   ProtoHTTP,
			KTime:     inf.ktime[1],
		})
	}

	for i := range dec.infCache {
		dec.infCache[i] = nil
	}
	dec.infCache = dec.infCache[:0]
	dec.memory.completed = 0
	// The last request is otherwise kept alive after its output has been handed off.
	if dec.inf != nil && dec.inf.reqDone && dec.inf.respDone {
		dec.inf = nil
	}

	return result
}

func (dec *httpDecPipe) ConnClose() {
	dec.connClosed = true
	dec.finishClose()
}

func newHTTPDecPipe(L7Protocol) ProtoDecPipe {
	return &httpDecPipe{}
}

func httpMethod(d []byte) (string, bool) {
	result := RequestPrefixHTTP.Find(d)
	if len(result) == 0 {
		return "", false
	}
	return string(result[0 : len(result)-1]), true
}

func httpProtoVersion(d []byte) (string, int, bool) {
	result := ResponsePrefixHTTP.Find(d)
	if len(result) != 12 {
		return "", 0, false
	}
	i, err := strconv.ParseInt(string(result[9:12]), 10, 32)
	if err != nil {
		return "", 0, false
	}
	return string(result[5:8]), int(i), true
}

func httpCode2Status(code int) string {
	switch {
	case code < 400:
		return "ok"
	case code >= 400 && code < 500:
		return "warning"
	case code >= 500:
		return "error"
	default:
		return ""
	}
}

func (dec *httpDecPipe) SetDetailedExport(enabled bool) { dec.aggregateOnly = !enabled }
