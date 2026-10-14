//go:build linux

package l7flow

import (
	"bytes"
	"container/list"
	"sort"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
)

const (
	payloadCacheLimit       = 32 << 20
	payloadStreamLimit      = 1 << 20
	payloadStreamCount      = 65536
	payloadSpanLimit        = 512
	payloadLifetime         = 5 * time.Second
	payloadIdentityLifetime = 3 * time.Minute
	payloadSpanCharge       = 96
	payloadStreamCharge     = 320
)

type payloadKey struct {
	Netns        uint32
	Src, Dst     [4]uint32
	Sport, Dport uint16
}

type payloadSpan struct {
	seq   uint32
	stamp uint64
	data  []byte
}

type payloadStream struct {
	key       payloadKey
	recent    *list.Element
	closed    time.Time
	confirmed bool
	end       uint32
	tcpTime   uint32
	tcpStamp  uint64
	timed     bool
	spans     []payloadSpan
	base      uint32
	synStamp  uint64
	baseKnown bool
	invalid   bool
	excluded  bool
	seen      time.Time
	size      int
}

// Packet bytes only repair a verified completed I/O range. They never create
// connections, assign a process/role, or credit unconsumed/retransmitted bytes.
type payloadCache struct {
	mu      sync.Mutex
	streams map[payloadKey]*payloadStream
	recent  list.List
	size    int
	bytes   int
	limit   int
}

func newPayloadCache() *payloadCache {
	return &payloadCache{streams: make(map[payloadKey]*payloadStream), limit: payloadCacheLimit}
}

func (c *payloadCache) record(key payloadKey, seq uint32, syn bool, stamp uint64, data []byte, tcpTime ...uint32) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.streams[key]
	if syn && (s == nil || !s.baseKnown || s.base != seq+1 || stamp > s.synStamp) {
		c.remove(key, "new_lifetime")
		s = nil
	}
	if s == nil {
		// Unknown handshakes cannot repair a socket. Do not let their data
		// consume the budget or block admission of newly observed SYNs.
		if !syn {
			return false
		}
		if len(c.streams) >= payloadStreamCount {
			old := c.recent.Front().Value.(*payloadStream)
			c.remove(old.key, "identity_capacity")
		}
		if !c.makeSpace(payloadStreamCharge, nil) {
			exporter.IncBPFEventDrop("l7flow", "payload_capture", "stream_limit")
			return false
		}
		s = &payloadStream{key: key}
		s.recent = c.recent.PushBack(s)
		c.streams[key] = s
		c.bytes += payloadStreamCharge
	}
	peerKey := key
	peerKey.Src, peerKey.Dst = peerKey.Dst, peerKey.Src
	peerKey.Sport, peerKey.Dport = peerKey.Dport, peerKey.Sport
	peer := c.streams[peerKey]
	if !syn && s.timed && stamp >= s.tcpStamp && stamp-s.tcpStamp < uint64(24*24*time.Hour) {
		// A SYN offer alone does not establish timestamp negotiation.
		if len(data) > 0 && len(tcpTime) == 0 && peer != nil && peer.timed ||
			len(tcpTime) > 0 && int32(tcpTime[0]-s.tcpTime) < 0 {
			exporter.IncBPFEventDrop("l7flow", "payload_capture", "old_tcp_timestamp")
			return false
		}
	}
	s.seen = time.Now()
	c.recent.MoveToBack(s.recent)
	c.expireSpans(s, stamp)
	if syn {
		s.base, s.baseKnown, s.synStamp, s.end = seq+1, true, stamp, seq+1
		s.timed = len(tcpTime) > 0
		seq++
	}
	if len(tcpTime) > 0 && syn {
		s.tcpTime, s.tcpStamp = tcpTime[0], stamp
	}
	if len(data) == 0 {
		return true
	}
	if !syn {
		s.confirmed = true
		if peer != nil {
			peer.confirmed, peer.seen = true, s.seen
			c.recent.MoveToBack(peer.recent)
		}
	}
	if end := seq + uint32(len(data)); int32(end-s.end) > 0 {
		s.end = end
	}
	if s.excluded {
		return true // Preserve FIN/RST retirement without retaining unsupported data.
	}
	if s.invalid {
		return false
	}
	for _, span := range s.spans {
		offset := int(int32(seq - span.seq))
		lo, hi := max(0, offset), min(len(span.data), offset+len(data))
		if lo < hi && !bytes.Equal(span.data[lo:hi], data[lo-offset:hi-offset]) {
			c.invalidate(s, "conflicting_retransmission")
			return false
		}
		if offset >= 0 && offset+len(data) <= len(span.data) {
			return true
		}
	}
	if len(data) > payloadStreamLimit {
		c.invalidate(s, "capacity")
		return false
	}
	if s.size+len(data) > payloadStreamLimit || len(s.spans) >= payloadSpanLimit {
		c.invalidate(s, "capacity")
	}
	if !c.makeSpace(len(data)+payloadSpanCharge, s) {
		c.invalidate(s, "capacity")
		return false
	}
	span := payloadSpan{seq: seq, stamp: stamp, data: append([]byte(nil), data...)}
	s.spans = append(s.spans, span)
	sort.Slice(s.spans, func(i, j int) bool { return int32(s.spans[i].seq-s.spans[j].seq) < 0 })
	s.size += len(data)
	c.size += len(data)
	c.bytes += len(data) + payloadSpanCharge
	return true
}

