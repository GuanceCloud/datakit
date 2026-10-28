// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package ddtrace

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DataDog/sketches-go/ddsketch"
	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/require"
	"github.com/ugorji/go/codec"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	itrace "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/trace"
	"google.golang.org/protobuf/proto"
)

func TestClientStatsSingleSpanSampling(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		for _, priority := range []float64{-3, -1, 0} {
			ipt := NewTestInput(dkio.NewMockedFeeder())
			ipt.ClientStatsEnable = enabled
			trace := DDTrace{
				&DDSpan{Service: "single-span-test", Name: "parent", TraceID: 1, SpanID: 1,
					Metrics: map[string]float64{keyPriority: priority}},
				&DDSpan{Service: "single-span-test", Name: "selected", TraceID: 1, SpanID: 2, ParentID: 1,
					Metrics: map[string]float64{keyPriority: priority, "_dd.span_sampling.mechanism": 8}},
			}
			got := ipt.ddtraceToDkTrace(trace, nil, "127.0.0.1", time.Now())
			if !enabled {
				require.Empty(t, got)
				continue
			}
			require.Len(t, got, 1)
			require.Equal(t, "selected", got[0].GetTag(itrace.TagOperation))
			sampler := (&itrace.Sampler{SamplingRateGlobal: 0}).Init()
			kept, dropped := sampler.Sample(log, got)
			require.False(t, dropped)
			require.Len(t, kept, 1)
		}
	}
}

func statsSketch(t *testing.T, values ...float64) []byte {
	t.Helper()
	sketch, err := ddsketch.LogCollapsingLowestDenseDDSketch(1.0/128, 1024)
	require.NoError(t, err)
	for _, value := range values {
		require.NoError(t, sketch.Add(value))
	}
	out, err := proto.Marshal(sketch.ToProto())
	require.NoError(t, err)
	return out
}

func statsPayload(t *testing.T) clientStatsPayload {
	t.Helper()
	return clientStatsPayload{
		RuntimeID: "runtime-1", Sequence: 7, Service: "app", Env: "test", Version: "1.2.3",
		Stats: []clientStatsBucket{{
			Start: time.Now().UnixNano(), Duration: int64(10 * time.Second),
			Stats: []clientStatsEntry{{
				Name: "servlet.request", Service: "app", Resource: "GET /order", Type: "web",
				SpanKind: "server", HTTPStatusCode: 200, IsTraceRoot: 1,
				Hits: 2, Errors: 1, TopLevelHits: 2, Duration: int64(300 * time.Millisecond),
				OkSummary:    statsSketch(t, float64(100*time.Millisecond)),
				ErrorSummary: statsSketch(t, float64(200*time.Millisecond)),
				PeerTags:     []string{"db.system:postgresql"},
			}},
		}},
	}
}

func encodeStats(t *testing.T, payload clientStatsPayload) []byte {
	t.Helper()
	var out []byte
	require.NoError(t, codec.NewEncoderBytes(&out, &codec.MsgpackHandle{}).Encode(payload))
	return out
}

func postStats(ipt *Input, body []byte) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, stats, bytes.NewReader(body))
	ipt.handleDDStats(rec, req)
	return rec
}

// This fixture was encoded with Java MessagePack and sketches-java using the
// BitwiseLinearlyInterpolatedMapping and CollapsingLowestDenseStore selected by
// dd-trace-java's DDSketchHistograms implementation.
func TestClientStatsJavaWireFixture(t *testing.T) {
	body, err := os.ReadFile("testdata/client_stats_java.msgpack")
	require.NoError(t, err)
	payload, err := decodeClientStats(body)
	require.NoError(t, err)
	require.Equal(t, "java-fixture", payload.RuntimeID)
	require.Equal(t, int64(3), payload.Sequence)
	require.Equal(t, int64(2), payload.Stats[0].Stats[0].Hits)
	payload.Stats[0].Start = time.Now().UnixNano()
	ipt := defaultInput()
	points, err := ipt.clientStatsPoints(&payload)
	require.NoError(t, err)
	require.Len(t, points, 23)
	require.Equal(t, "checkout", points[0].GetTag("service"))
}

