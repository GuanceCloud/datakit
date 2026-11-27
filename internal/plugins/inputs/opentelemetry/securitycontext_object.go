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

// Wait for an outstanding Feed for this instance before checking its watermark.
// Other instances can assemble and deliver while the feeder is busy.
func (p *securityContextProcessor) handleInventory(record *securityContextRecord, ipt *Input, remoteIP string, onInventory func(*point.Point, securityContextInventoryKey) bool) error {
	id := record.envelope.InstanceID
	p.mu.Lock()
	for p.feeding[id] != nil {
		done := p.feeding[id]
		p.mu.Unlock()
		<-done
		p.mu.Lock()
	}
	pt, key, err := p.securityContextObjectPoint(record, ipt, remoteIP)
	if pt == nil {
		p.mu.Unlock()
		return err
	}
	digest := p.assemblies[*key].mergedDigest
	done := make(chan struct{})
	p.feeding[id] = done
	p.mu.Unlock()

	delivered := onInventory(pt, *key)

	p.mu.Lock()
	defer p.mu.Unlock()
	if delivered {
		p.ackInventoryLocked(*key, record.timestamp, digest)
	}
	delete(p.feeding, id)
	close(done)
	return nil
}

func (p *securityContextProcessor) securityContextObjectPoint(record *securityContextRecord, ipt *Input, remoteIP string) (*point.Point, *securityContextInventoryKey, error) {
	identity, err := securityContextIdentityFromRecord(record)
	if err != nil {
		return nil, nil, err
	}

	record, completedKey, err := p.addInventoryPart(record, identity.objectKey)
	if err != nil {
		return nil, nil, err
	}
	if record == nil {
		return nil, nil, nil
	}

	dependencies := record.document["dependencies"].([]any)
	kvs := point.NewTags(identity.tags).
		Add(securityContextObjectFieldDependencies, string(record.canonical)).
		Add(securityContextFieldSchemaVersion, int64(record.envelope.SchemaVersion)).
		Add(securityContextObjectFieldEventIDs, record.inventoryIDs).
		Add(securityContextFieldObservedAt, record.timestamp.Format(time.RFC3339Nano)).
		Add(securityContextObjectFieldStartedAt, record.envelope.StartedAt).
		Add(securityContextObjectFieldUptimeMS, *record.envelope.UptimeMS).
		Add(securityContextObjectFieldComponents, int64(len(dependencies)))
	for key, value := range ipt.Tags {
		kvs = kvs.Add(key, value)
	}
	securityContextAddCollectorTags(&kvs, remoteIP)
	pt := point.NewPoint(securityContextObjectClass, kvs,
		append(point.DefaultObjectOptions(), point.WithTime(record.timestamp))...)
	securityContextPoints.WithLabelValues(point.CustomObject.String(), "generated").Inc()
	return pt, completedKey, nil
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

// securityContextObjectStateOverhead approximates the fixed part of a
// securityContextObjectState beyond its digest and observed key.
const securityContextObjectStateOverhead = sha256.Size + 32

func (p *securityContextProcessor) recalculateObjectSizeLocked(state *securityContextObjectState) {
	p.objectSize -= state.bytes
	state.bytes = len(state.observedKey) + securityContextObjectStateOverhead
	p.objectSize += state.bytes
}
