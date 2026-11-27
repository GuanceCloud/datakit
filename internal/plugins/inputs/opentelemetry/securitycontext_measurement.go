// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package opentelemetry

import (
	"github.com/GuanceCloud/cliutils/point"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
)

type securityContextEventMeasurement struct{}

func (*securityContextEventMeasurement) Info() *inputs.MeasurementInfo {
	return &inputs.MeasurementInfo{
		Name:   securityContextSource,
		Cat:    point.SecurityLogging,
		Desc:   "Security findings received from Beacon through OTLP logs.",
		DescZh: "通过 OTLP Logs 接收的 Beacon 安全发现日志。",
		Tags: map[string]any{
			"event_class":                           inputs.NewTagInfo("Security event class."),
			"tenant_id":                             inputs.NewTagInfo("Tenant reported by the producer."),
			"action":                                inputs.NewTagInfo("Security event action."),
			"target_type":                           inputs.NewTagInfo("Kind of security event target."),
			"outcome":                               inputs.NewTagInfo("Reported outcome of the event."),
			"status":                                inputs.NewTagInfo("Log status."),
			"severity":                              inputs.NewTagInfo("Reported log severity."),
			securityContextTagSource:                inputs.NewTagInfo("Always `beacon_security`."),
			securityContextTagAttackEvidenceStatus:  inputs.NewTagInfo("Attack evidence classification: unknown, no_evidence, or suspected."),
			securityContextTagEventName:             inputs.NewTagInfo("Beacon security event name."),
			securityContextTagRule:                  inputs.NewTagInfo("Security rule when supplied by the event."),
			securityContextTagService:               inputs.NewTagInfo("Service name from the OTel Resource."),
			securityContextTagServiceNamespace:      inputs.NewTagInfo("Service namespace from the OTel Resource."),
			securityContextTagEnv:                   inputs.NewTagInfo("Deployment environment from the OTel Resource."),
			securityContextTagServiceVersion:        inputs.NewTagInfo("Service version from the OTel Resource."),
			securityContextTagRuntimeID:             inputs.NewTagInfo("Beacon runtime instance identifier."),
			securityContextTagRuntimeLanguage:       inputs.NewTagInfo("Application runtime language."),
			securityContextTagRuntimeImplementation: inputs.NewTagInfo("Application runtime implementation."),
		},
		Fields: map[string]any{
			"event_id":                               securityContextStringField("Identifier of the event occurrence."),
			"actor":                                  securityContextStringField("Actor reported by the producer."),
			"ip":                                     securityContextStringField("IP address reported by the producer."),
			"target":                                 securityContextStringField("Target of the security event."),
			"span_id":                                securityContextStringField("Invocation span identifier when supplied."),
			"trace_flags":                            securityContextIntField("Invocation trace flags when supplied."),
			securityContextFieldMessage:              securityContextStringField("Original compact JSON from the LogRecord string Body, preserved verbatim."),
			securityContextFieldAttackEvidence:       securityContextStringField("Attack evidence status and reason as a JSON object."),
			securityContextFieldRequest:              securityContextStringField("Request details as a JSON object, when supplied."),
			securityContextFieldSink:                 securityContextStringField("Sink details as a JSON object."),
			securityContextFieldSchemaVersion:        securityContextIntField("Beacon security schema version."),
			securityContextFieldObservedAt:           securityContextStringField("UTC event time from the native LogRecord timestamp."),
			securityContextFieldInstanceID:           securityContextStringField("Application process or runtime instance identifier."),
			securityContextFieldFindingID:            securityContextStringField("Stable security finding identifier."),
			securityContextFieldOccurrenceID:         securityContextStringField("Unique occurrence identifier used as the event identity."),
			securityContextFieldFingerprintVersion:   securityContextIntField("Beacon finding fingerprint version."),
			securityContextFieldAttackEvidenceReason: securityContextStringField("Reason for the attack evidence classification."),
			securityContextFieldEvidenceSampled:      securityContextBoolField("Whether representative evidence was sampled."),
			securityContextFieldCollectionComplete:   securityContextBoolField("Whether evidence collection was complete."),
			securityContextFieldTraceID:              securityContextStringField("Associated trace identifier when available."),
			securityContextFieldPrecision:            securityContextStringField("Finding precision classification."),
			securityContextFieldEvidenceSampleReason: securityContextStringField("Reason representative evidence was not sampled."),
			securityContextFieldTruncationReason:     securityContextStringField("Reason the finding was truncated."),
			securityContextFieldTruncated:            securityContextBoolField("Whether the producer truncated the event."),
		},
	}
}

