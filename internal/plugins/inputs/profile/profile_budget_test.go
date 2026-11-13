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
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	pprofile "github.com/google/pprof/profile"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protowire"
)

// Use shared long symbols and many distinct stacks, like a long-running heap,
// without committing customer paths, symbols, addresses or profile attachments.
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

func TestKubernetesRuleProfileBudget(t *testing.T) {
	parsed := largeHeapProfile(26000)
	data := writeTestProfile(t, parsed)
	_, _, err := parseBoundedProfile(data, 32*MiB, 0)
	require.ErrorContains(t, err, "parsing budget", "the default must remain bounded at 1000000")
	accepted, _, err := parseBoundedProfile(data, 32*MiB, 2000000)
	require.NoError(t, err)
	require.Len(t, accepted.Sample, len(parsed.Sample))
	replayHeapDelta(t, data, accepted)
}

func replayHeapDelta(t *testing.T, data []byte, parsed *pprofile.Profile) {
	t.Helper()
	manager := newTestKubernetesProfileManager(t, []*KubernetesProfiler{{Port: "pprof", MaxProfileFields: 2000000}})
	collector, err := manager.newGoCollector(manager.rules[0], "http://profile.test", manager.input)
	require.NoError(t, err)
	profiler := collector.(*goProfileTargetCollector).profiler
	responses := [][]byte{data}
	parsed.TimeNanos += int64(10 * time.Minute)
	responses = append(responses, writeTestProfile(t, parsed))
	parsed.TimeNanos += int64(10 * time.Minute)
	expectedBytes := advanceHeapAllocations(parsed)
	responses = append(responses, writeTestProfile(t, parsed))
	index := 0
	profiler.client.Transport = profileRoundTripper(func(*http.Request) (*http.Response, error) {
		response := responses[index]
		index++
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(response))}, nil
	})
	initial, err := profiler.pullProfileItem(context.Background(), "heap", profileConfigMap["heap"], time.Second)
	require.NoError(t, err)
	require.Nil(t, initial, "the first snapshot is only a baseline")
	quiet, err := profiler.pullProfileItem(context.Background(), "heap", profileConfigMap["heap"], time.Second)
	require.NoError(t, err)
	require.NotNil(t, quiet)
	quietProfile, err := pprofile.ParseData(quiet.buf.Bytes())
	require.NoError(t, err)
	for _, sample := range quietProfile.Sample {
		require.Zero(t, sample.Value[0])
		require.Zero(t, sample.Value[1])
		require.NotZero(t, sample.Value[2], "unchanged freed allocations must be compacted")
	}
	active, err := profiler.pullProfileItem(context.Background(), "heap", profileConfigMap["heap"], time.Second)
	require.NoError(t, err)
	require.NotNil(t, active)
	activeProfile, err := pprofile.ParseData(active.buf.Bytes())
	require.NoError(t, err)
	var objects, size int64
	freed := false
	for _, sample := range activeProfile.Sample {
		objects += sample.Value[0]
		size += sample.Value[1]
		freed = freed || (sample.Value[2] == 0 && sample.Value[0] > 0)
	}
	require.Equal(t, int64(len(parsed.Sample)), objects)
	require.Equal(t, expectedBytes, size)
	require.True(t, freed, "zero inuse does not mean zero allocation delta")
	require.NotEmpty(t, active.goMetrics)
	require.LessOrEqual(t, manager.deltaCache.used, manager.deltaCache.limit)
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

// Set this only for a local capture. The file is never copied into the repo.
func TestKubernetesProfileLocalHeapReplay(t *testing.T) {
	path := os.Getenv("DATAKIT_PROFILE_REPLAY_FILE")
	if path == "" {
		t.Skip("set DATAKIT_PROFILE_REPLAY_FILE to replay a local four-value Go heap")
	}
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	parsed, decoded, err := parseBoundedProfile(data, 32*MiB, 2000000)
	require.NoError(t, err)
	require.Len(t, parsed.SampleType, 4)
	for index, name := range []string{"alloc_objects", "alloc_space", "inuse_objects", "inuse_space"} {
		require.Equal(t, name, parsed.SampleType[index].Type)
	}
	budget := profileWireBudget{fields: 2000000, memory: maxKubernetesProfileMemory - int64(len(decoded)) - profileBaseMemory}
	require.NoError(t, budget.check(decoded, "profile"))
	t.Logf("decoded_bytes=%d samples=%d locations=%d consumed=%d estimated_bytes=%d",
		len(decoded), len(parsed.Sample), len(parsed.Location), 2000000-budget.fields, maxKubernetesProfileMemory-budget.memory)
	replayHeapDelta(t, data, parsed)
}

