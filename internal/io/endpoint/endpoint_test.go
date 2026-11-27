// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package endpoint

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	T "testing"
	"time"

	"github.com/GuanceCloud/cliutils/logger"
	"github.com/GuanceCloud/cliutils/metrics"
	"github.com/GuanceCloud/cliutils/point"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io/compact"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

func TestEndpointRetry(t *T.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))

	urlstr := fmt.Sprintf("%s?token=abc", ts.URL)
	ep, err := NewEndpoint(urlstr, WithHTTPTrace(true))
	assert.NoError(t, err)

	req, err := http.NewRequest("POST", urlstr, nil)
	assert.NoError(t, err)

	resp, err := ep.SendReq(req)
	assert.Error(t, err)
	assert.Equal(t, 500, resp.StatusCode)
	t.Logf("resp: %+#v\nerr: %s", resp, err)
}

func TestRetryLogsExcludeCredentials(t *T.T) {
	MetricsReset()
	t.Cleanup(MetricsReset)
	var logs bytes.Buffer
	core := zapcore.NewCore(zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig()), zapcore.AddSync(&logs), zap.DebugLevel)
	original := l
	l = logger.DefaultSLogger("retry-test")
	l.SetSugar(zap.New(core).Sugar())
	t.Cleanup(func() { l = original })

	req, err := http.NewRequest(http.MethodGet, "https://example.invalid"+datakit.TokenCheck+"/test-path-secret?token=test-query-secret", nil)
	require.NoError(t, err)
	attempts := 0
	transport := uploadTestTransport(func(r *http.Request) (*http.Response, error) {
		attempts++
		assert.Equal(t, datakit.TokenCheck+"/test-path-secret", r.URL.Path)
		assert.Equal(t, "test-query-secret", r.URL.Query().Get("token"))
		return nil, errors.New("test-transport-secret")
	})
	ep := EndPoint{maxRetryCount: 2}
	ep.httpCli.Store(&http.Client{Transport: transport})
	_, err = ep.SendReq(req)
	require.EqualError(t, err, "all-retry-failed")
	require.Equal(t, 2, attempts)
	assert.Contains(t, logs.String(), datakit.TokenCheck)
	assert.Contains(t, logs.String(), "request attempt 2")
	assert.NotContains(t, logs.String(), "test-path-secret")
	assert.NotContains(t, logs.String(), "test-query-secret")
	assert.NotContains(t, logs.String(), "test-transport-secret")
}

func TestEndpointRetryStopsOnContextCancellation(t *T.T) {
	requestStarted := make(chan struct{})
	var requests atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if requests.Add(1) == 1 {
			close(requestStarted)
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer ts.Close()

	ep, err := NewEndpoint(ts.URL+"?token=abc",
		WithMaxRetryCount(10),
		WithRetryDelay(2*time.Second),
	)
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL, nil)
	require.NoError(t, err)

	resultCh := make(chan error, 1)
	go func() {
		_, err := ep.SendReq(req)
		resultCh <- err
	}()

	select {
	case <-requestStarted:
		cancel()
	case <-time.After(time.Second):
		t.Fatal("request did not start")
	}

	select {
	case err := <-resultCh:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(500 * time.Millisecond):
		t.Fatal("retry did not stop after context cancellation")
	}
	assert.Equal(t, int32(1), requests.Load())
}

