// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package postgresql

import "time"

// These pg_stat_database counters correspond to Datadog's rate metrics in
// COMMON_METRICS and NEWER_92_METRICS. Keep the raw counters alongside the rates.
var databaseRateFields = [...]string{
	"xact_commit", "xact_rollback", "blks_read", "blks_hit",
	"tup_returned", "tup_fetched", "tup_inserted", "tup_updated", "tup_deleted",
	"deadlocks", "temp_bytes", "temp_files",
}

type databaseRateSample struct {
	time  time.Time
	value int64
}

func addDatabaseRates(columns map[string]*interface{}, previous map[string]databaseRateSample, now time.Time) map[string]databaseRateSample {
	current := make(map[string]databaseRateSample, len(databaseRateFields))
	// Missing fields keep their last valid value and sample time. Copy the
	// baseline so a failed query cannot partially update the cache.
	for field, sample := range previous {
		current[field] = sample
	}
	for _, field := range databaseRateFields {
		v := columns[field]
		if v == nil {
			continue
		}
		// pgx decodes these bigint counters as int64. Subtract before converting
		// to float64 so small increments above 2^53 remain visible.
		value, ok := (*v).(int64)
		if !ok || value < 0 {
			continue
		}
		current[field] = databaseRateSample{time: now, value: value}
		old, exists := previous[field]
		elapsed := now.Sub(old.time).Seconds()
		if !exists || elapsed <= 0 || value < old.value {
			continue
		}
		var rate interface{} = float64(value-old.value) / elapsed
		columns[field+"_rate"] = &rate
	}
	return current
}
