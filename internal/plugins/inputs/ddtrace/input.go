// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

// Package ddtrace handle DDTrace APM traces.
package ddtrace

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/GuanceCloud/cliutils"
	"github.com/GuanceCloud/cliutils/logger"
	"github.com/GuanceCloud/cliutils/point"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/httpapi"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/storage"
	itrace "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/trace"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/workerpool"
	"google.golang.org/protobuf/proto"
)

var (
	_ inputs.InputV2   = &Input{}
	_ inputs.HTTPInput = &Input{}

	customObjectFeedName = dkio.FeedSource(inputName, "CO")
)

const (
	inputName = "ddtrace"

	defaultTracingMetricInterval = time.Minute
	minTracingMetricInterval     = time.Second
	minTracingMetricReportTime   = 10 * time.Second

	// TraceIDUpper Tag used to propagate the higher-order 64 bits of a 128-bit trace id encoded as a
	// lower-case hexadecimal string with no zero-padding or `0x` prefix.
	TraceIDUpper = "_dd.p.tid"

	sampleConfig = `
[[inputs.ddtrace]]
  ## DDTrace Agent endpoints register by version respectively.
  ## Endpoints can be skipped listen by remove them from the list.
  ## NOTE: DO NOT EDIT.
  endpoints = ["/v0.3/traces", "/v0.4/traces", "/v0.5/traces"]

  ## OpenLineage is available at POST /openlineage/api/v1/lineage whenever this input is enabled.
  ## Maximum received OpenLineage body size in MiB, before decompression. Default: 64.
  # max_lineage_body_mb = 64

  ## customer_tags selects span meta and metrics keys to promote.
  ## String meta values are added as tags, while numeric metrics values are added as fields.
  ## All . will replace to _ ,like this : "project.name" to send to center is "project_name"
  # customer_tags = ["sink_project", "custom_dd_tag", "reg:key_*"]

  ## Keep rare tracing resources list switch.
  ## If some resources are rare enough(not presend in 1 hour), those resource will always send
  ## to data center and do not consider samplers and filters.
  # keep_rare_resource = false

  ## By default every error presents in span will be send to data center and omit any filters or
  ## sampler. If you want to get rid of some error status, you can set the error status list here.
  # omit_err_status = ["404"]

  ## compatible otel: It is possible to compatible OTEL Trace with DDTrace trace.
  ## make span_id and parent_id to hex encoding.
  # compatible_otel=true

  ## Output 64-bit B3/B3Multi Trace IDs as 16 hexadecimal characters.
  ## Also output span and parent IDs as hexadecimal; ignore _dd.p.tid.
  # trace_id_64_bit_hex=true

  ## api:/telemetry/proxy/api/v2/apmtelemetry is collect jvm metadata.
  ## data is: app-dependencies-loaded,app-client-configuration-change,app-integrations-change ...
  ## default is true.
  # apmtelemetry_route_enable = true

  ## Reconstruct 128-bit Trace IDs from _dd.p.tid and the lower 64 bits.
  ## Output 32 lowercase hexadecimal characters when _dd.p.tid is present.
  ## This receiver setting does not enable Trace ID generation in the SDK.
  ## default is true.
  # trace_128_bit_id = true

  ## delete trace message
  # del_message = true

  ## max spans limit on each trace. default 100000 or set to -1 to remove this limit.
  # trace_max_spans = 100000

  ## max trace body(Content-Length) limit. default 32MiB or set to -1 to remove this limit.
  # max_trace_body_mb = 32

  ## Rejected sampling priorities that bypass DDTrace's early drop decision.
  ## Supported values are -3, -1, and 0. Empty by default to preserve the current behavior.
  ## Set it to [0] to bypass the early drop for priority 0. A bypassed trace still goes
  ## through subsequent DataKit filters and samplers.
  # sampling_priority_drop_excludes = []

  ## tracing_metric_enable: trace_hits trace_hits_by_http_status trace_latency trace_errors trace_errors_by_http_status trace_apdex.
  ## Extract the above metrics from the collection traces.
  # tracing_metric_enable = true

  ## Receive client stats at POST /v0.6/stats. Disabled by default.
  ## When enabled without priority-drop exclusions or tracing_metric_qps_enable,
  ## /info advertises Agent 7.65.0 and client_drop_p0s=true so Java computes stats.
  ## Java may drop P0 traces client-side; error traces can still be sent.
  # client_stats_enable = false

  ## Optional PeerTags and AdditionalMetricTags copied to client stats metrics.
  # client_stats_tag_whitelist = []

  ## Metric aggregation window, from 1s to 60s. Default is 60s.
  ## Metrics are reported every max(10s, tracing_metric_interval).
  # tracing_metric_interval = "60s"

  ## Blacklist of metric tags: There are many labels in the metric: "tracing_metrics".
  ## If you want to remove certain tag, you can use the blacklist to remove them.
  ## By default, it includes: source,span_name,env,service,status,version,resource,http_status_code,http_status_class
  ## and "customer_tags", k8s related tags, and others service.
  # tracing_metric_tag_blacklist = ["resource","operation","tag_x"]

  ## Whitelist of metric tags: There are many labels in the metric: "tracing_metrics".
  # tracing_metric_tag_whitelist = []

  ## Latency bucket upper bounds are cumulative and measured in microseconds.
  ## Span kind filtering applies only to matched interface rules.
  # tracing_metric_latency_buckets = [100000, 500000, 1000000, 1200000, 1800000, 3000000, 5000000]
  # tracing_metric_latency_span_kinds = ["server"]

  ## Collect the QPS of spans that contain http.method or http.status_code.
  ## The points use one-second buckets and follow the metric reporting interval.
  # tracing_metric_qps_enable = false

  ## Tags used to group QPS. Avoid high-cardinality tags such as http_url and user ID.
  # tracing_metric_qps_tags = ["service", "env", "version", "span_kind", "http_method", "http_status_code"]

  ## Maximum distinct QPS tag combinations kept in one reporting window.
  ## Additional combinations are aggregated into qps_overflow=true.
  ## If metric output remains blocked, each shard retains at most 120 second buckets.
  ## Older data is counted by datakit_input_ddtrace_qps_dropped_spans_total.
  # tracing_metric_qps_max_series = 1000

  ## Ignore tracing resources map like service:[resources...].
  ## The service name is the full service name in current application.
  ## The resource list is regular expressions uses to block resource names.
  ## If you want to block some resources universally under all services, you can set the
  ## service name as "*". Note: double quotes "" cannot be omitted.
  # [inputs.ddtrace.close_resource]
  #   service1 = ["resource1", "resource2", ...]
  #   service2 = ["resource1", "resource2", ...]
  #   "*" = ["close_resource_under_all_services"]
  #   ...

  ## Sampler config uses to set global sampling strategy.
  ## sampling_rate used to set global sampling rate.
  # [inputs.ddtrace.sampler]
  #   sampling_rate = 1.0

  # [inputs.ddtrace.tags]
  #   key1 = "value1"
  #   key2 = "value2"
  #   ...

  ## Threads config controls how many goroutines an agent cloud start to handle HTTP request.
  ## buffer is the size of jobs' buffering of worker channel.
  ## threads is the total number fo goroutines at running time.
  # [inputs.ddtrace.threads]
  #   buffer = 100
  #   threads = 8

  ## Storage config a local storage space in hard dirver to cache trace data.
  ## path is the local file path used to cache data.
  ## capacity is total space size(MB) used to store data.
  # [inputs.ddtrace.storage]
  #   path = "./ddtrace_storage"
  #   capacity = 5120

  ## Interface rules match exact service/resource pairs and may override the default buckets.
  ## Put rule tables last: TOML assigns subsequent keys to the most recent table.
  # [[inputs.ddtrace.tracing_metric_latency_bucket_rules]]
  #   service = "checkout"
  #   resource = "GET /pay"
  #   buckets = [100000, 1200000, 1800000, 3000000, 5000000]
`
)