func TestEndpointMetrics(t *T.T) {
	t.Run("5xx-request", func(t *T.T) {
		MetricsReset()
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))

		reg := prometheus.NewRegistry()
		reg.MustRegister(Metrics()...)

		t.Cleanup(func() {
			ts.Close()
		})

		api := "/some/path"
		urlstr := fmt.Sprintf("%s%s?token=abc", ts.URL, api)
		ep, err := NewEndpoint(urlstr, WithHTTPTrace(true))
		assert.NoError(t, err)

		req, err := http.NewRequest("POST", urlstr, nil)
		assert.NoError(t, err)

		_, err = ep.SendReq(req)
		if err != nil {
			t.Logf("%s", err)
		}

		mfs, err := reg.Gather()
		assert.NoError(t, err)

		m := metrics.GetMetricOnLabels(mfs,
			`datakit_io_http_retry_total`,
			api, "NOT-SET",
			http.StatusText(http.StatusInternalServerError))

		t.Logf("get metrics:\n%s", metrics.MetricFamily2Text(mfs))

		assert.Equal(t, float64(DefaultRetryCount), m.GetCounter().GetValue())
	})

	t.Run("new", func(t *T.T) {
		ep, err := NewEndpoint("https://openway.guance.com?token=tkn_for_testing", nil)

		assert.NoError(t, err)

		assert.Equal(t, "https", ep.scheme)
		assert.Equal(t, "tkn_for_testing", ep.Token)
		assert.Equal(t, "openway.guance.com", ep.Host)
		assert.Equal(t, "openway.guance.com", ep.Hostname)
		assert.Equal(t, 0, len(ep.CategoryURL))
	})

	t.Run("IPv6 hostname", func(t *T.T) {
		ep, err := NewEndpoint("https://[2001:db8::10]:9528?token=tkn_for_testing")
		require.NoError(t, err)
		assert.Equal(t, "[2001:db8::10]:9528", ep.Host)
		assert.Equal(t, "2001:db8::10", ep.Hostname)
	})

	t.Run("write-points-4xx", func(t *T.T) {
		MetricsReset()
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(r.Body)
			assert.NoError(t, err)

			defer r.Body.Close()

			npts, err := strconv.ParseInt(r.Header.Get("X-Points"), 10, 64)
			assert.NoError(t, err)
			assert.True(t, npts > 0)

			for k := range r.Header {
				t.Logf("%s: %s", k, r.Header.Get(k))
			}

			assert.Equal(t, `test-1 f1=1i,f2=false 123
test-2 f1=1i,f2=false 123
`, string(body))

			t.Logf("body: %q", body)

			time.Sleep(time.Second) // intended

			w.WriteHeader(http.StatusBadRequest)
		}))

		reg := prometheus.NewRegistry()
		reg.MustRegister(Metrics()...)

		urlstr := fmt.Sprintf("%s?token=abc", ts.URL)
		ep, err := NewEndpoint(urlstr, WithAPIs([]string{datakit.Metric}))
		assert.NoError(t, err)

		w := compact.GetWriter(
			compact.WithCompression(compact.CompressionGzip),
			compact.WithPoints([]*point.Point{
				point.NewPoint("test-1", point.NewKVs(map[string]any{"f1": 1, "f2": false}), point.WithTime(time.Unix(0, 123))),
				point.NewPoint("test-2", point.NewKVs(map[string]any{"f1": 1, "f2": false}), point.WithTime(time.Unix(0, 123))),
			}),
			compact.WithHTTPEncoding(point.LineProtocol),
			compact.WithCategory(point.Metric))
		defer compact.PutWriter(w)

		assert.NoError(t, ep.writePoints(w))

		mfs, err := reg.Gather()
		require.NoError(t, err)
		t.Logf("get metrics:\n%s", metrics.MetricFamily2Text(mfs))

		m := metrics.GetMetricOnLabels(mfs,
			`datakit_io_endpoint_api_latency_seconds`,
			point.Metric.URL(), "NOT-SET",
			http.StatusText(http.StatusBadRequest))
		assert.Equal(t, uint64(1), m.GetSummary().GetSampleCount())
		assert.True(t, m.GetSummary().GetSampleSum() > 0.0)

		m = metrics.GetMetricOnLabels(mfs,
			`datakit_io_endpoint_point_total`,
			point.Metric.String(), "NOT-SET",
			http.StatusText(http.StatusBadRequest))
		assert.Equal(t, 2.0, m.GetCounter().GetValue())

		m = metrics.GetMetricOnLabels(mfs,
			`datakit_io_endpoint_point_bytes_total`,
			point.Metric.String(),
			"gzip", "NOT-SET",
			http.StatusText(http.StatusBadRequest))
		assert.True(t, m.GetCounter().GetValue() > 0)

		t.Cleanup(func() {
			ts.Close()
		})
	})

	t.Run("write-n-points-ok", func(t *T.T) {
		MetricsReset()
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(r.Body)
			defer r.Body.Close()
			assert.NoError(t, err)

			for k := range r.Header {
				t.Logf("%s: %s", k, r.Header.Get(k))
			}

			assert.Equal(t, []byte(`test-1 f1=1i,f2=false 123
test-2 f1=1i,f2=false 123
`), body)

			t.Logf("body: %q", body)

			time.Sleep(time.Second) // intended

			w.WriteHeader(200)
		}))

		time.Sleep(time.Second)

		urlstr := fmt.Sprintf("%s?token=abc", ts.URL)
		ep, err := NewEndpoint(urlstr, WithAPIs([]string{datakit.Metric}))
		assert.NoError(t, err)

		reg := prometheus.NewRegistry()
		reg.MustRegister(Metrics()...)

		w := compact.GetWriter(
			compact.WithCategory(point.Metric),
			compact.WithPoints([]*point.Point{
				point.NewPoint("test-1", point.NewKVs(map[string]any{"f1": 1, "f2": false}), point.WithTime(time.Unix(0, 123))),
				point.NewPoint("test-2", point.NewKVs(map[string]any{"f1": 1, "f2": false}), point.WithTime(time.Unix(0, 123))),
			}),
			compact.WithHTTPEncoding(point.LineProtocol),
			compact.WithCompression(compact.CompressionGzip),
		)
		defer compact.PutWriter(w)

		assert.NoError(t, ep.writePoints(w))

		mfs, err := reg.Gather()
		require.NoError(t, err)

		t.Logf("metric: %s", metrics.MetricFamily2Text(mfs))

		m := metrics.GetMetricOnLabels(mfs,
			`datakit_io_endpoint_api_latency_seconds`,
			point.Metric.URL(), "NOT-SET",
			http.StatusText(http.StatusOK))
		assert.Equal(t, uint64(1), m.GetSummary().GetSampleCount())
		assert.True(t, m.GetSummary().GetSampleSum() > 0.0)

		m = metrics.GetMetricOnLabels(mfs,
			`datakit_io_endpoint_point_total`,
			point.Metric.String(), "NOT-SET",
			http.StatusText(http.StatusOK))
		assert.Equal(t, 2.0, m.GetCounter().GetValue())

		m = metrics.GetMetricOnLabels(mfs,
			`datakit_io_endpoint_point_bytes_total`,
			point.Metric.String(),
			"gzip", "NOT-SET",
			http.StatusText(http.StatusOK))
		assert.True(t, m.GetCounter().GetValue() > 0)

		t.Cleanup(func() {
			ts.Close()
		})
	})

	t.Run("with-proxy", func(t *T.T) {
		MetricsReset()
		backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(r.Body)
			assert.NoError(t, err)

			t.Logf("proxed request headers: %+#v", r.Header)
			assert.NotEmptyf(t, r.Header.Get(`X-Forwarded-For`), "got nothing on header X-Forwarded-For")

			defer r.Body.Close()

			assert.Equal(t, []byte(`test-1 f1=1i,f2=false 123
test-2 f1=1i,f2=false 123
`), body)

			t.Logf("body: %q", body)

			time.Sleep(time.Second) // intended

			w.WriteHeader(200)
		}))
		defer backend.Close()

		backendURL, err := url.Parse(backend.URL)
		assert.NoError(t, err)
		proxyHandler := httputil.NewSingleHostReverseProxy(backendURL)
		frontend := httptest.NewServer(proxyHandler)
		defer frontend.Close()

		urlstr := fmt.Sprintf("%s?token=abc", backend.URL)
		ep, err := NewEndpoint(urlstr, WithAPIs([]string{datakit.Metric}), WithProxy(frontend.URL))
		assert.NoError(t, err)

		w := compact.GetWriter(
			compact.WithCategory(point.Metric),
			compact.WithPoints([]*point.Point{
				point.NewPoint("test-1", point.NewKVs(map[string]any{"f1": 1, "f2": false}), point.WithTime(time.Unix(0, 123))),
				point.NewPoint("test-2", point.NewKVs(map[string]any{"f1": 1, "f2": false}), point.WithTime(time.Unix(0, 123))),
			}),
			compact.WithHTTPEncoding(point.LineProtocol),
			compact.WithCompression(compact.CompressionGzip))
		defer compact.PutWriter(w)

		reg := prometheus.NewRegistry()
		reg.MustRegister(Metrics()...)

		assert.NoError(t, ep.writePoints(w))

		mfs, err := reg.Gather()
		assert.NoError(t, err)

		t.Logf("metric: %s", metrics.MetricFamily2Text(mfs))

		m := metrics.GetMetricOnLabels(mfs,
			`datakit_io_endpoint_api_latency_seconds`,
			point.Metric.URL(), "NOT-SET",
			http.StatusText(http.StatusOK))
		assert.Equal(t, uint64(1), m.GetSummary().GetSampleCount())
		assert.True(t, m.GetSummary().GetSampleSum() > 0.0)

		m = metrics.GetMetricOnLabels(mfs,
			`datakit_io_endpoint_point_total`,
			point.Metric.String(), "NOT-SET",
			http.StatusText(http.StatusOK))
		assert.Equal(t, 2.0, m.GetCounter().GetValue())

		m = metrics.GetMetricOnLabels(mfs,
			`datakit_io_endpoint_point_bytes_total`,
			point.Metric.String(),
			"gzip", "NOT-SET",
			http.StatusText(http.StatusOK))
		assert.True(t, m.GetCounter().GetValue() > 0)

		t.Cleanup(func() {
			MetricsReset()
		})
	})

	t.Run("write-aggr-data-records-endpoint-metrics", func(t *T.T) {
		MetricsReset()
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, datakit.Aggregate, r.URL.Path)
			w.WriteHeader(http.StatusOK)
		}))
		defer ts.Close()

		reg := prometheus.NewRegistry()
		reg.MustRegister(Metrics()...)

		urlstr := fmt.Sprintf("%s?token=abc", ts.URL)
		ep, err := NewEndpoint(urlstr, WithAPIs([]string{datakit.Aggregate}))
		require.NoError(t, err)

		resp, body, err := ep.WriteAggrData(&AggrData{
			API:             datakit.Aggregate,
			Category:        point.SMetric,
			ContentType:     "application/x-protobuf",
			ContentEncoding: "identity",
			Body:            []byte("mock-aggr-payload"),
			RawLen:          len("mock-aggr-payload"),
			Points:          3,
		})
		require.NoError(t, err)
		require.NotNil(t, resp)
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Empty(t, body)

		mfs, err := reg.Gather()
		require.NoError(t, err)

		m := metrics.GetMetricOnLabels(mfs,
			`datakit_io_endpoint_api_latency_seconds`,
			datakit.Aggregate, "NOT-SET",
			http.StatusText(http.StatusOK))
		require.NotNil(t, m)
		assert.Equal(t, uint64(1), m.GetSummary().GetSampleCount())

		m = metrics.GetMetricOnLabels(mfs,
			`datakit_io_endpoint_point_total`,
			point.Metric.String(), "NOT-SET",
			http.StatusText(http.StatusOK))
		require.NotNil(t, m)
		assert.Equal(t, 3.0, m.GetCounter().GetValue())

		m = metrics.GetMetricOnLabels(mfs,
			`datakit_io_endpoint_point_bytes_total`,
			point.Metric.String(),
			"identity", "NOT-SET",
			http.StatusText(http.StatusOK))
		require.NotNil(t, m)
		assert.True(t, m.GetCounter().GetValue() > 0)
	})
}

