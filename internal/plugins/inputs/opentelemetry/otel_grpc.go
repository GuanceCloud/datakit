// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package opentelemetry

import (
	"context"
	"net"
	"time"

	logs "github.com/GuanceCloud/tracing-protos/opentelemetry-gen-go/collector/logs/v1"
	metrics "github.com/GuanceCloud/tracing-protos/opentelemetry-gen-go/collector/metrics/v1"
	trace "github.com/GuanceCloud/tracing-protos/opentelemetry-gen-go/collector/trace/v1"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	itrace "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	_ "google.golang.org/grpc/encoding/gzip"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

type gRPC struct {
	Address    string `toml:"addr" json:"addr"`
	MaxPayload int    `toml:"max_payload" json:"max_payload"`

	trueAddr string

	otelSvr        *grpc.Server
	afterGatherRun itrace.AfterGatherHandler
	feeder         dkio.Feeder
}

func (gc *gRPC) runGRPCV1(ipt *Input) {
	listener, err := net.Listen("tcp", gc.Address)
	if err != nil {
		log.Errorf("opentelemetry grpc server v1 listening on %s failed: %v", gc.Address, err.Error())

		return
	}

	gc.trueAddr = listener.Addr().String()
	log.Debugf("opentelemetry grpc v1 listening on: %s", gc.trueAddr)

	if gc.MaxPayload <= 0 {
		gc.MaxPayload = 16777216
	}

	log.Infof("set gRPC max payload to %d", gc.MaxPayload)

	gc.otelSvr = grpc.NewServer(
		grpc.MaxRecvMsgSize(gc.MaxPayload),
		itrace.OTLPInterceptors(),
	)

	// register T/M/L gRPC server
	trace.RegisterTraceServiceServer(gc.otelSvr, &TraceServiceServer{Gather: gc.afterGatherRun, input: ipt})
	metrics.RegisterMetricsServiceServer(gc.otelSvr, &MetricsServiceServer{input: ipt})
	logs.RegisterLogsServiceServer(gc.otelSvr, &LogsServiceServer{input: ipt})

	if err = gc.otelSvr.Serve(listener); err != nil {
		log.Errorf("grpc server err=%v", err)
	}

	log.Info("otel grpc v1 exits")
}

func (gc *gRPC) stop() {
	if gc.otelSvr != nil {
		gc.otelSvr.GracefulStop()
	}
}

type TraceServiceServer struct {
	trace.UnimplementedTraceServiceServer
	Gather itrace.AfterGatherHandler
	input  *Input
}

func (tss *TraceServiceServer) Export(ctx context.Context, tsreq *trace.ExportTraceServiceRequest) (
	*trace.ExportTraceServiceResponse, error,
) {
	remoteIP := getRemoteIP(ctx)
	log.Debugf("get gRPC trace from %s", remoteIP)
	if dktraces := tss.input.parseResourceSpans(tsreq.ResourceSpans, remoteIP); len(dktraces) != 0 {
		if tss.Gather != nil {
			tss.Gather.Run(inputName, dktraces)
		}
	}
	return &trace.ExportTraceServiceResponse{PartialSuccess: &trace.ExportTracePartialSuccess{
		RejectedSpans: 0,
		ErrorMessage:  "",
	}}, nil
}

type MetricsServiceServer struct {
	metrics.UnimplementedMetricsServiceServer
	input *Input
}

func (mss *MetricsServiceServer) Export(ctx context.Context, msreq *metrics.ExportMetricsServiceRequest) (
	*metrics.ExportMetricsServiceResponse, error,
) {
	mss.input.parseResourceMetricsV2(msreq.ResourceMetrics)

	return &metrics.ExportMetricsServiceResponse{PartialSuccess: &metrics.ExportMetricsPartialSuccess{
		RejectedDataPoints: 0,
		ErrorMessage:       "",
	}}, nil
}

type LogsServiceServer struct {
	logs.UnimplementedLogsServiceServer
	input *Input
}

func (l *LogsServiceServer) Export(ctx context.Context, logsReq *logs.ExportLogsServiceRequest) (out *logs.ExportLogsServiceResponse, err error) {
	if logsReq == nil || len(logsReq.GetResourceLogs()) == 0 {
		return
	}
	start := time.Now()

	remoteIP := getRemoteIP(ctx)
	log.Debugf("get gRPC logging from %s", remoteIP)

	rejected, message, feedErr := l.input.feedLogBatch(logsReq.GetResourceLogs(), remoteIP, start)
	if feedErr != nil {
		return nil, status.Error(codes.Unavailable, "temporarily unable to accept SecurityContext logs")
	}
	out = &logs.ExportLogsServiceResponse{PartialSuccess: &logs.ExportLogsPartialSuccess{
		RejectedLogRecords: rejected,
		ErrorMessage:       message,
	}}
	return out, nil
}

func getRemoteIP(ctx context.Context) string {
	remoteIP := ""
	p, ok := peer.FromContext(ctx)
	if ok && p.Addr != nil {
		remoteIP, _, _ = net.SplitHostPort(p.Addr.String()) //nolint
	}

	return remoteIP
}
