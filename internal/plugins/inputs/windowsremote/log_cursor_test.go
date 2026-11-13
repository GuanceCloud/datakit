// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package windowsremote

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/windowsremote/wmi"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/windowsremote/wmi/class"
)

func TestLogCursorRetriesUnacknowledgedWindow(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 10, 0, 0, time.UTC)
	cursor := logCursor{}
	var windows [][2]time.Time
	query := func(from, until time.Time, _, _ uint64) ([]class.Win32_NTLogEvent, error) {
		windows = append(windows, [2]time.Time{from, until})
		return []class.Win32_NTLogEvent{{Message: "event", TimeGenerated: from}}, nil
	}
	failure := errors.New("feed failed")
	require.ErrorIs(t, cursor.collect(now, query, func([]*point.Point) error { return failure }, nil), failure)
	require.Equal(t, now.Add(-time.Minute), cursor.since)
	require.NoError(t, cursor.collect(now, query, func([]*point.Point) error { return nil }, nil))
	require.Equal(t, windows[0], windows[1])
	require.Equal(t, now, cursor.since)
	// An event generated during the previous query belongs to the next closed window.
	require.NoError(t, cursor.collect(now.Add(time.Minute), query, func([]*point.Point) error { return nil }, nil))
	require.Equal(t, now, windows[2][0])
}

func TestLogCursorBoundsBacklogAndSplitsLargeWindows(t *testing.T) {
	now := time.Date(2026, 1, 1, 1, 0, 0, 0, time.UTC)
	from := now.Add(-time.Hour)
	cursor := logCursor{since: from}
	calls := 0
	require.NoError(t, cursor.collect(now, func(start, end time.Time, _, _ uint64) ([]class.Win32_NTLogEvent, error) {
		calls++
		if end.Sub(start) > 15*time.Second {
			return nil, wmi.ErrResultLimit
		}
		return nil, nil
	}, nil, nil))
	require.Equal(t, from.Add(150*time.Second), cursor.since)
	require.Equal(t, 30, calls)
	saved := cursor.since
	require.ErrorIs(t, cursor.collect(now, func(time.Time, time.Time, uint64, uint64) ([]class.Win32_NTLogEvent, error) {
		return nil, wmi.ErrResultLimit
	}, nil, nil), wmi.ErrResultLimit)
	require.Equal(t, saved, cursor.since)
}

func TestLogCursorPagesSingleSecondBurst(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 1, 0, time.UTC)
	cursor := logCursor{since: now.Add(-time.Second)}
	acknowledged := 0
	query := func(from, until time.Time, first, last uint64) ([]class.Win32_NTLogEvent, error) {
		end := min(last, 5000)
		if first >= end {
			return nil, nil
		}
		if end-first > 4096 {
			return nil, wmi.ErrResultLimit
		}
		events := make([]class.Win32_NTLogEvent, end-first)
		for i := range events {
			events[i] = class.Win32_NTLogEvent{RecordNumber: uint32(first) + uint32(i), TimeGenerated: from}
		}
		return events, nil
	}
	feed := func(pts []*point.Point) error { acknowledged += len(pts); return nil }
	require.NoError(t, cursor.collect(now, query, feed, nil))
	require.Equal(t, 5000, acknowledged)
	require.Equal(t, now, cursor.since)
}

func TestLogPaginationRetriesFailedBatch(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 1, 0, time.UTC)
	cursor := logCursor{since: now.Add(-time.Second)}
	query := func(from, until time.Time, first, last uint64) ([]class.Win32_NTLogEvent, error) {
		end := min(last, 5000)
		if first >= end {
			return nil, nil
		}
		if end-first > 4096 {
			return nil, wmi.ErrResultLimit
		}
		events := make([]class.Win32_NTLogEvent, end-first)
		for i := range events {
			events[i].RecordNumber = uint32(first) + uint32(i)
		}
		return events, nil
	}
	calls, accepted := 0, 0
	feedErr := errors.New("queue full")
	require.ErrorIs(t, cursor.collect(now, query, func(pts []*point.Point) error {
		calls++
		if calls == 2 {
			return feedErr
		}
		accepted += len(pts)
		return nil
	}, nil), feedErr)
	require.EqualValues(t, accepted, cursor.nextRecord)
	require.NoError(t, cursor.collect(now, query, func(pts []*point.Point) error { accepted += len(pts); return nil }, nil))
	require.Equal(t, 5000, accepted)
	require.Equal(t, now, cursor.since)
}

// Measure batching and point conversion with generated events; no remote host or upload is involved.
func BenchmarkWMIEventLogBatch(b *testing.B) {
	const batchSize = 1000
	now := time.Now().Truncate(time.Second)
	events := make([]class.Win32_NTLogEvent, batchSize)
	message := strings.Repeat("event log payload ", 16)
	for i := range events {
		events[i] = class.Win32_NTLogEvent{
			ComputerName: "SERVER", Logfile: "Application", SourceName: "benchmark",
			RecordNumber: uint32(i), EventType: 3, TimeGenerated: now.Add(-time.Second), Message: message,
		}
	}
	query := func(time.Time, time.Time, uint64, uint64) ([]class.Win32_NTLogEvent, error) { return events, nil }
	accepted := 0
	feed := func(pts []*point.Point) error { accepted += len(pts); return nil }
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		cursor := logCursor{since: now.Add(-time.Minute)}
		if err := cursor.collect(now, query, feed, nil); err != nil {
			b.Fatal(err)
		}
		if !cursor.since.Equal(now) {
			b.Fatal("cursor did not advance")
		}
	}
	b.StopTimer()
	require.Equal(b, b.N*batchSize, accepted)
	b.ReportMetric(float64(accepted)/b.Elapsed().Seconds(), "events/s")
}
