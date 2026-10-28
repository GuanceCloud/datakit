// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package ddtrace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap/zapcore"

	"github.com/GuanceCloud/cliutils/point"
	jsoniter "github.com/json-iterator/go"
	"github.com/tinylib/msgp/msgp"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/bufpool"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/net"
	awslambda "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/awslambda"
	lambdatrace "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/awslambda/trace"
	itrace "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/trace"
)

const (
	// headerRatesPayloadVersion contains the version of sampling rates.
	// If both agent and client have the same version, the agent won't return rates in API response.
	headerRatesPayloadVersion = "Datadog-Rates-Payload-Version"
)

const (
	// KeySamplingPriority is the key of the sampling priority value in the metrics map of the root span.
	keyPriority               = "_sampling_priority_v1"
	keySpanSamplingMechanism  = "_dd.span_sampling.mechanism"
	spanSamplingRuleMechanism = 8

	// Some tracers parse /info.version as a Datadog Agent semantic version.
	ddInfoAgentVersion = "7.0.0"
	// dd-trace-java requires Agent 7.65.0 or newer before it computes client stats.
	ddInfoClientStatsAgentVersion = "7.65.0"
)

var jsonIterator = jsoniter.ConfigFastest

type traceReceivedAtKey struct{}

func markTraceReceivedAt(next http.HandlerFunc) http.HandlerFunc {
	return func(resp http.ResponseWriter, req *http.Request) {
		ctx := context.WithValue(req.Context(), traceReceivedAtKey{}, time.Now())
		next(resp, req.WithContext(ctx))
	}
}

func traceReceivedAt(req *http.Request) time.Time {
	if receivedAt, ok := req.Context().Value(traceReceivedAtKey{}).(time.Time); ok {
		return receivedAt
	}
	return time.Now()
}

func httpStatusRespFunc(resp http.ResponseWriter, req *http.Request, err error) {
	if err != nil {
		log.Error(err.Error())
		resp.WriteHeader(http.StatusBadRequest)

		return
	}

	switch req.URL.Path {
	case v1, v2, v3:
		io.WriteString(resp, "OK\n") // nolint: errcheck,gosec
	default:
		resp.Header().Set("Content-Type", "application/json")
		resp.Header().Set(headerRatesPayloadVersion, req.Header.Get(headerRatesPayloadVersion))
		resp.WriteHeader(http.StatusOK)
		resp.Write([]byte(`{}`)) // nolint: errcheck,gosec
	}
}

func (ipt *Input) handleDDTraces(resp http.ResponseWriter, req *http.Request) {
	clStr := req.Header.Get("Content-Length")
	ntraceStr := req.Header.Get("X-Datadog-Trace-Count")
	if clStr == "0" || ntraceStr == "0" {
		log.Debug("empty request body")
		httpStatusRespFunc(resp, req, nil)

		return
	}
	remoteIP, _ := net.RemoteAddr(req)
	ntrace, err := strconv.ParseInt(ntraceStr, 10, 64)
	if err != nil {
		log.Debugf("invalid X-Datadog-Trace-Count: %q, ignored", ntraceStr)
	}

	cl, err := strconv.ParseInt(clStr, 10, 64)
	if err != nil {
		log.Warnf("invalid Content-Length: %q, ignored", clStr)
	} else if ipt.maxTraceBody > 0 && cl > ipt.maxTraceBody {
		if ntrace > 0 {
			droppedTraces.WithLabelValues(req.URL.Path).Add(float64(ntrace))
		}

		log.Warnf("dropped %d trace: too large request body(%q bytes > %d bytes)", ntrace, clStr, ipt.maxTraceBody)
		resp.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}

	if ipt.maxTraceBody > 0 {
		req.Body = http.MaxBytesReader(resp, req.Body, ipt.maxTraceBody)
	}

	pbuf := bufpool.GetBuffer()
	defer bufpool.PutBuffer(pbuf)

	_, err = io.Copy(pbuf, req.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			if ntrace > 0 {
				droppedTraces.WithLabelValues(req.URL.Path).Add(float64(ntrace))
			}

			log.Warnf("dropped %d trace: request body exceeded limit(%d bytes)", ntrace, ipt.maxTraceBody)
			resp.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}

		log.Error(err.Error())
		resp.WriteHeader(http.StatusBadRequest)

		return
	}

	param := &itrace.TraceParameters{
		URLPath:    req.URL.Path,
		Media:      itrace.GetContentType(req),
		Body:       pbuf,
		RemoteIP:   remoteIP,
		ObservedAt: traceReceivedAt(req),
	}

	log.Debugf("param body len=%d", param.Body.Len())

	if err = ipt.parseDDTraces(param); err != nil {
		if errors.Is(err, msgp.ErrShortBytes) {
			log.Warn(err.Error())
		} else {
			log.Errorf("### parse ddtrace failed: %s", err.Error())
		}
		resp.WriteHeader(http.StatusBadRequest)

		return
	}

	httpStatusRespFunc(resp, req, nil)
}

