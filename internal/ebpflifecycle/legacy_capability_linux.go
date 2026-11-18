// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package ebpflifecycle

import (
	"regexp"
	"strconv"
	"strings"
)

// Reference checks and both unregister error paths were fixed in upstream
// 3.10.10 and are present in the standard EL7 GA kernel (3.10.0-123). Track
// these patch lineages instead of every build ID. This assumes the kernel
// retains its lineage's fixes; it is not a behavioral proof for custom forks.
// A destructive perf-reference self-test is unsafe on unpatched kernels.
func bulkLegacyKernelSupported(release string) bool {
	version, suffix, _ := strings.Cut(release, "-")
	parts := strings.Split(strings.TrimSuffix(version, "+"), ".")
	if len(parts) < 3 || len(parts) > 4 || strings.HasPrefix(suffix, "rc") || strings.HasPrefix(suffix, "next") {
		return false
	}
	var numbers [4]uint64
	for i, part := range parts {
		number, err := strconv.ParseUint(part, 10, 32)
		if err != nil {
			return false
		}
		numbers[i] = number
	}
	major, minor, patch := numbers[0], numbers[1], numbers[2]
	if major > 3 || major == 3 && (minor > 10 || minor == 10 && patch >= 10) {
		return true
	}
	if len(parts) != 3 || major != 3 || minor != 10 || patch != 0 {
		return false
	}
	matched, err := regexp.MatchString(`^[1-9][0-9]*(\.[0-9]+)*\.el7(_[0-9]+)?\.x86_64$`, suffix)
	if err != nil || !matched {
		return false
	}
	build, _, _ := strings.Cut(suffix, ".")
	number, err := strconv.ParseUint(build, 10, 32)
	return err == nil && number >= 123
}
