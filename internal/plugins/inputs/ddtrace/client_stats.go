// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package ddtrace

import (
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DataDog/sketches-go/ddsketch"
	"github.com/DataDog/sketches-go/ddsketch/pb/sketchpb"
	"github.com/DataDog/sketches-go/ddsketch/store"
	"github.com/GuanceCloud/cliutils/point"
	"github.com/ugorji/go/codec"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
	"google.golang.org/protobuf/proto"
)

const (
	statsMeasurement        = "ddtrace_client_stats"
	statsLatencyMeasurement = "ddtrace_client_stats_latency"
	maxStatsBody            = 2 << 20
	maxStatsConcurrent      = 4
	maxStatsBuckets         = 32
	maxStatsEntries         = 256
	maxStatsTags            = 16
	maxStatsString          = 512
	maxStatsCount           = 1_000_000_000_000
	statsDedupCapacity      = 4096
	statsSeriesCapacity     = 4096
	statsDedupTTL           = 2 * time.Hour
)

// Fixed cumulative boundaries in microseconds. DDSketch bins are represented by
// their central value when converted, so counts close to a boundary are approximate.
var statsLatencyBounds = []int64{1000, 5000, 10000, 50000, 100000, 250000, 500000, 1000000, 2500000, 5000000}

type clientStatsMeasurement struct {
	latency bool
}

func (m clientStatsMeasurement) Info() *inputs.MeasurementInfo {
	tags := map[string]interface{}{
		"source":           &inputs.TagInfo{Desc: "Client stats origin"},
		"service":          &inputs.TagInfo{Desc: "Service name"},
		"env":              &inputs.TagInfo{Desc: "Application environment"},
		"version":          &inputs.TagInfo{Desc: "Application version"},
		"name":             &inputs.TagInfo{Desc: "Span operation name"},
		"resource":         &inputs.TagInfo{Desc: "Span resource"},
		"type":             &inputs.TagInfo{Desc: "Span type"},
		"http_status_code": &inputs.TagInfo{Desc: "HTTP status code"},
		"span_kind":        &inputs.TagInfo{Desc: "Server, client, producer, or consumer"},
		"is_trace_root":    &inputs.TagInfo{Desc: "Tracer tri-state: 0 unknown, 1 true, 2 false"},
	}
	if m.latency {
		tags["status"] = &inputs.TagInfo{Desc: "OK or error distribution"}
		tags["le"] = &inputs.TagInfo{Desc: "Cumulative bucket upper bound in microseconds"}
		return &inputs.MeasurementInfo{
			Name: statsLatencyMeasurement, Cat: point.Metric,
			Desc:   "Approximate cumulative latency buckets decoded from client DDSketch",
			DescZh: "客户端 DDSketch 转换得到的近似累计延迟桶",
			Tags:   tags,
			Fields: map[string]interface{}{
				"latency_bucket": &inputs.FieldInfo{Type: inputs.Count, DataType: inputs.Float, Unit: inputs.NCount,
					Desc: "Count at or below the le boundary during this Java stats bucket"},
			},
		}
	}
	return &inputs.MeasurementInfo{
		Name: statsMeasurement, Cat: point.Metric,
		Desc:   "Client-computed DDTrace aggregate deltas per Java stats bucket",
		DescZh: "Java 客户端统计时间桶内的增量指标",
		Tags:   tags,
		Fields: map[string]interface{}{
			"hits":               &inputs.FieldInfo{Type: inputs.Count, DataType: inputs.Int, Unit: inputs.NCount, Desc: "Hits in this bucket"},
			"errors":             &inputs.FieldInfo{Type: inputs.Count, DataType: inputs.Int, Unit: inputs.NCount, Desc: "Errored hits in this bucket"},
			"top_level_hits":     &inputs.FieldInfo{Type: inputs.Count, DataType: inputs.Int, Unit: inputs.NCount, Desc: "Top-level hits in this bucket"},
			"duration_ns":        &inputs.FieldInfo{Type: inputs.Gauge, DataType: inputs.Int, Unit: inputs.DurationNS, Desc: "Sum of hit durations"},
			"bucket_duration_ns": &inputs.FieldInfo{Type: inputs.Gauge, DataType: inputs.Int, Unit: inputs.DurationNS, Desc: "Reporting bucket duration"},
		},
	}
}

