//go:build linux

package l7flow

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"net"

	"github.com/google/gopacket/afpacket"
	"github.com/google/gopacket/layers"
	"github.com/vishvananda/netns"
	"golang.org/x/net/bpf"
	"golang.org/x/sys/unix"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/procwatch"
)

const (
	payloadNamespaceLimit = 32
	payloadRingBlockSize  = 256 << 10
	payloadRingBlocks     = 32
)

type payloadListener struct {
	seen   time.Time
	stop   context.CancelFunc
	handle *afpacket.TPacket
}

type payloadCapture struct {
	cache      *payloadCache
	ctx        context.Context
	stop       context.CancelFunc
	mu         sync.Mutex
	listeners  map[uint32]*payloadListener
	namespaces *procwatch.NamespaceCatalog
	scanner    sync.WaitGroup
	readers    sync.WaitGroup
	active     atomic.Int64
}

func newPayloadCapture() *payloadCapture {
	ctx, cancel := context.WithCancel(context.Background())
	return &payloadCapture{cache: newPayloadCache(), ctx: ctx, stop: cancel,
		listeners: make(map[uint32]*payloadListener), namespaces: procwatch.SharedNamespaceCatalog()}
}

func (c *payloadCapture) start() {
	c.syncNamespaces()
	c.scanner.Add(1)
	go func() {
		defer c.scanner.Done()
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-c.ctx.Done():
				return
			case now := <-ticker.C:
				c.cache.expire(now)
				c.syncNamespaces()
			}
		}
	}()
}

func (c *payloadCapture) close() {
	c.stop()
	c.scanner.Wait()
	c.readers.Wait()
	exporter.ObserveL7PayloadNamespaces(0)
}

func (c *payloadCapture) syncNamespaces() {
	namespaces, err := c.namespaces.Namespaces()
	if err != nil {
		exporter.IncBPFEventDrop("l7flow", "payload_capture", "namespace_scan")
		log.Debugf("L7 payload namespaces: %v", err)
		return
	}
	paths := make(map[uint32]string, len(namespaces))
	for _, ns := range namespaces {
		paths[ns.ID] = ns.Path
	}
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	for ns, listener := range c.listeners {
		if _, ok := paths[ns]; ok {
			listener.seen = now
		} else if now.Sub(listener.seen) >= 3*time.Second {
			listener.stop()
			delete(c.listeners, ns)
			c.cache.resetNamespace(ns, "namespace_removed")
		}
	}
	for _, namespace := range namespaces {
		ns, path := namespace.ID, namespace.Path
		if c.ctx.Err() != nil {
			break
		}
		if _, ok := c.listeners[ns]; ok {
			continue
		}
		if c.active.Load() >= payloadNamespaceLimit {
			exporter.IncBPFEventDrop("l7flow", "payload_capture", "namespace_limit")
			break
		}
		h, err := openPayloadSocket(path, ns)
		if err != nil {
			exporter.IncBPFEventDrop("l7flow", "payload_capture", "namespace_open")
			log.Debugf("L7 payload namespace=%d: %v", ns, err)
			continue
		}
		ctx, cancel := context.WithCancel(c.ctx)
		listener := &payloadListener{stop: cancel, handle: h, seen: now}
		c.listeners[ns] = listener
		c.active.Add(1)
		c.readers.Add(1)
		go c.readPackets(ctx, ns, listener)
	}
	exporter.ObserveL7PayloadNamespaces(len(c.listeners))
}

// The dedicated thread is retired if restoring its namespace fails; it must
// never return to the Go scheduler still inside a container's namespace.
func openPayloadSocket(path string, expected uint32) (*afpacket.TPacket, error) {
	var handle *afpacket.TPacket
	var result error
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread()
		previous, err := netns.Get()
		if err != nil {
			result = err
			runtime.UnlockOSThread()
			return
		}
		defer previous.Close() //nolint:errcheck
		target, err := netns.GetFromPath(path)
		if err != nil {
			result = err
			runtime.UnlockOSThread()
			return
		}
		defer target.Close() //nolint:errcheck
		var stat unix.Stat_t
		if err := unix.Fstat(int(target), &stat); err != nil || uint32(stat.Ino) != expected {
			result = fmt.Errorf("namespace identity changed: %v", err)
			runtime.UnlockOSThread()
			return
		}
		switched := !target.Equal(previous)
		if switched {
			if err := netns.Set(target); err != nil {
				result = err
				runtime.UnlockOSThread()
				return
			}
		}
		handle, result = newPayloadSocket()
		if switched {
			if err := netns.Set(previous); err != nil {
				if handle != nil {
					handle.Close()
					handle = nil
				}
				result = fmt.Errorf("restore payload namespace: %w", err)
				return
			}
		}
		runtime.UnlockOSThread()
	}()
	<-done
	return handle, result
}

