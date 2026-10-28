//go:build linux

package l4log

import (
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
)

type tcpLogSummary struct {
	synfin     [4]int64
	rtt        int64
	proto      L7Proto
	synRetrans int16
}

func snapshotTCPLog(t *TCPLog) tcpLogSummary {
	return tcpLogSummary{synfin: t.synfinTS, rtt: t.rtt.getRTT(), proto: t.l7proto, synRetrans: t.RetransmitsSYN}
}

// Completed elements and chunks leave the live connection, without copying
// their payloads. Only one connection is detached at a time, then encoded outside the lock.
type networkLogSnapshot struct {
	key    PMeta
	base   point.KVs
	http   []*HTTPLogElem
	http2  []*HTTP2LogElem
	chunks []*PktChunk
	tcp    tcpLogSummary
	now    int64
}

// Caller holds the connection lock. No live PValue, parser state or writable
// slice backing is retained by the encoder.
func (conns *TCPConns) detachNetworkLog(k *PMeta, v *PValue, rm bool, now int64, nics []string, resolved ...string) networkLogSnapshot {
	out := networkLogSnapshot{key: *k, now: now, tcp: snapshotTCPLog(&v.tcpInfo)}
	ensureBase := func() {
		if out.base == nil {
			out.base = buildCommKVs(k, v, conns, resolved...)
		}
	}
	if v.httpInfo != nil {
		http := v.httpInfo.elems
		pendingHTTP := http[:0]
		for _, elem := range http {
			if elem == nil {
				continue
			}
			if !rm && !elem.hFinished {
				pendingHTTP = append(pendingHTTP, elem)
				continue
			}
			if elem.hState == 0 {
				elem.retention.release()
				continue
			}
			observeHTTPMetric(k, v, elem, &conns.aggHTTP, conns.nsUID, nics)
			if enableNetlog && exporter.SelectDetail("bpf-netlog/netlog", point.Logging) {
				ensureBase()
				out.http = append(out.http, elem)
			} else {
				elem.retention.release()
			}
		}
		clear(http[len(pendingHTTP):])
		v.httpInfo.completed = 0
		if rm {
			v.httpInfo.elems = nil
		} else {
			if cap(pendingHTTP) > max(defaultHTTPElemLimit, 2*len(pendingHTTP)) {
				pendingHTTP = append([]*HTTPLogElem(nil), pendingHTTP...)
			}
			v.httpInfo.elems = pendingHTTP
		}
	}
	// HTTP/2 active elements stay in the existing backing. The completed list
	// contains independent pointers and the decoder no longer owns those streams.
	if v.http2Info != nil {
		h2 := v.http2Info.elems
		kept := h2[:0]
		for _, elem := range h2 {
			if elem == nil {
				continue
			}
			if !rm && !elem.hFinished {
				kept = append(kept, elem)
				continue
			}
			if elem.hState == 0 {
				elem.retention.release()
				continue
			}
			observeH2Metric(k, v, elem, &conns.aggHTTP, conns.nsUID, nics)
			if enableNetlog && exporter.SelectDetail("bpf-netlog/netlog", point.Logging) {
				ensureBase()
				out.http2 = append(out.http2, elem)
			} else {
				elem.retention.release()
			}
		}
		clear(h2[len(kept):])
		if rm {
			v.http2Info.elems = nil
		} else {
			if cap(kept) > max(defaultHTTP2StreamLimit, 2*len(kept)) {
				kept = append([]*HTTP2LogElem(nil), kept...)
			}
			v.http2Info.elems = kept
		}
	}
	chunks := v.tcpInfo.chunk
	count := 0
	for _, chunk := range chunks {
		if count == len(chunks)-1 && !rm {
			n := len(chunk.TCPSreries)
			if n == 0 {
				break
			}
			last := chunk.TCPSreries[n-1].TS
			if now-(last+chunk.TimePos) < chunkTimeoutDuration && (n < 2 || last-chunk.TCPSreries[0].TS < chunkTimeoutDuration) {
				break
			}
		}
		count++
		if enableNetlog && exporter.SelectDetail("bpf-netlog/netlog", point.Logging) {
			ensureBase()
			out.chunks = append(out.chunks, chunk)
		} else {
			chunk.releaseLogPayload()
		}
	}
	clear(chunks[:count])
	if count == len(chunks) {
		v.tcpInfo.chunk = nil
	} else {
		v.tcpInfo.chunk = chunks[count:]
	}
	return out
}

func (out *networkLogSnapshot) points(opt []point.Option, ns string) []*point.Point {
	var pts []*point.Point
	out.emit(opt, ns, func(pt *point.Point) { pts = append(pts, pt) })
	return pts
}

func (out *networkLogSnapshot) emit(opt []point.Option, ns string, emit func(*point.Point)) {
	add := func(name string, kvs point.KVs, ts int64, ok bool, err error) {
		if err != nil {
			log.Errorf("build network log failed: %v", err)
			return
		}
		if ok {
			emit(point.NewPoint(name, kvs, append(opt, point.WithTime(time.Unix(0, ts)))...))
		}
	}
	for i, elem := range out.http {
		kvs, ts, ok, err := buildHTTPLog(&out.key, nil, elem, out.base, nil, ns, nil)
		add("bpf_net_l7_log", kvs, ts, ok, err)
		elem.messageCache = ""
		elem.retention.release()
		out.http[i] = nil
	}
	for i, elem := range out.http2 {
		kvs, ts, ok, err := buildH2Log(&out.key, nil, elem, out.base, nil, ns, nil)
		add("bpf_net_l7_log", kvs, ts, ok, err)
		elem.messageCache = ""
		elem.retention.release()
		out.http2[i] = nil
	}
	for _, chunk := range out.chunks {
		kvs, ts, ok, err := buildTCPLog(chunk, out.now, out.base, out.tcp)
		add("bpf_net_l4_log", kvs, ts, ok, err)
		chunk.releaseLogPayload()
	}
}
