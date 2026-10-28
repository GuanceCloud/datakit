//go:build linux
// +build linux

package l4log

import (
	"bytes"
	"errors"
	"os"
	"strconv"
	"strings"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
)

type HTTP2LogElem struct {
	streamid uint32

	StreamID uint32 `json:"stream_id"`

	Direction string `json:"direction"`
	// tcp seq

	ChunkRange [2]int64 `json:"pkt_chunk_range"`

	reqSeq  uint32
	respSeq uint32

	isGRPC      bool
	grpcStatus  int
	grpcMessage string

	// fist packet arrive time
	// ReqTS  int64 `json:"req_first_arrive_ts"`
	// RespTS int64 `json:"resp_first_arrive_ts"`

	txFirstByteTS int64
	rxFirstByteTS int64

	txLastByteTS int64

	rxLastByteTS int64

	// tcp packets
	// txPkts int64
	// rxPkts int64

	txBytes int64
	rxBytes int64

	txRetransmits int
	rxRetransmits int

	// req/resp content size (tcp payload <http>)
	// Send int64 `json:"send_bytes"`
	// Recv int64 `json:"recv_bytes"`

	TraceID  string `json:"trace_id"`
	ParentID string `json:"parent_id"`

	TraceProvider string `json:"trace_provider,omitempty"`

	// HTTPVersion string
	ReqHeaders  map[string]string `json:"req_headers,omitempty"`
	RespHeaders map[string]string `json:"resp_headers,omitempty"`
	HeaderCount int               `json:"header_count,omitempty"`
	HeaderBytes int               `json:"header_bytes,omitempty"`

	UserAgent         string `json:"user_agent,omitempty"`
	ReqContentType    string `json:"req_content_type,omitempty"`
	RespContentType   string `json:"resp_content_type,omitempty"`
	ReqContentLength  *int64 `json:"req_content_length,omitempty"`
	RespContentLength *int64 `json:"resp_content_length,omitempty"`
	GRPCStatus        string `json:"grpc_status,omitempty"`
	GRPCMessage       string `json:"grpc_message,omitempty"`

	// URL
	Path  string `json:"path"`
	Host  string `json:"host,omitempty"`
	Param string `json:"param"`

	Method string `json:"method"`

	// response
	StatusCode int `json:"status_code"`

	retention l7Retention
	hState    int8 // 1: req, 2: resp
	hFinished bool
	ended     [2]bool

	messageCache string
	messageDirty bool
}

type HTTP2Log struct {
	elems        []*HTTP2LogElem
	active       map[uint32]*HTTP2LogElem // nil values retain early RSTs until HEADERS arrives
	seen         [2]uint32
	closedAfter  [2]uint32 // last accepted ID plus one; zero means no GOAWAY
	isGRPC       bool
	hasPlainHTTP bool
	isHTTP2      bool
	h2dec        *HTTP2Decoder

	flow             *tcpFlowTracker
	preface          http2PrefaceState
	streamLimit      int
	pendingResets    int
	completionBudget *l7CompletionBudget

	http2ProtocolProbe
}

// Until a preface is observed, probing needs no decoder or connection state.
type http2ProtocolProbe struct {
	probePackets   uint8
	probeExhausted bool
	probeBytes     int
}

func (probe *http2ProtocolProbe) shouldHandle(cnt []byte) bool {
	if len(cnt) == 0 || probe.probeExhausted {
		return false
	}
	if maybeHTTP2PrefaceStart(cnt) {
		return true
	}
	probe.probePackets++
	probe.probeBytes += len(cnt)
	if probe.probePackets >= http2ProbePacketBudget || probe.probeBytes >= http2ProbeByteBudget {
		probe.probeExhausted = true
	}
	return false
}

func (v *PValue) http2ForPacket(cnt []byte) *HTTP2Log {
	if v.http2Info == nil && v.http2Probe.shouldHandle(cnt) {
		v.http2Info = &HTTP2Log{http2ProtocolProbe: v.http2Probe}
	}
	return v.http2Info
}

func (h2log *HTTP2Log) invalidate() {
	h2log.h2dec.invalidate()
	h2log.flow = nil
	h2log.preface = http2PrefaceState{}
	for _, elem := range h2log.active {
		if elem != nil {
			h2log.finishStream(elem)
		}
	}
	h2log.active = nil
	h2log.pendingResets = 0
}

func (h2log *HTTP2Log) findStream(id uint32) *HTTP2LogElem {
	elem := h2log.active[id]
	if elem != nil && !elem.hFinished {
		return elem
	}
	return nil
}