type clientStatsPayload struct {
	RuntimeID string              `codec:"RuntimeID"`
	Sequence  int64               `codec:"Sequence"`
	Hostname  string              `codec:"Hostname"`
	Service   string              `codec:"Service"`
	Env       string              `codec:"Env"`
	Version   string              `codec:"Version"`
	Stats     []clientStatsBucket `codec:"Stats"`
}

type clientStatsBucket struct {
	Start    int64              `codec:"Start"`
	Duration int64              `codec:"Duration"`
	Stats    []clientStatsEntry `codec:"Stats"`
}

type clientStatsEntry struct {
	Name                 string   `codec:"Name"`
	Service              string   `codec:"Service"`
	Resource             string   `codec:"Resource"`
	Type                 string   `codec:"Type"`
	HTTPStatusCode       int64    `codec:"HTTPStatusCode"`
	SpanKind             string   `codec:"SpanKind"`
	IsTraceRoot          int64    `codec:"IsTraceRoot"`
	PeerTags             []string `codec:"PeerTags"`
	AdditionalMetricTags []string `codec:"AdditionalMetricTags"`
	HTTPMethod           string   `codec:"HTTPMethod"`
	HTTPEndpoint         string   `codec:"HTTPEndpoint"`
	GRPCStatusCode       string   `codec:"GRPCStatusCode"`
	Hits                 int64    `codec:"Hits"`
	Errors               int64    `codec:"Errors"`
	TopLevelHits         int64    `codec:"TopLevelHits"`
	Duration             int64    `codec:"Duration"`
	OkSummary            []byte   `codec:"OkSummary"`
	ErrorSummary         []byte   `codec:"ErrorSummary"`
}

type statsPayloadKey struct {
	runtimeID string
	sequence  int64
}

type statsDeduper struct {
	mu      sync.Mutex
	entries map[statsPayloadKey]time.Time
	series  map[string]time.Time
}

var (
	errStatsSeriesLimit = errors.New("client stats series limit reached")
	errStatsLimit       = errors.New("client stats payload limit reached")
)

func newStatsDeduper() *statsDeduper {
	return &statsDeduper{
		entries: make(map[statsPayloadKey]time.Time),
		series:  make(map[string]time.Time),
	}
}

// Keep the lock until Feed returns: a concurrent duplicate must not be
// acknowledged before the first copy has actually been accepted.
func (d *statsDeduper) accept(key statsPayloadKey, series []string, feed func() error) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	now := time.Now()
	if at, ok := d.entries[key]; ok && now.Sub(at) < statsDedupTTL {
		return true, nil
	}
	for k, at := range d.series {
		if now.Sub(at) >= statsDedupTTL {
			delete(d.series, k)
		}
	}
	newSeries := 0
	seen := make(map[string]struct{}, len(series))
	for _, item := range series {
		if _, duplicate := seen[item]; duplicate {
			continue
		}
		seen[item] = struct{}{}
		if _, exists := d.series[item]; !exists {
			newSeries++
		}
	}
	if len(d.series)+newSeries > statsSeriesCapacity {
		return false, errStatsSeriesLimit
	}
	if err := feed(); err != nil {
		return false, err
	}
	for item := range seen {
		d.series[item] = now
	}
	if len(d.entries) >= statsDedupCapacity {
		var oldest statsPayloadKey
		oldestAt := now
		for k, at := range d.entries {
			if now.Sub(at) >= statsDedupTTL {
				delete(d.entries, k)
			} else if !at.After(oldestAt) {
				oldest, oldestAt = k, at
			}
		}
		if len(d.entries) >= statsDedupCapacity {
			delete(d.entries, oldest)
		}
	}
	d.entries[key] = now
	return false, nil
}

