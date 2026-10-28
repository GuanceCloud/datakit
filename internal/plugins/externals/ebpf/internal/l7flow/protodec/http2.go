//go:build linux
// +build linux

package protodec

import (
	"os"
	"strconv"
	"strings"

	"github.com/GuanceCloud/cliutils/point"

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
	ended          [2]bool
	slot           int
	hFinished      bool
	ts             int64
}

type h2DecPipe struct {
	memory        decoderMemory
	direction     comm.Direcion
	elems         []*h2Info
	index         map[uint32]*h2Info // nil values retain RSTs preceding their first HEADERS
	indexPeak     int
	pendingResets int
	seen          [2]uint32
	closedAfter   [2]uint32 // last accepted ID plus one; zero means no GOAWAY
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
	return dec.getHeaderElem(streamid, true)
}

// Only initiating request HEADERS advance the retirement watermark. A response
// can complete first on another CPU, including before a lower-ID request event.
func (dec *h2DecPipe) getHeaderElem(streamid uint32, request bool) *h2Info {
	if cutoff := dec.closedAfter[streamid&1]; cutoff != 0 && streamid >= cutoff {
		return nil
	}
	parity := streamid & 1
	previous := dec.seen[parity]
	if request {
		dec.seen[parity] = max(previous, streamid)
	}
	if elem, observed := dec.index[streamid]; observed {
		if elem == nil && request {
			// The initiating HEADERS retires an early reset marker. Late
			// response headers must not erase it before that request arrives.
			delete(dec.index, streamid)
			dec.pendingResets--
		}
		return elem
	}
	if streamid <= previous {
		return nil
	}
	if len(dec.index)-dec.pendingResets >= dec.streamLimit() {
		exporter.IncBPFEventDrop("l7flow", "http2_stream", "limit")
		return nil
	}
	if dec.index == nil {
		dec.index = make(map[uint32]*h2Info)
	}
	elem := &h2Info{streamid: streamid, slot: len(dec.elems)}
	dec.elems = append(dec.elems, elem)
	dec.index[streamid] = elem
	dec.indexPeak = max(dec.indexPeak, len(dec.index))
	dec.memory.pending += h2InfoBytes(elem)
	return elem
}

// A terminated incomplete stream owns no exportable transaction. Swap removal
// releases it immediately without a linear scan or a closed-stream cache.
func (dec *h2DecPipe) discardStream(elem *h2Info) {
	delete(dec.index, elem.streamid)
	dec.memory.pending -= h2InfoBytes(elem)
	last := len(dec.elems) - 1
	moved := dec.elems[last]
	dec.elems[elem.slot] = moved
	moved.slot = elem.slot
	dec.elems[last] = nil
	dec.elems = dec.elems[:last]
	exporter.IncBPFEventDrop("l7flow", "http2_stream", "incomplete_transaction")
}

// Keep early terminal facts in the existing identity index, without allocating
// a transaction or another cache. Their count uses the existing stream allowance,
// independently of live transactions; the decoder memory budget covers both.
func (dec *h2DecPipe) retireStream(id uint32) bool {
	if elem := dec.index[id]; elem != nil {
		dec.discardStream(elem)
	}
	if id <= dec.seen[id&1] || dec.closedAfter[id&1] != 0 && id >= dec.closedAfter[id&1] {
		return true
	}
	if _, pending := dec.index[id]; pending {
		return true
	}
	if dec.pendingResets >= dec.streamLimit() {
		return false
	}
	if dec.index == nil {
		dec.index = make(map[uint32]*h2Info)
	}
	dec.index[id] = nil
	dec.pendingResets++
	dec.indexPeak = max(dec.indexPeak, len(dec.index))
	return true
}

// Preserve already completed output when protocol identity becomes uncertain.
// Only unfinished payload and early terminal identities belong to the parser.
func (dec *h2DecPipe) invalidate() {
	dec.dec.Invalidate()
	for i := len(dec.elems) - 1; i >= 0; i-- {
		if !dec.elems[i].hFinished {
			dec.discardStream(dec.elems[i])
		}
	}
	dec.index = nil
	dec.indexPeak, dec.pendingResets = 0, 0
}

func (dec *h2DecPipe) requestSide(direction comm.NICDirection) bool {
	return dec.direction == comm.DIn && direction == comm.NICDIngress ||
		dec.direction == comm.DOut && direction == comm.NICDEgress
}

