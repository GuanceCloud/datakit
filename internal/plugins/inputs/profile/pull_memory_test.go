// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package profile

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/diskcache"
	"github.com/golang/protobuf/proto"
	pprofile "github.com/google/pprof/profile"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/profile/metrics"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/rum"
)

func TestGoPullQueuesPrecomputedMetrics(t *testing.T) {
	data, err := os.ReadFile("metrics/testdata/delta-heap.pprof")
	require.NoError(t, err)
	testGoPullQueuesPrecomputedMetrics(t, data)
}

func TestGoPullLargeHeapQueuesPrecomputedMetrics(t *testing.T) {
	testGoPullQueuesPrecomputedMetrics(t, writeTestProfile(t, largeHeapProfile(26000)))
}

func testGoPullQueuesPrecomputedMetrics(t *testing.T, data []byte) {
	t.Helper()
	queuePath := t.TempDir()
	queue, err := diskcache.Open(diskcache.WithPath(queuePath), diskcache.WithBatchSize(1))
	require.NoError(t, err)
	previousQueue := diskQueue
	diskQueue = queue
	t.Cleanup(func() {
		diskQueue = previousQueue
		require.NoError(t, queue.Close())
	})
	current, err := pprofile.ParseData(data)
	require.NoError(t, err)
	current.TimeNanos += int64(10 * time.Minute)
	advanceHeapAllocations(current)
	responses := [][]byte{data, writeTestProfile(t, current)}
	profiler := &GoProfiler{
		URL: "http://profile.test", input: DefaultInput(),
	}
	require.NoError(t, profiler.init())
	responseIndex := 0
	profiler.client.Transport = profileRoundTripper(func(*http.Request) (*http.Response, error) {
		response := responses[responseIndex]
		responseIndex++
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(response))}, nil
	})
	for index := 0; index < 2; index++ {
		require.NoError(t, profiler.collect(context.Background(), []string{"heap"}, time.Second, nil))
	}
	// Reopen the disk queue: summaries must survive without any parsed-profile
	// side cache in the producer process.
	require.NoError(t, queue.Close())
	queue, err = diskcache.Open(diskcache.WithPath(queuePath), diskcache.WithBatchSize(1))
	require.NoError(t, err)
	diskQueue = queue
	var queued rum.RequestPB
	require.NoError(t, queue.Get(func(data []byte) error { return proto.Unmarshal(data, &queued) }))
	request, err := http.NewRequest(http.MethodPost, "/", bytes.NewReader(queued.Body))
	require.NoError(t, err)
	request.Header.Set("Content-Type", queued.Header["Content-Type"])
	require.NoError(t, request.ParseMultipartForm(32*MiB))
	t.Cleanup(func() { require.NoError(t, request.MultipartForm.RemoveAll()) })
	require.NotEmpty(t, request.MultipartForm.File[metrics.MetricFile], "internal pulls must carry metrics.json")
	metadata, _, err := metrics.ParseMetadata(request)
	require.NoError(t, err)
	optimized, err := metrics.ExtractGoMetrics(request.MultipartForm.File, metadata, nil)
	require.NoError(t, err)
	delete(request.MultipartForm.File, metrics.MetricFile)
	legacy, err := metrics.ExtractGoMetrics(request.MultipartForm.File, metadata, nil)
	require.NoError(t, err)
	require.Equal(t, legacy[0].InfluxFields(), optimized[0].InfluxFields())
}

type profileRoundTripper func(*http.Request) (*http.Response, error)

func (roundTrip profileRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	return roundTrip(request)
}

func readProfileFixture(tb testing.TB, name string) *pprofile.Profile {
	tb.Helper()
	data, err := os.ReadFile("metrics/testdata/" + name + ".pprof")
	require.NoError(tb, err)
	parsed, err := pprofile.ParseData(data)
	require.NoError(tb, err)
	return parsed
}

func writeTestProfile(tb testing.TB, parsed *pprofile.Profile) []byte {
	tb.Helper()
	buffer := new(bytes.Buffer)
	require.NoError(tb, parsed.WriteUncompressed(buffer))
	return buffer.Bytes()
}

