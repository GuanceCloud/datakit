// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package opentelemetry

import (
	"crypto/sha256"
	"fmt"
	"time"

	"github.com/GuanceCloud/cliutils/point"
)

type securityContextObjectState struct {
	bytes              int
	lastUpdate         time.Time
	observedAt         time.Time
	observedKey        string
	deliveredDigest    [sha256.Size]byte
	deliveredInventory bool
}

type securityContextIdentity struct {
	objectKey string
	tags      map[string]string
}

func (p *securityContextProcessor) securityContextObjectPoint(record *securityContextRecord, ipt *Input, remoteIP string) (*point.Point, *securityContextInventoryKey, error) {
	identity, err := securityContextIdentityFromRecord(record)
	if err != nil {
		return nil, nil, err
	}

	var completedKey *securityContextInventoryKey
	var pendingPoint *point.Point
	record, completedKey, pendingPoint, err = p.addInventoryPart(record, identity.objectKey)
	if err != nil {
		return nil, nil, err
	}
	if pendingPoint != nil {
		if claimed := p.claimInventory(*completedKey); claimed != nil {
			return claimed, completedKey, nil
		}
		return nil, nil, nil
	}
	if record == nil {
		return nil, nil, nil
	}

	dependencies := record.document["dependencies"].([]any)
	kvs := point.NewTags(identity.tags).
		Add(securityContextObjectFieldDependencies, string(record.canonical)).
		Add(securityContextFieldSchemaVersion, int64(record.envelope.SchemaVersion)).
		Add(securityContextFieldObservedAt, record.envelope.ObservedAt).
		Add(securityContextObjectFieldStartedAt, record.envelope.StartedAt).
		Add(securityContextObjectFieldUptimeMS, *record.envelope.UptimeMS).
		Add(securityContextObjectFieldComponents, int64(len(dependencies)))
	for key, value := range ipt.Tags {
		kvs = kvs.Add(key, value)
	}
	securityContextAddCollectorTags(&kvs, remoteIP)
	pt := point.NewPoint(securityContextObjectClass, kvs,
		append(point.DefaultObjectOptions(), point.WithTime(record.timestamp))...)
	claimed, err := p.storePendingInventory(*completedKey, pt, len(record.canonical))
	if err != nil {
		return nil, nil, err
	}
	securityContextPoints.WithLabelValues(point.CustomObject.String(), "generated").Inc()
	if claimed == nil {
		return nil, nil, nil
	}
	return claimed, completedKey, nil
}

func securityContextIdentityFromRecord(record *securityContextRecord) (securityContextIdentity, error) {
	envelope := record.envelope
	instanceID := envelope.InstanceID
	if instanceID == "" {
		return securityContextIdentity{}, fmt.Errorf("%w: instance_id is required", errSecurityContextInvalidIdentity)
	}

	tags := map[string]string{
		securityContextObjectTagName:       instanceID,
		securityContextObjectTagSource:     securityContextSBOMSource,
		securityContextObjectTagInstanceID: instanceID,
		securityContextObjectTagRuntimeID:  instanceID,
	}
	serviceName := securityContextResourceString(record.resource, "service.name")
	if serviceName != "" {
		tags[securityContextObjectTagService] = serviceName
	}
	if namespace := securityContextResourceString(record.resource, "service.namespace"); namespace != "" {
		tags[securityContextObjectTagServiceNamespace] = namespace
	}
	if env := firstNonEmpty(
		securityContextResourceString(record.resource, "deployment.environment.name"),
		securityContextResourceString(record.resource, "deployment.environment"),
	); env != "" {
		tags[securityContextObjectTagEnv] = env
	}
	if version := securityContextResourceString(record.resource, "service.version"); version != "" {
		tags[securityContextObjectTagServiceVersion] = version
	}
	if record.scopeVersion != "" {
		tags[securityContextObjectTagTracerVersion] = record.scopeVersion
	}
	if language := securityContextResourceString(record.resource, "telemetry.sdk.language"); language != "" {
		tags[securityContextObjectTagLanguageName] = language
	}
	if implementation := securityContextResourceString(record.resource, "process.runtime.name"); implementation != "" {
		tags[securityContextObjectTagRuntimeName] = implementation
	}
	if runtimeVersion := securityContextResourceString(record.resource, "process.runtime.version"); runtimeVersion != "" {
		tags[securityContextObjectTagRuntimeVersion] = runtimeVersion
	}
	if hostname := securityContextResourceString(record.resource, "host.name"); hostname != "" {
		tags[securityContextObjectTagHostname] = hostname
	}
	if architecture := securityContextResourceString(record.resource, "host.arch"); architecture != "" {
		tags[securityContextObjectTagArchitecture] = architecture
	}
	if osType := securityContextResourceString(record.resource, "os.type"); osType != "" {
		tags[securityContextObjectTagOS] = osType
	}

	return securityContextIdentity{
		objectKey: instanceID,
		tags:      tags,
	}, nil
}

func (p *securityContextProcessor) recalculateObjectSizeLocked(state *securityContextObjectState) {
	p.objectSize -= state.bytes
	state.bytes = len(state.observedKey) + sha256.Size + 32
	p.objectSize += state.bytes
}
