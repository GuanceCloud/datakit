// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package profile

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	pprofile "github.com/google/pprof/profile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protowire"
)

func TestKubernetesProfileBoundedParsing(t *testing.T) {
	for _, fixture := range []string{"cpu", "goroutines", "delta-heap", "delta-mutex", "delta-block"} {
		t.Run(fixture, func(t *testing.T) {
			data, err := os.ReadFile("metrics/testdata/" + fixture + ".pprof")
			require.NoError(t, err)
			parsed, decoded, err := parseBoundedProfile(data, 32*MiB, 0)
			require.NoError(t, err)
			require.NotEmpty(t, parsed.SampleType)
			require.NotEmpty(t, decoded)
		})
	}
	t.Run("gzip expansion", func(t *testing.T) {
		buffer := new(bytes.Buffer)
		writer := gzip.NewWriter(buffer)
		_, err := writer.Write(bytes.Repeat([]byte{0}, int(MiB+1)))
		require.NoError(t, err)
		require.NoError(t, writer.Close())
		require.Less(t, int64(buffer.Len()), int64(MiB))
		_, _, err = parseBoundedProfile(buffer.Bytes(), MiB, 0)
		require.ErrorContains(t, err, "decompressed profile exceeds")
	})
	t.Run("many samples", func(t *testing.T) {
		var data []byte
		for index := 0; index <= defaultKubernetesProfileFields; index++ {
			data = protowire.AppendTag(data, 2, protowire.BytesType)
			data = protowire.AppendBytes(data, nil)
		}
		_, _, err := parseBoundedProfile(data, 32*MiB, 0)
		require.ErrorContains(t, err, "parsed memory budget")
	})
	t.Run("valid complex profile", func(t *testing.T) {
		parsed := &pprofile.Profile{SampleType: []*pprofile.ValueType{{Type: "samples", Unit: "count"}}}
		for index := 0; index < 25000; index++ {
			parsed.Sample = append(parsed.Sample, &pprofile.Sample{
				Value: []int64{1}, Label: map[string][]string{"work": {"request"}},
			})
		}
		require.NoError(t, parsed.CheckValid())
		buffer := new(bytes.Buffer)
		require.NoError(t, parsed.Write(buffer))
		_, _, err := parseBoundedProfile(buffer.Bytes(), 32*MiB, 0)
		require.NoError(t, err)
	})
	t.Run("many labeled samples exceed memory budget", func(t *testing.T) {
		parsed := &pprofile.Profile{SampleType: []*pprofile.ValueType{{Type: "samples", Unit: "count"}}}
		for index := 0; index < 125000; index++ {
			parsed.Sample = append(parsed.Sample, &pprofile.Sample{
				Value: []int64{1}, Label: map[string][]string{"work": {"request"}},
			})
		}
		buffer := new(bytes.Buffer)
		require.NoError(t, parsed.Write(buffer))
		_, _, err := parseBoundedProfile(buffer.Bytes(), 32*MiB, 0)
		require.ErrorContains(t, err, "parsed memory budget")
	})
	t.Run("over budget valid samples", func(t *testing.T) {
		parsed := &pprofile.Profile{SampleType: []*pprofile.ValueType{{Type: "samples", Unit: "count"}}}
		buffer := new(bytes.Buffer)
		require.NoError(t, parsed.WriteUncompressed(buffer))
		data := buffer.Bytes()
		// Each valid sample has one scalar value and costs two units. Build
		// its wire bytes directly to avoid allocating a large rejected graph.
		for index := 0; index <= 1000/2; index++ {
			data = protowire.AppendTag(data, 2, protowire.BytesType)
			data = protowire.AppendBytes(data, []byte{0x10, 0x01})
		}
		_, _, err := parseBoundedProfile(data, 32*MiB, 1000)
		require.ErrorContains(t, err, "parsing budget")
		require.ErrorContains(t, err, "limit=1000")
		require.ErrorContains(t, err, "decoded_bytes=")
	})
	t.Run("shared large labels", func(t *testing.T) {
		parsed := &pprofile.Profile{SampleType: []*pprofile.ValueType{{Type: "samples", Unit: "count"}}}
		for index := 0; index < 1024; index++ {
			parsed.Sample = append(parsed.Sample, &pprofile.Sample{
				Value: []int64{1}, Label: map[string][]string{"large": {strings.Repeat("x", 64*1024)}},
			})
		}
		buffer := new(bytes.Buffer)
		require.NoError(t, parsed.Write(buffer))
		_, _, err := parseBoundedProfile(buffer.Bytes(), MiB, 0)
		require.ErrorContains(t, err, "expanded sample budget")
	})
}

