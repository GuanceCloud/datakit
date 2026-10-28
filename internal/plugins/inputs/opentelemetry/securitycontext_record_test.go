// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package opentelemetry

import (
	"testing"
	"time"

	common "github.com/GuanceCloud/tracing-protos/opentelemetry-gen-go/common/v1"
	logs "github.com/GuanceCloud/tracing-protos/opentelemetry-gen-go/logs/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBeaconSecurityV2Contract(t *testing.T) {
	assert.Equal(t, "io.beacon.security", securityContextScope)
	assert.Equal(t, "beacon_security", securityContextSource)
	assert.Equal(t, "beacon_security_sbom", securityContextSBOMSource)
	assert.Equal(t, 2, securityContextSchemaVersion)
	assert.Equal(t, "beacon.security.finding", securityContextFindingEvent)
	assert.Equal(t, "beacon.security.sbom.inventory", securityContextInventoryEvent)

	for _, test := range []struct {
		name   string
		source string
		body   map[string]any
	}{
		{name: "finding", source: securityContextSource, body: securityContextFinding()},
		{name: "inventory", source: securityContextSBOMSource, body: securityContextInventory(securityContextTestObserved, []any{})},
	} {
		t.Run(test.name, func(t *testing.T) {
			record := securityContextLogRecord(t, test.source, test.body)
			resourceLogs := securityContextResourceLogs(record)
			parsed, err := parseSecurityContextRecord(resourceLogs.Resource, resourceLogs.ScopeLogs[0], record, test.source, time.Now())
			require.NoError(t, err)
			assert.Equal(t, securityContextTestInstance, parsed.envelope.InstanceID)
		})
	}
}

func TestSecurityContextRecordContractValidation(t *testing.T) {
	tests := []struct {
		name   string
		source string
		body   func() map[string]any
		mutate func(*logs.LogRecord, map[string]any)
	}{
		{
			name:   "invalid JSON",
			source: securityContextSource,
			body:   securityContextFinding,
			mutate: func(record *logs.LogRecord, _ map[string]any) { record.Body = stringValue("{") },
		},
		{
			name:   "trailing JSON",
			source: securityContextSource,
			body:   securityContextFinding,
			mutate: func(record *logs.LogRecord, _ map[string]any) { record.Body = stringValue(`{} {}`) },
		},
		{
			name:   "schema v1 is not compatible",
			source: securityContextSource,
			body:   securityContextFinding,
			mutate: func(_ *logs.LogRecord, body map[string]any) { body["schema_version"] = 1 },
		},
		{
			name:   "source mismatch",
			source: securityContextSource,
			body:   securityContextFinding,
			mutate: func(_ *logs.LogRecord, body map[string]any) { body["source"] = securityContextSBOMSource },
		},
		{
			name:   "missing event attribute",
			source: securityContextSource,
			body:   securityContextFinding,
			mutate: func(record *logs.LogRecord, _ map[string]any) { record.Attributes = record.Attributes[:1] },
		},
		{
			name:   "legacy application id",
			source: securityContextSource,
			body:   securityContextFinding,
			mutate: func(_ *logs.LogRecord, body map[string]any) { body["application_id"] = "legacy" },
		},
		{
			name:   "invalid instance UUID",
			source: securityContextSource,
			body:   securityContextFinding,
			mutate: func(_ *logs.LogRecord, body map[string]any) { body["instance_id"] = "instance-1" },
		},
		{
			name:   "invalid finding id",
			source: securityContextSource,
			body:   securityContextFinding,
			mutate: func(_ *logs.LogRecord, body map[string]any) { body["finding_id"] = "finding-1" },
		},
		{
			name:   "empty occurrence id",
			source: securityContextSource,
			body:   securityContextFinding,
			mutate: func(_ *logs.LogRecord, body map[string]any) { body["occurrence_id"] = "" },
		},
		{
			name:   "null occurrence id",
			source: securityContextSource,
			body:   securityContextFinding,
			mutate: func(_ *logs.LogRecord, body map[string]any) { body["occurrence_id"] = nil },
		},
		{
			name:   "unknown finding field",
			source: securityContextSource,
			body:   securityContextFinding,
			mutate: func(_ *logs.LogRecord, body map[string]any) { body["severity"] = "high" },
		},
		{
			name:   "unknown sink field",
			source: securityContextSource,
			body:   securityContextFinding,
			mutate: func(_ *logs.LogRecord, body map[string]any) {
				body["sink"].(map[string]any)["unknown"] = "value"
			},
		},
		{
			name:   "empty optional array",
			source: securityContextSource,
			body:   securityContextFinding,
			mutate: func(_ *logs.LogRecord, body map[string]any) { body["stack"] = []any{} },
		},
		{
			name:   "truncated false is omitted by producer",
			source: securityContextSource,
			body:   securityContextFinding,
			mutate: func(_ *logs.LogRecord, body map[string]any) { body["truncated"] = false },
		},
		{
			name:   "invalid inventory part pair",
			source: securityContextSBOMSource,
			body: func() map[string]any {
				return securityContextInventory(securityContextTestObserved, []any{})
			},
			mutate: func(_ *logs.LogRecord, body map[string]any) { body["part_index"] = 0 },
		},
		{
			name:   "single part must omit multipart fields",
			source: securityContextSBOMSource,
			body: func() map[string]any {
				return securityContextInventory(securityContextTestObserved, []any{})
			},
			mutate: func(_ *logs.LogRecord, body map[string]any) {
				body["part_index"] = 0
				body["part_count"] = 1
			},
		},
		{
			name:   "single part rejects null multipart fields",
			source: securityContextSBOMSource,
			body: func() map[string]any {
				return securityContextInventory(securityContextTestObserved, []any{})
			},
			mutate: func(_ *logs.LogRecord, body map[string]any) {
				body["part_index"] = nil
				body["part_count"] = nil
			},
		},
		{
			name:   "invalid dependency",
			source: securityContextSBOMSource,
			body: func() map[string]any {
				return securityContextInventory(securityContextTestObserved, []any{})
			},
			mutate: func(_ *logs.LogRecord, body map[string]any) {
				body["dependencies"] = []any{map[string]any{"name": "library"}}
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			body := test.body()
			record := securityContextLogRecord(t, test.source, body)
			test.mutate(record, body)
			if bodyBytes, ok := record.GetBody().GetValue().(*common.AnyValue_StringValue); ok && bodyBytes.StringValue != "{" && bodyBytes.StringValue != "{} {}" {
				record = securityContextLogRecord(t, test.source, body)
				if test.name == "missing event attribute" {
					record.Attributes = record.Attributes[:1]
				}
			}
			resourceLogs := securityContextResourceLogs(record)

			_, err := parseSecurityContextRecord(resourceLogs.Resource, resourceLogs.ScopeLogs[0], record, test.source, time.Now())
			require.Error(t, err)
		})
	}
}

