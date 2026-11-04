// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package container

import (
	"context"
	"sync"
	"sync/atomic"
)

type leaderGate struct {
	mu              sync.Mutex
	electionEnabled bool
	allowed         atomic.Bool
	touched         bool
	requested       bool
	onChange        func(bool)
	ctx             context.Context
	cancel          context.CancelFunc
}

func newLeaderGate() *leaderGate {
	ctx, cancel := context.WithCancel(context.Background())
	g := &leaderGate{requested: true, ctx: ctx, cancel: cancel}
	g.allowed.Store(true)
	return g
}

func (g *leaderGate) ConfigureElection(enabled bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.electionEnabled = enabled
	if !enabled {
		g.allowed.Store(true)
	} else if !g.touched {
		g.allowed.Store(false)
	} else {
		g.allowed.Store(g.requested)
	}
	g.notify()
}

func (g *leaderGate) Pause() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.touched = true
	g.requested = false
	g.allowed.Store(!g.electionEnabled)
	g.notify()
}

func (g *leaderGate) Resume() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.touched = true
	g.requested = true
	g.allowed.Store(true)
	g.notify()
}

func (g *leaderGate) Allowed() bool {
	if g == nil {
		return true
	}
	return g.allowed.Load()
}

// Subscribe delivers the current state too, so election decisions made before
// the Kubernetes collector is constructed cannot be lost.
func (g *leaderGate) Subscribe(onChange func(bool)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.onChange = onChange
	g.notify()
}

// Context is canceled when the current leadership term ends. A subsequent
// resume creates a new context, so it cannot revive work from an old term.
func (g *leaderGate) Context() context.Context {
	if g == nil {
		return context.Background()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.ctx
}

func (g *leaderGate) notify() {
	if !g.allowed.Load() {
		g.cancel()
	} else if g.ctx.Err() != nil {
		g.ctx, g.cancel = context.WithCancel(context.Background())
	}

	if g.onChange != nil {
		g.onChange(g.allowed.Load())
	}
}
