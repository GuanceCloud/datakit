// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package opentelemetry

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/GuanceCloud/cliutils/point"
	common "github.com/GuanceCloud/tracing-protos/opentelemetry-gen-go/common/v1"
	logs "github.com/GuanceCloud/tracing-protos/opentelemetry-gen-go/logs/v1"
	resource "github.com/GuanceCloud/tracing-protos/opentelemetry-gen-go/resource/v1"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	itrace "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/trace"
)

var (
	errSecurityContextInvalidBody      = errors.New("invalid Beacon security body")
	errSecurityContextInvalidContract  = errors.New("invalid Beacon security contract")
	errSecurityContextInvalidScope     = fmt.Errorf("%w: invalid instrumentation scope", errSecurityContextInvalidContract)
	errSecurityContextInvalidSchema    = fmt.Errorf("%w: invalid schema version", errSecurityContextInvalidContract)
	errSecurityContextInvalidSource    = fmt.Errorf("%w: invalid source", errSecurityContextInvalidContract)
	errSecurityContextInvalidEvent     = fmt.Errorf("%w: invalid event name", errSecurityContextInvalidContract)
	errSecurityContextInvalidIdentity  = errors.New("invalid Beacon security identity")
	errSecurityContextInvalidInventory = errors.New("invalid Beacon security inventory")
	securityContextUUIDPattern         = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	securityContextFindingPattern      = regexp.MustCompile(`^finding-[0-9a-f]{64}$`)
)

type securityContextEnvelope struct {
	Source        string `json:"source"`
	SchemaVersion int    `json:"schema_version"`
	EventName     string `json:"event_name"`
	ObservedAt    string `json:"observed_at"`
	InstanceID    string `json:"instance_id"`

	FindingID            string                         `json:"finding_id"`
	OccurrenceID         string                         `json:"occurrence_id"`
	FingerprintVersion   int                            `json:"fingerprint_version"`
	Rule                 string                         `json:"rule"`
	Sink                 map[string]any                 `json:"sink"`
	AttackEvidence       *securityContextAttackEvidence `json:"attack_evidence"`
	EvidenceSampled      *bool                          `json:"evidence_sampled"`
	CollectionComplete   *bool                          `json:"collection_complete"`
	TraceID              string                         `json:"trace_id"`
	ServerSpanID         string                         `json:"server_span_id"`
	CurrentSpanID        string                         `json:"current_span_id"`
	Precision            string                         `json:"precision"`
	EvidenceSampleReason string                         `json:"evidence_sample_reason"`
	TruncationReason     string                         `json:"truncation_reason"`
	Truncated            bool                           `json:"truncated"`

	StartedAt string `json:"started_at"`
	UptimeMS  *int64 `json:"uptime_ms"`
	PartIndex *int   `json:"part_index"`
	PartCount *int   `json:"part_count"`
}

type securityContextAttackEvidence struct {
	Status string `json:"status"`
	Reason string `json:"reason"`
}

type securityContextRecord struct {
	envelope     securityContextEnvelope
	document     map[string]any
	canonical    []byte
	timestamp    time.Time
	observed     time.Time
	resource     *resource.Resource
	scopeVersion string
}

