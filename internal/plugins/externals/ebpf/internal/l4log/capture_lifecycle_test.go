//go:build linux

package l4log

import (
	"context"
	"testing"
	"time"

	"github.com/google/gopacket"
	"github.com/google/gopacket/afpacket"
)

type failedCaptureSocket struct{ reads, closes int }

func (s *failedCaptureSocket) ZeroCopyReadPacketData() ([]byte, gopacket.CaptureInfo, error) {
	s.reads++
	if s.reads == 1 {
		return nil, gopacket.CaptureInfo{}, afpacket.ErrTimeout
	}
	return nil, gopacket.CaptureInfo{}, afpacket.ErrPoll
}
func (*failedCaptureSocket) SocketStats() (afpacket.SocketStats, afpacket.SocketStatsV3, error) {
	return afpacket.SocketStats{}, afpacket.SocketStatsV3{}, nil
}
func (s *failedCaptureSocket) Close() { s.closes++ }

func TestCaptureReadErrorRetiresSocket(t *testing.T) {
	for _, shared := range []bool{false, true} {
		t.Run(map[bool]string{false: "independent", true: "shared"}[shared], func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			socket := &failedCaptureSocket{}
			conns := NewTCPConns(nil, "", "42", [2]string{}, nil, nil, nil)
			if shared {
				c := &hostPeerSharedCapture{ctx: ctx}
				c.readPackets(socket)
			} else {
				conns.capturePackets(ctx, "test", "00", "42", socket)
				if !captureFinished(conns.stop) || conns.started.Load() != -1 {
					t.Fatal("failed capture did not stop its gather worker")
				}
			}
			if socket.reads != 2 || socket.closes != 1 {
				t.Fatalf("reader retried failed socket or leaked it: reads=%d closes=%d", socket.reads, socket.closes)
			}
		})
	}
}

func TestFallbackCapacityDefersOnlyNewCaptures(t *testing.T) {
	old := maxFallbackSocketLimit
	maxFallbackSocketLimit = 1
	defer func() { maxFallbackSocketLimit = old }()
	key := [2]string{"eth0", "00"}
	healthy := &ifaceInfomation{captureDone: make(chan struct{})}
	m := &netlogMonitor{
		netnsInfo: map[string]*netnsInformation{"existing": {}, "waiting": {bootstrapPending: true}, "host": {hostNS: true}},
		captures:  map[string]*namespaceCaptureRuntime{"existing": {ifaces: map[[2]string]*ifaceInfomation{key: healthy}}},
	}
	m.captures["host"] = &namespaceCaptureRuntime{ifaces: map[[2]string]*ifaceInfomation{key: {captureDone: make(chan struct{})}}}
	m.reapFinishedCaptures()
	slots := maxFallbackSocketLimit - m.activeFallbackCaptureCount()
	work := &namespaceCaptureWork{
		ns:           m.netnsInfo["waiting"],
		diffPlans:    map[[2]string]*capturePlan{key: {mode: captureModeInNetNS}},
		containerTPs: map[[2]string]*afpacket.TPacket{key: nil},
	}
	m.prepareNamespaceCaptureWork(work, time.Now(), &slots)
	if slots != 0 || !work.fallbackDeferred || len(work.containerTPs) != 0 || m.captures["existing"].ifaces[key] != healthy {
		t.Fatal("saturation stopped an existing capture or admitted an extra socket")
	}
}

func TestReapFinishedCapturesPreservesHealthyReaders(t *testing.T) {
	closed := make(chan struct{})
	close(closed)
	independent, shared, healthy := [2]string{"dead", "00"}, [2]string{"shared", "01"}, [2]string{"healthy", "02"}
	freshConns := func() *TCPConns { return NewTCPConns(nil, "", "42", [2]string{}, nil, nil, nil) }
	m := &netlogMonitor{
		hostRuntime: &hostNamespaceRuntime{sharedCapture: &hostPeerSharedCapture{done: closed}},
		captures: map[string]*namespaceCaptureRuntime{"ns": {ifaces: map[[2]string]*ifaceInfomation{
			independent: {captureDone: closed, conns: freshConns()},
			shared:      {sharedHostPeer: true, conns: freshConns()},
			healthy:     {captureDone: make(chan struct{}), conns: freshConns()},
		}}},
	}
	m.reapFinishedCaptures()
	if m.hostRuntime.sharedCapture != nil || len(m.captures["ns"].ifaces) != 1 || m.captures["ns"].ifaces[healthy] == nil {
		t.Fatal("failed readers not removed selectively for reconciliation")
	}
}

func TestNetLogWithoutOutputsSkipsInitialization(t *testing.T) {
	oldLog, oldMetric := enableNetlog, enabledNetMetric
	enableNetlog, enabledNetMetric = false, false
	defer func() { enableNetlog, enabledNetMetric = oldLog, oldMetric }()
	NetLog(context.Background(), func(*netlogCfg) {
		t.Fatal("disabled outputs still initialize capture")
	})
}
