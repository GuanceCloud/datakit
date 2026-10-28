// Package exporter feed data to datakit
package exporter

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/goccy/go-json"

	"github.com/GuanceCloud/cliutils/logger"
	"github.com/GuanceCloud/cliutils/point"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/pkg/stats"
)

var (
	defaultAPIServer        = "http://0.0.0.0:9529"
	defaultBPFTracingServer = "http://0.0.0.0:9529"

	globalSender *Sender
)

type target struct {
	t map[point.Category]string
}

func (t *target) URL(cat point.Category) string {
	return t.t[cat]
}

func buildTarget(apiServer string, traceServer string) *target {
	r := map[point.Category]string{}
	for _, cat := range point.AllCategories() {
		if cat == point.Tracing {
			if traceServer != "" {
				if u, err := url.JoinPath(traceServer, "/v1/bpftracing"); err != nil {
					log.Errorf("failed to join url `%s` and `%s`: %s",
						traceServer, cat.URL(), err)
				} else {
					r[cat] = u
				}
			}
			continue
		}
		if u, err := url.JoinPath(apiServer, cat.URL()); err != nil {
			log.Errorf("failed to join url `%s` and `%s`: %s",
				apiServer, cat.URL(), err)
		} else {
			r[cat] = u
		}
	}

	for cat, u := range r {
		log.Infof("category: %s, target api url: %s", cat, u)
	}

	return &target{
		t: r,
	}
}

const (
	dkLastErr = "/v1/lasterror"

	maxPtSendCount   = 64
	maxBatchBytes    = 4 << 20
	senderQueueSize  = 1024
	senderWorkerSize = 4

	defaultSenderEnqueueTimeout = time.Second
	defaultSenderRequestTimeout = 10 * time.Second

	envSenderEnqueueTimeout = "DK_EBPF_EXPORTER_ENQUEUE_TIMEOUT"
	envSenderRequestTimeout = "DK_EBPF_EXPORTER_REQUEST_TIMEOUT"
)

var log = logger.DefaultSLogger("ebpf")

func SetLogger(nl *logger.Logger) {
	log = nl
}

type opt func(c *cfg)

type cfg struct {
	apiServer        string
	bpftracingServer string

	samplingRate          string
	samplingRatePtsPerMin string
}

func fixURL(u string) string {
	switch {
	case strings.HasPrefix(u, "http://"):
		return u
	case strings.HasPrefix(u, "https://"):
		return u
	default:
		return "http://" + u
	}
}

func WithSamplingRate(r string) opt {
	return func(c *cfg) {
		c.samplingRate = r
	}
}

func WithSamplingRatePtsPerMin(r string) opt {
	return func(c *cfg) {
		c.samplingRatePtsPerMin = r
	}
}

func WithBPFTracingServer(url string) opt {
	if url == "" {
		url = defaultBPFTracingServer
	}
	return func(c *cfg) {
		c.bpftracingServer = fixURL(url)
	}
}

func WithAPIServer(url string) opt {
	if url == "" {
		url = defaultAPIServer
	}
	return func(c *cfg) {
		c.apiServer = fixURL(url)
	}
}

var initOnce sync.Once

func Init(ctx context.Context, opts ...opt) {
	fn := func() {
		stats.MustRegister(ePtsVec)
		stats.MustRegister(eBPFMapEntriesVec)
		stats.MustRegister(eBPFMapMaxEntriesVec)
		stats.MustRegister(eBPFMapFillRatioVec)
		stats.MustRegister(eBPFMapCleanupVec)
		stats.MustRegister(eBPFEventDropVec)
		stats.MustRegister(eBPFMapObserveErrVec)
		stats.MustRegister(eAggEntriesVec)
		stats.MustRegister(eAggFlushPointsVec)
		stats.MustRegister(eAggFlushDurationVec)
		stats.MustRegister(eCacheEntriesVec)
		stats.MustRegister(eCacheBytesVec)
		stats.MustRegister(eCacheEvictionsTotalVec)
		stats.MustRegister(eSenderQueueLen)
		stats.MustRegister(eSenderQueueBytes)
		stats.MustRegister(eDiagnosticMapFailures)
		stats.MustRegister(eDeliveryPoints)
		stats.MustRegister(eSenderBatchPoints)
		stats.MustRegister(eSenderBatchBytes)
		stats.MustRegister(eSenderRequestTotal)
		stats.MustRegister(eSenderDroppedPointsTotal)
		stats.MustRegister(eSenderRequestDuration)
		stats.MustRegister(eNetpathCandidateRequestsTotal)
		stats.MustRegister(eNetpathCandidatesDroppedTotal)
		stats.MustRegister(eNetpathPendingCandidates)
		stats.MustRegister(ePerfLostTotal)
		stats.MustRegister(ePerfReadErrorsTotal)
		stats.MustRegister(threadCorrelationMisses)
		stats.MustRegister(fileReadBytes)
		stats.MustRegister(fileReads)
		stats.MustRegister(fileReadErrors)
		stats.MustRegister(eTPacketStatsTotal)
		stats.MustRegister(eL7EventRecovery)
		stats.MustRegister(eNICGroupCountVec)
		stats.MustRegister(eNICGroupRouteCountVec)
		stats.MustRegister(eAsyncQueueWaitDurationVec)
		stats.MustRegister(eAsyncProcessDurationVec)

		var c cfg
		for _, fn := range opts {
			fn(&c)
		}

		sampling := newSampling(ctx, &c)
		globalSender = NewSender(
			ctx, buildTarget(c.apiServer, c.bpftracingServer), sampling)
	}
	initOnce.Do(fn)
}

