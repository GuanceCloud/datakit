//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package netflow

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/procwatch"
)

func TestSocketFailureUsesGenerationMetadataBeforeComm(t *testing.T) {
	tracer, key, _, name := flowMetadataFixture(t)
	value := failedConnectC{Start: key.Birth, Actor: key.Conn.pid}
	copy(value.Cmd[:], "event-comm")
	info := ConnectionInfo{Pid: key.Conn.pid}
	tracer.enrichSocketFailure(&info, value)
	require.Equal(t, name, info.ProcessName)

	// An event predating this process generation must not acquire its name.
	value.Start = 1
	info = ConnectionInfo{Pid: key.Conn.pid}
	tracer.enrichSocketFailure(&info, value)
	require.Equal(t, "event-comm", info.ProcessName)
	require.Empty(t, info.ServiceName)
}

func TestSocketFailureCommRequiresMatchingActor(t *testing.T) {
	tracer := NewNetFlowTracer(nil)
	for _, tc := range []struct {
		name       string
		pid, actor uint32
		comm, want string
	}{
		{"short-lived caller", 10, 10, "gone-process", "gone-process"},
		{"different UDP owner", 10, 11, "other-process", ""},
		{"unknown owner", 0, 0, "other-process", ""},
		{"comm unavailable", 10, 10, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := ConnectionInfo{Pid: tc.pid}
			value := failedConnectC{Actor: tc.actor}
			copy(value.Cmd[:], tc.comm)
			tracer.enrichSocketFailure(&info, value)
			require.Equal(t, tc.want, info.ProcessName)
			require.Empty(t, info.ServiceName)
		})
	}
}

func TestSocketFailureCacheMissSchedulesExistingResolver(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tracer := NewNetFlowTracer(nil)
	tracer.catalog = procwatch.NewCatalog(ctx, procwatch.WithSelfPID(-1))
	pid := uint32(os.Getpid())
	_, ok := tracer.catalog.Lookup(int(pid))
	require.False(t, ok)
	value := failedConnectC{Start: monotonicNS(), Actor: pid}
	copy(value.Cmd[:], "event-comm")
	info := ConnectionInfo{Pid: pid}
	tracer.enrichSocketFailure(&info, value)
	require.Equal(t, "event-comm", info.ProcessName)
	require.Eventually(t, func() bool {
		_, ok := tracer.catalog.LookupBorn(int(pid), value.Start)
		return ok
	}, 3*time.Second, time.Millisecond)
}
