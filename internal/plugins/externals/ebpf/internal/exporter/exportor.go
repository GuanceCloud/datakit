// Package exporter feed data to datakit
package exporter

import (
	"bytes"
	"context"
	"fmt"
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
		stats.MustRegister(eL7PayloadRecovery)
		stats.MustRegister(eL7PayloadBytes)
		stats.MustRegister(eL7PayloadCache)
		stats.MustRegister(eL7PayloadNamespaces)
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
	workers        sync.WaitGroup
	cancel         context.CancelFunc
	ctx            context.Context
	ch             chan *task
	httpCli        *http.Client
	target         *target
	sampling       *sampling
	enqueueTimeout time.Duration
	queueMu        sync.Mutex
	stopping       bool
	space          chan struct{}
	queueBytes     int
	maxQueueBytes  int
	retryMin       time.Duration
	retryMax       time.Duration
}

type marshaler struct {
	pbpts point.PBPoints
	buf   []byte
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
		space:  make(chan struct{}, 1),
		httpCli: &http.Client{
			Transport: newHTTPTransport(),
			Timeout:   senderRequestTimeout(),
		},
		target:         target,
		sampling:       sampling,
		enqueueTimeout: senderEnqueueTimeout(),
		maxQueueBytes:  16 << 20,
		retryMin:       time.Second,
		retryMax:       30 * time.Second,
	}
	for i := 0; i < senderWorkerSize; i++ {
		sender.workers.Add(1)
		go func() { defer sender.workers.Done(); sender.runner(workCtx) }()
	}
	return sender
}

func (sender *Sender) runner(ctx context.Context) {
	defer func() { sender.queueMu.Lock(); sender.stopping = true; sender.queueMu.Unlock(); sender.discardQueued() }()
	for {
		select {
		case <-ctx.Done():
			return
		case t := <-sender.ch:
			select {
			case sender.space <- struct{}{}:
			default:
			}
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

func (sender *Sender) releaseTask(t *task) {
	if t == nil {
		return
	}
	if t.reserved {
		sender.queueMu.Lock()
		sender.queueBytes -= len(t.payload)
		ObserveSenderQueueBytes(sender.queueBytes)
		sender.queueMu.Unlock()
		t.reserved = false
	}
	t.payload = nil
	ObserveSenderQueue(len(sender.ch))
	select {
	case sender.space <- struct{}{}:
	default:
	}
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
	if sender == nil {
		return fmt.Errorf("sender not init")
	}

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
	for start := 0; start < len(data); start += maxPtSendCount {
		end := min(start+maxPtSendCount, len(data))
		payload, err := m.marshalOwned(data[start:end])
		if err != nil {
			AddSenderDropped("encode_error", len(data)-start)
			return err
		}
		t := &task{targetURL: targetURL, input: name, payload: payload, points: end - start}
		reason, err := sender.enqueueTask(t)
		if err != nil {
			if remaining := len(data) - end; remaining > 0 {
				AddSenderDropped(reason, remaining)
			}
			return err
		}
		clearPointSlice(data[start:end])
		ObserveDelivery(name, "queued", t.points)
	}

	return nil
}

func (sender *Sender) enqueueTask(t *task) (string, error) {
	if sender == nil || sender.ch == nil {
		return "enqueue_error", fmt.Errorf("sender queue not initialized")
	}
	if t == nil || t.points == 0 {
		return "", nil
	}
	if sender.ctx != nil && sender.ctx.Err() != nil {
		AddSenderDropped("context_canceled", t.points)
		return "context_canceled", sender.ctx.Err()
	}
	sender.queueMu.Lock()
	limit := sender.maxQueueBytes
	if limit <= 0 {
		limit = 16 << 20
	}
	if len(t.payload) > limit-sender.queueBytes {
		sender.queueMu.Unlock()
		AddSenderDropped("byte_limit", t.points)
		ObserveDelivery(t.input, "byte_limit", t.points)
		return "byte_limit", fmt.Errorf("sender memory budget full")
	}
	sender.queueBytes += len(t.payload)
	t.reserved = true
	ObserveSenderQueueBytes(sender.queueBytes)
	sender.queueMu.Unlock()
	timeout := sender.enqueueTimeout
	if timeout <= 0 {
		timeout = defaultSenderEnqueueTimeout
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var done <-chan struct{}
	if sender.ctx != nil {
		done = sender.ctx.Done()
	}
	for {
		sender.queueMu.Lock()
		stopped := sender.stopping || (sender.ctx != nil && sender.ctx.Err() != nil)
		if !stopped {
			select {
			case sender.ch <- t:
				sender.queueMu.Unlock()
				ObserveSenderQueue(len(sender.ch))
				return "", nil
			default:
			}
		}
		sender.queueMu.Unlock()
		if stopped {
			AddSenderDropped("context_canceled", t.points)
			sender.releaseTask(t)
			return "context_canceled", context.Canceled
		}
		select {
		case <-sender.space:
		case <-done:
			AddSenderDropped("context_canceled", t.points)
			sender.releaseTask(t)
			return "context_canceled", sender.ctx.Err()
		case <-timer.C:
			AddSenderDropped("queue_full", t.points)
			ObserveDelivery(t.input, "queue_full", t.points)
			sender.releaseTask(t)
			return "queue_full", fmt.Errorf("sender queue full for %s after %s", t.targetURL, timeout)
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

func (m *marshaler) marshal(pts []*point.Point) ([]byte, error) {
	if len(pts) == 0 {
		return nil, nil
	}
	defer m.releasePBPoints()

	m.pbpts.Arr = m.pbpts.Arr[:0]
	for i := range pts {
		if pts[i] == nil {
			continue
		}
		m.pbpts.Arr = append(m.pbpts.Arr, pts[i].PBPoint())
	}

	size := m.pbpts.Size()
	if size == 0 {
		return nil, nil
	}

	if cap(m.buf) < size {
		m.buf = make([]byte, size)
	} else {
		m.buf = m.buf[:size]
	}

	n, err := m.pbpts.MarshalToSizedBuffer(m.buf)
	if err != nil {
		return nil, err
	}
	return m.buf[:n], nil
}

// Hand the encoded allocation directly to its single owner. Subsequent batches
// must allocate their own bytes; retries never observe a reused scratch buffer.
func (m *marshaler) marshalOwned(pts []*point.Point) ([]byte, error) {
	payload, err := m.marshal(pts)
	m.buf = nil
	return payload, err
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
	sender.queueMu.Unlock()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		sender.queueMu.Lock()
		empty := sender.queueBytes == 0
		sender.queueMu.Unlock()
		if empty {
			break
		}
		select {
		case <-ctx.Done():
			sender.cancel()
			sender.workers.Wait()
			return
		case <-sender.space:
		case <-ticker.C:
		}
	}
	sender.cancel()
	sender.workers.Wait()
}
func Close(ctx context.Context) { globalSender.Close(ctx) }

func FeedSelectedPoint(name string, cat point.Category, data []*point.Point) error {
	return globalSender.feedWithSampling(name, cat, data, false)
}