type task struct {
	targetURL string
	input     string
	payload   []byte
	points    int
	reserved  bool
}

type Sender struct {
	workers            sync.WaitGroup
	cancel             context.CancelFunc
	ctx                context.Context
	ch                 chan *task
	httpCli            *http.Client
	target             *target
	sampling           *sampling
	enqueueTimeout     time.Duration
	bulkEnqueueTimeout time.Duration
	queueMu            sync.Mutex
	stopping           bool
	space              chan struct{}
	queueBytes         int
	maxQueueBytes      int
	reservedQueueBytes int
	retryMin           time.Duration
	retryMax           time.Duration
}

type marshaler struct {
	pbpts point.PBPoints
}

func newHTTPTransport() *http.Transport {
	return &http.Transport{
		MaxIdleConns:        100,
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     time.Second * 90,

		MaxConnsPerHost: 64,
	}
}

func durationFromEnv(key string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}

	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		log.Warnf("invalid %s=%q, use default %s", key, raw, fallback)
		return fallback
	}
	return d
}

func senderEnqueueTimeout() time.Duration {
	return durationFromEnv(envSenderEnqueueTimeout, defaultSenderEnqueueTimeout)
}

func senderRequestTimeout() time.Duration {
	return durationFromEnv(envSenderRequestTimeout, defaultSenderRequestTimeout)
}

func NewSender(ctx context.Context, target *target, sampling *sampling) *Sender {
	if ctx == nil {
		ctx = context.Background()
	}

	workCtx, workCancel := context.WithCancel(ctx)
	sender := &Sender{
		cancel: workCancel,
		ctx:    workCtx,
		ch:     make(chan *task, senderQueueSize),
		httpCli: &http.Client{
			Transport: newHTTPTransport(),
			Timeout:   senderRequestTimeout(),
		},
		target:             target,
		sampling:           sampling,
		enqueueTimeout:     senderEnqueueTimeout(),
		bulkEnqueueTimeout: durationFromEnv(envSenderEnqueueTimeout, 5*time.Second),
		maxQueueBytes:      16 << 20,
		reservedQueueBytes: 2 << 20,
		retryMin:           time.Second,
		retryMax:           30 * time.Second,
	}
	for i := 0; i < senderWorkerSize; i++ {
		sender.workers.Add(1)
		go func() { defer sender.workers.Done(); sender.runner(workCtx) }()
	}
	return sender
}

func (sender *Sender) runner(ctx context.Context) {
	defer func() {
		sender.queueMu.Lock()
		sender.stopping = true
		sender.notifySpaceLocked()
		sender.queueMu.Unlock()
		sender.discardQueued()
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case t := <-sender.ch:
			sender.queueMu.Lock()
			sender.notifySpaceLocked()
			sender.queueMu.Unlock()
			if t == nil {
				continue
			}
			sender.deliver(ctx, t)
		}
	}
}