func parseSecurityContextRecord(res *resource.Resource, scopeLogs *logs.ScopeLogs, record *logs.LogRecord, source string, now time.Time) (*securityContextRecord, error) {
	if record == nil || scopeLogs == nil || scopeLogs.GetScope().GetName() != securityContextScope {
		return nil, errSecurityContextInvalidScope
	}

	bodyValue, ok := record.GetBody().GetValue().(*common.AnyValue_StringValue)
	if !ok || !utf8.ValidString(bodyValue.StringValue) {
		return nil, fmt.Errorf("%w: body must be a UTF-8 JSON string", errSecurityContextInvalidBody)
	}

	decoder := json.NewDecoder(strings.NewReader(bodyValue.StringValue))
	decoder.UseNumber()
	var document map[string]any
	if err := decoder.Decode(&document); err != nil {
		return nil, fmt.Errorf("%w: %v", errSecurityContextInvalidBody, err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); document == nil || !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: body must contain exactly one JSON object", errSecurityContextInvalidBody)
	}

	var envelope securityContextEnvelope
	if err := json.Unmarshal([]byte(bodyValue.StringValue), &envelope); err != nil {
		return nil, fmt.Errorf("%w: %v", errSecurityContextInvalidBody, err)
	}
	if envelope.SchemaVersion != securityContextSchemaVersion {
		return nil, errSecurityContextInvalidSchema
	}
	if envelope.Source != source {
		return nil, errSecurityContextInvalidSource
	}
	attributeEvent, ok := securityContextStringAttribute(record.GetAttributes(), "event.name")
	if !ok || envelope.EventName == "" || record.GetEventName() == "" || attributeEvent != envelope.EventName || record.GetEventName() != envelope.EventName {
		return nil, errSecurityContextInvalidEvent
	}
	observed, err := time.Parse(time.RFC3339Nano, envelope.ObservedAt)
	if err != nil {
		return nil, fmt.Errorf("%w: observed_at must be RFC3339", errSecurityContextInvalidContract)
	}
	if !securityContextUUIDPattern.MatchString(envelope.InstanceID) {
		return nil, fmt.Errorf("%w: instance_id must be a lowercase UUID", errSecurityContextInvalidIdentity)
	}
	if err := validateSecurityContextDocument(source, envelope, document); err != nil {
		return nil, err
	}

	canonical, err := json.Marshal(document)
	if err != nil {
		return nil, fmt.Errorf("%w: canonical JSON: %v", errSecurityContextInvalidBody, err)
	}
	return &securityContextRecord{
		envelope:     envelope,
		document:     document,
		canonical:    canonical,
		timestamp:    securityContextTimestamp(record, envelope.ObservedAt, now),
		observed:     observed,
		resource:     res,
		scopeVersion: scopeLogs.GetScope().GetVersion(),
	}, nil
}

func validateSecurityContextDocument(source string, envelope securityContextEnvelope, document map[string]any) error {
	for field := range document {
		if !securityContextAllowedField(source, field) {
			return fmt.Errorf("%w: field %q is not allowed by schema v2", errSecurityContextInvalidContract, field)
		}
	}

	switch source {
	case securityContextSource:
		occurrenceID, occurrenceIDOK := document["occurrence_id"].(string)
		if !securityContextHasFields(document, "schema_version", "source", "event_name", "instance_id", "observed_at",
			"finding_id", "occurrence_id", "fingerprint_version", "rule", "sink", "attack_evidence",
			"evidence_sampled", "collection_complete") ||
			envelope.EventName != securityContextFindingEvent ||
			!securityContextFindingPattern.MatchString(envelope.FindingID) ||
			!occurrenceIDOK || occurrenceID == "" ||
			envelope.FingerprintVersion != 1 || !securityContextFindingRule(envelope.Rule) ||
			envelope.AttackEvidence == nil || !securityContextAttackStatus(envelope.AttackEvidence.Status) ||
			envelope.EvidenceSampled == nil || envelope.CollectionComplete == nil {
			return fmt.Errorf("%w: invalid finding", errSecurityContextInvalidContract)
		}
		if err := validateSecurityContextStringMap(document["sink"], "sink",
			"function", "role", "location", "operation", "path_role", "input_part"); err != nil {
			return err
		}
		if request, ok := document["request"]; ok {
			if err := validateSecurityContextRequest(request); err != nil {
				return err
			}
		}
		if err := validateSecurityContextAttackEvidence(document["attack_evidence"]); err != nil {
			return err
		}
		if component, ok := document["component"]; ok {
			if err := validateSecurityContextDependency(component, errSecurityContextInvalidContract); err != nil {
				return err
			}
		}
		for _, field := range []string{"sources", "propagation", "ranges", "stack", "coverage_gaps"} {
			if value, ok := document[field]; ok {
				items, listOK := value.([]any)
				if !listOK || len(items) == 0 {
					return fmt.Errorf("%w: %s must be a non-empty array", errSecurityContextInvalidContract, field)
				}
			}
		}
		if value, ok := document["truncated"]; ok && value != true {
			return fmt.Errorf("%w: truncated must be true when present", errSecurityContextInvalidContract)
		}
		for _, field := range []string{"run", "triage"} {
			if value, ok := document[field]; ok {
				object, objectOK := value.(map[string]any)
				if !objectOK || len(object) == 0 {
					return fmt.Errorf("%w: %s must be a non-empty object", errSecurityContextInvalidContract, field)
				}
			}
		}
	case securityContextSBOMSource:
		if !securityContextHasFields(document, "schema_version", "source", "event_name", "instance_id", "observed_at",
			"dependencies", "started_at", "uptime_ms") ||
			envelope.EventName != securityContextInventoryEvent || envelope.UptimeMS == nil || *envelope.UptimeMS < 0 {
			return fmt.Errorf("%w: invalid dependency inventory", errSecurityContextInvalidInventory)
		}
		if _, err := time.Parse(time.RFC3339Nano, envelope.StartedAt); err != nil {
			return fmt.Errorf("%w: started_at must be RFC3339", errSecurityContextInvalidInventory)
		}
		dependencies, ok := document["dependencies"].([]any)
		if !ok {
			return fmt.Errorf("%w: dependencies must be an array", errSecurityContextInvalidInventory)
		}
		for _, dependency := range dependencies {
			if err := validateSecurityContextDependency(dependency, errSecurityContextInvalidInventory); err != nil {
				return err
			}
		}
		_, hasPartIndex := document["part_index"]
		_, hasPartCount := document["part_count"]
		if hasPartIndex != hasPartCount {
			return fmt.Errorf("%w: part_index and part_count must appear together", errSecurityContextInvalidInventory)
		}
		if hasPartIndex && (envelope.PartIndex == nil || envelope.PartCount == nil ||
			*envelope.PartCount < 2 || *envelope.PartIndex < 0 || *envelope.PartIndex >= *envelope.PartCount) {
			return fmt.Errorf("%w: invalid inventory part range", errSecurityContextInvalidInventory)
		}
	default:
		return errSecurityContextInvalidSource
	}
	return nil
}

