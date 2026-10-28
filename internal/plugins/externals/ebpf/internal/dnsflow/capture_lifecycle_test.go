//go:build linux

package dnsflow

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/gopacket"
	"github.com/google/gopacket/afpacket"
)

type dnsCaptureFixture struct {
	dnsDrainFixture
	readErr error
	onEmpty func()
	closed  chan struct{}
	reads   int
}

func (s *dnsCaptureFixture) ZeroCopyReadPacketData() ([]byte, gopacket.CaptureInfo, error) {
	s.reads++
	if s.readErr != nil {
		return nil, gopacket.CaptureInfo{}, s.readErr
	}
	if len(s.packets) == 0 && s.onEmpty != nil {
		s.onEmpty()
	}
	return s.dnsDrainFixture.ZeroCopyReadPacketData()
}
func (*dnsCaptureFixture) SocketStats() (afpacket.SocketStats, afpacket.SocketStatsV3, error) {
	return afpacket.SocketStats{}, afpacket.SocketStatsV3{}, nil
}
func (s *dnsCaptureFixture) Close() { close(s.closed) }

func TestDNSCaptureReopensAndKeepsPacketHandoff(t *testing.T) {
	tracer := NewDNSFlowTracer()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	failed := &dnsCaptureFixture{readErr: afpacket.ErrPoll, closed: make(chan struct{})}
	restored := &dnsCaptureFixture{
		dnsDrainFixture: dnsDrainFixture{packets: [][]byte{dnsShutdownResponse(t)}},
		onEmpty:         cancel, closed: make(chan struct{}),
	}
	// Counters from a previous socket must not wrap into a new loss burst.
	tracer.lastTPacketStats.drops = 100
	tracer.statsMap.Set(DNSQAKey{TransactionID: 7}, DNSStats{TS: time.Now().Add(-time.Minute)})
	opens := 0
	started := time.Now()
	tracer.readPackets(ctx, failed, func() (dnsCaptureSocket, error) {
		opens++
		if opens == 1 {
			return nil, errors.New("temporarily unavailable")
		}
		return restored, nil
	})
	if failed.reads != 1 || failed.stopped || !captureClosed(failed.closed) || !captureClosed(restored.closed) {
		t.Fatal("failed reader retried or socket ownership leaked")
	}
	if opens != 2 || time.Since(started) < 1900*time.Millisecond {
		t.Fatal("socket reopen retried without a delay", opens, time.Since(started))
	}
	if tracer.lossEpoch.Load() != 1 || len(tracer.pInfoCh) != 1 {
		t.Fatal("recovery lost packet handoff or reused old counters", tracer.lossEpoch.Load(), len(tracer.pInfoCh))
	}
	info := <-tracer.pInfoCh
	defer tracer.releaseDNSPacket(info)
	if !info.QR || info.RCODE != 2 || info.LossEpoch != 1 {
		t.Fatal("restored socket did not deliver DNS response after capture gap", info)
	}
	if len(tracer.checkTimeoutDNSQuery()) != 0 || tracer.statsMap.Len() != 0 {
		t.Fatal("capture gap was reported as a DNS timeout")
	}
}

func TestDNSCaptureCancelInterruptsReopenDelay(t *testing.T) {
	tracer := NewDNSFlowTracer()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	failed := &dnsCaptureFixture{readErr: afpacket.ErrPoll, closed: make(chan struct{})}
	done := make(chan struct{})
	opens := 0
	go func() {
		defer close(done)
		tracer.readPackets(ctx, failed, func() (dnsCaptureSocket, error) { opens++; return nil, errors.New("unavailable") })
	}()
	select {
	case <-failed.closed:
	case <-time.After(time.Second):
		t.Fatal("failed socket not closed")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("shutdown waited for reopen timer")
	}
	if opens != 0 || failed.reads != 1 {
		t.Fatal("cancellation reopened or retried failed socket")
	}
}

func captureClosed(done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}
