// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package networkmetrics

import (
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCounterSchemaHasUniqueReadableNames(t *testing.T) {
	validName := regexp.MustCompile(`^[a-z][a-z0-9]*(?:_[a-z0-9]+)*$`)
	names, sources := map[string]bool{}, map[string]bool{}
	for _, counter := range Counters() {
		require.Regexp(t, validName, counter.Name)
		require.False(t, names[counter.Name], "duplicate public field: %s", counter.Name)
		require.False(t, sources[counter.Source], "duplicate kernel source: %s", counter.Source)
		require.NotEmpty(t, counter.Description)
		names[counter.Name], sources[counter.Source] = true, true
	}
	_, known := CounterName("Icmp6.FutureCounter")
	require.False(t, known, "kernel changes must not create arbitrary platform fields")
}
