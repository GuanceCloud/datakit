// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package endpoint

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
)

const (
	maxUploadResponse = 64 << 10
	maxUploadBackoff  = time.Minute
	maxRetryAfter     = 5 * time.Minute
)

// Keep transport errors available to errors.Is/As without exposing URLs or
// response bodies when callers log the error.
type uploadError struct {
	reason string
	cause  error
}

func (e *uploadError) Error() string { return "upload failed: " + e.reason }
func (e *uploadError) Unwrap() error { return e.cause }

func (ep *EndPoint) sendUpload(req *http.Request, p *writePayloadRequest) (*http.Response, []byte, error) {
	ctx, cancel := context.WithCancel(req.Context())
	defer cancel()
	exit := datakit.Exit.Wait()
	if p.shutdownDrain {
		// NoWAL callers with an explicit context own their shutdown budget.
		exit = nil
	}
	go func() {
		select {
		case <-exit:
			cancel()
		case <-ctx.Done():
		}
	}()
	req = req.WithContext(ctx)

	var (
		resp   *http.Response
		body   []byte
		err    error
		result string
	)
	attempts := max(1, ep.maxRetryCount)
	for attempt := 0; attempt < attempts; attempt++ {
		// Retry-After also applies to a later FC replay or a new package.
		for {
			if err := waitUpload(ctx, exit, time.Until(time.Unix(0, ep.uploadRetryAt.Load()))); err != nil {
				return nil, nil, &uploadError{reason: "canceled", cause: err}
			}
			// An in-flight request may extend the deadline while we wait.
			if time.Now().UnixNano() >= ep.uploadRetryAt.Load() {
				break
			}
		}
		if attempt > 0 {
			req.Body, err = req.GetBody()
			if err != nil {
				return nil, nil, &uploadError{reason: "request_body", cause: ErrDirtyUpload}
			}
		}
		if attempt > 0 || p.cacheClean {
			httpRetry.WithLabelValues(p.api, ep.owner, "upload").Inc()
		}
		resp, body, result, err = ep.uploadWithRouting(req, p.api)
		uploadRequests.WithLabelValues(result).Inc()
		ep.logUpload(req, p, resp, len(body), attempt, result, err)
		if err == nil || errors.Is(err, ErrWritePoints4XX) || errors.Is(err, ErrDirtyUpload) {
			return resp, body, err
		}

		if resp != nil {
			if delay := parseRetryAfter(resp.Header.Get("Retry-After"), time.Now()); delay > 0 {
				until := time.Now().Add(delay).UnixNano()
				for old := ep.uploadRetryAt.Load(); old < until; old = ep.uploadRetryAt.Load() {
					if ep.uploadRetryAt.CompareAndSwap(old, until) {
						break
					}
				}
			}
		}
		if attempt+1 < attempts {
			if waitErr := waitUpload(ctx, exit, ep.uploadBackoff(attempt)); waitErr != nil {
				return resp, body, &uploadError{reason: "canceled", cause: waitErr}
			}
		}
	}
	return resp, body, &uploadError{reason: result, cause: err}
}

func (ep *EndPoint) uploadOnce(req *http.Request, router *edgeFlowRouter) (*http.Response, []byte, string, error) {
	resp, err := ep.doSendReq(req, true)
	if router != nil {
		router.observe(resp)
	}
	if isDirtyUploadError(err) {
		return resp, nil, "invalid_request", ErrDirtyUpload
	}
	if err != nil {
		return resp, nil, "network_error", err
	}
	if resp == nil {
		return nil, nil, "network_error", ErrRequestTerminated
	}
	body, result, err := readUploadResponse(resp, req.URL.Path)
	return resp, body, result, err
}