var (
	log                = logger.DefaultSLogger(inputName)
	v1, v2, v3, v4, v5 = "/v0.1/spans", "/v0.2/traces", "/v0.3/traces", "/v0.4/traces", "/v0.5/traces"
	stats              = "/v0.6/stats"
	apmTelemetry       = "/telemetry/proxy/api/v2/apmtelemetry"
	info               = "/info"
	afterGatherRun     itrace.AfterGatherHandler
	wkpool             *workerpool.WorkerPool
	localCache         *storage.Storage
)

type Input struct {
	Path                            string                           `toml:"path,omitempty"`           // deprecated
	TraceSampleConfs                interface{}                      `toml:"sample_configs,omitempty"` // deprecated []*itrace.TraceSampleConfig
	TraceSampleConf                 interface{}                      `toml:"sample_config"`            // deprecated *itrace.TraceSampleConfig
	IgnoreResources                 []string                         `toml:"ignore_resources"`         // deprecated []string
	Pipelines                       map[string]string                `toml:"pipelines"`                // deprecated
	CustomerTags                    []string                         `toml:"customer_tags"`
	Endpoints                       []string                         `toml:"endpoints"`
	CompatibleOTEL                  bool                             `toml:"compatible_otel"`
	TraceID64BitHex                 bool                             `toml:"trace_id_64_bit_hex"`
	Trace128BitID                   bool                             `toml:"trace_128_bit_id"`
	ClientStatsEnable               bool                             `toml:"client_stats_enable"`
	ClientStatsTagWhitelist         []string                         `toml:"client_stats_tag_whitelist"`
	TracingMetricEnable             bool                             `toml:"tracing_metric_enable"` // 开关，默认false。
	TracingMetricInterval           datakit.Duration                 `toml:"tracing_metric_interval"`
	ApmTelemetryRouteEnable         bool                             `toml:"apmtelemetry_route_enable"`    // 是否接收 api/apmtelemetry 的JVM 数据。
	TracingMetricTagBlacklist       []string                         `toml:"tracing_metric_tag_blacklist"` // 指标黑名单。
	TracingMetricTagWhitelist       []string                         `toml:"tracing_metric_tag_whitelist"` // 指标白名单。
	TracingMetricLatencyBuckets     []float64                        `toml:"tracing_metric_latency_buckets"`
	TracingMetricLatencyBucketRules []TracingMetricLatencyBucketRule `toml:"tracing_metric_latency_bucket_rules"`
	TracingMetricLatencySpanKinds   []string                         `toml:"tracing_metric_latency_span_kinds"`
	TracingMetricQPSEnable          bool                             `toml:"tracing_metric_qps_enable"`
	TracingMetricQPSTags            []string                         `toml:"tracing_metric_qps_tags"`
	TracingMetricQPSMaxSeries       int                              `toml:"tracing_metric_qps_max_series"`
	DelMessage                      bool                             `toml:"del_message"`
	KeepRareResource                bool                             `toml:"keep_rare_resource"`
	OmitErrStatus                   []string                         `toml:"omit_err_status"`
	CloseResource                   map[string][]string              `toml:"close_resource"`
	Sampler                         *itrace.Sampler                  `toml:"sampler"`
	Tags                            map[string]string                `toml:"tags"`
	WPConfig                        *workerpool.WorkerPoolConfig     `toml:"threads"`
	LocalCacheConfig                *storage.StorageConfig           `toml:"storage"`
	TraceMaxSpans                   int                              `toml:"trace_max_spans"`
	MaxTraceBodyMB                  int64                            `toml:"max_trace_body_mb"`
	MaxLineageBodyMB                int64                            `toml:"max_lineage_body_mb"`
	SamplingPriorityDropExcludes    []int                            `toml:"sampling_priority_drop_excludes"`
	NoStreaming                     bool                             `toml:"no_streaming,omitempty"`

	feeder              dkio.Feeder
	semStop             *cliutils.Sem // start stop signal
	Tagger              datakit.GlobalTagger
	om                  *Manager
	traceBase, spanBase int
	traceMaxSpans       int
	maxTraceBody        int64
	customTagsX         *itrace.CustomTags
	lambdaDeduper       *lambdaSpanDeduper
	qpsAggregator       *qpsAggregator
	metricMu            sync.RWMutex
	metricRules         map[metricRuleKey]*ruleMetrics
	metricKinds         map[string]struct{}
	clientStatsDeduper  *statsDeduper
	clientStatsSlots    chan struct{}
	clientStatsOnce     sync.Once
}

