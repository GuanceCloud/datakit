// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package container

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	goruntime "runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/container/runtime"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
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

func startLoggingDiscovery(t *testing.T, c *containerCollector) {
	t.Helper()
	stop, done := make(chan any), make(chan struct{})
	go func() {
		defer close(done)
		c.runLoggingDiscovery(stop)
	}()
	t.Cleanup(func() {
		close(stop)
		<-done
	})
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

	startLoggingDiscovery(t, c)

	require.Eventually(t, func() bool { return rt.lists.Load() == 1 }, 2*time.Second, 10*time.Millisecond,
		"initial scan")

	rt.starts <- struct{}{}

	require.Eventually(t, func() bool { return rt.lists.Load() >= 2 }, 3*time.Second, 10*time.Millisecond,
		"a container start must trigger a logging scan before the %s ticker", ipt.LoggingSearchInterval)
}

// A container started between the initial list and the /events handshake is
// absent from both. A successful, silent subscription must discover its log
// even if another running container's inspect fails.
func TestContainerStartBeforeDockerSubscription(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("uses a Unix domain socket")
	}
	// Keep the socket path within sockaddr_un even under a nested test TMPDIR.
	root, err := os.MkdirTemp("", "dk-ev-")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(root)) })
	t.Setenv("HOST_ROOT", "/")
	socket := filepath.Join(root, "docker.sock")
	logPath := filepath.Join(root, "container.log")
	accept := make(chan struct{})
	initialList := make(chan struct{}, 1)
	var started atomic.Bool
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/_ping":
			w.Header().Set("API-Version", "1.43")
		case "/v1.43/info":
			_, _ = io.WriteString(w, `{"ServerVersion":"20.10.0"}`)
		case "/v1.43/containers/json":
			if started.Load() {
				_, _ = io.WriteString(w, `[{"Id":"peer","Names":["/peer"],"Image":"app"},{"Id":"started","Names":["/app"],"Image":"app"}]`)
			} else {
				_, _ = io.WriteString(w, "[]")
				initialList <- struct{}{}
			}
		case "/v1.43/containers/started/json":
			_ = json.NewEncoder(w).Encode(map[string]string{"Id": "started", "LogPath": logPath})
		case "/v1.43/containers/peer/json":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"message":"inspect failed"}`)
		case "/v1.43/events":
			select {
			case <-r.Context().Done():
				return
			case <-accept:
			}
			w.WriteHeader(http.StatusOK)
			_ = http.NewResponseController(w).Flush()
			<-r.Context().Done() // No start event on this stream.
		default:
			http.NotFound(w, r)
		}
	}))
	require.NoError(t, server.Listener.Close())
	listener, err := net.Listen("unix", socket)
	require.NoError(t, err)
	server.Listener = listener
	server.Start()
	t.Cleanup(server.Close)
	rt, err := runtime.NewDockerRuntime("unix://"+socket, "")
	require.NoError(t, err)
	t.Cleanup(func() { closeContainerRuntime(rt) })

	feeder := dkio.NewMockedFeeder()
	defaults := testLoggingDefaults()
	defaults.feeder = feeder
	defaults.fileFromBeginning = true
	coordinator := newContainerLogCoordinator(defaults)
	t.Cleanup(func() {
		coordinator.removeTask("started")
		require.NoError(t, containerLogTailerG.Wait())
	})
	ipt := newInput()
	ipt.LoggingSearchInterval = time.Hour
	logFilter, err := createLogFilter(ipt)
	require.NoError(t, err)
	startLoggingDiscovery(t, &containerCollector{
		ipt: ipt, runtime: rt, enableCollectLogging: true,
		logFilter: logFilter, logCoordinator: coordinator,
	})
	select {
	case <-initialList:
	case <-time.After(3 * time.Second):
		t.Fatal("initial container list did not finish")
	}
	require.NoError(t, os.WriteFile(logPath, []byte(`{"log":"during-handshake\n","stream":"stdout","time":"2026-01-01T00:00:00Z"}`+"\n"), 0o600))
	started.Store(true)
	close(accept)
	pts, err := feeder.AnyPoints(5 * time.Second)
	require.NoError(t, err)
	require.Len(t, pts, 1)
	msg, ok := pts[0].GetS("message")
	require.True(t, ok)
	require.Equal(t, "during-handshake", msg)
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
	startLoggingDiscovery(t, c)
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