func waitUpload(ctx context.Context, exit <-chan any, delay time.Duration) error {
	select {
	case <-exit:
		return context.Canceled
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-exit:
		return context.Canceled
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (ep *EndPoint) uploadBackoff(attempt int) time.Duration {
	delay := min(max(ep.retryDelay, 0), maxUploadBackoff)
	for i := 0; i < attempt && delay < maxUploadBackoff; i++ {
		delay = min(delay*2, maxUploadBackoff)
	}
	if delay > 0 {
		delay = min(delay+time.Duration(rand.Int64N(int64(delay/4)+1)), maxUploadBackoff)
	}
	return delay
}

func parseRetryAfter(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
		return time.Duration(min(max(seconds, 0), int64(maxRetryAfter/time.Second))) * time.Second
	}
	if until, err := http.ParseTime(value); err == nil {
		return min(max(until.Sub(now), 0), maxRetryAfter)
	}
	return 0
}

func readUploadResponse(resp *http.Response, path string) ([]byte, string, error) {
	var body []byte
	var readErr error
	if resp.Body != nil {
		defer resp.Body.Close() //nolint:errcheck
		body, readErr = io.ReadAll(io.LimitReader(resp.Body, maxUploadResponse+1))
	}
	switch {
	case resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode/100 == 5:
		return body, "retryable_status", fmt.Errorf("HTTP status %d", resp.StatusCode)
	case resp.StatusCode/100 == 4:
		return body, "permanent_status", ErrWritePoints4XX
	case resp.StatusCode/100 != 2:
		return body, "unexpected_status", fmt.Errorf("HTTP status %d", resp.StatusCode)
	case readErr != nil:
		return body, "read_error", readErr
	case len(body) > maxUploadResponse:
		return body, "response_too_large", fmt.Errorf("upload response exceeds %d bytes", maxUploadResponse)
	}

	ct, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	data := bytes.TrimSpace(bytes.TrimPrefix(bytes.TrimSpace(body), []byte("\xef\xbb\xbf")))
	prefix := strings.ToLower(string(data[:min(len(data), 512)]))
	if ct == "text/html" || ct == "application/xhtml+xml" ||
		strings.HasPrefix(prefix, "<!doctype html") || strings.HasPrefix(prefix, "<html") ||
		resp.Header.Get("CF-Mitigated") == "challenge" {
		return body, "invalid_response", fmt.Errorf("unexpected HTML upload response")
	}
	// Point ingestion and aggregation return empty bodies or JSON. Dynamic APIs
	// retain their own response formats; HTML is never an upload acknowledgement.
	jsonResponse := strings.HasPrefix(path, "/v1/write/") || path == datakit.Aggregate ||
		path == datakit.TailSampling || path == datakit.TailSamplingV2 || ct == "application/json" || strings.HasSuffix(ct, "+json")
	if len(data) > 0 && jsonResponse {
		if !json.Valid(data) {
			return body, "invalid_response", fmt.Errorf("invalid JSON upload response")
		}
		if data[0] == '{' {
			var result struct {
				Code json.RawMessage `json:"error_code"`
			}
			if err := json.Unmarshal(data, &result); err != nil {
				return body, "invalid_response", err
			}
			if len(result.Code) > 0 && string(result.Code) != "null" {
				var code string
				if err := json.Unmarshal(result.Code, &code); err != nil || (code != "" && code != "dataway.cached") {
					return body, "invalid_response", fmt.Errorf("non-success upload error_code")
				}
			}
		}
	}
	return body, "accepted", nil
}

func (ep *EndPoint) logUpload(req *http.Request, p *writePayloadRequest, resp *http.Response, size, attempt int, result string, err error) {
	host := req.URL.Host
	status, ct, ray := 0, "", ""
	if resp != nil {
		if ep.edgeflow != nil && resp.Request != nil {
			host = resp.Request.URL.Host
		}
		status = resp.StatusCode
		ct = resp.Header.Get("Content-Type")
		ray = resp.Header.Get("CF-Ray")
	}
	const format = "upload host=%q api=%q pkg_id=%q cache_retry=%t attempt=%d status=%d result=%s content_type=%q response_bytes=%d cf_ray=%q"
	args := []any{host, p.api, boundedUploadField(req.Header.Get("X-Pkg-Id")), p.cacheClean, attempt + 1,
		status, result, boundedUploadField(ct), size, boundedUploadField(ray)}
	if err == nil {
		l.Debugf(format, args...)
		return
	}
	now, last := time.Now().UnixNano(), ep.uploadLogAt.Load()
	if now-last >= int64(30*time.Second) && ep.uploadLogAt.CompareAndSwap(last, now) {
		l.Errorf(format, args...)
	}
}

func boundedUploadField(s string) string { return s[:min(len(s), 128)] }
