//go:build linux

package l7flow

import (
	"errors"
	"testing"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
)

func TestIdleLiveSocketPreservesContinuityPastRetirementWatermark(t *testing.T) {
	trace := &NetTrace{}
	live := CUniID{id: 1, ktime: 100}
	younger := CUniID{ktime: 200}
	for younger.id = 2; connMapShardIndex(younger) != connMapShardIndex(live); younger.id++ {
	}
	now := time.Now().UnixNano()
	pipe := trace.getOrCreatePipe(now, live, &comm.NetwrkData{Fn: comm.FnSysWrite, SockPtr: 123})
	pipe.sort.seqReady = [2]bool{true, true}
	pipe.sort.nextSeq = [2]uint32{500, 600}
	trace.socketLifetimes.Store(&socketLifetimeReader{lookup: func(socket uint64) (CUniID, error) {
		if socket != 123 {
			t.Fatalf("wrong socket %d", socket)
		}
		return live, nil
	}})
	closed := trace.getOrCreatePipe(now, younger, &comm.NetwrkData{Fn: comm.FnSysWrite})
	trace.finalizePipeClose(younger, closed)
	later := now + int64(4*time.Minute)
	trace.sweepExpiredConnMaps(later)
	if trace.shardFor(live).retiredBefore < younger.ktime {
		t.Fatal("retirement control did not advance")
	}
	resumed := trace.getOrCreatePipe(later+1, live, &comm.NetwrkData{Fn: comm.FnSysWrite, SockPtr: 123})
	if resumed != pipe || resumed.sort.nextSeq != [2]uint32{500, 600} {
		t.Fatal("idle live lifetime lost decoder continuity")
	}
	trace.finalizePipeClose(live, resumed)
	if resumed := trace.getOrCreatePipe(later+2, live, &comm.NetwrkData{Fn: comm.FnSysWrite, SockPtr: 123}); resumed != nil {
		t.Fatal("closed lifetime reopened")
	}
	if trace.stateBytes.Load() != retiredEntryBytes {
		t.Fatal("closed lifetime retained more than its retirement marker")
	}
	trace.sweepRetired(later + int64(2*time.Minute))
	if trace.stateBytes.Load() != 0 {
		t.Fatal("expired retirement marker leaked budget")
	}
}

func TestIdleSocketExpiryDistinguishesClosedReusedAndLookupFailure(t *testing.T) {
	for _, scenario := range []string{"closed", "reused", "lookup_error"} {
		t.Run(scenario, func(t *testing.T) {
			trace := &NetTrace{}
			id := CUniID{id: 1, ktime: 100}
			pipe := trace.getOrCreatePipe(1, id, &comm.NetwrkData{Fn: comm.FnSysWrite, SockPtr: 123})
			trace.socketLifetimes.Store(&socketLifetimeReader{lookup: func(uint64) (CUniID, error) {
				switch scenario {
				case "reused":
					return CUniID{id: 2, ktime: 200}, nil
				case "lookup_error":
					return CUniID{}, errors.New("read failed")
				default:
					return CUniID{}, nil
				}
			}})
			open, _ := trace.sweepExpiredConnMaps(int64(4 * time.Minute))
			if scenario == "lookup_error" {
				if open != 1 || pipe.retired {
					t.Fatal("map error expired live state")
				}
				return
			}
			if open != 0 || !pipe.retired || trace.stateBytes.Load() != retiredEntryBytes {
				t.Fatal("dead socket retained decoder")
			}
			if resumed := trace.getOrCreatePipe(int64(4*time.Minute)+1, id, &comm.NetwrkData{Fn: comm.FnSysWrite, SockPtr: 123}); resumed != nil {
				t.Fatal("late dead socket record reopened")
			}
		})
	}
}