func TestProfileDeltaOwnedMatchesCopy(t *testing.T) {
	for _, kind := range []string{"heap", "mutex", "block"} {
		t.Run(kind, func(t *testing.T) {
			previous := readProfileFixture(t, "delta-"+kind)
			current := previous.Copy()
			for _, sample := range current.Sample {
				for index := range sample.Value {
					sample.Value[index] += 2
				}
			}
			compareOwnedDelta(t, previous, current, profileConfigMap[kind].deltaValues)
			compareOwnedDelta(t, previous, previous.Copy(), profileConfigMap[kind].deltaValues)
		})
	}
	t.Run("changed IDs and mixed labels", func(t *testing.T) {
		previous, current := deltaTestProfile(0), deltaTestProfile(1000)
		current.Sample[1].Label["route"] = []string{"new"}
		current.Sample = append(current.Sample, current.Sample[0])
		compareOwnedDelta(t, previous, current, profileConfigMap["heap"].deltaValues)
	})
}

func deltaTestProfile(shift uint64) *pprofile.Profile {
	function := &pprofile.Function{ID: 1 + shift, Name: "storage.Write", Filename: "store.go"}
	mapping := &pprofile.Mapping{ID: 2 + shift, Start: 0x1000, Limit: 0x2000, File: "storage", BuildID: "test"}
	location := &pprofile.Location{ID: 3 + shift, Mapping: mapping, Address: 0x1100,
		Line: []pprofile.Line{{Function: function, Line: 42}}}
	return &pprofile.Profile{
		SampleType: []*pprofile.ValueType{
			{Type: "alloc_objects", Unit: "count"}, {Type: "alloc_space", Unit: "bytes"},
			{Type: "inuse_objects", Unit: "count"}, {Type: "inuse_space", Unit: "bytes"},
		},
		Function: []*pprofile.Function{function}, Mapping: []*pprofile.Mapping{mapping},
		Location: []*pprofile.Location{location},
		Sample: []*pprofile.Sample{
			{Location: []*pprofile.Location{location}, Value: []int64{10, 1000, 5, 500},
				Label: map[string][]string{"route": {"shared"}}, NumLabel: map[string][]int64{"bytes": {8, 16}},
				NumUnit: map[string][]string{"bytes": {"bytes", ""}}},
			{Location: []*pprofile.Location{location}, Value: []int64{1, 100, 0, 0},
				Label: map[string][]string{"route": {"old"}}, NumLabel: map[string][]int64{"bytes": {32}}},
			{Location: []*pprofile.Location{location}, Value: []int64{0, 0, 0, 0}},
		},
	}
}

func compareOwnedDelta(t *testing.T, previous, current *pprofile.Profile, types []valueType) {
	t.Helper()
	before, after := writeTestProfile(t, previous), writeTestProfile(t, current)
	parse := func(data []byte) *pprofile.Profile {
		parsed, err := pprofile.ParseUncompressed(data)
		require.NoError(t, err)
		return parsed
	}
	baseline, next := parse(before), parse(after)
	want, err := getDeltaProfile(baseline, next, types)
	require.NoError(t, err)
	require.Equal(t, after, writeTestProfile(t, next), "static next baseline must not be changed")
	got, err := getDeltaProfileWithMerge(parse(before), parse(after), types, pprofile.MergeOwned)
	require.NoError(t, err)
	require.NoError(t, got.CheckValid())
	require.Equal(t, writeTestProfile(t, want), writeTestProfile(t, got))
}

