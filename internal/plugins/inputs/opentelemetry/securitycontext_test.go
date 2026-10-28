// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package opentelemetry

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	collectorlogs "github.com/GuanceCloud/tracing-protos/opentelemetry-gen-go/collector/logs/v1"
	common "github.com/GuanceCloud/tracing-protos/opentelemetry-gen-go/common/v1"
	logs "github.com/GuanceCloud/tracing-protos/opentelemetry-gen-go/logs/v1"
	resource "github.com/GuanceCloud/tracing-protos/opentelemetry-gen-go/resource/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	dkmetrics "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/metrics"
)

const (
	securityContextTestInstance = "233cf30d-c73b-4365-b052-0e7159ee6268"
	securityContextTestFinding  = "finding-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	securityContextTestObserved = "2026-10-28T08:00:00Z"
)

func TestSecurityContextCacheLimit(t *testing.T) {
	assert.Equal(t, 100*1024*1024, securityContextMaxCacheSize)
}

func TestSecurityContextLogRouting(t *testing.T) {
	ipt := defaultInput()
	request := []*logs.ResourceLogs{securityContextResourceLogs(
		ordinaryLogRecord("ordinary"),
		securityContextLogRecord(t, securityContextSource, securityContextFinding()),
		securityContextLogRecord(t, securityContextSBOMSource, securityContextInventory(
			securityContextTestObserved, []any{securityContextDependency("org.example:library", "1.0.0")})),
	)}

	batch := ipt.parseLogBatch(request, "127.0.0.1")
	require.Zero(t, batch.rejected)
	require.Len(t, batch.events, 1)
	require.Len(t, batch.objects, 1)
	require.Len(t, batch.completedInventories, 1)

	loggingPoints := ipt.parseLogRequest(batch.ordinaryLogs, "127.0.0.1")
	require.Len(t, loggingPoints, 1)
	assert.Equal(t, "ordinary", loggingPoints[0].Get("message"))

	event := batch.events[0]
	assert.Equal(t, securityContextEventName, event.Name())
	assert.Equal(t, "occurrence-1", event.GetTag(securityContextTagEventID))
	assert.Equal(t, "info", event.GetTag(securityContextTagStatus))
	assert.Equal(t, "sql_injection", event.GetTag(securityContextTagRule))
	assert.Equal(t, securityContextTestInstance, event.GetTag(securityContextTagRuntimeID))

	object := batch.objects[0]
	assert.Equal(t, securityContextObjectClass, object.Name())
	assert.Equal(t, securityContextTestInstance, object.GetTag(securityContextObjectTagName))
	assert.Equal(t, securityContextTestInstance, object.GetTag(securityContextObjectTagRuntimeID))
	assert.Equal(t, securityContextSBOMSource, object.GetTag(securityContextObjectTagSource))
	assert.EqualValues(t, 1, object.Get(securityContextObjectFieldComponents))
	assert.NotEmpty(t, object.Get(securityContextObjectFieldDependencies))

	ipt.securityContext.ackInventories(batch.completedInventories)
	assert.Empty(t, ipt.securityContext.assemblies)
}

func TestSecurityContextRejectsRecognizedInvalidRecordsWithoutLoggingFallback(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*logs.ScopeLogs, *logs.LogRecord)
	}{
		{
			name: "wrong scope",
			mutate: func(scope *logs.ScopeLogs, _ *logs.LogRecord) {
				scope.Scope.Name = "application"
			},
		},
		{
			name: "event name mismatch",
			mutate: func(_ *logs.ScopeLogs, record *logs.LogRecord) {
				record.EventName = "different"
			},
		},
		{
			name: "non string body",
			mutate: func(_ *logs.ScopeLogs, record *logs.LogRecord) {
				record.Body = intValue(1)
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ipt := defaultInput()
			record := securityContextLogRecord(t, securityContextSource, securityContextFinding())
			resourceLogs := securityContextResourceLogs(record)
			test.mutate(resourceLogs.ScopeLogs[0], record)

			batch := ipt.parseLogBatch([]*logs.ResourceLogs{resourceLogs}, "")
			assert.EqualValues(t, 1, batch.rejected)
			assert.Empty(t, batch.ordinaryLogs)
			assert.Empty(t, batch.events)
			assert.Empty(t, batch.objects)
		})
	}
}