// Stats endpoint is intentionally not implemented.
func handleDDStats(resp http.ResponseWriter, req *http.Request) {
	log.Infof("### %s unsupported yet", req.URL.Path)
	resp.WriteHeader(http.StatusNotFound)
}

type ddInfoPayload struct {
	Version                string       `json:"version"`
	GitCommit              string       `json:"git_commit"`
	Endpoints              []string     `json:"endpoints"`
	FeatureFlags           []string     `json:"feature_flags"`
	ClientDropP0s          bool         `json:"client_drop_p0s"`
	SpanMetaStructs        bool         `json:"span_meta_structs"`
	LongRunningSpans       bool         `json:"long_running_spans"`
	SpanEvents             bool         `json:"span_events"`
	EvpProxyAllowedHeaders []string     `json:"evp_proxy_allowed_headers"`
	Config                 ddInfoConfig `json:"config"`
	PeerTags               []string     `json:"peer_tags"`
	SpanKindsStatsComputed []string     `json:"span_kinds_stats_computed"`
	ObfuscationVersion     int          `json:"obfuscation_version"`
	FilterTags             ddInfoTags   `json:"filter_tags"`
	FilterTagsRegex        ddInfoTags   `json:"filter_tags_regex"`
	IgnoreResources        []string     `json:"ignore_resources,omitempty"`
}

type ddInfoConfig struct {
	DefaultEnv             string                        `json:"default_env"`
	TargetTPS              float64                       `json:"target_tps"`
	MaxEPS                 float64                       `json:"max_eps"`
	ReceiverPort           int                           `json:"receiver_port"`
	ReceiverSocket         string                        `json:"receiver_socket"`
	ConnectionLimit        int                           `json:"connection_limit"`
	ReceiverTimeout        int                           `json:"receiver_timeout"`
	MaxRequestBytes        int64                         `json:"max_request_bytes"`
	StatsdPort             int                           `json:"statsd_port"`
	MaxMemory              float64                       `json:"max_memory"`
	MaxCPU                 float64                       `json:"max_cpu"`
	AnalyzedSpansByService map[string]map[string]float64 `json:"analyzed_spans_by_service"`
	Obfuscation            ddInfoObfuscationConfig       `json:"obfuscation"`
}

type ddInfoObfuscationConfig struct {
	ElasticSearch        bool              `json:"elastic_search"`
	Mongo                bool              `json:"mongo"`
	SQLExecPlan          bool              `json:"sql_exec_plan"`
	SQLExecPlanNormalize bool              `json:"sql_exec_plan_normalize"`
	SQLObfuscationMode   string            `json:"sql_obfuscation_mode"`
	HTTP                 ddInfoHTTPConfig  `json:"http"`
	RemoveStackTraces    bool              `json:"remove_stack_traces"`
	Redis                ddInfoKVConfig    `json:"redis"`
	Valkey               ddInfoKVConfig    `json:"valkey"`
	Memcached            ddInfoCacheConfig `json:"memcached"`
}

type ddInfoHTTPConfig struct {
	RemoveQueryString bool `json:"remove_query_string"`
	RemovePathDigits  bool `json:"remove_path_digits"`
}

