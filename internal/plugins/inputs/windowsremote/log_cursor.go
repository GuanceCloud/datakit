// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package windowsremote

import (
	"errors"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/windowsremote/wmi"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/windowsremote/wmi/class"
)

type logCursor struct {
	since      time.Time
	until      time.Time
	nextRecord uint64
}

const recordNumberEnd = uint64(1) << 32

// Commit each bounded batch only after Feed succeeds. No point survives Feed.
func (cursor *logCursor) collect(now time.Time, query func(time.Time, time.Time, uint64, uint64) ([]class.Win32_NTLogEvent, error), feed func([]*point.Point) error, tags map[string]string) error {
	until := now.Truncate(time.Second)
	if cursor.since.IsZero() {
		cursor.since = until.Add(-time.Minute)
	}
	for batch := 0; batch < 10 && cursor.since.Before(until); batch++ {
		if cursor.until.IsZero() {
			cursor.until = cursor.since.Add(time.Minute)
			if cursor.until.After(until) {
				cursor.until = until
			}
		}
		upper := recordNumberEnd
		var events []class.Win32_NTLogEvent
		for {
			var err error
			events, err = query(cursor.since, cursor.until, cursor.nextRecord, upper)
			if errors.Is(err, wmi.ErrResultLimit) {
				if cursor.nextRecord == 0 && cursor.until.Sub(cursor.since) > time.Second {
					cursor.until = cursor.since.Add((cursor.until.Sub(cursor.since) / 2).Truncate(time.Second))
					continue
				}
				if upper-cursor.nextRecord > 1 {
					upper = cursor.nextRecord + (upper-cursor.nextRecord)/2
					continue
				}
			}
			if err != nil {
				return err
			}
			break
		}
		if len(events) > 0 {
			pts := make([]*point.Point, 0, len(events))
			for _, event := range events {
				pts = append(pts, event.ToPoint(tags))
			}
			if err := feed(pts); err != nil {
				return err
			}
		}
		if upper == recordNumberEnd {
			cursor.since, cursor.until, cursor.nextRecord = cursor.until, time.Time{}, 0
		} else {
			cursor.nextRecord = upper
		}
	}
	return nil
}
