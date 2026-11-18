//go:build linux
// +build linux

// Package bashhistory collects bash history
package bashhistory

//go:generate go run ../c/genlayout -target bashhistory

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"os/user"
	"strconv"
	"sync"
	"time"
	"unsafe"

	"github.com/GuanceCloud/cliutils/logger"
	"github.com/GuanceCloud/cliutils/point"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/ntp"
	bpfutil "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
	dkebpf "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/c"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"

	"golang.org/x/sys/unix"
)

const bashEventSize = int(unsafe.Sizeof(BashEventC{})) //nolint:gosec

const (
	srcNameM      = "bash"
	inputNameBash = "ebpf-bash"
)

var l = logger.DefaultSLogger(srcNameM)

func SetLogger(nl *logger.Logger) {
	l = nl
}

func NewBashRuntime(bashReadlineEventHandler bpfutil.PerfHandler) (*bpfutil.Runtime, error) {
	perfRingBufferSize := bpfutil.SmallPerfRingBufferSize()
	runtime := &bpfutil.Runtime{
		Probes: []*bpfutil.HookSpec{
			{
				ID: bpfutil.HookID{
					Program: "uretprobe__readline",
				},
				KProbeMaxActive: 128,
				BinaryPath:      "/bin/bash",
			},
		},
		Streams: []*bpfutil.PerfStream{
			{
				Map: bpfutil.Map{
					Name: "bpfmap_bash_readline",
				},
				PerfStreamOptions: bpfutil.PerfStreamOptions{
					PerfRingBufferSize: perfRingBufferSize,
					Watermark:          bpfutil.PerfWatermark(perfRingBufferSize),
					DataHandler:        bashReadlineEventHandler,
					LostHandler: func(cpu int, count uint64, stream *bpfutil.PerfStream, runtime *bpfutil.Runtime) {
						exporter.AddPerfLost("bashhistory", stream.Name, count)
					},
					ErrorHandler: func(err error, stream *bpfutil.PerfStream, runtime *bpfutil.Runtime) {
						exporter.IncPerfReadError("bashhistory", stream.Name)
						l.Warnf("bashhistory perf stream stopped: %v", err)
					},
				},
			},
		},
	}
	loadSpec := bpfutil.LoadSpec{
		RLimit: &unix.Rlimit{
			Cur: math.MaxUint64,
			Max: math.MaxUint64,
		},
	}
	if buf, err := dkebpf.BashHistoryBin(); err != nil {
		return nil, fmt.Errorf("bash_history.o: %w", err)
	} else if err := runtime.LoadFromReader((bytes.NewReader(buf)), loadSpec); err != nil {
		return nil, err
	}

	return runtime, nil
}

type bashTask struct {
	event BashEventC
	at    time.Time
}

const bashQueueCapacity = 256

type BashTracer struct {
	ch        chan bashTask
	stopCh    chan struct{}
	stopOnce  sync.Once
	done      chan struct{}
	runtime   *bpfutil.Runtime
	feed      func(string, point.Category, []*point.Point) error
	gTags     map[string]string
	userMu    sync.RWMutex
	userCache map[uint32]string
}

const bashUserCacheLimit = 4096

func NewBashTracer() *BashTracer {
	return &BashTracer{
		ch:        make(chan bashTask, bashQueueCapacity),
		stopCh:    make(chan struct{}),
		userCache: make(map[uint32]string),
	}
}

func (tracer *BashTracer) lookupUser(uid uint32) string {
	if tracer == nil {
		return ""
	}
	tracer.userMu.RLock()
	name, ok := tracer.userCache[uid]
	tracer.userMu.RUnlock()
	if ok {
		return name
	}

	u, err := user.LookupId(strconv.FormatUint(uint64(uid), 10))
	if err == nil && u != nil {
		name = u.Username
	} else {
		l.Debugf("lookup user for uid %d failed: %v", uid, err)
	}

	tracer.cacheUser(uid, name)
	return name
}

func (tracer *BashTracer) cacheUser(uid uint32, name string) {
	tracer.userMu.Lock()
	defer tracer.userMu.Unlock()
	if tracer.userCache == nil {
		tracer.userCache = make(map[uint32]string)
	}
	if _, ok := tracer.userCache[uid]; ok {
		return
	}
	if len(tracer.userCache) >= bashUserCacheLimit {
		tracer.userCache = make(map[uint32]string)
	}
	tracer.userCache[uid] = name
}

