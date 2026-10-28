//go:build linux
// +build linux

package l4log

import (
	"strconv"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netrole"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netflow"
)

const (
	// sysctl -o net.ipv4.tcp_keepalive_time
	// defaultTCPKeepAlive = time.Hour * 2 // 7200s.

	twoMSL              = time.Minute     // buf default is 120s
	defaultTCPKeepAlive = time.Minute * 2 // >5min 直接结束，不使用内核设置，避免堆积

	tcpPktLimitPerChunk = 64
)

type L7ProtoEventAndMetric interface {
	Handle(txrx int8, cnt []byte, cntSize int64, ln *PktTCPHdr,
		k *PMeta, pktState int8) error
	DetectProto(cnt []byte) bool
}

type tcpStatus int8

const (
	TCPUnknownStatus tcpStatus = iota

	TCPSYNSend     // syn ->
	TCPSYNRcvd     // <- syn ;;  syn|ack ->
	TCPEstablished // ack ->

	// the party that actively closes.
	TCPFINWait1 // fin ->
	TCPFINWait2 // <- ack

	// not use.
	TCPTimeWait  // <- fin ;; ack ->
	TCPCloseWait // ack ->

	TCPLastAck // fin -> ;; <- ack

	TCPClose
)

type TCPMetrics struct {
	BytesRead    int64 `json:"bytes_read"`
	BytesWritten int64 `json:"bytes_written"`

	RTT    int64 `json:"rtt"`     // us
	RTTVar int64 `json:"rtt_var"` // us

	Retransmits int `json:"retransmits"`

	recEstab bool
	recClose [2]bool
}

const (
	chunkKindSYN uint8 = 1 << iota
	chunkKindFINRST
)

// func isSYNORFINChunk(k uint8) bool {
// 	return k != 0
// }

func isSYNChunk(k uint8) bool {
	return k&0b1 == 0b1
}

func isFINChunk(k uint8) bool {
	return k&0b10 == 0b10
}

type PktChunk struct {
	chunkKind uint8 // 0b01: syn, 0b10: fin/rst

	ChunkID int64 `json:"chunk_id"`

	// rtt float64

	seqRangeSet [2]bool
	txSeq       [2]uint32
	rxSeq       [2]uint32

	setFlag  [2]bool
	TxSeqPos uint32 `json:"tx_seq_pos"`
	RxSeqPos uint32 `json:"rx_seq_pos"`
	TimePos  int64  `json:"time_pos"`

	macCount   int
	macEntries [2]pktChunkMACEntry
	extraMAC   map[string]uint32
	MACMap     map[string]string `json:"mac_map"`
	TCPColName []string          `json:"tcp_series_col_name"`
	TCPSreries []packetTCPHeader `json:"tcp_series"`

	RxBytes int `json:"rx_bytes"`
	TxBytes int `json:"tx_bytes"`

	RXPacket int64 `json:"rx_packets"`
	TXPacket int64 `json:"tx_packets"`

	// SPacket, DPacket int
	RetransmitsTx int `json:"tx_retrans"`
	RetransmitsRx int `json:"rx_retrans"`

	RSTTx int `json:"tx_rst"`
	RSTRx int `json:"rx_rst"`

	messageCache string
	messageDirty bool
}

type pktChunkMACEntry struct {
	mac string
	id  uint32
}