func TestSecurityContextInventoryReassemblesOutOfOrder(t *testing.T) {
	ipt := defaultInput()
	partOne := securityContextInventoryPart(securityContextTestObserved, 1, 2,
		[]any{securityContextDependency("second", "2")})
	firstBatch := ipt.parseLogBatch([]*logs.ResourceLogs{securityContextResourceLogs(
		securityContextLogRecord(t, securityContextSBOMSource, partOne),
	)}, "")
	assert.Empty(t, firstBatch.objects)
	assert.Zero(t, firstBatch.rejected)

	partZero := securityContextInventoryPart(securityContextTestObserved, 0, 2,
		[]any{securityContextDependency("first", "1")})
	secondBatch := ipt.parseLogBatch([]*logs.ResourceLogs{securityContextResourceLogs(
		securityContextLogRecord(t, securityContextSBOMSource, partZero),
	)}, "")
	require.Len(t, secondBatch.objects, 1)
	require.Len(t, secondBatch.completedInventories, 1)

	raw, ok := secondBatch.objects[0].GetS(securityContextObjectFieldDependencies)
	require.True(t, ok)
	var merged map[string]any
	require.NoError(t, json.Unmarshal([]byte(raw), &merged))
	assert.Len(t, merged["dependencies"], 2)
	assert.NotContains(t, merged, "part_index")
	assert.NotContains(t, merged, "part_count")
}

func TestSecurityContextIncompleteInventoryExpires(t *testing.T) {
	ipt := defaultInput()
	now := time.Date(2026, 10, 28, 8, 0, 0, 0, time.UTC)
	ipt.securityContext.now = func() time.Time { return now }
	record := securityContextLogRecord(t, securityContextSBOMSource,
		securityContextInventoryPart(securityContextTestObserved, 0, 2,
			[]any{securityContextDependency("first", "1")}))

	batch := ipt.parseLogBatch([]*logs.ResourceLogs{securityContextResourceLogs(record)}, "")
	assert.Empty(t, batch.objects)
	require.Len(t, ipt.securityContext.assemblies, 1)

	now = now.Add(securityContextCacheTTL + time.Second)
	ipt.securityContext.prune()
	assert.Empty(t, ipt.securityContext.assemblies)
}

func TestSecurityContextConflictingInventoryPartIsRejected(t *testing.T) {
	ipt := defaultInput()
	first := securityContextLogRecord(t, securityContextSBOMSource,
		securityContextInventoryPart(securityContextTestObserved, 0, 2,
			[]any{securityContextDependency("first", "1")}))
	firstBatch := ipt.parseLogBatch([]*logs.ResourceLogs{securityContextResourceLogs(first)}, "")
	require.Zero(t, firstBatch.rejected)

	conflict := securityContextLogRecord(t, securityContextSBOMSource,
		securityContextInventoryPart(securityContextTestObserved, 0, 2,
			[]any{securityContextDependency("different", "2")}))
	conflictBatch := ipt.parseLogBatch([]*logs.ResourceLogs{securityContextResourceLogs(conflict)}, "")
	assert.EqualValues(t, 1, conflictBatch.rejected)
	assert.Empty(t, conflictBatch.objects)
	assert.Empty(t, ipt.securityContext.assemblies)
}

func TestSecurityContextDeliveredInventoryReplayAndOrdering(t *testing.T) {
	ipt := defaultInput()
	latestObserved := "2026-10-28T08:05:00Z"
	latest := securityContextLogRecord(t, securityContextSBOMSource,
		securityContextInventory(latestObserved, []any{securityContextDependency("latest", "2")}))
	latestResource := []*logs.ResourceLogs{securityContextResourceLogs(latest)}

	first := ipt.parseLogBatch(latestResource, "")
	require.Len(t, first.objects, 1)
	ipt.securityContext.ackInventories(first.completedInventories)

	replay := ipt.parseLogBatch(latestResource, "")
	assert.Zero(t, replay.rejected)
	assert.Empty(t, replay.objects)

	older := securityContextLogRecord(t, securityContextSBOMSource,
		securityContextInventory(securityContextTestObserved, []any{securityContextDependency("older", "1")}))
	olderBatch := ipt.parseLogBatch([]*logs.ResourceLogs{securityContextResourceLogs(older)}, "")
	assert.Zero(t, olderBatch.rejected)
	assert.Empty(t, olderBatch.objects)

	conflict := securityContextInventory(latestObserved, []any{securityContextDependency("changed", "3")})
	conflictBatch := ipt.parseLogBatch([]*logs.ResourceLogs{securityContextResourceLogs(
		securityContextLogRecord(t, securityContextSBOMSource, conflict),
	)}, "")
	assert.EqualValues(t, 1, conflictBatch.rejected)
}