func TestRetryGetBodyNil(t *T.T) {
	bodyText := `观测云提供快速实现系统可观测的解决方案，满足云、云原生、应用和业务上的监测需求。
通过自定义监测方案，实现实时可交互仪表板、高效观测基础设施、全链路应用性能可观测等功能，保障系统稳定性`

	reqCnt := 5

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, err := io.ReadAll(req.Body)
		assert.NoError(t, err)
		assert.Equal(t, bodyText, string(b))

		t.Logf("body: %s, retry: %d", string(b), reqCnt)

		reqCnt--
		if reqCnt > 0 {
			w.WriteHeader(http.StatusInternalServerError)
		} else {
			w.WriteHeader(http.StatusOK)
			_, err := io.WriteString(w, "It works")
			assert.NoError(t, err)
		}
	}))

	time.Sleep(time.Second)

	dw := fmt.Sprintf("%s?token=abc", ts.URL)
	ep, err := NewEndpoint(dw, WithHTTPTrace(true),
		WithMaxRetryCount(reqCnt),
		WithRetryDelay(time.Millisecond*100),
	)
	assert.NoError(t, err)

	req, err := http.NewRequest(http.MethodPost, dw, bufio.NewReader(strings.NewReader(bodyText)))
	assert.NoError(t, err)

	// Because the body is not any of *bytes.Buffer, *bytes.Reader and *strings.Reader, but a *bufio.Reader,
	// so req.GetBody is nil
	assert.Nil(t, req.GetBody, "expect req.GetBody nil")

	resp, err := ep.SendReq(req)
	assert.NoErrorf(t, err, "endpoint: %+#v", ep)

	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestEndpointFailedRequest(t *T.T) {
	t.Skip() // only for feature test

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))

	urlstr := fmt.Sprintf("%s?token=abc", ts.URL)
	ep, err := NewEndpoint(urlstr, WithHTTPTrace(true))
	assert.NoError(t, err)

	req, err := http.NewRequest("POST", urlstr, nil)
	assert.NoError(t, err)
	for {
		resp, err := ep.SendReq(req)
		t.Logf("sendReq: %v, resp: %+#v", err, resp)
		time.Sleep(time.Second)
	}
}
