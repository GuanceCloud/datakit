// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package opentelemetry

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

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
			parsed, err := parseSecurityContextRecord(resourceLogs.Resource, resourceLogs.ScopeLogs[0], record, test.source)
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
			record := securityContextLogRecord(t, test.source, test.body())
			original := record.Body
			var body map[string]any
			require.NoError(t, json.Unmarshal([]byte(original.GetStringValue()), &body))
			test.mutate(record, body)
			if record.Body == original {
				raw, err := json.Marshal(body)
				require.NoError(t, err)
				record.Body = stringValue(string(raw))
			}
			resourceLogs := securityContextResourceLogs(record)

			_, err := parseSecurityContextRecord(resourceLogs.Resource, resourceLogs.ScopeLogs[0], record, test.source)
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

func TestBeaconNativeMetadata(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*logs.LogRecord)
	}{
		{"missing event ID", func(r *logs.LogRecord) { r.Attributes = r.Attributes[:2] }},
		{"empty event ID", func(r *logs.LogRecord) { r.Attributes[2].Value = stringValue("") }},
		{"non-string event ID", func(r *logs.LogRecord) { r.Attributes[2].Value = intValue(1) }},
		{"missing event time", func(r *logs.LogRecord) { r.TimeUnixNano = 0; r.ObservedTimeUnixNano = 123 }},
		{"time overflow", func(r *logs.LogRecord) { r.TimeUnixNano = uint64(math.MaxInt64) + 1 }},
		{"trailing newline", func(r *logs.LogRecord) { r.Body = stringValue(r.Body.GetStringValue() + "\n") }},
		{"SIEM wrapper", func(r *logs.LogRecord) {
			b, err := json.Marshal(map[string]string{"message": r.Body.GetStringValue(), "source": securityContextSource})
			require.NoError(t, err)
			r.Body = stringValue(string(b))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := securityContextLogRecord(t, securityContextSource, securityContextFinding())
			tc.change(r)
			b := defaultInput().parseLogBatch([]*logs.ResourceLogs{securityContextResourceLogs(r)}, "")
			require.EqualValues(t, 1, b.rejected)
			require.Empty(t, b.events)
			require.Empty(t, b.ordinaryLogs)
		})
	}
	for _, ns := range []uint64{1, 1790899200123456789, math.MaxInt64} {
		r := securityContextLogRecord(t, securityContextSource, securityContextFinding())
		r.TimeUnixNano = ns
		r.ObservedTimeUnixNano = 42
		b := defaultInput().parseLogBatch([]*logs.ResourceLogs{securityContextResourceLogs(r)}, "")
		require.Len(t, b.events, 1)
		require.Equal(t, int64(ns), b.events[0].Time().UnixNano())
	}
}

func TestBeaconBodyIgnoresRelocatedFields(t *testing.T) {
	// Fields relocated to native metadata must not invalidate a finding when a
	// producer still carries them in the Body; the native values win and the
	// raw Body is preserved in message.
	for _, field := range []string{"observed_at", "occurrence_id", "event_id", "server_span_id", "current_span_id"} {
		t.Run(field, func(t *testing.T) {
			record := securityContextLogRecord(t, securityContextSource, securityContextFinding())
			raw := `{"` + field + `":"legacy",` + record.Body.GetStringValue()[1:]
			record.Body = stringValue(raw)
			batch := defaultInput().parseLogBatch([]*logs.ResourceLogs{securityContextResourceLogs(record)}, "")
			require.Zero(t, batch.rejected)
			require.Len(t, batch.events, 1)
			pt := batch.events[0]
			require.Equal(t, raw, pt.Get("message"))
			require.Equal(t, int64(record.TimeUnixNano), pt.Time().UnixNano())
			require.Equal(t, "occurrence-1", pt.Get("event_id"))
			require.Equal(t, "occurrence-1", pt.Get("occurrence_id"))
		})
	}

	record := securityContextLogRecord(t, securityContextSBOMSource, securityContextInventory(securityContextTestObserved, []any{}))
	raw := `{"observed_at":"legacy",` + record.Body.GetStringValue()[1:]
	record.Body = stringValue(raw)
	ipt := defaultInput()
	batch := ipt.parseLogBatch([]*logs.ResourceLogs{securityContextResourceLogs(record)}, "")
	require.Zero(t, batch.rejected)
	require.Len(t, batch.objects, 1)
	require.NotContains(t, batch.objects[0].Get(securityContextObjectFieldDependencies), "observed_at")
	ipt.securityContext.acknowledgeTestInventory(batch.completedInventories[0])
	record.Body = stringValue(strings.Replace(raw, "legacy", "changed", 1))
	replay := ipt.parseLogBatch([]*logs.ResourceLogs{securityContextResourceLogs(record)}, "")
	require.Zero(t, replay.rejected)
	require.Empty(t, replay.objects)
}
