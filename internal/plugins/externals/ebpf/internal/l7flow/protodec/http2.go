//go:build linux
// +build linux

package protodec

import (
	"os"
	"strconv"
	"strings"

	"github.com/GuanceCloud/cliutils/point"
	"golang.org/x/net/http2"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l4log"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/tracing"
)

type h2Info struct {
	isGRPC   bool
	streamid uint32

	meta ProtoMeta

	method string
	path   string
	host   string

	statusCode int

	reqBytes  int64
	respBytes int64

	ktime [4]uint64
	dur   [2]uint64

	grpcStatusCode int
	grpcMessage    string
	reqResp        int8
	hFinished      bool
	ts             int64
}

type h2DecPipe struct {
	memory        decoderMemory
	direction     comm.Direcion
	elems         []*h2Info
	index         map[uint32]*h2Info
	indexPeak     int
	dec           *l4log.HTTP2Decoder
	proto         L7Protocol
	connClosed    bool
	aggregateOnly bool
	limit         int
}

const (
	h2StreamLimitEnv     = "DK_EBPF_L7FLOW_HTTP2_STREAM_LIMIT"
	defaultH2StreamLimit = 1024
	maxH2StreamLimit     = 65_536
)

func H2ProtoDetect(data []byte, actSize int) (L7Protocol, ProtoDecPipe, bool) {
	if v := l4log.HasHTTP2Magic(data); v > 0 {
		return ProtoHTTP2, newH2DecPipe(ProtoHTTP2), true
	}
	return ProtoUnknown, nil, false
}

func (dec *h2DecPipe) GetElem(streamid uint32) *h2Info {
	if dec.index == nil {
		dec.index = make(map[uint32]*h2Info, len(dec.elems))
		for _, elem := range dec.elems {
			dec.index[elem.streamid] = elem
		}
	}
	if elem := dec.index[streamid]; elem != nil {
		return elem
	}
	limit := dec.streamLimit()
	if len(dec.elems) >= limit {
		exporter.IncBPFEventDrop("l7flow", "http2_stream", "limit")
		return nil
	}
	elem := &h2Info{
		streamid: streamid,
	}

	dec.elems = append(dec.elems, elem)
	dec.index[streamid] = elem
	dec.indexPeak = max(dec.indexPeak, len(dec.index))
	dec.memory.pending += h2InfoBytes(elem)
	return elem
}

func (dec *h2DecPipe) Decode(txRx comm.NICDirection, data *comm.NetwrkData,
	ts int64, thrTr threadTrace,
) {
	if len(data.Payload) == 0 {
		return
	}

	frames, err := dec.dec.Decode(txRx == comm.NICDEgress, data.Payload)
	if err != nil {
		exporter.IncBPFEventDrop("l7flow", "http2_stream", "invalid_frames")
		log.Debug(err)
		dec.elems = nil
		dec.index = nil
		dec.indexPeak = 0
		dec.memory.pending = 0
		return
	}

	seqOffset := data.TCPSeq

	var elem *h2Info
	var currentStreamID uint32
	var tsSetted bool
	for _, fr := range frames.Fr {
		frHdr := fr.Header()
		frLen := frHdr.Length + 9
		frBytesCount := int64(0)

		curSeqOffset := seqOffset
		seqOffset += frLen

		if frHdr.StreamID == 0 {
			continue
		}

		if elem == nil || currentStreamID != frHdr.StreamID {
			currentStreamID = frHdr.StreamID
			elem = dec.GetElem(currentStreamID)
			tsSetted = false
		}
		if elem == nil {
			continue
		}

		before := h2InfoBytes(elem)
		switch fr := fr.(type) {
		case *l4log.H2HeaderFrame:
			for _, hdr := range fr.Headers {
				switch hdr.Name {
				case l4log.H2HdrMethod:
					elem.method = hdr.Value
					elem.meta.ReqTCPSeq = curSeqOffset
					elem.reqResp = 1
					elem.ktime[0] = data.TSTail
					elem.dur[0] = data.TS
					elem.ts = ts
					elem.meta.Threads[0] = data.Thread

					if dec.direction == comm.DUnknown {
						switch txRx { //nolint:exhaustive
						case comm.NICDIngress:
							dec.direction = comm.DIn
						case comm.NICDEgress:
							dec.direction = comm.DOut
						}
					}

					if dec.direction == comm.DIn && thrTr != nil {
						elem.meta.InnerID = thrTr.Insert(dec.direction, int32(data.Conn.Pid), data.Thread, data.TSTail)
					}

				case l4log.H2HdrPath:
					elem.path = hdr.Value
				case l4log.H2HdrScheme:
				case l4log.H2HdrHost:
					elem.host = normalizeHTTPHost(hdr.Value)
				case l4log.H2HdrStatus:
					v, _ := strconv.ParseInt(hdr.Value, 10, 32)
					elem.statusCode = int(v)
					elem.meta.RespTCPSeq = curSeqOffset
					elem.reqResp = 2
					elem.ktime[2] = data.TSTail
					elem.dur[1] = data.TS
					elem.meta.Threads[1] = data.Thread

					if dec.direction == comm.DUnknown {
						switch txRx { //nolint:exhaustive
						case comm.NICDIngress:
							dec.direction = comm.DOut
						case comm.NICDEgress:
							dec.direction = comm.DIn
						}
					}
				case "content-type":
					if hdr.Value == "application/grpc" {
						elem.isGRPC = true
					}
				case "grpc-status":
					st, _ := strconv.ParseInt(hdr.Value, 10, 32)
					elem.grpcStatusCode = int(st)
				case "grpc-message":
					elem.grpcMessage = hdr.Value
				case "x-datadog-trace-id":
					elem.meta.TraceID.Low = uint64(tracing.DecTraceOrSpanid2ID64(hdr.Value))
					elem.meta.SpanHexEnc = false
				case "x-datadog-span-id":
					elem.meta.ParentSpanID = tracing.DecTraceOrSpanid2ID64(hdr.Value)
				case "x-datadog-sampling-priority":
					elem.meta.SampledSpan = tracing.SampledDataDog(hdr.Value)
				case "traceparent":
					if elem.meta.TraceID.Zero() && elem.meta.ParentSpanID.Zero() {
						elem.meta.SpanHexEnc = true
						traceParent := strings.Split(hdr.Value, "-")
						if len(traceParent) == 4 {
							elem.meta.SampledSpan = tracing.SampledW3C(traceParent[3])
							elem.meta.TraceID = tracing.HexTraceid2ID128(traceParent[1])
							elem.meta.ParentSpanID = tracing.HexSpanid2ID64(traceParent[2])
							elem.meta.SpanHexEnc = true
						}
					}
				default:
					// pass
				}
			}

			frBytesCount = int64(frLen)
		case *l4log.H2DataFrame:
			frBytesCount = int64(frLen)
		}

		if !tsSetted {
			switch elem.reqResp {
			case 1:
				elem.ktime[1] = data.TSTail
			case 2:
				elem.ktime[3] = data.TSTail
			}
		}

		switch dec.direction { //nolint:exhaustive
		case comm.DIn:
			switch txRx { //nolint:exhaustive
			case comm.NICDIngress:
				elem.reqBytes += frBytesCount
			case comm.NICDEgress:
				elem.respBytes += frBytesCount
			}
		case comm.DOut:
			switch txRx { //nolint:exhaustive
			case comm.NICDIngress:
				elem.respBytes += frBytesCount
			case comm.NICDEgress:
				elem.reqBytes += frBytesCount
			}
		}

		dec.memory.pending += h2InfoBytes(elem) - before
		// FlagDataEndStream == FlagHeadersEndStream
		if elem.reqResp == 2 && frHdr.Flags.Has(http2.FlagDataEndStream) {
			elem.hFinished = true
		}
	}
}