func securityContextHasFields(document map[string]any, fields ...string) bool {
	for _, field := range fields {
		if _, ok := document[field]; !ok {
			return false
		}
	}
	return true
}

func validateSecurityContextStringMap(value any, name string, allowed ...string) error {
	object, ok := value.(map[string]any)
	if !ok || len(object) == 0 {
		return fmt.Errorf("%w: %s must be a non-empty object", errSecurityContextInvalidContract, name)
	}
	allowedFields := make(map[string]struct{}, len(allowed))
	for _, field := range allowed {
		allowedFields[field] = struct{}{}
	}
	for field, fieldValue := range object {
		if _, ok := allowedFields[field]; !ok {
			return fmt.Errorf("%w: invalid %s field", errSecurityContextInvalidContract, name)
		}
		if _, ok := fieldValue.(string); !ok {
			return fmt.Errorf("%w: %s fields must be strings", errSecurityContextInvalidContract, name)
		}
	}
	return nil
}

func validateSecurityContextRequest(value any) error {
	request, ok := value.(map[string]any)
	if !ok || len(request) == 0 {
		return fmt.Errorf("%w: request must be a non-empty object", errSecurityContextInvalidContract)
	}
	for field, fieldValue := range request {
		switch field {
		case "method", "route", "error_type":
			if _, ok := fieldValue.(string); !ok {
				return fmt.Errorf("%w: invalid request field", errSecurityContextInvalidContract)
			}
		case "status_code":
			number, ok := fieldValue.(json.Number)
			if !ok {
				return fmt.Errorf("%w: invalid request status_code", errSecurityContextInvalidContract)
			}
			if _, err := number.Int64(); err != nil {
				return fmt.Errorf("%w: invalid request status_code", errSecurityContextInvalidContract)
			}
		default:
			return fmt.Errorf("%w: invalid request field", errSecurityContextInvalidContract)
		}
	}
	return nil
}

func validateSecurityContextAttackEvidence(value any) error {
	evidence, ok := value.(map[string]any)
	if !ok || len(evidence) != 2 || !securityContextHasFields(evidence, "status", "reason") {
		return fmt.Errorf("%w: invalid attack_evidence", errSecurityContextInvalidContract)
	}
	status, statusOK := evidence["status"].(string)
	_, reasonOK := evidence["reason"].(string)
	if !statusOK || !reasonOK || !securityContextAttackStatus(status) {
		return fmt.Errorf("%w: invalid attack_evidence", errSecurityContextInvalidContract)
	}
	return nil
}

