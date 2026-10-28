//go:build linux

package netflow

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"unsafe"

	"github.com/cilium/ebpf"
	"golang.org/x/sys/unix"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
)

// Tracing BPF can be suppressed during concurrent softirq activity. Native
// perf lifecycle records remain independent of application/map BPF programs.
func tcpLifecycleStateTracepoint(readFormat func(string, string) []byte, pointerSize int) (string, string) {
	if !validSocketTraceFormat(readFormat("tcp", "tcp_destroy_sock"), false, pointerSize) {
		return "", ""
	}
	for _, candidate := range [][2]string{{"sock", "inet_sock_set_state"}, {"tcp", "tcp_set_state"}} {
		format := readFormat(candidate[0], candidate[1])
		if validSocketTraceFormat(format, true, pointerSize) && (candidate[0] != "sock" || traceProtocolOffset(format) > 0) {
			return candidate[0], candidate[1]
		}
	}
	return "", ""
}
func rawTCPLifecycle(readFormat func(string, string) []byte, pointerSize int) bool {
	_, event := tcpLifecycleStateTracepoint(readFormat, pointerSize)
	return event != ""
}

type tcpTraceEvent struct {
	Socket, Time uint64
	State        uint32
	OldState     uint32
	Destroy      bool
}
type tcpTraceGeneration struct {
	Key flowKey
	End uint64
}

type tcpTraceEvidence struct {
	Birth  uint64
	Events []tcpTraceEvent
}
type tcpTraceSource struct {
	stateTracepoint string
	traceIDs        [2]uint64
	pages           int
	protocolOffset  int
	lossAt          uint64
	lost            uint64
	records         uint64
	readErrors      uint64
	rings           []*nativePerfRing
	sockets         *ebpf.Map
	maxEntries      uint32
	cutoff          uint64
	stopped         bool
	history         map[flowKey]tcpTraceEvidence
	pending         []tcpTraceEvent
	generations     map[uint64][]tcpTraceGeneration
	snapshots       []tcpTraceSnapshot
}
type nativePerfRing struct {
	fd             int
	cpu            int
	memory         []byte
	destroy        bool
	pointerSize    int
	protocolOffset int
	enabled        uint64
	checked        bool
	scratch        []byte
	retired        bool
}

func newTCPTraceSource(sockets *ebpf.Map) (*tcpTraceSource, error) {
	group, stateEvent := tcpLifecycleStateTracepoint(socketTraceFormat, strconv.IntSize/8)
	if stateEvent == "" {
		return nil, nil
	}
	cpus, err := onlineTraceCPUs()
	if err != nil {
		return nil, err
	}
	possible, err := bpfutil.PossibleCPUCount()
	if err != nil {
		return nil, err
	}
	pages, err := tcpTraceRingPages(possible, os.Getpagesize())
	if err != nil {
		return nil, err
	}
	source := &tcpTraceSource{stateTracepoint: group + ":" + stateEvent, sockets: sockets, maxEntries: sockets.MaxEntries(), history: map[flowKey]tcpTraceEvidence{}, pages: pages}
	for trace, location := range [][2]string{{group, stateEvent}, {"tcp", "tcp_destroy_sock"}} {
		group, event := location[0], location[1]
		data, err := bpfutil.ReadFileLimit("/sys/kernel/tracing/events/"+group+"/"+event+"/id", 128)
		if err != nil {
			data, err = bpfutil.ReadFileLimit("/sys/kernel/debug/tracing/events/"+group+"/"+event+"/id", 128)
		}
		if err != nil {
			source.closeRings()
			return nil, err
		}
		id, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
		if err != nil {
			source.closeRings()
			return nil, err
		}
		source.traceIDs[trace] = id
		if group == "sock" {
			source.protocolOffset = traceProtocolOffset(socketTraceFormat(group, event))
		}
	}
	if err := source.addCPUs(cpus, openNativePerfRing); err != nil {
		source.closeRings()
		return nil, err
	}
	exporter.AddPerfLost(componentID, "tcp_lifecycle", 0)
	l.Info("TCP lifecycle: native perf tracepoints with timestamp and generation validation")
	return source, nil
}

