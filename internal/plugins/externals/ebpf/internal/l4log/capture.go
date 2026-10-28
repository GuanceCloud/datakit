//go:build linux
// +build linux

// Package l4log capture packets
package l4log

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netrole"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/GuanceCloud/platypus/pkg/ast"
	"github.com/google/gopacket"
	"github.com/google/gopacket/afpacket"
	"github.com/google/gopacket/layers"
	"golang.org/x/sys/unix"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/ntp"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/pkg/cli"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/pkg/spanid"
)

func isPacketReadTimeout(err error) bool {
	return errors.Is(err, afpacket.ErrTimeout)
}

func ancillaryDirection(data []interface{}) (int8, string) {
	for _, v := range data {
		if v, ok := v.(afpacket.AncillaryPktType); ok {
			if v.Type == unix.PACKET_OUTGOING {
				return directionTX, "tx"
			}

			return directionRX, "rx"
		}
	}

	return 0, ""
}

type packetStringCache struct {
	mac  map[[6]byte]string
	ipv4 map[[4]byte]string
	ipv6 map[[16]byte]string
}

const (
	packetStringCacheMaxMAC  = 256
	packetStringCacheMaxIPv4 = 4096
	packetStringCacheMaxIPv6 = 2048
)

func newPacketStringCache() *packetStringCache {
	return &packetStringCache{
		mac:  make(map[[6]byte]string, 32),
		ipv4: make(map[[4]byte]string, 256),
		ipv6: make(map[[16]byte]string, 64),
	}
}

func (c *packetStringCache) macString(addr net.HardwareAddr) string {
	if len(addr) != 6 {
		return addr.String()
	}

	var key [6]byte
	copy(key[:], addr)
	if v, ok := c.mac[key]; ok {
		return v
	}

	if len(c.mac) >= packetStringCacheMaxMAC {
		c.mac = make(map[[6]byte]string, 32)
	}

	v := addr.String()
	c.mac[key] = v
	return v
}

func (c *packetStringCache) ipString(ip net.IP) string {
	if v4 := ip.To4(); len(v4) == 4 {
		var key [4]byte
		copy(key[:], v4)
		if v, ok := c.ipv4[key]; ok {
			return v
		}

		if len(c.ipv4) >= packetStringCacheMaxIPv4 {
			c.ipv4 = make(map[[4]byte]string, 256)
		}

		v := v4.String()
		c.ipv4[key] = v
		return v
	}

	if len(ip) == net.IPv6len {
		var key [16]byte
		copy(key[:], ip)
		if v, ok := c.ipv6[key]; ok {
			return v
		}

		if len(c.ipv6) >= packetStringCacheMaxIPv6 {
			c.ipv6 = make(map[[16]byte]string, 64)
		}

		v := ip.String()
		c.ipv6[key] = v
		return v
	}

	return ip.String()
}

type fastPacketInfo struct {
	key        PMeta
	tcpHdr     PktTCPHdr
	payload    []byte
	scale      int
	ipv6       bool
	payloadLen int64
}

const (
	etherTypeIPv4 = 0x0800
	etherTypeIPv6 = 0x86DD
	etherTypeVLAN = 0x8100
	etherTypeQinQ = 0x88a8

	minEthernetHeader = 14
	minIPv4Header     = 20
	minIPv6Header     = 40
	minTCPHeader      = 20
)

func parseFastTCPPacket(buf []byte, ts int64, cache *packetStringCache) (fastPacketInfo, bool) {
	var info fastPacketInfo

	if len(buf) < minEthernetHeader+minIPv4Header+minTCPHeader || cache == nil {
		return info, false
	}

	etherType := binary.BigEndian.Uint16(buf[12:14])
	switch etherType {
	case etherTypeVLAN, etherTypeQinQ:
		return info, false
	}

	info.tcpHdr = PktTCPHdr{
		SrcMAC: cache.macString(net.HardwareAddr(buf[6:12])),
		DstMAC: cache.macString(net.HardwareAddr(buf[0:6])),
		TS:     ts,
	}

	switch etherType {
	case etherTypeIPv4:
		if !parseFastIPv4Packet(buf, cache, &info) {
			return fastPacketInfo{}, false
		}
	case etherTypeIPv6:
		if !parseFastIPv6Packet(buf, cache, &info) {
			return fastPacketInfo{}, false
		}
	default:
		return info, false
	}

	return info, true
}

func parseFastIPv4Packet(buf []byte, cache *packetStringCache, info *fastPacketInfo) bool {
	if len(buf) < minEthernetHeader+minIPv4Header+minTCPHeader {
		return false
	}

	ipStart := minEthernetHeader
	if version := buf[ipStart] >> 4; version != 4 {
		return false
	}

	ihl := int(buf[ipStart]&0x0f) * 4
	if ihl < minIPv4Header || len(buf) < ipStart+ihl+minTCPHeader {
		return false
	}

	totalLen := int(binary.BigEndian.Uint16(buf[ipStart+2 : ipStart+4]))
	if totalLen < ihl+minTCPHeader || len(buf) < ipStart+totalLen {
		return false
	}

	frag := binary.BigEndian.Uint16(buf[ipStart+6 : ipStart+8])
	if frag&0x3fff != 0 {
		return false
	}

	if buf[ipStart+9] != byte(layers.IPProtocolTCP) {
		return false
	}

	tcpStart := ipStart + ihl
	return parseFastTCPHeader(buf[tcpStart:ipStart+totalLen], cache.ipString(net.IP(buf[ipStart+12:ipStart+16])),
		cache.ipString(net.IP(buf[ipStart+16:ipStart+20])), false, info)
}