func (tracer *BashTracer) readlineCallBack(cpu int, data []byte,
	stream *bpfutil.PerfStream, runtime *bpfutil.Runtime,
) {
	if len(data) < bashEventSize {
		exporter.IncBPFEventDrop("bashhistory", "readline", "short_record")
		l.Debugf("drop short bash event: got %d want >= %d", len(data), bashEventSize)
		return
	}

	if !exporter.SelectDetail(inputNameBash, point.Logging) {
		return
	}
	task := bashTask{event: *(*BashEventC)(unsafe.Pointer(&data[0])), at: ntp.Now()} //nolint:gosec
	select {
	case <-tracer.stopCh:
		exporter.IncBPFEventDrop("bashhistory", "readline", "shutdown")
	case tracer.ch <- task:
	default:
		exporter.IncBPFEventDrop("bashhistory", "readline", "queue_full")
	}
}

// The perf callback transfers an owned fixed-size record. User lookup and Point
// construction belong to the bounded consumer, never the perf read goroutine.
func (tracer *BashTracer) taskPoint(task bashTask) *point.Point {
	eventC := task.event

	mTags := map[string]string{}

	for k, v := range tracer.gTags {
		if _, ok := mTags[k]; !ok {
			mTags[k] = v
		}
	}

	mFields := map[string]interface{}{}

	lineChar := eventC.line
	mFields["cmd"] = unix.ByteSliceToString(lineChar[:])

	uid := uint32(eventC.uid_gid)
	userName := tracer.lookupUser(uid)
	if userName == "" {
		userName = strconv.FormatUint(uint64(uid), 10)
	}
	mFields["user"] = userName
	mFields["pid"] = fmt.Sprintf("%d", int(eventC.pid_tgid>>32))

	mFields["message"] = fmt.Sprintf("%s pid:`%s` user:`%s` cmd:`%s`",
		task.at.Format(time.RFC3339), mFields["pid"], mFields["user"], mFields["cmd"])

	kvs := point.NewTags(mTags)
	kvs = append(kvs, point.NewKVs(mFields)...)
	return point.NewPoint(srcNameM, kvs, append(point.CommonLoggingOptions(), point.WithTime(task.at))...)
}

func (tracer *BashTracer) feedHandler(ctx context.Context, interval time.Duration) {
	if tracer == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if interval <= 0 {
		interval = time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	cache := make([]*point.Point, 0, 128)
	feed := tracer.feed
	if feed == nil {
		feed = exporter.FeedSelectedPoint
	}
	flush := func() {
		if len(cache) == 0 {
			return
		}
		if err := feed(inputNameBash, point.Logging, cache); err != nil {
			l.Error(err)
		}
		cache = make([]*point.Point, 0, 128)
	}
	appendPoint := func(pt *point.Point) {
		if pt != nil {
			cache = append(cache, pt)
			if len(cache) >= 128 {
				flush()
			}
		}
	}
	// Run stops and joins the perf producer before signaling stopCh. The
	// consumer owns all accepted records until the shared sender accepts them.
	defer func() {
		for {
			select {
			case task := <-tracer.ch:
				appendPoint(tracer.taskPoint(task))
			default:
				flush()
				return
			}
		}
	}()
	for {
		select {
		case <-ticker.C:
			flush()
		case task := <-tracer.ch:
			appendPoint(tracer.taskPoint(task))
		case <-tracer.stopCh:
			return
		case <-ctx.Done():
			return
		}
	}
}

func (tracer *BashTracer) Run(ctx context.Context, gTags map[string]string,
	interval time.Duration,
) error {
	if tracer == nil {
		return fmt.Errorf("bash tracer is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if interval <= 0 {
		interval = time.Minute
	}
	if tracer.ch == nil {
		tracer.ch = make(chan bashTask, bashQueueCapacity)
	}
	if tracer.stopCh == nil {
		tracer.stopCh = make(chan struct{})
	}
	tracer.gTags = gTags

	runtime, err := NewBashRuntime(tracer.readlineCallBack)
	if err != nil {
		l.Error(err)
		return err
	}
	if err := runtime.StartRuntime(); err != nil {
		l.Error(err)
		_ = runtime.Shutdown()
		return err
	}

	tracer.runtime = runtime
	tracer.done = make(chan struct{})
	go func() {
		defer close(tracer.done)
		tracer.feedHandler(context.Background(), interval)
	}()
	go func() {
		select {
		case <-ctx.Done():
			tracer.Close()
		case <-tracer.done:
		}
	}()
	return nil
}

// Close joins the producer and final flush before the collector closes output.
func (tracer *BashTracer) Close() {
	if tracer == nil || tracer.done == nil {
		return
	}
	tracer.stopOnce.Do(func() {
		if err := tracer.runtime.Shutdown(); err != nil {
			l.Warnf("stop bash runtime: %v", err)
		}
		close(tracer.stopCh)
	})
	<-tracer.done
}