// Include both data and metadata pages, even for initially offline CPUs.
func tcpTraceRingPages(possible, pageSize int) (int, error) {
	const budget = 16 << 20
	if possible < 1 || pageSize < 1 || possible > budget/pageSize/4 {
		return 0, errors.New("TCP lifecycle CPU topology exceeds the 16 MiB ring budget")
	}
	pages := 1
	for (pages*2+1)*pageSize*possible*2 <= budget {
		pages *= 2
	}
	return pages, nil
}

// A CPU's state/destroy pair is published only after both listeners open.
func (source *tcpTraceSource) addCPUs(cpus []int, open func(uint64, int, int, bool) (*nativePerfRing, error)) error {
	covered := map[int]bool{}
	for _, ring := range source.rings {
		if !ring.retired {
			covered[ring.cpu] = true
		}
	}
	for _, cpu := range cpus {
		if covered[cpu] {
			continue
		}
		state, err := open(source.traceIDs[0], cpu, source.pages, false)
		if err != nil {
			return err
		}
		destroy, err := open(source.traceIDs[1], cpu, source.pages, true)
		if err != nil {
			state.close()
			return err
		}
		state.protocolOffset = source.protocolOffset
		source.rings = append(source.rings, state, destroy)
		covered[cpu] = true
	}
	return nil
}

func (source *tcpTraceSource) refreshCPUs() {
	if source.stopped || source.pages == 0 {
		return
	}
	previous := len(source.rings)
	retiredCPUs := map[int]bool{}
	for _, ring := range source.rings {
		if ring.retired {
			continue
		}
		detached, err := ring.detached()
		if err != nil {
			source.readErrors++
			source.lossAt = monotonicNS()
			exporter.IncPerfReadError(componentID, "tcp_lifecycle")
			l.Warn(err)
			detached = true
		}
		if detached {
			ring.retired = true
			retiredCPUs[ring.cpu] = true
			source.lossAt = monotonicNS()
		}
	}
	for _, ring := range source.rings {
		if retiredCPUs[ring.cpu] {
			ring.retired = true
		}
	}
	cpus, err := onlineTraceCPUs()
	if err == nil {
		err = source.addCPUs(cpus, openNativePerfRing)
	}
	if len(source.rings) != previous {
		source.lossAt = monotonicNS()
	}
	if err != nil {
		source.lossAt = monotonicNS()
		source.readErrors++
		exporter.IncBPFEventDrop(componentID, "tcp_lifecycle", "cpu_coverage")
		l.Warnf("refresh TCP lifecycle CPUs: %v", err)
	}
	covered := map[int]bool{}
	for _, ring := range source.rings {
		if !ring.retired {
			covered[ring.cpu] = true
		}
	}
	var listening []int
	for _, cpu := range cpus {
		if covered[cpu] {
			listening = append(listening, cpu)
		}
	}
	diagnosticCache.Lock()
	diagnosticCache.State.Health.TCPLifecycleCPUs = listening
	diagnosticCache.State.Health.TCPLifecycleCoverageComplete = err == nil
	diagnosticCache.Unlock()
}