func TestSecurityContextAcceptsCompleteEmptyInventory(t *testing.T) {
	ipt := defaultInput()
	record := securityContextLogRecord(t, securityContextSBOMSource,
		securityContextInventory(securityContextTestObserved, []any{}))
	batch := ipt.parseLogBatch([]*logs.ResourceLogs{securityContextResourceLogs(record)}, "")
	require.Zero(t, batch.rejected)
	require.Len(t, batch.objects, 1)
	assert.EqualValues(t, 0, batch.objects[0].Get(securityContextObjectFieldComponents))
}

func TestSecurityContextInventoryAcknowledgedOnlyAfterSuccessfulFeed(t *testing.T) {
	ipt := defaultInput()
	feeder := &categoryCaptureFeeder{
		points:       make(map[point.Category][]*point.Point),
		failCategory: point.CustomObject,
	}
	ipt.feeder = feeder
	record := securityContextLogRecord(t, securityContextSBOMSource,
		securityContextInventory(securityContextTestObserved,
			[]any{securityContextDependency("first", "1")}))
	resourceLogs := []*logs.ResourceLogs{securityContextResourceLogs(record)}

	rejected, _, feedErr := ipt.feedLogBatch(resourceLogs, "", time.Now())
	assert.Zero(t, rejected)
	require.Error(t, feedErr)
	require.Len(t, ipt.securityContext.assemblies, 1)

	feeder.failCategory = point.UnknownCategory
	ipt.retrySecurityContextInventories()
	assert.Empty(t, ipt.securityContext.assemblies)
	assert.Len(t, feeder.points[point.CustomObject], 1)

	ipt.retrySecurityContextInventories()
	assert.Len(t, feeder.points[point.CustomObject], 1)
}

func TestSecurityContextSenderReplayAfterFeedFailure(t *testing.T) {
	ipt := defaultInput()
	feeder := &categoryCaptureFeeder{
		points:       make(map[point.Category][]*point.Point),
		failCategory: point.CustomObject,
	}
	ipt.feeder = feeder
	resourceLogs := []*logs.ResourceLogs{securityContextResourceLogs(
		securityContextLogRecord(t, securityContextSBOMSource,
			securityContextInventory(securityContextTestObserved,
				[]any{securityContextDependency("library", "1")})),
	)}

	_, _, firstErr := ipt.feedLogBatch(resourceLogs, "", time.Now())
	require.Error(t, firstErr)
	require.Len(t, ipt.securityContext.assemblies, 1)

	feeder.failCategory = point.UnknownCategory
	rejected, _, replayErr := ipt.feedLogBatch(resourceLogs, "", time.Now())
	assert.Zero(t, rejected)
	require.NoError(t, replayErr)
	assert.Empty(t, ipt.securityContext.assemblies)
	assert.Len(t, feeder.points[point.CustomObject], 1)
}

func TestSecurityContextSameObjectInventoriesFeedInObservedOrder(t *testing.T) {
	ipt := defaultInput()
	feeder := &categoryCaptureFeeder{points: make(map[point.Category][]*point.Point)}
	ipt.feeder = feeder
	older := "2026-10-28T08:00:00Z"
	newer := "2026-10-28T08:00:00.001Z"
	resourceLogs := []*logs.ResourceLogs{securityContextResourceLogs(
		securityContextLogRecord(t, securityContextSBOMSource,
			securityContextInventory(older, []any{securityContextDependency("older", "1")})),
		securityContextLogRecord(t, securityContextSBOMSource,
			securityContextInventory(newer, []any{securityContextDependency("newer", "2")})),
	)}

	rejected, _, feedErr := ipt.feedLogBatch(resourceLogs, "", time.Now())
	assert.Zero(t, rejected)
	require.NoError(t, feedErr)
	require.Len(t, feeder.points[point.CustomObject], 1)
	assert.Equal(t, older, feeder.points[point.CustomObject][0].Get(securityContextFieldObservedAt))

	ipt.retrySecurityContextInventories()
	require.Len(t, feeder.points[point.CustomObject], 2)
	assert.Equal(t, newer, feeder.points[point.CustomObject][1].Get(securityContextFieldObservedAt))
}

