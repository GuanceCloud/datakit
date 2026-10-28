// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package opentelemetry

// Attributes binding to resource.
const (
	otelResourceServiceKey = "service.name"
	otelHTTPSchemeKey      = "http_scheme"
	otelHTTPMethodKey      = "http_method"
	otelDBSystemKey        = "db_system"
	otelMessagingSystemKey = "messaging_system"
	otelMessagingOpKey     = "messaging_operation"
	otelMessagingDestKey   = "messaging_destination_name"
	otelRPCSystemKey       = "rpc_system"
	otelRPCMethodKey       = "rpc_method"
	otelRPCGRPCStatusKey   = "rpc_grpc_status_code"
	defaultTraceAPI        = "/otel/v1/traces"
	defaultMetricAPI       = "/otel/v1/metrics"
	defaultLogAPI          = "/otel/v1/logs"
)

const (
	ExceptionEventName     = "exception"
	ExceptionTypeKey       = "exception.type"
	ExceptionMessageKey    = "exception.message"
	ExceptionStacktraceKey = "exception.stacktrace"
)

// Histogram 和 Summary 有一些固定的后缀和标签。
const (
	metricName = "otel_service"
)

var (
	maxLogMetricFiledLen = 1024 * 32

	spanKinds = map[int32]string{
		0: "unspecified",
		1: "internal",
		2: "server",
		3: "client",
		4: "producer",
		5: "consumer",
	}

	// otelPubAttrs 公共标签。语义约定更名时，新旧字段映射到同一个稳定的
	// DataKit 字段；同一层级同时出现新旧字段时，以新字段的值为准。
	otelPubAttrs = map[string]string{
		// Deployment
		"deployment.environment":      "env",
		"deployment.environment.name": "env",

		// Code
		"code.function":      "code_function",
		"code.function.name": "code_function",
		"code.lineno":        "code_lineno",
		"code.line.number":   "code_lineno",
		"code.column":        "code_column",
		"code.column.number": "code_column",
		"code.filepath":      "code_filepath",
		"code.file.path":     "code_filepath",

		// DB
		"db.system":               "db_system",
		"db.system.name":          "db_system",
		"db.operation":            "db_operation",
		"db.operation.name":       "db_operation",
		"db.operation.batch.size": "db_operation_batch_size",
		"db.name":                 "db_name",
		"db.namespace":            "db_name",
		"db.statement":            "db_statement",
		"db.query.text":           "db_statement",
		"db.collection.name":      "db_collection",

		// common
		"server.address":           "server_address",
		"net.host.name":            "net_host_name",
		"server.port":              "server_port",
		"net.host.port":            "net_host_port",
		"network.peer.address":     "network_peer_address",
		"network.peer.port":        "network_peer_port",
		"network.transport":        "network_transport",
		"network.protocol.name":    "net_protocol_name",
		"network.protocol.version": "net_protocol_version",
		"network.type":             "network_type",
		"network.local.address":    "network_local_address",
		"network.local.port":       "network_local_port",
		"net.protocol.name":        "net_protocol_name",
		"net.protocol.version":     "net_protocol_version",
		"net.transport":            "network_transport",
		"net.sock.peer.addr":       "network_peer_address",
		"net.sock.peer.port":       "network_peer_port",
		"net.sock.host.addr":       "network_local_address",
		"net.sock.host.port":       "network_local_port",
		"peer.service":             "peer_service",
		"service.peer.name":        "peer_service",

		// HTTP
		"http.host":                    "http_hostname",
		"http.hostname":                "http_hostname",
		"http.request.method":          "http_method", // V2 版本重大变更。
		"http.method":                  "http_method",
		"error.type":                   "error_type",
		"http.response.status_code":    "http_status_code", // V2 版本重大变更。
		"http.status_code":             "http_status_code",
		"http.request_content_length":  "http_request_content_length",
		"http.request.body.size":       "http_request_content_length",
		"http.response_content_length": "http_response_content_length",
		"http.response.body.size":      "http_response_content_length",
		"http.resend_count":            "http_resend_count",
		"http.request.resend_count":    "http_resend_count",
		"http.client_ip":               "client_address",
		"http.route":                   "http_route",
		"http.target":                  "http_target",
		"http.scheme":                  "http_scheme",
		"http.url":                     "http_url",
		"url.full":                     "url_full",
		"url.scheme":                   "url_scheme",
		"url.path":                     "url_path",
		"url.query":                    "url_query",
		"client.address":               "client_address",
		"client.port":                  "client_port",
		"user_agent.original":          "user_agent_original",

		// MQ
		"messaging.system":                     "messaging_system",
		"messaging.operation":                  "messaging_operation",
		"messaging.operation.type":             "messaging_operation",
		"messaging.operation.name":             "messaging_operation_name",
		"messaging.destination":                otelMessagingDestKey,
		"messaging.destination.name":           otelMessagingDestKey,
		"messaging.client_id":                  "messaging_client_id",
		"messaging.client.id":                  "messaging_client_id",
		"messaging.message.id":                 "messaging_message_id",
		"messaging.message.payload_size_bytes": "messaging_message_payload_size_bytes",
		"messaging.message.body.size":          "messaging_message_payload_size_bytes",

		// RPC
		"rpc.service":              "rpc_service",
		"rpc.system":               "rpc_system",
		"rpc.system.name":          "rpc_system",
		"rpc.method":               "rpc_method",
		"rpc.grpc.status_code":     "rpc_grpc_status_code",
		"rpc.response.status_code": "rpc_grpc_status_code",

		// error
		"exception":            "exception",
		"exception.type":       "exception_type",
		"exception.message":    "exception_message",
		"exception.stacktrace": "exception_stacktrace",

		"container.name": "container_name",
		"process.pid":    "process_pid",
		"project":        "project",
		"version":        "version",
		"env":            "env",
		"host":           "host",
		"pod_name":       "pod_name",
		"pod_namespace":  "pod_namespace",

		"telemetry.sdk.language": "sdk_language",
		"telemetry.sdk.name":     "sdk_name",
		"telemetry.sdk.version":  "sdk_version",
	}

	// delMetricKey: 删除无效的key，节省内存空间。
	delMetricKey = []string{
		"process.command_line",
		"process.executable.path",
		"process.runtime.description",
		"process.runtime.name",
		"process.runtime.version",
		"telemetry.distro.name",
		"telemetry.distro.version",
		"telemetry.sdk.language",
		"telemetry.sdk.name",
		"telemetry.sdk.version",
	}
)