func TestGoPullBaselineAcrossThreeCollections(t *testing.T) {
	profiler := &GoProfiler{URL: "http://profile.test", input: DefaultInput()}
	require.NoError(t, profiler.init())
	var snapshots []*pprofile.Profile
	profiler.client.Transport = profileRoundTripper(func(*http.Request) (*http.Response, error) {
		current := deltaTestProfile(uint64(100 * len(snapshots)))
		current.TimeNanos = int64(len(snapshots)+1) * int64(time.Second)
		current.Sample[0].Value[0] += int64(len(snapshots)) * 3
		snapshots = append(snapshots, current)
		data := writeTestProfile(t, current)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(data))}, nil
	})
	for index := 0; index < 3; index++ {
		data, err := profiler.pullProfileItem(context.Background(), "heap", profileConfigMap["heap"], time.Second)
		require.NoError(t, err)
		if index == 0 {
			require.Nil(t, data)
			continue
		}
		want, err := getDeltaProfile(snapshots[index-1].Copy(), snapshots[index].Copy(), profileConfigMap["heap"].deltaValues)
		require.NoError(t, err)
		want.TimeNanos = snapshots[index].TimeNanos
		want.DurationNanos = int64(time.Second)
		got, err := pprofile.ParseData(data.buf.Bytes())
		require.NoError(t, err)
		require.Equal(t, writeTestProfile(t, want), writeTestProfile(t, got))
	}
}

func TestProfileMetricExtractionCancellation(t *testing.T) {
	input := DefaultInput()
	input.metricsOnce.Do(func() { input.metricsSlots = make(chan struct{}, profileMetricsConcurrency) })
	for index := 0; index < profileMetricsConcurrency; index++ {
		input.metricsSlots <- struct{}{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan error, 1)
	go func() {
		_, err := input.extractProfileMetrics(ctx, metrics.Golang, nil, nil, nil)
		finished <- err
	}()
	cancel()
	select {
	case err := <-finished:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("waiting metric extraction did not cancel")
	}
	// Formats with no extraction must bypass the limiter even when it is full.
	_, err := input.extractProfileMetrics(ctx, metrics.Ruby, nil, nil, nil)
	require.NoError(t, err)
	_, err = input.extractProfileMetrics(ctx, metrics.Python, nil, map[string]string{"format": "collapse"}, nil)
	require.NoError(t, err)
	for index := 0; index < profileMetricsConcurrency; index++ {
		<-input.metricsSlots
	}
	_, err = input.extractProfileMetrics(context.Background(), metrics.Golang, nil, nil, nil)
	require.Error(t, err, "invalid metadata must release the extraction slot")
	require.Empty(t, input.metricsSlots)
}

func BenchmarkProfileDeltaMemory(b *testing.B) {
	before := benchmarkHeapWire(b, 20000, 0)
	after := benchmarkHeapWire(b, 20000, 20000)
	for _, optimized := range []bool{false, true} {
		name := "copy_and_reparse"
		if optimized {
			name = "owned_and_precomputed"
		}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(before) + len(after)))
			for index := 0; index < b.N; index++ {
				previous, err := pprofile.ParseUncompressed(before)
				require.NoError(b, err)
				current, err := pprofile.ParseUncompressed(after)
				require.NoError(b, err)
				merge := pprofile.Merge
				if optimized {
					merge = pprofile.MergeOwned
				}
				delta, err := getDeltaProfileWithMerge(previous, current, profileConfigMap["heap"].deltaValues, merge)
				require.NoError(b, err)
				buffer := new(bytes.Buffer)
				require.NoError(b, delta.Write(buffer))
				if !optimized {
					delta, err = pprofile.ParseData(buffer.Bytes())
					require.NoError(b, err)
				}
				_, err = metrics.GoProfileMetrics("heap", delta, time.Second)
				require.NoError(b, err)
			}
		})
	}
}

func benchmarkHeapWire(b *testing.B, count, offset int) []byte {
	b.Helper()
	parsed := deltaTestProfile(0)
	parsed.Sample = nil
	parsed.Location = nil
	parsed.Mapping = nil
	parsed.Function = nil
	for index := 0; index < count; index++ {
		parsed.Sample = append(parsed.Sample, &pprofile.Sample{
			Value: []int64{10, 640, 5, 320}, NumLabel: map[string][]int64{"bytes": {int64(index + offset + 1)}},
		})
	}
	return writeTestProfile(b, parsed)
}

func TestInternalAndHTTPProfileBodyLimits(t *testing.T) {
	data := []byte("too large")
	err := cacheProfileBytes(make(http.Header), data, int64(len(data)-1))
	require.NotNil(t, err)
	require.Equal(t, http.StatusBadRequest, err.HttpCode)
	request, requestErr := http.NewRequest(http.MethodPost, "/", bytes.NewReader(data))
	require.NoError(t, requestErr)
	err = cacheRequest(httptest.NewRecorder(), request, int64(len(data)-1))
	require.NotNil(t, err)
	require.Equal(t, http.StatusBadRequest, err.HttpCode)
}