type ddInfoKVConfig struct {
	Enabled       bool `json:"enabled"`
	RemoveAllArgs bool `json:"remove_all_args"`
}

type ddInfoCacheConfig struct {
	Enabled     bool `json:"enabled"`
	KeepCommand bool `json:"keep_command"`
}

type ddInfoTags struct {
	Require []string `json:"require"`
	Reject  []string `json:"reject"`
}

func (ipt *Input) handleDDInfo(resp http.ResponseWriter, _ *http.Request) {
	clientStatsAutoReport := ipt.clientStatsAutoReport()
	version := ddInfoAgentVersion
	if clientStatsAutoReport {
		version = ddInfoClientStatsAgentVersion
	}
	payload := ddInfoPayload{
		Version:                version,
		GitCommit:              datakit.Commit,
		Endpoints:              ipt.ddInfoEndpoints(),
		FeatureFlags:           []string{},
		ClientDropP0s:          clientStatsAutoReport,
		SpanMetaStructs:        false,
		LongRunningSpans:       false,
		SpanEvents:             false,
		EvpProxyAllowedHeaders: []string{},
		Config: ddInfoConfig{
			MaxRequestBytes:        ipt.maxTraceBody,
			AnalyzedSpansByService: map[string]map[string]float64{},
			Obfuscation:            ddInfoObfuscationConfig{},
		},
		PeerTags:               []string{},
		SpanKindsStatsComputed: []string{},
		ObfuscationVersion:     0,
		FilterTags:             ddInfoTags{Require: []string{}, Reject: []string{}},
		FilterTagsRegex:        ddInfoTags{Require: []string{}, Reject: []string{}},
		IgnoreResources:        ipt.IgnoreResources,
	}

	body, err := jsonIterator.Marshal(payload)
	if err != nil {
		log.Errorf("marshal ddtrace info response failed: %s", err.Error())
		resp.WriteHeader(http.StatusInternalServerError)
		return
	}

	resp.Header().Set("Content-Type", "application/json")
	resp.Header().Set("Content-Length", strconv.Itoa(len(body)))
	resp.WriteHeader(http.StatusOK)
	if _, err := resp.Write(body); err != nil {
		log.Warnf("write ddtrace info response failed: %s", err.Error())
	}
}

// Client-side P0 dropping is only compatible when DataKit is configured to
// discard those traces and does not derive QPS from them before discarding.
func (ipt *Input) clientStatsAutoReport() bool {
	return ipt.ClientStatsEnable && len(ipt.SamplingPriorityDropExcludes) == 0 && !ipt.TracingMetricQPSEnable
}

func (ipt *Input) ddInfoEndpoints() []string {
	configured := ipt.Endpoints
	if len(configured) == 0 {
		configured = []string{v3, v4, v5}
	}

	endpoints := make([]string, 0, len(configured))
	for _, endpoint := range configured {
		switch endpoint {
		case v3, v4, v5:
			endpoints = append(endpoints, endpoint)
		}
	}

	if ipt.ClientStatsEnable {
		endpoints = append(endpoints, stats)
	}

	return endpoints
}

func (ipt *Input) handleDDProxy(resp http.ResponseWriter, req *http.Request) {
	if !ipt.ApmTelemetryRouteEnable {
		log.Warnf("apmtelemetryRouteEnable is disable, ignore and return 200 status")
		resp.WriteHeader(http.StatusOK)
		return
	}

	pbuf := bufpool.GetBuffer()
	defer bufpool.PutBuffer(pbuf)

	if _, err := io.Copy(pbuf, req.Body); err != nil {
		log.Warnf("read body err=%v", err)
		resp.WriteHeader(http.StatusBadRequest)
		return
	}

	if ipt.om != nil {
		ipt.om.parseTelemetryRequest(req.Header, pbuf.Bytes())
	}

	resp.WriteHeader(http.StatusOK)
}

func (ipt *Input) parseDDTraces(param *itrace.TraceParameters) error {
	dktraces, err := ipt.decodeDDTraces(param)
	if err != nil {
		return err
	}

	if len(dktraces) != 0 && afterGatherRun != nil {
		log.Debugf("feed %d traces", len(dktraces))
		afterGatherRun.Run(inputName, dktraces)
	}

	return nil
}