func (ipt *Input) handleDDStats(resp http.ResponseWriter, req *http.Request) {
	started := time.Now()
	outcome := "accepted"
	defer func() {
		clientStatsRequests.WithLabelValues(outcome).Inc()
		clientStatsDuration.Observe(time.Since(started).Seconds())
	}()
	if !ipt.ClientStatsEnable {
		outcome = "disabled"
		http.NotFound(resp, req)
		return
	}
	ipt.clientStatsOnce.Do(func() {
		if ipt.clientStatsDeduper == nil {
			ipt.clientStatsDeduper = newStatsDeduper()
		}
		if ipt.clientStatsSlots == nil {
			ipt.clientStatsSlots = make(chan struct{}, maxStatsConcurrent)
		}
	})
	if ipt.clientStatsSlots != nil {
		select {
		case ipt.clientStatsSlots <- struct{}{}:
			defer func() { <-ipt.clientStatsSlots }()
		default:
			outcome = "busy"
			http.Error(resp, "stats receiver busy", http.StatusServiceUnavailable)
			return
		}
	}
	if req.ContentLength > maxStatsBody {
		outcome = "oversize"
		http.Error(resp, "stats payload too large", http.StatusRequestEntityTooLarge)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(resp, req.Body, maxStatsBody))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			outcome = "oversize"
			http.Error(resp, "stats payload too large", http.StatusRequestEntityTooLarge)
		} else {
			outcome = "read_error"
			http.Error(resp, "cannot read stats payload", http.StatusBadRequest)
		}
		return
	}
	payload, err := decodeClientStats(body)
	if err != nil {
		outcome = "decode_error"
		writeStatsBadPayload(resp, err)
		return
	}
	points, err := ipt.clientStatsPoints(&payload)
	if err != nil {
		outcome = "validation_error"
		writeStatsBadPayload(resp, err)
		return
	}
	duplicate, err := ipt.clientStatsDeduper.accept(statsPayloadKey{payload.RuntimeID, payload.Sequence}, statsSeriesKeys(points), func() error {
		if len(points) == 0 {
			return nil
		}
		return ipt.feeder.Feed(point.Metric, points,
			dkio.WithSource(dkio.FeedSource(inputName, statsMeasurement)), dkio.WithInput(inputName))
	})
	if errors.Is(err, errStatsSeriesLimit) {
		outcome = "series_limit"
		http.Error(resp, "stats series limit reached", http.StatusTooManyRequests)
		return
	}
	if err != nil {
		outcome = "feed_error"
		log.Errorf("ddtrace client stats feed failed: %v", err)
		http.Error(resp, "cannot accept stats payload", http.StatusServiceUnavailable)
		return
	}
	if duplicate {
		outcome = "duplicate"
	} else {
		clientStatsBuckets.Add(float64(len(payload.Stats)))
		for _, bucket := range payload.Stats {
			clientStatsEntries.Add(float64(len(bucket.Stats)))
		}
	}
	resp.WriteHeader(http.StatusOK)
}

func writeStatsBadPayload(resp http.ResponseWriter, err error) {
	if errors.Is(err, errStatsLimit) {
		http.Error(resp, "stats payload limit reached", http.StatusRequestEntityTooLarge)
		return
	}
	http.Error(resp, "invalid stats payload", http.StatusBadRequest)
}

func statsSeriesKeys(points []*point.Point) []string {
	keys := make([]string, 0, len(points))
	for _, pt := range points {
		tags := pt.MapTags()
		names := make([]string, 0, len(tags))
		for name := range tags {
			names = append(names, name)
		}
		sort.Strings(names)
		var key strings.Builder
		key.WriteString(pt.Name())
		key.WriteByte(':')
		for _, name := range names {
			key.WriteString(strconv.Itoa(len(name)))
			key.WriteByte(':')
			key.WriteString(name)
			key.WriteString(strconv.Itoa(len(tags[name])))
			key.WriteByte(':')
			key.WriteString(tags[name])
		}
		keys = append(keys, key.String())
	}
	return keys
}

