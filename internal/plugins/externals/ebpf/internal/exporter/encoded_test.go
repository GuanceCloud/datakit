package exporter

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"testing"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/require"
)

func TestEncodedOutputRetainsProtobufInputAndRetryPayload(t *testing.T) {
	old := globalSender
	defer func() { globalSender = old }()
	pts := makeTestPoints(129)
	batches, err := EncodePoints(pts)
	require.NoError(t, err)
	require.Len(t, batches, 3)
	original := append([]byte(nil), batches[0].Payload...)
	_, err = EncodePoints(makeTestPoints(3))
	require.NoError(t, err)
	require.Equal(t, original, batches[0].Payload)
	decoded, err := point.PB2LP(original)
	require.NoError(t, err)
	require.Len(t, bytes.Split(bytes.TrimSpace(decoded), []byte("\n")), 64)
	attempts := 0
	globalSender = &Sender{target: buildTarget("http://127.0.0.1:9529", ""), httpCli: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		require.Equal(t, "/v1/write/network", req.URL.Path)
		require.Equal(t, "ebpf-net/netflow", req.URL.Query().Get("input"))
		require.Equal(t, point.Protobuf.HTTPContentType(), req.Header.Get("Content-Type"))
		body, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		require.Equal(t, original, body)
		attempts++
		status := 503
		if attempts == 3 {
			status = 200
		}
		return &http.Response{StatusCode: status, Body: http.NoBody}, nil
	})}}
	for i := 0; i < 2; i++ {
		require.Error(t, PostEncoded(context.Background(), "ebpf-net/netflow", point.Network, original, 64))
	}
	require.NoError(t, PostEncoded(context.Background(), "ebpf-net/netflow", point.Network, original, 64))
	require.Equal(t, 3, attempts)
}
func TestEncodedAggregatesRemainCompleteWithSampling(t *testing.T) {
	old := globalSender
	defer func() { globalSender = old }()
	globalSender = &Sender{sampling: &sampling{rate: map[string]float64{point.Network.String(): 0.1}}}
	batches, err := EncodeForInput("ebpf-net/netflow", point.Network, makeTestPoints(100))
	require.NoError(t, err)
	require.Len(t, batches, 2)
	require.Equal(t, 100, batches[0].Points+batches[1].Points)
}

func TestEncodedPostDistinguishesBadPayloadFromTemporaryFailure(t *testing.T) {
	old := globalSender
	defer func() { globalSender = old }()
	for _, status := range []int{400, 413, 401, 429, 503} {
		globalSender = &Sender{target: buildTarget("http://127.0.0.1:9529", ""), httpCli: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: status, Body: http.NoBody}, nil
		})}}
		err := PostEncoded(context.Background(), "ebpf-net/netflow", point.Network, []byte("payload"), 1)
		if err == nil || errors.Is(err, ErrBadPayload) != (status == 400 || status == 413) {
			t.Fatalf("status %d classified incorrectly: %v", status, err)
		}
	}
}

func TestStreamingEncodingRetainsEachBatchAndBoundsPointLifetime(t *testing.T) {
	old := globalSender
	defer func() { globalSender = old }()
	globalSender = nil
	var batches []EncodedPoints
	err := EncodePointStream("stream-test", point.Network, func(emit func(*point.Point) error) error {
		for _, pt := range makeTestPoints(129) {
			if err := emit(pt); err != nil {
				return err
			}
		}
		return nil
	}, func(batch EncodedPoints) error { batches = append(batches, batch); return nil })
	require.NoError(t, err)
	require.Len(t, batches, 3)
	for i, count := range []int{64, 64, 1} {
		require.Equal(t, count, batches[i].Points)
		lp, err := point.PB2LP(batches[i].Payload)
		require.NoError(t, err)
		require.Len(t, bytes.Split(bytes.TrimSpace(lp), []byte("\n")), count)
	}
}