func (dec *h2DecPipe) Decode(txRx comm.NICDirection, data *comm.NetwrkData,
	ts int64, thrTr threadTrace,
) {
	if data == nil || len(data.Payload) == 0 {
		return
	}
	frames, err := dec.dec.DecodeWithPosition(txRx == comm.NICDEgress, data.Payload, l4log.H2FramePosition{
		Seq: data.TCPSeq, TS: int64(data.TSTail), Duration: data.TS,
		Thread: data.Thread, Time: ts, PID: data.Conn.Pid,
	})
	if err != nil {
		exporter.IncBPFEventDrop("l7flow", "http2_stream", "invalid_frames")
		log.Debug(err)
		dec.invalidate()
		return
	}
	for _, frame := range frames.Fr {
		if goaway, ok := frame.(*l4log.H2GoAwayFrame); ok {
			if dec.direction != comm.DUnknown {
				parity := uint32(1) // a server rejects client-initiated streams
				if dec.requestSide(txRx) {
					parity = 0
				}
				cutoff := goaway.LastStreamID + 1
				if dec.closedAfter[parity] == 0 || cutoff < dec.closedAfter[parity] {
					dec.closedAfter[parity] = cutoff
				}
				for id, elem := range dec.index {
					if id&1 == parity && id > goaway.LastStreamID {
						if elem == nil {
							delete(dec.index, id)
							dec.pendingResets--
						} else {
							dec.discardStream(elem)
						}
					}
				}
			}
			continue
		}
		header := frame.Header()
		if header.StreamID == 0 {
			continue
		}
		elem := dec.index[header.StreamID]
		switch f := frame.(type) {
		case *l4log.H2RSTStreamFrame:
			if !dec.retireStream(header.StreamID) {
				dec.invalidate()
				exporter.IncBPFEventDrop("l7flow", "http2_stream", "terminal_limit")
				return
			}
			continue
		case *l4log.H2HeaderFrame:
			for _, field := range f.Headers {
				if field.Name == l4log.H2HdrMethod || field.Name == l4log.H2HdrStatus {
					elem = dec.getHeaderElem(header.StreamID, field.Name == l4log.H2HdrMethod)
					break
				}
			}
		case *l4log.H2DataFrame:
			// DATA and other control frames never invent a transaction.
		default:
			continue
		}
		if elem == nil {
			continue
		}
		before := h2InfoBytes(elem)
		if headers, ok := frame.(*l4log.H2HeaderFrame); ok {
			dec.applyHeaders(elem, headers, txRx, thrTr)
		}
		if dec.requestSide(txRx) {
			elem.reqBytes += int64(header.Length) + 9
			elem.ktime[1] = max(elem.ktime[1], data.TSTail)
		} else {
			elem.respBytes += int64(header.Length) + 9
			elem.ktime[3] = max(elem.ktime[3], data.TSTail)
		}
		dec.memory.pending += h2InfoBytes(elem) - before
		if l4log.HTTP2StreamEnded(header) {
			index := 0
			if txRx == comm.NICDIngress {
				index = 1
			}
			elem.ended[index] = true
			if elem.ended[0] && elem.ended[1] {
				elem.hFinished = true
				delete(dec.index, elem.streamid)
			}
		}
	}
}

func (dec *h2DecPipe) applyHeaders(elem *h2Info, frame *l4log.H2HeaderFrame, direction comm.NICDirection, thrTr threadTrace) {
	position := frame.Position()
	for _, hdr := range frame.Headers {
		switch hdr.Name {
		case l4log.H2HdrMethod:
			if elem.method != "" {
				continue
			}
			elem.method = hdr.Value
			elem.meta.ReqTCPSeq = position.Seq
			elem.ktime[0], elem.dur[0], elem.ts = uint64(position.TS), position.Duration, position.Time
			elem.meta.Threads[0] = position.Thread
			if dec.direction == comm.DUnknown {
				dec.direction = comm.DOut
				if direction == comm.NICDIngress {
					dec.direction = comm.DIn
				}
			}
			if dec.direction == comm.DIn && thrTr != nil {
				elem.meta.InnerID = thrTr.Insert(dec.direction, int32(position.PID), position.Thread, uint64(position.TS))
			}
		case l4log.H2HdrPath:
			elem.path = hdr.Value
		case l4log.H2HdrHost:
			elem.host = normalizeHTTPHost(hdr.Value)
		case l4log.H2HdrStatus:
			status, _ := strconv.Atoi(hdr.Value)
			if status < 200 || elem.statusCode != 0 {
				continue
			}
			elem.statusCode = status
			elem.meta.RespTCPSeq = position.Seq
			elem.ktime[2], elem.dur[1] = uint64(position.TS), position.Duration
			elem.meta.Threads[1] = position.Thread
			if dec.direction == comm.DUnknown {
				dec.direction = comm.DIn
				if direction == comm.NICDIngress {
					dec.direction = comm.DOut
				}
			}
		case "content-type":
			elem.isGRPC = elem.isGRPC || strings.HasPrefix(hdr.Value, "application/grpc")
		case "grpc-status":
			status, _ := strconv.Atoi(hdr.Value)
			elem.grpcStatusCode = status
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
		}
	}
}

func (dec *h2DecPipe) Export(force bool) []*ProtoData {
	var rst []*ProtoData
	keep := dec.elems[:0]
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
		} else if force || dec.connClosed || inf.hFinished {
			delete(dec.index, inf.streamid)
			exporter.IncBPFEventDrop("l7flow", "http2_stream", "incomplete_transaction")
		} else {
			inf.slot = len(keep)
			keep = append(keep, inf)
			keptBytes += h2InfoBytes(inf)
		}
	}
	clear(dec.elems[len(keep):])
	dec.elems = keep
	if len(keep) == 0 {
		dec.elems = nil
	} else if cap(keep) > max(defaultH2StreamLimit, 2*len(keep)) {
		dec.elems = append([]*h2Info(nil), keep...)
	}
	if force || dec.connClosed || len(dec.index) == 0 {
		dec.index = nil
		dec.indexPeak, dec.pendingResets = 0, 0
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