func TestGoPullMetricsCanBeDisabled(t *testing.T) {
	for _, kind := range []string{"heap", "cpu", "goroutine"} {
		t.Run(kind, func(t *testing.T) {
			name := profileConfigMap[kind].fileName
			data, err := os.ReadFile("metrics/testdata/" + name)
			require.NoError(t, err)
			profiler := &GoProfiler{
				URL: "http://profile.test", input: DefaultInput(),
			}
			profiler.input.GenerateMetrics = false
			require.NoError(t, profiler.init())
			profiler.client.Transport = profileRoundTripper(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(data))}, nil
			})
			for index := 0; index < 2; index++ {
				result, err := profiler.pullProfileItem(context.Background(), kind, profileConfigMap[kind], time.Second)
				require.NoError(t, err)
				if kind != "heap" || index > 0 {
					require.NotNil(t, result)
					require.Empty(t, result.goMetrics)
				}
			}
		})
	}
}

func TestOwnedMergeDoesNotPinUnusedLocationSlots(t *testing.T) {
	parsed := deltaTestProfile(0)
	active := parsed.Sample[0]
	parsed.Sample = []*pprofile.Sample{active}
	for index := 0; index < 10000; index++ {
		parsed.Sample = append(parsed.Sample, &pprofile.Sample{
			Location: active.Location, Value: []int64{0, 0, 0, 0},
		})
	}
	data := writeTestProfile(t, parsed)
	parsed, err := pprofile.ParseUncompressed(data)
	require.NoError(t, err)
	oldSlot := &parsed.Sample[0].Location[0]
	got, err := pprofile.MergeOwned([]*pprofile.Profile{parsed})
	require.NoError(t, err)
	require.Len(t, got.Sample, 1)
	require.NotSame(t, oldSlot, &got.Sample[0].Location[0], "survivors must not retain the parser's pool of discarded stack slots")
	require.Equal(t, len(got.Sample[0].Location), cap(got.Sample[0].Location))
	require.NoError(t, got.CheckValid())
}

func largeHeapProfile(sampleCount int) *pprofile.Profile {
	parsed := &pprofile.Profile{
		TimeNanos: time.Unix(1700000000, 0).UnixNano(),
		SampleType: []*pprofile.ValueType{
			{Type: "alloc_objects", Unit: "count"}, {Type: "alloc_space", Unit: "bytes"},
			{Type: "inuse_objects", Unit: "count"}, {Type: "inuse_space", Unit: "bytes"},
		},
	}
	for index := 0; index < 24; index++ {
		function := &pprofile.Function{ID: uint64(index + 1), Name: strings.Repeat("sharedSymbol", 100), Filename: "service.go"}
		location := &pprofile.Location{ID: uint64(index + 1), Line: []pprofile.Line{{Function: function, Line: int64(index + 1)}}}
		parsed.Function = append(parsed.Function, function)
		parsed.Location = append(parsed.Location, location)
	}
	for index := 0; index < sampleCount; index++ {
		locations := append([]*pprofile.Location(nil), parsed.Location...)
		value := index
		for position := 0; position < 4; position++ {
			locations[position] = parsed.Location[value%24]
			value /= 24
		}
		parsed.Sample = append(parsed.Sample, &pprofile.Sample{
			Location: locations, Value: []int64{1 << 20, 1 << 30, 0, 0},
			NumLabel: map[string][]int64{"bytes": {64}},
		})
	}
	parsed.Sample[0].Value[2], parsed.Sample[0].Value[3] = 1, 64
	return parsed
}

func advanceHeapAllocations(parsed *pprofile.Profile) int64 {
	var size int64
	for _, sample := range parsed.Sample {
		blockSize := int64(64)
		if values := sample.NumLabel["bytes"]; len(values) > 0 && values[0] > 0 {
			blockSize = values[0]
		}
		sample.Value[0]++
		sample.Value[1] += blockSize
		size += blockSize
	}
	return size
}
