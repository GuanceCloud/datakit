// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package endpoint

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/GuanceCloud/cliutils"
	"github.com/GuanceCloud/cliutils/logger"
	"github.com/GuanceCloud/cliutils/point"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io/compact"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

func TestUploadResponses(t *testing.T) {
	t.Cleanup(MetricsReset)
	for _, tc := range []struct {
		name, contentType, body string
		status                  int
		accepted, permanent     bool
	}{
		{name: "empty", status: 200, accepted: true},
		{name: "json", status: 200, body: `{}`, accepted: true},
		{name: "cached", status: 200, body: `{"error_code":"dataway.cached"}`, accepted: true},
		{name: "empty-code", status: 200, body: `{"error_code":""}`, accepted: true},
		{name: "null-code", status: 200, body: `{"error_code":null}`, accepted: true},
		{name: "html", status: 200, contentType: "text/html; charset=utf-8", body: "<html>blocked</html>"},
		{name: "html-without-type", status: 200, body: " \n<!DOCTYPE html><html>blocked</html>"},
		{name: "xhtml", status: 200, contentType: "application/xhtml+xml", body: "<html/>"},
		{name: "error-json", status: 200, body: `{"error_code":"blocked"}`},
		{name: "numeric-code", status: 200, body: `{"error_code":500}`},
		{name: "invalid-json", status: 200, body: `{"error_code":`},
		{name: "truncated", status: 200, body: "x"},
		{name: "body-timeout", status: 200},
		{name: "disconnect", status: 0},
		{name: "rate-limit", status: 429},
		{name: "request-timeout", status: 408},
		{name: "server-error", status: 503},
		{name: "redirect", status: 302},
		{name: "redirect-post", status: 307},
		{name: "redirect-without-location", status: 307},
		{name: "bad-request", status: 400, permanent: true},
		{name: "forbidden", status: 403, permanent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var redirected atomic.Int32
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				if r.URL.Path == "/login" {
					redirected.Add(1)
					_, _ = io.WriteString(w, "<html>login</html>")
					return
				}
				w.Header().Set("Content-Type", tc.contentType)
				if tc.name == "disconnect" {
					conn, _, err := w.(http.Hijacker).Hijack()
					assert.NoError(t, err)
					_ = conn.Close()
					return
				}
				if tc.name == "body-timeout" {
					w.Header().Set("Content-Length", "100")
					w.WriteHeader(200)
					w.(http.Flusher).Flush()
					<-r.Context().Done()
					return
				}
				if tc.name == "truncated" {
					w.Header().Set("Content-Length", "100")
				}
				if strings.HasPrefix(tc.name, "redirect") && tc.name != "redirect-without-location" {
					w.Header().Set("Location", "/login")
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer ts.Close()

			for _, cat := range []point.Category{point.Logging, point.Metric, point.Tracing, point.Object} {
				ep, err := NewEndpoint(ts.URL+"?token=secret", WithAPIs([]string{cat.URL()}), WithMaxRetryCount(1), WithHTTPTimeout(100*time.Millisecond))
				require.NoError(t, err)
				b := uploadTestBody(cat)
				err = ep.WritePointData(&compact.Writer{}, b)
				ep.CloseIdleConnections()
				switch {
				case tc.accepted:
					require.NoError(t, err, cat)
				case tc.permanent:
					require.ErrorIs(t, err, ErrWritePoints4XX, cat)
				default:
					require.Error(t, err, cat)
					assert.NotErrorIs(t, err, ErrWritePoints4XX, cat)
				}
			}
			assert.Zero(t, redirected.Load())
		})
	}
}

