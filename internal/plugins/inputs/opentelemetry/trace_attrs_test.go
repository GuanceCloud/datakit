// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package opentelemetry

import (
	"fmt"
	"testing"

	"github.com/GuanceCloud/cliutils/otlp"
	"github.com/GuanceCloud/cliutils/point"
	common "github.com/GuanceCloud/tracing-protos/opentelemetry-gen-go/common/v1"
	trace "github.com/GuanceCloud/tracing-protos/opentelemetry-gen-go/trace/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	itrace "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/trace"
)

func stringTraceAttr(key, value string) *common.KeyValue {
	return &common.KeyValue{
		Key:   key,
		Value: &common.AnyValue{Value: &common.AnyValue_StringValue{StringValue: value}},
	}
}

func TestSelectSpanAttrsAliasesAndReservedKeys(t *testing.T) {
	ipt := defaultInput()
	ipt.Tags = map[string]string{"tenant": "global"}
	ipt.setup()

	base := point.KVs{}.Add("resource", "span-name")
	kvs, merged := ipt.selectSpanAttrs(base, otlp.TraceAttributeGroups{
		Span: []*common.KeyValue{
			stringTraceAttr("http.method", "POST"),
			stringTraceAttr("http.request.method", "GET"),
			stringTraceAttr("project_id", "span"),
			stringTraceAttr("resource", "spoofed"),
			stringTraceAttr("tenant", "spoofed"),
			stringTraceAttr("error_type", "spoofed"),
			stringTraceAttr("error.type", "SpanError"),
		},
		Resource: []*common.KeyValue{stringTraceAttr("project.id", "resource")},
		Events: []*trace.Span_Event{{
			Name: ExceptionEventName,
			Attributes: []*common.KeyValue{
				stringTraceAttr(ExceptionTypeKey, "IOException"),
			},
		}},
	})

	require.NotNil(t, kvs.Get("http_method"))
	assert.Equal(t, "GET", kvs.Get("http_method").GetS())
	assert.Equal(t, "span", kvs.Get("project_id").GetS())
	assert.Equal(t, "span-name", kvs.Get("resource").GetS())
	assert.Equal(t, "IOException", kvs.Get(itrace.FieldErrType).GetS())
	assert.Equal(t, "spoofed", kvs.Get("tenant").GetS())
	assert.Len(t, merged, 5)
}

func TestParseResourceSpansPreservesErrorTypeWithoutException(t *testing.T) {
	request := createTestTraceData(1)
	span := request.ResourceSpans[0].ScopeSpans[0].Spans[0]
	span.Attributes = []*common.KeyValue{stringTraceAttr("error.type", "TimeoutError")}
	span.Events = nil

	ipt := defaultInput()
	ipt.setup()
	batches := ipt.parseResourceSpans(request.ResourceSpans, "127.0.0.1")
	require.Len(t, batches, 1)
	require.Len(t, batches[0], 1)
	assert.Equal(t, "TimeoutError", batches[0][0].Get(itrace.FieldErrType))
}

func TestParseResourceSpansExtractsAtMost500AttrsPerSpan(t *testing.T) {
	request := createTestTraceData(2)
	resourceSpans := request.ResourceSpans[0]
	resourceSpans.Resource.Attributes = []*common.KeyValue{stringTraceAttr("service.name", "test-service")}
	for i := 0; i < 300; i++ {
		resourceSpans.Resource.Attributes = append(resourceSpans.Resource.Attributes,
			stringTraceAttr(fmt.Sprintf("resource.%03d", i), "resource-value"))
	}
	scopeSpans := resourceSpans.ScopeSpans[0]
	scopeSpans.Scope.Attributes = []*common.KeyValue{stringTraceAttr("scope.extra", "overflow")}
	first := scopeSpans.Spans[0]
	first.Attributes = make([]*common.KeyValue, 0, 200)
	for i := 0; i < 200; i++ {
		first.Attributes = append(first.Attributes,
			stringTraceAttr(fmt.Sprintf("span.%03d", i), "span-value"))
	}
	// The normalized duplicate does not consume an additional slot.
	first.Attributes = append(first.Attributes, stringTraceAttr("span_000", "duplicate"))
	first.Events = []*trace.Span_Event{{
		Name:       "custom",
		Attributes: []*common.KeyValue{stringTraceAttr("event.extra", "overflow")},
	}}
	second := scopeSpans.Spans[1]
	second.Attributes = []*common.KeyValue{stringTraceAttr("child.only", "child-value")}
	second.Events = nil

	ipt := defaultInput()
	require.True(t, ipt.CustomerTagsAll)
	ipt.setup()
	batches := ipt.parseResourceSpans(request.ResourceSpans, "127.0.0.1")
	require.Len(t, batches, 1)
	require.Len(t, batches[0], 2)

	firstPoint := batches[0][0]
	assert.Equal(t, "span-value", firstPoint.Get("span_199"))
	assert.Equal(t, "resource-value", firstPoint.Get("resource_299"))
	assert.Nil(t, firstPoint.Get("scope_extra"))
	assert.Nil(t, firstPoint.Get("event_extra"))
	assert.Contains(t, firstPoint.Get("message"), "scope.extra")
	assert.Contains(t, firstPoint.Get("message"), "event.extra")
	assert.Equal(t, "span-A", firstPoint.Get("resource"))

	secondPoint := batches[0][1]
	assert.Equal(t, "child-value", secondPoint.Get("child_only"))
	assert.Equal(t, "overflow", secondPoint.Get("scope_extra"))
}

