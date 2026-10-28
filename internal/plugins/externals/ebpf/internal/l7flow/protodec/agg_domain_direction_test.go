// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package protodec

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netflow"
)

func TestIncomingHTTPHostRemainsServerDomain(t *testing.T) {
	key := aggKey{saddr: [4]uint32{0, 0, 0, 0x0100170a}, daddr: [4]uint32{0, 0, 0, 0x0200170a}, sport: 443, dport: math.MaxUint32, tcp: true, family: "IPv4", direction: netflow.DirectionIncoming, dstDomain: "api.example.com"}
	pt, err := kv2point(&key, &aggValue{count: 1}, time.Now(), nil, nil)
	require.NoError(t, err)
	require.Equal(t, "10.23.0.1", pt.Get("server_ip"))
	require.Equal(t, "api.example.com", pt.Get("server_domain"))
}
