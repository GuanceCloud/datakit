// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package metrics

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/google/pprof/profile"
	"github.com/stretchr/testify/require"
)

func TestGoProfileMetricsMatchesFallback(t *testing.T) {
	for _, tc := range []struct{ kind, fixture string }{
		{"cpu", "cpu"}, {"heap", "delta-heap"}, {"block", "delta-block"},
		{"mutex", "delta-mutex"}, {"goroutine", "goroutines"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			data, err := os.ReadFile("testdata/" + tc.fixture + ".pprof")
			require.NoError(t, err)
			parsed, err := profile.ParseData(data)
			require.NoError(t, err)
			compareGoMetrics(t, tc.kind, parsed)
		})
	}
	t.Run("integral CPU ratio", func(t *testing.T) {
		compareGoMetrics(t, "cpu", &profile.Profile{
			SampleType: []*profile.ValueType{{Type: "cpu", Unit: "microseconds"}},
			Sample:     []*profile.Sample{{Value: []int64{10000000}}},
		})
	})
	t.Run("zero heap and numeric unit conversion", func(t *testing.T) {
		compareGoMetrics(t, "heap", &profile.Profile{
			SampleType: []*profile.ValueType{{Type: "inuse_objects", Unit: "count"}, {Type: "inuse_space", Unit: "kilobytes"}},
			Sample:     []*profile.Sample{{Value: []int64{0, 2}}},
		})
	})
}

func compareGoMetrics(t *testing.T, kind string, parsed *profile.Profile) {
	t.Helper()
	values, err := GoProfileMetrics(kind, parsed, 10*time.Second)
	require.NoError(t, err)
	buffer := new(bytes.Buffer)
	writer := multipart.NewWriter(buffer)
	name := kind + ".pprof"
	if kind == "goroutine" {
		name = "goroutines.pprof"
	}
	file, err := writer.CreateFormFile(name, name)
	require.NoError(t, err)
	require.NoError(t, parsed.Write(file))
	file, err = writer.CreateFormFile(MetricFile, MetricJSONFile)
	require.NoError(t, err)
	require.NoError(t, json.NewEncoder(file).Encode(values))
	require.NoError(t, writer.Close())
	request, err := http.NewRequest(http.MethodPost, "/", buffer)
	require.NoError(t, err)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	require.NoError(t, request.ParseMultipartForm(32<<20))
	t.Cleanup(func() { require.NoError(t, request.MultipartForm.RemoveAll()) })
	metadata := map[string]string{
		"start": "2026-11-11T00:00:00Z", "end": "2026-11-11T00:00:10Z",
		"host": "test", "service": "test", "env": "test", "version": "test",
	}
	optimized, err := ExtractGoMetrics(request.MultipartForm.File, metadata, nil)
	require.NoError(t, err)
	metricHeaders := request.MultipartForm.File[MetricFile]
	delete(request.MultipartForm.File, MetricFile)
	fallback, err := ExtractGoMetrics(request.MultipartForm.File, metadata, nil)
	require.NoError(t, err)
	require.Equal(t, fallback[0].InfluxFields(), optimized[0].InfluxFields())

	// Make the attachment unreadable: complete precomputed metrics must avoid
	// parsing the pprof, including when its metric values are zero.
	request.MultipartForm.File[MetricFile] = metricHeaders
	request.MultipartForm.File[name] = []*multipart.FileHeader{{Filename: "missing.pprof"}}
	withoutProfile, err := ExtractGoMetrics(request.MultipartForm.File, metadata, nil)
	require.NoError(t, err)
	require.Equal(t, optimized[0].InfluxFields(), withoutProfile[0].InfluxFields())
}

func TestGoProfileMetricsRejectsInvalidSummary(t *testing.T) {
	_, err := GoProfileMetrics("heap", nil, time.Second)
	require.Error(t, err)
	_, err = GoProfileMetrics("heap", &profile.Profile{
		SampleType: []*profile.ValueType{{Type: "inuse_space", Unit: "bytes"}},
		Sample:     []*profile.Sample{{Value: []int64{1, 2}}},
	}, time.Second)
	require.Error(t, err)
	_, err = GoProfileMetrics("cpu", &profile.Profile{}, 0)
	require.Error(t, err)
	_, err = GoProfileMetrics("unknown", &profile.Profile{}, time.Second)
	require.Error(t, err)
}
