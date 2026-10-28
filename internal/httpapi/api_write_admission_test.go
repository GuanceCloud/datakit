// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package httpapi

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/GuanceCloud/cliutils"
	"github.com/GuanceCloud/cliutils/point"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
)

type admissionWriteFeeder struct {
	calls    int
	reject   int
	accepted []*point.Point
}

func (f *admissionWriteFeeder) Feed(_ point.Category, pts []*point.Point, _ []dkio.FeedOption) error {
	f.calls++
	if f.calls <= f.reject {
		return ErrWriteNotAccepted
	}
	f.accepted = append(f.accepted, pts...)
	return nil
}

func TestAPIWriteAdmissionFailureIsRetryable(t *testing.T) {
	for _, category := range []string{"network", "logging", "metric"} {
		t.Run(category, func(t *testing.T) {
			feeder := &admissionWriteFeeder{reject: 2}
			router := gin.New()
			router.POST("/v1/write/:category", (&HandlerWrapper{}).RawHTTPWrapper(nil, apiWrite, feeder))
			pts := []*point.Point{point.NewPoint("ebpf_test", point.NewKVs(map[string]any{"bytes_written": int64(71), "bytes_read": int64(35), "message": `{"schema":"ebpf_network_event/v1"}`}))}
			enc := point.GetEncoder(point.WithEncEncoding(point.Protobuf))
			defer point.PutEncoder(enc)
			bodies, err := enc.Encode(pts)
			require.NoError(t, err)
			require.Len(t, bodies, 1)
			for attempt := 0; attempt < 3; attempt++ {
				req := httptest.NewRequest(http.MethodPost, "/v1/write/"+category+"?input=ebpf-test", bytes.NewReader(bodies[0]))
				req.Header.Set("Content-Type", point.Protobuf.HTTPContentType())
				resp := httptest.NewRecorder()
				router.ServeHTTP(resp, req)
				if attempt < 2 {
					require.Equal(t, http.StatusServiceUnavailable, resp.Code, "a rejected batch cannot be acknowledged as delivered")
					require.Empty(t, feeder.accepted)
					require.NotContains(t, resp.Body.String(), "injected private")
				} else {
					require.Equal(t, http.StatusOK, resp.Code)
				}
			}
			require.Equal(t, 3, feeder.calls)
			require.Len(t, feeder.accepted, 1)
			require.Equal(t, int64(71), feeder.accepted[0].Get("bytes_written"))
			require.Equal(t, int64(35), feeder.accepted[0].Get("bytes_read"))
			if category == "logging" {
				require.Equal(t, `{"schema":"ebpf_network_event/v1"}`, feeder.accepted[0].Get("message"))
			}
		})
	}
}

func TestAPIWriteDryRunAndDecodeFailureDoNotFeed(t *testing.T) {
	feeder := &admissionWriteFeeder{reject: 10}
	router := gin.New()
	router.POST("/v1/write/:category", (&HandlerWrapper{}).RawHTTPWrapper(nil, apiWrite, feeder))
	for _, tc := range []struct {
		url, body string
		status    int
	}{
		{"/v1/write/network?dry=1", "netflow bytes_written=71i", http.StatusOK},
		{"/v1/write/network", "", http.StatusBadRequest},
	} {
		req := httptest.NewRequest(http.MethodPost, tc.url, bytes.NewBufferString(tc.body))
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, req)
		require.Equal(t, tc.status, resp.Code)
	}
	require.Zero(t, feeder.calls)
}

type processedWriteFeeder struct{ sideEffects int }

func (f *processedWriteFeeder) Feed(_ point.Category, _ []*point.Point, _ []dkio.FeedOption) error {
	f.sideEffects++
	return errors.New("output failed after pipeline create_point")
}

func TestAPIWriteProcessedFailureDoesNotRequestReplay(t *testing.T) {
	feeder := &processedWriteFeeder{}
	router := gin.New()
	router.POST("/v1/write/:category", (&HandlerWrapper{}).RawHTTPWrapper(nil, apiWrite, feeder))
	request := httptest.NewRequest(http.MethodPost, "/v1/write/network", bytes.NewBufferString("netflow bytes_written=71i"))
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	require.Equal(t, http.StatusOK, response.Code, "an ambiguous error after processing must not request whole-batch replay")
	require.Equal(t, 1, feeder.sideEffects)
	require.NotContains(t, response.Body.String(), "output failed")
}

func TestAPIWriteShutdownRejectedBeforeFeed(t *testing.T) {
	previous := datakit.Exit
	datakit.Exit = cliutils.NewSem()
	datakit.Exit.Close()
	t.Cleanup(func() { datakit.Exit = previous })
	require.ErrorIs(t, (&apiWriteImpl{}).Feed(point.Network, nil, nil), ErrWriteNotAccepted)
}
