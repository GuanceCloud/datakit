// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package logging

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWalkEntriesKeepsWindowAcrossEmptyPages(t *testing.T) {
	var requests []ListRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req ListRequest
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		requests = append(requests, req)
		switch req.PageToken {
		case "":
			_, _ = io.WriteString(w, `{"entries":[{"insertId":"a"}],"nextPageToken":"empty"}`)
		case "empty":
			_, _ = io.WriteString(w, `{"nextPageToken":"last","entries":[]}`)
		case "last":
			_, _ = io.WriteString(w, `{"entries":[{"insertId":"b"}]}`)
		default:
			t.Error("unexpected page token")
		}
	}))
	defer srv.Close()
	var got []string
	cfg := Config{ProjectID: "p", ClusterName: "c", Location: "l", Endpoint: srv.URL}
	require.NoError(t, WalkEntries(context.Background(), srv.Client(), cfg, time.Unix(1, 0), time.Unix(2, 0), func(e *Entry) error { got = append(got, e.InsertID); return nil }))
	require.Equal(t, []string{"a", "b"}, got)
	require.Len(t, requests, 3)
	for _, req := range requests {
		assert.Equal(t, requests[0].Filter, req.Filter)
		assert.Equal(t, 1000, req.PageSize)
		assert.Equal(t, "timestamp desc", req.OrderBy)
	}
}

func TestReadPageLimitsValuesAndStopsAtCallback(t *testing.T) {
	for _, body := range []string{
		`{"entries":[{"textPayload":"` + strings.Repeat("x", MaxEntryBytes) + `"}]}`,
		`{"entries":[],"unknown":"` + strings.Repeat("x", MaxEntryBytes) + `"}`,
		`{"` + strings.Repeat("k", MaxEntryBytes) + `":0}`,
	} {
		_, err := readPage(context.Background(), io.NopCloser(strings.NewReader(body)), func(*Entry) error { return nil })
		require.ErrorIs(t, err, errJSONLimit)
	}
	stopped := errors.New("stop at downstream")
	visited := 0
	_, err := readPage(context.Background(), io.NopCloser(strings.NewReader(`{"entries":[{},{}],"nextPageToken":"next"}`)), func(*Entry) error { visited++; return stopped })
	require.ErrorIs(t, err, stopped)
	require.Equal(t, 1, visited)
}

func TestReadPageDoesNotWaitForWholePage(t *testing.T) {
	reader, writer := io.Pipe()
	reached := make(chan struct{})
	written := make(chan struct{})
	go func() {
		defer close(written)
		defer writer.Close()
		_, _ = io.WriteString(writer, `{"entries":[{"insertId":"first"}`)
		<-reached
		_, _ = io.WriteString(writer, `,{"insertId":"second"}]}`)
	}()
	var got []string
	_, err := readPage(context.Background(), reader, func(e *Entry) error {
		got = append(got, e.InsertID)
		if e.InsertID == "first" {
			close(reached)
		}
		return nil
	})
	require.NoError(t, err)
	<-written
	assert.Equal(t, []string{"first", "second"}, got)
}

func TestReadPageRejectsIncompleteResponse(t *testing.T) {
	for _, body := range []string{`{"entries":[{}`, `{"entries":{}}`, `{"entries":[],"entries":[]}`, `{"entries":[]} {}`, `{"entries":[]} garbage`} {
		_, err := readPage(context.Background(), io.NopCloser(strings.NewReader(body)), func(*Entry) error { return nil })
		require.Error(t, err, body)
	}
}

func TestWalkEntriesCancelsRateLimitWait(t *testing.T) {
	requested := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(429)
		close(requested)
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- WalkEntries(ctx, srv.Client(), Config{ProjectID: "p", ClusterName: "c", Location: "l", Endpoint: srv.URL}, time.Now(), time.Now(), func(*Entry) error { return nil })
	}()
	<-requested
	cancel()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("rate-limit wait ignored cancellation")
	}
}