// Reclaim old payload first, then idle identities, so a full cache does not
// reject every new SYN until a global timeout. Never remove the current anchor.
func (c *payloadCache) makeSpace(charge int, current *payloadStream) bool {
	for c.bytes+charge > c.limit {
		oldest := c.recent.Front()
		if oldest == nil {
			return false
		}
		s := oldest.Value.(*payloadStream)
		if s.size > 0 {
			c.invalidate(s, "capacity")
		} else if s != current {
			c.remove(s.key, "identity_capacity")
		} else {
			return false
		}
	}
	return true
}

func (c *payloadCache) closeStream(key payloadKey, seq uint32, reset bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.streams[key]
	if s == nil || seq != s.end {
		return // A delayed old FIN/RST must not retire a new socket's cache.
	}
	s.closed = time.Now().Add(payloadLifetime)
	if reset {
		key.Src, key.Dst = key.Dst, key.Src
		key.Sport, key.Dport = key.Dport, key.Sport
		if peer := c.streams[key]; peer != nil {
			peer.closed = s.closed
		}
	}
}

func (c *payloadCache) invalidate(s *payloadStream, reason string) {
	c.size -= s.size
	c.bytes -= s.size + len(s.spans)*payloadSpanCharge
	// Capacity loses old spans, not the observed handshake. Future exact
	// ranges can recover; framing quarantine still owns any missing frame.
	s.spans, s.size, s.invalid = nil, 0, reason != "capacity"
	exporter.IncBPFEventDrop("l7flow", "payload_capture", reason)
}

func (c *payloadCache) remove(key payloadKey, reason string) {
	if s := c.streams[key]; s != nil {
		c.size -= s.size
		c.bytes -= s.size + len(s.spans)*payloadSpanCharge + payloadStreamCharge
		delete(c.streams, key)
		c.recent.Remove(s.recent)
		exporter.AddCacheEvictions("l7flow", "payload", reason, 1)
	}
}

func (c *payloadCache) expire(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var mono unix.Timespec
	stamp := uint64(0)
	if unix.ClockGettime(unix.CLOCK_MONOTONIC, &mono) == nil {
		stamp = uint64(mono.Nano())
	}
	for key, s := range c.streams {
		if stamp > 0 {
			c.expireSpans(s, stamp)
		}
		if !s.closed.IsZero() && now.After(s.closed) || !s.confirmed && now.Sub(s.seen) > payloadIdentityLifetime {
			c.remove(key, "expired")
		}
	}
	exporter.ObserveCacheEntries("l7flow", "payload", len(c.streams))
	exporter.ObserveL7PayloadCache(c.bytes)
}

func (c *payloadCache) resetNamespace(ns uint32, reason string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for key := range c.streams {
		if key.Netns == ns {
			c.remove(key, reason)
		}
	}
}

