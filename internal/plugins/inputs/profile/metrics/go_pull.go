// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package metrics

import (
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/google/pprof/profile"
)

// GoProfileMetrics creates the existing metrics.json attachment from a profile
// that the pull collector has already parsed, avoiding another object graph in
// the upload worker. Values and units follow ExtractGoMetrics' fallback path.
func GoProfileMetrics(kind string, prof *profile.Profile, duration time.Duration) ([][2]any, error) {
	summary, err := summarizeProfile(prof)
	if err != nil {
		return nil, err
	}
	switch kind {
	case "cpu":
		if duration <= 0 {
			return nil, fmt.Errorf("CPU profile duration must be positive")
		}
		nanos, err := cpuDuration(summary)
		if err != nil {
			return nil, err
		}
		// Exponential notation preserves the floating-point type on JSON readback,
		// including integral CPU ratios such as 0 and 1.
		ratio := json.Number(strconv.FormatFloat(float64(nanos)/float64(duration), 'e', -1, 64))
		return [][2]any{{goMetricsNameMapping[profGoCPUCores], ratio}}, nil
	case "heap":
		objects, size, err := liveHeapValues(summary)
		if err != nil {
			return nil, err
		}
		return [][2]any{
			{goMetricsNameMapping[profGoLifetimeHeapObjects], objects},
			{goMetricsNameMapping[profGoLifetimeHeapBytes], size},
		}, nil
	case "block", "mutex":
		nanos, err := delayNanos(summary)
		if err != nil {
			return nil, err
		}
		name := profGoBlockedTime
		if kind == "mutex" {
			name = profGoMutexDelayTime
		}
		return [][2]any{{goMetricsNameMapping[name], nanos}}, nil
	case "goroutine":
		var count int64
		if value := summary["goroutines"]; value != nil {
			count = value.Value
		}
		return [][2]any{{goMetricsNameMapping[profGoNumGoroutine], count}}, nil
	default:
		return nil, fmt.Errorf("unsupported Go profile type %q", kind)
	}
}