func TestSelectSpanAttrsSpanTakesPrecedenceAcrossVersions(t *testing.T) {
	ipt := defaultInput()
	ipt.setup()

	kvs, _ := ipt.selectSpanAttrs(nil, otlp.TraceAttributeGroups{
		Span:     []*common.KeyValue{stringTraceAttr("http.method", "SPAN")},
		Resource: []*common.KeyValue{stringTraceAttr("http.request.method", "RESOURCE")},
	})
	require.NotNil(t, kvs.Get("http_method"))
	assert.Equal(t, "SPAN", kvs.Get("http_method").GetS())
}

func TestParseResourceSpansGlobalTagStillClassifiesSource(t *testing.T) {
	request := createTestTraceData(1)
	span := request.ResourceSpans[0].ScopeSpans[0].Spans[0]
	span.Attributes = []*common.KeyValue{stringTraceAttr("http.request.method", "GET")}
	span.Events = nil

	ipt := defaultInput()
	ipt.Tags = map[string]string{"http_method": "GLOBAL"}
	ipt.setup()
	batches := ipt.parseResourceSpans(request.ResourceSpans, "127.0.0.1")
	require.Len(t, batches, 1)
	require.Len(t, batches[0], 1)
	assert.Equal(t, "GLOBAL", batches[0][0].Get("http_method"))
	assert.Equal(t, itrace.SpanSourceWeb, batches[0][0].Get("source_type"))
}

func TestSelectSpanAttrsUsesCurrentSemanticNames(t *testing.T) {
	pairs := []struct {
		legacy, current, alias string
	}{
		{"db.system", "db.system.name", "db_system"},
		{"db.operation", "db.operation.name", "db_operation"},
		{"db.name", "db.namespace", "db_name"},
		{"db.statement", "db.query.text", "db_statement"},
		{"http.method", "http.request.method", "http_method"},
		{"http.status_code", "http.response.status_code", "http_status_code"},
		{"http.request_content_length", "http.request.body.size", "http_request_content_length"},
		{"http.response_content_length", "http.response.body.size", "http_response_content_length"},
		{"http.resend_count", "http.request.resend_count", "http_resend_count"},
		{"http.client_ip", "client.address", "client_address"},
		{"net.protocol.name", "network.protocol.name", "net_protocol_name"},
		{"net.protocol.version", "network.protocol.version", "net_protocol_version"},
		{"net.transport", "network.transport", "network_transport"},
		{"net.sock.peer.addr", "network.peer.address", "network_peer_address"},
		{"net.sock.peer.port", "network.peer.port", "network_peer_port"},
		{"net.sock.host.addr", "network.local.address", "network_local_address"},
		{"net.sock.host.port", "network.local.port", "network_local_port"},
		{"peer.service", "service.peer.name", "peer_service"},
		{"deployment.environment", "deployment.environment.name", "env"},
		{"code.function", "code.function.name", "code_function"},
		{"code.lineno", "code.line.number", "code_lineno"},
		{"code.column", "code.column.number", "code_column"},
		{"code.filepath", "code.file.path", "code_filepath"},
		{"messaging.operation", "messaging.operation.type", "messaging_operation"},
		{"messaging.destination", "messaging.destination.name", "messaging_destination_name"},
		{"messaging.client_id", "messaging.client.id", "messaging_client_id"},
		{"messaging.message.payload_size_bytes", "messaging.message.body.size", "messaging_message_payload_size_bytes"},
		{"rpc.system", "rpc.system.name", "rpc_system"},
		{"rpc.grpc.status_code", "rpc.response.status_code", "rpc_grpc_status_code"},
	}
	attrs := make([]*common.KeyValue, 0, len(pairs)*2)
	assert.Equal(t, "messaging_operation_name", otelPubAttrs["messaging.operation.name"])
	for _, pair := range pairs {
		assert.Equal(t, pair.alias, otelPubAttrs[pair.legacy], pair.legacy)
		assert.Equal(t, pair.alias, otelPubAttrs[pair.current], pair.current)

		attrs = append(attrs, stringTraceAttr(pair.legacy, "legacy"))
		attrs = append(attrs, stringTraceAttr(pair.current, "current"))
	}
	ipt := defaultInput()
	ipt.setup()
	kvs, merged := ipt.selectSpanAttrs(nil, otlp.TraceAttributeGroups{Span: attrs})
	for _, pair := range pairs {
		require.NotNil(t, kvs.Get(pair.alias), pair.alias)
		assert.Equal(t, "current", kvs.Get(pair.alias).GetS(), pair.alias)
	}
	assert.Len(t, merged, len(pairs))
}