func (*Input) Catalog() string { return inputName }

func (*Input) AvailableArchs() []string { return datakit.AllOS }

func (*Input) SampleConfig() string { return sampleConfig }

func (*Input) SampleMeasurement() []inputs.Measurement {
	return []inputs.Measurement{
		&itrace.TraceMeasurement{Name: inputName},
		&jvmTelemetry{},
		&itrace.TracingMetricMeasurement{Source: "ddtrace", Name: "DDTrace", EnableQPS: true},
		clientStatsMeasurement{},
		clientStatsMeasurement{latency: true},
	}
}

func (ipt *Input) RegHTTPHandler() {
	log = logger.SLogger(inputName)
	ipt.normalizeSamplingPriorityDropExcludes()
	if ipt.ClientStatsEnable && !ipt.clientStatsAutoReport() {
		log.Warnf("ddtrace client stats receiver enabled without automatic Java reporting: sampling_priority_drop_excludes and tracing_metric_qps_enable must both be disabled")
	}
	log.Infof("DdTrace start init and register HTTP. Input=%s", ipt.string())
	if ipt.CompatibleOTEL {
		ipt.spanBase = 16
	}
	if ipt.TraceID64BitHex {
		ignoreTraceIDFromTag = true
		ipt.traceBase = 16
		ipt.spanBase = 16
	}

	if ipt.MaxTraceBodyMB != 0 {
		ipt.maxTraceBody = ipt.MaxTraceBodyMB * (1 << 20)
	}
	if ipt.TracingMetricEnable {
		// 默认的标签 + custom tags
		labels = itrace.AddLabels(itrace.DefaultLabelNames, ipt.TracingMetricTagWhitelist)
		labels = itrace.DelLabels(labels, ipt.TracingMetricTagBlacklist)
		ipt.configureTracingMetrics()
	}
	if ipt.TracingMetricQPSEnable {
		ipt.qpsAggregator = newQPSAggregator(ipt.TracingMetricQPSTags, ipt.Tags, ipt.TracingMetricQPSMaxSeries)
	}
	ipt.customTagsX = itrace.NewCustomTags(ipt.CustomerTags, ddTags)
	traceOpts = append(point.CommonLoggingOptions(), point.WithExtraTags(ipt.Tagger.HostTags()))

	var err error
	if ipt.WPConfig != nil {
		if wkpool, err = workerpool.NewWorkerPool(ipt.WPConfig, log); err != nil {
			log.Errorf("### new worker-pool failed: %s", err.Error())
		} else if err = wkpool.Start(); err != nil {
			log.Errorf("### start worker-pool failed: %s", err.Error())
		}
	}
	if ipt.LocalCacheConfig != nil {
		if localCache, err = storage.NewStorage(ipt.LocalCacheConfig, log); err != nil {
			log.Errorf("### new local-cache failed: %s", err.Error())
		} else {
			localCache.RegisterConsumer(storage.HTTP_KEY, func(buf []byte) error {
				start := time.Now()
				reqpb := &storage.Request{}
				if err := proto.Unmarshal(buf, reqpb); err != nil {
					return err
				} else {
					req := &http.Request{
						Method:           reqpb.Method,
						Proto:            reqpb.Proto,
						ProtoMajor:       int(reqpb.ProtoMajor),
						ProtoMinor:       int(reqpb.ProtoMinor),
						Header:           storage.ConvertMapEntriesToMap(reqpb.Header),
						Body:             io.NopCloser(bytes.NewBuffer(reqpb.Body)),
						ContentLength:    reqpb.ContentLength,
						TransferEncoding: reqpb.TransferEncoding,
						Close:            reqpb.Close,
						Host:             reqpb.Host,
						Form:             storage.ConvertMapEntriesToMap(reqpb.Form),
						PostForm:         storage.ConvertMapEntriesToMap(reqpb.PostForm),
						RemoteAddr:       reqpb.RemoteAddr,
						RequestURI:       reqpb.RequestUri,
					}
					if req.URL, err = url.Parse(reqpb.Url); err != nil {
						log.Errorf("### parse raw URL: %s failed: %s", reqpb.Url, err.Error())
					}
					ipt.handleDDTraces(&httpapi.NopResponseWriter{}, req)

					log.Debugf("### process status: buffer-size: %dkb, cost: %dms, err: %v", len(reqpb.Body)>>10, time.Since(start)/time.Millisecond, err)

					return nil
				}
			})
			if err = localCache.RunConsumeWorker(); err != nil {
				log.Errorf("### run local-cache consumer failed: %s", err.Error())
			}
		}
	}

	var afterGather *itrace.AfterGather
	if localCache != nil && localCache.Enabled() {
		afterGather = itrace.NewAfterGather(
			itrace.WithLogger(log),
			itrace.WithRetry(100*time.Millisecond),
			itrace.WithPointOptions(point.WithExtraTags(ipt.Tagger.HostTags())),
			itrace.WithFeeder(ipt.feeder),
		)
	} else {
		afterGather = itrace.NewAfterGather(itrace.WithLogger(log),
			itrace.WithPointOptions(point.WithExtraTags(ipt.Tagger.HostTags())), itrace.WithFeeder(ipt.feeder))
	}
	afterGatherRun = afterGather

	// add filters: the order of appending filters into AfterGather is important!!!
	// the order of appending represents the order of that filter executes.
	// add close resource filter
	if len(ipt.CloseResource) != 0 {
		closeResource := &itrace.CloseResource{}
		closeResource.UpdateIgnResList(ipt.CloseResource)
		afterGather.AppendFilter(closeResource.Close)
	}

	// add error status penetration
	afterGather.AppendFilter(itrace.PenetrateErrorTracing)
	// add omit certain error status list
	if len(ipt.OmitErrStatus) != 0 {
		afterGather.AppendFilter(itrace.OmitHTTPStatusCodeFilterWrapper(ipt.OmitErrStatus))
	}
	// add rare resource keeper
	if ipt.KeepRareResource && ipt.Sampler != nil && ipt.Sampler.SamplingRateGlobal < 1 {
		keepRareResource := &itrace.KeepRareResource{}
		keepRareResource.UpdateStatus(ipt.KeepRareResource, time.Hour)
		afterGather.AppendFilter(keepRareResource.Keep)
	}
	// add penetration filter for rum
	afterGather.AppendFilter(func(log *logger.Logger, dktrace itrace.DatakitTrace) (itrace.DatakitTrace, bool) {
		for i := range dktrace {
			if dktrace[i].GetTag("_dd.origin") == "rum" {
				log.Debugf("penetrate rum trace, tid: %s service: %s resource: %s.",
					dktrace[i].Get(itrace.FieldTraceID), dktrace[i].GetTag(itrace.TagService), dktrace[i].GetTag(itrace.FieldResource))

				return dktrace, true
			}
		}

		return dktrace, false
	})

	if ipt.Sampler != nil && (ipt.Sampler.SamplingRateGlobal >= 0 && ipt.Sampler.SamplingRateGlobal <= 1) {
		sampler := ipt.Sampler.Init()
		afterGather.AppendFilter(sampler.Sample)
	}

	log.Debugf("### register handlers %v for %s agent", ipt.Endpoints, inputName)
	var isReg bool
	for _, endpoint := range ipt.Endpoints {
		switch endpoint {
		case v1, v2, v3, v4, v5:
			httpapi.RegHTTPHandler(http.MethodPost, endpoint, markTraceReceivedAt(
				workerpool.HTTPWrapper(httpStatusRespFunc, wkpool,
					httpapi.HTTPStorageWrapper(storage.HTTP_KEY, httpStatusRespFunc, localCache, ipt.handleDDTraces))))
			httpapi.RegHTTPHandler(http.MethodPut, endpoint, markTraceReceivedAt(
				workerpool.HTTPWrapper(httpStatusRespFunc, wkpool,
					httpapi.HTTPStorageWrapper(storage.HTTP_KEY, httpStatusRespFunc, localCache, ipt.handleDDTraces))))
			isReg = true
			log.Debugf("### pattern %s registered for %s agent", endpoint, inputName)
		default:
			log.Debugf("### unrecognized pattern %s for %s agent", endpoint, inputName)
		}
	}
	httpapi.RegHTTPHandler(http.MethodPost, openLineageRoute, ipt.handleOpenLineage)
	if isReg {
		httpapi.RegHTTPHandler(http.MethodGet, info, ipt.handleDDInfo)
		httpapi.RegHTTPHandler(http.MethodGet, stats, handleDDStats)
		if ipt.ClientStatsEnable {
			httpapi.RegHTTPHandler(http.MethodPost, stats, ipt.handleDDStats)
		}
		ipt.OMInitAndRunning()
		httpapi.RegHTTPHandler(http.MethodPost, apmTelemetry, ipt.handleDDProxy)
	}
	log.Infof("### %s agent is running...", inputName)
}