func TestUploadRetries(t *testing.T) {
	for _, status := range []int{200, 302, 408, 429, 503, 400} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var requests atomic.Int32
			var ids []string
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				assert.Equal(t, "audit value=1i", string(body))
				ids = append(ids, r.Header.Get("X-Pkg-Id"))
				if requests.Add(1) <= 2 {
					w.WriteHeader(status)
					if status == 200 {
						_, _ = io.WriteString(w, "<html>blocked</html>")
					}
				}
			}))
			defer ts.Close()
			ep, err := NewEndpoint(ts.URL, WithAPIs([]string{point.Logging.URL()}), WithMaxRetryCount(3), WithRetryDelay(0))
			require.NoError(t, err)
			defer ep.CloseIdleConnections()
			err = ep.WritePointData(&compact.Writer{}, uploadTestBody(point.Logging))
			if status == 400 {
				require.ErrorIs(t, err, ErrWritePoints4XX)
				assert.EqualValues(t, 1, requests.Load())
				return
			}
			require.NoError(t, err)
			assert.EqualValues(t, 3, requests.Load())
			require.Len(t, ids, 3)
			assert.NotEmpty(t, ids[0])
			assert.Equal(t, ids[0], ids[1])
			assert.Equal(t, ids[0], ids[2])
		})
	}
}

func TestUploadRetryAfter(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	for _, tc := range []struct {
		value string
		want  time.Duration
	}{
		{"2", 2 * time.Second}, {"-1", 0}, {"invalid", 0}, {"0", 0},
		{"9223372036854775807", maxRetryAfter},
		{now.Add(time.Hour).Format(http.TimeFormat), maxRetryAfter},
		{now.Add(-time.Hour).Format(http.TimeFormat), 0},
		{now.Add(3 * time.Second).Format(http.TimeFormat), 3 * time.Second},
	} {
		assert.Equal(t, tc.want, parseRetryAfter(tc.value, now), tc.value)
	}
	var requests atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer ts.Close()
	ep, err := NewEndpoint(ts.URL, WithAPIs([]string{point.Logging.URL()}), WithMaxRetryCount(1))
	require.NoError(t, err)
	defer ep.CloseIdleConnections()
	require.Error(t, ep.WritePointData(&compact.Writer{}, uploadTestBody(point.Logging)))
	assert.Greater(t, ep.uploadRetryAt.Load(), time.Now().Add(50*time.Second).UnixNano())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, _, err = ep.WriteAggrData(&AggrData{Context: ctx, API: point.Logging.URL(), Body: []byte("retry")})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.EqualValues(t, 1, requests.Load(), "a later send must also honor Retry-After")
	for _, delay := range []time.Duration{0, time.Second, time.Hour} {
		ep.retryDelay = delay
		for attempt := 0; attempt < 10; attempt++ {
			got := ep.uploadBackoff(attempt)
			assert.GreaterOrEqual(t, got, time.Duration(0))
			assert.LessOrEqual(t, got, maxUploadBackoff)
		}
	}
}

func TestUploadRetryAfterExtendedWhileWaiting(t *testing.T) {
	ep, err := NewEndpoint("http://upload.test", WithAPIs([]string{point.Logging.URL()}))
	require.NoError(t, err)
	oldExit := datakit.Exit
	t.Cleanup(func() { datakit.Exit = oldExit })
	synctest.Test(t, func(t *testing.T) {
		datakit.Exit = cliutils.NewSem()
		var requests atomic.Int32
		ep.httpCli.Load().Transport = uploadTestTransport(func(req *http.Request) (*http.Response, error) {
			requests.Add(1)
			_ = req.Body.Close()
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: http.NoBody}, nil
		})
		start := time.Now()
		ep.uploadRetryAt.Store(start.Add(10 * time.Second).UnixNano())
		done := make(chan error, 1)
		go func() { done <- ep.WritePointData(&compact.Writer{}, uploadTestBody(point.Logging)) }()
		synctest.Wait() // The upload is waiting for the original deadline.
		ep.uploadRetryAt.Store(start.Add(20 * time.Second).UnixNano())
		time.Sleep(10 * time.Second)
		synctest.Wait()
		assert.Zero(t, requests.Load(), "a newer Retry-After must extend existing waits")
		time.Sleep(10 * time.Second)
		synctest.Wait()
		require.NoError(t, <-done)
		assert.EqualValues(t, 1, requests.Load())
	})
}

type uploadTestTransport func(*http.Request) (*http.Response, error)