func (ipt *Input) decodeDDTraces(param *itrace.TraceParameters) (itrace.DatakitTraces, error) {
	var (
		err      error
		dktraces itrace.DatakitTraces
		traces   DDTraces
		pooled   DDTraces
	)

	switch param.URLPath {
	case v1:
		var spans DDTrace
		if err := jsonIterator.Unmarshal(param.Body.Bytes(), &spans); err != nil {
			return nil, err
		}
		traces = mergeSpans(spans)
	case v5:
		pooled = ddtracePool.Get().(DDTraces)
		defer recycleDDTracesFunc(pooled)

		if err = pooled.UnmarshalMsgDictionary(param.Body.Bytes()); err == nil {
			traces = mergeTraces(pooled)
		}
	default:
		pooled = ddtracePool.Get().(DDTraces)
		defer recycleDDTracesFunc(pooled)

		if err = decodeRequest(param, &pooled); err != nil {
			// traces = mergeTraces(traces)
			return nil, err
		}
		traces = pooled
	}

	curSpans := 0
	maxBatch := 100

	log.Debugf("transform ddtrace to dkspan, noStreaming=%v", ipt.NoStreaming)
	values := make([]string, 0, len(labels))
	if len(traces) != 0 {
		for _, trace := range traces {
			if len(trace) == 0 {
				log.Debug("### empty trace in traces")
				continue
			}

			// decode single ddtrace into dktrace
			dktrace := ipt.ddtraceToDkTrace(trace, values, param.RemoteIP, param.ObservedAt)
			if nspan := len(dktrace); nspan > 0 {
				if nspan > maxBatch && !ipt.NoStreaming { // flush large trace ASAP.
					log.Debugf("streaming feed %d spans", nspan)
					afterGatherRun.Run(inputName, itrace.DatakitTraces{dktrace})
				} else {
					dktraces = append(dktraces, dktrace)
					curSpans += nspan

					if curSpans > maxBatch && !ipt.NoStreaming { // multiple traces got too many spans, flush ASAP.
						log.Debugf("streaming feed %d spans within %d traces", curSpans, len(dktraces))
						afterGatherRun.Run(inputName, dktraces)

						// clear and reset
						dktraces = dktraces[:0]
						curSpans = 0
					}
				}
			}
		}
	}

	log.Debugf("curSpans: %d", curSpans)
	return dktraces, err
}

var recycleDDTracesFunc = recycleDDTraces

func recycleDDTraces(traces DDTraces) {
	keepInPool := traces.shouldKeepInPool()
	traces.reset(keepInPool)
	if keepInPool {
		ddtracePool.Put(traces) //nolint
	}
}

func decodeRequest(param *itrace.TraceParameters, out *DDTraces) error {
	mediaType, _, err := mime.ParseMediaType(param.Media)
	if err != nil {
		log.Debug(err.Error())
	}
	switch mediaType {
	case "application/msgpack":
		err = unmarshalMsgV04(param.Body.Bytes(), out)
	case "application/json", "text/json", "":
		return jsonIterator.Unmarshal(param.Body.Bytes(), out)
	default:
		// do our best
		if err1 := jsonIterator.Unmarshal(param.Body.Bytes(), out); err1 != nil {
			if err2 := unmarshalMsgV04(param.Body.Bytes(), out); err2 != nil {
				err = fmt.Errorf("### could not decode JSON (err:%s), nor Msgpack (err:%s)", err1.Error(), err2.Error()) // nolint:errorlint
			}
		}
	}

	return err
}

func unmarshalMsgV04(bts []byte, out *DDTraces) error {
	if err := validateMsgpackStructure(bts); err != nil {
		return err
	}
	_, err := out.UnmarshalMsg(bts)
	return err
}

func mergeSpans(trace DDTrace) DDTraces {
	var (
		traces = DDTraces{}
		byID   = make(map[uint64]DDTrace)
	)
	for _, span := range trace {
		byID[span.TraceID] = append(byID[span.TraceID], span)
	}
	for _, trace := range byID {
		traces = append(traces, trace)
	}

	return traces
}