type securityContextObjectMeasurement struct{}

func (*securityContextObjectMeasurement) Info() *inputs.MeasurementInfo {
	return &inputs.MeasurementInfo{
		Name:           securityContextObjectClass,
		Cat:            point.CustomObject,
		MetaDuplicated: true,
		Desc:           "Beacon runtime identity and complete dependency inventory.",
		DescZh:         "Beacon 运行时身份与完整依赖清单对象。",
		Tags: map[string]any{
			securityContextObjectTagName:             inputs.NewTagInfo("Object name, equal to the Beacon instance identifier."),
			securityContextObjectTagSource:           inputs.NewTagInfo("Always `beacon_security_sbom`."),
			securityContextObjectTagInstanceID:       inputs.NewTagInfo("Application process or runtime instance identifier."),
			securityContextObjectTagRuntimeID:        inputs.NewTagInfo("Alias of the Beacon instance identifier."),
			securityContextObjectTagService:          inputs.NewTagInfo("Service name."),
			securityContextObjectTagServiceNamespace: inputs.NewTagInfo("Service namespace."),
			securityContextObjectTagEnv:              inputs.NewTagInfo("Deployment environment."),
			securityContextObjectTagServiceVersion:   inputs.NewTagInfo("Service version."),
			securityContextObjectTagTracerVersion:    inputs.NewTagInfo("Beacon instrumentation scope version."),
			securityContextObjectTagLanguageName:     inputs.NewTagInfo("Application runtime language."),
			securityContextObjectTagRuntimeName:      inputs.NewTagInfo("Application runtime implementation."),
			securityContextObjectTagRuntimeVersion:   inputs.NewTagInfo("Application runtime version."),
			securityContextObjectTagHostname:         inputs.NewTagInfo("Application host name."),
			securityContextObjectTagArchitecture:     inputs.NewTagInfo("Application host architecture."),
			securityContextObjectTagOS:               inputs.NewTagInfo("Application operating system."),
		},
		Fields: map[string]any{
			securityContextObjectFieldEventIDs:     securityContextStringField("Producer event IDs in partition order, as a JSON array."),
			securityContextObjectFieldDependencies: securityContextStringField("Complete reassembled Beacon dependency inventory as JSON."),
			securityContextFieldSchemaVersion:      securityContextIntField("Beacon security schema version."),
			securityContextFieldObservedAt:         securityContextStringField("Dependency collection timestamp."),
			securityContextObjectFieldStartedAt:    securityContextStringField("JVM process start time."),
			securityContextObjectFieldUptimeMS:     securityContextIntField("JVM uptime at collection start in milliseconds."),
			securityContextObjectFieldComponents:   securityContextIntField("Number of dependencies in the complete inventory."),
		},
	}
}

func securityContextStringField(description string) *inputs.FieldInfo {
	return &inputs.FieldInfo{DataType: inputs.String, Type: inputs.UnknownType, Unit: inputs.NoUnit, Desc: description}
}

func securityContextIntField(description string) *inputs.FieldInfo {
	return &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: description}
}

func securityContextBoolField(description string) *inputs.FieldInfo {
	return &inputs.FieldInfo{DataType: inputs.Bool, Type: inputs.UnknownType, Unit: inputs.Bool, Desc: description}
}
