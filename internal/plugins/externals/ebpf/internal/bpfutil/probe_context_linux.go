// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package bpfutil

import (
	"context"
	"sync/atomic"
)

// Admission belongs to one collector run, including partial initialization.
// Tests and standalone runtimes without an enclosing collector are unaffected.
var probeContext atomic.Pointer[context.Context]

func SetProbeContext(ctx context.Context) func() {
	scoped, cancel := context.WithCancel(ctx)
	probeContext.Store(&scoped)
	// Keep the canceled context published: an in-flight initializer must not
	// fall back to unmanaged attachment after the enclosing run has ended.
	return cancel
}

func probeContextError() error {
	if ctx := probeContext.Load(); ctx != nil {
		return (*ctx).Err()
	}
	return nil
}