func (chunk *PktChunk) appendJSON(buf []byte) []byte {
	buf = append(buf, `{"chunk_id":`...)
	buf = strconv.AppendInt(buf, chunk.ChunkID, 10)
	buf = append(buf, `,"tx_seq_pos":`...)
	buf = strconv.AppendUint(buf, uint64(chunk.TxSeqPos), 10)
	buf = append(buf, `,"rx_seq_pos":`...)
	buf = strconv.AppendUint(buf, uint64(chunk.RxSeqPos), 10)
	buf = append(buf, `,"time_pos":`...)
	buf = strconv.AppendInt(buf, chunk.TimePos, 10)
	buf = append(buf, `,"mac_map":`...)
	buf = chunk.appendJSONMACMap(buf)
	buf = append(buf, `,"tcp_series_col_name":["txrx","src_mac","dst_mac","flags","seq","ack_seq","payload_size","win","ts"]`...)
	buf = append(buf, `,"tcp_series":[`...)
	for i, item := range chunk.TCPSreries {
		if i > 0 {
			buf = append(buf, ',')
		}
		buf = item.appendJSON(buf)
	}
	buf = append(buf, `],"rx_bytes":`...)
	buf = strconv.AppendInt(buf, int64(chunk.RxBytes), 10)
	buf = append(buf, `,"tx_bytes":`...)
	buf = strconv.AppendInt(buf, int64(chunk.TxBytes), 10)
	buf = append(buf, `,"rx_packets":`...)
	buf = strconv.AppendInt(buf, chunk.RXPacket, 10)
	buf = append(buf, `,"tx_packets":`...)
	buf = strconv.AppendInt(buf, chunk.TXPacket, 10)
	buf = append(buf, `,"tx_retrans":`...)
	buf = strconv.AppendInt(buf, int64(chunk.RetransmitsTx), 10)
	buf = append(buf, `,"rx_retrans":`...)
	buf = strconv.AppendInt(buf, int64(chunk.RetransmitsRx), 10)
	buf = append(buf, `,"tx_rst":`...)
	buf = strconv.AppendInt(buf, int64(chunk.RSTTx), 10)
	buf = append(buf, `,"rx_rst":`...)
	buf = strconv.AppendInt(buf, int64(chunk.RSTRx), 10)
	buf = append(buf, '}')
	return buf
}

func (chunk *PktChunk) appendJSONMACMap(buf []byte) []byte {
	if chunk.macCount == 0 && len(chunk.extraMAC) == 0 {
		return append(buf, "null"...)
	}

	buf = append(buf, '{')
	wrote := 0
	for i := 0; i < chunk.macCount; i++ {
		if wrote > 0 {
			buf = append(buf, ',')
		}
		buf = strconv.AppendQuote(buf, chunk.macEntries[i].mac)
		buf = append(buf, ':')
		buf = appendPacketMACIndex(buf, chunk.macEntries[i].id)
		wrote++
	}
	for mac, id := range chunk.extraMAC {
		if wrote > 0 {
			buf = append(buf, ',')
		}
		buf = strconv.AppendQuote(buf, mac)
		buf = append(buf, ':')
		buf = appendPacketMACIndex(buf, id)
		wrote++
	}
	buf = append(buf, '}')
	return buf
}

func (chunk *PktChunk) GetMacID(mac string) string {
	return strconv.FormatUint(uint64(chunk.macIndex(mac)), 10)
}

func (chunk *PktChunk) macIndex(mac string) uint32 {
	for i := 0; i < chunk.macCount; i++ {
		if chunk.macEntries[i].mac == mac {
			return chunk.macEntries[i].id
		}
	}

	if chunk.extraMAC != nil {
		if v, ok := chunk.extraMAC[mac]; ok {
			return v
		}
	}

	id := uint32(chunk.macCount + len(chunk.extraMAC) + 1)
	if chunk.macCount < len(chunk.macEntries) {
		chunk.markMessageDirty()
		chunk.macEntries[chunk.macCount] = pktChunkMACEntry{
			mac: mac,
			id:  id,
		}
		chunk.macCount++
		return id
	}

	if chunk.extraMAC == nil {
		chunk.extraMAC = make(map[string]uint32, 2)
	}
	chunk.markMessageDirty()
	chunk.extraMAC[mac] = id
	return id
}

func (chunk *PktChunk) markMessageDirty() {
	chunk.messageDirty = true
}

func (chunk *PktChunk) releaseLogPayload() {
	if chunk == nil {
		return
	}
	chunk.TCPSreries = nil
	chunk.messageCache = ""
	chunk.messageDirty = false
	chunk.TCPColName = nil
	chunk.MACMap = nil
	chunk.extraMAC = nil
}