func (ipt *Input) normalizeSamplingPriorityDropExcludes() {
	seen := make(map[int]struct{}, len(ipt.SamplingPriorityDropExcludes))
	values := make([]int, 0, len(ipt.SamplingPriorityDropExcludes))
	for _, priority := range ipt.SamplingPriorityDropExcludes {
		if !isRejectedSamplingPriority(priority) {
			log.Warnf("ignore unsupported sampling_priority_drop_excludes value %d; supported values are -3, -1, and 0", priority)
			continue
		}
		if _, ok := seen[priority]; ok {
			continue
		}

		seen[priority] = struct{}{}
		values = append(values, priority)
	}
	ipt.SamplingPriorityDropExcludes = values
}

func (ipt *Input) Run() {
	collectInterval, reportInterval := ipt.metricIntervals()
	collectTicker := time.NewTicker(collectInterval)
	defer collectTicker.Stop()
	var reportTicker *time.Ticker
	var reportC <-chan time.Time
	if reportInterval != collectInterval {
		reportTicker = time.NewTicker(reportInterval)
		reportC = reportTicker.C
		defer reportTicker.Stop()
	}

	var pending []*point.Point
	for {
		select {
		case <-datakit.Exit.Wait():
			ipt.exit()
			log.Info("ddtrace exit")

			return
		case <-ipt.semStop.Wait():
			ipt.exit()
			log.Info("ddtrace return")

			return
		case <-collectTicker.C:
			if ipt.TracingMetricEnable || ipt.TracingMetricQPSEnable {
				if reportC == nil {
					ipt.gatherMetrics()
				} else {
					pending = append(pending, ipt.collectMetricPoints(time.Now())...)
				}
			}
		case <-reportC:
			ipt.reportMetrics(pending, time.Now())
			pending = nil
		}
	}
}

