// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

// Package ddtrace handle DDTrace APM traces.
package ddtrace

import (
	"encoding/json"
	"strconv"

	"github.com/GuanceCloud/cliutils/logger"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/export/doc"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/storage"
	itrace "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/trace"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/workerpool"
)

var _ inputs.ReadEnv = &Input{}

func (ipt *Input) GetENVDoc() []*inputs.ENVInfo {
	// nolint:lll
	infos := []*inputs.ENVInfo{
		{FieldName: "Endpoints", Type: doc.JSON, Example: "`'[\"/v0.3/traces\", \"/v0.4/traces\", \"/v0.5/traces\"]'`", Desc: "Agent endpoints", DescZh: "代理端点"},
		{FieldName: "CustomerTags", Type: doc.JSON, Example: "`'[\"sink_project\", \"custom_dd_tag\"]'`", Desc: "Whitelist to tags", DescZh: "标签白名单"},
		{FieldName: "KeepRareResource", Type: doc.Boolean, Default: `false`, Desc: "Keep rare tracing resources list switch", DescZh: "保持稀有跟踪资源列表"},
		{FieldName: "CompatibleOTEL", ENVName: "COMPATIBLE_OTEL", Type: doc.Boolean, Default: `false`, Desc: "Compatible `OTEL Trace` with `DDTrace trace`", DescZh: "将 `otel Trace` 与 `DDTrace Trace` 兼容"},
		{FieldName: "TraceID64BitHex", ENVName: "TRACE_ID_64_BIT_HEX", Type: doc.Boolean, Default: `false`, Desc: "Compatible `B3/B3Multi TraceID` with `DDTrace`", DescZh: "将 `B3/B3Multi-TraceID` 与 `DDTrace` 兼容"},
		{FieldName: "Trace128BitID", ENVName: "TRACE_128_BIT_ID", Type: doc.Boolean, Default: `true`, Desc: "Trace IDs as 32 lowercase hexadecimal", DescZh: "将链路 ID 转成长度为 32 的 16 进制编码的字符串"},
		{FieldName: "DelMessage", Type: doc.Boolean, Default: `false`, Desc: "Delete trace message", DescZh: "删除 trace 消息"},
		{FieldName: "TracingMetricEnable", Type: doc.Boolean, Default: `false`, Desc: "These metrics capture request counts, error counts, and latency measures.", DescZh: "开启请求计数，错误计数和延迟指标的采集"},
		{FieldName: "ClientStatsEnable", Type: doc.Boolean, Default: `false`, Desc: "Accept POST /v0.6/stats and enable Java auto-reporting when compatible; Java drops P0 traces client-side.", DescZh: "接收 POST /v0.6/stats；兼容时让 Java 自动上报，Java 将在客户端丢弃 P0 Trace"},
		{FieldName: "ClientStatsTagWhitelist", Type: doc.JSON, Default: `[]`, Desc: "PeerTags and AdditionalMetricTags copied into client stats metrics.", DescZh: "允许写入客户端 Stats 指标的 PeerTags 和 AdditionalMetricTags"},
		{FieldName: "TracingMetricInterval", Type: doc.TimeDuration, Default: `60s`, Desc: "Metric aggregation window (1s to 60s); metrics are reported every max(10s, tracing_metric_interval).", DescZh: "指标统计窗口（1 到 60 秒）；上报间隔至少 10 秒"},
		{FieldName: "ApmtelemetryRouteEnable", Type: doc.Boolean, Default: `true`, Desc: "Enable route `/telemetry/proxy/api/v2/apmtelemetry` and collect JVM metadata.", DescZh: "开启路由 `/telemetry/proxy/api/v2/apmtelemetry` 并接收 JVM 数据"},
		{FieldName: "TracingMetricTagBlacklist", Type: doc.JSON, Example: "`'[\"tag_a\", \"tag_b\"]'`", Desc: "Blacklist of tags in the metric: \"tracing_metrics\"", DescZh: "指标集 tracing_metrics 中标签的黑名单"},
		{FieldName: "TracingMetricTagWhitelist", Type: doc.JSON, Example: "`'[\"tag_c\", \"tag_d\"]'`", Desc: "Whitelist of tags in the metric: \"tracing_metrics\"", DescZh: "指标集 tracing_metrics 中标签的白名单"},
		{FieldName: "TracingMetricLatencyBuckets", Type: doc.JSON, Example: "`'[100000, 1200000, 1800000, 3000000, 5000000]'`", Desc: "Default DDTrace latency bucket boundaries in microseconds (maximum 50)", DescZh: "DDTrace 默认延迟桶上界，单位微秒（最多 50 个）"},
		{FieldName: "TracingMetricLatencyBucketRules", Type: doc.JSON, Example: "`'[{\"service\":\"checkout\",\"resource\":\"GET /pay\",\"buckets\":[100000,1200000]}]'`", Desc: "Exact service and resource latency bucket rules (maximum 32)", DescZh: "按 service 和 resource 精确匹配的延迟桶规则（最多 32 条）"},
		{FieldName: "TracingMetricLatencySpanKinds", Type: doc.JSON, Example: "`'[\"server\"]'`", Desc: "Optional span.kind filter for matched interface rules", DescZh: "仅对命中接口规则的 Span 生效的 span.kind 过滤"},
		{FieldName: "TracingMetricQPSEnable", ENVName: "TRACING_METRIC_QPS_ENABLE", Type: doc.Boolean, Default: `false`, Desc: "Collect one-second QPS from spans containing http.method or http.status_code.", DescZh: "从包含 http.method 或 http.status_code 的 span 采集秒级 QPS"},
		{FieldName: "TracingMetricQPSTags", ENVName: "TRACING_METRIC_QPS_TAGS", Type: doc.JSON, Example: "`'[\"service\", \"env\", \"http_method\"]'`", Desc: "Tags used to group tracing QPS.", DescZh: "tracing QPS 的分组标签"},
		{FieldName: "TracingMetricQPSMaxSeries", ENVName: "TRACING_METRIC_QPS_MAX_SERIES", Type: doc.Int, Default: `1000`, Desc: "Maximum QPS tag combinations per reporting window.", DescZh: "每个上报窗口中 QPS 标签组合的最大数量"},
		{FieldName: "OmitErrStatus", Type: doc.JSON, Example: "`'[\"404\", \"403\", \"400\"]'`", Desc: "Whitelist to error status", DescZh: "错误状态白名单"},
		{FieldName: "CloseResource", Type: doc.JSON, Example: "`'{\"service1\":[\"resource1\",\"other\"],\"service2\":[\"resource2\",\"other\"]}'`", Desc: "Ignore tracing resources that service (regular)", DescZh: "忽略指定服务器的 tracing（正则匹配）"},
		{FieldName: "Sampler", Type: doc.Float, Example: `0.3`, Desc: "Global sampling rate", DescZh: "全局采样率"},
		{FieldName: "WPConfig", ENVName: "THREADS", Type: doc.JSON, Example: "`'{\"buffer\":1000, \"threads\":100}'`", Desc: "Total number of threads and buffer", DescZh: "线程和缓存的数量"},
		{FieldName: "LocalCacheConfig", ENVName: "STORAGE", Type: doc.JSON, Example: "`'{\"storage\":\"./ddtrace_storage\", \"capacity\": 5120}'`", Desc: "Local cache file path and size (MB) ", DescZh: "本地缓存路径和大小（MB）"},
		{FieldName: "Tags", Type: doc.JSON, Example: "`'{\"k1\":\"v1\", \"k2\":\"v2\", \"k3\":\"v3\"}'`"},
		{FieldName: "TraceMaxSpans", ENVName: "MAX_SPANS", Type: doc.Int, Example: `1000`, Default: "100000", Desc: "Max spans of single trace. Set to -1 to remove this limit", DescZh: "单个 trace 最大 span 个数，如果超过该限制，多余的 span 将截断，置为 -1 可关闭该限制"},
		{FieldName: "MaxTraceBodyMB", ENVName: "MAX_BODY_MB", Type: doc.Int, Example: `32`, Default: "10", Desc: "Max body(in MiB) of single trace POST. Set to -1 to remove this limit", DescZh: "单个 trace API 请求最大 body 字节数（单位 MiB），置为 -1 可关闭该限制"},
		{FieldName: "SamplingPriorityDropExcludes", Type: doc.JSON, Example: "`'[0]'`", Default: "[]", Desc: "Rejected sampling priorities that bypass the DDTrace early drop decision; supported values: -3, -1, 0", DescZh: "跳过 DDTrace 早期删除判断的采样优先级；支持 -3、-1、0"},
	}

	return doc.SetENVDoc("ENV_INPUT_DDTRACE_", infos)
}