func (chunk *PktChunk) recSeqRange(seq, ack uint32, tx bool, tcpflag TCPFlag) {
	chunk.markMessageDirty()
	var noAck, noSeq bool
	if tx {
		if tcpflag == TCPSYN || tcpflag == TCPRST {
			// ack 为 0，通过设置 flag 避免干扰回绕的处理
			noAck = true
		}
	} else {
		seq, ack = ack, seq
		if tcpflag == TCPSYN || tcpflag == TCPRST {
			// 翻转后 seq 为 0
			noSeq = true
		}
	}

	if !noSeq {
		if !chunk.seqRangeSet[0] {
			chunk.txSeq = [2]uint32{seq, seq}
			chunk.seqRangeSet[0] = true
		} else {
			if seqBefore(seq, chunk.txSeq[0]) {
				chunk.txSeq[0] = seq
			}
			if seqAfter(seq, chunk.txSeq[1]) {
				chunk.txSeq[1] = seq
			}
		}
	}
	if !noAck && tcpflag.HasFlag(TCPACK) {
		if !chunk.seqRangeSet[1] {
			chunk.rxSeq = [2]uint32{ack, ack}
			chunk.seqRangeSet[1] = true
		} else {
			if seqBefore(ack, chunk.rxSeq[0]) {
				chunk.rxSeq[0] = ack
			}
			if seqAfter(ack, chunk.rxSeq[1]) {
				chunk.rxSeq[1] = ack
			}
		}
	}
}

type conndirection int8

const (
	directionUnknown conndirection = iota
	directionIncoming
	directionOutgoing
)

func (c conndirection) String() string {
	switch c {
	case directionIncoming:
		return netflow.DirectionIncoming
	case directionOutgoing:
		return netflow.DirectionOutgoing
	case directionUnknown:
		return netflow.DirectionUnknown
	default:
		return netflow.DirectionUnknown
	}
}

type RTT struct {
	nextSeq   uint32
	ack       bool
	pending   bool
	ambiguous bool
	ts        int64
	prvRtt    int64
}

func (rtt *RTT) cal(txRx int8, seq uint32, ts int64) {
	switch txRx {
	case directionTX:
		if rtt.pending {
			if !seqAfter(seq, rtt.nextSeq) {
				rtt.ambiguous = true
			}
			if seqAfter(seq, rtt.nextSeq) {
				rtt.nextSeq = seq
			}
			return
		}
		rtt.nextSeq, rtt.ts = seq, ts
		rtt.pending, rtt.ack, rtt.ambiguous = true, false, false
	case directionRX:
		if !rtt.pending || seqBefore(seq, rtt.nextSeq) {
			return
		}
		rtt.pending = false
		if rtt.ambiguous || ts < rtt.ts {
			rtt.ack = false
			return
		}
		rtt.ts = ts - rtt.ts
		rtt.ack = true
		rtt.prvRtt = rtt.ts
	}
}

func (rtt *RTT) toNext() {
	// A log chunk boundary must not discard an outstanding TCP sample.
	if !rtt.pending {
		rtt.ack = false
	}
}

func (rtt *RTT) getRTT() int64 {
	var rttVal int64
	if rtt.ack {
		rttVal = rtt.ts
	} else {
		rttVal = rtt.prvRtt
	}

	if rttVal < 0 {
		rttVal = 0
	}

	return rttVal
}

type TCPLog struct {
	roleSource netrole.Source
	direction  conndirection
	reuseConn  bool
	rstPkt     bool

	rtt RTT

	flowTracker *tcpByteTracker

	tcpState     tcpStatus
	synDirection int8

	// common info
	//

	synfinTS [4]int64

	synSeq, synAckSeq uint32

	l7proto        L7Proto
	RetransmitsSYN int16

	// win scale
	txWinScale int // https://www.rfc-editor.org/rfc/rfc7323.html#section-2.1
	rxWinScale int

	metric TCPMetrics
	//

	chunkID int64
	chunk   []*PktChunk
}

// Handshake identity survives byte-history eviction and is shared by active and
// retained generations. A SYN-ACK also identifies a new connection when its SYN
// was not captured.
func (tcpl *TCPLog) matchesHandshake(dir int8, ln *PktTCPHdr) bool {
	if tcpl.synfinTS[0] == 0 {
		return false
	}
	if ln.Flags.HasFlag(TCPACK) {
		return (tcpl.synDirection == 0 || dir != tcpl.synDirection) &&
			tcpl.synSeq == ln.AckSeq-1 && (tcpl.synfinTS[1] == 0 || tcpl.synAckSeq == ln.Seq)
	}
	return (tcpl.synDirection == 0 || dir == tcpl.synDirection) && tcpl.synSeq == ln.Seq
}

