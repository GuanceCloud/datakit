//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l4log

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPacketStatisticsWrapKeepsLossVisible(t *testing.T) {
	previous := tpacketStatsSnapshot{packets: 0xfffffffe, drops: 0xffffffff, freezes: 0xfffffffd}
	delta := tpacketStatsDelta(&previous, 3, 2, 1)
	require.Equal(t, tpacketStatsSnapshot{packets: 5, drops: 3, freezes: 4}, delta)
	require.Equal(t, tpacketStatsSnapshot{}, tpacketStatsDelta(&previous, 3, 2, 1))
}