func mergeTraces(traces DDTraces) DDTraces {
	var (
		merged DDTraces
		byID   = make(map[uint64]DDTrace)
	)
	for i := range traces {
		if len(traces[i]) != 0 {
			byID[traces[i][0].TraceID] = append(byID[traces[i][0].TraceID], traces[i]...)
		}
	}
	for _, trace := range byID {
		merged = append(merged, trace)
	}

	return merged
}

var (
	ignoreTraceIDFromTag = false
	traceOpts            = []point.Option{}
)

const (
	samplingPriorityActionDrop   = "drop"
	samplingPriorityActionBypass = "bypass"
)

func isRejectedSamplingPriority(priority int) bool {
	switch priority {
	case itrace.PriorityRuleSamplerReject, itrace.PriorityUserReject, itrace.PriorityAutoReject:
		return true
	default:
		return false
	}
}

func rejectedSamplingPriority(priority float64) (int, bool) {
	value := int(priority)
	return value, float64(value) == priority && isRejectedSamplingPriority(value)
}

func (ipt *Input) samplingPriorityDropExcluded(priority int) bool {
	for _, excluded := range ipt.SamplingPriorityDropExcludes {
		if excluded == priority {
			return true
		}
	}

	return false
}

func (ipt *Input) samplingPriorityDecision(trace DDTrace) (int, string, string, bool) {
	var (
		bypassPriority int
		bypassService  string
		bypassFound    bool
	)

	for _, span := range trace {
		if span == nil {
			continue
		}

		value, ok := span.Metrics[keyPriority]
		if !ok {
			continue
		}
		priority, rejected := rejectedSamplingPriority(value)
		if !rejected {
			continue
		}
		if !ipt.samplingPriorityDropExcluded(priority) {
			return priority, span.Service, samplingPriorityActionDrop, true
		}
		if !bypassFound {
			bypassPriority = priority
			bypassService = span.Service
			bypassFound = true
		}
	}

	if bypassFound {
		return bypassPriority, bypassService, samplingPriorityActionBypass, true
	}

	return 0, "", "", false
}

