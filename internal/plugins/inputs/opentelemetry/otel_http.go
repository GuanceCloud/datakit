// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package opentelemetry

import (
	"net/http"
	"time"

	logs "github.com/GuanceCloud/tracing-protos/opentelemetry-gen-go/collector/logs/v1"
	metrics "github.com/GuanceCloud/tracing-protos/opentelemetry-gen-go/collector/metrics/v1"
	trace "github.com/GuanceCloud/tracing-protos/opentelemetry-gen-go/collector/trace/v1"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/net"
	itrace "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/trace"
	"google.golang.org/protobuf/proto"
)

type httpConfig struct {
	StatusCodeOK int    `toml:"http_status_ok" json:"http_status_ok"`
	TraceAPI     string `toml:"trace_api" json:"trace_api"`
	MetricAPI    string `toml:"metric_api" json:"metric_api"`
	LogsAPI      string `toml:"logs_api" json:"logs_api"`

	afterGatherRun itrace.AfterGatherHandler
	input          *Input
}

func (h *httpConfig) initConfig(agterGather *itrace.AfterGather) {
	// 路由可能为空，为版本兼容设置默认值。
	if h.TraceAPI == "" {
		h.TraceAPI = defaultTraceAPI
	}
	if h.MetricAPI == "" {
		h.MetricAPI = defaultMetricAPI
	}
	if h.LogsAPI == "" {
		h.LogsAPI = defaultLogAPI
	}
	h.afterGatherRun = agterGather
}

func httpStatusRespFunc(resp http.ResponseWriter, req *http.Request, err error) {
	if err != nil {
		log.Error(err.Error())
		resp.WriteHeader(http.StatusBadRequest)

		return
	}

	buf, err := proto.Marshal(&trace.ExportTraceServiceResponse{})
	if err != nil {
		log.Error(err.Error())
		resp.WriteHeader(http.StatusInternalServerError)

		return
	}

	resp.WriteHeader(http.StatusOK)
	resp.Write(buf) //nolint:gosec,errcheck
}

func (h *httpConfig) handleOTELTrace(resp http.ResponseWriter, req *http.Request) {
	media, _, buf, err := itrace.ParseTracerRequest(req)
	if err != nil {
		log.Error(err.Error())
		resp.WriteHeader(http.StatusBadRequest)

		return
	}

	tsreq := &trace.ExportTraceServiceRequest{}
	switch media {
	case "application/x-protobuf": // nolint: goconst
		err = proto.Unmarshal(buf, tsreq)
	default:
		log.Errorf("unrecognized Content-Type:%s , please use http/protobuf", media)
		resp.WriteHeader(http.StatusBadRequest)

		return
	}
	if err != nil {
		log.Errorf("media:%s err:%v", media, err)
		resp.WriteHeader(http.StatusBadRequest)

		return
	}
	remoteIP, _ := net.RemoteAddr(req)
	if h.afterGatherRun != nil {
		if dktraces := h.input.parseResourceSpans(tsreq.ResourceSpans, remoteIP); len(dktraces) != 0 {
			h.afterGatherRun.Run(inputName, dktraces)
		}
	}
}

func (h *httpConfig) handleOTElMetrics(resp http.ResponseWriter, req *http.Request) {
	media, _, buf, err := itrace.ParseTracerRequest(req)
	if err != nil {
		log.Error(err.Error())
		resp.WriteHeader(http.StatusBadRequest)
		return
	}

	msreq := &metrics.ExportMetricsServiceRequest{}
	switch media {
	case "application/x-protobuf":
		err = proto.Unmarshal(buf, msreq)
	default:
		log.Errorf("unrecognized Content-Type %s , please use http/protobuf", media)
		resp.WriteHeader(http.StatusBadRequest)
		return
	}
	if err != nil {
		log.Error("media:%s err:%v", media, err)
		resp.WriteHeader(http.StatusBadRequest)
		return
	}

	h.input.parseResourceMetricsV2(msreq.ResourceMetrics)
}

func (h *httpConfig) handleOTELLogging(resp http.ResponseWriter, req *http.Request) {
	started := time.Now()
	media, _, buf, err := itrace.ParseTracerRequest(req)
	if err != nil {
		log.Error(err.Error())
		resp.WriteHeader(http.StatusBadRequest)
		return
	}
	otelLogs := &logs.ExportLogsServiceRequest{}
	switch media {
	case "application/x-protobuf":
		err = proto.Unmarshal(buf, otelLogs)
	default:
		log.Errorf("unrecognized Content-Type %s, please use http/protobuf", media)
		resp.WriteHeader(http.StatusBadRequest)
		return
	}
	if err != nil {
		log.Error("media:%s err:%v", media, err)
		resp.WriteHeader(http.StatusBadRequest)
		return
	}
	remoteIP, _ := net.RemoteAddr(req)
	rejected, message, feedErr := h.input.feedLogBatch(otelLogs.GetResourceLogs(), remoteIP, started)
	if feedErr != nil {
		log.Errorf("temporarily unable to accept SecurityContext logs: %v", feedErr)
		resp.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	response := &logs.ExportLogsServiceResponse{PartialSuccess: &logs.ExportLogsPartialSuccess{
		RejectedLogRecords: rejected,
		ErrorMessage:       message,
	}}
	encoded, err := proto.Marshal(response)
	if err != nil {
		log.Errorf("marshal OTLP logs response failed: %v", err)
		resp.WriteHeader(http.StatusInternalServerError)
		return
	}
	resp.Header().Set("Content-Type", "application/x-protobuf")
	statusCode := h.StatusCodeOK
	if statusCode != http.StatusOK && statusCode != http.StatusAccepted {
		statusCode = http.StatusOK
	}
	resp.WriteHeader(statusCode)
	if _, err := resp.Write(encoded); err != nil {
		log.Errorf("write OTLP logs response failed: %v", err)
	}
}