func (tcpl *TCPLog) startsNewGeneration(dir int8, ln *PktTCPHdr) bool {
	if tcpl.matchesHandshake(dir, ln) {
		return false
	}
	// Opposite initial SYNs during a handshake can be simultaneous open.
	if !ln.Flags.HasFlag(TCPACK) && tcpl.synDirection != 0 && dir != tcpl.synDirection &&
		(tcpl.tcpState == TCPSYNSend || tcpl.tcpState == TCPSYNRcvd) {
		return false
	}
	return true
}

func (tcpl *TCPLog) classifyPacket(txRx int8, payloadSize int64, ln *PktTCPHdr) streamPushResult {
	// Pure ACK packets do not contribute TCP payload bytes.
	// We still keep TCP state transitions below, but they are not treated as
	// retransmissions on the hot path here.
	if payloadSize == 0 && !ln.Flags.HasFlag(TCPSYN) && !ln.Flags.HasFlag(TCPFIN) && !ln.Flags.HasFlag(TCPRST) {
		return streamPushResult{}
	}

	if tcpl.flowTracker == nil {
		tcpl.flowTracker = newTCPByteTracker(8)
	}

	return tcpl.flowTracker.Push(txRx, ln.Seq, ln.Flags, int(payloadSize))
}

func (tcpl *TCPLog) GetPktChunk(nxt bool, forceNew bool) *PktChunk {
	if len(tcpl.chunk) == 0 {
		tcpl.chunkID++
		c := &PktChunk{
			ChunkID:      tcpl.chunkID,
			messageDirty: true,
		}
		tcpl.chunk = append(tcpl.chunk, c)
		tcpl.rtt.toNext()
		return c
	}

	c := tcpl.chunk[len(tcpl.chunk)-1]
	diff := len(c.TCPSreries) - tcpPktLimitPerChunk
	if forceNew || (nxt && diff >= 0 &&
		(!isFINChunk(c.chunkKind) || diff > 64)) {
		tcpl.chunkID++
		limit := netlogMaxChunksPerConn()
		if limit > 0 && len(tcpl.chunk) >= limit {
			// The oldest live chunk would be evicted below. It has never been
			// detached for encoding, so its bounded packet backing is reusable.
			c = tcpl.chunk[0]
			series := c.TCPSreries[:0]
			clear(c.TCPSreries)
			*c = PktChunk{ChunkID: tcpl.chunkID, messageDirty: true, TCPSreries: series}
			copy(tcpl.chunk, tcpl.chunk[1:])
			tcpl.chunk[len(tcpl.chunk)-1] = c
			exporter.AddCacheEvictions("l4log", "tcp_chunks", "max_chunks_per_conn", 1)
		} else {
			c = &PktChunk{ChunkID: tcpl.chunkID, messageDirty: true}
			tcpl.chunk = append(tcpl.chunk, c)
		}
		tcpl.trimChunksByLimit()
		tcpl.rtt.toNext()
	}

	return c
}

func (tcpl *TCPLog) trimChunksByLimit() {
	limit := netlogMaxChunksPerConn()
	if limit <= 0 || len(tcpl.chunk) <= limit {
		return
	}

	drop := len(tcpl.chunk) - limit
	clearPktChunks(tcpl.chunk[:drop])
	copy(tcpl.chunk, tcpl.chunk[drop:])
	clear(tcpl.chunk[limit:])
	tcpl.chunk = tcpl.chunk[:limit]
	exporter.AddCacheEvictions("l4log", "tcp_chunks", "max_chunks_per_conn", drop)
}

func calSeqOffset(seq, ack, seqPos, ackPos uint32, seqPosFlag, ackPosFlag bool, tcpFlag TCPFlag) (
	uint32, uint32, uint32, uint32, bool, bool,
) {
	// 注意，RST 包上可能带有 ack seq，不能根据 ACK flag 更新 ack seq offset
	// 我们认为对于未 ack 对等端发来的数据包所造成当前 RST 包含有 ack seq 时
	// 而发生（溢出）回绕问题，不进行特殊处理可以减少逻辑复杂性
	//
	// 避开 SYN 包对 ack 的更新
	if !ackPosFlag && tcpFlag != TCPSYN {
		ackPosFlag = true
		ackPos = ack - 1
	}

	if !seqPosFlag {
		seqPosFlag = true
		seqPos = seq - 1
	}

	seq -= seqPos
	if ackPosFlag {
		ack -= ackPos
	}

	return seq, ack, seqPos, ackPos, seqPosFlag, ackPosFlag
}