func (ipt *Input) ddtraceToDkTrace(trace DDTrace, values []string, remoteIP string, observedAt time.Time) itrace.DatakitTrace {
	var (
		parentIDs, spanIDs = gatherSpansInfo(trace) // NOTE: we should gather before truncate
		dktrace            = make(itrace.DatakitTrace, 0, len(trace))
		strTraceID         = ""
	)

	trace = rewriteLambdaServerlessPlaceholder(trace)
	trace = ipt.dedupLambdaTraceSpans(trace)
	if ipt.qpsAggregator != nil {
		ipt.qpsAggregator.ObserveTrace(trace, observedAt, remoteIP)
	}

	traceSpans.WithLabelValues(inputName).Observe(float64(len(trace)))

	// truncate too large spans
	if ipt.traceMaxSpans > 0 && len(trace) > ipt.traceMaxSpans {
		// append info to last span's meta
		lastSpan := trace[ipt.traceMaxSpans-1]
		if lastSpan.Meta == nil {
			lastSpan.Meta = map[string]string{}
		}

		lastSpan.Meta["__datakit_span_truncated"] = fmt.Sprintf("large trace that got spans %d, max span limit is %d(%d spans truncated)",
			len(trace), ipt.traceMaxSpans, len(trace)-ipt.traceMaxSpans)

		log.Warnf("truncate %d spans from service %q", len(trace)-ipt.traceMaxSpans, trace[0].Service)
		truncatedTraceSpans.WithLabelValues(inputName).Add(float64(len(trace) - ipt.traceMaxSpans))
		trace = trace[:ipt.traceMaxSpans] // truncated too large spans
	}
	if ipt.TracingMetricEnable {
		// 统计指标。
		ipt.traceMetricWithRules(trace, labels, values)
	}
	if priority, service, action, ok := ipt.samplingPriorityDecision(trace); ok {
		spanCount := len(trace)
		if action == samplingPriorityActionDrop && ipt.ClientStatsEnable {
			// Java can send individually sampled spans from an otherwise rejected
			// trace after /info enables client-side P0 dropping.
			var selected DDTrace
			for _, span := range trace {
				if span != nil && span.Metrics[keySpanSamplingMechanism] == spanSamplingRuleMechanism {
					selected = append(selected, span)
				}
			}
			trace = selected
			spanCount -= len(selected)
		}
		priorityLabel := strconv.Itoa(priority)
		if spanCount > 0 {
			samplingPriorityTraceDecision.WithLabelValues(priorityLabel, action, service).Inc()
			samplingPrioritySpanDecision.WithLabelValues(priorityLabel, action, service).Add(float64(spanCount))
		}
		if action == samplingPriorityActionDrop && (!ipt.ClientStatsEnable || len(trace) == 0) {
			log.Debugf("drop trace due to sampling priority=%d service=%s", priority, service)
			return []*itrace.DkSpan{}
		}
	}
	for _, span := range trace {
		values = values[:0]
		if span == nil {
			continue
		}
		if log.Level() == zapcore.DebugLevel {
			// 排查问题专用，打印前后信息。
			log.Debugf("span:  trace_id: %d,span_id=%d parent_id=%d service=%s meta:%+v metrics=%+v",
				span.TraceID, span.SpanID, span.ParentID, span.Service, span.Meta, span.Metrics)
		}
		if strTraceID == "" {
			strTraceID = strconv.FormatUint(span.TraceID, ipt.traceBase)
			if v, ok := span.Meta[TraceIDUpper]; ipt.Trace128BitID && ok {
				strTraceID = v + Int64ToPaddedString(span.TraceID)
			}

			if ignoreTraceIDFromTag {
				strTraceID = Int64ToPaddedString(span.TraceID)
			}
		}

		var spanKV point.KVs
		spanKV = spanKV.AddTag(itrace.TagCollectorSourceIP, remoteIP)
		priority, ok := span.Metrics[keyPriority]
		if ipt.ClientStatsEnable && span.Metrics[keySpanSamplingMechanism] == spanSamplingRuleMechanism {
			// Preserve the explicit single-span decision through DataKit's sampler.
			spanKV = spanKV.SetTag(itrace.SampleRateKey, itrace.UserKeep)
		} else if ok {
			value, rejected := rejectedSamplingPriority(priority)
			if !rejected || !ipt.samplingPriorityDropExcluded(value) {
				if p, ok := itrace.DDPriorityMap[int(priority)]; ok {
					// 在采样的结果放到行协议中，如果 DK 有配置采样，则需要该值进行过滤。
					spanKV = spanKV.SetTag(itrace.SampleRateKey, p)
				}
			}
		}

		resource := span.Resource
		if strings.Contains(span.Resource, "\n") {
			resource = strings.ReplaceAll(span.Resource, "\n", " ")
		}

		spanKV = spanKV.Add(itrace.FieldTraceID, strTraceID).
			Add(itrace.FieldParentID, itrace.FormatSpanIDByBase(span.ParentID, ipt.spanBase)).
			Add(itrace.FieldSpanid, itrace.FormatSpanIDByBase(span.SpanID, ipt.spanBase)).
			AddTag(itrace.TagService, span.Service).
			Add(itrace.FieldResource, resource).
			AddTag(itrace.TagOperation, span.Name).
			AddTag(itrace.TagSource, inputName).
			AddTag(itrace.TagSpanType,
				itrace.FindSpanTypeInMultiServersIntSpanID(span.SpanID,
					span.ParentID,
					span.Service,
					spanIDs,
					parentIDs)).
			AddTag(itrace.TagSourceType, itrace.GetSpanSourceType(span.Type)).
			Add(itrace.FieldStart, span.Start/int64(time.Microsecond)).
			Add(itrace.FieldDuration, span.Duration/int64(time.Microsecond))

		for k, v := range ipt.Tags {
			spanKV = spanKV.AddTag(k, v)
		}

		meta, kvs := ipt.customTagsX.DDTraceRegexKey(span.Meta)
		span.Meta = meta
		spanKV = append(spanKV, kvs...)
		// Fields and tags already written above are protected by kvs.Has. Protect
		// the built-in keys written below as well, so selected metrics cannot
		// prevent the canonical status and message values from being added.
		span.Metrics, spanKV = ipt.customTagsX.DDTraceMetricFields(span.Metrics, spanKV,
			itrace.TagHttpStatusClass, itrace.TagSpanStatus, itrace.FieldMessage)

		if code := spanKV.GetTag(itrace.TagHttpStatusCode); code != "" {
			spanKV = spanKV.AddTag(itrace.TagHttpStatusClass, itrace.GetClass(code))
		}

		if span.Error != 0 {
			spanKV = spanKV.AddTag(itrace.TagSpanStatus, itrace.StatusErr)
		} else {
			spanKV = spanKV.AddTag(itrace.TagSpanStatus, itrace.StatusOk)
		}

		if !ipt.DelMessage {
			if buf, err := jsonIterator.Marshal(&wrapMessage{Meta: span.Meta, Metrics: span.Metrics}); err != nil {
				log.Warn(err.Error())
			} else {
				spanKV = spanKV.Add(itrace.FieldMessage, string(buf))
			}
		}

		t := time.Unix(0, span.Start)
		pt := point.NewPoint(inputName, spanKV, append(traceOpts, point.WithTime(t))...)
		if log.Level() == zapcore.DebugLevel {
			log.Debugf("point: %s", pt.LineProto())
		}
		dktrace = append(dktrace, &itrace.DkSpan{Point: pt})
	}

	log.Debugf("build %d trace point from %d trace spans",
		len(dktrace), cap(dktrace)) // cap(dktrace) is the origin trace span count

	return dktrace
}

