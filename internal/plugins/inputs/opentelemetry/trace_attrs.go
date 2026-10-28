// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package opentelemetry

import (
	"strconv"

	"github.com/GuanceCloud/cliutils/otlp"
	"github.com/GuanceCloud/cliutils/point"
	common "github.com/GuanceCloud/tracing-protos/opentelemetry-gen-go/common/v1"
	"google.golang.org/protobuf/encoding/protojson"

	itrace "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/trace"
)

const maxExtractedTraceAttrs = 500

// Prefer the current semantic-convention names when both versions appear at the
// same attribute level. Span attributes take precedence over resource/scope ones.
var preferredSemanticKeys = map[string]struct{}{
	"deployment.environment.name": {},
	"code.function.name":          {},
	"code.line.number":            {},
	"code.column.number":          {},
	"code.file.path":              {},
	"db.system.name":              {},
	"db.operation.name":           {},
	"db.namespace":                {},
	"db.query.text":               {},
	"http.request.method":         {},
	"http.response.status_code":   {},
	"http.request.body.size":      {},
	"http.response.body.size":     {},
	"http.request.resend_count":   {},
	"client.address":              {},
	"network.protocol.name":       {},
	"network.protocol.version":    {},
	"network.transport":           {},
	"network.peer.address":        {},
	"network.peer.port":           {},
	"network.local.address":       {},
	"network.local.port":          {},
	"service.peer.name":           {},
	"messaging.operation.type":    {},
	"messaging.destination.name":  {},
	"messaging.client.id":         {},
	"messaging.message.body.size": {},
	"rpc.system.name":             {},
	"rpc.response.status_code":    {},
}

func traceAttrKV(attr *common.KeyValue, key string) (*point.Field, bool) {
	if attr == nil || attr.Value == nil || attr.Value.Value == nil {
		return nil, false
	}

	switch attr.Value.Value.(type) {
	case *common.AnyValue_BytesValue:
		return point.NewKV(key, string(attr.Value.GetBytesValue())), true
	case *common.AnyValue_StringValue:
		return point.NewKV(key, attr.Value.GetStringValue()), true
	case *common.AnyValue_DoubleValue:
		return point.NewKV(key, attr.Value.GetDoubleValue()), true
	case *common.AnyValue_IntValue:
		if key == itrace.TagHttpStatusCode {
			return point.NewKV(key, strconv.FormatInt(attr.Value.GetIntValue(), 10), point.WithKVTagSet(true)), true
		}
		return point.NewKV(key, attr.Value.GetIntValue()), true
	case *common.AnyValue_BoolValue:
		return point.NewKV(key, attr.Value.GetBoolValue()), true
	case *common.AnyValue_KvlistValue:
		b, err := protojson.Marshal(attr.Value.GetKvlistValue())
		if err != nil {
			return nil, false
		}
		return point.NewKV(key, string(b)), true
	case *common.AnyValue_ArrayValue:
		b, err := protojson.Marshal(attr.Value.GetArrayValue())
		if err != nil {
			return nil, false
		}
		return point.NewKV(key, string(b)), true
	default:
		return nil, false
	}
}

func isReservedTraceKey(key string) bool {
	switch key {
	case "trace_id", "parent_id", "span_id", "resource", "start", "duration",
		"status", "source", "service", "collector_source_ip", "dk_fingerprint",
		"span_type", "span_kind", "base_service", "runtime_id", "source_type",
		"db_host", "message", "error_type", "error_message", "error_stack":
		return true
	default:
		return false
	}
}

func (ipt *Input) selectSpanAttrs(kvs point.KVs, groups otlp.TraceAttributeGroups) (point.KVs, []*common.KeyValue) {
	var eventAttrs []*common.KeyValue
	for _, event := range groups.Events {
		if event == nil {
			continue
		}
		eventAttrs = append(eventAttrs, event.GetAttributes()...)
		if event.GetName() != ExceptionEventName {
			continue
		}
		for _, attr := range event.GetAttributes() {
			if attr == nil || attr.GetValue() == nil {
				continue
			}
			switch attr.GetKey() {
			case ExceptionTypeKey:
				kvs = kvs.Add(itrace.FieldErrType, attr.GetValue().GetStringValue())
			case ExceptionMessageKey:
				kvs = kvs.Add(itrace.FieldErrMessage, attr.GetValue().GetStringValue())
			case ExceptionStacktraceKey:
				kvs = kvs.Add(itrace.FieldErrStack, attr.GetValue().GetStringValue())
			}
		}
	}

	sources := [][]*common.KeyValue{groups.Span, groups.Resource, groups.Scope, eventAttrs}
	seen := make(map[string]struct{})
	protected := make(map[string]struct{}, len(kvs))
	for _, kv := range kvs {
		protected[kv.Key] = struct{}{}
	}
	var merged []*common.KeyValue

	// Public aliases go first, so an arbitrary attribute cannot consume a
	// semantic key or the last slot in the extraction budget. Within a source,
	// newer semantic-convention names take precedence over older names.
	collect := func(attrs []*common.KeyValue, pass int) {
		for _, attr := range attrs {
			if attr == nil {
				continue
			}
			key := attr.GetKey()
			if ipt.CleanMessage && (key == otelResourceServiceKey || key == itrace.FieldRuntimeID) {
				continue
			}
			_, public := otelPubAttrs[key]
			_, preferred := preferredSemanticKeys[key]
			if (pass == 0 && !preferred) ||
				(pass == 1 && (!public || preferred)) ||
				(pass == 2 && public) {
				continue
			}

			alias := ipt.customTagsX.OTELRegexKey(key, true)
			_, alreadyProtected := protected[alias]
			// error.type is a public alias for error_type. Preserve the
			// exception event's value when one has already populated it.
			reserved := isReservedTraceKey(alias) && !(key == "error.type" && alias == itrace.FieldErrType)
			if alias == "" || reserved || alreadyProtected {
				merged = append(merged, attr)
				continue
			}
			if _, ok := seen[alias]; ok {
				merged = append(merged, attr)
				continue
			}
			if len(seen) == maxExtractedTraceAttrs {
				merged = append(merged, attr)
				continue
			}
			kv, ok := traceAttrKV(attr, alias)
			if !ok {
				merged = append(merged, attr)
				continue
			}
			kvs = append(kvs, kv)
			seen[alias] = struct{}{}
		}
	}

	for _, attrs := range sources {
		collect(attrs, 0)
		collect(attrs, 1)
	}
	for _, attrs := range sources {
		collect(attrs, 2)
	}
	return kvs, merged
}