func parseFastIPv6Packet(buf []byte, cache *packetStringCache, info *fastPacketInfo) bool {
	if len(buf) < minEthernetHeader+minIPv6Header+minTCPHeader {
		return false
	}

	ipStart := minEthernetHeader
	if version := buf[ipStart] >> 4; version != 6 {
		return false
	}

	payloadLen := int(binary.BigEndian.Uint16(buf[ipStart+4 : ipStart+6]))
	if payloadLen < minTCPHeader || len(buf) < ipStart+minIPv6Header+payloadLen {
		return false
	}

	if buf[ipStart+6] != byte(layers.IPProtocolTCP) {
		return false
	}

	tcpStart := ipStart + minIPv6Header
	return parseFastTCPHeader(buf[tcpStart:ipStart+minIPv6Header+payloadLen],
		cache.ipString(net.IP(buf[ipStart+8:ipStart+24])),
		cache.ipString(net.IP(buf[ipStart+24:ipStart+40])), true, info)
}

func parseFastTCPHeader(seg []byte, srcIP, dstIP string, ipv6 bool, info *fastPacketInfo) bool {
	if len(seg) < minTCPHeader {
		return false
	}

	dataOffset := int(seg[12]>>4) * 4
	if dataOffset < minTCPHeader || len(seg) < dataOffset {
		return false
	}

	info.key.SrcIP = srcIP
	info.key.DstIP = dstIP
	info.key.SrcPort = binary.BigEndian.Uint16(seg[0:2])
	info.key.DstPort = binary.BigEndian.Uint16(seg[2:4])
	info.ipv6 = ipv6

	info.tcpHdr.Seq = binary.BigEndian.Uint32(seg[4:8])
	info.tcpHdr.AckSeq = binary.BigEndian.Uint32(seg[8:12])
	info.tcpHdr.Flags = TCPFlag(seg[13])
	info.tcpHdr.Win = uint32(binary.BigEndian.Uint16(seg[14:16]))

	info.payload = seg[dataOffset:]
	info.payloadLen = int64(len(info.payload))
	info.tcpHdr.TCPPayloadSize = len(info.payload)

	if info.tcpHdr.Flags.HasFlag(TCPSYN) {
		info.scale = parseTCPWindowScale(seg[minTCPHeader:dataOffset])
	}

	return true
}

func parseTCPWindowScale(opts []byte) int {
	for idx := 0; idx < len(opts); {
		kind := opts[idx]
		switch kind {
		case 0:
			return 0
		case 1:
			idx++
			continue
		}

		if idx+1 >= len(opts) {
			return 0
		}

		ln := int(opts[idx+1])
		if ln < 2 || idx+ln > len(opts) {
			return 0
		}

		if kind == uint8(layers.TCPOptionKindWindowScale) && ln >= 3 {
			return int(opts[idx+2])
		}

		idx += ln
	}

	return 0
}

type NetProtoTyp string

const (
	NetProtoTCP  NetProtoTyp = "tcp"
	NetProtoHTTP NetProtoTyp = "http"
)

var k8sNetInfo *cli.K8sInfo

func SetK8sNetInfo(n *cli.K8sInfo) {
	k8sNetInfo = n
}

type PMeta struct {
	reuseidx uint64

	SrcIP string
	DstIP string

	SrcPort uint16
	DstPort uint16

	VNIID uint32 // vni id
	VXLAN bool   // vxlan
}

type PktTCPHdr struct {
	TXRX string `json:"txrx"`

	// tcp flags
	Flags TCPFlag `json:"tcp_flags"`

	Seq    uint32 `json:"seq"`     // seq
	AckSeq uint32 `json:"ack_seq"` // ack

	TCPPayloadSize int `json:"tcp_payload_size"`

	SrcMAC string `json:"src_mac"`
	DstMAC string `json:"dst_mac"`
	Win    uint32 `json:"win"`

	TS int64 `json:"ts"` // nano second
}

func (f PktTCPHdr) MarshalJSON() ([]byte, error) {
	buf := make([]byte, 0, 96)
	buf = appendPktTCPHdrJSON(buf, f)
	return buf, nil
}

func appendPktTCPHdrJSON(buf []byte, f PktTCPHdr) []byte {
	buf = append(buf, '[')
	buf = strconv.AppendQuote(buf, f.TXRX)
	buf = append(buf, ',')
	buf = strconv.AppendQuote(buf, f.SrcMAC)
	buf = append(buf, ',')
	buf = strconv.AppendQuote(buf, f.DstMAC)
	buf = append(buf, ',')
	buf = strconv.AppendQuote(buf, f.Flags.String())
	buf = append(buf, ',')
	buf = strconv.AppendUint(buf, uint64(f.Seq), 10)
	buf = append(buf, ',')
	buf = strconv.AppendUint(buf, uint64(f.AckSeq), 10)
	buf = append(buf, ',')
	buf = strconv.AppendInt(buf, int64(f.TCPPayloadSize), 10)
	buf = append(buf, ',')
	buf = strconv.AppendUint(buf, uint64(f.Win), 10)
	buf = append(buf, ',')
	buf = strconv.AppendInt(buf, f.TS, 10)
	buf = append(buf, ']')
	return buf
}

type PValue struct {
	connTraceID *spanid.ID128
	reuseByNxt  bool // 被重用或者 rst 时可以考虑不再等待 2MSL
	sMACEQ      bool
	v6          bool

	tcpInfo TCPLog

	httpInfo   *HTTPLog
	http2Info  *HTTP2Log
	http2Probe http2ProtocolProbe

	tlsSNI     *tlsClientHelloState
	tlsSNIDone bool

	firstSeenTS int64
	lastGetTS   int64

	baseKVsCache     point.KVs
	baseTagsCacheTS  int64
	baseTagsCacheDir string
}

type blacklistCacheEntry struct {
	drop   bool
	lastTS int64
}

type blacklistCacheKey struct {
	meta   PMeta
	srcPod string
	dstPod string
}