func securityContextAllowedField(source, field string) bool {
	switch source {
	case securityContextSource:
		switch field {
		case "schema_version", "source", "event_name", "instance_id", "observed_at",
			"finding_id", "occurrence_id", "fingerprint_version", "rule", "sink", "request",
			"attack_evidence", "evidence_sampled", "collection_complete", "component", "trace_id",
			"server_span_id", "current_span_id", "precision", "evidence_sample_reason",
			"truncation_reason", "sources", "propagation", "ranges", "stack", "coverage_gaps",
			"truncated", "run", "triage":
			return true
		}
	case securityContextSBOMSource:
		switch field {
		case "schema_version", "source", "event_name", "instance_id", "observed_at", "dependencies",
			"part_index", "part_count", "started_at", "uptime_ms":
			return true
		}
	}
	return false
}

func validateSecurityContextDependency(value any, invalid error) error {
	dependency, ok := value.(map[string]any)
	if !ok {
		return fmt.Errorf("%w: dependency must be an object", invalid)
	}
	for field := range dependency {
		if field != "name" && field != "version" && field != "hash" {
			return fmt.Errorf("%w: invalid dependency field", invalid)
		}
	}
	_, nameOK := dependency["name"].(string)
	_, versionOK := dependency["version"].(string)
	if !nameOK || !versionOK {
		return fmt.Errorf("%w: dependency name and version must be strings", invalid)
	}
	if hash, exists := dependency["hash"]; exists {
		if _, ok := hash.(string); !ok {
			return fmt.Errorf("%w: dependency hash must be a string", invalid)
		}
	}
	return nil
}

func securityContextFindingRule(rule string) bool {
	switch rule {
	case "sql_injection", "command_injection", "command_execution", "ssrf", "http_request_input", "path_traversal":
		return true
	default:
		return false
	}
}

func securityContextAttackStatus(status string) bool {
	switch status {
	case "unknown", "no_evidence", "suspected":
		return true
	default:
		return false
	}
}

func securityContextSourceFromAttributes(attributes []*common.KeyValue) (string, bool) {
	source, ok := securityContextStringAttribute(attributes, "source")
	if !ok {
		return "", false
	}
	switch source {
	case securityContextSource, securityContextSBOMSource:
		return source, true
	default:
		return "", false
	}
}

func securityContextStringAttribute(attributes []*common.KeyValue, key string) (string, bool) {
	for _, attribute := range attributes {
		if attribute == nil || attribute.GetKey() != key || attribute.GetValue() == nil {
			continue
		}
		value, ok := attribute.GetValue().GetValue().(*common.AnyValue_StringValue)
		if !ok {
			return "", false
		}
		return value.StringValue, true
	}
	return "", false
}

func securityContextTimestamp(record *logs.LogRecord, observedAt string, now time.Time) time.Time {
	if record.GetTimeUnixNano() != 0 {
		return time.Unix(0, int64(record.GetTimeUnixNano()))
	}
	if record.GetObservedTimeUnixNano() != 0 {
		return time.Unix(0, int64(record.GetObservedTimeUnixNano()))
	}
	if timestamp, err := time.Parse(time.RFC3339Nano, observedAt); err == nil {
		return timestamp
	}
	return now
}

