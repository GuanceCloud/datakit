// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package opentelemetry

import (
	"testing"
	"time"

	logs "github.com/GuanceCloud/tracing-protos/opentelemetry-gen-go/logs/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSecurityContextInventoryCacheEvictsOldestAssembly(t *testing.T) {
	ipt := defaultInput()
	processor := ipt.securityContext
	processor.limits.maxAssemblies = 1
	now := time.Date(2026, 10, 28, 8, 0, 0, 0, time.UTC)
	processor.now = func() time.Time { return now }

	first := securityContextInventoryPart("2026-10-28T08:00:00Z", 0, 2,
		[]any{securityContextDependency("first", "1")})
	firstBatch := ipt.parseLogBatch([]*logs.ResourceLogs{securityContextResourceLogs(
		securityContextLogRecord(t, securityContextSBOMSource, first),
	)}, "")
	require.Zero(t, firstBatch.rejected)
	require.Len(t, processor.assemblies, 1)

	now = now.Add(time.Second)
	second := securityContextInventoryPart("2026-10-28T08:01:00Z", 0, 2,
		[]any{securityContextDependency("second", "2")})
	secondBatch := ipt.parseLogBatch([]*logs.ResourceLogs{securityContextResourceLogs(
		securityContextLogRecord(t, securityContextSBOMSource, second),
	)}, "")
	require.Zero(t, secondBatch.rejected)
	require.Len(t, processor.assemblies, 1)
	for key := range processor.assemblies {
		assert.Equal(t, "2026-10-28T08:01:00Z", key.observedKey)
	}
}

func TestSecurityContextPendingInventoryCountsAgainstCacheLimit(t *testing.T) {
	ipt := defaultInput()
	body := securityContextInventory(securityContextTestObserved,
		[]any{securityContextDependency("library", "1")})
	batch := ipt.parseLogBatch([]*logs.ResourceLogs{securityContextResourceLogs(
		securityContextLogRecord(t, securityContextSBOMSource, body),
	)}, "")
	require.Len(t, batch.objects, 1)
	require.Len(t, ipt.securityContext.assemblies, 1)
	for _, assembly := range ipt.securityContext.assemblies {
		assert.NotEmpty(t, assembly.partData)
		assert.Equal(t, assembly.bytes, ipt.securityContext.assemblySize)
	}
}

func TestSecurityContextInventoryAckTracksDeliveredStateAndPrunesIt(t *testing.T) {
	ipt := defaultInput()
	processor := ipt.securityContext
	now := time.Date(2026, 10, 28, 8, 0, 0, 0, time.UTC)
	processor.now = func() time.Time { return now }

	body := securityContextInventory(securityContextTestObserved,
		[]any{securityContextDependency("library", "1")})
	batch := ipt.parseLogBatch([]*logs.ResourceLogs{securityContextResourceLogs(
		securityContextLogRecord(t, securityContextSBOMSource, body),
	)}, "")
	require.Len(t, batch.completedInventories, 1)
	processor.acknowledgeTestInventory(batch.completedInventories[0])
	require.Len(t, processor.objects, 1)
	state := processor.objects[securityContextTestInstance]
	require.NotNil(t, state)
	assert.True(t, state.deliveredInventory)
	assert.Equal(t, securityContextTestObserved, state.observedKey)

	now = now.Add(securityContextObjectTTL + time.Second)
	processor.prune()
	assert.Empty(t, processor.objects)
}

func TestSecurityContextInventoryCacheLimits(t *testing.T) {
	tests := []struct {
		name  string
		limit func(*securityContextProcessor)
	}{
		{
			name: "part count",
			limit: func(processor *securityContextProcessor) {
				processor.limits.maxParts = 1
			},
		},
		{
			name: "inventory size",
			limit: func(processor *securityContextProcessor) {
				processor.limits.maxInventorySize = 1
			},
		},
		{
			name: "cache size",
			limit: func(processor *securityContextProcessor) {
				processor.limits.maxCacheSize = 1
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ipt := defaultInput()
			test.limit(ipt.securityContext)
			body := securityContextInventoryPart(securityContextTestObserved, 0, 2,
				[]any{securityContextDependency("library", "1")})
			batch := ipt.parseLogBatch([]*logs.ResourceLogs{securityContextResourceLogs(
				securityContextLogRecord(t, securityContextSBOMSource, body),
			)}, "")
			assert.EqualValues(t, 1, batch.rejected)
		})
	}
}

func TestSecurityContextProcessorCloseClearsState(t *testing.T) {
	ipt := defaultInput()
	body := securityContextInventoryPart(securityContextTestObserved, 0, 2,
		[]any{securityContextDependency("library", "1")})
	ipt.parseLogBatch([]*logs.ResourceLogs{securityContextResourceLogs(
		securityContextLogRecord(t, securityContextSBOMSource, body),
	)}, "")
	require.NotEmpty(t, ipt.securityContext.assemblies)

	ipt.securityContext.close()
	assert.Empty(t, ipt.securityContext.assemblies)
	assert.Empty(t, ipt.securityContext.objects)
	assert.Zero(t, ipt.securityContext.assemblySize)
	assert.Zero(t, ipt.securityContext.objectSize)
}

func TestBeaconPartsFromAdjacentNativeTimesStaySeparate(t *testing.T) {
	ipt := defaultInput()
	const earlier = "2026-10-28T08:00:00.000000001Z"
	const later = "2026-10-28T08:00:00.000000002Z"
	part := func(stamp string, index int) securityContextTestBatch {
		body := securityContextInventoryPart(stamp, index, 2, []any{securityContextDependency(stamp, "1")})
		record := securityContextLogRecord(t, securityContextSBOMSource, body)
		record.ObservedTimeUnixNano = 100
		batch := ipt.parseLogBatch([]*logs.ResourceLogs{securityContextResourceLogs(record)}, "")
		require.Zero(t, batch.rejected)
		return batch
	}
	require.Empty(t, part(earlier, 0).objects)
	require.Empty(t, part(later, 1).objects)
	for _, round := range []struct {
		stamp   string
		missing int
	}{{earlier, 1}, {later, 0}} {
		batch := part(round.stamp, round.missing)
		require.Len(t, batch.objects, 1)
		pt := batch.objects[0]
		require.Equal(t, round.stamp, pt.Time().UTC().Format(time.RFC3339Nano))
		require.Contains(t, pt.Get(securityContextObjectFieldDependencies), round.stamp)
		ipt.securityContext.acknowledgeTestInventory(batch.completedInventories[0])
	}
}
