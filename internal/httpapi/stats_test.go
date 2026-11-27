// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package httpapi

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/GuanceCloud/cliutils/metrics"
	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io/compact"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io/endpoint"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/election"
)

func TestFormatElectionInfo(t *testing.T) {
	t.Run("missing election metric", func(t *testing.T) {
		require.Equal(t, "not-ready", formatElectionInfo(nil))
	})

	t.Run("without update time", func(t *testing.T) {
		require.Equal(t, "ns1::success|host1", formatElectionInfo(&election.ElectionInfo{
			Namespace:  "ns1",
			Status:     "success",
			WhoElected: "host1",
		}))
	})

	t.Run("with update time", func(t *testing.T) {
		require.Contains(t, formatElectionInfo(&election.ElectionInfo{
			Namespace:  "ns1",
			Status:     "success",
			WhoElected: "host1",
			UpdateTime: 1,
		}), "ns1::success|host1(")
	})
}

func TestSecurityLoggingUploadStats(t *testing.T) {
	// Both responses are HTTP 200. Only the second acknowledges the batch.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("X-Test-Result") == "rejected" {
			_, _ = io.WriteString(w, `{"error_code":"rejected"}`)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	defer server.Close()
	ep, err := endpoint.NewEndpoint(server.URL+"?token=test", endpoint.WithAPIs([]string{point.SecurityLogging.URL()}), endpoint.WithMaxRetryCount(1))
	require.NoError(t, err)
	t.Cleanup(ep.CloseIdleConnections)
	before, err := GetStats()
	require.NoError(t, err)
	httpOKCount := func() float64 {
		return metrics.GetMetricOnLabels(metrics.MustGather(), "datakit_io_endpoint_point_total",
			point.SecurityLogging.String(), "NOT-SET", "OK").GetCounter().GetValue()
	}
	initialOK := httpOKCount()
	for _, result := range []string{"rejected", "accepted"} {
		w := compact.Writer{HTTPHeaders: map[string]string{"X-Test-Result": result}}
		body := compact.Body{CacheData: compact.CacheData{
			Category: int32(point.SecurityLogging), PayloadType: int32(point.LineProtocol),
			Pts: 2, Payload: []byte("audit value=1i\naudit value=2i"),
		}}
		err := ep.WritePointData(&w, &body)
		stats, statsErr := GetStats()
		require.NoError(t, statsErr)
		require.Equal(t, before.IOStats.SLFailPts+2, stats.IOStats.SLFailPts)
		if result == "rejected" {
			require.Error(t, err)
			require.Equal(t, before.IOStats.SLSendPts, stats.IOStats.SLSendPts)
		} else {
			require.NoError(t, err)
			require.Equal(t, before.IOStats.SLSendPts+2, stats.IOStats.SLSendPts)
		}
	}
	require.Equal(t, initialOK+4, httpOKCount())
}
