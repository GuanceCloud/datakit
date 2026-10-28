//go:build linux
// +build linux

package l4log

import (
	"bytes"
	"os"
	"strconv"
	"strings"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
)

// var _ L7ProtoEventAndMetric = (*HTTPLog)(nil)

// const maxTCPHDRCountLimit = 320

type HTTPLog struct {
	elems  []*HTTPLogElem
	isHTTP bool

	flow *tcpFlowTracker

	txState httpHTTPStreamState
	rxState httpHTTPStreamState

	probePackets   uint8
	probeBytes     int
	probeExhausted bool
	elemLimit      int

	completionBudget *l7CompletionBudget
	completed        int
	requests         []*HTTPLogElem
	disabled         bool
}

const (
	httpProbePacketBudget = 8
	httpProbeByteBudget   = 4 * 1024

	httpElemLimitEnv     = "DK_EBPF_L4LOG_HTTP_ELEM_LIMIT"
	defaultHTTPElemLimit = 1024
	maxHTTPElemLimit     = 65536
)

const (
	DIncoming = "incoming"
	DOutging  = "outgoing"
)

type HTTPLogElem struct {
	Direction string `json:"direction"`
	// tcp seq

	ChunkRange [2]int64 `json:"pkt_chunk_range"`

	reqSeq  uint32
	respSeq uint32

	// fist packet arrive time
	// ReqTS  int64 `json:"req_first_arrive_ts"`
	// RespTS int64 `json:"resp_first_arrive_ts"`

	txFirstByteTS int64
	rxFirstByteTS int64

	txNxtAckSeq uint32

	rxNxtAckSeq uint32
	// 如果是 tx 则通过 rx 的 ack 或 tx 含 payload 的包的时间计算
	txLastByteTS int64

	rxLastByteTS int64

	// tcp packets
	txPkts  int64
	rxPkts  int64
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

	// URL
	Path string `json:"path"`
	Host string `json:"host,omitempty"`
	// Param string `json:"param"`

	Method string `json:"method"`

	// response
	StatusCode int `json:"status_code"`

	retention  l7Retention
	hState     int8 // 1: req, 2: resp
	hFinished  bool
	reqDone    bool
	respDone   bool
	lastPacket [2]httpPacketIdentity

	messageCache string
	messageDirty bool
}

type httpParsedEvent struct {
	reqResp  int8
	seq      uint32
	ts       int64
	method   string
	path     string
	host     string
	traceID  string
	parentID string
	provider string
	headers  map[string]string
	status   int
}

type httpHeaderAssembler struct {
	pending    []byte
	body       httpBodyFraming
	pendingTS  int64
	maxPending int
	pendingSeq uint32
	active     bool
	failed     bool
	started    bool
	upgraded   bool
}

type httpHTTPStreamState struct {
	header  httpHeaderAssembler
	message *httpMessageState
}

func httpReqOrResp(cnt []byte) int8 { // 1: req, 2: resp
	line, ok := firstHTTPLine(cnt)
	if !ok {
		return 0
	}

	methodEnd := bytes.IndexByte(line, ' ')
	if methodEnd <= 0 {
		return 0
	}

	if isHTTPRequestMethod(line[:methodEnd]) {
		return 1
	}

	if bytes.HasPrefix(line, []byte("HTTP/")) {
		return 2
	}

	return 0
}

func (h *HTTPLog) DetectProto(cnt []byte) bool {
	return httpReqOrResp(cnt) > 0
}

func (h *HTTPLog) ShouldHandle(cnt []byte) bool {
	if h.isHTTP || h.hasPendingState() {
		return true
	}

	if len(cnt) == 0 {
		return false
	}

	if maybeHTTPStart(cnt) {
		return true
	}

	if h.probeExhausted {
		return false
	}

	h.probePackets++
	h.probeBytes += len(cnt)
	if h.probePackets >= httpProbePacketBudget || h.probeBytes >= httpProbeByteBudget {
		h.probeExhausted = true
	}

	return true
}

func (h *HTTPLog) ensureStreamState(txrx int8) *httpHTTPStreamState {
	var st *httpHTTPStreamState

	switch txrx {
	case directionTX:
		st = &h.txState
	case directionRX:
		st = &h.rxState
	default:
		return nil
	}

	if h.flow == nil {
		h.flow = newTCPFlowTracker(8, 64*1024)
	}
	if st.header.maxPending == 0 {
		st.header.maxPending = 16 * 1024
	}

	return st
}

