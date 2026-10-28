//go:build linux

package dnsflow

import (
	"encoding/binary"
	"time"

	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
)

const dnsStreamMemoryLimit = 16 << 20
const dnsStreamCountLimit = 4096
const dnsTCPGapLimit = 65536

type dnsTCPKey struct {
	src, dst     [4]uint32
	sport, dport uint16
	v4           bool
}
type dnsSegment struct {
	seq     uint32
	payload []byte
}
type dnsTCPStream struct {
	generation uint64
	next       uint32
	verified   bool
	closed     bool
	start      uint32
	synEnd     uint32 // observed SYN payload end; ACKs may confirm Fast Open data
	buf        []byte
	pending    []dnsSegment
	last       time.Time
	finSeq     uint32
	finSeen    bool
}

// SYN consumes one sequence number; Fast Open data can also be acknowledged.
// Unsigned differences validate the observed interval across 32-bit wrap.
func (s *dnsTCPStream) acknowledgesSYN(ack uint32) bool {
	return s != nil && s.verified && ack-s.start <= s.synEnd-s.start
}

// A passive observer must not let an old reset retire a reused tuple. Use the
// observed contiguous sequence position, or the SYN ACK interval for a refusal
// before the peer's first stream exists.
func validDNSReset(tcp *layers.TCP, stream, peer *dnsTCPStream) bool {
	if stream != nil {
		next := stream.next
		if stream.closed && stream.finSeen {
			next = stream.finSeq + 1
		}
		return tcp.Seq == next
	}
	return tcp.ACK && peer.acknowledgesSYN(tcp.Ack)
}

// A FIN may wait for reordered bytes, but cannot establish an arbitrary new
// sequence position or acknowledge bytes absent from the observed peer stream.
// Use the same gap allowance as payload reassembly; rejected controls leave
// the current generation intact, just like an unmatched reset.
func validDNSFIN(tcp *layers.TCP, stream, peer *dnsTCPStream) bool {
	if int32(tcp.Seq-stream.next) > dnsTCPGapLimit {
		return false
	}
	if tcp.ACK && peer != nil {
		next := peer.next
		for _, segment := range peer.pending {
			if end := segment.seq + uint32(len(segment.payload)); int32(end-next) > 0 {
				next = end
			}
		}
		if peer.finSeen && int32(peer.finSeq+1-next) > 0 {
			next = peer.finSeq + 1
		}
		if int32(tcp.Ack-next) > 0 {
			return false
		}
	}
	return true
}

type dnsFragmentKey struct {
	src, dst [4]uint32
	id       uint32
	v4       bool
}
type dnsRange struct{ start, end int }
type dnsFragments struct {
	data   []byte
	ranges []dnsRange
	total  int
	last   time.Time
	proto  layers.IPProtocol
}
type dnsPacketReader struct {
	generation  uint64
	netns       string
	tcp         map[dnsTCPKey]*dnsTCPStream
	fragments   map[dnsFragmentKey]*dnsFragments
	bytes       int
	lastCleanup time.Time
	lastReclaim time.Time
	onLoss      func()
	closed      []dnsClosedStream
}

type dnsClosedStream struct {
	key    dnsTCPKey
	stream *dnsTCPStream
}

func newDNSPacketReader() *dnsPacketReader {
	return &dnsPacketReader{netns: captureNetNS(), tcp: map[dnsTCPKey]*dnsTCPStream{}, fragments: map[dnsFragmentKey]*dnsFragments{}}
}
func (r *dnsPacketReader) drop(reason string) {
	exporter.IncBPFEventDrop("dnsflow", "reassembly", reason)
	// Capacity rejection is a known collector gap, not a missing DNS reply.
	if r.onLoss != nil && (reason == "fragment_limit" || reason == "tcp_gap_limit" || reason == "tcp_buffer_limit" || reason == "tcp_stream_limit" || reason == "tcp_invalid_fin" || reason == "tcp_reassembly_timeout") {
		r.onLoss()
	}
}
func (r *dnsPacketReader) cleanup(ts time.Time) {
	if ts.Sub(r.lastCleanup) < time.Second {
		return
	}
	r.lastCleanup = ts
	r.cleanupTCP(ts, false)
	for len(r.closed) > 0 && r.tcp[r.closed[0].key] != r.closed[0].stream {
		r.popClosed()
	}
	for k, f := range r.fragments {
		if ts.Sub(f.last) > 30*time.Second {
			r.bytes -= len(f.data)
			delete(r.fragments, k)
			r.drop("fragment_timeout")
		}
	}
}

