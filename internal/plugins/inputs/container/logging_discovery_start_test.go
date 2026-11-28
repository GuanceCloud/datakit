// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package container

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/container/runtime"
)

// startEventRuntime is a runtime with no containers that can report container
// starts, like dockerClient.WatchContainerStarts.
type startEventRuntime struct {
	lists  atomic.Int32
	starts chan struct{}
}

func (r *startEventRuntime) ListContainers() ([]*runtime.Container, error) {
	r.lists.Add(1)
	return nil, nil
}

func (r *startEventRuntime) ContainerStatus(string) (*runtime.ContainerStatus, error) {
	return &runtime.ContainerStatus{}, nil
}

func (r *startEventRuntime) ContainerTop(string) (*runtime.ContainerTop, error) {
	return &runtime.ContainerTop{}, nil
}

func (r *startEventRuntime) Version() (*runtime.VersionInfo, error) {
	return &runtime.VersionInfo{}, nil
}

func (r *startEventRuntime) WatchContainerStarts(ctx context.Context) <-chan struct{} {
	out := make(chan struct{}, 1)
	go func() {
		defer close(out)
		for {
			select {
			case <-ctx.Done():
				return
			case <-r.starts:
				select {
				case out <- struct{}{}:
				default:
				}
			}
		}
	}()
	return out
}

// TestContainerStartTriggersLoggingScan: on plain docker there are no pod
// events, so a container that starts between two periodic scans used to wait
// for the next logging_search_interval tick (60 s by default). A busy container
// rotates its log several times in that window and the rotated files are never
// read. A container start reported by the runtime must trigger a scan at once.
func TestContainerStartTriggersLoggingScan(t *testing.T) {
	// Buffered, so the send below succeeds even when nothing watches starts and
	// the test fails at the scan assertion, not at the send.
	rt := &startEventRuntime{starts: make(chan struct{}, 1)}
	coordinator := newContainerLogCoordinator(&loggingDefaults{})

	ipt := newInput()
	ipt.LoggingSearchInterval = time.Minute

	logFilter, err := createLogFilter(ipt)
	require.NoError(t, err)

	c := &containerCollector{
		ipt:                  ipt,
		runtime:              rt,
		enableCollectLogging: true,
		logFilter:            logFilter,
		logCoordinator:       coordinator,
		loggingScanCh:        coordinator.registerLoggingScanSignal(),
	}

	go c.runLoggingDiscovery()

	require.Eventually(t, func() bool { return rt.lists.Load() == 1 }, 2*time.Second, 10*time.Millisecond,
		"initial scan")

	rt.starts <- struct{}{}

	require.Eventually(t, func() bool { return rt.lists.Load() >= 2 }, 3*time.Second, 10*time.Millisecond,
		"a container start must trigger a logging scan before the %s ticker", ipt.LoggingSearchInterval)
}

// TestContainerStartFloodIsRateLimited: a burst of container starts must stay
// inside the 1 s limit of the coalesced scan path.
func TestContainerStartFloodIsRateLimited(t *testing.T) {
	rt := &startEventRuntime{starts: make(chan struct{}, 1)}
	coordinator := newContainerLogCoordinator(&loggingDefaults{})
	ipt := newInput()
	ipt.LoggingSearchInterval = time.Minute
	logFilter, err := createLogFilter(ipt)
	require.NoError(t, err)
	c := &containerCollector{
		ipt: ipt, runtime: rt, enableCollectLogging: true, logFilter: logFilter,
		logCoordinator: coordinator, loggingScanCh: coordinator.registerLoggingScanSignal(),
	}
	go c.runLoggingDiscovery()
	require.Eventually(t, func() bool { return rt.lists.Load() == 1 }, 2*time.Second, 5*time.Millisecond)

	// 500 container starts spread over 3 s.
	start := time.Now()
	for i := 0; i < 500; i++ {
		rt.starts <- struct{}{}
		time.Sleep(6 * time.Millisecond)
	}
	elapsed := time.Since(start)
	time.Sleep(1500 * time.Millisecond) // let the trailing scan run
	scans := rt.lists.Load() - 1
	t.Logf("500 starts over %s -> %d event scans", elapsed, scans)
	require.GreaterOrEqual(t, scans, int32(2), "flood must still scan")
	require.LessOrEqual(t, float64(scans), elapsed.Seconds()+2.5, "scans must be <= ~1/s")
}
