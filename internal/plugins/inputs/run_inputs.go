// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build !datakit_aws_lambda
// +build !datakit_aws_lambda

package inputs

import (
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/usagetrace"
)

func RunInputs(iptInfos map[string][]*InputInfo) error {
	mtx.RLock()
	defer mtx.RUnlock()
	usagetrace.ClearInputNames()
	var utOpts []usagetrace.UsageTraceOption
	replaceInputInstanceMetrics(iptInfos)

	for name, arr := range iptInfos {
		if len(arr) > 1 {
			if _, ok := arr[0].Input.(Singleton); ok {
				arr = arr[:1]
			}
		}

		// For each input, only add once
		utOpts = append(utOpts, usagetrace.WithInputNames(name))

		for _, ii := range arr {
			RunInput(name, ii)
		}
	}

	// Notify datakit usage all the started inputs.
	usagetrace.UpdateTraceOptions(utOpts...)
	return nil
}

// Replace the inventory as one snapshot, including an empty snapshot on reload.
// Keep metric publication separate from collector and usage-trace lifecycles.
func replaceInputInstanceMetrics(iptInfos map[string][]*InputInfo) {
	inputInstanceVec.Reset()
	for name, arr := range iptInfos {
		count := len(arr)
		if count > 1 {
			if _, ok := arr[0].Input.(Singleton); ok {
				count = 1
			}
		}
		inputInstanceVec.WithLabelValues(name).Set(float64(count))
	}
}
