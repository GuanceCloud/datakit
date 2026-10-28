//go:build linux

package dnsflow

import (
	"encoding/binary"
	"net"
	"testing"
	"time"

	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"
	"golang.org/x/net/bpf"
)

func dnsQuestion(t *testing.T, id uint16, name string) []byte {
	t.Helper()
	dns := &layers.DNS{ID: id, Questions: []layers.DNSQuestion{{Name: []byte(name), Type: layers.DNSTypeA, Class: layers.DNSClassIN}}}
	b := gopacket.NewSerializeBuffer()
	if err := gopacket.SerializeLayers(b, gopacket.SerializeOptions{FixLengths: true}, dns); err != nil {
		t.Fatal(err)
	}
	return append([]byte(nil), b.Bytes()...)
}
func dnsTCPPacket(t *testing.T, seq uint32, syn bool, payload []byte) []byte {
	t.Helper()
	eth := &layers.Ethernet{SrcMAC: net.HardwareAddr{1, 2, 3, 4, 5, 6}, DstMAC: net.HardwareAddr{6, 5, 4, 3, 2, 1}, EthernetType: layers.EthernetTypeIPv4}
	ip := &layers.IPv4{Version: 4, IHL: 5, TTL: 64, Protocol: layers.IPProtocolTCP, SrcIP: net.IPv4(10, 0, 0, 1), DstIP: net.IPv4(10, 0, 0, 2)}
	tcp := &layers.TCP{SrcPort: 40000, DstPort: 53, Seq: seq, SYN: syn, ACK: !syn, Window: 4096}
	if err := tcp.SetNetworkLayerForChecksum(ip); err != nil {
		t.Fatal(err)
	}
	b := gopacket.NewSerializeBuffer()
	if err := gopacket.SerializeLayers(b, gopacket.SerializeOptions{FixLengths: true, ComputeChecksums: true}, eth, ip, tcp, gopacket.Payload(payload)); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
func TestDNSTCPReassemblyWrapReorderPipeline(t *testing.T) {
	r := newDNSPacketReader()
	now := time.Now()
	seq := uint32(0xfffffff0)
	r.Decode(dnsTCPPacket(t, seq, true, nil), now)
	seq++
	var data []byte
	for _, name := range []string{"first.test", "second.test"} {
		message := dnsQuestion(t, 42, name)
		prefix := make([]byte, 2)
		binary.BigEndian.PutUint16(prefix, uint16(len(message)))
		data = append(data, prefix...)
		data = append(data, message...)
	}
	if got := r.Decode(dnsTCPPacket(t, seq+7, false, data[7:]), now); len(got) != 0 {
		t.Fatal("delivered across gap")
	}
	got := r.Decode(dnsTCPPacket(t, seq, false, data[:7]), now)
	if len(got) != 2 || got[0].QueryDomain != "first.test" || got[1].QueryDomain != "second.test" {
		t.Fatalf("reassembly: %+v", got)
	}
	if got := r.Decode(dnsTCPPacket(t, seq, false, data), now); len(got) != 0 {
		t.Fatal("retransmitted DNS duplicated")
	}
	if r.bytes != 0 {
		t.Fatalf("retained %d consumed bytes", r.bytes)
	}
}
func TestDNSFragmentsReorderConflictAndBound(t *testing.T) {
	r := newDNSPacketReader()
	k := dnsFragmentKey{id: 123, v4: true}
	now := time.Now()
	if r.fragment(k, layers.IPProtocolUDP, 8, false, []byte("tail"), now) != nil {
		t.Fatal("incomplete delivered")
	}
	got := r.fragment(k, layers.IPProtocolUDP, 0, true, []byte("abcdefgh"), now)
	if string(got) != "abcdefghtail" || r.bytes != 0 {
		t.Fatalf("fragment result=%q bytes=%d", got, r.bytes)
	}
	r.fragment(k, layers.IPProtocolUDP, 0, true, []byte("abcdefgh"), now)
	if r.fragment(k, layers.IPProtocolUDP, 0, true, []byte("XXXXXXXX"), now) != nil || len(r.fragments) != 0 {
		t.Fatal("conflicting overlap retained")
	}
	r.bytes = dnsStreamMemoryLimit
	if r.fragment(k, layers.IPProtocolUDP, 0, true, []byte("abcdefgh"), now) != nil || len(r.fragments) != 0 {
		t.Fatal("fragment memory unbounded")
	}
}
func TestDNSScopedTTLAndAmbiguity(t *testing.T) {
	r := NewDNSRecord()
	key := DNSQAKey{IsV4: true, NetNS: "42", ClientIP: conv2arr(net.IP{10, 0, 0, 1})}
	add := func(name string, ttl uint32) {
		r.addRecord(&DNSPacketInfo{Key: key, QueryDomain: name, Answers: []dnsAnswer{{recordType: layers.DNSTypeA, name: name, ip: "10.0.0.2", ttl: ttl}}})
	}
	add("a.test", 60)
	if got := r.LookupScoped("10.0.0.2", "10.0.0.1", "42"); got != "a.test" {
		t.Fatal(got)
	}
	if r.LookupAddr("10.0.0.2") != "" || r.LookupScoped("10.0.0.2", "10.0.0.1", "43") != "" {
		t.Fatal("scope leaked")
	}
	add("b.test", 60)
	if r.LookupScoped("10.0.0.2", "10.0.0.1", "42") != "" {
		t.Fatal("ambiguous DNS invented domain")
	}
	add("b.test", 0)
	if r.LookupScoped("10.0.0.2", "10.0.0.1", "42") != "a.test" {
		t.Fatal("TTL 0 cached")
	}
	v := r.record[dnsRecordKey("42", "10.0.0.1", "10.0.0.2")]
	life := v.domains["a.test"]
	life.expiresNS = time.Now().Add(-time.Second).UnixNano()
	v.domains["a.test"] = life
	r.Cleanup()
	if r.LookupScoped("10.0.0.2", "10.0.0.1", "42") != "" {
		t.Fatal("expired RR cached")
	}
}
func TestDNSFilterVLANAndIPv6Extensions(t *testing.T) {
	raw, err := dnsSocketFilter()
	if err != nil {
		t.Fatal(err)
	}
	instructions, all := bpf.Disassemble(raw)
	if !all {
		t.Fatal("filter disassembly")
	}
	vm, err := bpf.NewVM(instructions)
	if err != nil {
		t.Fatal(err)
	}
	for depth := 0; depth <= 2; depth++ {
		for _, port := range []uint16{53, 80} {
			p := make([]byte, 100)
			for tag := 0; tag < depth; tag++ {
				binary.BigEndian.PutUint16(p[12+4*tag:], 0x8100)
			}
			base := 14 + 4*depth
			binary.BigEndian.PutUint16(p[base-2:], 0x800)
			p[base] = 0x45
			p[base+9] = 17
			binary.BigEndian.PutUint16(p[base+22:], port)
			n, err := vm.Run(p)
			if err != nil || (n > 0) != (port == 53) {
				t.Fatalf("VLAN %d port %d n=%d err=%v", depth, port, n, err)
			}
		}
	}
	p := make([]byte, 100)
	binary.BigEndian.PutUint16(p[12:], 0x86dd)
	p[20] = 60
	n, err := vm.Run(p)
	if err != nil || n == 0 {
		t.Fatal("IPv6 extension dropped")
	}
}

func dnsIPv6FragmentVLAN(data []byte, offset int, more bool) []byte {
	// Two VLAN tags and a destination-options header precede fragmentation.
	p := make([]byte, 22+40+8+8+len(data))
	binary.BigEndian.PutUint16(p[12:], 0x8100)
	binary.BigEndian.PutUint16(p[16:], 0x8100)
	binary.BigEndian.PutUint16(p[20:], 0x86dd)
	ip := p[22:]
	ip[0] = 0x60
	binary.BigEndian.PutUint16(ip[4:], uint16(16+len(data)))
	ip[6] = 60
	ip[7] = 64
	copy(ip[8:], net.ParseIP("fd00::1").To16())
	copy(ip[24:], net.ParseIP("fd00::2").To16())
	ip[40] = 44
	frag := ip[48:]
	frag[0] = 17
	flags := uint16(offset/8) << 3
	if more {
		flags |= 1
	}
	binary.BigEndian.PutUint16(frag[2:], flags)
	binary.BigEndian.PutUint32(frag[4:], 73)
	copy(frag[8:], data)
	return p
}
func TestDNSIPv6ExtensionFragmentAndDoubleVLAN(t *testing.T) {
	message := dnsQuestion(t, 31, "fragment.test")
	udp := make([]byte, 8+len(message))
	binary.BigEndian.PutUint16(udp, 40000)
	binary.BigEndian.PutUint16(udp[2:], 53)
	binary.BigEndian.PutUint16(udp[4:], uint16(len(udp)))
	copy(udp[8:], message)
	r := newDNSPacketReader()
	now := time.Now()
	if got := r.Decode(dnsIPv6FragmentVLAN(udp[16:], 16, false), now); len(got) != 0 {
		t.Fatal("premature fragment decode")
	}
	got := r.Decode(dnsIPv6FragmentVLAN(udp[:16], 0, true), now)
	if len(got) != 1 || got[0].QueryDomain != "fragment.test" || got[0].Key.IsV4 || r.bytes != 0 {
		t.Fatalf("IPv6/VLAN reassembly: %+v memory=%d", got, r.bytes)
	}
}
func TestDNSLossInvalidatesPendingWithoutFakeTimeout(t *testing.T) {
	tracer := NewDNSFlowTracer()
	key := DNSQAKey{TransactionID: 3, Question: "a.test", QuestionType: "A"}
	tracer.updateDNSStats(&DNSPacketInfo{Key: key, TS: time.Now().Add(-time.Minute), QueryDomain: "a.test"}, nil)
	tracer.lossEpoch.Add(1)
	if len(tracer.checkTimeoutDNSQuery()) != 0 || tracer.statsMap.Len() != 0 {
		t.Fatal("capture loss became a network timeout")
	}
	if got := tracer.updateDNSStats(&DNSPacketInfo{Key: key, QR: true, TS: time.Now()}, nil); got != nil {
		t.Fatal("paired response across loss")
	}
}
func TestDNSQuestionlessErrorRequiresUniqueTransaction(t *testing.T) {
	tracer := NewDNSFlowTracer()
	now := time.Now()
	key := DNSQAKey{TransactionID: 42, Question: "a.test", QuestionType: "A"}
	tracer.updateDNSStats(&DNSPacketInfo{Key: key, TS: now, QueryDomain: "a.test", QueryType: "A"}, nil)
	raw := []byte{0, 42, 0x80, 1, 0, 0, 0, 0, 0, 0, 0, 0}
	response := decodeDNSMessage(DNSQAKey{}, raw, now.Add(time.Millisecond))
	if response == nil {
		t.Fatal("questionless FORMERR dropped")
	}
	if got := tracer.updateDNSStats(response, nil); got == nil || got.RCODE != 1 || got.QueryDomain != "a.test" {
		t.Fatalf("error response: %+v", got)
	}
	key.Question = "a.test"
	tracer.updateDNSStats(&DNSPacketInfo{Key: key, TS: now}, nil)
	key.Question = "b.test"
	tracer.updateDNSStats(&DNSPacketInfo{Key: key, TS: now}, nil)
	response = decodeDNSMessage(DNSQAKey{}, raw, now.Add(time.Millisecond))
	if tracer.updateDNSStats(response, nil) != nil {
		t.Fatal("ambiguous transaction id fabricated response")
	}
}

func TestReassemblyCapacityLossInvalidatesDNSPending(t *testing.T) {
	tracer := NewDNSFlowTracer()
	key := DNSQAKey{NetNS: "42", Question: "test.example", QuestionType: "A", TransactionID: 123,
		IsUDP: true, IsV4: true, ClientPort: 53000, ServerPort: 53, ClientIP: [4]uint32{0, 0, 0, 1}, ServerIP: [4]uint32{0, 0, 0, 2}}
	tracer.updateDNSStats(&DNSPacketInfo{Key: key, TS: time.Now().Add(-7 * time.Second), QueryDomain: key.Question, QueryType: key.QuestionType}, nil)
	reader := tracer.newPacketReader()
	for i := 0; i < 256; i++ {
		reader.fragment(dnsFragmentKey{src: key.ServerIP, dst: key.ClientIP, id: uint32(i), v4: true}, layers.IPProtocolUDP, 0, true, make([]byte, 8), time.Now())
	}
	if reader.bytes+65535 <= dnsStreamMemoryLimit {
		t.Fatal("reassembly pressure fixture did not fill budget")
	}
	reader.fragment(dnsFragmentKey{src: key.ServerIP, dst: key.ClientIP, id: 999, v4: true}, layers.IPProtocolUDP, 0, true, make([]byte, 8), time.Now())
	if tracer.lossEpoch.Load() == 0 {
		t.Fatal("known local loss not recorded")
	}
	if got := tracer.checkTimeoutDNSQuery(); len(got) > 0 {
		t.Fatalf("local rejection generated %d business timeouts", len(got))
	}
	if tracer.statsMap.Len() != 0 {
		t.Fatal("partial pending transactions survived the evidence gap")
	}
	if reader.bytes > dnsStreamMemoryLimit {
		t.Fatal("memory budget exceeded")
	}
}