func decodeClientStats(body []byte) (clientStatsPayload, error) {
	var payload clientStatsPayload
	if len(body) == 0 {
		return payload, errors.New("empty payload")
	}
	if err := validateClientStats(body); err != nil {
		return payload, err
	}
	handle := &codec.MsgpackHandle{}
	handle.MaxInitLen = maxStatsEntries
	handle.MaxDepth = 12
	dec := codec.NewDecoderBytes(body, handle)
	if err := dec.Decode(&payload); err != nil {
		return payload, err
	}
	if dec.NumBytesRead() != len(body) {
		return payload, errors.New("trailing data")
	}
	if len(payload.RuntimeID) > maxStatsString || len(payload.Stats) > maxStatsBuckets ||
		len(payload.Service) > maxStatsString || len(payload.Env) > maxStatsString ||
		len(payload.Version) > maxStatsString || len(payload.Hostname) > maxStatsString {
		return payload, errStatsLimit
	}
	if payload.RuntimeID == "" || payload.Sequence < 0 {
		return payload, errors.New("invalid payload metadata")
	}
	entries := 0
	for _, bucket := range payload.Stats {
		entries += len(bucket.Stats)
		if entries > maxStatsEntries {
			return payload, errStatsLimit
		}
	}
	return payload, nil
}

func (ipt *Input) clientStatsPoints(payload *clientStatsPayload) ([]*point.Point, error) {
	points := make([]*point.Point, 0, maxStatsEntries)
	now := time.Now()
	for _, bucket := range payload.Stats {
		if bucket.Start <= 0 || bucket.Duration <= 0 || bucket.Duration > int64(time.Hour) ||
			bucket.Start < now.Add(-365*24*time.Hour).UnixNano() || bucket.Start > now.Add(24*time.Hour).UnixNano() {
			return nil, errors.New("invalid stats bucket time")
		}
		for _, entry := range bucket.Stats {
			entryPoints, err := ipt.clientStatsEntryPoints(payload, &bucket, &entry)
			if err != nil {
				return nil, err
			}
			points = append(points, entryPoints...)
		}
	}
	return points, nil
}