func (ipt *Input) securityContextEventPoint(record *securityContextRecord, remoteIP string) *point.Point {
	envelope := record.envelope
	eventID := envelope.OccurrenceID

	title := envelope.EventName
	message := envelope.EventName
	if envelope.Rule != "" {
		title = "Beacon security " + envelope.Rule
		message += ": " + envelope.Rule
	}

	kvs := point.KVs{}.
		AddTag(securityContextTagEventID, eventID).
		AddTag(securityContextTagSource, securityContextSource).
		AddTag(securityContextTagStatus, "info").
		AddTag(securityContextTagSubStatus, envelope.EventName).
		AddTag(securityContextTagEventName, envelope.EventName).
		Add(securityContextFieldTitle, title).
		Add(securityContextFieldMessage, message).
		Add(securityContextFieldJSON, string(record.canonical)).
		Add(securityContextFieldSchemaVersion, int64(envelope.SchemaVersion)).
		Add(securityContextFieldObservedAt, envelope.ObservedAt).
		Add(securityContextFieldInstanceID, envelope.InstanceID).
		Add(securityContextFieldFindingID, envelope.FindingID).
		Add(securityContextFieldOccurrenceID, envelope.OccurrenceID).
		Add(securityContextFieldFingerprintVersion, int64(envelope.FingerprintVersion)).
		Add(securityContextFieldAttackEvidenceStatus, envelope.AttackEvidence.Status).
		Add(securityContextFieldAttackEvidenceReason, envelope.AttackEvidence.Reason).
		Add(securityContextFieldEvidenceSampled, *envelope.EvidenceSampled).
		Add(securityContextFieldCollectionComplete, *envelope.CollectionComplete).
		Add(securityContextFieldTraceID, envelope.TraceID).
		Add(securityContextFieldServerSpanID, envelope.ServerSpanID).
		Add(securityContextFieldCurrentSpanID, envelope.CurrentSpanID).
		Add(securityContextFieldPrecision, envelope.Precision).
		Add(securityContextFieldEvidenceSampleReason, envelope.EvidenceSampleReason).
		Add(securityContextFieldTruncationReason, envelope.TruncationReason).
		Add(securityContextFieldTruncated, envelope.Truncated)
	if envelope.Rule != "" {
		kvs = kvs.AddTag(securityContextTagRule, envelope.Rule)
	}
	if service := securityContextResourceString(record.resource, "service.name"); service != "" {
		kvs = kvs.AddTag(securityContextTagService, service)
	}
	if namespace := securityContextResourceString(record.resource, "service.namespace"); namespace != "" {
		kvs = kvs.AddTag(securityContextTagServiceNamespace, namespace)
	}
	if env := firstNonEmpty(
		securityContextResourceString(record.resource, "deployment.environment.name"),
		securityContextResourceString(record.resource, "deployment.environment"),
	); env != "" {
		kvs = kvs.AddTag(securityContextTagEnv, env)
	}
	if version := securityContextResourceString(record.resource, "service.version"); version != "" {
		kvs = kvs.AddTag(securityContextTagServiceVersion, version)
	}
	kvs = kvs.AddTag(securityContextTagRuntimeID, envelope.InstanceID)
	if language := securityContextResourceString(record.resource, "telemetry.sdk.language"); language != "" {
		kvs = kvs.AddTag(securityContextTagRuntimeLanguage, language)
	}
	if implementation := securityContextResourceString(record.resource, "process.runtime.name"); implementation != "" {
		kvs = kvs.AddTag(securityContextTagRuntimeImplementation, implementation)
	}
	for key, value := range ipt.Tags {
		kvs = kvs.Add(key, value)
	}
	securityContextAddCollectorTags(&kvs, remoteIP)

	return point.NewPoint(securityContextEventName, kvs,
		append(point.CommonLoggingOptions(), point.WithTime(record.timestamp))...)
}

func securityContextErrorLabel(err error) string {
	switch {
	case errors.Is(err, errSecurityContextInvalidBody):
		return "invalid_body"
	case errors.Is(err, errSecurityContextInvalidScope):
		return "invalid_scope"
	case errors.Is(err, errSecurityContextInvalidSchema):
		return "invalid_schema"
	case errors.Is(err, errSecurityContextInvalidSource):
		return "invalid_source"
	case errors.Is(err, errSecurityContextInvalidEvent):
		return "invalid_event_name"
	case errors.Is(err, errSecurityContextInvalidIdentity):
		return "invalid_identity"
	case errors.Is(err, errSecurityContextInvalidInventory):
		return "invalid_inventory"
	default:
		return "invalid_contract"
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func securityContextAddCollectorTags(kvs *point.KVs, remoteIP string) {
	if remoteIP != "" {
		*kvs = kvs.AddTag(itrace.TagCollectorSourceIP, remoteIP)
	}
	*kvs = kvs.AddTag(itrace.TagDKFingerprintKey, datakit.DKHost+"_"+datakit.Version)
}

func securityContextResourceString(res *resource.Resource, key string) string {
	if res == nil {
		return ""
	}
	value, _ := securityContextStringAttribute(res.GetAttributes(), key)
	return value
}