// ReadEnv load config from environment values.
func (ipt *Input) ReadEnv(envs map[string]string) {
	log = logger.SLogger(inputName)

	for _, key := range []string{
		"ENV_INPUT_DDTRACE_ENDPOINTS",
		"ENV_INPUT_DDTRACE_COMPATIBLE_OTEL",
		"ENV_INPUT_DDTRACE_CUSTOMER_TAGS",
		"ENV_INPUT_DDTRACE_KEEP_RARE_RESOURCE",
		"ENV_INPUT_DDTRACE_OMIT_ERR_STATUS",
		"ENV_INPUT_DDTRACE_CLOSE_RESOURCE",
		"ENV_INPUT_DDTRACE_SAMPLER",
		"ENV_INPUT_DDTRACE_TAGS",
		"ENV_INPUT_DDTRACE_THREADS",
		"ENV_INPUT_DDTRACE_STORAGE",
		"ENV_INPUT_DDTRACE_DEL_MESSAGE",
		"ENV_INPUT_DDTRACE_TRACE_ID_64_BIT_HEX",
		"ENV_INPUT_DDTRACE_MAX_SPANS",
		"ENV_INPUT_DDTRACE_MAX_BODY_MB",
		"ENV_INPUT_DDTRACE_TRACE_128_BIT_ID",
		"ENV_INPUT_DDTRACE_TRACING_METRIC_ENABLE",
		"ENV_INPUT_DDTRACE_CLIENT_STATS_ENABLE",
		"ENV_INPUT_DDTRACE_CLIENT_STATS_TAG_WHITELIST",
		"ENV_INPUT_DDTRACE_TRACING_METRIC_INTERVAL",
		"ENV_INPUT_DDTRACE_TRACING_METRIC_TAG_BLACKLIST",
		"ENV_INPUT_DDTRACE_TRACING_METRIC_TAG_WHITELIST",
		"ENV_INPUT_DDTRACE_TRACING_METRIC_LATENCY_BUCKETS",
		"ENV_INPUT_DDTRACE_TRACING_METRIC_LATENCY_BUCKET_RULES",
		"ENV_INPUT_DDTRACE_TRACING_METRIC_LATENCY_SPAN_KINDS",
		"ENV_INPUT_DDTRACE_TRACING_METRIC_QPS_ENABLE",
		"ENV_INPUT_DDTRACE_TRACING_METRIC_QPS_TAGS",
		"ENV_INPUT_DDTRACE_TRACING_METRIC_QPS_MAX_SERIES",
		"ENV_INPUT_DDTRACE_APMTELEMETRY_ROUTE_ENABLE",
		"ENV_INPUT_DDTRACE_SAMPLING_PRIORITY_DROP_EXCLUDES",
	} {
		value, ok := envs[key]
		if !ok {
			continue
		}
		switch key {
		case "ENV_INPUT_DDTRACE_MAX_SPANS":
			if n, err := strconv.ParseInt(value, 10, 64); err != nil {
				log.Warnf("parse %s=%s failed: %s", key, value, err.Error())
			} else {
				ipt.TraceMaxSpans = int(n)
			}

		case "ENV_INPUT_DDTRACE_MAX_BODY_MB":
			if n, err := strconv.ParseInt(value, 10, 64); err != nil {
				log.Warnf("parse %s=%s failed: %s", key, value, err.Error())
			} else {
				ipt.MaxTraceBodyMB = n
			}
		case "ENV_INPUT_DDTRACE_TRACING_METRIC_QPS_MAX_SERIES":
			if n, err := strconv.ParseInt(value, 10, 64); err != nil {
				log.Warnf("parse %s=%s failed: %s", key, value, err.Error())
			} else {
				ipt.TracingMetricQPSMaxSeries = int(n)
			}

		case "ENV_INPUT_DDTRACE_ENDPOINTS":
			var list []string
			if err := json.Unmarshal([]byte(value), &list); err != nil {
				log.Warnf("parse %s=%s failed: %s", key, value, err.Error())
			} else {
				ipt.Endpoints = list
			}
		case "ENV_INPUT_DDTRACE_SAMPLING_PRIORITY_DROP_EXCLUDES":
			var list []int
			if err := json.Unmarshal([]byte(value), &list); err != nil {
				log.Warnf("parse %s=%s failed: %s", key, value, err.Error())
			} else {
				ipt.SamplingPriorityDropExcludes = list
				ipt.normalizeSamplingPriorityDropExcludes()
			}
		case "ENV_INPUT_DDTRACE_COMPATIBLE_OTEL":
			if ok, err := strconv.ParseBool(value); err != nil {
				log.Warnf("parse %s=%s failed: %s", key, value, err.Error())
			} else {
				ipt.CompatibleOTEL = ok
			}
		case "ENV_INPUT_DDTRACE_TRACE_ID_64_BIT_HEX":
			if ok, err := strconv.ParseBool(value); err != nil {
				log.Warnf("parse %s=%s failed: %s", key, value, err.Error())
			} else {
				ipt.TraceID64BitHex = ok
			}
		case "ENV_INPUT_DDTRACE_TRACE_128_BIT_ID":
			if ok, err := strconv.ParseBool(value); err != nil {
				log.Warnf("parse %s=%s failed: %s", key, value, err.Error())
			} else {
				ipt.Trace128BitID = ok
			}

		case "ENV_INPUT_DDTRACE_CUSTOMER_TAGS":
			var list []string
			if err := json.Unmarshal([]byte(value), &list); err != nil {
				log.Warnf("parse %s=%s failed: %s", key, value, err.Error())
			} else {
				log.Infof("customerTags from ENV key=%s value=%s", key, value)
				ipt.CustomerTags = list
			}
		case "ENV_INPUT_DDTRACE_KEEP_RARE_RESOURCE":
			if ok, err := strconv.ParseBool(value); err != nil {
				log.Warnf("parse %s=%s failed: %s", key, value, err.Error())
			} else {
				ipt.KeepRareResource = ok
			}
		case "ENV_INPUT_DDTRACE_OMIT_ERR_STATUS":
			var list []string
			if err := json.Unmarshal([]byte(value), &list); err != nil {
				log.Warnf("parse %s=%s failed: %s", key, value, err.Error())
			} else {
				ipt.OmitErrStatus = list
			}
		case "ENV_INPUT_DDTRACE_CLOSE_RESOURCE":
			var closeRes map[string][]string
			if err := json.Unmarshal([]byte(value), &closeRes); err != nil {
				log.Warnf("parse %s=%s failed: %s", key, value, err.Error())
			} else {
				ipt.CloseResource = closeRes
			}
		case "ENV_INPUT_DDTRACE_SAMPLER":
			if ratio, err := strconv.ParseFloat(value, 64); err != nil {
				log.Warnf("parse %s=%s failed: %s", key, value, err.Error())
			} else {
				if ipt.Sampler == nil {
					ipt.Sampler = &itrace.Sampler{}
				}
				ipt.Sampler.SamplingRateGlobal = ratio
			}
		case "ENV_INPUT_DDTRACE_TAGS":
			var tags map[string]string
			if err := json.Unmarshal([]byte(value), &tags); err != nil {
				log.Warnf("parse %s=%s failed: %s", key, value, err.Error())
			} else {
				ipt.Tags = tags
			}
		case "ENV_INPUT_DDTRACE_THREADS":
			var threads workerpool.WorkerPoolConfig
			if err := json.Unmarshal([]byte(value), &threads); err != nil {
				log.Warnf("parse %s=%s failed: %s", key, value, err.Error())
			} else {
				ipt.WPConfig = &threads
			}
		case "ENV_INPUT_DDTRACE_STORAGE":
			var storage storage.StorageConfig
			if err := json.Unmarshal([]byte(value), &storage); err != nil {
				log.Warnf("parse %s=%s failed: %s", key, value, err.Error())
			} else {
				ipt.LocalCacheConfig = &storage
			}
		case "ENV_INPUT_DDTRACE_DEL_MESSAGE":
			if ok, err := strconv.ParseBool(value); err != nil {
				log.Warnf("parse %s=%s failed: %s", key, value, err.Error())
			} else {
				ipt.DelMessage = ok
			}
		case "ENV_INPUT_DDTRACE_CLIENT_STATS_ENABLE", "ENV_INPUT_DDTRACE_CLIENT_STATS_TAG_WHITELIST":
			ipt.readClientStatsEnv(key, value)
		case "ENV_INPUT_DDTRACE_TRACING_METRIC_ENABLE":
			if ok, err := strconv.ParseBool(value); err != nil {
				log.Warnf("parse %s=%s failed: %s", key, value, err.Error())
			} else {
				ipt.TracingMetricEnable = ok
			}
		case "ENV_INPUT_DDTRACE_TRACING_METRIC_INTERVAL":
			var interval datakit.Duration
			if err := interval.UnmarshalText([]byte(value)); err != nil {
				log.Warnf("parse %s=%s failed: %s", key, value, err.Error())
			} else {
				ipt.TracingMetricInterval = interval
			}
		case "ENV_INPUT_DDTRACE_TRACING_METRIC_LATENCY_BUCKETS":
			var buckets []float64
			if err := json.Unmarshal([]byte(value), &buckets); err != nil {
				log.Warnf("parse %s failed: %s", key, err)
			} else {
				ipt.TracingMetricLatencyBuckets = buckets
			}
		case "ENV_INPUT_DDTRACE_TRACING_METRIC_LATENCY_BUCKET_RULES":
			var rules []TracingMetricLatencyBucketRule
			if err := json.Unmarshal([]byte(value), &rules); err != nil {
				log.Warnf("parse %s failed: %s", key, err)
			} else {
				ipt.TracingMetricLatencyBucketRules = rules
			}
		case "ENV_INPUT_DDTRACE_TRACING_METRIC_LATENCY_SPAN_KINDS":
			var kinds []string
			if err := json.Unmarshal([]byte(value), &kinds); err != nil {
				log.Warnf("parse %s failed: %s", key, err)
			} else {
				ipt.TracingMetricLatencySpanKinds = kinds
			}
		case "ENV_INPUT_DDTRACE_TRACING_METRIC_QPS_ENABLE":
			if ok, err := strconv.ParseBool(value); err != nil {
				log.Warnf("parse %s=%s failed: %s", key, value, err.Error())
			} else {
				ipt.TracingMetricQPSEnable = ok
			}
		case "ENV_INPUT_DDTRACE_TRACING_METRIC_QPS_TAGS":
			var list []string
			if err := json.Unmarshal([]byte(value), &list); err != nil {
				log.Warnf("parse %s=%s failed: %s", key, value, err.Error())
			} else {
				ipt.TracingMetricQPSTags = list
			}
		case "ENV_INPUT_DDTRACE_TRACING_METRIC_TAG_BLACKLIST":
			var list []string
			if err := json.Unmarshal([]byte(value), &list); err != nil {
				log.Warnf("parse %s=%s failed: %s", key, value, err.Error())
			} else {
				ipt.TracingMetricTagBlacklist = list
			}
		case "ENV_INPUT_DDTRACE_TRACING_METRIC_TAG_WHITELIST":
			var list []string
			if err := json.Unmarshal([]byte(value), &list); err != nil {
				log.Warnf("parse %s=%s failed: %s", key, value, err.Error())
			} else {
				ipt.TracingMetricTagWhitelist = list
			}
		case "ENV_INPUT_DDTRACE_APMTELEMETRY_ROUTE_ENABLE":
			if ok, err := strconv.ParseBool(value); err != nil {
				log.Warnf("parse %s=%s failed: %s", key, value, err.Error())
			} else {
				ipt.ApmTelemetryRouteEnable = ok
			}
		}
	}
}

func (ipt *Input) readClientStatsEnv(key, value string) {
	if key == "ENV_INPUT_DDTRACE_CLIENT_STATS_ENABLE" {
		if enabled, err := strconv.ParseBool(value); err != nil {
			log.Warnf("parse %s=%s failed: %s", key, value, err)
		} else {
			ipt.ClientStatsEnable = enabled
		}
	} else {
		var tags []string
		if err := json.Unmarshal([]byte(value), &tags); err != nil {
			log.Warnf("parse %s failed: %s", key, err)
		} else {
			ipt.ClientStatsTagWhitelist = tags
		}
	}
}