func TestClientStatsIngestAndDedup(t *testing.T) {
	feed := dkio.NewMockedFeeder()
	ipt := defaultInput()
	ipt.ClientStatsEnable = true
	ipt.ClientStatsTagWhitelist = []string{"db.system"}
	ipt.feeder = feed
	payload := statsPayload(t)
	body := encodeStats(t, payload)

	require.Equal(t, http.StatusOK, postStats(ipt, body).Code)
	points, err := feed.AnyPoints(time.Second)
	require.NoError(t, err)
	require.Len(t, points, 23)
	counts := points[0]
	require.Equal(t, statsMeasurement, counts.Name())
	require.Equal(t, int64(2), counts.Get("hits"))
	require.Equal(t, int64(1), counts.Get("errors"))
	require.Equal(t, int64(300*time.Millisecond), counts.Get("duration_ns"))
	require.Equal(t, payload.Stats[0].Start, counts.Time().UnixNano())
	require.Equal(t, "postgresql", counts.GetTag("extra_db_system"))
	require.Equal(t, "server", counts.GetTag("span_kind"))
	for _, status := range []string{"ok", "error"} {
		foundInf, foundLow, foundHigh := false, false, false
		for _, pt := range points[1:] {
			if pt.GetTag("status") != status {
				continue
			}
			switch pt.GetTag("le") {
			case "+Inf":
				foundInf = true
				require.Equal(t, float64(1), pt.Get("latency_bucket"))
			case "50000":
				foundLow = true
				require.Equal(t, float64(0), pt.Get("latency_bucket"))
			case "250000":
				foundHigh = true
				require.Equal(t, float64(1), pt.Get("latency_bucket"))
			}
		}
		require.True(t, foundInf && foundLow && foundHigh)
	}

	require.Equal(t, http.StatusOK, postStats(ipt, body).Code)
	_, err = feed.AnyPoints(20 * time.Millisecond)
	require.ErrorIs(t, err, dkio.ErrTimeout)

	payload.Sequence++
	require.Equal(t, http.StatusOK, postStats(ipt, encodeStats(t, payload)).Code)
	_, err = feed.AnyPoints(time.Second)
	require.NoError(t, err)
}

func TestClientStatsRejectsInvalidPayload(t *testing.T) {
	base := statsPayload(t)
	tests := []struct {
		name string
		edit func(*clientStatsPayload)
	}{
		{"negative hits", func(p *clientStatsPayload) { p.Stats[0].Stats[0].Hits = -1 }},
		{"errors above hits", func(p *clientStatsPayload) { p.Stats[0].Stats[0].Errors = 3 }},
		{"sketch mismatch", func(p *clientStatsPayload) { p.Stats[0].Stats[0].Hits = 3 }},
		{"bad sketch", func(p *clientStatsPayload) { p.Stats[0].Stats[0].OkSummary = []byte{0xff} }},
		{"bad time", func(p *clientStatsPayload) { p.Stats[0].Start = 0 }},
		{"too many tags", func(p *clientStatsPayload) { p.Stats[0].Stats[0].PeerTags = make([]string, maxStatsTags+1) }},
		{"too many entries", func(p *clientStatsPayload) { p.Stats[0].Stats = make([]clientStatsEntry, maxStatsEntries+1) }},
		{"long resource", func(p *clientStatsPayload) { p.Stats[0].Stats[0].Resource = strings.Repeat("x", maxStatsString+1) }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := base
			p.Stats = append([]clientStatsBucket(nil), base.Stats...)
			p.Stats[0].Stats = append([]clientStatsEntry(nil), base.Stats[0].Stats...)
			tc.edit(&p)
			ipt := defaultInput()
			ipt.ClientStatsEnable = true
			ipt.feeder = dkio.NewMockedFeeder()
			want := http.StatusBadRequest
			if tc.name == "too many tags" || tc.name == "too many entries" || tc.name == "long resource" {
				want = http.StatusRequestEntityTooLarge
			}
			require.Equal(t, want, postStats(ipt, encodeStats(t, p)).Code)
		})
	}
}

func TestClientStatsHTTPFailures(t *testing.T) {
	ipt := defaultInput()
	ipt.feeder = dkio.NewMockedFeeder()
	body := encodeStats(t, statsPayload(t))
	require.Equal(t, http.StatusNotFound, postStats(ipt, body).Code)
	ipt.ClientStatsEnable = true
	require.Equal(t, http.StatusBadRequest, postStats(ipt, []byte{0xff}).Code)
	require.Equal(t, http.StatusRequestEntityTooLarge, postStats(ipt, bytes.Repeat([]byte{0}, maxStatsBody+1)).Code)
	ipt.feeder = &failingStatsFeeder{}
	require.Equal(t, http.StatusServiceUnavailable, postStats(ipt, body).Code)
}

type failingStatsFeeder struct{ *dkio.MockedFeeder }

func (*failingStatsFeeder) Feed(point.Category, []*point.Point, ...dkio.FeedOption) error {
	return errors.New("unavailable")
}

func TestClientStatsEmptyAndMultipleBuckets(t *testing.T) {
	payload := statsPayload(t)
	payload.Stats[0].Stats[0].Hits = 1
	payload.Stats[0].Stats[0].Errors = 0
	payload.Stats[0].Stats[0].TopLevelHits = 1
	payload.Stats[0].Stats[0].Duration = int64(100 * time.Millisecond)
	payload.Stats[0].Stats[0].ErrorSummary = statsSketch(t)
	payload.Stats = append(payload.Stats, clientStatsBucket{
		Start: time.Now().UnixNano(), Duration: int64(10 * time.Second),
	})
	ipt := defaultInput()
	ipt.ClientStatsEnable = true
	feed := dkio.NewMockedFeeder()
	ipt.feeder = feed
	require.Equal(t, http.StatusOK, postStats(ipt, encodeStats(t, payload)).Code)
	points, err := feed.AnyPoints(time.Second)
	require.NoError(t, err)
	require.Len(t, points, 12)
	require.Equal(t, int64(1), points[0].Get("hits"))
	require.Equal(t, int64(0), points[0].Get("errors"))
}