const (
	blacklistCacheTTL             = defaultTCPKeepAlive
	blacklistCacheCleanupInterval = 30 * time.Second
	blacklistCacheCleanupMinSize  = 512
	blacklistCacheLimitEnv        = "DK_EBPF_L4LOG_BLACKLIST_CACHE_LIMIT"
	defaultBlacklistCacheLimit    = 65_536
	maxBlacklistCacheLimit        = 1_000_000

	l4logConnCacheLimitEnv     = "DK_EBPF_L4LOG_CONN_CACHE_LIMIT"
	defaultL4logConnCacheLimit = 65536
	maxL4logConnCacheLimit     = 1_000_000
)

type conns struct {
	poolCreateTime int64 // unix timestamp ns
	pool           connsMaps

	twoMSLPool connsMaps // maybe recv/send RST after FIN etc.

	// timeoutDur time.Duration

	sync.RWMutex
}

type TCPConns struct {
	reuseIdx uint64 // 避免 time_wait 中的连接重复

	conns           conns
	gatherMu        sync.Mutex
	gatherReady     chan struct{}
	completedBudget l7CompletionBudget

	blacklistMu               sync.Mutex
	blacklistCache            map[blacklistCacheKey]blacklistCacheEntry
	blacklistCacheLastCleanup int64
	blacklistCacheRuleFirst   any
	blacklistCacheRuleLen     int
	blacklistCacheLimit       int

	portListen   *portListen
	ifaceNameMAC [2]string

	hostNetwork bool
	trustLocal  bool
	virtualNIC  bool

	tagsMu sync.RWMutex
	tags   map[string]string

	started atomic.Int64 // -1 stop, 0 wait init, 1 started

	ctrID string
	nsUID string

	agg     FlowAggTCP
	aggHTTP FlowAggHTTP

	lastTPacketStats tpacketStatsSnapshot

	directionUnknownLastLog    atomic.Int64
	directionUnknownSuppressed atomic.Uint64
	connLimit                  int

	stop           chan struct{}
	stopOnce       sync.Once
	packetsStopped bool
	feed           func(string, point.Category, []*point.Point) error

	runtime   *filterRuntime
	blacklist ast.Stmts
	// upload event
	// ch        chan []*point.Point
	// cleanUpCh chan map[PktMeta]*PktValue
}

func NewTCPConns(gtags map[string]string, ctrID, nsUID string,
	nameAddr [2]string, pr *portListen, bl ast.Stmts, runtime *filterRuntime,
) *TCPConns {
	return &TCPConns{
		runtime:   runtime,
		blacklist: bl,

		ifaceNameMAC: nameAddr,
		portListen:   pr,
		tags:         cloneStringMap(gtags),
		ctrID:        ctrID,
		nsUID:        nsUID,
		conns: conns{
			poolCreateTime: ntp.Now().UnixNano(),

			pool:       *newConnsMaps(defaultTCPKeepAlive / 4),
			twoMSLPool: *newConnsMaps(time.Second * 10),
		},

		connLimit: l4logConnCacheLimit(),

		stop:        make(chan struct{}),
		gatherReady: make(chan struct{}, 1),
	}
}

func l4logConnCacheLimit() int {
	raw := strings.TrimSpace(os.Getenv(l4logConnCacheLimitEnv))
	if raw == "" {
		return defaultL4logConnCacheLimit
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		log.Warnf("invalid %s=%q, use default %d", l4logConnCacheLimitEnv, raw, defaultL4logConnCacheLimit)
		return defaultL4logConnCacheLimit
	}
	if n > maxL4logConnCacheLimit {
		return maxL4logConnCacheLimit
	}
	return n
}

func blacklistCacheLimit() int {
	raw := strings.TrimSpace(os.Getenv(blacklistCacheLimitEnv))
	if raw == "" {
		return defaultBlacklistCacheLimit
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		log.Warnf("invalid %s=%q, use default %d", blacklistCacheLimitEnv, raw, defaultBlacklistCacheLimit)
		return defaultBlacklistCacheLimit
	}
	if n > maxBlacklistCacheLimit {
		return maxBlacklistCacheLimit
	}
	return n
}