func (ipt *Input) metricIntervals() (time.Duration, time.Duration) {
	collectInterval := ipt.TracingMetricInterval.Duration
	if collectInterval < minTracingMetricInterval || collectInterval > defaultTracingMetricInterval {
		log.Warnf("invalid tracing_metric_interval %s; using %s", collectInterval, defaultTracingMetricInterval)
		collectInterval = defaultTracingMetricInterval
	}

	reportInterval := collectInterval
	if reportInterval < minTracingMetricReportTime {
		reportInterval = minTracingMetricReportTime
	}
	return collectInterval, reportInterval
}

func (ipt *Input) exit() {
	traceOpts = []point.Option{}
	if wkpool != nil {
		wkpool.Shutdown()
		log.Debug("### workerpool closed")
	}
	if localCache != nil {
		if err := localCache.Close(); err != nil {
			log.Error(err.Error())
		}
		log.Debug("### local storage closed")
	}
}

func (ipt *Input) Terminate() {
	if ipt.semStop != nil {
		ipt.semStop.Close()
	}

	// remove route
	isReg := false
	for _, endpoint := range ipt.Endpoints {
		switch endpoint {
		case v1, v2, v3, v4, v5:
			httpapi.RemoveHTTPRoute(http.MethodPost, endpoint)
			httpapi.RemoveHTTPRoute(http.MethodPut, endpoint)
			isReg = true
			log.Debugf("### pattern %s removed for %s agent", endpoint, inputName)
		default:
			log.Debugf("### unrecognized pattern %s for %s agent", endpoint, inputName)
		}
	}
	httpapi.RemoveHTTPRoute(http.MethodPost, openLineageRoute)
	if isReg {
		httpapi.RemoveHTTPRoute(http.MethodGet, stats)
		if ipt.ClientStatsEnable {
			httpapi.RemoveHTTPRoute(http.MethodPost, stats)
		}
		httpapi.RemoveHTTPRoute(http.MethodGet, info)
		httpapi.RemoveHTTPRoute(http.MethodPost, apmTelemetry)
	}
}

