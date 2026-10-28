//go:build linux
// +build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package conntrack

import (
	"encoding/binary"
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cilium/ebpf"
	"golang.org/x/sys/unix"
)

type natDebugMaps struct{ peers, failures *ebpf.Map }

var debugMaps natDebugMaps

type natDiagnosticOwner struct {
	PacketAlias     bool   `json:"packet_alias,omitempty"`
	PacketSource    string `json:"packet_source_ip,omitempty"`
	PacketPort      uint16 `json:"packet_source_port,omitempty"`
	SourceNS        uint32 `json:"source_netns"`
	NatNS           uint32 `json:"nat_netns"`
	Source          string `json:"source_ip"`
	Destination     string `json:"destination_ip"`
	SourcePort      uint16 `json:"source_port"`
	DestinationPort uint16 `json:"destination_port"`
	Backend         string `json:"backend_ip"`
	BackendPort     uint16 `json:"backend_port"`
	Protocol        uint8  `json:"protocol"`
	Ingress         string `json:"ingress"`
	Invalid         uint16 `json:"invalid"`
	FirstSeen       uint64 `json:"first_seen_monotonic_ns"`
	LastSeen        uint64 `json:"last_seen_monotonic_ns"`
	Members         uint64 `json:"tuple_members"`
}
type natDiagnosticPeer struct {
	Device   string `json:"device"`
	NatNS    uint32 `json:"nat_netns"`
	SocketNS uint32 `json:"socket_netns"`
}
type natDiagnosticSnapshot struct {
	Available bool                 `json:"available"`
	Partial   bool                 `json:"partial"`
	Owners    []natDiagnosticOwner `json:"owners"`
	Peers     []natDiagnosticPeer  `json:"peers"`
	Failures  [3]uint64            `json:"map_admission_failures"`
}

func diagnosticIP(ip [4]uint32, family uint16) string {
	raw := make(net.IP, 16)
	for i, word := range ip {
		binary.LittleEndian.PutUint32(raw[4*i:], word)
	}
	if family == unix.AF_INET {
		return raw[12:].String()
	}
	return raw.String()
}

// Snapshot collection is local, bounded and never includes kernel pointers.
func natSnapshot(limit int, port uint16) natDiagnosticSnapshot {
	tupleMapMu.RLock()
	maps, aux := sharedMaps, debugMaps
	tupleMapMu.RUnlock()
	owners, ok := maps.owners.(*ebpf.Map)
	if !ok || owners == nil {
		return natDiagnosticSnapshot{}
	}
	result := natDiagnosticSnapshot{Available: true}
	deadline := time.Now().Add(50 * time.Millisecond)
	var owner uint64
	var record natRecord
	iter := owners.Iterate()
	visited := 0
	for iter.Next(&owner, &record) {
		visited++
		if visited > int(owners.MaxEntries()) || time.Now().After(deadline) {
			result.Partial = true
			break
		}
		if port != 0 && record.Origin.DstPort != port {
			continue
		}
		stable, ok := readStableOwner(owners, owner)
		if !ok {
			result.Partial = true
			continue
		}
		var revision natRevision
		key := ownerKey(stable)
		if err := maps.revisions.Lookup(&key, &revision); err != nil {
			result.Partial = true
		}
		packetSource := ""
		if stable.Kind == 1 {
			packetSource = diagnosticIP(stable.PacketSource, stable.Origin.Family)
		}
		result.Owners = append(result.Owners, natDiagnosticOwner{PacketAlias: stable.Kind == 1, PacketSource: packetSource, PacketPort: stable.PacketPort, SourceNS: stable.SourceNS, NatNS: stable.Origin.NetNS,
			Source: diagnosticIP(stable.Origin.SrcIP, stable.Origin.Family), Destination: diagnosticIP(stable.Origin.DstIP, stable.Origin.Family),
			SourcePort: stable.Origin.SrcPort, DestinationPort: stable.Origin.DstPort, Backend: diagnosticIP(stable.Target, stable.Origin.Family), BackendPort: stable.Port,
			Protocol: stable.Origin.Protocol, Ingress: strings.TrimRight(string(stable.Ingress[:]), "\x00"), Invalid: stable.Invalid,
			FirstSeen: stable.FirstSeen, LastSeen: stable.LastSeen, Members: revision.Members})
		if len(result.Owners) >= limit {
			result.Partial = true
			break
		}
	}
	if iter.Err() != nil {
		result.Partial = true
	}
	if aux.peers != nil {
		var name [16]byte
		var peer natPeer
		iter := aux.peers.Iterate()
		for iter.Next(&name, &peer) {
			result.Peers = append(result.Peers, natDiagnosticPeer{strings.TrimRight(string(name[:]), "\x00"), peer.NatNS, peer.SocketNS})
			if len(result.Peers) >= limit {
				result.Partial = true
				break
			}
		}
		if iter.Err() != nil {
			result.Partial = true
		}
	}
	if aux.failures != nil {
		for key := uint32(0); key < 3; key++ {
			if aux.failures.Lookup(&key, &result.Failures[key]) != nil {
				result.Partial = true
			}
		}
	}
	return result
}
func ServeDiagnostics(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	limit := 32
	if raw := r.URL.Query().Get("limit"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > 128 {
			http.Error(w, "limit must be within 1..128", http.StatusBadRequest)
			return
		}
		limit = value
	}
	var port uint64
	if raw := r.URL.Query().Get("port"); raw != "" {
		value, err := strconv.ParseUint(raw, 10, 16)
		if err != nil {
			http.Error(w, "invalid port", http.StatusBadRequest)
			return
		}
		port = value
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(natSnapshot(limit, uint16(port))); err != nil {
		log.Debugf("write NAT diagnostics: %v", err)
	}
}
