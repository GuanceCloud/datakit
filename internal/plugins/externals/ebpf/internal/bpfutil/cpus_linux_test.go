// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package bpfutil

import "testing"

func TestCPUArraySizeIncludesSparseAndOfflineSlots(t *testing.T) {
	for _, tc := range []struct {
		spec string
		size int
	}{{"0-3\n", 4}, {"0,2,8-11", 12}, {"0", 1}} {
		got, err := cpuArraySize(tc.spec)
		if err != nil || got != tc.size {
			t.Fatalf("%q: size=%d err=%v", tc.spec, got, err)
		}
	}
	for _, spec := range []string{"", "-1", "4-2", "0-1-2", "65536", "0,"} {
		if _, err := cpuArraySize(spec); err == nil {
			t.Fatalf("accepted invalid CPU set %q", spec)
		}
	}
}