func (ipt *Input) clientStatsEntryPoints(payload *clientStatsPayload, bucket *clientStatsBucket, entry *clientStatsEntry) ([]*point.Point, error) {
	if entry.Hits < 0 || entry.Hits > maxStatsCount || entry.Errors < 0 || entry.Errors > entry.Hits ||
		entry.TopLevelHits < 0 || entry.TopLevelHits > entry.Hits || entry.Duration < 0 ||
		entry.HTTPStatusCode < 0 || entry.HTTPStatusCode > 999 || entry.IsTraceRoot < 0 || entry.IsTraceRoot > 2 {
		return nil, errors.New("invalid stats entry")
	}
	if len(entry.PeerTags)+len(entry.AdditionalMetricTags) > maxStatsTags {
		return nil, errStatsLimit
	}
	for _, value := range []string{entry.Name, entry.Service, entry.Resource, entry.Type, entry.SpanKind, entry.HTTPMethod, entry.HTTPEndpoint, entry.GRPCStatusCode} {
		if len(value) > maxStatsString {
			return nil, errStatsLimit
		}
	}
	okSketch, err := decodeStatsSketch(entry.OkSummary, entry.Hits-entry.Errors)
	if err != nil {
		return nil, fmt.Errorf("ok summary: %w", err)
	}
	errorSketch, err := decodeStatsSketch(entry.ErrorSummary, entry.Errors)
	if err != nil {
		return nil, fmt.Errorf("error summary: %w", err)
	}
	tags := map[string]string{
		"source": "ddtrace_client_stats", "env": payload.Env, "service": entry.Service,
		"version": payload.Version, "name": entry.Name, "resource": entry.Resource,
		"type": entry.Type, "http_status_code": strconv.FormatInt(entry.HTTPStatusCode, 10),
		"span_kind": entry.SpanKind, "is_trace_root": strconv.FormatInt(entry.IsTraceRoot, 10),
	}
	if tags["service"] == "" {
		tags["service"] = payload.Service
	}
	if entry.HTTPMethod != "" {
		tags["http_method"] = entry.HTTPMethod
	}
	if entry.HTTPEndpoint != "" {
		tags["http_endpoint"] = entry.HTTPEndpoint
	}
	if entry.GRPCStatusCode != "" {
		tags["grpc_status_code"] = entry.GRPCStatusCode
	}
	whitelist := make(map[string]struct{}, len(ipt.ClientStatsTagWhitelist))
	for _, name := range ipt.ClientStatsTagWhitelist {
		whitelist[name] = struct{}{}
	}
	for _, item := range append(append([]string{}, entry.PeerTags...), entry.AdditionalMetricTags...) {
		if len(item) > maxStatsString {
			return nil, errStatsLimit
		}
		key, value, ok := strings.Cut(item, ":")
		if !ok {
			return nil, errors.New("invalid stats tag")
		}
		if _, allowed := whitelist[key]; allowed {
			tags["extra_"+strings.ReplaceAll(key, ".", "_")] = value
		}
	}
	if len(ipt.Tags) > maxStatsTags {
		return nil, errStatsLimit
	}
	for k, v := range ipt.Tags {
		if _, exists := tags[k]; !exists && len(k) <= maxStatsString && len(v) <= maxStatsString {
			tags[k] = v
		}
	}
	ts := time.Unix(0, bucket.Start)
	fields := map[string]interface{}{
		"hits": entry.Hits, "errors": entry.Errors, "top_level_hits": entry.TopLevelHits,
		"duration_ns": entry.Duration, "bucket_duration_ns": bucket.Duration,
	}
	pts := []*point.Point{point.NewPoint(statsMeasurement,
		append(point.NewTags(tags), point.NewKVs(fields)...), append(point.DefaultMetricOptions(), point.WithTime(ts))...)}
	for status, sketch := range map[string]*ddsketch.DDSketch{"ok": okSketch, "error": errorSketch} {
		if sketch == nil || sketch.GetCount() == 0 {
			continue
		}
		counts := make([]float64, len(statsLatencyBounds)+1)
		sketch.ForEach(func(value, count float64) bool {
			valueUS := value / float64(time.Microsecond)
			for i, bound := range statsLatencyBounds {
				if valueUS <= float64(bound) {
					counts[i] += count
				}
			}
			counts[len(counts)-1] += count
			return false
		})
		for i, count := range counts {
			latencyTags := make(map[string]string, len(tags)+2)
			for k, v := range tags {
				latencyTags[k] = v
			}
			latencyTags["status"] = status
			if i == len(statsLatencyBounds) {
				latencyTags["le"] = "+Inf"
			} else {
				latencyTags["le"] = strconv.FormatInt(statsLatencyBounds[i], 10)
			}
			pts = append(pts, point.NewPoint(statsLatencyMeasurement,
				append(point.NewTags(latencyTags), point.NewKVs(map[string]interface{}{"latency_bucket": count})...),
				append(point.DefaultMetricOptions(), point.WithTime(ts))...))
		}
	}
	for _, pt := range pts {
		if pt == nil || len(pt.Warns()) != 0 {
			return nil, errors.New("invalid client stats point")
		}
	}
	return pts, nil
}

func decodeStatsSketch(raw []byte, expected int64) (*ddsketch.DDSketch, error) {
	if len(raw) == 0 {
		if expected == 0 {
			return nil, nil
		}
		return nil, errors.New("missing sketch")
	}
	var encoded sketchpb.DDSketch
	if err := proto.Unmarshal(raw, &encoded); err != nil {
		return nil, err
	}
	if encoded.Mapping == nil || encoded.PositiveValues == nil || encoded.NegativeValues == nil {
		return nil, errors.New("incomplete sketch")
	}
	sketch, err := ddsketch.FromProtoWithStoreProvider(&encoded, store.SparseStoreConstructor)
	if err != nil {
		return nil, err
	}
	if math.Abs(sketch.GetCount()-float64(expected)) > 0.001 || math.IsNaN(sketch.GetCount()) {
		return nil, errors.New("sketch count differs from hits")
	}
	bins := 0
	valid := true
	sketch.ForEach(func(value, count float64) bool {
		bins++
		if bins > 2048 || math.IsNaN(value) || math.IsInf(value, 0) ||
			math.IsNaN(count) || math.IsInf(count, 0) || count < 0 {
			valid = false
			return true
		}
		return false
	})
	if !valid {
		return nil, errors.New("invalid sketch bins")
	}
	return sketch, nil
}