func cloneStringMap(src map[string]string) map[string]string {
	if len(src) == 0 {
		return nil
	}

	dst := make(map[string]string, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func (conns *TCPConns) runtimeTags() map[string]string {
	if conns == nil {
		return nil
	}

	conns.tagsMu.RLock()
	tags := conns.tags
	conns.tagsMu.RUnlock()
	return tags
}

func (conns *TCPConns) UpdateTags(tags map[string]string) {
	if conns == nil {
		return
	}

	next := cloneStringMap(tags)

	conns.tagsMu.Lock()
	conns.tags = next
	conns.tagsMu.Unlock()

	conns.conns.Lock()
	defer conns.conns.Unlock()

	reset := func(pool *connsMaps) {
		if pool == nil {
			return
		}
		for _, mps := range pool.maps {
			if mps == nil {
				continue
			}
			for _, v := range mps.m {
				if v == nil {
					continue
				}
				v.baseKVsCache = nil
				v.baseTagsCacheTS = 0
			}
		}
	}

	reset(&conns.conns.pool)
	reset(&conns.conns.twoMSLPool)
}

func (conns *TCPConns) signalStop() {
	if conns == nil {
		return
	}

	conns.stopOnce.Do(func() {
		conns.conns.Lock()
		conns.packetsStopped = true
		conns.conns.Unlock()
		if conns.stop != nil {
			close(conns.stop)
		}
	})
}

func (conns *TCPConns) getVal(k *PMeta, ts int64, newHandshake bool) (*PValue, *connMap, bool) {
	if k == nil {
		return nil, nil, false
	}

	key := *k

	if mps, v, ok := conns.conns.pool.getMapAndV(key); ok {
		v.lastGetTS = ts
		return v, mps, true
	}

	var tcpReuse bool

	if mps, v, ok := conns.conns.twoMSLPool.getMapAndV(key); ok {
		if newHandshake { // Handshake identity was checked before selecting a new generation.
			v.reuseByNxt = true
			tcpReuse = true
		} else if !v.reuseByNxt {
			v.lastGetTS = ts
			return v, mps, true
		}
	}

	if conns.connLimit > 0 && conns.connCacheEntries() >= conns.connLimit {
		exporter.IncBPFEventDrop("l4log", "conn_cache", "limit")
		return nil, nil, false
	}

	v := &PValue{
		sMACEQ:      conns.trustLocal,
		firstSeenTS: ts,
	}
	if id, ok := genID128(); ok {
		// set conn innter traceid
		v.connTraceID = id
	}

	v.lastGetTS = ts
	if tcpReuse {
		v.tcpInfo.reuseConn = tcpReuse
	}

	mps := conns.conns.pool.insert2LastMap(key, v)
	return v, mps, true
}

func (conns *TCPConns) connCacheEntries() int {
	if conns == nil {
		return 0
	}
	return conns.conns.pool.entries() + conns.conns.twoMSLPool.entries()
}

func (conns *TCPConns) markTCPTimeWait(k *PMeta) {
	if k == nil {
		return
	}

	key := *k
	if mps, val, ok := conns.conns.pool.getMapAndV(key); ok {
		mps.delete(key)

		// 如果上次的仍然存在, 待消费

		if mps2msl, e, ok := conns.conns.twoMSLPool.getMapAndV(key); ok {
			mps2msl.delete(key)

			// 拷贝 tcp meta key， 并设置 reuse id
			nk := key
			conns.reuseIdx++
			if conns.reuseIdx == 0 {
				conns.reuseIdx++
			}
			nk.reuseidx = conns.reuseIdx
			// 写回
			mps2msl.insert(nk, e)
			mps2msl.markDirty(nk)
			mps2msl.insert(key, val)
			mps2msl.markDirty(key)
		} else {
			mps2msl := conns.conns.twoMSLPool.insert2LastMap(key, val)
			mps2msl.markDirty(key)
		}

		return
	}
}

func (conns *TCPConns) update(txRx int8, k *PMeta, ln *PktTCPHdr, pktLen,
	tcpPayloadSize int64, payload []byte, scale int, v6 bool,
) {
	if k == nil {
		return
	}
	if tcpPayloadSize < 0 {
		exporter.IncBPFEventDrop("l4log", "packet", "negative_payload")
		return
	}
	// Snaplen truncates captured content, not the TCP sequence range. Keep
	// complete payload lengths for accounting and only captured bytes for L7.
	capturedPayloadSize := min(tcpPayloadSize, int64(len(payload)))
	payload = payload[:capturedPayloadSize]

	var smac string
	if txRx == directionRX {
		// ip
		k.SrcIP, k.DstIP = k.DstIP, k.SrcIP
		// port
		k.SrcPort, k.DstPort = k.DstPort, k.SrcPort
		smac = ln.DstMAC
	} else {
		smac = ln.SrcMAC
	}

	if conns.shouldDropByBlacklist(k, v6, ln.TS) {
		return
	}

	conns.conns.Lock()
	defer conns.conns.Unlock()
	if conns.packetsStopped {
		exporter.IncBPFEventDrop("l4log", "packet", "capture_stopped")
		return
	}

	synOnly := ln.Flags.HasFlag(TCPSYN) && !ln.Flags.HasFlag(TCPACK)
	if ln.Flags.HasFlag(TCPSYN) {
		_, active, activeFound := conns.conns.pool.getMapAndV(*k)
		if !activeFound || active.tcpInfo.startsNewGeneration(txRx, ln) {
			if waiting, old, oldKey, found := conns.conns.twoMSLPool.getHandshake(*k, txRx, ln); found {
				// A retained generation, including an aliased one, must never displace
				// the live connection or mutate its protocol state.
				old.tcpInfo.Handle(txRx, payload, tcpPayloadSize, ln, k, scale)
				old.lastGetTS = ln.TS
				waiting.markDirty(oldKey)
				return
			}
			if activeFound {
				old := active
				// Preserve the old counters and pending detail until the consumer
				// settles them. A new handshake must not inherit its parser or sequence state.
				old.reuseByNxt = true
				conns.markTCPTimeWait(k)
				select {
				case conns.gatherReady <- struct{}{}:
				default:
				}
			}
		}
	}
	pktVal, pktMap, _ := conns.getVal(k, ln.TS, ln.Flags.HasFlag(TCPSYN))
	if pktVal == nil {
		return
	}
	if pktMap != nil {
		pktMap.markDirty(*k)
	}

	if !pktVal.sMACEQ && conns.ifaceNameMAC[1] == smac {
		pktVal.sMACEQ = true
	}

	if v6 && !pktVal.v6 {
		pktVal.v6 = v6
	}

	pktState := pktVal.tcpInfo.Handle(txRx, payload, tcpPayloadSize, ln, k, scale)

	if pktVal.tcpInfo.tcpState == TCPTimeWait ||
		pktVal.tcpInfo.tcpState == TCPClose {
		conns.markTCPTimeWait(k)
		if !pktVal.tcpInfo.metric.recClose[0] {
			pktVal.tcpInfo.metric.recClose[0] = true
			pktVal.tcpInfo.metric.recClose[1] = true
		}
	} else if pktVal.tcpInfo.RetransmitsSYN >= 3 {
		conns.markTCPTimeWait(k)
	}

	if enableL7HTTP && (pktVal.httpInfo != nil || len(payload) > 0) {
		if pktVal.httpInfo == nil {
			pktVal.httpInfo = &HTTPLog{completionBudget: &conns.completedBudget}
		}
		if pktVal.httpInfo.ShouldHandle(payload) {
			_ = pktVal.httpInfo.Handle(pktVal, txRx, payload, capturedPayloadSize, ln, k,
				pktState, pktVal.tcpInfo.GetPktChunk(false, false).ChunkID)
		}
	}
	if enableL7HTTP2 {
		if h2 := pktVal.http2ForPacket(payload); h2 != nil && h2.ShouldHandle(txRx, payload, ln.Flags) {
			h2.completionBudget = &conns.completedBudget
			h2.Handle(txRx, payload, capturedPayloadSize, ln, k,
				pktState, pktVal.tcpInfo.GetPktChunk(false, false).ChunkID)
		}
	}

	conns.requestL7Gather(pktVal)

	pktVal.observeTLSSNI(txRx, payload, k, conns.nsUID)

	// maybe proto will change
	if pktVal.httpInfo != nil && pktVal.httpInfo.isHTTP {
		pktVal.tcpInfo.l7proto = L7ProtoHTTP
	}
	if pktVal.http2Info != nil && pktVal.http2Info.isHTTP2 {
		if pktVal.http2Info.isGRPC {
			pktVal.tcpInfo.l7proto = L7ProtoGRPC
		} else {
			pktVal.tcpInfo.l7proto = L7ProtoHTTP2
		}
	}

	if ln.Flags.HasFlag(TCPSYN) {
		if (txRx == directionRX) == synOnly {
			pktVal.tcpInfo.observeRole(directionIncoming, netrole.Observed)
		} else {
			pktVal.tcpInfo.observeRole(directionOutgoing, netrole.Observed)
		}
	}
	if pktVal.httpInfo != nil && len(pktVal.httpInfo.elems) > 0 {
		if v := pktVal.httpInfo.elems[0]; v != nil {
			switch v.Direction {
			case DOutging:
				pktVal.tcpInfo.observeRole(directionOutgoing, netrole.Protocol)
			case DIncoming:
				pktVal.tcpInfo.observeRole(directionIncoming, netrole.Protocol)
			}
		}
	}
	if pktVal.http2Info != nil && pktVal.http2Info.isHTTP2 {
		switch pktVal.http2Info.preface.direction {
		case directionTX:
			pktVal.tcpInfo.observeRole(directionOutgoing, netrole.Protocol)
		case directionRX:
			pktVal.tcpInfo.observeRole(directionIncoming, netrole.Protocol)
		}
	}
}

// Completed transactions must wake the consumer independently of the maintenance
// timer. The one-slot notification coalesces busy packet streams without adding a
// second payload queue or waiting on output while holding the capture lock.
func (conns *TCPConns) requestL7Gather(v *PValue) {
	httpReady := v.httpInfo != nil && v.httpInfo.completed >= maxFeedCount
	h2Ready := v.http2Info != nil && len(v.http2Info.elems)-len(v.http2Info.active) >= maxFeedCount
	if !httpReady && !h2Ready {
		return
	}
	select {
	case conns.gatherReady <- struct{}{}:
	default:
	}
}

func (conns *TCPConns) shouldDropByBlacklist(k *PMeta, v6 bool, ts int64) bool {
	if k == nil || conns.runtime == nil || len(conns.blacklist) == 0 {
		return false
	}

	now := ts
	if now <= 0 {
		now = ntp.Now().UnixNano()
	}

	var sPod, dPod string
	if k8sNetInfo != nil {
		sPod = k8sNetInfo.QueryPodName(0, k.SrcIP)
		dPod = k8sNetInfo.QueryPodName(0, k.DstIP)
	}

	key := blacklistCacheKey{
		meta:   *k,
		srcPod: sPod,
		dstPod: dPod,
	}
	if cached, ok := conns.getBlacklistCache(key, now); ok {
		return cached
	}

	elem := &netParams{
		tcp:       true,
		k8sSrcPod: sPod,
		k8sDstPod: dPod,
		sPort:     int64(k.SrcPort),
		dPort:     int64(k.DstPort),
	}
	if v6 {
		elem.ipv4 = false
		elem.ip6SAddr = k.SrcIP
		elem.ip6DAddr = k.DstIP
	} else {
		elem.ipv4 = true
		elem.ipSAddr = k.SrcIP
		elem.ipDAddr = k.DstIP
	}

	drop := conns.runtime.runNetFilterDrop(conns.blacklist, elem)
	return conns.storeBlacklistCache(key, drop, now)
}

func (conns *TCPConns) getBlacklistCache(key blacklistCacheKey, now int64) (bool, bool) {
	conns.blacklistMu.Lock()
	defer conns.blacklistMu.Unlock()

	conns.refreshBlacklistCacheScopeLocked()
	if len(conns.blacklistCache) == 0 {
		return false, false
	}

	entry, ok := conns.blacklistCache[key]
	if !ok {
		conns.cleanupBlacklistCacheLocked(now)
		return false, false
	}

	entry.lastTS = now
	conns.blacklistCache[key] = entry
	conns.cleanupBlacklistCacheLocked(now)
	return entry.drop, true
}

func (conns *TCPConns) storeBlacklistCache(key blacklistCacheKey, drop bool, now int64) bool {
	conns.blacklistMu.Lock()
	defer conns.blacklistMu.Unlock()

	conns.refreshBlacklistCacheScopeLocked()
	if conns.blacklistCache == nil {
		conns.blacklistCache = make(map[blacklistCacheKey]blacklistCacheEntry)
	}

	if entry, ok := conns.blacklistCache[key]; ok {
		entry.lastTS = now
		conns.blacklistCache[key] = entry
		conns.cleanupBlacklistCacheLocked(now)
		return entry.drop
	}

	if limit := conns.blacklistCacheEntryLimit(); limit > 0 && len(conns.blacklistCache) >= limit {
		if evicted := conns.evictExpiredBlacklistCacheLocked(now); evicted > 0 {
			exporter.AddCacheEvictions("l4log", "blacklist_cache", "expired", evicted)
		}
		if len(conns.blacklistCache) >= limit {
			evicted := len(conns.blacklistCache)
			conns.blacklistCache = make(map[blacklistCacheKey]blacklistCacheEntry)
			conns.blacklistCacheLastCleanup = now
			exporter.AddCacheEvictions("l4log", "blacklist_cache", "limit", evicted)
		}
	}

	conns.blacklistCache[key] = blacklistCacheEntry{
		drop:   drop,
		lastTS: now,
	}
	conns.cleanupBlacklistCacheLocked(now)
	return drop
}

func (conns *TCPConns) blacklistCacheEntryLimit() int {
	if conns == nil {
		return defaultBlacklistCacheLimit
	}
	if conns.blacklistCacheLimit <= 0 {
		conns.blacklistCacheLimit = blacklistCacheLimit()
	}
	return conns.blacklistCacheLimit
}

func (conns *TCPConns) blacklistCacheLen() int {
	if conns == nil {
		return 0
	}
	conns.blacklistMu.Lock()
	defer conns.blacklistMu.Unlock()
	return len(conns.blacklistCache)
}

func (conns *TCPConns) refreshBlacklistCacheScopeLocked() {
	var first any
	if len(conns.blacklist) > 0 {
		first = conns.blacklist[0]
	}

	if conns.blacklistCacheRuleLen == len(conns.blacklist) &&
		conns.blacklistCacheRuleFirst == first {
		return
	}

	conns.blacklistCacheRuleLen = len(conns.blacklist)
	conns.blacklistCacheRuleFirst = first
	conns.blacklistCache = nil
	conns.blacklistCacheLastCleanup = 0
}

func (conns *TCPConns) cleanupBlacklistCacheLocked(now int64) {
	if len(conns.blacklistCache) < blacklistCacheCleanupMinSize {
		return
	}
	if now-conns.blacklistCacheLastCleanup < blacklistCacheCleanupInterval.Nanoseconds() {
		return
	}

	if evicted := conns.evictExpiredBlacklistCacheLocked(now); evicted > 0 {
		exporter.AddCacheEvictions("l4log", "blacklist_cache", "expired", evicted)
	}
	conns.blacklistCacheLastCleanup = now
}

func (conns *TCPConns) evictExpiredBlacklistCacheLocked(now int64) int {
	expireBefore := now - blacklistCacheTTL.Nanoseconds()
	evicted := 0
	for key, entry := range conns.blacklistCache {
		if entry.lastTS < expireBefore {
			delete(conns.blacklistCache, key)
			evicted++
		}
	}

	return evicted
}

func (conns *TCPConns) _ForceGather(nicIPList []string) {
	conns.gatherMu.Lock()
	defer conns.gatherMu.Unlock()
	conns.gatherPools(nicIPList, true, true)
}

func (conns *TCPConns) _Gather(nicIPList []string) {
	conns.gatherMu.Lock()
	defer conns.gatherMu.Unlock()
	conns.gatherPools(nicIPList, false, false)
}

func (conns *TCPConns) gatherPools(nicIPList []string, force, flushTCP bool) {
	for _, waiting := range []bool{false, true} {
		conns.conns.Lock()
		pool := &conns.conns.pool
		timeout := defaultTCPKeepAlive
		if waiting {
			pool, timeout = &conns.conns.twoMSLPool, twoMSL
		}
		// Capture may append time buckets while output is encoded.
		maps := append([]*connMap(nil), pool.maps...)
		conns.conns.Unlock()
		for _, m := range maps {
			conns.conns.Lock()
			fullScan := needConnMapFullScan(m, timeout, force || flushTCP)
			conns.conns.Unlock()
			conns.feedNetworkLog(m, waiting, force, fullScan, flushTCP, nicIPList)
		}
		conns.conns.Lock()
		kept := pool.maps[:0]
		for i, m := range pool.maps {
			if time.Since(m.tn) >= timeout && i+1 < len(pool.maps) {
				next := pool.maps[i+1]
				for k, v := range m.m {
					next.insert(k, v)
					next.markDirty(k)
				}
			} else {
				kept = append(kept, m)
			}
		}
		clear(pool.maps[len(kept):])
		pool.maps = kept
		conns.conns.Unlock()
	}
}

func (conns *TCPConns) CapturePacket(ctx context.Context, name, mac, netns string,
	h *afpacket.TPacket,
) {
	if h == nil {
		log.Error("param h is nil")
		return
	}

	if conns == nil {
		log.Error("param conns is nil")
		return
	}

	conns.capturePackets(ctx, name, mac, netns, h)
}

type captureSocket interface {
	ZeroCopyReadPacketData() ([]byte, gopacket.CaptureInfo, error)
	SocketStats() (afpacket.SocketStats, afpacket.SocketStatsV3, error)
	Close()
}

func (conns *TCPConns) capturePackets(ctx context.Context, name, mac, netns string, h captureSocket) {
	if !conns.started.CompareAndSwap(0, 1) {
		// or maybe started == -1
		log.Warnf("already started (name: %s ,iface: %s)", name, mac)
		return
	}

	defer func() {
		finalTPacketStats("l4log", &conns.lastTPacketStats, h)
		h.Close()
		conns.started.Store(-1)
		conns.signalStop()
	}()
	layerLi := make([]gopacket.LayerType, 0, 10)
	decoder := NewPktDecoder()
	stringCache := newPacketStringCache()

	ticker := time.NewTicker(time.Minute * 5)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			if _, s3, err := h.SocketStats(); err != nil {
				log.Error(err)
			} else {
				observeTPacketStatsDelta("l4log", &conns.lastTPacketStats,
					uint64(s3.Packets()), uint64(s3.Drops()), uint64(s3.QueueFreezes()))
				log.Infof("name %s, mac %s, ns %s, drops %d, packets %d, freezes %d",
					name, mac, netns, s3.Drops(), s3.Packets(), s3.QueueFreezes())
			}
		case <-ctx.Done():
			return
		default:
		}

		buf, ci, err := h.ZeroCopyReadPacketData()
		if err != nil {
			if isPacketReadTimeout(err) {
				continue
			}
			exporter.IncBPFEventDrop("l4log", "packet", "read_error")
			log.Errorf("stop failed packet reader name=%s mac=%s ns=%s err=%v", name, mac, netns, err)
			return
		}

		conns.handleCapturedPacket(decoder, layerLi, stringCache, buf, ci)
	}
}