func newPayloadSocket() (*afpacket.TPacket, error) {
	// Small retired blocks need enough slots to tolerate scheduler/GC pauses,
	// even when traffic does not fill their byte capacity. Require V3 so the
	// ring packs variable-size packets instead of wasting one 128 KiB frame.
	h, err := afpacket.NewTPacket(afpacket.TPacketVersion3,
		afpacket.OptFrameSize(128<<10), afpacket.OptBlockSize(payloadRingBlockSize),
		afpacket.OptNumBlocks(payloadRingBlocks), afpacket.OptBlockTimeout(50*time.Millisecond), afpacket.OptPollTimeout(100*time.Millisecond))
	if err != nil {
		return nil, err
	}
	interfaces, err := net.Interfaces()
	if err != nil {
		h.Close()
		return nil, err
	}
	var loopbacks []int
	for _, iface := range interfaces {
		if iface.Flags&net.FlagLoopback != 0 {
			loopbacks = append(loopbacks, iface.Index)
		}
	}
	filter, err := payloadSocketFilter(loopbacks)
	if err == nil {
		err = h.SetBPF(filter)
	}
	if err != nil {
		h.Close()
		return nil, err
	}
	return h, nil
}

func (c *payloadCapture) readPackets(ctx context.Context, ns uint32, listener *payloadListener) {
	defer c.readers.Done()
	defer c.active.Add(-1)
	defer listener.handle.Close()
	var packets, drops, freezes uint64
	lastStats := time.Now()
	reportStats := func() {
		_, stats, err := listener.handle.SocketStats()
		if err != nil {
			exporter.IncBPFEventDrop("l7flow", "payload_capture", "stats_error")
			return
		}
		p, d, f := uint64(stats.Packets()), uint64(stats.Drops()), uint64(stats.QueueFreezes())
		exporter.AddTPacketStats("l7flow_payload", p-packets, d-drops, f-freezes)
		if d > drops {
			log.Warnf("L7 payload capture namespace=%d packets=%d drops=%d freezes=%d interval=%s",
				ns, p-packets, d-drops, f-freezes, time.Since(lastStats))
			c.cache.resetNamespace(ns, "packet_loss")
		}
		packets, drops, freezes = p, d, f
	}
	// Capture final losses before the socket closes, including a short final
	// interval that has not reached the periodic statistics tick.
	defer reportStats()
	defer c.drainPackets(ns, listener)
	for ctx.Err() == nil {
		data, _, err := listener.handle.ZeroCopyReadPacketData()
		if time.Since(lastStats) >= time.Second {
			reportStats()
			lastStats = time.Now()
		}
		if err != nil {
			if errors.Is(err, afpacket.ErrTimeout) {
				continue
			}
			exporter.IncBPFEventDrop("l7flow", "payload_capture", "read_error")
			break
		}
		c.consumePacket(ns, data)
	}
	c.mu.Lock()
	if c.listeners[ns] == listener {
		delete(c.listeners, ns)
		if c.ctx.Err() == nil {
			c.cache.resetNamespace(ns, "listener_closed")
		}
	}
	c.mu.Unlock()
}

// Producers have already detached. Stop new packet admissions, then retire
// and drain queued V3 blocks before pending I/O is decoded at final flush.
func (c *payloadCapture) drainPackets(ns uint32, listener *payloadListener) {
	if c.ctx.Err() == nil {
		return
	}
	if err := listener.handle.SetBPF([]bpf.RawInstruction{{Op: unix.BPF_RET | unix.BPF_K}}); err != nil {
		c.cache.resetNamespace(ns, "stop_error")
		exporter.IncBPFEventDrop("l7flow", "payload_capture", "stop_error")
		return
	}
	deadline := time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(deadline) {
		data, _, err := listener.handle.ZeroCopyReadPacketData()
		if err != nil {
			if !errors.Is(err, afpacket.ErrTimeout) {
				c.cache.resetNamespace(ns, "read_error")
				exporter.IncBPFEventDrop("l7flow", "payload_capture", "read_error")
			}
			return
		}
		c.consumePacket(ns, data)
	}
	exporter.IncBPFEventDrop("l7flow", "payload_capture", "shutdown_deadline")
}

// Cache age follows the monotonic clock, unaffected by realtime steps. TCP
// bases/ranges identify the bytes, not the packet's wall-clock timestamp.
func (c *payloadCapture) consumePacket(ns uint32, data []byte) {
	var stamp unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &stamp); err != nil {
		c.cache.resetNamespace(ns, "clock_error")
		exporter.IncBPFEventDrop("l7flow", "payload_capture", "clock_error")
		return
	}
	c.consume(ns, uint64(stamp.Nano()), data)
}

func (c *payloadCapture) consume(ns uint32, stamp uint64, data []byte) {
	decoder := payloadDecoders.Get().(*payloadPacketDecoder)
	defer func() { decoder.reset(); payloadDecoders.Put(decoder) }()
	key, tcp, ok := decoder.decode(ns, data)
	if !ok {
		return
	}
	var tcpTime [1]uint32
	timestamps := tcpTime[:0]
	for _, option := range tcp.Options {
		if option.OptionType == layers.TCPOptionKindTimestamps && len(option.OptionData) == 8 {
			tcpTime[0] = binary.BigEndian.Uint32(option.OptionData)
			timestamps = tcpTime[:]
			break
		}
	}
	if c.cache.record(key, tcp.Seq, tcp.SYN, stamp, tcp.Payload, timestamps...) && (tcp.FIN || tcp.RST) {
		c.cache.closeStream(key, tcp.Seq+uint32(len(tcp.Payload)), tcp.RST)
	}
}