// Observed request IDs retire through watermarks. Only an early terminal needs
// a nil marker in the existing index until its initiating HEADERS arrives.
func (h2log *HTTP2Log) GetElem(streamid uint32) *HTTP2LogElem {
	return h2log.getHeaderElem(streamid, true)
}

// Only initiating request HEADERS advance the retirement watermark. A response
// can complete first on another CPU, including before a lower-ID request event.
func (h2log *HTTP2Log) getHeaderElem(streamid uint32, request bool) *HTTP2LogElem {
	if cutoff := h2log.closedAfter[streamid&1]; cutoff != 0 && streamid >= cutoff {
		return nil
	}
	parity := streamid & 1
	previous := h2log.seen[parity]
	if request {
		h2log.seen[parity] = max(previous, streamid)
	}
	if elem, observed := h2log.active[streamid]; observed {
		if elem == nil && request {
			// The initiating HEADERS retires an early reset marker. Late
			// response headers must not erase it before that request arrives.
			delete(h2log.active, streamid)
			h2log.pendingResets--
		}
		return elem
	}
	if streamid <= previous {
		return nil
	}
	if h2log.streamLimit <= 0 {
		h2log.streamLimit = http2StreamLimit()
	}
	count := len(h2log.elems)
	if h2log.completionBudget != nil {
		count = len(h2log.active) - h2log.pendingResets
	}
	if count >= h2log.streamLimit {
		if h2log.completionBudget == nil {
			h2log.trimFinishedElems("before_flush_limit")
		}
		if len(h2log.active)-h2log.pendingResets >= h2log.streamLimit {
			exporter.IncBPFEventDrop("l4log", "http2_stream", "limit")
			return nil
		}
	}
	elem := &HTTP2LogElem{streamid: streamid, StreamID: streamid, messageDirty: true}
	if h2log.active == nil {
		h2log.active = make(map[uint32]*HTTP2LogElem)
	}
	h2log.active[streamid] = elem
	h2log.elems = append(h2log.elems, elem)
	return elem
}

// Nil entries are terminal identities, not log records. Retain them across
// gathers so an opposite-direction completion cannot reopen a canceled stream.
// Their bounded count does not consume the allowance for live transactions.
func (h2log *HTTP2Log) retireStream(id uint32) bool {
	if elem := h2log.active[id]; elem != nil {
		h2log.finishStream(elem)
	}
	if id <= h2log.seen[id&1] || h2log.closedAfter[id&1] != 0 && id >= h2log.closedAfter[id&1] {
		return true
	}
	if h2log.streamLimit <= 0 {
		h2log.streamLimit = http2StreamLimit()
	}
	if _, pending := h2log.active[id]; pending {
		return true
	}
	if h2log.pendingResets >= h2log.streamLimit {
		return false
	}
	if h2log.active == nil {
		h2log.active = make(map[uint32]*HTTP2LogElem)
	}
	h2log.active[id] = nil
	h2log.pendingResets++
	return true
}

func (h2log *HTTP2Log) finishStream(elem *HTTP2LogElem) {
	if elem.hFinished {
		return
	}
	elem.hFinished = true
	delete(h2log.active, elem.streamid)
	if !elem.retention.reserve(h2log.completionBudget, elem.retainedBytes()) {
		h2log.trimFinishedElems("completed_budget")
	}
}

func (h2log *HTTP2Log) endStream(elem *HTTP2LogElem, direction int8) {
	index := 0
	if direction == directionRX {
		index = 1
	}
	elem.ended[index] = true
	if elem.ended[0] && elem.ended[1] {
		h2log.finishStream(elem)
	}
}

func (h2log *HTTP2Log) closeDirection(direction int8) {
	if h2log.h2dec.failed {
		return
	}
	index := 0
	if direction == directionRX {
		index = 1
	}
	if len(h2log.h2dec.pending[index]) > 0 || h2log.h2dec.headerStart[index].StreamID != 0 {
		h2log.invalidate()
		exporter.IncBPFEventDrop("l4log", "http2_stream", "incomplete_close")
		return
	}
	for _, elem := range h2log.active {
		if elem != nil {
			h2log.endStream(elem, direction)
		}
	}
}

var ProtoAllowGRPC = true

const (
	http2ProbePacketBudget = 8
	http2ProbeByteBudget   = 4 * 1024

	http2StreamLimitEnv     = "DK_EBPF_L4LOG_HTTP2_STREAM_LIMIT"
	defaultHTTP2StreamLimit = 1024
	maxHTTP2StreamLimit     = 65536
)

func NewH2Log() *HTTP2Log {
	return &HTTP2Log{
		h2dec:       NewH2Dec(),
		flow:        newTCPFlowTracker(8, 64*1024),
		streamLimit: http2StreamLimit(),
	}
}