// Bound declared IP bytes by the original frame or enclosing datagram, not
// the captured prefix: legitimate snaplen truncation must keep complete counts.
func decodedIPPayloadSize(decoder *pktDecoder, layer gopacket.LayerType, available int) (int, bool) {
	var total, header, minimum int
	switch layer {
	case layers.LayerTypeIPv4:
		total, header, minimum = int(decoder.ipv4.Length), len(decoder.ipv4.Contents), minIPv4Header
	case layers.LayerTypeIPv6:
		total, header, minimum = minIPv6Header+int(decoder.ipv6.Length), len(decoder.ipv6.Contents), minIPv6Header
		// gopacket removes Hop-by-Hop from Payload but keeps Contents at 40 bytes.
		if decoder.ipv6.HopByHop != nil {
			header += decoder.ipv6.HopByHop.ActualLength
		}
	default:
		return 0, false
	}
	if header < minimum || total < header || total > available {
		return 0, false
	}
	return total - header, true
}

func (conns *TCPConns) handleCapturedPacket(decoder *pktDecoder, layerLi []gopacket.LayerType,
	stringCache *packetStringCache, buf []byte, ci gopacket.CaptureInfo,
) {
	if conns == nil || decoder == nil {
		return
	}
	if ci.Length < len(buf) {
		exporter.IncBPFEventDrop("l4log", "packet", "invalid_length")
		return
	}
	if stringCache == nil {
		stringCache = newPacketStringCache()
	}

	layerLi = layerLi[:0]

	txRx, txrxStr := ancillaryDirection(ci.AncillaryData)
	if txRx == 0 {
		conns.logPacketDirectionUnknown()
		return
	}

	if fastPkt, ok := parseFastTCPPacket(buf, ci.Timestamp.UnixNano(), stringCache); ok {
		fastPkt.tcpHdr.TXRX = txrxStr
		conns.update(txRx, &fastPkt.key, &fastPkt.tcpHdr, int64(ci.Length),
			fastPkt.payloadLen, fastPkt.payload, fastPkt.scale, fastPkt.ipv6)
		return
	}

	_ = decoder.pktDecode.DecodeLayers(buf, &layerLi)

	if len(layerLi) < 3 || layerLi[0] != layers.LayerTypeEthernet {
		return
	}

	ipLayerType := layerLi[1]
	ipPayloadSize, valid := decodedIPPayloadSize(decoder, ipLayerType, ci.Length-len(decoder.eth.Contents))
	if !valid {
		exporter.IncBPFEventDrop("l4log", "packet", "invalid_length")
		return
	}
	var vxlanPkt bool
	var vniID uint32

	switch layerLi[2] {
	case layers.LayerTypeTCP:
	case layers.LayerTypeUDP:
		if !isVxlanLayer(uint16(decoder.udp.SrcPort), uint16(decoder.udp.DstPort)) {
			return
		}

		udpLength, udpHeader := int(decoder.udp.Length), len(decoder.udp.Contents)
		if udpLength < udpHeader || udpLength > ipPayloadSize {
			exporter.IncBPFEventDrop("l4log", "packet", "invalid_length")
			return
		}
		layerLi = layerLi[:0]
		_ = decoder.vxlanDecode.DecodeLayers(decoder.udp.Payload, &layerLi)
		if len(layerLi) < 4 || layerLi[0] != layers.LayerTypeVXLAN ||
			layerLi[1] != layers.LayerTypeEthernet ||
			layerLi[3] != layers.LayerTypeTCP {
			return
		}

		vxlanPkt = true
		vniID = decoder.vxlan.VNI
		ipLayerType = layerLi[2]
		available := udpLength - udpHeader - len(decoder.vxlan.Contents) - len(decoder.eth.Contents)
		ipPayloadSize, valid = decodedIPPayloadSize(decoder, ipLayerType, available)
		if !valid {
			exporter.IncBPFEventDrop("l4log", "packet", "invalid_length")
			return
		}
	default:
		return
	}

	if ipPayloadSize < len(decoder.tcp.Contents) {
		exporter.IncBPFEventDrop("l4log", "packet", "invalid_length")
		return
	}
	k := PMeta{
		VNIID:   vniID,
		VXLAN:   vxlanPkt,
		SrcPort: uint16(decoder.tcp.SrcPort),
		DstPort: uint16(decoder.tcp.DstPort),
	}

	ln := PktTCPHdr{
		SrcMAC:         stringCache.macString(decoder.eth.SrcMAC),
		DstMAC:         stringCache.macString(decoder.eth.DstMAC),
		AckSeq:         decoder.tcp.Ack,
		Seq:            decoder.tcp.Seq,
		Win:            uint32(decoder.tcp.Window),
		TS:             ci.Timestamp.UnixNano(),
		TXRX:           txrxStr,
		TCPPayloadSize: ipPayloadSize - len(decoder.tcp.Contents),
	}

	if len(decoder.tcp.Contents) >= 14 {
		ln.Flags = TCPFlag(decoder.tcp.Contents[13])
	}

	var scale int
	if decoder.tcp.SYN {
		for _, opt := range decoder.tcp.Options {
			if opt.OptionType == layers.TCPOptionKindWindowScale && len(opt.OptionData) > 0 {
				scale = int(opt.OptionData[0])
			}
		}
	}

	var isipv6 bool
	if ipLayerType == layers.LayerTypeIPv4 {
		k.SrcIP = stringCache.ipString(decoder.ipv4.SrcIP)
		k.DstIP = stringCache.ipString(decoder.ipv4.DstIP)
	} else {
		isipv6 = true
		k.SrcIP = stringCache.ipString(decoder.ipv6.SrcIP)
		k.DstIP = stringCache.ipString(decoder.ipv6.DstIP)
	}

	conns.update(txRx, &k, &ln, int64(ci.Length),
		int64(ln.TCPPayloadSize), decoder.tcp.BaseLayer.Payload, scale, isipv6)
}