func (sender *Sender) deliver(ctx context.Context, t *task) {
	defer sender.releaseTask(t)
	delay := sender.retryMin
	if delay <= 0 {
		delay = time.Second
	}
	maximum := sender.retryMax
	if maximum <= 0 {
		maximum = 30 * time.Second
	}
	for {
		result, err := sender.postData(ctx, t.payload, point.Protobuf, t.targetURL)
		if err == nil {
			ObserveDelivery(t.input, "delivered", t.points)
			return
		}
		if ctx.Err() != nil {
			AddSenderDropped("context_canceled", t.points)
			ObserveDelivery(t.input, "shutdown", t.points)
			return
		}
		if result == "http_bad_payload" {
			AddSenderDropped(result, t.points)
			ObserveDelivery(t.input, result, t.points)
			return
		}
		ObserveDelivery(t.input, "retry", t.points)
		log.Warnf("send %s failed; retain %d points and retry in %s: %v", t.input, t.points, delay, err)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			AddSenderDropped("context_canceled", t.points)
			ObserveDelivery(t.input, "shutdown", t.points)
			return
		case <-timer.C:
		}
		delay = min(delay*2, maximum)
	}
}

// Closing a generation wakes every blocked producer. A buffered notification
// can strand another waiter even when one completion frees room for both.
func (sender *Sender) notifySpaceLocked() {
	if sender.space != nil {
		close(sender.space)
		sender.space = nil
	}
}

func (sender *Sender) releaseTask(t *task) {
	if t == nil {
		return
	}
	sender.queueMu.Lock()
	if t.reserved {
		sender.queueBytes -= len(t.payload)
		t.reserved = false
		ObserveSenderQueueBytes(sender.queueBytes)
	}
	sender.notifySpaceLocked()
	sender.queueMu.Unlock()
	t.payload = nil
	ObserveSenderQueue(len(sender.ch))
}

func (sender *Sender) discardQueued() {
	for {
		select {
		case t := <-sender.ch:
			if t != nil {
				AddSenderDropped("context_canceled", t.points)
				ObserveDelivery(t.input, "shutdown", t.points)
				sender.releaseTask(t)
			}
		default:
			return
		}
	}
}

func (sender *Sender) feed(name string, cat point.Category, data []*point.Point) error {
	return sender.feedWithSampling(name, cat, data, true)
}

func (sender *Sender) feedWithSampling(name string, cat point.Category, data []*point.Point, sample bool) error {
	return sender.feedWithPolicy(name, cat, data, sample, true)
}

func (sender *Sender) feedWithPolicy(name string, cat point.Category, data []*point.Point, sample, wait bool) error {
	if sender == nil {
		return fmt.Errorf("sender not init")
	}

	// Sampling may return a subslice. Release the original caller-owned slice
	// too, including points omitted by sampling or by a failed later batch.
	defer clearPointSlice(data)
	catStr := cat.String()

	if sample {
		ePtsVec.WithLabelValues(name, catStr).Add(float64(len(data)))
	}

	// sampling
	if sample && sender.sampling != nil {
		data = sender.sampling.sampling(catStr, data)
	}

	if len(data) == 0 {
		return nil
	}

	targetURL, err := sender.buildRequestURL(name, cat)
	if err != nil {
		return err
	}

	// Encode before accepting ownership. Retrying never reads mutable points,
	// changes timestamps or applies sampling a second time.
	defer clearPointSlice(data)
	m := &marshaler{}
	for start := 0; start < len(data); {
		payload, count, err := m.marshalBatch(data[start:], sender.batchByteLimit())
		end := start + count
		if err != nil {
			AddSenderDropped("encode_error", len(data)-start)
			return err
		}
		t := &task{targetURL: targetURL, input: name, payload: payload, points: end - start}
		reason, err := sender.enqueueTaskWithWait(t, wait)
		if err != nil {
			if remaining := len(data) - end; remaining > 0 {
				AddSenderDropped(reason, remaining)
				ObserveDelivery(name, reason, remaining)
			}
			return err
		}
		clearPointSlice(data[start:end])
		ObserveDelivery(name, "queued", t.points)
		start = end
	}

	return nil
}

func (sender *Sender) enqueueTask(t *task) (string, error) {
	return sender.enqueueTaskWithWait(t, true)
}