func (ipt *Input) gatherMetrics() {
	startTime := time.Now()
	ipt.reportMetrics(ipt.collectMetricPoints(startTime), startTime)
}

func (ipt *Input) collectMetricPoints(at time.Time) []*point.Point {
	var pts []*point.Point
	if ipt.TracingMetricEnable {
		ipt.metricMu.Lock()
		pts = itrace.GatherPointsAt(reg, ipt.Tags, at)
		for _, rule := range ipt.metricRules {
			pts = append(pts, itrace.GatherPointsAt(rule.registry, ipt.Tags, at)...)
		}
		reset()
		for _, rule := range ipt.metricRules {
			rule.reset()
		}
		ipt.metricMu.Unlock()
	}
	return pts
}

func (ipt *Input) reportMetrics(pts []*point.Point, startTime time.Time) {
	if ipt.qpsAggregator != nil {
		pts = append(pts, ipt.qpsAggregator.Drain(startTime)...)
	}

	const maxMetricFeedBatch = 1000
	for len(pts) > 0 {
		batchSize := len(pts)
		if batchSize > maxMetricFeedBatch {
			batchSize = maxMetricFeedBatch
		}
		if err := ipt.feeder.Feed(point.Metric, pts[:batchSize],
			dkio.WithSource(dkio.FeedSource(inputName, itrace.TracingMetricName)),
			dkio.WithCollectCost(time.Since(startTime)),
			dkio.WithInput(inputName)); err != nil {
			log.Errorf("ddtrace send metrics points error: %v", err)
			break
		}
		pts = pts[batchSize:]
	}
}