const lambdaServerlessPlaceholderResource = "dd-tracer-serverless-span"

func rewriteLambdaServerlessPlaceholder(trace DDTrace) DDTrace {
	if !awslambda.IsLambdaEnvironment() {
		return trace
	}

	if len(trace) == 0 {
		return trace
	}

	placeholderParents := make(map[uint64]uint64)
	rewritten := make(DDTrace, 0, len(trace))

	for _, span := range trace {
		if span == nil {
			continue
		}
		if span.Resource == lambdaServerlessPlaceholderResource {
			lambdatrace.CaptureTracerPlaceholder(span.TraceID, span.ParentID, span.Meta, span.Metrics)
			placeholderParents[span.SpanID] = span.ParentID
			continue
		}
		rewritten = append(rewritten, span)
	}

	if len(placeholderParents) == 0 {
		return trace
	}

	for _, span := range rewritten {
		if span == nil {
			continue
		}
		if parentID, ok := placeholderParents[span.ParentID]; ok {
			span.ParentID = parentID
		}
	}

	return rewritten
}

func (ipt *Input) dedupLambdaTraceSpans(trace DDTrace) DDTrace {
	if !awslambda.IsLambdaEnvironment() || ipt.lambdaDeduper == nil || len(trace) == 0 {
		return trace
	}

	rewritten := make(DDTrace, 0, len(trace))
	for _, span := range trace {
		if span == nil {
			continue
		}
		if !ipt.lambdaDeduper.ShouldKeep(span.TraceID, span.SpanID) {
			log.Debugf("drop duplicated lambda ddtrace span: trace_id=%d span_id=%d", span.TraceID, span.SpanID)
			continue
		}
		rewritten = append(rewritten, span)
	}

	return rewritten
}

func gatherSpansInfo(trace DDTrace) (parentIDs map[uint64]bool, spanIDs map[uint64]string) {
	parentIDs = make(map[uint64]bool)
	spanIDs = make(map[uint64]string)
	for _, span := range trace {
		if span == nil {
			continue
		}
		spanIDs[span.SpanID] = span.Service
		parentIDs[span.ParentID] = true
	}

	return
}

func Int64ToPaddedString(num uint64) string {
	str := strconv.FormatUint(num, 16)
	if len(str) < 16 {
		str = strings.Repeat("0", 16-len(str)) + str
	}

	return str
}