func TestSecurityContextMixedBatchReplayDoesNotResendAcknowledgedInventory(t *testing.T) {
	ipt := defaultInput()
	feeder := &categoryCaptureFeeder{
		points:       make(map[point.Category][]*point.Point),
		failCategory: point.KeyEvent,
	}
	ipt.feeder = feeder
	resourceLogs := []*logs.ResourceLogs{securityContextResourceLogs(
		securityContextLogRecord(t, securityContextSource, securityContextFinding()),
		securityContextLogRecord(t, securityContextSBOMSource,
			securityContextInventory(securityContextTestObserved,
				[]any{securityContextDependency("library", "1")})),
	)}

	_, _, firstErr := ipt.feedLogBatch(resourceLogs, "", time.Now())
	require.Error(t, firstErr)
	require.Len(t, feeder.points[point.CustomObject], 1)

	_, _, replayErr := ipt.feedLogBatch(resourceLogs, "", time.Now())
	require.Error(t, replayErr)
	assert.Len(t, feeder.points[point.CustomObject], 1)
}

func TestSecurityContextTransportReportsRejectsAndFeedFailures(t *testing.T) {
	t.Run("grpc partial success", func(t *testing.T) {
		ipt := defaultInput()
		feeder := &categoryCaptureFeeder{points: make(map[point.Category][]*point.Point)}
		ipt.feeder = feeder
		valid := securityContextLogRecord(t, securityContextSource, securityContextFinding())
		invalidBody := securityContextFinding()
		invalidBody["schema_version"] = securityContextSchemaVersion + 1
		invalid := securityContextLogRecord(t, securityContextSource, invalidBody)

		server := &LogsServiceServer{input: ipt}
		response, err := server.Export(t.Context(), &collectorlogs.ExportLogsServiceRequest{
			ResourceLogs: []*logs.ResourceLogs{securityContextResourceLogs(valid, invalid)},
		})
		require.NoError(t, err)
		assert.EqualValues(t, 1, response.GetPartialSuccess().GetRejectedLogRecords())
		assert.Len(t, feeder.points[point.KeyEvent], 1)
	})

	t.Run("grpc feed failure", func(t *testing.T) {
		ipt := defaultInput()
		ipt.feeder = &categoryCaptureFeeder{
			points:       make(map[point.Category][]*point.Point),
			failCategory: point.KeyEvent,
		}
		server := &LogsServiceServer{input: ipt}
		response, err := server.Export(t.Context(), &collectorlogs.ExportLogsServiceRequest{
			ResourceLogs: []*logs.ResourceLogs{securityContextResourceLogs(
				securityContextLogRecord(t, securityContextSource, securityContextFinding()),
			)},
		})
		assert.Nil(t, response)
		assert.Equal(t, codes.Unavailable, status.Code(err))
	})

	t.Run("http partial success", func(t *testing.T) {
		ipt := defaultInput()
		feeder := &categoryCaptureFeeder{points: make(map[point.Category][]*point.Point)}
		ipt.feeder = feeder
		invalidBody := securityContextFinding()
		invalidBody["schema_version"] = securityContextSchemaVersion + 1
		payload, err := proto.Marshal(&collectorlogs.ExportLogsServiceRequest{ResourceLogs: []*logs.ResourceLogs{
			securityContextResourceLogs(
				securityContextLogRecord(t, securityContextSource, securityContextFinding()),
				securityContextLogRecord(t, securityContextSource, invalidBody),
			),
		}})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/otel/v1/logs", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/x-protobuf")
		resp := httptest.NewRecorder()

		(&httpConfig{StatusCodeOK: http.StatusAccepted, input: ipt}).handleOTELLogging(resp, req)

		assert.Equal(t, http.StatusAccepted, resp.Code)
		var result collectorlogs.ExportLogsServiceResponse
		require.NoError(t, proto.Unmarshal(resp.Body.Bytes(), &result))
		assert.EqualValues(t, 1, result.GetPartialSuccess().GetRejectedLogRecords())
	})
}

func TestOrdinaryLogRoutingPreservesPointAndLegacyFeedBehavior(t *testing.T) {
	ipt := defaultInput()
	resourceLogs := []*logs.ResourceLogs{securityContextResourceLogs(ordinaryLogRecord("ordinary"))}
	direct := ipt.parseLogRequest(resourceLogs, "127.0.0.1")
	require.Len(t, direct, 1)

	batch := ipt.parseLogBatch(resourceLogs, "127.0.0.1")
	routed := ipt.parseLogRequest(batch.ordinaryLogs, "127.0.0.1")
	require.Len(t, routed, 1)
	assert.Equal(t, direct[0].LineProto(), routed[0].LineProto())

	ipt.feeder = &categoryCaptureFeeder{
		points:       make(map[point.Category][]*point.Point),
		failCategory: point.Logging,
	}
	rejected, message, feedErr := ipt.feedLogBatch(resourceLogs, "", time.Now())
	assert.Zero(t, rejected)
	assert.Empty(t, message)
	assert.NoError(t, feedErr)
}