func (conns *TCPConns) logPacketDirectionUnknown() {
	if conns == nil {
		return
	}

	now := time.Now().UnixNano()
	last := conns.directionUnknownLastLog.Load()
	if last != 0 && now-last < int64(time.Minute) {
		conns.directionUnknownSuppressed.Add(1)
		return
	}
	if !conns.directionUnknownLastLog.CompareAndSwap(last, now) {
		conns.directionUnknownSuppressed.Add(1)
		return
	}

	suppressed := conns.directionUnknownSuppressed.Swap(0)
	if suppressed > 0 {
		log.Warnf("iface %s, name %s, packet direction unknown (suppressed %d similar packets)",
			conns.nsUID, conns.ifaceNameMAC, suppressed)
		return
	}
	log.Warnf("iface %s, name %s, packet direction unknown", conns.nsUID, conns.ifaceNameMAC)
}

// The gather worker owns aggregation; every exit submits its final window.
func (conns *TCPConns) flushAggregates() {
	if enabledNetMetric {
		for _, item := range []struct {
			name string
			pts  []*point.Point
		}{
			{"bpf-netlog/netflow", conns.agg.ToPoint(conns.runtimeTags(), k8sNetInfo)},
			{"bpf-netlog/httpflow", conns.aggHTTP.ToPoint(conns.runtimeTags(), k8sNetInfo)},
		} {
			if len(item.pts) > 0 {
				feed := conns.feed
				if feed == nil {
					feed = exporter.FeedPoint
				}
				if err := feed(item.name, point.Network, item.pts); err != nil {
					log.Errorf("final %s flush failed: %v", item.name, err)
				}
			}
		}
	}
	conns.agg.Clean()
	conns.aggHTTP.Clean()
}