// Payload expiry does not imply that a clean, reusable TCP connection ended.
// Keep its small sequence identity within the existing entry limit. A live
// direction also keeps its half-closed peer; only pressure reclaims idle pairs.
func (r *dnsPacketReader) cleanupTCP(ts time.Time, reclaim bool) {
	for k, s := range r.tcp {
		if ts.Sub(s.last) <= 30*time.Second {
			continue
		}
		reverse := dnsTCPKey{k.dst, k.src, k.dport, k.sport, k.v4}
		peer := r.tcp[reverse]
		if len(s.buf) > 0 || len(s.pending) > 0 {
			// The frame boundary is no longer known in this generation.
			// Invalidate both directions and pending queries before allowing
			// a complete-message late attachment.
			r.releaseTCP(k)
			r.releaseTCP(reverse)
			r.drop("tcp_reassembly_timeout")
		} else if (s.closed || reclaim) && (peer == nil || ts.Sub(peer.last) > 30*time.Second) {
			r.releaseTCP(k)
		}
	}
}

func (r *dnsPacketReader) admitTCP(ts time.Time) bool {
	if len(r.tcp) < dnsStreamCountLimit || r.evictClosed() {
		return true
	}
	// A full table of live connections must not cause a scan per rejected
	// packet. Reclaim idle identities at most once a second under pressure.
	if ts.Sub(r.lastReclaim) >= time.Second {
		r.lastReclaim = ts
		r.cleanupTCP(ts, true)
	}
	return len(r.tcp) < dnsStreamCountLimit
}

// FIN consumes sequence space after its payload. Admit its identity before
// changing the terminal position, and wait for all preceding bytes to arrive.
func (r *dnsPacketReader) observeFIN(k dnsTCPKey, tcp *layers.TCP, s *dnsTCPStream) bool {
	reverse := dnsTCPKey{k.dst, k.src, k.dport, k.sport, k.v4}
	if !validDNSFIN(tcp, s, r.tcp[reverse]) {
		r.drop("tcp_fin_unmatched")
		return false
	}
	end := tcp.Seq + uint32(len(tcp.Payload))
	if tcp.SYN {
		end++
	}
	if int32(end-s.next) >= 0 {
		if s.finSeen && s.finSeq != end {
			r.releaseTCP(k)
			r.drop("tcp_invalid_fin")
			return false
		}
		s.finSeen, s.finSeq = true, end
	}
	return true
}

func (r *dnsPacketReader) releaseTCP(k dnsTCPKey) {
	if s := r.tcp[k]; s != nil {
		r.bytes -= cap(s.buf)
		for _, p := range s.pending {
			r.bytes -= len(p.payload)
		}
		delete(r.tcp, k)
	}
}

// Closed identities retain no payload. Keep the TCP generation long enough
// to reject retransmissions; admission always reclaims these before live streams.
func (r *dnsPacketReader) closeTCP(k dnsTCPKey) {
	s := r.tcp[k]
	if s == nil || s.closed {
		return
	}
	r.bytes -= cap(s.buf)
	for _, segment := range s.pending {
		r.bytes -= len(segment.payload)
	}
	s.buf, s.pending, s.closed = nil, nil, true
	if len(r.closed) >= dnsStreamCountLimit {
		r.evictClosed()
	}
	r.closed = append(r.closed, dnsClosedStream{key: k, stream: s})
}

func (r *dnsPacketReader) popClosed() dnsClosedStream {
	entry := r.closed[0]
	r.closed[0] = dnsClosedStream{}
	r.closed = r.closed[1:]
	if len(r.closed) == 0 {
		r.closed = nil
	}
	return entry
}

func (r *dnsPacketReader) evictClosed() bool {
	for len(r.closed) > 0 {
		entry := r.popClosed()
		if r.tcp[entry.key] == entry.stream {
			delete(r.tcp, entry.key)
			return true
		}
	}
	return false
}