func (sender *Sender) enqueueTaskWithWait(t *task, wait bool) (string, error) {
	if sender == nil || sender.ch == nil {
		return "enqueue_error", fmt.Errorf("sender queue not initialized")
	}
	if t == nil || t.points == 0 {
		return "", nil
	}
	timeout := sender.enqueueTimeout
	if bulkSenderInput(t.input) && sender.bulkEnqueueTimeout > 0 {
		timeout = sender.bulkEnqueueTimeout
	}
	if timeout <= 0 {
		timeout = defaultSenderEnqueueTimeout
	}
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	var done <-chan struct{}
	if sender.ctx != nil {
		done = sender.ctx.Done()
	}
	fail := func(reason string, err error) (string, error) {
		AddSenderDropped(reason, t.points)
		ObserveDelivery(t.input, reason, t.points)
		return reason, err
	}
	for {
		sender.queueMu.Lock()
		if sender.stopping || (sender.ctx != nil && sender.ctx.Err() != nil) {
			sender.queueMu.Unlock()
			return fail("context_canceled", context.Canceled)
		}
		limit := sender.maxQueueBytes
		if limit <= 0 {
			limit = 16 << 20
		}
		reason := "byte_limit"
		// Raw network logs cannot consume the headroom retained for aggregates
		// and diagnostics. Queued and in-flight bytes share the same hard cap.
		if bulkSenderInput(t.input) {
			limit -= min(sender.reservedQueueBytes, limit/2)
		}
		if len(t.payload) > limit {
			sender.queueMu.Unlock()
			return fail("batch_too_large", fmt.Errorf("sender batch exceeds memory budget"))
		}
		if len(t.payload) <= limit-sender.queueBytes {
			// Publish ownership before the worker can receive the task.
			sender.queueBytes += len(t.payload)
			t.reserved = true
			select {
			case sender.ch <- t:
				ObserveSenderQueueBytes(sender.queueBytes)
				sender.queueMu.Unlock()
				ObserveSenderQueue(len(sender.ch))
				return "", nil
			default:
				sender.queueBytes -= len(t.payload)
				t.reserved = false
				reason = "queue_full"
			}
		}
		if sender.space == nil {
			sender.space = make(chan struct{})
		}
		space := sender.space
		sender.queueMu.Unlock()
		if !wait {
			return fail(reason, fmt.Errorf("sender %s for %s", reason, t.targetURL))
		}
		if timer == nil {
			timer = time.NewTimer(timeout)
		}
		select {
		case <-space:
		case <-done:
			return fail("context_canceled", sender.ctx.Err())
		case <-timer.C:
			return fail(reason, fmt.Errorf("sender %s for %s after %s", reason, t.targetURL, timeout))
		}
	}
}

func (sender *Sender) buildRequestURL(name string, cat point.Category) (string, error) {
	if sender == nil {
		return "", fmt.Errorf("sender not init")
	}
	if sender.target == nil {
		return "", fmt.Errorf("no target")
	}

	targetURL := sender.target.URL(cat)
	if targetURL == "" {
		return "", fmt.Errorf("unsupported category: %s", cat)
	}

	return targetURL + "?input=" + url.QueryEscape(name), nil
}

func clearPointSlice(pts []*point.Point) {
	for i := range pts {
		pts[i] = nil
	}
}

// Each repeated PBPoint has a tag and a varint length. Size once before
// allocating; an indivisible oversized point keeps its fields unchanged and is
// rejected explicitly at admission if it exceeds the whole sender budget.
func (m *marshaler) marshalBatch(pts []*point.Point, byteLimit int) ([]byte, int, error) {
	defer m.releasePBPoints()
	count := min(len(pts), maxPtSendCount)
	for _, pt := range pts[:count] {
		if pt != nil {
			m.pbpts.Arr = append(m.pbpts.Arr, pt.PBPoint())
		}
	}
	size := m.pbpts.Size()
	if size > byteLimit {
		size, count = 0, 0
		kept := 0
		for _, pt := range pts[:min(len(pts), maxPtSendCount)] {
			entryBytes := 0
			if pt != nil {
				n := m.pbpts.Arr[kept].Size()
				entryBytes = n + 2
				for n >= 128 {
					entryBytes++
					n >>= 7
				}
			}
			if count > 0 && size+entryBytes > byteLimit {
				break
			}
			count++
			size += entryBytes
			if pt != nil {
				kept++
			}
		}
		clear(m.pbpts.Arr[kept:])
		m.pbpts.Arr = m.pbpts.Arr[:kept]
	}
	if size == 0 {
		return nil, count, nil
	}
	// Each batch transfers this allocation to its consumer; no scratch buffer
	// survives here to be reused while an earlier batch is queued or retried.
	payload := make([]byte, size)
	n, err := m.pbpts.MarshalToSizedBuffer(payload)
	if err != nil {
		return nil, count, err
	}
	return payload[:n], count, nil
}

func (sender *Sender) batchByteLimit() int {
	if sender.maxQueueBytes > 0 {
		return min(maxBatchBytes, sender.maxQueueBytes)
	}
	return maxBatchBytes
}

func bulkSenderInput(input string) bool {
	return input == "bpf-netlog/netlog" || input == "ebpf-net/bpftracing"
}

