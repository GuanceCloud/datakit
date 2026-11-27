// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package opentelemetry

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	collectorlogs "github.com/GuanceCloud/tracing-protos/opentelemetry-gen-go/collector/logs/v1"
	common "github.com/GuanceCloud/tracing-protos/opentelemetry-gen-go/common/v1"
	logs "github.com/GuanceCloud/tracing-protos/opentelemetry-gen-go/logs/v1"
	resource "github.com/GuanceCloud/tracing-protos/opentelemetry-gen-go/resource/v1"
	dto "github.com/prometheus/client_model/go"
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

type securityContextTestBatch struct {
	securityContextBatch
	objects              []*point.Point
	completedInventories []securityContextInventoryKey
}

func (ipt *Input) parseLogBatch(records []*logs.ResourceLogs, remoteIP string) securityContextTestBatch {
	var batch securityContextTestBatch
	batch.securityContextBatch = ipt.walkLogBatch(records, remoteIP, func(pt *point.Point, key securityContextInventoryKey) bool {
		batch.objects = append(batch.objects, pt)
		batch.completedInventories = append(batch.completedInventories, key)
		return false
	})
	return batch
}

func (p *securityContextProcessor) acknowledgeTestInventory(key securityContextInventoryKey) {
	p.mu.Lock()
	defer p.mu.Unlock()
	assembly := p.assemblies[key]
	p.ackInventoryLocked(key, assembly.observedAt, assembly.mergedDigest)
}

func TestSecurityContextCacheLimit(t *testing.T) {
	assert.Equal(t, 100*1024*1024, securityContextMaxCacheSize)
}