func (dec *h2DecPipe) Export(force bool) []*ProtoData {
	var rst []*ProtoData
	var keep []*h2Info
	keptBytes := 0
	for _, inf := range dec.elems {
		if inf == nil {
			continue
		}
		if inf.hFinished && inf.method != "" && inf.statusCode != 0 {
			summary := &HTTPTransaction{Method: inf.method, Path: inf.path, Host: inf.host, Status: inf.statusCode, GRPCStatus: inf.grpcStatusCode, GRPCMessage: inf.grpcMessage}
			if dec.direction == comm.DIn {
				summary.ReadBytes, summary.WrittenBytes = inf.reqBytes, inf.respBytes
			} else {
				summary.ReadBytes, summary.WrittenBytes = inf.respBytes, inf.reqBytes
			}
			proto := ProtoHTTP2
			if inf.isGRPC {
				proto = ProtoGRPC
			}
			var kvs point.KVs
			if !dec.aggregateOnly {
				kvs = summary.Fields(proto)
			}

			dur := elapsed(inf.ktime[3], inf.ktime[0])
			cost := elapsed(inf.ktime[2], inf.ktime[1])
			rst = append(rst, &ProtoData{
				Meta:      inf.meta,
				Time:      inf.ts,
				KVs:       kvs,
				HTTP:      summary,
				Cost:      cost,
				Duration:  dur,
				Direction: dec.direction,
				L7Proto:   proto,
				KTime:     inf.ktime[1],
			})
			delete(dec.index, inf.streamid)
		} else {
			keep = append(keep, inf)
			keptBytes += h2InfoBytes(inf)
		}
	}
	dec.elems = keep
	if len(keep) == 0 {
		dec.index = nil
		dec.indexPeak = 0
	}
	dec.memory.pending = keptBytes
	return rst
}

func (dec *h2DecPipe) streamLimit() int {
	if dec == nil {
		return defaultH2StreamLimit
	}
	if dec.limit <= 0 {
		dec.limit = h2StreamLimit()
	}
	return dec.limit
}

func h2StreamLimit() int {
	raw := strings.TrimSpace(os.Getenv(h2StreamLimitEnv))
	if raw == "" {
		return defaultH2StreamLimit
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit <= 0 {
		log.Warnf("invalid %s=%q, use default %d", h2StreamLimitEnv, raw, defaultH2StreamLimit)
		return defaultH2StreamLimit
	}
	if limit > maxH2StreamLimit {
		return maxH2StreamLimit
	}
	return limit
}

func (dec *h2DecPipe) Proto() L7Protocol {
	return dec.proto
}

func (dec *h2DecPipe) ConnClose() {
	dec.connClosed = true
}

func newH2DecPipe(L7Protocol) ProtoDecPipe {
	return &h2DecPipe{
		dec:   l4log.NewH2Dec(),
		limit: h2StreamLimit(),
	}
}

func (dec *h2DecPipe) SetDetailedExport(enabled bool) { dec.aggregateOnly = !enabled }