func http2StreamLimit() int {
	raw := strings.TrimSpace(os.Getenv(http2StreamLimitEnv))
	if raw == "" {
		return defaultHTTP2StreamLimit
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit <= 0 {
		log.Warnf("invalid %s=%q, use default %d", http2StreamLimitEnv, raw, defaultHTTP2StreamLimit)
		return defaultHTTP2StreamLimit
	}
	if limit > maxHTTP2StreamLimit {
		return maxHTTP2StreamLimit
	}
	return limit
}

func (h2log *HTTP2Log) trimFinishedElems(reason string) {
	if h2log == nil || len(h2log.elems) == 0 {
		return
	}
	oldLen := len(h2log.elems)
	keep := h2log.elems[:0]
	for _, elem := range h2log.elems {
		if elem != nil && !elem.hFinished {
			keep = append(keep, elem)
		} else if elem != nil {
			elem.retention.release()
			// The index may now hold an independent early-terminal marker.
			// Release only an entry still owned by this completed record.
			if h2log.active[elem.streamid] == elem {
				delete(h2log.active, elem.streamid)
			}
		}
	}
	if lost := oldLen - len(keep); lost > 0 {
		exporter.AddCacheEvictions("l4log", "http2_completed", reason, lost)
	}
	for i := len(keep); i < oldLen; i++ {
		h2log.elems[i] = nil
	}
	h2log.elems = keep
}

func (h2log *HTTP2Log) ShouldHandle(txrx int8, cnt []byte, flags TCPFlag) bool {
	if len(cnt) == 0 {
		// A terminal TCP event changes protocol ownership even without data.
		return (h2log.isHTTP2 || len(h2log.preface.buf) > 0) && flags&(TCPFIN|TCPRST) != 0
	}

	if h2log.isHTTP2 || len(h2log.elems) > 0 {
		return true
	}
	if len(h2log.preface.buf) > 0 {
		return txrx == h2log.preface.direction
	}

	return h2log.http2ProtocolProbe.shouldHandle(cnt)
}

func (h2log *HTTP2Log) Handle(txrx int8, cnt []byte,
	cntSize int64, ln *PktTCPHdr, k *PMeta, pktState int8, chunkid int64,
) {
	if h2log.h2dec == nil {
		h2log.h2dec = NewH2Dec()
	}

	if h2log.h2dec.failed {
		return
	}

	if h2log.flow == nil {
		h2log.flow = newTCPFlowTracker(8, 64*1024)
	}

	if ln.Flags.HasFlag(TCPRST) {
		h2log.invalidate()
		exporter.IncBPFEventDrop("l4log", "http2_stream", "tcp_reset")
		return
	}
	res := h2log.flow.Push(txrx, ln.Seq, ln.Flags, cnt, ln.TS, chunkid)
	if res.Closed {
		// Apply FIN only after its preceding application bytes were processed.
		defer h2log.closeDirection(txrx)
	}
	if res.Gap {
		// Missing bytes can change frame boundaries and HPACK indices without
		// producing a decoder error. Never export headers from that context.
		h2log.invalidate()
		exporter.IncBPFEventDrop("l4log", "http2_stream", "tcp_gap")
		return
	}
	for delivery := range res.deliveries {
		if !h2log.isHTTP2 {
			var complete bool
			delivery, complete = h2log.preface.FeedPacket(txrx, delivery)
			if !complete {
				continue
			}
			h2log.isHTTP2 = true
		}
		if len(delivery.Payload) == 0 {
			continue
		}

		frames, err := h2log.h2dec.DecodePacket(txrx == directionTX, delivery)
		if err != nil {
			h2log.invalidate()
			exporter.IncBPFEventDrop("l4log", "http2_stream", "decode_error")
			log.Debug(err)
			return
		}

		for _, fr := range frames.Fr {
			if goaway, ok := fr.(*H2GoAwayFrame); ok {
				parity := uint32(1)
				if txrx == h2log.preface.direction {
					parity = 0
				}
				cutoff := goaway.LastStreamID + 1
				if h2log.closedAfter[parity] == 0 || cutoff < h2log.closedAfter[parity] {
					h2log.closedAfter[parity] = cutoff
				}
				for id, elem := range h2log.active {
					if id&1 == parity && id > goaway.LastStreamID {
						if elem == nil {
							delete(h2log.active, id)
							h2log.pendingResets--
						} else {
							h2log.finishStream(elem)
						}
					}
				}
				continue
			}
			frHdr := fr.Header()
			frLen := frHdr.Length + 9

			position := fr.Position()

			streamID := frHdr.StreamID
			if streamID == 0 {
				continue
			}

			elem := h2log.findStream(streamID)
			switch frame := fr.(type) {
			case *H2HeaderFrame:
				for _, header := range frame.Headers {
					if header.Name == H2HdrMethod || header.Name == H2HdrStatus {
						elem = h2log.getHeaderElem(streamID, header.Name == H2HdrMethod)
						break
					}
				}
			case *H2RSTStreamFrame:
				if !h2log.retireStream(streamID) {
					h2log.invalidate()
					exporter.IncBPFEventDrop("l4log", "http2_stream", "terminal_limit")
					return
				}
			case *H2DataFrame:
				// Only an existing transaction can own DATA.
			default:
				continue
			}
			if elem == nil {
				continue
			}
			elem.markMessageDirty()
			if position.ChunkID != 0 && (elem.ChunkRange[0] == 0 || position.ChunkID < elem.ChunkRange[0]) {
				elem.ChunkRange[0] = position.ChunkID
			}
			elem.ChunkRange[1] = max(elem.ChunkRange[1], delivery.ChunkID)
			if txrx == directionTX {
				elem.txBytes += int64(frLen)
				if elem.txFirstByteTS == 0 {
					elem.txFirstByteTS = position.TS
				}
				elem.txLastByteTS = max(elem.txLastByteTS, max(delivery.TS, position.TS))
			} else {
				elem.rxBytes += int64(frLen)
				if elem.rxFirstByteTS == 0 {
					elem.rxFirstByteTS = position.TS
				}
				elem.rxLastByteTS = max(elem.rxLastByteTS, max(delivery.TS, position.TS))
			}

			if pktState == 1 || res.Retransmit {
				switch txrx {
				case directionRX:
					elem.rxRetransmits++
				case directionTX:
					elem.txRetransmits++
				}
			}

			switch fr := fr.(type) {
			case *H2RSTStreamFrame:
				h2log.finishStream(elem)
			case *H2HeaderFrame:
				if !h2log.applyHeaders(elem, fr, txrx) {
					continue
				}

			case *H2DataFrame:
			}

			if HTTP2StreamEnded(frHdr) {
				h2log.endStream(elem, txrx)
			}
		}
	}
}

func (h2log *HTTP2Log) applyHeaders(elem *HTTP2LogElem, frame *H2HeaderFrame, txrx int8) bool {
	position := frame.Position()
	var traceHeaders traceHeaderCarrier
	var headers map[string]string
	var headerKind int8
	for _, hdr := range frame.Headers {
		traceHeaders.addString(hdr.Name, hdr.Value)
		if enableNetlog {
			headers = recordL7LogHeaderString(headers, hdr.Name, hdr.Value)
		}

		switch hdr.Name {
		case H2HdrMethod:
			headerKind = 1
			elem.Method = hdr.Value
			elem.reqSeq = position.Seq
			elem.hState = 1

			switch txrx {
			case directionRX:
				elem.Direction = DIncoming
				if elem.rxFirstByteTS == 0 {
					elem.rxFirstByteTS = position.TS
				}
			case directionTX:
				elem.Direction = DOutging
				if elem.txFirstByteTS == 0 {
					elem.txFirstByteTS = position.TS
				}
			}

		case H2HdrPath:
			elem.Path = hdr.Value
		case H2HdrScheme:
		case H2HdrHost:
			elem.Host = normalizeHTTPHostString(hdr.Value)
		case H2HdrStatus:
			if elem.Direction == "" {
				elem.Direction = DOutging
				if txrx == directionTX {
					elem.Direction = DIncoming
				}
			}
			headerKind = 2
			v, _ := strconv.ParseInt(hdr.Value, 10, 32)
			elem.StatusCode = int(v)
			elem.respSeq = position.Seq
			elem.hState = 2
			switch txrx {
			case directionRX:
				if elem.rxFirstByteTS == 0 {
					elem.rxFirstByteTS = position.TS
				}
			case directionTX:
				if elem.txFirstByteTS == 0 {
					elem.txFirstByteTS = position.TS
				}
			}
		case "content-type":
			if strings.HasPrefix(hdr.Value, "application/grpc") {
				elem.isGRPC = true
			}
		case "grpc-status":
			headerKind = 2
			st, _ := strconv.ParseInt(hdr.Value, 10, 32)
			elem.grpcStatus = int(st)
			elem.GRPCStatus = hdr.Value
		case "grpc-message":
			headerKind = 2
			elem.grpcMessage = hdr.Value
			elem.GRPCMessage = hdr.Value
		default:
			// pass
		}
	}
	if traceID, parentID, provider := traceHeaders.traceIDsWithProvider(); traceID != "" {
		elem.TraceID = traceID
		elem.ParentID = parentID
		elem.TraceProvider = provider
	}
	if headerKind == 1 {
		if !elem.isGRPC {
			h2log.hasPlainHTTP = true
		}
		h2log.isGRPC = elem.isGRPC && !h2log.hasPlainHTTP
	}
	if elem.isGRPC && !ProtoAllowGRPC {
		h2log.finishStream(elem)
		return false
	}
	switch headerKind {
	case 1:
		elem.setReqHeaders(mergeL7LogHeaders(elem.ReqHeaders, headers))
	case 2:
		elem.setRespHeaders(mergeL7LogHeaders(elem.RespHeaders, headers))
	}

	return true
}

func (h *HTTP2LogElem) markMessageDirty() {
	h.messageDirty = true
}

func (h *HTTP2LogElem) setReqHeaders(headers map[string]string) {
	h.ReqHeaders = headers
	h.UserAgent = l7HeaderValue(headers, "user-agent")
	h.ReqContentType = l7HeaderValue(headers, "content-type")
	h.ReqContentLength = l7ContentLength(headers)
	h.updateHeaderSummary()
}

func (h *HTTP2LogElem) setRespHeaders(headers map[string]string) {
	h.RespHeaders = headers
	h.RespContentType = l7HeaderValue(headers, "content-type")
	h.RespContentLength = l7ContentLength(headers)
	if status := l7HeaderValue(headers, "grpc-status"); status != "" {
		h.GRPCStatus = status
	}
	if msg := l7HeaderValue(headers, "grpc-message"); msg != "" {
		h.GRPCMessage = msg
	}
	h.updateHeaderSummary()
}

func (h *HTTP2LogElem) updateHeaderSummary() {
	h.HeaderCount, h.HeaderBytes = l7LogHeadersSummary(h.ReqHeaders, h.RespHeaders)
}

func maybeHTTP2PrefaceStart(payload []byte) bool {
	if len(payload) == 0 {
		return false
	}
	if len(payload) >= len(_http2Magic) {
		return bytes.HasPrefix(payload, _http2Magic)
	}
	return bytes.Equal(payload, _http2Magic[:len(payload)])
}

type http2PrefaceState struct {
	buf       []byte
	direction int8
}

func (p *http2PrefaceState) FeedPacket(direction int8, delivery streamDelivery) (streamDelivery, bool) {
	// The client preface may be sent or received by the observed endpoint.
	// Opposite-direction SETTINGS must not corrupt a split preface.
	if p.direction != 0 && p.direction != direction {
		return streamDelivery{}, false
	}
	if p.direction == 0 {
		p.direction = direction
	}
	needed := len(_http2Magic) - len(p.buf)
	n := min(needed, len(delivery.Payload))
	if !bytes.Equal(delivery.Payload[:n], _http2Magic[len(p.buf):len(p.buf)+n]) {
		*p = http2PrefaceState{}
		return streamDelivery{}, false
	}
	if n < needed {
		p.buf = append(p.buf, delivery.Payload[:n]...)
		return streamDelivery{}, false
	}
	p.buf = nil
	delivery.Payload = delivery.Payload[n:]
	delivery.Seq += uint32(n)
	return delivery, true
}

type HTTP2Decoder struct {
	enableH2BodyData bool

	h2Framer   *http2.Framer
	hpackTxDec *hpack.Decoder
	hpackRxDec *hpack.Decoder

	Reader          bytes.Reader
	pending         [2][]byte
	pendingPosition [2]H2FramePosition
	headerPosition  [2]H2FramePosition
	headerBlock     [2][]byte
	headerStart     [2]http2.FrameHeader
	frameCapacity   int
	failed          bool
	// HPACK's in-band updates are authoritative for this passive observer;
	// syscall completion can expose cross-direction SETTINGS/ACK out of order.
	tableBudget [2]uint32
}

const (
	http2HeaderBytes  = 64 << 10
	http2PendingBytes = 1 << 20
)

func NewH2Dec() *HTTP2Decoder {
	h2dec := HTTP2Decoder{tableBudget: [2]uint32{4096, 4096}}

	h2dec.h2Framer = http2.NewFramer(nil, &h2dec.Reader)
	h2dec.h2Framer.AllowIllegalReads = true
	h2dec.h2Framer.SetMaxReadFrameSize(1 << 20)
	h2dec.hpackTxDec = hpack.NewDecoder(4096, nil)
	h2dec.hpackRxDec = hpack.NewDecoder(4096, nil)
	h2dec.hpackTxDec.SetMaxStringLength(16 << 10)
	h2dec.hpackRxDec.SetMaxStringLength(16 << 10)
	return &h2dec
}

// H2FramePosition is the first captured byte of a frame/header block. It
// retains no packet payload or pooled event, even across CONTINUATION frames.
type H2FramePosition struct {
	TS, ChunkID, Time int64
	Duration          uint64
	Thread            [2]uint64
	Seq, PID          uint32
}

func (p H2FramePosition) Position() H2FramePosition { return p }

type Frame interface {
	Position() H2FramePosition
	Header() http2.FrameHeader
}

type H2Frames struct {
	Fr []Frame
}

var (
	_ Frame = (*H2HeaderFrame)(nil)
	_ Frame = (*H2DataFrame)(nil)
	_ Frame = (*H2RSTStreamFrame)(nil)
	_ Frame = (*H2OtherFrame)(nil)
	_ Frame = (*H2GoAwayFrame)(nil)
)

type H2HeaderFrame struct {
	H2FramePosition
	http2.FrameHeader

	Headers []hpack.HeaderField
}

type H2GoAwayFrame struct {
	H2FramePosition
	http2.FrameHeader
	LastStreamID uint32
}

type H2OtherFrame struct {
	H2FramePosition
	http2.FrameHeader
}

func (f *H2HeaderFrame) HeadersEnded() bool {
	return f.FrameHeader.Flags.Has(
		http2.FlagHeadersEndHeaders)
}

func (f *H2HeaderFrame) StreamEnded() bool {
	return f.FrameHeader.Flags.Has(
		http2.FlagDataEndStream)
}

type H2DataFrame struct {
	H2FramePosition
	http2.FrameHeader

	buf []byte
}

func (f *H2DataFrame) StreamEnded() bool {
	return f.FrameHeader.Flags.Has(
		http2.FlagDataEndStream)
}

type H2RSTStreamFrame struct {
	H2FramePosition
	http2.FrameHeader
	ERRCode http2.ErrCode
}

const (
	H2HdrMethod = ":method"
	H2HdrPath   = ":path"
	H2HdrScheme = ":scheme"
	// https://www.rfc-editor.org/rfc/rfc3986.html#section-3.2
	// authority   = [ userinfo "@" ] host [ ":" port ].
	H2HdrHost   = ":authority"
	H2HdrStatus = ":status"
)

var _http2Magic = []byte("\x50\x52\x49\x20\x2a\x20\x48\x54\x54\x50\x2f\x32\x2e\x30\x0d\x0a" +
	"\x0d\x0a\x53\x4d\x0d\x0a\x0d\x0a")

const H2MagicStr = "\x50\x52\x49\x20\x2a\x20\x48\x54\x54\x50\x2f\x32\x2e\x30\x0d\x0a" +
	"\x0d\x0a\x53\x4d\x0d\x0a\x0d\x0a"

func HasHTTP2Magic(buf []byte) int {
	lenM := len(_http2Magic)
	if len(buf) < lenM {
		return 0
	}

	if bytes.HasPrefix(buf, _http2Magic) {
		return lenM
	}

	return 0
}

// BufferedBytes includes both transport directions and HPACK table budgets.
func (h2dec *HTTP2Decoder) BufferedBytes() int {
	if h2dec.failed {
		return 0
	}
	return int(h2dec.tableBudget[0]+h2dec.tableBudget[1]) + h2dec.frameCapacity + cap(h2dec.pending[0]) + cap(h2dec.pending[1]) + cap(h2dec.headerBlock[0]) + cap(h2dec.headerBlock[1])
}

// Invalidate releases a decoder whose protocol identity can no longer be trusted.
func (h2dec *HTTP2Decoder) Invalidate() { h2dec.invalidate() }

func (h2dec *HTTP2Decoder) invalidate() {
	// Drop references as well as logical lengths, including HPACK dynamic
	// tables and the framer's reusable read buffer.
	*h2dec = HTTP2Decoder{failed: true}
}

func (h2dec *HTTP2Decoder) Decode(tx bool, buf []byte) (*H2Frames, error) {
	return h2dec.DecodePacket(tx, streamDelivery{Payload: buf})
}

func (h2dec *HTTP2Decoder) DecodePacket(tx bool, delivery streamDelivery) (*H2Frames, error) {
	return h2dec.DecodeWithPosition(tx, delivery.Payload, H2FramePosition{Seq: delivery.Seq, TS: delivery.TS, ChunkID: delivery.ChunkID})
}

// DecodeWithPosition preserves the original event metadata when a frame spans
// multiple deliveries. Complete frames do not copy the caller's payload.
func (h2dec *HTTP2Decoder) DecodeWithPosition(tx bool, buf []byte, origin H2FramePosition) (result *H2Frames, err error) {
	if h2dec.failed {
		return nil, errors.New("HTTP/2 compression state lost")
	}
	defer func() {
		h2dec.Reader.Reset(nil)
		h2dec.hpackTxDec.SetEmitFunc(nil)
		h2dec.hpackRxDec.SetEmitFunc(nil)
		if err != nil {
			h2dec.invalidate()
		}
	}()
	i := 0
	if !tx {
		i = 1
	}
	if len(h2dec.pending[i])+len(buf) > http2PendingBytes {
		return nil, errors.New("HTTP/2 pending buffer limit")
	}
	cursor := origin
	if len(h2dec.pending[i]) > 0 {
		cursor = h2dec.pendingPosition[i]
	}
	// Complete frames are consumed before returning; only an incomplete tail
	// must outlive the caller's packet buffer.
	pending := buf
	if len(h2dec.pending[i]) > 0 {
		pending = append(h2dec.pending[i], buf...)
	}
	h2dec.pending[i] = nil
	if len(pending) > 0 && bytes.HasPrefix([]byte(http2.ClientPreface), pending) {
		h2dec.pending[i] = append([]byte(nil), pending...)
		h2dec.pendingPosition[i] = cursor
		return &H2Frames{}, nil
	}
	if bytes.HasPrefix(pending, []byte(http2.ClientPreface)) {
		pending = pending[len(http2.ClientPreface):]
		next := cursor.Seq + uint32(len(http2.ClientPreface))
		cursor = origin
		cursor.Seq = next
	}
	result = &H2Frames{}
	for len(pending) >= 9 {
		length := int(pending[0])<<16 | int(pending[1])<<8 | int(pending[2])
		if length > http2PendingBytes-9 {
			return nil, errors.New("HTTP/2 frame size limit")
		}
		// Reject an oversized header from its frame header, before retaining an
		// incomplete payload. Padding and priority bytes are not HPACK content.
		kind, flags := http2.FrameType(pending[3]), http2.Flags(pending[4])
		switch {
		case kind == http2.FrameHeaders || kind == http2.FramePushPromise:
			limit := http2HeaderBytes
			if flags.Has(http2.FlagHeadersPadded) {
				limit += 256 // one padding-length byte and at most 255 padding bytes
			}
			if kind == http2.FramePushPromise {
				limit += 4
			} else if flags.Has(http2.FlagHeadersPriority) {
				limit += 5
			}
			if length > limit {
				return nil, errors.New("HTTP/2 header block limit")
			}
		case kind == http2.FrameContinuation:
			if len(h2dec.headerBlock[i])+length > http2HeaderBytes {
				return nil, errors.New("HTTP/2 header block limit")
			}
		}
		if len(pending) < length+9 {
			break
		}
		h2dec.frameCapacity = max(h2dec.frameCapacity, length)
		h2dec.Reader.Reset(pending[:length+9])
		fr, readErr := h2dec.h2Framer.ReadFrame()
		if readErr != nil {
			return nil, readErr
		}
		pending = pending[length+9:]
		position := cursor
		next := cursor.Seq + uint32(length+9)
		cursor = origin
		cursor.Seq = next
		start := &h2dec.headerStart[i]
		if start.StreamID != 0 && (fr.Header().Type != http2.FrameContinuation || fr.Header().StreamID != start.StreamID) {
			return nil, errors.New("HTTP/2 missing CONTINUATION")
		}
		var block []byte
		blockComplete := false
		switch fr := fr.(type) {
		case *http2.HeadersFrame:
			*start = fr.FrameHeader
			h2dec.headerPosition[i] = position
			block = fr.HeaderBlockFragment()
			if len(block) > http2HeaderBytes {
				return nil, errors.New("HTTP/2 header block limit")
			}
			if !fr.HeadersEnded() {
				h2dec.headerBlock[i] = append([]byte(nil), block...)
				continue
			}
			blockComplete = true
		case *http2.PushPromiseFrame:
			// PUSH_PROMISE shares HPACK state with ordinary response headers.
			// Decode it even though pushed requests are not exported.
			*start = fr.FrameHeader
			h2dec.headerPosition[i] = position
			block = fr.HeaderBlockFragment()
			if len(block) > http2HeaderBytes {
				return nil, errors.New("HTTP/2 header block limit")
			}
			if !fr.HeadersEnded() {
				h2dec.headerBlock[i] = append([]byte(nil), block...)
				continue
			}
			blockComplete = true
		case *http2.ContinuationFrame:
			if start.StreamID == 0 {
				return nil, errors.New("HTTP/2 unexpected CONTINUATION")
			}
			if len(h2dec.headerBlock[i])+len(fr.HeaderBlockFragment()) > http2HeaderBytes {
				return nil, errors.New("HTTP/2 header block limit")
			}
			start.Length += fr.Length + 9
			h2dec.headerBlock[i] = append(h2dec.headerBlock[i], fr.HeaderBlockFragment()...)
			if !fr.HeadersEnded() {
				continue
			}
			block = h2dec.headerBlock[i]
			blockComplete = true
		case *http2.GoAwayFrame:
			result.Fr = append(result.Fr, &H2GoAwayFrame{FrameHeader: fr.Header(), H2FramePosition: position, LastStreamID: fr.LastStreamID})
		case *http2.DataFrame:
			if fr.StreamID&1 == 0 {
				continue
			}
			body := &H2DataFrame{FrameHeader: fr.FrameHeader, H2FramePosition: position}
			if h2dec.enableH2BodyData {
				body.buf = append([]byte(nil), fr.Data()...)
			}
			result.Fr = append(result.Fr, body)
		case *http2.RSTStreamFrame:
			if fr.StreamID&1 == 0 {
				continue
			}
			result.Fr = append(result.Fr, &H2RSTStreamFrame{FrameHeader: fr.FrameHeader, ERRCode: fr.ErrCode, H2FramePosition: position})
		default:
			result.Fr = append(result.Fr, &H2OtherFrame{FrameHeader: fr.Header(), H2FramePosition: position})
		}
		if blockComplete {
			if len(block) > http2HeaderBytes {
				return nil, errors.New("HTTP/2 header block limit")
			}
			hdec := h2dec.hpackTxDec
			if !tx {
				hdec = h2dec.hpackRxDec
			}
			tableSize, tableErr := hpackTableBudget(block)
			if tableErr != nil {
				return nil, tableErr
			}
			// Table eviction follows the actual encoded update, not an observed
			// ACK. Keep a conservative charge for its retained high-water size.
			h2dec.tableBudget[i] = max(h2dec.tableBudget[i], tableSize)
			hdec.SetAllowedMaxDynamicTableSize(h2dec.tableBudget[i])
			exportHeaders := start.Type != http2.FramePushPromise && start.StreamID&1 != 0
			size := 0
			var fields []hpack.HeaderField
			excess := false
			hdec.SetEmitEnabled(true)
			hdec.SetEmitFunc(func(h hpack.HeaderField) {
				size += len(h.Name) + len(h.Value) + 32
				if size > http2HeaderBytes {
					excess = true
					hdec.SetEmitEnabled(false)
					return
				}
				if exportHeaders {
					fields = append(fields, h)
				}
			})
			if _, err = hdec.Write(block); err != nil {
				return nil, err
			}
			if err = hdec.Close(); err != nil {
				return nil, err
			}
			if excess {
				return nil, errors.New("HTTP/2 decoded header limit")
			}
			start.Flags |= http2.FlagHeadersEndHeaders
			// Pushed transactions are not exported. Still decode every block
			// on server-initiated (even) streams to preserve the shared HPACK
			// dictionary, without allocating ordinary transaction state.
			if exportHeaders {
				result.Fr = append(result.Fr, &H2HeaderFrame{FrameHeader: *start, Headers: fields, H2FramePosition: h2dec.headerPosition[i]})
			}
			*start = http2.FrameHeader{}
			h2dec.headerBlock[i] = nil
		}
	}
	h2dec.pending[i] = append([]byte(nil), pending...)
	h2dec.pendingPosition[i] = cursor
	return result, nil
}

// RFC 7541 sections 4.2/6.3 place size updates before the header fields.
// Read only those bounded integers; hpack.Decoder still validates/decodes the
// complete block and owns all dictionary mutations. No SETTINGS history or
// packet/event reference needs to survive a call.
func hpackTableBudget(block []byte) (uint32, error) {
	var budget uint32
	for len(block) > 0 && block[0]&0xe0 == 0x20 {
		size := uint64(block[0] & 31)
		used := 1
		if size == 31 {
			for shift := uint(0); ; shift += 7 {
				if used == len(block) || shift > 56 {
					return 0, errors.New("HTTP/2 invalid HPACK table size")
				}
				value := block[used]
				used++
				size += uint64(value&127) << shift
				if size > http2HeaderBytes {
					return 0, errors.New("HTTP/2 HPACK table limit")
				}
				if value&128 == 0 {
					break
				}
			}
		}
		budget = max(budget, uint32(size))
		block = block[used:]
	}
	return budget, nil
}

// END_STREAM belongs only to HEADERS or DATA; flag bits on control frames
// have unrelated meanings.
func HTTP2StreamEnded(header http2.FrameHeader) bool {
	return (header.Type == http2.FrameHeaders || header.Type == http2.FrameData) && header.Flags.Has(http2.FlagDataEndStream)
}