func (r *dnsPacketReader) fragment(k dnsFragmentKey, proto layers.IPProtocol, offset int, more bool, payload []byte, ts time.Time) []byte {
	end := offset + len(payload)
	if offset < 0 || end > 65535 || (more && len(payload)%8 != 0) {
		r.drop("invalid_fragment")
		return nil
	}
	f := r.fragments[k]
	if f == nil {
		if len(r.fragments) >= 1024 || r.bytes+65535 > dnsStreamMemoryLimit {
			r.drop("fragment_limit")
			return nil
		}
		f = &dnsFragments{data: make([]byte, 65535), total: -1, proto: proto}
		r.fragments[k] = f
		r.bytes += len(f.data)
	}
	f.last = ts
	invalid := f.proto != proto || (f.total >= 0 && end > f.total)
	if !more {
		for _, v := range f.ranges {
			if v.end > end {
				invalid = true
			}
		}
	}
	for _, v := range f.ranges {
		a, b := offset, end
		if a < v.start {
			a = v.start
		}
		if b > v.end {
			b = v.end
		}
		for i := a; i < b; i++ {
			if f.data[i] != payload[i-offset] {
				invalid = true
				break
			}
		}
	}
	if invalid {
		r.bytes -= len(f.data)
		delete(r.fragments, k)
		r.drop("fragment_conflict")
		return nil
	}
	copy(f.data[offset:end], payload)
	if !more {
		if f.total >= 0 && f.total != end {
			r.bytes -= len(f.data)
			delete(r.fragments, k)
			r.drop("fragment_conflict")
			return nil
		}
		f.total = end
	}
	at := len(f.ranges)
	for i, v := range f.ranges {
		if offset < v.start {
			at = i
			break
		}
	}
	f.ranges = append(f.ranges, dnsRange{})
	copy(f.ranges[at+1:], f.ranges[at:])
	f.ranges[at] = dnsRange{offset, end}
	merged := f.ranges[:0]
	for _, v := range f.ranges {
		if len(merged) > 0 && v.start <= merged[len(merged)-1].end {
			if v.end > merged[len(merged)-1].end {
				merged[len(merged)-1].end = v.end
			}
		} else {
			merged = append(merged, v)
		}
	}
	f.ranges = merged
	if len(f.ranges) > 64 {
		r.bytes -= len(f.data)
		delete(r.fragments, k)
		r.drop("fragment_limit")
		return nil
	}
	if f.total >= 0 && len(f.ranges) == 1 && f.ranges[0].start == 0 && f.ranges[0].end == f.total {
		out := f.data[:f.total]
		r.bytes -= len(f.data)
		delete(r.fragments, k)
		return out
	}
	return nil
}
func (r *dnsPacketReader) Decode(data []byte, ts time.Time) []*DNSPacketInfo {
	r.cleanup(ts)
	packet := gopacket.NewPacket(data, layers.LayerTypeEthernet, gopacket.DecodeOptions{Lazy: false, NoCopy: true})
	key := DNSQAKey{NetNS: r.netns}
	var payload []byte
	var proto layers.IPProtocol
	if layer := packet.Layer(layers.LayerTypeIPv4); layer != nil {
		ip := layer.(*layers.IPv4)
		key.IsV4 = true
		key.ClientIP = conv2arr(ip.SrcIP)
		key.ServerIP = conv2arr(ip.DstIP)
		proto = ip.Protocol
		payload = ip.Payload
		if ip.FragOffset != 0 || ip.Flags&layers.IPv4MoreFragments != 0 {
			payload = r.fragment(dnsFragmentKey{key.ClientIP, key.ServerIP, uint32(ip.Id), true}, proto, int(ip.FragOffset)*8, ip.Flags&layers.IPv4MoreFragments != 0, payload, ts)
			if payload == nil {
				return nil
			}
			packet = gopacket.NewPacket(payload, proto.LayerType(), gopacket.DecodeOptions{NoCopy: true})
		}
	} else if layer := packet.Layer(layers.LayerTypeIPv6); layer != nil {
		ip := layer.(*layers.IPv6)
		key.ClientIP = conv2arr(ip.SrcIP)
		key.ServerIP = conv2arr(ip.DstIP)
		if layer := packet.Layer(layers.LayerTypeIPv6Fragment); layer != nil {
			frag := layer.(*layers.IPv6Fragment)
			payload = r.fragment(dnsFragmentKey{key.ClientIP, key.ServerIP, frag.Identification, false}, frag.NextHeader, int(frag.FragmentOffset)*8, frag.MoreFragments, frag.Payload, ts)
			if payload == nil {
				return nil
			}
			packet = gopacket.NewPacket(payload, frag.NextHeader.LayerType(), gopacket.DecodeOptions{NoCopy: true})
		}
	} else {
		return nil
	}
	if layer := packet.Layer(layers.LayerTypeUDP); layer != nil {
		udp := layer.(*layers.UDP)
		if udp.SrcPort != 53 && udp.DstPort != 53 {
			return nil
		}
		key.IsUDP = true
		key.ClientPort = uint16(udp.SrcPort)
		key.ServerPort = uint16(udp.DstPort)
		if info := decodeDNSMessage(key, udp.Payload, ts); info != nil {
			return []*DNSPacketInfo{info}
		}
		return nil
	}
	layer := packet.Layer(layers.LayerTypeTCP)
	if layer == nil {
		return nil
	}
	tcp := layer.(*layers.TCP)
	if tcp.SrcPort != 53 && tcp.DstPort != 53 {
		return nil
	}
	key.ClientPort = uint16(tcp.SrcPort)
	key.ServerPort = uint16(tcp.DstPort)
	k := dnsTCPKey{key.ClientIP, key.ServerIP, key.ClientPort, key.ServerPort, key.IsV4}
	reverse := dnsTCPKey{k.dst, k.src, k.dport, k.sport, k.v4}
	if tcp.RST {
		if !validDNSReset(tcp, r.tcp[k], r.tcp[reverse]) {
			r.drop("tcp_reset_unmatched")
			return nil
		}
		r.closeTCP(reverse)
		r.closeTCP(k)
		return nil
	}
	if tcp.SYN {
		// A delayed SYN-ACK must not replace the currently observed handshake.
		if peer := r.tcp[reverse]; tcp.ACK && peer != nil && peer.verified && !peer.acknowledgesSYN(tcp.Ack) {
			r.drop("tcp_handshake_mismatch")
			return nil
		}
		// Repeated SYNs preserve this allocation, including Fast Open payload.
		// A new client handshake retires both old byte streams. The pending
		// query layer keeps its old generation until response/expiry.
		if old := r.tcp[k]; old == nil || old.closed || !old.verified || old.start != tcp.Seq+1 {
			r.releaseTCP(k)
			if !tcp.ACK {
				r.releaseTCP(reverse)
			}
		}
	}
	s := r.tcp[k]
	seq := tcp.Seq
	if tcp.SYN {
		seq++
	}
	if s == nil {
		// Late attachment is allowed only at a complete verified DNS message.
		if !tcp.SYN && (len(tcp.Payload) < 2 || int(binary.BigEndian.Uint16(tcp.Payload))+2 != len(tcp.Payload) || decodeDNSMessage(key, tcp.Payload[2:], ts) == nil) {
			return nil
		}
		generation := uint64(0)
		if peer := r.tcp[reverse]; peer != nil {
			// Admission can reclaim a closed peer. Capture its generation
			// first, and protect a clean live peer from idle reclamation.
			generation = peer.generation
			if len(peer.buf) == 0 && len(peer.pending) == 0 {
				peer.last = ts
			}
		}
		if !r.admitTCP(ts) {
			r.drop("tcp_stream_limit")
			return nil
		}
		if generation == 0 {
			r.generation++
			generation = r.generation
		}
		s = &dnsTCPStream{generation: generation, next: seq, start: seq, synEnd: seq + uint32(len(tcp.Payload)), verified: tcp.SYN}
		r.tcp[k] = s
	}
	if s.closed {
		return nil
	}
	if tcp.SYN && uint32(len(tcp.Payload)) > s.synEnd-s.start {
		s.synEnd = seq + uint32(len(tcp.Payload))
	}
	if tcp.FIN && !r.observeFIN(k, tcp, s) {
		return nil
	}
	s.last = ts
	end := seq + uint32(len(tcp.Payload))
	if len(tcp.Payload) == 0 {
		if s.finSeen && s.next == s.finSeq {
			r.closeTCP(k)
		}
		return nil
	}
	if int32(end-s.next) <= 0 {
		if s.finSeen && s.next == s.finSeq {
			r.closeTCP(k)
		}
		return nil
	}
	if int32(seq-s.next) > 0 {
		if !r.queueTCPSegment(s, seq, tcp.Payload) {
			r.releaseTCP(k)
			r.drop("tcp_gap_limit")
		}
		return nil
	}
	if !r.appendTCPSegment(s, seq, tcp.Payload) {
		r.releaseTCP(k)
		r.drop("tcp_buffer_limit")
		return nil
	}
	for {
		index := -1
		for i, v := range s.pending {
			if int32(v.seq-s.next) <= 0 && (index < 0 || int32(v.seq-s.pending[index].seq) < 0) {
				index = i
			}
		}
		if index < 0 {
			break
		}
		v := s.pending[index]
		copy(s.pending[index:], s.pending[index+1:])
		s.pending[len(s.pending)-1] = dnsSegment{}
		s.pending = s.pending[:len(s.pending)-1]
		r.bytes -= len(v.payload)
		if !r.appendTCPSegment(s, v.seq, v.payload) {
			r.releaseTCP(k)
			r.drop("tcp_buffer_limit")
			return nil
		}
	}
	key.TCPGeneration = s.generation
	var out []*DNSPacketInfo
	consumed := 0
	for len(s.buf)-consumed >= 2 {
		length := int(binary.BigEndian.Uint16(s.buf[consumed:]))
		if length < 12 {
			r.releaseTCP(k)
			r.drop("tcp_invalid_frame")
			return out
		}
		if len(s.buf)-consumed < length+2 {
			break
		}
		info := decodeDNSMessage(key, s.buf[consumed+2:consumed+length+2], ts)
		if info == nil {
			r.releaseTCP(k)
			r.drop("tcp_invalid_dns")
			return out
		}
		info.unverifiedTCP = !s.verified
		out = append(out, info)
		consumed += length + 2
	}
	if consumed == len(s.buf) {
		r.bytes -= cap(s.buf)
		s.buf = nil
	} else if consumed > 0 {
		// One compaction for the batch, rather than one copy per DNS frame.
		s.buf = s.buf[:copy(s.buf, s.buf[consumed:])]
	}
	if s.finSeen && int32(s.next-s.finSeq) >= 0 {
		r.closeTCP(k)
	}
	return out
}

