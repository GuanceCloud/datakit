// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package bpfutil

import (
	"context"
	"errors"
	"testing"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/ebpflifecycle"
)

type retryCloser struct {
	calls int
	err   error
}

func (c *retryCloser) Close() error {
	c.calls++
	if c.calls == 1 {
		return c.err
	}
	return nil
}

func TestDetachFailureRetainsOwnershipAndCanRetry(t *testing.T) {
	closeErr := errors.New("temporary detach failure")
	closer := &retryCloser{err: closeErr}
	probe := &attachedProbe{link: closer}
	r := &Runtime{dynamicProbes: map[string]*attachedProbe{"probe": probe}}
	if err := r.Close(); !errors.Is(err, closeErr) {
		t.Fatalf("close lost failure: %v", err)
	}
	if probe.detached || probe.link == nil || len(r.retiredProbes) != 1 {
		t.Fatal("failed detach ownership discarded")
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if !probe.detached || probe.link != nil || len(r.retiredProbes) != 0 || closer.calls != 2 {
		t.Fatalf("retry did not release: %+v %d", probe, closer.calls)
	}
	if err := r.Close(); err != nil || closer.calls != 2 {
		t.Fatal("close not idempotent")
	}
}

func TestHookAdmissionRetriesUnresolvedDetach(t *testing.T) {
	probe := &attachedProbe{link: &retryCloser{err: errors.New("still busy")}}
	r := &Runtime{retiredProbes: map[*attachedProbe]struct{}{probe: {}}}
	err := r.attachHook(HookSpec{}, func(HookSpec) (*attachedProbe, func(), error) {
		t.Fatal("allocated another hook after failed detach")
		return nil, nil, nil
	}, nil, nil)
	if !errors.Is(err, errHookCleanup) {
		t.Fatalf("unresolved cleanup admission: %v", err)
	}
	if err := r.attachHook(HookSpec{}, func(HookSpec) (*attachedProbe, func(), error) {
		return &attachedProbe{}, func() {}, nil
	}, func(*attachedProbe) error { return nil }, detachProbe); err != nil || len(r.retiredProbes) != 0 {
		t.Fatalf("successful retry did not restore hook admission: %v", err)
	}
}

func TestDetachedStaticProbeCannotBeRevived(t *testing.T) {
	probe := &attachedProbe{sectionName: "kprobe/tcp_recvmsg"}
	if err := detachProbe(probe); err != nil {
		t.Fatal(err)
	}
	if err := attachProbe(probe); !errors.Is(err, errHookCanceled) {
		t.Fatalf("late static attach: %v", err)
	}
}

func TestCanceledCollectorRejectsProbeAdmission(t *testing.T) {
	previous := probeContext.Load()
	t.Cleanup(func() { probeContext.Store(previous) })
	ctx, cancel := context.WithCancel(context.Background())
	stop := SetProbeContext(ctx)
	cancel()
	if err := attachProbe(&attachedProbe{sectionName: "kprobe/tcp_recvmsg"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled admission: %v", err)
	}
	stop()
	if err := probeContextError(); !errors.Is(err, context.Canceled) {
		t.Fatal("ended collector reverted to unmanaged attach")
	}
}

func TestEveryTracefsComponentUsesSameProcessIdentity(t *testing.T) {
	owner, err := ebpflifecycle.CurrentOwner()
	if err != nil {
		t.Fatal(err)
	}
	for _, component := range []string{"", "api", TraceFSOwnerPrefix("dknf"), "bash"} {
		prefix, err := probeTraceFSPrefix(component)
		if err != nil {
			t.Fatal(err)
		}
		want := "bpf"
		switch component {
		case "api":
			want = "api"
		case TraceFSOwnerPrefix("dknf"):
			want = "dknf"
		case "bash":
			want = "bash"
		}
		expected, err := owner.Prefix(want)
		if err != nil || prefix != expected {
			t.Fatalf("component %q: %s %s %v", component, prefix, expected, err)
		}
	}
	if _, err := probeTraceFSPrefix("dknf_123_0123456789abcdef"); err == nil {
		t.Fatal("arbitrary owner prefix accepted")
	}
}
