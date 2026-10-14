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
	next    uint32
	ready   bool
	buf     []byte
	pending []dnsSegment
	last    time.Time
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
	netns       string
	tcp         map[dnsTCPKey]*dnsTCPStream
	fragments   map[dnsFragmentKey]*dnsFragments
	bytes       int
	lastCleanup time.Time
	onLoss      func()
}

func newDNSPacketReader() *dnsPacketReader {
	return &dnsPacketReader{netns: captureNetNS(), tcp: map[dnsTCPKey]*dnsTCPStream{}, fragments: map[dnsFragmentKey]*dnsFragments{}}
}
func (r *dnsPacketReader) drop(reason string) {
	exporter.IncBPFEventDrop("dnsflow", "reassembly", reason)
	// Capacity rejection is a known collector gap, not a missing DNS reply.
	if r.onLoss != nil && (reason == "fragment_limit" || reason == "tcp_gap_limit" || reason == "tcp_buffer_limit" || reason == "tcp_stream_limit") {
		r.onLoss()
	}
}
func (r *dnsPacketReader) cleanup(ts time.Time) {
	if ts.Sub(r.lastCleanup) < time.Second {
		return
	}
	r.lastCleanup = ts
	for k, s := range r.tcp {
		if ts.Sub(s.last) > 30*time.Second {
			r.releaseTCP(k)
		}
	}
	for k, f := range r.fragments {
		if ts.Sub(f.last) > 30*time.Second {
			r.bytes -= len(f.data)
			delete(r.fragments, k)
			r.drop("fragment_timeout")
		}
	}
}
func (r *dnsPacketReader) releaseTCP(k dnsTCPKey) {
	if s := r.tcp[k]; s != nil {
		r.bytes -= len(s.buf)
		for _, p := range s.pending {
			r.bytes -= len(p.payload)
		}
		delete(r.tcp, k)
	}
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
	if tcp.RST {
		r.releaseTCP(k)
		return nil
	}
	if tcp.SYN {
		r.releaseTCP(k)
	}
	s := r.tcp[k]
	seq := tcp.Seq
	if tcp.SYN {
		seq++
	}
	if s == nil {
		if len(r.tcp) >= dnsStreamCountLimit {
			r.drop("tcp_stream_limit")
			return nil
		}
		// Late attachment is allowed only at a complete verified DNS message.
		if !tcp.SYN && (len(tcp.Payload) < 2 || int(binary.BigEndian.Uint16(tcp.Payload))+2 != len(tcp.Payload) || decodeDNSMessage(key, tcp.Payload[2:], ts) == nil) {
			return nil
		}
		s = &dnsTCPStream{next: seq, ready: true}
		r.tcp[k] = s
	}
	s.last = ts
	if len(tcp.Payload) == 0 {
		if tcp.FIN {
			r.releaseTCP(k)
		}
		return nil
	}
	end := seq + uint32(len(tcp.Payload))
	if int32(end-s.next) <= 0 {
		return nil
	}
	if int32(seq-s.next) > 0 {
		if seq-s.next > 65536 || len(s.pending) >= 16 || r.bytes+len(tcp.Payload) > dnsStreamMemoryLimit {
			r.releaseTCP(k)
			r.drop("tcp_gap_limit")
			return nil
		}
		for _, v := range s.pending {
			if v.seq == seq {
				return nil
			}
		}
		s.pending = append(s.pending, dnsSegment{seq, append([]byte(nil), tcp.Payload...)})
		r.bytes += len(tcp.Payload)
		return nil
	}
	appendSegment := func(seq uint32, data []byte) bool {
		offset := int(s.next - seq)
		if offset >= len(data) {
			return true
		}
		data = data[offset:]
		if len(s.buf)+len(data) > 131074 || r.bytes+len(data) > dnsStreamMemoryLimit {
			return false
		}
		next := make([]byte, len(s.buf)+len(data))
		copy(next, s.buf)
		copy(next[len(s.buf):], data)
		s.buf = next
		s.next += uint32(len(data))
		r.bytes += len(data)
		return true
	}
	if !appendSegment(seq, tcp.Payload) {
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
		s.pending = append(s.pending[:index], s.pending[index+1:]...)
		r.bytes -= len(v.payload)
		if !appendSegment(v.seq, v.payload) {
			r.releaseTCP(k)
			r.drop("tcp_buffer_limit")
			return nil
		}
	}
	var out []*DNSPacketInfo
	for len(s.buf) >= 2 {
		length := int(binary.BigEndian.Uint16(s.buf))
		if length < 12 {
			r.releaseTCP(k)
			r.drop("tcp_invalid_frame")
			return out
		}
		if len(s.buf) < length+2 {
			break
		}
		info := decodeDNSMessage(key, s.buf[2:length+2], ts)
		if info == nil {
			r.releaseTCP(k)
			r.drop("tcp_invalid_dns")
			return out
		}
		out = append(out, info)
		r.bytes -= length + 2
		remaining := make([]byte, len(s.buf)-length-2)
		copy(remaining, s.buf[length+2:])
		s.buf = remaining
	}
	if len(s.buf) == 0 {
		s.buf = nil
	}
	if tcp.FIN {
		r.releaseTCP(k)
	}
	return out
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