func (m *marshaler) releasePBPoints() {
	if m == nil {
		return
	}
	for i := range m.pbpts.Arr {
		m.pbpts.Arr[i] = nil
	}
	m.pbpts.Arr = m.pbpts.Arr[:0]
}

func (sender *Sender) postData(ctx context.Context, buf []byte, enc point.Encoding, url string) (string, error) {
	if sender == nil {
		return "sender_not_init", fmt.Errorf("sender not init")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	reader := bytes.NewReader(buf)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, reader)
	if err != nil {
		return "new_request_error", err
	}

	req.Header.Set("Content-Length", strconv.FormatInt(
		int64((len(buf))), 10))
	req.Header.Set("Content-Type", enc.HTTPContentType())

	start := time.Now()
	resp, err := sender.httpCli.Do(req)
	if err != nil {
		ObserveSenderRequest("request_error", time.Since(start))
		return "request_error", err
	}
	defer resp.Body.Close() //nolint:errcheck
	// DataKit returns a small response body. Consume it so the transport can
	// reuse the connection; cap work for oversized error responses.
	if _, err := io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10)); err != nil {
		log.Debugf("read exporter response: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		result := "http_error"
		if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusRequestEntityTooLarge {
			result = "http_bad_payload"
		}
		switch {
		case result == "http_bad_payload":
		case resp.StatusCode/100 == 4:
			result = "http_4xx"
		case resp.StatusCode/100 == 5:
			result = "http_5xx"
		}

		ObserveSenderRequest(result, time.Since(start))
		if result == "http_bad_payload" {
			return result, fmt.Errorf("%w: url %s, http status code: %d", ErrBadPayload, url, resp.StatusCode)
		}
		return result, fmt.Errorf("url %s, http status code: %d",
			url, resp.StatusCode)
	}
	ObserveSenderRequest("ok", time.Since(start))
	return "ok", nil
}

type ExternalLastErr struct {
	Input      string `json:"input"`
	Source     string `json:"source"`
	ErrContent string `json:"err_content"`
}

func FeedEBPFSpan(name string, cat point.Category, data []*point.Point) error {
	return globalSender.feed(name, cat, data)
}

func FeedPoint(name string, cat point.Category, data []*point.Point) error {
	return globalSender.feed(name, cat, data)
}

func FeedLastError(extnlErr ExternalLastErr) error {
	lastErrURL, err := url.JoinPath(defaultAPIServer, dkLastErr)
	if err != nil {
		return fmt.Errorf("build url: %w", err)
	}
	client := http.Client{Timeout: senderRequestTimeout()}
	data, err := json.Marshal(extnlErr)
	if err != nil {
		return err
	}
	rq, err := http.NewRequest("POST", lastErrURL, bytes.NewReader(data))
	if err != nil {
		return err
	}
	rsp, err := client.Do(rq)
	if err != nil {
		return err
	}
	defer rsp.Body.Close() //nolint:errcheck

	if rsp.StatusCode != http.StatusOK {
		return fmt.Errorf("lastErrPostURL, http status code: %d", rsp.StatusCode)
	}

	return nil
}

// Close retains accepted immutable batches until delivered or the caller's
// bounded shutdown deadline. Producers must stop before invoking it.
func (sender *Sender) Close(ctx context.Context) {
	if sender == nil || sender.cancel == nil {
		return
	}
	sender.queueMu.Lock()
	sender.stopping = true
	sender.notifySpaceLocked()
	sender.queueMu.Unlock()
	for {
		sender.queueMu.Lock()
		empty := sender.queueBytes == 0
		if !empty && sender.space == nil {
			sender.space = make(chan struct{})
		}
		space := sender.space
		sender.queueMu.Unlock()
		if empty {
			break
		}
		select {
		case <-ctx.Done():
			sender.cancel()
			sender.workers.Wait()
			return
		case <-space:
		}
	}
	sender.cancel()
	sender.workers.Wait()
}
func Close(ctx context.Context) { globalSender.Close(ctx) }

func FeedSelectedPoint(name string, cat point.Category, data []*point.Point) error {
	return globalSender.feedWithSampling(name, cat, data, false)
}

// FeedCapturedPoint submits selected detail logs without waiting for the sender.
// Packet consumers can hold a connection lock here: a slow output must not
// stall capture and turn a log admission failure into missing network evidence.
func FeedCapturedPoint(name string, cat point.Category, data []*point.Point) error {
	return globalSender.feedWithPolicy(name, cat, data, false, false)
}
