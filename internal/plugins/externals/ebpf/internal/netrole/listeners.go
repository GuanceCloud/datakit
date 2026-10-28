// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package netrole

import (
	"net/netip"
	"sync"
	"time"
)

// Source orders evidence without assigning a guessed numeric confidence.
type Source uint8

const (
	Unknown Source = iota
	Listener
	Protocol
	Observed
)

// TCPListener is a listening endpoint, not an established socket or a PID.
type TCPListener struct {
	V6   bool // IPV6_V6ONLY, not the endpoint address family.
	IP   string
	Port int
	St   string
}

type endpoint struct {
	addr netip.Addr
	port uint16
}
type listenerSnapshot struct {
	at        time.Time
	endpoints map[endpoint]struct{}
}

// Listeners stores one complete snapshot per network namespace. Failed refreshes
// do not publish partial or empty tables; old evidence expires naturally.
type Listeners struct {
	mu         sync.RWMutex
	namespaces map[uint32]listenerSnapshot
}

var TCP Listeners

const ListenerTTL = 30 * time.Second

func (l *Listeners) Update(ns uint32, rows []*TCPListener, now time.Time) bool {
	endpoints := make(map[endpoint]struct{}, len(rows))
	for _, row := range rows {
		if row == nil || row.Port <= 0 || row.Port > 65535 || (row.St != "" && row.St != "0A") {
			continue
		}
		addr, err := netip.ParseAddr(row.IP)
		if err != nil {
			continue
		}
		addr = addr.Unmap()
		endpoints[endpoint{addr, uint16(row.Port)}] = struct{}{}
		if addr == netip.IPv6Unspecified() && !row.V6 {
			endpoints[endpoint{netip.IPv4Unspecified(), uint16(row.Port)}] = struct{}{}
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.namespaces == nil {
		l.namespaces = make(map[uint32]listenerSnapshot)
	}
	old, exists := l.namespaces[ns]
	same := exists && len(old.endpoints) == len(endpoints)
	if same {
		for key := range endpoints {
			if _, ok := old.endpoints[key]; !ok {
				same = false
				break
			}
		}
	}
	if same {
		old.at = now
		l.namespaces[ns] = old
		return false
	}
	l.namespaces[ns] = listenerSnapshot{now, endpoints}
	return true
}

// Match supplies positive local listener evidence only. A missing listener never
// proves a client role. Callers must establish the local namespace and endpoint.
func (l *Listeners) Match(ns uint32, addr netip.Addr, port uint32) bool {
	if !addr.IsValid() || port == 0 || port > 65535 {
		return false
	}
	addr = addr.Unmap()
	l.mu.RLock()
	defer l.mu.RUnlock()
	s, ok := l.namespaces[ns]
	if !ok || time.Since(s.at) > ListenerTTL {
		return false
	}
	if _, ok := s.endpoints[endpoint{addr, uint16(port)}]; ok {
		return true
	}
	wildcard := netip.IPv6Unspecified()
	if addr.Is4() {
		wildcard = netip.IPv4Unspecified()
	}
	_, ok = s.endpoints[endpoint{wildcard, uint16(port)}]
	return ok
}

// Retain removes departed namespaces, including their listeners, in one pass.
func (l *Listeners) Retain(active map[uint32]struct{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for ns := range l.namespaces {
		if _, ok := active[ns]; !ok {
			delete(l.namespaces, ns)
		}
	}
}