func (tcpl *TCPLog) Handle(txRx int8, cnt []byte, cntLen int64, ln *PktTCPHdr, k *PMeta, scale int) (pktState int8) {
	trackerRes := tcpl.classifyPacket(txRx, cntLen, ln)
	chunk := tcpl.GetPktChunk(true, trackerRes.Gap)
	chunk.markMessageDirty()
	if enableNetlog {
		lnCpy := packetTCPHeader{TS: ln.TS, TCPPayloadSize: int64(ln.TCPPayloadSize),
			Seq: ln.Seq, AckSeq: ln.AckSeq, Win: ln.Win, Flags: ln.Flags, TXRX: txRx}
		switch txRx {
		case directionRX:
			lnCpy.DstMAC = chunk.macIndex(ln.DstMAC)
			lnCpy.SrcMAC = chunk.macIndex(ln.SrcMAC)

			lnCpy.Seq, lnCpy.AckSeq, chunk.RxSeqPos, chunk.TxSeqPos,
				chunk.setFlag[1], chunk.setFlag[0] = calSeqOffset(
				lnCpy.Seq, lnCpy.AckSeq, chunk.RxSeqPos, chunk.TxSeqPos,
				chunk.setFlag[1], chunk.setFlag[0], lnCpy.Flags)
		case directionTX:
			lnCpy.SrcMAC = chunk.macIndex(ln.SrcMAC)
			lnCpy.DstMAC = chunk.macIndex(ln.DstMAC)

			lnCpy.Seq, lnCpy.AckSeq, chunk.TxSeqPos, chunk.RxSeqPos,
				chunk.setFlag[0], chunk.setFlag[1] = calSeqOffset(
				lnCpy.Seq, lnCpy.AckSeq, chunk.TxSeqPos, chunk.RxSeqPos,
				chunk.setFlag[0], chunk.setFlag[1], lnCpy.Flags)
		}
		if chunk.TimePos == 0 {
			// chunk.TimePos = lnCpy.TS - 1
			chunk.TimePos = lnCpy.TS
		}
		lnCpy.TS -= chunk.TimePos
		chunk.TCPSreries = append(chunk.TCPSreries, lnCpy)
	}

	if trackerRes.Retransmit {
		pktState = 1
	}

	if pktState == 1 {
		if txRx == directionRX {
			chunk.RetransmitsRx++
			tcpl.metric.Retransmits++
		} else if txRx == directionTX {
			chunk.RetransmitsTx++
			tcpl.metric.Retransmits++
		}
	}
	if txRx == directionRX {
		tcpl.metric.BytesRead += int64(trackerRes.NewBytes)
	} else if txRx == directionTX {
		tcpl.metric.BytesWritten += int64(trackerRes.NewBytes)
	}

	switch txRx {
	case directionTX:
		if cntLen > 0 || ln.Flags.HasFlag(TCPSYN) || ln.Flags.HasFlag(TCPFIN) {
			end := ln.Seq + uint32(cntLen)
			if ln.Flags.HasFlag(TCPSYN) {
				end++
			}
			if ln.Flags.HasFlag(TCPFIN) {
				end++
			}
			if trackerRes.Retransmit && tcpl.rtt.pending {
				tcpl.rtt.ambiguous = true
			}
			tcpl.rtt.cal(txRx, end, ln.TS)
		}

		chunk.recSeqRange(ln.Seq, ln.AckSeq, true, ln.Flags)
		chunk.TXPacket++
		if cntLen > 0 {
			chunk.TxBytes += int(cntLen)
		}
	case directionRX:
		if ln.Flags.HasFlag(TCPACK) {
			tcpl.rtt.cal(txRx, ln.AckSeq, ln.TS)
		}
		chunk.recSeqRange(ln.Seq, ln.AckSeq, false, ln.Flags)
		chunk.RXPacket++
		if cntLen > 0 {
			chunk.RxBytes += int(cntLen)
		}
	}

	if ln.Flags.HasFlag(TCPSYN) {
		chunk.chunkKind |= chunkKindSYN
		if tcpl.tcpState >= TCPEstablished && tcpl.matchesHandshake(txRx, ln) {
			return pktState
		}

		if scale > 0 {
			switch txRx {
			case directionTX:
				tcpl.txWinScale = scale
			case directionRX:
				tcpl.rxWinScale = scale
			}
		}

		if ln.Flags.HasFlag(TCPACK) {
			tcpl.synAckSeq = ln.Seq
			tcpl.synfinTS[1] = ln.TS
			if tcpl.synfinTS[0] == 0 {
				tcpl.synSeq = ln.AckSeq - 1
				tcpl.synfinTS[0] = ln.TS
				tcpl.synDirection = directionTX
				if txRx == directionTX {
					tcpl.synDirection = directionRX
				}
			}

			if txRx == directionTX && tcpl.tcpState == TCPSYNRcvd {
				tcpl.RetransmitsSYN++
			}

			tcpl.tcpState = TCPSYNRcvd
		} else {
			if tcpl.tcpState == TCPSYNRcvd && tcpl.synSeq == ln.Seq {
				tcpl.synfinTS[0] = min(tcpl.synfinTS[0], ln.TS)
				return pktState
			}
			tcpl.synSeq = ln.Seq
			tcpl.synDirection = txRx
			if tcpl.synfinTS[0] == 0 {
				tcpl.synfinTS[0] = ln.TS
			}
			if txRx == directionTX && tcpl.tcpState == TCPSYNSend {
				tcpl.RetransmitsSYN++
			}
			tcpl.tcpState = TCPSYNSend
		}
		return
	}

	// scale win
	switch txRx {
	case directionRX:
		if tcpl.rxWinScale > 0 {
			ln.Win <<= tcpl.rxWinScale
		}
	case directionTX:
		if tcpl.txWinScale > 0 {
			ln.Win <<= tcpl.txWinScale
		}
	}

	if ln.Flags.HasFlag(TCPRST) { // maybe after 4whs
		chunk.chunkKind |= chunkKindFINRST
		tcpl.rstPkt = true

		if tcpl.synfinTS[3] == 0 {
			tcpl.synfinTS[3] = ln.TS
		}

		switch txRx {
		case directionRX:
			chunk.RSTRx++
		case directionTX:
			chunk.RSTTx++
		}

		tcpl.tcpState = TCPClose
		return
	}

	if tcpl.tcpState == TCPSYNRcvd {
		if ln.Flags.HasFlag(TCPACK) {
			tcpl.synfinTS[1] = ln.TS
			tcpl.tcpState = TCPEstablished
			tcpl.metric.recEstab = true
		}
		return
	}

	// maybe start after tcp 3whs
	if tcpl.tcpState == TCPUnknownStatus {
		tcpl.tcpState = TCPEstablished
	}

	tcpstatus := tcpl.tcpState

	if ln.Flags.HasFlag(TCPFIN) {
		chunk.chunkKind |= chunkKindFINRST

		if tcpstatus == TCPEstablished {
			tcpl.synfinTS[2] = ln.TS
			tcpl.tcpState = TCPFINWait1
			goto fin
		}

		if tcpstatus == TCPFINWait1 {
			tcpl.synfinTS[3] = ln.TS
			tcpl.tcpState = TCPLastAck
			goto fin
		}

		if tcpstatus == TCPFINWait2 || tcpstatus == TCPCloseWait { // fin; ack; fin ^; ack
			tcpl.synfinTS[3] = ln.TS
			tcpl.tcpState = TCPLastAck
			goto fin
		}

	fin:
		return
	}

	if ln.Flags.HasFlag(TCPACK) {
		switch tcpstatus { //nolint:exhaustive
		case TCPFINWait1:
			tcpl.synfinTS[3] = ln.TS
			tcpl.tcpState = TCPFINWait2 // or close_wait
		case TCPLastAck:
			tcpl.synfinTS[3] = ln.TS
			tcpl.tcpState = TCPTimeWait
		}
	}
	return pktState
}

func (tcpl *TCPLog) Closed() bool {
	return tcpl.tcpState == TCPClose || tcpl.tcpState == TCPTimeWait
}

// Packet/protocol roles belong to this TCP generation. A weaker inference must
// never replace handshake evidence; listener snapshots are not latched here.
func (l *TCPLog) observeRole(direction conndirection, source netrole.Source) {
	if direction == directionUnknown || source < l.roleSource {
		return
	}
	l.direction, l.roleSource = direction, source
}