func TestKubernetesProfileParsingBudgetBoundary(t *testing.T) {
	for _, limit := range []int{1000000, 2000000} {
		t.Run(strconv.Itoa(limit), func(t *testing.T) {
			parsed := &pprofile.Profile{SampleType: []*pprofile.ValueType{{Type: "samples", Unit: "count"}}}
			buffer := new(bytes.Buffer)
			require.NoError(t, parsed.WriteUncompressed(buffer))
			data := buffer.Bytes()
			budget := profileWireBudget{fields: limit, memory: maxKubernetesProfileMemory}
			require.NoError(t, budget.check(data, "profile"))
			// Unknown fields consume budget without allocating samples in the parser.
			for index := 0; index < budget.fields; index++ {
				data = protowire.AppendTag(data, 99, protowire.VarintType)
				data = protowire.AppendVarint(data, 0)
			}
			_, _, err := parseBoundedProfile(data, 32*MiB, limit)
			require.NoError(t, err, "exactly exhausting the configured budget must be allowed")
			data = protowire.AppendTag(data, 99, protowire.VarintType)
			data = protowire.AppendVarint(data, 0)
			_, _, err = parseBoundedProfile(data, 32*MiB, limit)
			require.ErrorContains(t, err, "parsing budget")
		})
	}
}

func TestKubernetesProfileSharedSymbols(t *testing.T) {
	function := &pprofile.Function{ID: 1, Name: strings.Repeat("symbol", 12000), Filename: "service.go"}
	location := &pprofile.Location{ID: 1, Line: []pprofile.Line{{Function: function, Line: 42}}}
	parsed := &pprofile.Profile{
		SampleType: []*pprofile.ValueType{{Type: "samples", Unit: "count"}},
		Function:   []*pprofile.Function{function},
		Location:   []*pprofile.Location{location},
	}
	for index := 0; index < 200; index++ {
		parsed.Sample = append(parsed.Sample, &pprofile.Sample{Location: []*pprofile.Location{location}, Value: []int64{1}})
	}
	buffer := new(bytes.Buffer)
	require.NoError(t, parsed.Write(buffer))
	_, _, err := parseBoundedProfile(buffer.Bytes(), MiB, 0)
	require.NoError(t, err, "shared symbols occupy storage once, regardless of sample count")
}

func TestKubernetesProfileDeltaCacheBudgetAndChurn(t *testing.T) {
	data, err := os.ReadFile("metrics/testdata/delta-heap.pprof")
	require.NoError(t, err)
	buffer := new(bytes.Buffer)
	_, err = io.Copy(buffer, io.LimitReader(bytes.NewReader(data), 32*MiB+1))
	require.NoError(t, err)
	_, decoded, err := parseBoundedProfile(buffer.Bytes(), 32*MiB, 0)
	require.NoError(t, err)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, writeErr := writer.Write(data)
		assert.NoError(t, writeErr)
	}))
	defer server.Close()
	manager := newTestKubernetesProfileManager(t, []*KubernetesProfiler{{Port: "pprof"}})
	manager.deltaCache = newProfileDeltaCache(2 * (int64(cap(decoded)) + profileDeltaEntryOverhead))
	var profilers []*GoProfiler
	for index := 0; index < 8; index++ {
		collector, createErr := manager.newGoCollector(manager.rules[0], server.URL, manager.input)
		require.NoError(t, createErr)
		profiler := collector.(*goProfileTargetCollector).profiler
		profilers = append(profilers, profiler)
		profileData, pullErr := profiler.pullProfileItem(context.Background(), "heap", profileConfigMap["heap"], time.Second)
		require.NoError(t, pullErr)
		assert.Nil(t, profileData)
		assert.Empty(t, profiler.deltas, "idle targets must not retain parsed profiles")
		assert.LessOrEqual(t, manager.deltaCache.used, manager.deltaCache.limit)
	}
	require.Len(t, manager.deltaCache.entries, 2)
	profileData, err := profilers[0].pullProfileItem(context.Background(), "heap", profileConfigMap["heap"], time.Second)
	require.NoError(t, err)
	assert.Nil(t, profileData, "an evicted baseline must be rebuilt without emitting a delta")
	profileData, err = profilers[0].pullProfileItem(context.Background(), "heap", profileConfigMap["heap"], time.Second)
	require.NoError(t, err)
	require.NotNil(t, profileData)
	_, err = pprofile.ParseData(profileData.buf.Bytes())
	require.NoError(t, err)
	for _, profiler := range profilers {
		manager.retireTarget(&kubernetesProfileTarget{collector: &goProfileTargetCollector{profiler: profiler}})
	}
	assert.Empty(t, manager.deltaCache.entries)
	assert.Zero(t, manager.deltaCache.used)
	_, err = profilers[0].pullProfileItem(context.Background(), "heap", profileConfigMap["heap"], time.Second)
	require.NoError(t, err)
	assert.Empty(t, manager.deltaCache.entries, "a retiring worker must not recreate its baseline")
}