func TestKubernetesProfileMemoryPreflight(t *testing.T) {
	// These inputs would allocate object graphs before failing structural
	// validation. Reject them by estimated size before invoking the decoder.
	t.Run("many empty samples", func(t *testing.T) {
		var data []byte
		for index := 0; index < 400000; index++ {
			data = protowire.AppendTag(data, 2, protowire.BytesType)
			data = protowire.AppendBytes(data, nil)
		}
		_, _, err := parseBoundedProfile(data, 32*MiB, 2000000)
		require.ErrorContains(t, err, "parsed memory budget")
	})
	t.Run("many labels", func(t *testing.T) {
		var sample []byte
		for index := 0; index < 70000; index++ {
			sample = protowire.AppendTag(sample, 3, protowire.BytesType)
			sample = protowire.AppendBytes(sample, nil)
		}
		data := protowire.AppendBytes(protowire.AppendTag(nil, 2, protowire.BytesType), sample)
		_, _, err := parseBoundedProfile(data, 32*MiB, 2000000)
		require.ErrorContains(t, err, "parsed memory budget")
	})
	t.Run("invalid packed varint", func(t *testing.T) {
		sample := protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), []byte{0x80})
		data := protowire.AppendBytes(protowire.AppendTag(nil, 2, protowire.BytesType), sample)
		_, _, err := parseBoundedProfile(data, 32*MiB, 2000000)
		require.ErrorContains(t, err, "invalid packed profile value")
	})
}

func BenchmarkKubernetesHeapCollection(b *testing.B) {
	var data []byte
	if path := os.Getenv("DATAKIT_PROFILE_REPLAY_FILE"); path != "" {
		var err error
		data, err = os.ReadFile(path)
		require.NoError(b, err)
	} else {
		data = writeTestProfile(b, largeHeapProfile(35000))
	}
	parsed, decoded, err := parseBoundedProfile(data, 32*MiB, 2000000)
	require.NoError(b, err)
	require.Len(b, parsed.SampleType, 4)
	parsed.TimeNanos += int64(10 * time.Minute)
	advanceHeapAllocations(parsed)
	encoded := new(bytes.Buffer)
	require.NoError(b, parsed.Write(encoded))
	response := encoded.Bytes()
	for _, test := range []struct {
		name    string
		workers int
	}{{"one", 1}, {"two", 2}} {
		b.Run(test.name, func(b *testing.B) {
			input := DefaultInput()
			cache := newProfileDeltaCache(32 * MiB)
			var profilers []*GoProfiler
			for index := 0; index < test.workers; index++ {
				profiler := &GoProfiler{
					URL: "http://profile.test", input: input, validateResponse: true,
					maxProfileFields: 2000000, deltaCache: cache,
				}
				require.NoError(b, profiler.init())
				profiler.client.Transport = profileRoundTripper(func(*http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(response))}, nil
				})
				profilers = append(profilers, profiler)
			}
			results := make([]*profileData, test.workers)
			errors := make(chan error, test.workers)
			b.ReportAllocs()
			b.ResetTimer()
			for iteration := 0; iteration < b.N; iteration++ {
				var group sync.WaitGroup
				for index, profiler := range profilers {
					group.Add(1)
					go func(index int, profiler *GoProfiler) {
						defer group.Done()
						// The immutable, already validated baseline can be shared by
						// benchmark workers. Real cache entries own distinct buffers.
						cache.exchange(profiler, "heap", decoded)
						var err error
						results[index], err = profiler.pullProfileItem(context.Background(), "heap", profileConfigMap["heap"], time.Second)
						errors <- err
					}(index, profiler)
				}
				group.Wait()
				for index := 0; index < test.workers; index++ {
					require.NoError(b, <-errors)
					require.NotNil(b, results[index])
				}
			}
			b.StopTimer()
			runtime.KeepAlive(results)
		})
	}
}