func onlineTraceCPUs() ([]int, error) {
	data, err := bpfutil.ReadFileLimit("/sys/devices/system/cpu/online", 64<<10)
	if err != nil {
		return nil, err
	}
	var cpus []int
	for _, part := range strings.Split(strings.TrimSpace(string(data)), ",") {
		limits := strings.Split(part, "-")
		first, err := strconv.Atoi(limits[0])
		if err != nil || first < 0 {
			return nil, fmt.Errorf("invalid online CPU %q", part)
		}
		last := first
		if len(limits) == 2 {
			last, err = strconv.Atoi(limits[1])
		}
		if err != nil || len(limits) > 2 || last < first || last-first > 4096 {
			return nil, fmt.Errorf("invalid online CPU range %q", part)
		}
		for cpu := first; cpu <= last; cpu++ {
			cpus = append(cpus, cpu)
		}
	}
	if len(cpus) == 0 {
		return nil, errors.New("no online CPUs for TCP lifecycle")
	}
	return cpus, nil
}
func openNativePerfRing(id uint64, cpu, pages int, destroy bool) (*nativePerfRing, error) {
	attr := unix.PerfEventAttr{Type: unix.PERF_TYPE_TRACEPOINT, Size: uint32(unsafe.Sizeof(unix.PerfEventAttr{})), Config: id,
		Sample_type: unix.PERF_SAMPLE_TIME | unix.PERF_SAMPLE_RAW, Read_format: unix.PERF_FORMAT_TOTAL_TIME_ENABLED, Sample: 1, Wakeup: uint32(pages * os.Getpagesize() / 2), Clockid: unix.CLOCK_MONOTONIC, Bits: unix.PerfBitDisabled | unix.PerfBitUseClockID | unix.PerfBitWatermark}
	fd, err := unix.PerfEventOpen(&attr, -1, cpu, -1, unix.PERF_FLAG_FD_CLOEXEC)
	if err != nil {
		return nil, fmt.Errorf("TCP tracepoint CPU %d: %w", cpu, err)
	}
	memory, err := unix.Mmap(fd, 0, (pages+1)*os.Getpagesize(), unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
	if err != nil {
		if closeErr := unix.Close(fd); closeErr != nil {
			l.Warn(closeErr)
		}
		return nil, err
	}
	ring := &nativePerfRing{fd: fd, cpu: cpu, memory: memory, destroy: destroy, pointerSize: strconv.IntSize / 8}
	if err := unix.IoctlSetInt(fd, unix.PERF_EVENT_IOC_ENABLE, 0); err != nil {
		ring.close()
		return nil, err
	}
	return ring, nil
}

// An unplugged event stays OFF after replug, even if sysfs already says online.
func (ring *nativePerfRing) detached() (bool, error) {
	var value [16]byte
	n, err := unix.Read(ring.fd, value[:])
	if err != nil {
		return false, fmt.Errorf("read TCP perf enabled time: %w", err)
	}
	if n != len(value) {
		return false, fmt.Errorf("short TCP perf enabled time: %d", n)
	}
	enabled := binary.LittleEndian.Uint64(value[8:])
	detached := ring.checked && enabled == ring.enabled
	ring.enabled, ring.checked = enabled, true
	return detached, nil
}

func (ring *nativePerfRing) close() {
	if err := unix.Close(ring.fd); err != nil {
		l.Warn(err)
	}
	if err := unix.Munmap(ring.memory); err != nil {
		l.Warn(err)
	}
	ring.memory = nil
}
func (source *tcpTraceSource) closeRings() {
	for _, ring := range source.rings {
		ring.close()
	}
	source.rings = nil
}

// Stop preserves mapped records for the collector's last recovery scan.
func (source *tcpTraceSource) Stop() {
	if source == nil || source.stopped {
		return
	}
	for _, ring := range source.rings {
		if err := unix.IoctlSetInt(ring.fd, unix.PERF_EVENT_IOC_DISABLE, 0); err != nil {
			l.Warn(err)
		}
	}
	source.stopped = true
}
func (source *tcpTraceSource) Close() {
	if source == nil {
		return
	}
	source.Stop()
	source.closeRings()
}
func (source *tcpTraceSource) readRings(cutoff uint64) []tcpTraceEvent {
	var pending []tcpTraceEvent
	active := source.rings[:0]
	for _, ring := range source.rings {
		boundary := cutoff
		if ring.retired {
			boundary = 0
		}
		events, lost, err := ring.read(boundary)
		source.lost += lost
		source.records += uint64(len(events))
		if lost != 0 || err != nil {
			source.lossAt = monotonicNS()
		}
		if lost > 0 {
			exporter.AddPerfLost(componentID, "tcp_lifecycle", lost)
			exporter.AddBPFEventDrop(componentID, "tcp_lifecycle", "perf_lost", lost)
		}
		if err != nil {
			source.readErrors++
			exporter.IncPerfReadError(componentID, "tcp_lifecycle")
			exporter.IncBPFEventDrop(componentID, "tcp_lifecycle", "invalid_record")
			l.Warn(err)
		}
		pending = append(pending, events...)
		if ring.retired {
			ring.close()
		} else {
			active = append(active, ring)
		}
	}
	for i := len(active); i < len(source.rings); i++ {
		source.rings[i] = nil
	}
	source.rings = active
	diagnosticCache.Lock()
	diagnosticCache.State.Health.TCPLifecycleLost = source.lost
	diagnosticCache.State.Health.TCPLifecycleRecords = source.records
	diagnosticCache.State.Health.TCPLifecycleReadErrors = source.readErrors
	diagnosticCache.Unlock()
	return pending
}

// perf_event_mmap_page fixes these control fields at byte 1024. Acquire the
// published head and release tail only after decoding each complete record.
func (ring *nativePerfRing) read(cutoff uint64) ([]tcpTraceEvent, uint64, error) {
	published := atomic.LoadUint32((*uint32)(unsafe.Pointer(&ring.memory[1024])))
	tailPtr := (*uint64)(unsafe.Pointer(&ring.memory[1032]))
	tail := atomic.LoadUint64(tailPtr)
	// Native i386 perf uses unsigned long positions in a uint64 field. The
	// non-overwriting ring is bounded below 4 GiB, so its low-word delta also
	// works on 64-bit kernels and extends native 32-bit counter wraps.
	head := tail + uint64(published-uint32(tail))
	page := os.Getpagesize()
	data := ring.memory[page:]
	if head-tail > uint64(len(data)) {
		atomic.StoreUint64(tailPtr, head)
		return nil, 0, errors.New("TCP tracepoint ring overrun; lost count unknown")
	}
	var events []tcpTraceEvent
	var lost uint64
	for tail < head {
		header := ring.recordBytes(data, tail, 8)
		size := int(binary.LittleEndian.Uint16(header[6:8]))
		if size < 8 || uint64(size) > head-tail || size > len(data) {
			atomic.StoreUint64(tailPtr, head)
			return events, lost, errors.New("invalid TCP perf record length")
		}
		record := ring.recordBytes(data, tail, size)
		switch binary.LittleEndian.Uint32(record[:4]) {
		case unix.PERF_RECORD_LOST:
			if size < 24 {
				atomic.StoreUint64(tailPtr, tail+uint64(size))
				return events, lost, errors.New("short TCP lost record")
			}
			lost += binary.LittleEndian.Uint64(record[16:24])
		case unix.PERF_RECORD_SAMPLE:
			event, err := decodeTCPTraceRecord(record, ring.destroy, ring.pointerSize)
			if err != nil {
				atomic.StoreUint64(tailPtr, tail+uint64(size))
				return events, lost, err
			}
			if cutoff != 0 && event.Time > cutoff {
				atomic.StoreUint64(tailPtr, tail)
				return events, lost, nil
			}
			if ring.protocolOffset > 0 {
				end := 20 + ring.protocolOffset + 2
				if end > 20+int(binary.LittleEndian.Uint32(record[16:20])) {
					atomic.StoreUint64(tailPtr, tail+uint64(size))
					return events, lost, errors.New("short TCP protocol field")
				}
				if binary.LittleEndian.Uint16(record[end-2:end]) != unix.IPPROTO_TCP {
					tail += uint64(size)
					continue
				}
			}
			events = append(events, event)
		}
		tail += uint64(size)
	}
	atomic.StoreUint64(tailPtr, tail)
	return events, lost, nil
}
func (ring *nativePerfRing) recordBytes(data []byte, offset uint64, size int) []byte {
	start := int(offset % uint64(len(data)))
	if start+size <= len(data) {
		return data[start : start+size]
	}
	if cap(ring.scratch) < size {
		ring.scratch = make([]byte, size)
	}
	record := ring.scratch[:size]
	copied := copy(record, data[start:])
	copy(record[copied:], data[:size-copied])
	return record
}

func decodeTCPTraceRecord(record []byte, destroy bool, pointerSize int) (tcpTraceEvent, error) {
	var event tcpTraceEvent
	if pointerSize != 4 && pointerSize != 8 {
		return event, errors.New("invalid TCP tracepoint pointer size")
	}
	if len(record) < 20 {
		return event, errors.New("short TCP perf sample")
	}
	rawSize := int(binary.LittleEndian.Uint32(record[16:20]))
	if rawSize > len(record)-20 || rawSize < 8+pointerSize || (!destroy && rawSize < 16+pointerSize) {
		return event, errors.New("short TCP tracepoint payload")
	}
	raw := record[20 : 20+rawSize]
	event.Time = binary.LittleEndian.Uint64(record[8:16])
	event.Destroy = destroy
	if pointerSize == 4 {
		event.Socket = uint64(binary.LittleEndian.Uint32(raw[8:12]))
	} else {
		event.Socket = binary.LittleEndian.Uint64(raw[8:16])
	}
	if !destroy {
		event.OldState = binary.LittleEndian.Uint32(raw[8+pointerSize : 12+pointerSize])
		event.State = binary.LittleEndian.Uint32(raw[12+pointerSize : 16+pointerSize])
	}
	return event, nil
}

type tcpTraceSnapshot struct {
	Key flowKey
	Raw flowSnapshot
}

// Pending records survive a failed authoritative scan. Do not consume more
// rings until that bounded batch can be associated with all socket generations.
func (source *tcpTraceSource) beginDrain() {
	if source == nil {
		return
	}
	source.refreshCPUs()
	if len(source.pending) == 0 {
		source.cutoff = monotonicNS()
		source.pending = source.readRings(source.cutoff)
		sort.SliceStable(source.pending, func(i, j int) bool { return source.pending[i].Time < source.pending[j].Time })
	}
	if len(source.pending) == 0 {
		return
	}
	source.generations = make(map[uint64][]tcpTraceGeneration)
	for _, event := range source.pending {
		source.generations[event.Socket] = nil
	}
}
func (source *tcpTraceSource) trackIdentity(key flowKey) {
	if source == nil || !ConnProtocolIsTCP(key.Conn.meta) {
		return
	}
	keys, wanted := source.generations[key.Socket]
	if !wanted {
		return
	}
	for _, generation := range keys {
		if generation.Key == key {
			return
		}
	}
	end := uint64(0)
	for _, event := range source.history[key].Events {
		if event.Destroy && (end == 0 || event.Time < end) {
			end = event.Time
		}
	}
	source.generations[key.Socket] = append(keys, tcpTraceGeneration{Key: key, End: end})
}
func (source *tcpTraceSource) deferSnapshot(key flowKey, raw flowSnapshot) bool {
	if source == nil {
		return false
	}
	if _, wanted := source.generations[key.Socket]; !wanted {
		return false
	}
	source.trackIdentity(key)
	keys := source.generations[key.Socket]
	for i := range keys {
		if keys[i].Key == key && raw.Destroy != 0 && (keys[i].End == 0 || raw.Destroy < keys[i].End) {
			keys[i].End = raw.Destroy
		}
	}
	source.snapshots = append(source.snapshots, tcpTraceSnapshot{Key: key, Raw: raw})
	return true
}
func (source *tcpTraceSource) finishDrain(visit func(flowKey, flowSnapshot) error) error {
	if source == nil {
		return nil
	}
	for ptr, keys := range source.generations {
		sort.Slice(keys, func(i, j int) bool { return keys[i].Key.Birth < keys[j].Key.Birth })
		source.generations[ptr] = keys
	}
	for _, event := range source.pending {
		source.observeEvent(source.generations[event.Socket], event)
	}
	// Evidence already belongs to history, including when projection admission
	// fails. Replaying the perf batch would duplicate transitions.
	source.pending = nil
	for _, snapshot := range source.snapshots {
		if err := visit(snapshot.Key, snapshot.Raw); err != nil {
			return err
		}
	}
	return nil
}
func (source *tcpTraceSource) releaseSnapshots() {
	if source == nil {
		return
	}
	used := len(source.snapshots)
	clear(source.snapshots)
	if cap(source.snapshots) > 4*used+1024 {
		source.snapshots = nil
	} else {
		source.snapshots = source.snapshots[:0]
	}
	source.generations = nil
}

func (source *tcpTraceSource) observeEvent(keys []tcpTraceGeneration, event tcpTraceEvent) {
	key, ok := traceGeneration(keys, event.Time)
	if !ok {
		return
	}
	birth := key.Birth
	id := key
	evidence := source.history[id]
	if len(source.history) >= int(source.maxEntries) && evidence.Birth == 0 {
		source.lossAt = max(source.lossAt, event.Time)
		exporter.IncBPFEventDrop(componentID, "tcp_lifecycle", "state_full")
		return
	}
	evidence.Birth = birth
	// TCP has twelve states. Repeated transitions do not consume unbounded memory.
	if len(evidence.Events) >= 32 {
		exporter.IncBPFEventDrop(componentID, "tcp_lifecycle", "transitions_full")
		if !event.Destroy {
			source.lossAt = max(source.lossAt, event.Time)
			return
		}
		// Destruction still permits reclamation after diagnostic overflow.
		evidence.Events = evidence.Events[:31]
	}
	evidence.Events = append(evidence.Events, event)
	sort.SliceStable(evidence.Events, func(i, j int) bool { return evidence.Events[i].Time < evidence.Events[j].Time })
	source.history[id] = evidence
	if event.Destroy {
		// Later untracked sockets at the same address must not add their
		// establishment or errno evidence to this completed generation.
		for i := range keys {
			if keys[i].Key.Birth == birth && (keys[i].End == 0 || event.Time < keys[i].End) {
				keys[i].End = event.Time
			}
		}
	}
}

func traceGeneration(keys []tcpTraceGeneration, stamp uint64) (flowKey, bool) {
	index := sort.Search(len(keys), func(i int) bool { return keys[i].Key.Birth > stamp }) - 1
	if index < 0 || (keys[index].End != 0 && stamp > keys[index].End) {
		return flowKey{}, false
	}
	return keys[index].Key, true
}

func (source *tcpTraceSource) merge(key flowKey, raw flowSnapshot) flowSnapshot {
	if source == nil {
		return raw
	}
	if source.cutoff != 0 && raw.Destroy > source.cutoff {
		// BPF can notice address reuse during this scan. Its final marker must
		// wait for lifecycle records through that same timestamp.
		raw.Lifecycle &^= 2
		raw.Destroy = 0
	}
	evidence := source.history[key]
	for _, event := range evidence.Events {
		if event.Destroy {
			raw.Lifecycle |= 3
			raw.Destroy = event.Time
			continue
		}
		state := event.State
		if state < 1 || state > 12 {
			continue
		}
		previous := raw.TCP.state_transitions
		raw.TCP.state_transitions |= uint16(1) << state
		if state == TCP_ESTABLISHED {
			raw.Stats.flags |= connFlagEstablishedEvent
		}
		if previous&(uint16(1)<<state) == 0 {
			switch state {
			case 8:
				raw.TCP.close_wait++
			case 9:
				raw.TCP.last_ack++
			case 6:
				raw.TCP.time_wait++
			case 7:
				if raw.TCP.connect_failures == 0 && (event.OldState == TCP_SYN_SENT || event.OldState == TCP_SYN_RECV) {
					raw.TCP.connect_failures = 1
				}
			}
		}
		d := &raw.Diagnostics
		if state == 1 && raw.Stats.direction == ConnDirectionOutgoing && d.Established == 0 {
			d.Established = event.Time
		}
		if state == 8 && d.CloseWaitStart == 0 {
			d.CloseWaitStart = event.Time
		}
		if state != 8 && d.CloseWaitStart != 0 && event.Time > d.CloseWaitStart && d.CloseWaitEnd == 0 {
			d.CloseWaitEnd = event.Time
		}
		if event.Time >= d.StateChanged {
			d.State = state
			d.StateChanged = event.Time
		}
	}
	return raw
}
func (source *tcpTraceSource) retire(key flowKey) {
	if source == nil || key.Conn.meta&ConnL4Mask != ConnL4TCP {
		return
	}
	delete(source.history, key)
	// Pointer-only identities belong to kernel allocation hooks. A userspace
	// lookup followed by delete cannot conditionally remove a generation.
}