func securityContextFinding() map[string]any {
	return map[string]any{
		"source":              securityContextSource,
		"schema_version":      securityContextSchemaVersion,
		"event_name":          securityContextFindingEvent,
		"observed_at":         securityContextTestObserved,
		"instance_id":         securityContextTestInstance,
		"finding_id":          securityContextTestFinding,
		"occurrence_id":       "occurrence-1",
		"fingerprint_version": 1,
		"rule":                "sql_injection",
		"sink":                map[string]any{"function": "java.sql.Statement.execute", "role": "sql_template"},
		"attack_evidence":     map[string]any{"status": "unknown", "reason": "analysis_unavailable"},
		"evidence_sampled":    true,
		"collection_complete": true,
		"trace_id":            "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	}
}

func securityContextInventory(observedAt string, dependencies []any) map[string]any {
	return map[string]any{
		"source":         securityContextSBOMSource,
		"schema_version": securityContextSchemaVersion,
		"event_name":     securityContextInventoryEvent,
		"observed_at":    observedAt,
		"instance_id":    securityContextTestInstance,
		"started_at":     "2026-10-28T07:55:00Z",
		"uptime_ms":      300000,
		"dependencies":   dependencies,
	}
}

func securityContextInventoryPart(observedAt string, partIndex, partCount int, dependencies []any) map[string]any {
	document := securityContextInventory(observedAt, dependencies)
	document["part_index"] = partIndex
	document["part_count"] = partCount
	return document
}

func securityContextDependency(name, version string) map[string]any {
	return map[string]any{"name": name, "version": version}
}

func securityContextResourceLogs(records ...*logs.LogRecord) *logs.ResourceLogs {
	return &logs.ResourceLogs{
		Resource: &resource.Resource{Attributes: []*common.KeyValue{
			stringKeyValue("service.name", "checkout"),
			stringKeyValue("service.namespace", "shop"),
			stringKeyValue("service.version", "1.2.3"),
			stringKeyValue("deployment.environment.name", "prod"),
			stringKeyValue("telemetry.sdk.language", "java"),
			stringKeyValue("process.runtime.name", "OpenJDK Runtime Environment"),
			stringKeyValue("process.runtime.version", "21.0.4"),
			stringKeyValue("host.name", "checkout-01"),
			stringKeyValue("host.arch", "amd64"),
			stringKeyValue("os.type", "linux"),
		}},
		ScopeLogs: []*logs.ScopeLogs{{
			Scope: &common.InstrumentationScope{
				Name:    securityContextScope,
				Version: "1.3.3",
			},
			LogRecords: records,
		}},
	}
}

func securityContextLogRecord(t *testing.T, source string, body map[string]any) *logs.LogRecord {
	t.Helper()
	encoded, err := json.Marshal(body)
	require.NoError(t, err)
	eventName, _ := body["event_name"].(string)
	return &logs.LogRecord{
		TimeUnixNano: uint64(time.Date(2026, 10, 28, 8, 0, 0, 0, time.UTC).UnixNano()),
		Body:         stringValue(string(encoded)),
		Attributes: []*common.KeyValue{
			stringKeyValue("source", source),
			stringKeyValue("event.name", eventName),
		},
		EventName: eventName,
	}
}

func ordinaryLogRecord(message string) *logs.LogRecord {
	return &logs.LogRecord{Body: stringValue(message)}
}

func stringKeyValue(key, value string) *common.KeyValue {
	return &common.KeyValue{Key: key, Value: stringValue(value)}
}

func intValue(value int64) *common.AnyValue {
	return &common.AnyValue{Value: &common.AnyValue_IntValue{IntValue: value}}
}

type categoryCaptureFeeder struct {
	points       map[point.Category][]*point.Point
	failCategory point.Category
}

func (f *categoryCaptureFeeder) Feed(category point.Category, points []*point.Point, _ ...dkio.FeedOption) error {
	if category == f.failCategory {
		return errors.New("feed failed")
	}
	f.points[category] = append(f.points[category], points...)
	return nil
}

func (*categoryCaptureFeeder) FeedLastError(string, ...dkmetrics.LastErrorOption) {}
