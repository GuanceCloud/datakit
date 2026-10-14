package exporter

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSampling(t *testing.T) {
	Init(context.Background())

	s := newSampling(context.Background(), &cfg{
		samplingRate: "0.1",
	})

	var pts []*point.Point
	for i := 1; i <= 199; i++ {
		pt := point.NewPoint("a", point.NewKVs(map[string]any{"id": i}))
		pts = append(pts, pt)
	}

	newpts := s.sampling(point.Logging.String(), pts)
	assert.Equal(t, 19, len(newpts))
}

func TestSamplingPtsLess1(t *testing.T) {
	Init(context.Background())

	ePtsVec.WithLabelValues("x", point.Logging.String()).Add(1000)
	r, rmp := parseRate(
		"0.01", 1000)
	t.Logf("set samping rate %.2f pts/min", r)
	s := &sampling{
		rate:         map[string]float64{},
		ptsPerMinute: rmp,
	}
	lastStats, _ := getTotalPtsMetric()

	ePtsVec.WithLabelValues("y", point.Logging.String()).Add(2000)

	_ = s.changeRate(lastStats)

	var pts []*point.Point
	for i := 1; i <= 11; i++ {
		pt := point.NewPoint("a", point.NewKVs(map[string]any{"id": i}))
		pts = append(pts, pt)
	}

	newpts := s.sampling(point.Logging.String(), pts)
	assert.Empty(t, newpts)
}

func TestSenderFeedBatchesLargePayload(t *testing.T) {
	sender := &Sender{
		ctx:    context.Background(),
		ch:     make(chan *task, 8),
		target: buildTarget("http://127.0.0.1:9529", "http://127.0.0.1:9529"),
	}

	pts := makeTestPoints(maxPtSendCount*2 + 7)
	err := sender.feed("bpf-netlog/netflow", point.Network, pts)
	require.NoError(t, err)

	expectedSizes := []int{maxPtSendCount, maxPtSendCount, 7}
	require.Len(t, sender.ch, len(expectedSizes))

	for _, size := range expectedSizes {
		task := <-sender.ch
		require.NotNil(t, task)
		assert.Equal(t, size, task.points)
		assert.NotEmpty(t, task.payload)
		assert.Equal(t,
			"http://127.0.0.1:9529/v1/write/network?input="+url.QueryEscape("bpf-netlog/netflow"),
			task.targetURL,
		)
	}
}

func TestSenderFeedDropsWhenQueueFull(t *testing.T) {
	sender := &Sender{
		ctx:            context.Background(),
		ch:             make(chan *task, 1),
		target:         buildTarget("http://127.0.0.1:9529", "http://127.0.0.1:9529"),
		enqueueTimeout: time.Millisecond,
	}
	sender.ch <- &task{
		targetURL: "http://127.0.0.1:9529/v1/write/network?input=existing",
		points:    1, payload: []byte("existing"),
	}

	pts := makeTestPoints(1)
	start := time.Now()
	err := sender.feed("bpf-netlog/netflow", point.Network, pts)
	require.Error(t, err)
	assert.Less(t, time.Since(start), time.Second)
	assert.Nil(t, pts[0])
}

func TestSenderFeedClearsRemainingPointsWhenQueueFull(t *testing.T) {
	sender := &Sender{
		ctx:            context.Background(),
		ch:             make(chan *task, 1),
		target:         buildTarget("http://127.0.0.1:9529", "http://127.0.0.1:9529"),
		enqueueTimeout: time.Millisecond,
	}
	sender.ch <- &task{
		targetURL: "http://127.0.0.1:9529/v1/write/network?input=existing",
		points:    1, payload: []byte("existing"),
	}

	pts := makeTestPoints(maxPtSendCount + 1)
	err := sender.feed("bpf-netlog/netflow", point.Network, pts)
	require.Error(t, err)
	for i := range pts {
		assert.Nil(t, pts[i])
	}
}