// Admission charges new bytes and slots, not retransmissions already covered
// by pending data. A retransmission may also cover more bytes than its original
// segment, so equal starting sequence numbers alone do not establish duplication.
func (r *dnsPacketReader) queueTCPSegment(s *dnsTCPStream, seq uint32, data []byte) bool {
	if seq-s.next > dnsTCPGapLimit {
		return false
	}
	replace, previous := -1, 0
	for i, segment := range s.pending {
		offset := int32(seq - segment.seq)
		if offset >= 0 && int(offset)+len(data) <= len(segment.payload) {
			return true
		}
		offset = int32(segment.seq - seq)
		if offset >= 0 && int(offset)+len(segment.payload) <= len(data) && len(segment.payload) > previous {
			replace, previous = i, len(segment.payload)
		}
	}
	if replace < 0 && len(s.pending) >= 16 || r.bytes+len(data)-previous > dnsStreamMemoryLimit {
		return false
	}
	payload := make([]byte, len(data))
	copy(payload, data)
	if replace >= 0 {
		s.pending[replace] = dnsSegment{seq, payload}
	} else {
		s.pending = append(s.pending, dnsSegment{seq, payload})
	}
	r.bytes += len(data) - previous
	return true
}

func (r *dnsPacketReader) appendTCPSegment(s *dnsTCPStream, seq uint32, data []byte) bool {
	offset := int(s.next - seq)
	if offset >= len(data) {
		return true
	}
	data = data[offset:]
	needed := len(s.buf) + len(data)
	if needed > 131074 {
		return false
	}
	if needed > cap(s.buf) {
		capacity := min(131074, max(needed, 2*cap(s.buf)))
		if r.bytes+capacity-cap(s.buf) > dnsStreamMemoryLimit {
			capacity = needed
		}
		if r.bytes+capacity-cap(s.buf) > dnsStreamMemoryLimit {
			return false
		}
		next := make([]byte, len(s.buf), capacity)
		copy(next, s.buf)
		r.bytes += capacity - cap(s.buf)
		s.buf = next
	}
	s.buf = append(s.buf, data...)
	s.next += uint32(len(data))
	return true
}

func decodeDNSMessage(key DNSQAKey, data []byte, ts time.Time) *DNSPacketInfo {
	var dns layers.DNS
	if len(data) < 12 || dns.DecodeFromBytes(data, gopacket.NilDecodeFeedback) != nil || (!dns.QR && len(dns.Questions) == 0) {
		return nil
	}
	info := &DNSPacketInfo{Key: key, TS: ts, QR: dns.QR, RCODE: uint8(dns.ResponseCode), Answers: snapshotDNSAnswers(dns.Answers)}
	info.Key.TransactionID = dns.ID
	if len(dns.Questions) > 0 {
		info.QueryDomain = normalizeDNSDomain(string(dns.Questions[0].Name))
		info.QueryType = dns.Questions[0].Type.String()
		info.Key.QuestionClass = uint16(dns.Questions[0].Class)
	}
	info.Key.Question = info.QueryDomain
	info.Key.QuestionType = info.QueryType
	if info.QR {
		info.Key.ClientPort, info.Key.ServerPort = info.Key.ServerPort, info.Key.ClientPort
		info.Key.ClientIP, info.Key.ServerIP = info.Key.ServerIP, info.Key.ClientIP
	}
	return info
}