func TestSecurityContextLogRouting(t *testing.T) {
	ipt := defaultInput()
	finding := securityContextLogRecord(t, securityContextSource, securityContextFinding())
	request := []*logs.ResourceLogs{securityContextResourceLogs(
		ordinaryLogRecord("ordinary"),
		finding,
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
	assert.Equal(t, "beacon_security", event.Name())
	assert.Equal(t, "occurrence-1", event.Get("occurrence_id"))
	assert.Nil(t, event.Get("request"))
	assert.Equal(t, finding.Body.GetStringValue(), event.Get("message"))
	assert.Equal(t, "beacon_security", event.GetTag("source"))
	assert.Equal(t, "sql_injection", event.GetTag(securityContextTagRule))
	assert.Equal(t, securityContextTestInstance, event.GetTag(securityContextTagRuntimeID))

	object := batch.objects[0]
	assert.Equal(t, securityContextObjectClass, object.Name())
	assert.Equal(t, securityContextTestInstance, object.GetTag(securityContextObjectTagName))
	assert.Equal(t, securityContextTestInstance, object.GetTag(securityContextObjectTagRuntimeID))
	assert.Equal(t, securityContextSBOMSource, object.GetTag(securityContextObjectTagSource))
	assert.EqualValues(t, 1, object.Get(securityContextObjectFieldComponents))
	assert.NotEmpty(t, object.Get(securityContextObjectFieldDependencies))

	ipt.securityContext.acknowledgeTestInventory(batch.completedInventories[0])
	assert.Empty(t, ipt.securityContext.assemblies)
}

func TestBeaconSecurityLogFields(t *testing.T) {
	body := securityContextFinding()
	body["precision"] = "exact"
	body["truncated"] = true
	body["evidence_sample_reason"] = "sampled"
	body["truncation_reason"] = "limit"
	body["request"] = map[string]any{"method": "GET", "route": "/测试/\"quoted\"", "status_code": 200}
	body["trace_flags"] = 0
	body["span_id"] = "2222222222222222"
	record := securityContextLogRecord(t, securityContextSource, body)
	// Preserve key order, number spelling, escapes and a long string without truncation.
	raw := `{"run":{"padding":"` + strings.Repeat(" ", 512<<10) + `","id":9007199254740993,"n":1.00e+02},` +
		strings.Replace(record.Body.GetStringValue()[1:], "sql_injection", `sql\u005finjection`, 1)
	record.Body = stringValue(raw)
	resourceLogs := securityContextResourceLogs(record)
	resourceLogs.Resource.Attributes = append(resourceLogs.Resource.Attributes, stringKeyValue("deployment.environment", "legacy"))
	ipt := defaultInput()
	batch := ipt.parseLogBatch([]*logs.ResourceLogs{resourceLogs}, "")
	require.Zero(t, batch.rejected)
	require.Len(t, batch.events, 1)
	pt := batch.events[0]
	assert.Equal(t, "beacon_security", pt.Name())
	require.Equal(t, raw, pt.Get("message"))
	for _, key := range []string{"attack_evidence", "request", "sink"} {
		want, err := json.Marshal(body[key])
		require.NoError(t, err)
		require.IsType(t, "", pt.Get(key))
		assert.JSONEq(t, string(want), pt.Get(key).(string), key)
		assert.Empty(t, pt.GetTag(key), key)
	}
	assert.Nil(t, pt.Get("beacon_security_json"))
	for key, value := range map[string]string{
		"event_class": "security_finding", "tenant_id": "default", "action": "sql_injection", "target_type": "finding", "outcome": "unknown", "status": "info", "severity": "informational",
		"source": "beacon_security", "event_name": "beacon.security.finding",
		"service": "checkout", "service_namespace": "shop", "service_version": "1.2.3",
		"env": "prod", "rule": "sql_injection", "attack_evidence_status": "unknown",
		"runtime_id": securityContextTestInstance, "runtime_language": "java",
		"runtime_implementation": "OpenJDK Runtime Environment",
	} {
		assert.Equal(t, value, pt.GetTag(key), key)
	}
	for key, value := range map[string]any{
		"event_id": "occurrence-1", "actor": "", "ip": "", "target": securityContextTestFinding,
		"finding_id": securityContextTestFinding, "occurrence_id": "occurrence-1",
		"instance_id": securityContextTestInstance, "observed_at": securityContextTestObserved,
		"fingerprint_version": int64(1), "precision": "exact",
		"trace_id": body["trace_id"], "trace_flags": int64(0),
		"span_id": body["span_id"], "attack_evidence_reason": "analysis_unavailable",
		"collection_complete": true, "evidence_sampled": true,
	} {
		assert.Equal(t, value, pt.Get(key), key)
		assert.Empty(t, pt.GetTag(key), key)
	}

	resourceLogs.Resource.Attributes = []*common.KeyValue{stringKeyValue("deployment.environment", "legacy")}
	batch = ipt.parseLogBatch([]*logs.ResourceLogs{resourceLogs}, "")
	require.Len(t, batch.events, 1)
	assert.Equal(t, "legacy", batch.events[0].GetTag("env"))
	resourceLogs.Resource = nil
	batch = ipt.parseLogBatch([]*logs.ResourceLogs{resourceLogs}, "")
	require.Len(t, batch.events, 1)
	for _, key := range []string{"env", "service", "service_version", "service_namespace", "runtime_language", "runtime_implementation"} {
		assert.Nil(t, batch.events[0].Get(key), key)
	}
	assert.Equal(t, securityContextTestInstance, batch.events[0].GetTag("runtime_id"))
}

func TestBeaconFindingOccurrences(t *testing.T) {
	body := securityContextFinding()
	first := securityContextLogRecord(t, securityContextSource, body)
	body["occurrence_id"] = "occurrence-2"
	second := securityContextLogRecord(t, securityContextSource, body)
	ipt := &Input{}
	batch := ipt.parseLogBatch([]*logs.ResourceLogs{securityContextResourceLogs(first, second)}, "")
	assert.Nil(t, ipt.securityContext, "findings do not need SBOM state")
	require.Zero(t, batch.rejected)
	require.Len(t, batch.events, 2)
	for i, id := range []string{"occurrence-1", "occurrence-2"} {
		require.Equal(t, securityContextTestFinding, batch.events[i].Get("finding_id"))
		require.Equal(t, id, batch.events[i].Get("occurrence_id"))
	}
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
	ipt.securityContext.acknowledgeTestInventory(first.completedInventories[0])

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

func TestSecurityContextInventoryRetryAfterFeedFailure(t *testing.T) {
	ipt := defaultInput()
	feeder := &categoryCaptureFeeder{
		points:       make(map[point.Category][]*point.Point),
		failCategory: point.CustomObject,
	}
	ipt.feeder = feeder
	resourceLogs := []*logs.ResourceLogs{securityContextResourceLogs(
		securityContextLogRecord(t, securityContextSBOMSource,
			securityContextInventory(securityContextTestObserved,
				[]any{securityContextDependency("first", "1")})),
	)}

	rejected, _, feedErr := ipt.feedLogBatch(resourceLogs, "", time.Now())
	assert.Zero(t, rejected)
	require.Error(t, feedErr)
	require.Len(t, ipt.securityContext.assemblies, 1)

	feeder.failCategory = point.UnknownCategory
	rejected, _, feedErr = ipt.feedLogBatch(resourceLogs, "", time.Now())
	assert.Zero(t, rejected)
	require.NoError(t, feedErr)
	require.Empty(t, ipt.securityContext.assemblies)
	assert.Len(t, feeder.points[point.CustomObject], 1)
}

func TestSecurityContextSameObjectInventoriesBothFeed(t *testing.T) {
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
	require.Len(t, feeder.points[point.CustomObject], 2)
	assert.Equal(t, older, feeder.points[point.CustomObject][0].Get(securityContextFieldObservedAt))
	assert.Equal(t, newer, feeder.points[point.CustomObject][1].Get(securityContextFieldObservedAt))
}

func TestSecurityContextMixedBatchReplayDoesNotResendAcknowledgedInventory(t *testing.T) {
	ipt := defaultInput()
	feeder := &categoryCaptureFeeder{
		points:       make(map[point.Category][]*point.Point),
		failCategory: point.SecurityLogging,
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
	validBody := securityContextFinding()
	validBody["stack"] = []string{"frame"}
	validFinding := securityContextLogRecord(t, securityContextSource, validBody)
	mixed := func(t *testing.T) []*logs.ResourceLogs {
		t.Helper()
		invalidBody := securityContextFinding()
		invalidBody["schema_version"] = securityContextSchemaVersion + 1
		return []*logs.ResourceLogs{securityContextResourceLogs(
			ordinaryLogRecord("ordinary"),
			validFinding,
			securityContextLogRecord(t, securityContextSBOMSource, securityContextInventory(securityContextTestObserved, []any{})),
			securityContextLogRecord(t, securityContextSource, invalidBody),
		)}
	}
	checkPoints := func(t *testing.T, feeder *categoryCaptureFeeder) {
		t.Helper()
		require.Len(t, feeder.points, 3)
		require.Len(t, feeder.points[point.Logging], 1)
		require.Len(t, feeder.points[point.CustomObject], 1)
		require.Len(t, feeder.points[point.SecurityLogging], 1)
		finding := feeder.points[point.SecurityLogging][0]
		assert.Equal(t, validFinding.Body.GetStringValue(), finding.Get("message"))
		assert.Equal(t, "occurrence-1", finding.Get("occurrence_id"))
		assert.JSONEq(t, `{"function":"java.sql.Statement.execute","role":"sql_template"}`, finding.Get("sink").(string))
		assert.Equal(t, feeder.points[point.CustomObject][0].GetTag("runtime_id"), finding.GetTag("runtime_id"))
	}

	t.Run("grpc partial success", func(t *testing.T) {
		ipt := defaultInput()
		feeder := &categoryCaptureFeeder{points: make(map[point.Category][]*point.Point)}
		ipt.feeder = feeder
		server := &LogsServiceServer{input: ipt}
		response, err := server.Export(t.Context(), &collectorlogs.ExportLogsServiceRequest{
			ResourceLogs: mixed(t),
		})
		require.NoError(t, err)
		assert.EqualValues(t, 1, response.GetPartialSuccess().GetRejectedLogRecords())
		checkPoints(t, feeder)
	})

	t.Run("grpc feed failure", func(t *testing.T) {
		ipt := defaultInput()
		ipt.feeder = &categoryCaptureFeeder{
			points:       make(map[point.Category][]*point.Point),
			failCategory: point.SecurityLogging,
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

	t.Run("http feed failure", func(t *testing.T) {
		ipt := defaultInput()
		ipt.feeder = &categoryCaptureFeeder{points: make(map[point.Category][]*point.Point), failCategory: point.SecurityLogging}
		getCount := func(state string) float64 {
			var metric dto.Metric
			require.NoError(t, securityContextPoints.WithLabelValues("security_logging", state).Write(&metric))
			return metric.GetCounter().GetValue()
		}
		generated, failed, sent := getCount("generated"), getCount("feed_error"), getCount("sent")
		payload, err := proto.Marshal(&collectorlogs.ExportLogsServiceRequest{ResourceLogs: mixed(t)})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/otel/v1/logs", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/x-protobuf")
		resp := httptest.NewRecorder()
		(&httpConfig{input: ipt}).handleOTELLogging(resp, req)
		require.Equal(t, http.StatusServiceUnavailable, resp.Code)
		require.Equal(t, generated+1, getCount("generated"))
		require.Equal(t, failed+1, getCount("feed_error"))
		require.Equal(t, sent, getCount("sent"))
	})

	t.Run("http partial success", func(t *testing.T) {
		ipt := defaultInput()
		feeder := &categoryCaptureFeeder{points: make(map[point.Category][]*point.Point)}
		ipt.feeder = feeder
		payload, err := proto.Marshal(&collectorlogs.ExportLogsServiceRequest{ResourceLogs: mixed(t)})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/otel/v1/logs", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/x-protobuf")
		resp := httptest.NewRecorder()

		(&httpConfig{StatusCodeOK: http.StatusAccepted, input: ipt}).handleOTELLogging(resp, req)

		assert.Equal(t, http.StatusAccepted, resp.Code)
		var result collectorlogs.ExportLogsServiceResponse
		require.NoError(t, proto.Unmarshal(resp.Body.Bytes(), &result))
		assert.EqualValues(t, 1, result.GetPartialSuccess().GetRejectedLogRecords())
		checkPoints(t, feeder)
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
	stamp, err := time.Parse(time.RFC3339Nano, body["observed_at"].(string))
	require.NoError(t, err)
	wire := cloneSecurityContextDocument(body)
	delete(wire, "observed_at")
	delete(wire, "occurrence_id")
	eventID, _ := body["occurrence_id"].(string)
	if source == securityContextSBOMSource {
		part, _ := body["part_index"].(int)
		identity, err := json.Marshal([]string{source, body["event_name"].(string), body["instance_id"].(string), body["observed_at"].(string), strconv.Itoa(part)})
		require.NoError(t, err)
		eventID = fmt.Sprintf("inventory-%x", sha256.Sum256(identity))
	}
	encoded, err := json.Marshal(wire)
	require.NoError(t, err)
	eventName, _ := body["event_name"].(string)
	return &logs.LogRecord{
		TimeUnixNano: uint64(stamp.UnixNano()),
		Body:         stringValue(string(encoded)),
		Attributes: []*common.KeyValue{
			stringKeyValue("source", source),
			stringKeyValue("event.name", eventName),
			stringKeyValue("event_id", eventID),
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

func TestSecurityContextRetryOnlyCompletingPart(t *testing.T) {
	ipt := defaultInput()
	feeder := &categoryCaptureFeeder{points: make(map[point.Category][]*point.Point)}
	ipt.feeder = feeder
	send := func(part int) error {
		body := securityContextInventoryPart(securityContextTestObserved, part, 2,
			[]any{securityContextDependency([]string{"first", "second"}[part], "1")})
		rejected, _, err := ipt.feedLogBatch([]*logs.ResourceLogs{securityContextResourceLogs(
			securityContextLogRecord(t, securityContextSBOMSource, body))}, "", time.Now())
		require.Zero(t, rejected)
		return err
	}
	require.NoError(t, send(0))
	feeder.failCategory = point.CustomObject
	require.Error(t, send(1))
	feeder.failCategory = point.UnknownCategory
	require.NoError(t, send(1))
	require.Len(t, feeder.points[point.CustomObject], 1)
	pt := feeder.points[point.CustomObject][0]
	require.EqualValues(t, 2, pt.Get(securityContextObjectFieldComponents))
	require.Contains(t, pt.Get(securityContextObjectFieldDependencies), "first")
	require.Contains(t, pt.Get(securityContextObjectFieldDependencies), "second")
	require.NoError(t, send(0))
	require.NoError(t, send(1))
	require.Len(t, feeder.points[point.CustomObject], 1)
}

func TestSecurityContextNewThenOldInBatchAndReplay(t *testing.T) {
	ipt := defaultInput()
	feeder := &categoryCaptureFeeder{points: make(map[point.Category][]*point.Point)}
	ipt.feeder = feeder
	record := func(stamp string) *logs.LogRecord {
		return securityContextLogRecord(t, securityContextSBOMSource, securityContextInventory(stamp, []any{}))
	}
	newer := record("2026-10-28T08:01:00Z")
	older := record("2026-10-28T08:00:00Z")
	for _, records := range [][]*logs.LogRecord{{newer, older}, {newer}} {
		rejected, _, err := ipt.feedLogBatch([]*logs.ResourceLogs{securityContextResourceLogs(records...)}, "", time.Now())
		require.NoError(t, err)
		require.Zero(t, rejected)
		require.Len(t, feeder.points[point.CustomObject], 1)
		require.Equal(t, "2026-10-28T08:01:00Z", feeder.points[point.CustomObject][0].Get(securityContextFieldObservedAt))
	}
}

type blockingInventoryFeeder struct {
	categoryCaptureFeeder
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (f *blockingInventoryFeeder) Feed(cat point.Category, pts []*point.Point, opts ...dkio.FeedOption) error {
	f.once.Do(func() {
		close(f.entered)
		<-f.release
	})
	return f.categoryCaptureFeeder.Feed(cat, pts, opts...)
}

func TestSecurityContextOldRequestDuringNewerFeed(t *testing.T) {
	ipt := defaultInput()
	feeder := &blockingInventoryFeeder{
		categoryCaptureFeeder: categoryCaptureFeeder{points: make(map[point.Category][]*point.Point)},
		entered:               make(chan struct{}), release: make(chan struct{}),
	}
	ipt.feeder = feeder
	feed := func(stamp string) func() error {
		body := securityContextInventory(stamp, []any{})
		records := []*logs.ResourceLogs{securityContextResourceLogs(securityContextLogRecord(t, securityContextSBOMSource, body))}
		return func() error {
			_, _, err := ipt.feedLogBatch(records, "", time.Now())
			return err
		}
	}
	newer := feed("2026-10-28T08:01:00Z")
	older := feed("2026-10-28T08:00:00Z")
	done := make(chan error, 2)
	go func() { done <- newer() }()
	<-feeder.entered
	started := make(chan struct{})
	go func() { close(started); done <- older() }()
	<-started
	close(feeder.release)
	require.NoError(t, <-done)
	require.NoError(t, <-done)
	require.NoError(t, newer())
	require.Len(t, feeder.points[point.CustomObject], 1)
}