func (h *HTTPLog) hasPendingState() bool {
	return h.txState.header.active || h.rxState.header.active
}

func (h *HTTPLog) newElem() *HTTPLogElem {
	if h.elemLimit <= 0 {
		h.elemLimit = httpElemLimit()
	}
	count := len(h.elems)
	if h.completionBudget != nil {
		count -= h.completed
	}
	if h.elemLimit > 0 && count >= h.elemLimit {
		if h.completionBudget == nil {
			h.trimFinishedElems("before_flush_limit")
		}
		if len(h.elems)-h.completed >= h.elemLimit {
			exporter.IncBPFEventDrop("l4log", "http_elem", "limit")
			return nil
		}
	}
	elem := &HTTPLogElem{messageDirty: true}
	h.elems = append(h.elems, elem)
	return elem
}

func httpElemLimit() int {
	raw := strings.TrimSpace(os.Getenv(httpElemLimitEnv))
	if raw == "" {
		return defaultHTTPElemLimit
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit <= 0 {
		log.Warnf("invalid %s=%q, use default %d", httpElemLimitEnv, raw, defaultHTTPElemLimit)
		return defaultHTTPElemLimit
	}
	if limit > maxHTTPElemLimit {
		return maxHTTPElemLimit
	}
	return limit
}

func (h *HTTPLog) trimFinishedElems(reason string) {
	if h == nil || len(h.elems) == 0 {
		return
	}
	oldLen := len(h.elems)
	keep := h.elems[:0]
	for _, elem := range h.elems {
		if elem != nil && !elem.hFinished {
			keep = append(keep, elem)
		} else if elem != nil {
			elem.retention.release()
		}
	}
	if lost := oldLen - len(keep); lost > 0 {
		exporter.AddCacheEvictions("l4log", "http_completed", reason, lost)
	}
	for i := len(keep); i < oldLen; i++ {
		h.elems[i] = nil
	}
	h.elems = keep
	h.completed = 0
}

func (h *HTTPLogElem) markMessageDirty() {
	h.messageDirty = true
}

func (h *HTTPLogElem) setReqHeaders(headers map[string]string) {
	h.ReqHeaders = headers
	h.UserAgent = l7HeaderValue(headers, "user-agent")
	h.ReqContentType = l7HeaderValue(headers, "content-type")
	h.ReqContentLength = l7ContentLength(headers)
	h.updateHeaderSummary()
}

func (h *HTTPLogElem) setRespHeaders(headers map[string]string) {
	h.RespHeaders = headers
	h.RespContentType = l7HeaderValue(headers, "content-type")
	h.RespContentLength = l7ContentLength(headers)
	h.updateHeaderSummary()
}

func (h *HTTPLogElem) updateHeaderSummary() {
	h.HeaderCount, h.HeaderBytes = l7LogHeadersSummary(h.ReqHeaders, h.RespHeaders)
}

func (a *httpHeaderAssembler) Feed(delivery streamDelivery) []httpParsedEvent {
	return a.feed(delivery, nil)
}

func (a *httpHeaderAssembler) feed(delivery streamDelivery, observer *httpMessageObserver) []httpParsedEvent {
	var events []httpParsedEvent
	payload := delivery.Payload
	for len(payload) > 0 && !a.failed && !a.upgraded {
		if a.body.mode != httpBodyHeader {
			n, ok := a.body.consume(payload, &a.pending)
			if !ok {
				a.fail("invalid_body")
				break
			}
			if observer != nil {
				observer.consume(delivery, len(delivery.Payload)-len(payload), n)
				if a.body.mode == httpBodyHeader {
					observer.done()
				}
			}
			payload = payload[n:]
			continue
		}
		if !a.active {
			if !maybeHTTPStart(payload) {
				if a.started {
					a.fail("invalid_header")
				}
				break
			}
			a.active = true
			a.pendingSeq = delivery.Seq + uint32(len(delivery.Payload)-len(payload))
			a.pendingTS = delivery.TS
		}
		block, n, complete, oversized := a.collectHeader(payload)
		if observer != nil {
			observer.consume(delivery, len(delivery.Payload)-len(payload), n)
		}
		payload = payload[n:]
		if oversized {
			a.fail("header_limit")
			break
		}
		if !complete {
			break
		}
		evt, ok := a.parseHeader(block)
		if !ok {
			a.fail("invalid_header")
			break
		}
		method := ""
		if observer != nil {
			method = observer.method(evt)
		}
		body, upgraded, ok := parseHTTPBodyFraming(block, evt.reqResp == 1, method)
		if !ok {
			a.fail("invalid_framing")
			break
		}
		if observer != nil && !observer.begin(evt) {
			a.fail("transaction_limit")
			break
		}
		a.reset()
		a.body, a.upgraded, a.started = body, upgraded, true
		if observer == nil || observer.collect != nil {
			events = append(events, evt)
		}
		if observer != nil && body.mode == httpBodyHeader {
			observer.done()
		}
	}
	return events
}

func (a *httpHeaderAssembler) parseHeader(block []byte) (httpParsedEvent, bool) {
	evt := httpParsedEvent{seq: a.pendingSeq, ts: a.pendingTS}
	switch httpReqOrResp(block) {
	case 1:
		var ok bool
		evt.method, evt.path, evt.host, evt.traceID, evt.parentID, evt.provider, evt.headers, ok =
			parseHTTPRequestMetaWithHeaders(block, enableNetlog)
		evt.reqResp = 1
		return evt, ok
	case 2:
		var ok bool
		evt.status, evt.headers, ok = parseHTTPResponseMeta(block, enableNetlog)
		evt.reqResp = 2
		return evt, ok
	default:
		return evt, false
	}
}

func (a *httpHeaderAssembler) fail(reason string) {
	a.reset()
	a.body = httpBodyFraming{}
	a.failed = true
	exporter.IncBPFEventDrop("l4log", "http_stream", reason)
}

// Only split headers are copied. The body and following messages remain in the
// caller's buffer; scanning a split boundary needs at most six bytes.
func (a *httpHeaderAssembler) collectHeader(payload []byte) (block []byte, consumed int, complete, oversized bool) {
	limit := a.maxPending
	if limit <= 0 {
		limit = 16 << 10
	}
	remaining := limit - len(a.pending)
	if remaining < 0 {
		return nil, 0, false, true
	}
	probe := payload[:min(len(payload), remaining+1)]
	if len(a.pending) > 0 {
		var boundary [6]byte
		previous, fresh := min(len(a.pending), 3), min(len(probe), 3)
		copy(boundary[:], a.pending[len(a.pending)-previous:])
		copy(boundary[previous:], probe[:fresh])
		if at := bytes.Index(boundary[:previous+fresh], []byte("\r\n\r\n")); at >= 0 {
			consumed = at + 4 - previous
		}
	}
	if consumed == 0 {
		if at := bytes.Index(probe, []byte("\r\n\r\n")); at >= 0 {
			consumed = at + 4
		}
	}
	if consumed > 0 {
		if consumed > remaining {
			return nil, 0, false, true
		}
		if len(a.pending) == 0 {
			return payload[:consumed], consumed, true, false
		}
		a.pending = append(a.pending, payload[:consumed]...)
		return a.pending, consumed, true, false
	}
	if len(payload) > remaining {
		return nil, 0, false, true
	}
	a.pending = append(a.pending, payload...)
	return nil, len(payload), false, false
}

func (a *httpHeaderAssembler) reset() {
	a.pending = nil
	a.pendingSeq = 0
	a.pendingTS = 0
	a.active = false
}

func maybeHTTPStart(cnt []byte) bool {
	if len(cnt) == 0 {
		return false
	}

	methods := [][]byte{
		[]byte("GET "), []byte("HEAD "), []byte("POST "), []byte("PUT "),
		[]byte("DELETE "), []byte("CONNECT "), []byte("OPTIONS "),
		[]byte("PATCH "), []byte("TRACE "), []byte("HTTP/"),
	}

	for _, m := range methods {
		switch {
		case len(cnt) >= len(m) && bytes.HasPrefix(cnt, m):
			return true
		case len(cnt) < len(m) && bytes.Equal(cnt, m[:len(cnt)]):
			return true
		}
	}

	return false
}

func firstHTTPLine(cnt []byte) ([]byte, bool) {
	if s := bytes.Index(cnt, []byte{'\r', '\n'}); s > 0 {
		return cnt[:s], true
	}

	return nil, false
}

func isHTTPRequestMethod(method []byte) bool {
	switch len(method) {
	case 3:
		return bytes.Equal(method, []byte("GET")) || bytes.Equal(method, []byte("PUT"))
	case 4:
		return bytes.Equal(method, []byte("HEAD")) || bytes.Equal(method, []byte("POST"))
	case 5:
		return bytes.Equal(method, []byte("PATCH")) || bytes.Equal(method, []byte("TRACE"))
	case 6:
		return bytes.Equal(method, []byte("DELETE"))
	case 7:
		return bytes.Equal(method, []byte("CONNECT")) || bytes.Equal(method, []byte("OPTIONS"))
	default:
		return false
	}
}

func nextHTTPLine(cnt []byte, start int) (line []byte, next int, ok bool) {
	if start >= len(cnt) {
		return nil, start, false
	}

	for i := start; i+1 < len(cnt); i++ {
		if cnt[i] == '\r' && cnt[i+1] == '\n' {
			return cnt[start:i], i + 2, true
		}
	}

	return cnt[start:], len(cnt), len(cnt) > start
}

func parseHTTPRequestMeta(cnt []byte) (method, path, host, traceID, parentID string, ok bool) {
	method, path, host, traceID, parentID, _, _, ok = parseHTTPRequestMetaWithHeaders(cnt, false)
	return method, path, host, traceID, parentID, ok
}

func parseHTTPRequestMetaWithHeaders(
	cnt []byte, captureHeaders bool,
) (
	method, path, host, traceID, parentID, provider string, headers map[string]string, ok bool,
) {
	line, next, ok := nextHTTPLine(cnt, 0)
	if !ok {
		return "", "", "", "", "", "", nil, false
	}

	firstSpace := bytes.IndexByte(line, ' ')
	if firstSpace <= 0 || !isHTTPRequestMethod(line[:firstSpace]) {
		return "", "", "", "", "", "", nil, false
	}

	rest := line[firstSpace+1:]
	secondSpace := bytes.IndexByte(rest, ' ')
	if secondSpace <= 0 {
		return "", "", "", "", "", "", nil, false
	}

	method = string(line[:firstSpace])
	target := rest[:secondSpace]
	path = string(target)
	if q := bytes.IndexByte(target, '?'); q >= 0 {
		path = string(target[:q])
	}
	host = extractAbsoluteFormHost(target)

	var traceHeaders traceHeaderCarrier
	for next < len(cnt) {
		header, n, ok := nextHTTPLine(cnt, next)
		completeLine := n >= 2 && n <= len(cnt) && cnt[n-2] == '\r' && cnt[n-1] == '\n'
		next = n
		if !ok || len(header) == 0 {
			break
		}

		colon := bytes.IndexByte(header, ':')
		if colon <= 0 {
			continue
		}

		name := header[:colon]
		value := bytes.TrimLeft(header[colon+1:], " \t")
		traceHeaders.addBytes(name, value)
		if captureHeaders {
			headers = recordL7LogHeaderBytes(headers, name, value)
		}

		switch {
		case host == "" && completeLine && bytes.EqualFold(name, []byte("host")):
			host = normalizeHTTPHostBytes(header[colon+1:])
		}
	}

	traceID, parentID, provider = traceHeaders.traceIDsWithProvider()
	return method, path, host, traceID, parentID, provider, headers, true
}

func parseHTTPResponseStatus(cnt []byte) (int, bool) {
	status, _, ok := parseHTTPResponseMeta(cnt, false)
	return status, ok
}

func parseHTTPResponseMeta(cnt []byte, captureHeaders bool) (int, map[string]string, bool) {
	line, ok := firstHTTPLine(cnt)
	if !ok || !bytes.HasPrefix(line, []byte("HTTP/")) {
		return 0, nil, false
	}

	firstSpace := bytes.IndexByte(line, ' ')
	if firstSpace <= 0 || firstSpace+4 > len(line) {
		return 0, nil, false
	}

	status := line[firstSpace+1:]
	if len(status) < 3 {
		return 0, nil, false
	}

	code := 0
	for i := 0; i < 3; i++ {
		ch := status[i]
		if ch < '0' || ch > '9' {
			return 0, nil, false
		}
		code = code*10 + int(ch-'0')
	}

	var headers map[string]string
	next := len(line) + len("\r\n")
	for next < len(cnt) {
		header, n, ok := nextHTTPLine(cnt, next)
		next = n
		if !ok || len(header) == 0 {
			break
		}

		colon := bytes.IndexByte(header, ':')
		if colon <= 0 {
			continue
		}

		if captureHeaders {
			headers = recordL7LogHeaderBytes(headers, header[:colon],
				bytes.TrimLeft(header[colon+1:], " \t"))
		}
	}

	return code, headers, true
}
