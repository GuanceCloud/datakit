// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package logging

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const MaxEntryBytes = 4 << 20

var errJSONLimit = errors.New("cloud logging JSON value exceeds size limit")

// boundedDecoder limits bytes read before Decode/Token can allocate a large
// value. Read-ahead retained by encoding/json is included in the next budget.
// It never buffers a complete response, only at most a bounded JSON value.
type boundedDecoder struct {
	*json.Decoder
	reader *budgetReader
}

type budgetReader struct {
	io.Reader
	read, limit int64
}

func (r *budgetReader) Read(p []byte) (int, error) {
	remaining := r.limit - r.read
	if remaining <= 0 {
		return 0, errJSONLimit
	}
	if int64(len(p)) > remaining {
		p = p[:remaining]
	}
	n, err := r.Reader.Read(p)
	r.read += int64(n)
	return n, err
}

func newBoundedDecoder(r io.Reader) *boundedDecoder {
	reader := &budgetReader{Reader: r}
	return &boundedDecoder{Decoder: json.NewDecoder(reader), reader: reader}
}

func (d *boundedDecoder) resetBudget() { d.reader.limit = d.InputOffset() + MaxEntryBytes }
func (d *boundedDecoder) decode(v any) error {
	d.resetBudget()
	if err := d.Decoder.Decode(v); err != nil {
		return err
	}
	if d.InputOffset() > d.reader.limit {
		return errJSONLimit
	}
	return nil
}
func (d *boundedDecoder) token() (json.Token, error) {
	d.resetBudget()
	v, err := d.Decoder.Token()
	if err == nil && d.InputOffset() > d.reader.limit {
		err = errJSONLimit
	}
	return v, err
}
func (d *boundedDecoder) more() bool { d.resetBudget(); return d.More() }
func (d *boundedDecoder) delim(want json.Delim) error {
	got, err := d.token()
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("unexpected cloud logging JSON delimiter (expected %c)", want)
	}
	return nil
}
func (d *boundedDecoder) finish() error {
	var trailing json.RawMessage
	if err := d.decode(&trailing); !errors.Is(err, io.EOF) {
		if err != nil {
			return err
		}
		return errors.New("unexpected trailing cloud logging JSON")
	}
	return nil
}

// WalkEntries delivers entries serially. The callback may block for downstream
// backpressure. Its entry must not be retained after the callback returns.
func WalkEntries(ctx context.Context, client *http.Client, cfg Config, start, end time.Time, visit func(*Entry) error) error {
	if cfg.ProjectID == "" || cfg.ClusterName == "" || cfg.Location == "" || client == nil || visit == nil {
		return errors.New("cloud logging requires project, cluster, location, HTTP client and callback")
	}
	if cfg.Endpoint == "" {
		cfg.Endpoint = DefaultEndpoint
	}
	filter := fmt.Sprintf(`resource.type="k8s_container" AND resource.labels.cluster_name=%q AND resource.labels.location=%q AND timestamp>=%q AND timestamp<%q AND (logName=%q OR logName=%q)`,
		cfg.ClusterName, cfg.Location, start.UTC().Format(time.RFC3339Nano), end.UTC().Format(time.RFC3339Nano),
		"projects/"+cfg.ProjectID+"/logs/stdout", "projects/"+cfg.ProjectID+"/logs/stderr")
	request := ListRequest{ResourceNames: []string{"projects/" + cfg.ProjectID}, Filter: filter, OrderBy: "timestamp desc", PageSize: 1000}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		resp, err := requestPage(ctx, client, cfg.Endpoint, request)
		if err != nil {
			return err
		}
		next, err := readPage(ctx, resp.Body, visit)
		if err != nil {
			return fmt.Errorf("read cloud logging page: %w", err)
		}
		if next == "" {
			return nil
		}
		if next == request.PageToken {
			return errors.New("cloud logging returned a repeated page token")
		}
		request.PageToken = next
	}
}

func requestPage(ctx context.Context, client *http.Client, endpoint string, page ListRequest) (*http.Response, error) {
	body, err := json.Marshal(page)
	if err != nil {
		return nil, err
	}
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(endpoint, "/")+"/v2/entries:list", bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return resp, nil
		}
		_ = resp.Body.Close()
		// Do not log API bodies: they can contain original log payloads.
		if resp.StatusCode != http.StatusTooManyRequests || attempt >= 3 {
			return nil, fmt.Errorf("cloud logging API returned HTTP %d", resp.StatusCode)
		}
		delay := time.Second * time.Duration(1<<attempt)
		if seconds, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && seconds > 0 {
			delay = max(delay, time.Duration(min(seconds, 60))*time.Second)
		} else if until, err := http.ParseTime(resp.Header.Get("Retry-After")); err == nil {
			delay = max(delay, min(time.Until(until), time.Minute))
		}
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		}
	}
}

func readPage(ctx context.Context, body io.ReadCloser, visit func(*Entry) error) (string, error) {
	defer body.Close() //nolint:errcheck
	d := newBoundedDecoder(body)
	if err := d.delim('{'); err != nil {
		return "", err
	}
	var next string
	entriesSeen := false
	for d.more() {
		token, err := d.token()
		if err != nil {
			return "", err
		}
		switch token {
		case "entries":
			if entriesSeen {
				return "", errors.New("duplicate cloud logging entries member")
			}
			entriesSeen = true
			token, err = d.token()
			if err != nil {
				return "", err
			}
			if token == nil {
				continue
			}
			if token != json.Delim('[') {
				return "", errors.New("cloud logging entries must be an array")
			}
			for d.more() {
				if err := ctx.Err(); err != nil {
					return "", err
				}
				var entry Entry
				if err := d.decode(&entry); err != nil {
					return "", err
				}
				if err := visit(&entry); err != nil {
					return "", err
				}
			}
			if err := d.delim(']'); err != nil {
				return "", err
			}
		case "nextPageToken":
			if err := d.decode(&next); err != nil {
				return "", err
			}
		default:
			var ignored json.RawMessage
			if err := d.decode(&ignored); err != nil {
				return "", err
			}
		}
	}
	if err := d.delim('}'); err != nil {
		return "", err
	}
	if err := d.finish(); err != nil {
		return "", err
	}
	return next, ctx.Err()
}