func TestSecurityContextSourceRecognitionIsExact(t *testing.T) {
	for _, source := range []string{"beacon_security_extra", "security_context"} {
		body := securityContextFinding()
		body["source"] = source
		record := securityContextLogRecord(t, source, body)
		ipt := defaultInput()

		batch := ipt.parseLogBatch([]*logs.ResourceLogs{securityContextResourceLogs(record)}, "")
		assert.Zero(t, batch.rejected)
		assert.Empty(t, batch.events)
		require.Len(t, batch.ordinaryLogs, 1)
	}
}

func TestSecurityContextTimestampFallbacks(t *testing.T) {
	now := time.Date(2026, 10, 28, 10, 0, 0, 0, time.UTC)
	record := &logs.LogRecord{TimeUnixNano: uint64(now.Add(-time.Hour).UnixNano())}
	assert.True(t, now.Add(-time.Hour).Equal(securityContextTimestamp(record, "", now)))

	record.TimeUnixNano = 0
	record.ObservedTimeUnixNano = uint64(now.Add(-time.Minute).UnixNano())
	assert.True(t, now.Add(-time.Minute).Equal(securityContextTimestamp(record, "", now)))

	record.ObservedTimeUnixNano = 0
	assert.Equal(t, now.Add(-time.Second), securityContextTimestamp(record, now.Add(-time.Second).Format(time.RFC3339Nano), now))
	assert.Equal(t, now, securityContextTimestamp(record, "invalid", now))
}

func TestSecurityContextRecordHelpersAndErrorLabels(t *testing.T) {
	assert.Empty(t, securityContextResourceString(nil, "service.name"))
	assert.Equal(t, "fallback", firstNonEmpty("", "fallback"))

	attributes := []*common.KeyValue{
		nil,
		{Key: "source", Value: intValue(1)},
		stringKeyValue("source", securityContextSource),
	}
	value, ok := securityContextStringAttribute(attributes, "source")
	assert.False(t, ok)
	assert.Empty(t, value)
	_, matched := securityContextSourceFromAttributes(nil)
	assert.False(t, matched)

	ipt := &Input{}
	processor := ipt.securityContextProcessor()
	assert.Same(t, processor, ipt.securityContextProcessor())

	for _, test := range []struct {
		err   error
		label string
	}{
		{err: errSecurityContextInvalidScope, label: "invalid_scope"},
		{err: errSecurityContextInvalidSchema, label: "invalid_schema"},
		{err: errSecurityContextInvalidSource, label: "invalid_source"},
		{err: errSecurityContextInvalidEvent, label: "invalid_event_name"},
		{err: errSecurityContextInvalidIdentity, label: "invalid_identity"},
		{err: errSecurityContextInvalidInventory, label: "invalid_inventory"},
	} {
		assert.Equal(t, test.label, securityContextErrorLabel(test.err))
	}
}

func stringValue(value string) *common.AnyValue {
	return &common.AnyValue{Value: &common.AnyValue_StringValue{StringValue: value}}
}
