//go:build linux
// +build linux

package bashhistory

import (
	"context"
	"fmt"
	"unsafe"

	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/point"
)

func TestReadlineCallBackDropsShortRecord(t *testing.T) {
	tracer := NewBashTracer()

	done := make(chan struct{})
	go func() {
		tracer.readlineCallBack(0, nil, nil, nil)
		tracer.readlineCallBack(0, make([]byte, bashEventSize-1), nil, nil)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("readlineCallBack blocked on short record")
	}
}

func TestBashUserCacheIsBounded(t *testing.T) {
	tracer := NewBashTracer()

	for i := 0; i < bashUserCacheLimit+16; i++ {
		tracer.cacheUser(uint32(i), "user")
	}

	tracer.userMu.RLock()
	defer tracer.userMu.RUnlock()
	if got := len(tracer.userCache); got > bashUserCacheLimit {
		t.Fatalf("user cache entries = %d, want <= %d", got, bashUserCacheLimit)
	}
	if _, ok := tracer.userCache[uint32(bashUserCacheLimit+15)]; !ok {
		t.Fatal("expected latest uid to stay cached after cap enforcement")
	}
}

func TestBashUserIdentityUsesUID(t *testing.T) {
	tracer := NewBashTracer()
	tracer.cacheUser(1001, "actual-user")
	tracer.cacheUser(2002, "wrong-group-user")
	e := BashEventC{pid_tgid: uint64(321) << 32, uid_gid: uint64(2002)<<32 | 1001}
	e.line[0] = 'x'
	tracer.readlineCallBack(0, unsafe.Slice((*byte)(unsafe.Pointer(&e)), bashEventSize), nil, nil)
	if got := tracer.taskPoint(<-tracer.ch).Get("user"); got != "actual-user" {
		t.Fatalf("UID=1001 GID=2002: user=%v", got)
	}
}

func TestBashShutdownDrainsAcceptedRecords(t *testing.T) {
	for _, count := range []int{1, 32, 129, 10000} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			tracer := NewBashTracer()
			delivered := 0
			tracer.feed = func(name string, category point.Category, pts []*point.Point) error {
				if name != inputNameBash || category != point.Logging {
					t.Errorf("output changed: %s %s", name, category)
				}
				if len(pts) > 128 {
					t.Errorf("unbounded batch: %d", len(pts))
				}
				delivered += len(pts)
				return nil
			}
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() { defer close(done); tracer.feedHandler(ctx, time.Hour) }()
			for i := 0; i < count; i++ {
				tracer.ch <- bashTask{at: time.Now(), event: BashEventC{}}
			}
			cancel()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("shutdown did not complete")
			}
			if delivered != count {
				t.Fatalf("accepted=%d delivered=%d", count, delivered)
			}
		})
	}
}

func TestBashReadlineTransfersOwnedRecord(t *testing.T) {
	tracer := NewBashTracer()
	tracer.cacheUser(1001, "actual-user")
	e := BashEventC{uid_gid: 1001}
	copy(e.line[:], "echo original")
	tracer.readlineCallBack(0, unsafe.Slice((*byte)(unsafe.Pointer(&e)), bashEventSize), nil, nil)
	clear(e.line[:])
	task := <-tracer.ch
	pt := tracer.taskPoint(task)
	if pt.Get("cmd") != "echo original" || !pt.Time().Equal(task.at) {
		t.Fatal("perf buffer reuse or queue delay changed the accepted event")
	}
}
