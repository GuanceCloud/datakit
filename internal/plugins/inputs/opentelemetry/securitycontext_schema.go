// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package opentelemetry

const (
	securityContextTagEventID               = "df_event_id"
	securityContextTagSource                = "df_source"
	securityContextTagStatus                = "df_status"
	securityContextTagSubStatus             = "df_sub_status"
	securityContextTagEventName             = "event_name"
	securityContextTagRule                  = "rule"
	securityContextTagService               = "service"
	securityContextTagServiceNamespace      = "service_namespace"
	securityContextTagEnv                   = "env"
	securityContextTagServiceVersion        = "service_version"
	securityContextTagRuntimeID             = "runtime_id"
	securityContextTagRuntimeLanguage       = "runtime_language"
	securityContextTagRuntimeImplementation = "runtime_implementation"

	securityContextFieldTitle                = "df_title"
	securityContextFieldMessage              = "df_message"
	securityContextFieldJSON                 = "beacon_security_json"
	securityContextFieldSchemaVersion        = "schema_version"
	securityContextFieldObservedAt           = "observed_at"
	securityContextFieldInstanceID           = "instance_id"
	securityContextFieldFindingID            = "finding_id"
	securityContextFieldOccurrenceID         = "occurrence_id"
	securityContextFieldFingerprintVersion   = "fingerprint_version"
	securityContextFieldAttackEvidenceStatus = "attack_evidence_status"
	securityContextFieldAttackEvidenceReason = "attack_evidence_reason"
	securityContextFieldEvidenceSampled      = "evidence_sampled"
	securityContextFieldCollectionComplete   = "collection_complete"
	securityContextFieldTraceID              = "trace_id"
	securityContextFieldServerSpanID         = "server_span_id"
	securityContextFieldCurrentSpanID        = "current_span_id"
	securityContextFieldPrecision            = "precision"
	securityContextFieldEvidenceSampleReason = "evidence_sample_reason"
	securityContextFieldTruncationReason     = "truncation_reason"
	securityContextFieldTruncated            = "truncated"

	securityContextObjectTagName             = "name"
	securityContextObjectTagSource           = "source"
	securityContextObjectTagInstanceID       = "instance_id"
	securityContextObjectTagRuntimeID        = "runtime_id"
	securityContextObjectTagService          = "service"
	securityContextObjectTagServiceNamespace = "service_namespace"
	securityContextObjectTagEnv              = "env"
	securityContextObjectTagServiceVersion   = "service_version"
	securityContextObjectTagTracerVersion    = "tracer_version"
	securityContextObjectTagLanguageName     = "language_name"
	securityContextObjectTagRuntimeName      = "runtime_name"
	securityContextObjectTagRuntimeVersion   = "runtime_version"
	securityContextObjectTagHostname         = "hostname"
	securityContextObjectTagArchitecture     = "architecture"
	securityContextObjectTagOS               = "os"

	securityContextObjectFieldDependencies = "app_dependencies_loaded"
	securityContextObjectFieldComponents   = "component_count"
	securityContextObjectFieldStartedAt    = "started_at"
	securityContextObjectFieldUptimeMS     = "uptime_ms"
)
