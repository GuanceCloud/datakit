//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package netflow

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type endpointDNSRecord map[string]string

func (r endpointDNSRecord) LookupAddr(ip string) string                      { return r[ip] }
func (r endpointDNSRecord) LookupForConnection(ip, client, ns string) string { return r[ip] }

func TestIncomingServerDomainBelongsToLocalEndpoint(t *testing.T) {
	previous := dnsRecord
	defer func() { dnsRecord = previous }()
	dnsRecord = endpointDNSRecord{"10.23.0.1": "server.example.com", "10.23.0.2": "client.example.com"}
	key := aggKey{sAddr: [4]uint32{0, 0, 0, 0x0100170a}, dAddr: [4]uint32{0, 0, 0, 0x0200170a}, sPort: 4000, dPort: math.MaxUint32, transport: transportTCP, netns: 9, family: "IPv4", direction: DirectionIncoming}
	for _, bound := range []bool{false, true} {
		value := aggValue{count: 1, bytesRead: 100, dnsBound: bound, dnsDomain: "original-server.example.com"}
		pt, err := kv2point(&key, &value, time.Now(), nil, nil)
		require.NoError(t, err)
		expected := "server.example.com"
		if bound {
			expected = "original-server.example.com"
		}
		require.Equal(t, "10.23.0.1", pt.Get("server_ip"))
		require.Equal(t, "client.example.com", pt.Get("dst_domain"), "raw remote endpoint semantics are preserved")
		require.Equal(t, expected, pt.Get("server_domain"))
	}
	dnsRecord = endpointDNSRecord{"10.23.0.2": "client.example.com"}
	pt, err := kv2point(&key, &aggValue{count: 1}, time.Now(), nil, nil)
	require.NoError(t, err)
	require.Empty(t, pt.Get("server_domain"), "a client name cannot stand in for an unknown server name")
}

func TestDNSBindingFollowsProvenServerSide(t *testing.T) {
	previous := dnsRecord
	defer func() { dnsRecord = previous }()
	dnsRecord = endpointDNSRecord{"10.23.0.1": "local.example.com", "10.23.0.2": "remote.example.com"}
	core := newFlowCore(16)
	key, info := testFlow(10, 100, 4000, 40000)
	info.listenerRole = true
	raw := flowSnapshot{Stats: ConnectionStatsC{direction: ConnDirectionUnknown, sent_bytes: 100}}
	require.NoError(t, core.observe(&core.state, key, raw, info, false))
	require.Equal(t, "local.example.com", core.state.Flows[key].Info.dnsDomain)
	info.listenerRole = false
	raw.Stats.direction = ConnDirectionOutgoing
	require.NoError(t, core.observe(&core.state, key, raw, info, false))
	require.Equal(t, "remote.example.com", core.state.Flows[key].Info.dnsDomain, "role refinement must not keep the other endpoint's name")
}

func TestIncomingDomainMappingRequiresServerEvidence(t *testing.T) {
	tags, _ := AddClientServerInf(map[string]string{"direction": DirectionIncoming, "dst_domain": "client.example.com"}, nil)
	require.Empty(t, tags["server_domain"])
	tags, _ = AddClientServerInf(map[string]string{"direction": DirectionIncoming, "dst_domain": "client.example.com", "server_domain": "server.example.com"}, nil)
	require.Equal(t, "server.example.com", tags["server_domain"])
}