func TestClientStatsUnknownFieldsAndTrailingData(t *testing.T) {
	payload := statsPayload(t)
	body := map[string]interface{}{
		"RuntimeID": payload.RuntimeID, "Sequence": payload.Sequence,
		"Service": payload.Service, "Env": payload.Env, "Version": payload.Version,
		"Stats": payload.Stats, "UnknownFutureField": "ignored",
	}
	var encoded []byte
	require.NoError(t, codec.NewEncoderBytes(&encoded, &codec.MsgpackHandle{}).Encode(body))
	got, err := decodeClientStats(encoded)
	require.NoError(t, err)
	require.Equal(t, payload.RuntimeID, got.RuntimeID)
	_, err = decodeClientStats(append(encoded, 0xc0))
	require.Error(t, err)
}

func TestClientStatsSeriesKeysIncludeLatency(t *testing.T) {
	ipt := defaultInput()
	payload := statsPayload(t)
	points, err := ipt.clientStatsPoints(&payload)
	require.NoError(t, err)
	keys := statsSeriesKeys(points)
	require.Len(t, keys, len(points))
	require.NotEqual(t, keys[0], keys[1])
}

func TestClientStatsSeriesLimit(t *testing.T) {
	d := newStatsDeduper()
	for i := range statsSeriesCapacity {
		d.series[strconv.Itoa(i)] = time.Now()
	}
	called := false
	_, err := d.accept(statsPayloadKey{"runtime", 1}, []string{"new-series"}, func() error {
		called = true
		return nil
	})
	require.ErrorIs(t, err, errStatsSeriesLimit)
	require.False(t, called)
	require.Empty(t, d.entries)
}

func TestClientStatsBusyAndChunkedBodyLimit(t *testing.T) {
	ipt := defaultInput()
	ipt.ClientStatsEnable = true
	for i := 0; i < maxStatsConcurrent; i++ {
		ipt.clientStatsSlots <- struct{}{}
	}
	require.Equal(t, http.StatusServiceUnavailable, postStats(ipt, encodeStats(t, statsPayload(t))).Code)
	for i := 0; i < maxStatsConcurrent; i++ {
		<-ipt.clientStatsSlots
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, stats, bytes.NewReader(bytes.Repeat([]byte{0}, maxStatsBody+1)))
	req.ContentLength = -1
	ipt.handleDDStats(rec, req)
	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
}

func TestClientStatsFeedFailureCanRetry(t *testing.T) {
	ipt := defaultInput()
	ipt.ClientStatsEnable = true
	ipt.feeder = &failingStatsFeeder{}
	body := encodeStats(t, statsPayload(t))
	require.Equal(t, http.StatusServiceUnavailable, postStats(ipt, body).Code)
	feed := dkio.NewMockedFeeder()
	ipt.feeder = feed
	require.Equal(t, http.StatusOK, postStats(ipt, body).Code)
	_, err := feed.AnyPoints(time.Second)
	require.NoError(t, err)
}

func TestClientStatsInfoNegotiation(t *testing.T) {
	for _, tc := range []struct {
		name       string
		enabled    bool
		excludes   []int
		qpsEnabled bool
		autoReport bool
	}{
		{name: "disabled"},
		{name: "enabled", enabled: true, autoReport: true},
		{name: "priority bypass", enabled: true, excludes: []int{0}},
		{name: "qps derived from spans", enabled: true, qpsEnabled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ipt := defaultInput()
			ipt.ClientStatsEnable = tc.enabled
			ipt.SamplingPriorityDropExcludes = tc.excludes
			ipt.TracingMetricQPSEnable = tc.qpsEnabled
			rec := httptest.NewRecorder()
			ipt.handleDDInfo(rec, httptest.NewRequest(http.MethodGet, info, nil))
			require.Equal(t, http.StatusOK, rec.Code)
			var got ddInfoPayload
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			require.Equal(t, tc.enabled, containsStatsEndpoint(got.Endpoints))
			require.Equal(t, tc.autoReport, got.ClientDropP0s)
			require.Empty(t, got.FeatureFlags)
			if tc.autoReport {
				require.Equal(t, ddInfoClientStatsAgentVersion, got.Version)
			} else {
				require.Equal(t, ddInfoAgentVersion, got.Version)
			}
		})
	}
}

func containsStatsEndpoint(endpoints []string) bool {
	for _, endpoint := range endpoints {
		if endpoint == stats {
			return true
		}
	}
	return false
}

func TestClientStatsEnvironmentConfig(t *testing.T) {
	ipt := defaultInput()
	ipt.ReadEnv(map[string]string{
		"ENV_INPUT_DDTRACE_CLIENT_STATS_ENABLE":        "true",
		"ENV_INPUT_DDTRACE_CLIENT_STATS_TAG_WHITELIST": `["db.system"]`,
	})
	require.True(t, ipt.ClientStatsEnable)
	require.Equal(t, []string{"db.system"}, ipt.ClientStatsTagWhitelist)
}