func (ipt *Input) string() string {
	bts, err := json.Marshal(ipt)
	if err != nil {
		return ""
	} else {
		return string(bts)
	}
}

func defaultInput() *Input {
	return &Input{
		feeder:                    dkio.DefaultFeeder(),
		semStop:                   cliutils.NewSem(),
		Tagger:                    datakit.DefaultGlobalTagger(),
		TraceMaxSpans:             100000,
		Trace128BitID:             true,
		traceBase:                 10,
		spanBase:                  10,
		ApmTelemetryRouteEnable:   true,
		MaxLineageBodyMB:          64,
		TracingMetricTagBlacklist: []string{"resource", "operation"},
		TracingMetricInterval:     datakit.Duration{Duration: defaultTracingMetricInterval},
		TracingMetricQPSTags:      defaultQPSTagNames(),
		TracingMetricQPSMaxSeries: defaultQPSMaxSeries,
		lambdaDeduper:             newLambdaSpanDeduper(1024),
		clientStatsDeduper:        newStatsDeduper(),
		clientStatsSlots:          make(chan struct{}, maxStatsConcurrent),
	}
}

func init() { //nolint:gochecknoinits
	httpapi.RegInputHTTPRouteMatcher(func(method, path string) (string, bool) {
		switch path {
		case v1, v2, v3, v4, v5:
			if method == http.MethodPost || method == http.MethodPut {
				return inputName, true
			}
		case info:
			if method == http.MethodGet {
				return inputName, true
			}
		case stats:
			if method == http.MethodGet || method == http.MethodPost {
				return inputName, true
			}
		case apmTelemetry:
			if method == http.MethodPost {
				return inputName, true
			}
		case openLineageRoute:
			if method == http.MethodPost {
				return inputName, true
			}
		}

		return "", false
	})

	inputs.Add(inputName, func() inputs.Input {
		return defaultInput()
	})
}