func (f uploadTestTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestUploadCancellation(t *testing.T) {
	for _, duringBody := range []bool{false, true} {
		t.Run(map[bool]string{false: "retry-wait", true: "response-body"}[duringBody], func(t *testing.T) {
			oldExit := datakit.Exit
			datakit.Exit = cliutils.NewSem()
			t.Cleanup(func() { datakit.Exit = oldExit })
			started := make(chan struct{})
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if duringBody {
					w.Header().Set("Content-Length", "100")
					w.WriteHeader(200)
					w.(http.Flusher).Flush()
				} else {
					w.Header().Set("Retry-After", "300")
					w.WriteHeader(503)
				}
				close(started)
				if duringBody {
					<-r.Context().Done()
				}
			}))
			defer ts.Close()
			ep, err := NewEndpoint(ts.URL, WithAPIs([]string{point.Logging.URL()}), WithMaxRetryCount(3))
			require.NoError(t, err)
			defer ep.CloseIdleConnections()
			done := make(chan error, 1)
			go func() { done <- ep.WritePointData(&compact.Writer{}, uploadTestBody(point.Logging)) }()
			<-started
			datakit.Exit.Close()
			select {
			case err := <-done:
				require.Error(t, err)
			case <-time.After(time.Second):
				t.Fatal("upload did not stop on exit")
			}
		})
	}
}

func captureUploadLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logs bytes.Buffer
	core := zapcore.NewCore(zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig()), zapcore.AddSync(&logs), zap.DebugLevel)
	oldLog := l
	l = logger.DefaultSLogger("upload-test")
	l.SetSugar(zap.New(core).Sugar())
	t.Cleanup(func() { l = oldLog })
	return &logs
}

func TestUploadLimitsAndObservability(t *testing.T) {
	MetricsReset()
	t.Cleanup(MetricsReset)
	logs := captureUploadLogs(t)
	var huge atomic.Bool
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if huge.Load() {
			_, _ = io.WriteString(w, strings.Repeat(" ", maxUploadResponse+1))
		} else {
			_, _ = io.WriteString(w, `{"error_code":"blocked","message":"secret-response"}`)
		}
	}))
	defer ts.Close()
	ep, err := NewEndpoint(ts.URL+"?token=secret-token", WithAPIs([]string{point.Logging.URL()}))
	require.NoError(t, err)
	defer ep.CloseIdleConnections()
	for i := 0; i < 10; i++ {
		b := uploadTestBody(point.Logging)
		err := ep.WritePointData(&compact.Writer{HTTPHeaders: map[string]string{"X-Token": "secret-header"}}, b)
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "secret")
	}
	assert.Equal(t, 1, strings.Count(logs.String(), `"level":"error"`), "errors should be rate limited")
	assert.NotContains(t, logs.String(), "secret")
	huge.Store(true)
	require.Error(t, ep.WritePointData(&compact.Writer{}, uploadTestBody(point.Logging)))
	reg := prometheus.NewRegistry()
	reg.MustRegister(uploadRequests)
	families, err := reg.Gather()
	require.NoError(t, err)
	require.Len(t, families, 1)
	require.Len(t, families[0].Metric, 2)
	for _, metric := range families[0].Metric {
		require.Len(t, metric.Label, 1)
		assert.Equal(t, "result", metric.Label[0].GetName())
		assert.Contains(t, []string{"invalid_response", "response_too_large"}, metric.Label[0].GetValue())
	}
}

func TestUploadDoesNotChangeOtherHTTPRequests(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/config" {
			http.Redirect(w, r, "/download", 302)
			return
		}
		_, _ = io.WriteString(w, "configuration text")
	}))
	defer ts.Close()
	ep, err := NewEndpoint(ts.URL)
	require.NoError(t, err)
	defer ep.CloseIdleConnections()
	req, err := http.NewRequest(http.MethodGet, ts.URL+"/config", nil)
	require.NoError(t, err)
	resp, err := ep.SendReq(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Equal(t, "configuration text", string(body))
	_, _, err = ep.WriteAggrData(&AggrData{API: "custom", Body: []byte("x")})
	assert.Error(t, err)
	assert.False(t, errors.Is(err, ErrWritePoints4XX))
}

func uploadTestBody(cat point.Category) *compact.Body {
	return &compact.Body{CacheData: compact.CacheData{
		Category: int32(cat), PayloadType: int32(point.LineProtocol),
		Payload: []byte("audit value=1i"), Pts: 1, RawLen: 14,
		PkgTime: uint32(time.Now().Unix()),
	}}
}