func TestSenderRetriesIdenticalPayload(t *testing.T) {
	var bodies [][]byte
	sender := &Sender{retryMin: time.Millisecond, retryMax: time.Millisecond, ch: make(chan *task, 1)}
	sender.httpCli = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		require.NoError(t, req.Body.Close())
		assert.Equal(t, point.Protobuf.HTTPContentType(), req.Header.Get("Content-Type"))
		bodies = append(bodies, body)
		status := http.StatusServiceUnavailable
		if len(bodies) == 3 {
			status = http.StatusOK
		}
		return &http.Response{StatusCode: status, Body: http.NoBody}, nil
	})}
	sender.target = buildTarget("http://127.0.0.1:9529", "http://127.0.0.1:9529")
	pts := makeTestPoints(3)
	require.NoError(t, sender.feed("bpf-netlog/netflow", point.Network, pts))
	// Caller slices can be reused immediately; all attempts retain the encoding.
	for _, p := range pts {
		assert.Nil(t, p)
	}
	batch := <-sender.ch
	require.Greater(t, sender.queueBytes, 0)
	sender.deliver(context.Background(), batch)
	require.Len(t, bodies, 3)
	assert.Equal(t, bodies[0], bodies[1])
	assert.Equal(t, bodies[0], bodies[2])
	assert.Zero(t, sender.queueBytes)
}

func TestSenderMemoryBudgetIncludesInflight(t *testing.T) {
	sender := &Sender{ctx: context.Background(), ch: make(chan *task, 2), maxQueueBytes: 4}
	first := &task{payload: []byte("four"), points: 1}
	_, err := sender.enqueueTask(first)
	require.NoError(t, err)
	<-sender.ch
	reason, err := sender.enqueueTask(&task{payload: []byte("x"), points: 1})
	require.Error(t, err)
	assert.Equal(t, "byte_limit", reason)
	sender.releaseTask(first)
	assert.Zero(t, sender.queueBytes)
}

func TestSenderShutdownReleasesRetryAndQueue(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	sender := &Sender{ctx: ctx, ch: make(chan *task, 2), retryMin: time.Hour}
	sender.httpCli = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		cancel()
		return &http.Response{StatusCode: 503, Body: http.NoBody}, nil
	})}
	for i := 0; i < 2; i++ {
		_, err := sender.enqueueTask(&task{targetURL: "http://127.0.0.1/x", payload: []byte("x"), points: 1})
		require.NoError(t, err)
	}
	sender.runner(ctx)
	assert.Zero(t, sender.queueBytes)
	assert.Empty(t, sender.ch)
	_, err := sender.enqueueTask(&task{payload: []byte("x"), points: 1})
	require.Error(t, err)
}

func TestSenderPermanentBadPayloadDoesNotRetry(t *testing.T) {
	calls := 0
	sender := &Sender{httpCli: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 413, Body: http.NoBody}, nil
	})}}
	sender.deliver(context.Background(), &task{targetURL: "http://127.0.0.1/x", payload: []byte("x"), points: 1})
	assert.Equal(t, 1, calls)
}

type roundTripFunc func(req *http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func makeTestPoints(n int) []*point.Point {
	pts := make([]*point.Point, 0, n)
	for i := 1; i <= n; i++ {
		pts = append(pts, point.NewPoint("a", point.NewKVs(map[string]any{
			"id":      i,
			"service": "bench",
		})))
	}
	return pts
}

func TestSenderCloseDrainsAcceptedRetry(t *testing.T) {
	var calls atomic.Int32
	var mu sync.Mutex
	var bodies [][]byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		if calls.Add(1) == 1 {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(200)
	}))
	defer srv.Close()
	sender := NewSender(context.Background(), buildTarget(srv.URL, srv.URL), nil)
	sender.retryMin = time.Millisecond
	require.NoError(t, sender.feed("ebpf-net/httpflow", point.Network, makeTestPoints(2)))
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	sender.Close(ctx)
	require.NoError(t, ctx.Err())
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, bodies, 2)
	assert.Equal(t, bodies[0], bodies[1])
	assert.Zero(t, sender.queueBytes)
}

func TestSamplingPreservesAggregatesAndBatchIndependentRates(t *testing.T) {
	for _, rate := range []string{"0.1", "0.3", "0.6"} {
		s := newSampling(context.Background(), &cfg{samplingRate: rate})
		for _, cat := range []point.Category{point.Network, point.Metric} {
			require.Len(t, s.sampling(cat.String(), makeTestPoints(100)), 100)
		}
		kept := 0
		for i := 0; i < 100; i++ {
			kept += len(s.sampling(point.Logging.String(), makeTestPoints(1)))
		}
		r, _ := parseRate(rate, 1)
		require.Equal(t, int(r*100), kept)
	}
}

func TestMinuteSamplingBudgetCanUseSubPercentRate(t *testing.T) {
	cat := point.Logging.String()
	rates := calRate(map[string]float64{cat: 0}, map[string]float64{cat: 1_000_000}, map[string]float64{cat: 100})
	require.Equal(t, 0.0001, rates[cat])
}
