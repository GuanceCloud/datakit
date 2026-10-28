//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l4log

import (
	"context"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netrole"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/procwatch"
)

func TestListenerSchedulerRefreshesHealthyNamespaceDuringSlowInitialScan(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var listeners netrole.Listeners
	namespaces := make([]procwatch.NetworkNamespace, 481)
	for i := range namespaces {
		namespaces[i].ID = uint32(i + 1)
	}
	var healthy, slow, active, peak atomic.Int32
	refreshed := make(chan struct{}, 1)
	read := func(state *listenerRefresh) ([]*tcpPortInf, error) {
		concurrent := active.Add(1)
		defer active.Add(-1)
		for old := peak.Load(); old < concurrent && !peak.CompareAndSwap(old, concurrent); old = peak.Load() {
		}
		if state.namespace.ID == 1 {
			if healthy.Add(1) == 8 {
				refreshed <- struct{}{}
			}
			return []*tcpPortInf{{IP: "0.0.0.0", Port: 45000}}, nil
		}
		slow.Add(1)
		select {
		case <-time.After(5 * time.Millisecond):
		case <-ctx.Done():
		}
		return nil, nil
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		runListenerMonitor(ctx, &listeners, 8*time.Millisecond, func() ([]procwatch.NetworkNamespace, error) { return namespaces, nil }, read)
	}()
	select {
	case <-refreshed:
	case <-time.After(3 * time.Second):
		t.Fatal("healthy refresh was held behind the initial scan")
	}
	if got := slow.Load(); got >= 480 {
		t.Fatalf("healthy refresh waited for every slow namespace: %d", got)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("listener workers failed to stop")
	}
	if peak.Load() > 4 {
		t.Fatalf("worker concurrency grew to %d", peak.Load())
	}
	if !listeners.Match(1, netip.MustParseAddr("10.23.0.1"), 45000) {
		t.Fatal("healthy namespace lost listener evidence")
	}
	t.Logf("healthy_refreshes=%d slow_initial_reads=%d peak_workers=%d", healthy.Load(), slow.Load(), peak.Load())
}

func TestBlockedNamespaceDiscoveryDoesNotBlockListenerRefresh(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var index netrole.Listeners
	var discoveries, reads atomic.Int32
	blocked := make(chan struct{})
	refreshed := make(chan struct{}, 1)
	discover := func() ([]procwatch.NetworkNamespace, error) {
		n := discoveries.Add(1)
		if n == 1 {
			return []procwatch.NetworkNamespace{{ID: 1}}, nil
		}
		if n == 2 {
			close(blocked)
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	read := func(*listenerRefresh) ([]*tcpPortInf, error) {
		if reads.Add(1) == 8 {
			refreshed <- struct{}{}
		}
		return nil, nil
	}
	done := make(chan struct{})
	go func() { defer close(done); runListenerMonitor(ctx, &index, 5*time.Millisecond, discover, read) }()
	select {
	case <-blocked:
	case <-time.After(time.Second):
		t.Fatal("inventory fixture did not block")
	}
	select {
	case <-refreshed:
	case <-time.After(time.Second):
		t.Fatal("inventory refresh blocked listener renewal")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("workers retained after stop")
	}
}

func TestRemovedNamespaceCannotBeRepublishedByLateListenerRead(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var index netrole.Listeners
	var discoveries atomic.Int32
	started, release, removed := make(chan struct{}), make(chan struct{}), make(chan struct{})
	discover := func() ([]procwatch.NetworkNamespace, error) {
		n := discoveries.Add(1)
		if n == 1 {
			return []procwatch.NetworkNamespace{{ID: 1}}, nil
		}
		if n == 2 {
			<-started
		}
		if n == 3 {
			close(removed)
		}
		return nil, nil
	}
	read := func(*listenerRefresh) ([]*tcpPortInf, error) {
		close(started)
		select {
		case <-release:
		case <-ctx.Done():
		}
		return []*tcpPortInf{{IP: "0.0.0.0", Port: 45000}}, nil
	}
	done := make(chan struct{})
	go func() { defer close(done); runListenerMonitor(ctx, &index, 5*time.Millisecond, discover, read) }()
	select {
	case <-removed:
	case <-time.After(time.Second):
		t.Fatal("namespace removal did not reach scheduler")
	}
	close(release)
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("listener monitor did not stop")
	}
	if index.Match(1, netip.MustParseAddr("10.23.0.1"), 45000) {
		t.Fatal("in-flight result resurrected a removed namespace")
	}
}

func BenchmarkListenerSchedulingThousandNamespaces(b *testing.B) {
	states := make(map[uint32]*scheduledListener, 1000)
	now := time.Now()
	for id := uint32(1); id <= 1000; id++ {
		states[id] = &scheduledListener{listenerRefresh: listenerRefresh{namespace: procwatch.NetworkNamespace{ID: id}}, next: now, ready: id%2 == 0}
	}
	b.ReportAllocs()
	for b.Loop() {
		next, _ := nextListenerRefresh(states, now)
		if next == nil {
			b.Fatal("missing due namespace")
		}
	}
}