// Dual-stack socket addresses can be IPv4-mapped while the packet is IPv4.
// Canonicalization applies only to this private key, never exported addresses.
func payloadAddress(addr [4]uint32) [4]uint32 {
	if addr[0] == 0 && addr[1] == 0 && addr[2] == 0xffff0000 {
		addr[2] = 0
	}
	return addr
}

func payloadKeys(d *comm.NetwrkData) []payloadKey {
	conn := d.Conn
	keys := []payloadKey{{Netns: conn.Netns, Src: payloadAddress(conn.Saddr), Dst: payloadAddress(conn.Daddr),
		Sport: uint16(conn.Sport), Dport: uint16(conn.Dport)}}
	if conn.NATDport != 0 {
		nat := keys[0]
		nat.Dst, nat.Dport = payloadAddress(conn.NATDaddr), uint16(conn.NATDport)
		keys = append(keys, nat)
	}
	if comm.FnInOut(d.Fn) == comm.NICDIngress {
		for i := range keys {
			keys[i].Src, keys[i].Dst = keys[i].Dst, keys[i].Src
			keys[i].Sport, keys[i].Dport = keys[i].Dport, keys[i].Sport
		}
	}
	return keys
}

// Excluding a socket's wire payload requires both tuple and verified TCP
// bases. A delayed decoder decision must never disable a reused tuple.
func (c *payloadCache) exclude(d *comm.NetwrkData) {
	if c == nil || d == nil || !d.WireSeq && !d.WireClose {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	outgoing := *d
	outgoing.Fn = comm.FnSysWrite
	for _, key := range payloadKeys(&outgoing) {
		for dir := 1; dir >= 0; dir-- {
			if s := c.streams[key]; s != nil && s.baseKnown && s.base == d.WireBase[dir] && !s.excluded {
				c.size -= s.size
				c.bytes -= s.size + len(s.spans)*payloadSpanCharge
				s.spans, s.size, s.excluded = nil, 0, true
			}
			key.Src, key.Dst = key.Dst, key.Src
			key.Sport, key.Dport = key.Dport, key.Sport
		}
	}
}

func (c *payloadCache) recover(d *comm.NetwrkData) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, key := range payloadKeys(d) {
		s := c.streams[key]
		if s == nil || s.invalid || s.excluded {
			continue
		}
		if !s.baseKnown || s.base != d.WireBase[wireDirection(d)] {
			continue
		}
		payload := c.rangeBytes(s, d.TCPSeq, d.IOBytes())
		if len(payload) != d.IOBytes() {
			continue
		}
		if !bytes.HasPrefix(payload, d.Payload) {
			c.invalidate(s, "syscall_mismatch")
			continue
		}
		added := len(payload) - len(d.Payload)
		d.Payload, d.CaptureSize = payload, len(payload)
		exporter.AddL7PayloadRecovery("recovered", added)
		return true
	}
	return false
}

func (c *payloadCache) rangeBytes(s *payloadStream, seq uint32, size int) []byte {
	var data []byte
	for _, span := range s.spans {
		offset := int(int32(span.seq - seq))
		if offset > len(data) {
			return nil
		}
		if offset+len(span.data) <= len(data) {
			continue
		}
		start := len(data) - offset
		end := min(len(span.data), size-offset)
		if start < 0 || end <= start {
			continue
		}
		data = append(data, span.data[start:end]...)
		if len(data) == size {
			return data
		}
	}
	return nil
}

func (c *payloadCache) expireSpans(s *payloadStream, stamp uint64) {
	kept := s.spans[:0]
	for _, span := range s.spans {
		if stamp > span.stamp && stamp-span.stamp > uint64(payloadLifetime) {
			s.size -= len(span.data)
			c.size -= len(span.data)
			c.bytes -= len(span.data) + payloadSpanCharge
		} else {
			kept = append(kept, span)
		}
	}
	for i := len(kept); i < len(s.spans); i++ {
		s.spans[i] = payloadSpan{}
	}
	if len(kept) == 0 {
		kept = nil
	} else if cap(kept) > 2*len(kept) {
		kept = append([]payloadSpan(nil), kept...)
	}
	s.spans = kept
}