func TestFirstIOOnOldLiveSocketAfterOtherRetirement(t *testing.T) {
	trace := &NetTrace{}
	live := CUniID{id: 1, ktime: 100}
	younger := CUniID{ktime: 200}
	for younger.id = 2; connMapShardIndex(younger) != connMapShardIndex(live); younger.id++ {
	}
	// The kernel creates live's identity at connect/accept, but no I/O means no
	// userspace FlowPipe yet. A different, newer connection completes first.
	now := time.Now().UnixNano()
	closed := trace.getOrCreatePipe(now, younger, &comm.NetwrkData{Fn: comm.FnSysWrite})
	trace.finalizePipeClose(younger, closed)
	trace.sweepExpiredConnMaps(now + int64(2*time.Minute))
	trace.socketLifetimes.Store(&socketLifetimeReader{lookup: func(socket uint64) (CUniID, error) {
		if socket != 123 {
			t.Fatalf("unexpected socket %d", socket)
		}
		return live, nil
	}})
	pipe := trace.getOrCreatePipe(now+int64(2*time.Minute)+1, live, &comm.NetwrkData{Fn: comm.FnSysWrite, SockPtr: 123})
	t.Logf("retired watermark=%d, live socket birth=%d, admitted=%t", trace.shardFor(live).retiredBefore, live.ktime, pipe != nil)
	if pipe == nil {
		t.Fatal("first I/O of an unrelated still-live socket rejected by another socket's retirement watermark")
	}
}

func TestOldUnseenLifetimeRequiresKernelProof(t *testing.T) {
	for _, scenario := range []string{"closed", "reused", "lookup_error", "no_reader", "no_socket"} {
		t.Run(scenario, func(t *testing.T) {
			trace := &NetTrace{}
			id := CUniID{id: 1, ktime: 100}
			trace.shardFor(id).retiredBefore = 200
			socket := uint64(123)
			if scenario == "no_socket" {
				socket = 0
			}
			if scenario != "no_reader" {
				trace.socketLifetimes.Store(&socketLifetimeReader{lookup: func(uint64) (CUniID, error) {
					switch scenario {
					case "lookup_error":
						return CUniID{}, errors.New("read failed")
					case "reused":
						return CUniID{id: 2, ktime: 300}, nil
					default:
						return CUniID{}, nil
					}
				}})
			}
			if pipe := trace.getOrCreatePipe(1, id, &comm.NetwrkData{Fn: comm.FnSysWrite, SockPtr: socket}); pipe != nil {
				t.Fatal("old event revived a socket without exact lifetime proof")
			}
			if trace.stateBytes.Load() != 0 {
				t.Fatal("rejected lifetime allocated a pipe")
			}
		})
	}
}

func TestEvictedAdmissionLossCannotReviveEvenWithLiveKernelSocket(t *testing.T) {
	for _, expire := range []bool{false, true} {
		trace := &NetTrace{connShardLimit: 1}
		id := CUniID{id: 1, ktime: 100}
		trace.socketLifetimes.Store(&socketLifetimeReader{lookup: func(uint64) (CUniID, error) { return id, nil }})
		trace.quarantine(1, id, &comm.NetwrkData{})
		if expire {
			trace.sweepExpiredConnMaps(int64(2 * time.Minute))
		} else {
			trace.rememberRetired(trace.shardFor(id), CUniID{id: 2, ktime: 200}, 2)
		}
		if entry, ok := trace.shardFor(id).retired[id]; !ok || !entry.admissionLost {
			t.Fatal("live exact admission-loss marker was evicted")
		}
		if pipe := trace.getOrCreatePipe(int64(2*time.Minute)+1, id, &comm.NetwrkData{Fn: comm.FnSysWrite, SockPtr: 123}); pipe != nil {
			t.Fatal("live socket resumed a known incomplete userspace stream")
		}
	}
}

func TestIdleKernelLookupAllowsConcurrentActivity(t *testing.T) {
	trace := &NetTrace{}
	id := CUniID{id: 1, ktime: 100}
	pipe := trace.getOrCreatePipe(1, id, &comm.NetwrkData{Fn: comm.FnSysWrite, SockPtr: 123})
	defer pipe.releaseQueuedData("test")
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	trace.socketLifetimes.Store(&socketLifetimeReader{lookup: func(uint64) (CUniID, error) { close(entered); <-release; return CUniID{}, nil }})
	now := int64(4 * time.Minute)
	go func() { trace.sweepExpiredConnMaps(now); close(done) }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		close(release)
		<-done
		t.Fatal("lookup did not start")
	}
	active := make(chan *FlowPipe, 1)
	go func() {
		active <- trace.getOrCreatePipe(now+1, id, &comm.NetwrkData{Fn: comm.FnSysWrite, SockPtr: 123})
	}()
	var current *FlowPipe
	select {
	case current = <-active:
	case <-time.After(time.Second):
	}
	close(release)
	<-done
	if current == nil {
		<-active
		t.Fatal("I/O admission waited for idle lookup")
	}
	if current != pipe || trace.shardFor(id).open[id] != pipe || pipe.lastTime.Load() != now+1 {
		t.Fatal("stale lookup expired an active pipe")
	}
}
