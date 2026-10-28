// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package netrole

import (
	"net/netip"
	"sync"
	"testing"
	"time"
)

func TestListenersIsolationFamiliesAndExpiration(t *testing.T) {
	var listeners Listeners
	rows := []*TCPListener{
		{IP: "0.0.0.0", Port: 45000},
		{IP: "::", Port: 45001, V6: true},
		{IP: "::", Port: 45002},
		{IP: "10.1.1.2", Port: 45003},
	}
	now := time.Now()
	if !listeners.Update(1, rows, now) {
		t.Fatal("initial snapshot not published")
	}
	for _, tc := range []struct {
		ns   uint32
		ip   string
		port uint32
		want bool
	}{
		{1, "10.1.1.2", 45000, true}, {1, "2001:db8::1", 45000, false},
		{1, "2001:db8::1", 45001, true}, {1, "10.1.1.2", 45001, false},
		{1, "2001:db8::1", 45002, true}, {1, "10.1.1.2", 45002, true},
		{1, "10.1.1.2", 45003, true}, {1, "10.1.1.3", 45003, false},
		{2, "10.1.1.2", 45000, false}, {1, "10.1.1.2", 51000, false},
	} {
		if got := listeners.Match(tc.ns, netip.MustParseAddr(tc.ip), tc.port); got != tc.want {
			t.Fatalf("%+v got %t", tc, got)
		}
	}
	if listeners.Update(1, []*TCPListener{rows[3], rows[2], rows[1], rows[0]}, now.Add(-time.Minute)) {
		t.Fatal("row order rebuilt snapshot")
	}
	if listeners.Match(1, netip.MustParseAddr("10.1.1.2"), 45000) {
		t.Fatal("expired snapshot used")
	}
	if listeners.Update(1, rows, time.Now()) {
		t.Fatal("same content not reused")
	}
	if !listeners.Match(1, netip.MustParseAddr("10.1.1.2"), 45000) {
		t.Fatal("same content failed to refresh")
	}
	listeners.Update(1, nil, time.Now())
	if listeners.Match(1, netip.MustParseAddr("10.1.1.2"), 45000) {
		t.Fatal("removed listener remained active")
	}
	listeners.Update(1, rows, time.Now())
	listeners.Retain(map[uint32]struct{}{2: {}})
	if listeners.Match(1, netip.MustParseAddr("10.1.1.2"), 45000) {
		t.Fatal("departed namespace retained")
	}
}

func TestListenersConcurrentRefreshAndRead(t *testing.T) {
	var listeners Listeners
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				listeners.Update(1, []*TCPListener{{IP: "::", Port: 45000}}, time.Now())
				listeners.Match(1, netip.MustParseAddr("10.1.1.2"), 45000)
				listeners.Retain(map[uint32]struct{}{1: {}})
			}
		}()
	}
	wg.Wait()
}

func BenchmarkListenerMatch(b *testing.B) {
	var listeners Listeners
	listeners.Update(1, []*TCPListener{{IP: "0.0.0.0", Port: 45000}}, time.Now())
	addr := netip.MustParseAddr("10.1.1.2")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if !listeners.Match(1, addr, 45000) {
			b.Fatal("missing listener")
		}
	}
}