func (conns *TCPConns) Gather(ctx context.Context, nicIPList []string, interval time.Duration) {
	stateMetrics := exporter.NewStateMetrics()
	defer stateMetrics.Close()
	defer func() {
		conns.signalStop()
		conns._ForceGather(nicIPList)
		conns.flushAggregates()
	}()
	if interval <= 0 {
		interval = time.Minute
	}
	aggTicker := time.NewTicker(interval)
	defer aggTicker.Stop()

	ticker := time.NewTicker(time.Second * 8)
	defer ticker.Stop()

	for {
		select {
		case <-conns.stop:
			log.Infof("close raw socket %s %s %s",
				conns.ifaceNameMAC[0], conns.ifaceNameMAC[1], conns.nsUID)

			return
		case <-conns.gatherReady:
			conns._Gather(nicIPList)
		case <-ticker.C:
			conns.conns.Lock()
			stateMetrics.Cache("l4log", "conn_pool", conns.conns.pool.entries())
			stateMetrics.Cache("l4log", "two_msl_pool", conns.conns.twoMSLPool.entries())
			conns.conns.Unlock()
			stateMetrics.Cache("l4log", "blacklist_cache", conns.blacklistCacheLen())
			conns._Gather(nicIPList)
			stateMetrics.Aggregate("l4log_netflow", conns.agg.Len())
			stateMetrics.Aggregate("l4log_httpflow", conns.aggHTTP.Len())

		case <-aggTicker.C:
			conns.gatherMu.Lock()
			conns.gatherPools(nicIPList, false, true)
			// netflow data (cat: Network)
			feed := conns.feed
			if feed == nil {
				feed = exporter.FeedPoint
			}
			if enabledNetMetric {
				stateMetrics.Aggregate("l4log_netflow", conns.agg.Len())
				flushStart := time.Now()
				pts := conns.agg.ToPoint(conns.runtimeTags(), k8sNetInfo)
				if len(pts) > 0 {
					if err := feed("bpf-netlog/netflow",
						point.Network, pts); err != nil {
						log.Errorf("feed point(toatl %d) failed: %v", len(pts), err)
						exporter.ObserveAggFlush("l4log_netflow", len(pts), time.Since(flushStart), "error")
					} else {
						exporter.ObserveAggFlush("l4log_netflow", len(pts), time.Since(flushStart), "ok")
					}
				} else {
					exporter.ObserveAggFlush("l4log_netflow", 0, time.Since(flushStart), "ok")
				}
			}

			conns.agg.Clean()
			conns.gatherMu.Unlock()
			stateMetrics.Aggregate("l4log_netflow", 0)

			// httpflow
			if enabledNetMetric {
				stateMetrics.Aggregate("l4log_httpflow", conns.aggHTTP.Len())
				flushStart := time.Now()
				pts := conns.aggHTTP.ToPoint(conns.runtimeTags(), k8sNetInfo)
				if len(pts) > 0 {
					if err := feed("bpf-netlog/httpflow",
						point.Network, pts); err != nil {
						log.Errorf("feed point(toatl %d) failed: %v", len(pts), err)
						exporter.ObserveAggFlush("l4log_httpflow", len(pts), time.Since(flushStart), "error")
					} else {
						exporter.ObserveAggFlush("l4log_httpflow", len(pts), time.Since(flushStart), "ok")
					}
				} else {
					exporter.ObserveAggFlush("l4log_httpflow", 0, time.Since(flushStart), "ok")
				}
			}
			conns.aggHTTP.Clean()
			stateMetrics.Aggregate("l4log_httpflow", 0)

		case <-ctx.Done():
			return
		}
	}
}
