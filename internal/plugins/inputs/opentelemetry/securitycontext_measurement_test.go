// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package opentelemetry

import (
	"testing"

	"github.com/GuanceCloud/cliutils/point"
	logs "github.com/GuanceCloud/tracing-protos/opentelemetry-gen-go/logs/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
	itrace "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/trace"
)

func TestSecurityContextMeasurementMatchesProjectedPoints(t *testing.T) {
	ipt := defaultInput()
	eventRecord := securityContextLogRecord(t, securityContextSource, securityContextFinding())
	objectRecord := securityContextLogRecord(t, securityContextSBOMSource,
		securityContextInventory(securityContextTestObserved,
			[]any{map[string]any{"name": "library", "version": "1"}}))
	batch := ipt.parseLogBatch([]*logs.ResourceLogs{
		securityContextResourceLogs(eventRecord, objectRecord),
	}, "127.0.0.1")
	require.Len(t, batch.events, 1)
	require.Len(t, batch.objects, 1)

	eventInfo := (&securityContextEventMeasurement{}).Info()
	objectInfo := (&securityContextObjectMeasurement{}).Info()
	assert.Equal(t, point.SecurityLogging, eventInfo.Cat)
	assert.Equal(t, point.CustomObject, objectInfo.Cat)
	assertPointDescribedByMeasurement(t, batch.events[0], eventInfo)
	assertPointDescribedByMeasurement(t, batch.objects[0], objectInfo)

	assert.Equal(t, inputs.String, securityContextStringField("string").DataType)
	assert.Equal(t, inputs.Int, securityContextIntField("integer").DataType)
	assert.Equal(t, inputs.Bool, securityContextBoolField("boolean").DataType)
}

func assertPointDescribedByMeasurement(t *testing.T, pt *point.Point, info *inputs.MeasurementInfo) {
	t.Helper()
	assert.Equal(t, info.Name, pt.Name())
	for _, tag := range pt.Tags() {
		if tag.Key == itrace.TagCollectorSourceIP || tag.Key == itrace.TagDKFingerprintKey {
			continue
		}
		assert.Containsf(t, info.Tags, tag.Key, "tag %q is missing from measurement metadata", tag.Key)
	}
	for _, field := range pt.Fields() {
		assert.Containsf(t, info.Fields, field.Key, "field %q is missing from measurement metadata", field.Key)
	}
}
