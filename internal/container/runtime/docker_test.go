// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package runtime

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types"
	dockercontainer "github.com/docker/docker/api/types/container"
	docker "github.com/docker/docker/client"
	"github.com/stretchr/testify/require"
)

type dockerTestTransport func(*http.Request) (*http.Response, error)

func (f dockerTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func newDockerTestClient(t *testing.T, reply func(*http.Request) interface{}) *dockerClient {
	t.Helper()
	client, err := docker.NewClientWithOpts(
		docker.WithHost("http://docker.test"),
		docker.WithVersion("1.44"),
		docker.WithHTTPClient(&http.Client{Transport: dockerTestTransport(func(req *http.Request) (*http.Response, error) {
			body, err := json.Marshal(reply(req))
			if err != nil {
				return nil, err
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(string(body))),
			}, nil
		})}),
	)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	return &dockerClient{client: client, runtimeName: DockerRuntime}
}

func TestDockerContainerStatusStartedAt(t *testing.T) {
	for _, tc := range []struct {
		name  string
		state *types.ContainerState
		want  time.Time
	}{
		{"fractional", &types.ContainerState{Pid: 42, StartedAt: "2026-11-03T01:02:03.123456789Z"}, time.Date(2026, 11, 3, 1, 2, 3, 123456789, time.UTC)},
		{"whole seconds", &types.ContainerState{Pid: 42, StartedAt: "2026-11-03T01:02:03Z"}, time.Date(2026, 11, 3, 1, 2, 3, 0, time.UTC)},
		{"offset", &types.ContainerState{Pid: 42, StartedAt: "2026-11-03T09:02:03+08:00"}, time.Date(2026, 11, 3, 1, 2, 3, 0, time.UTC)},
		{"missing state", nil, time.Time{}},
		{"empty", &types.ContainerState{Pid: 42}, time.Time{}},
		{"zero", &types.ContainerState{Pid: 42, StartedAt: "0001-01-01T00:00:00Z"}, time.Time{}},
		{"epoch", &types.ContainerState{Pid: 42, StartedAt: "1970-01-01T00:00:00Z"}, time.Time{}},
		{"invalid", &types.ContainerState{Pid: 42, StartedAt: "not-a-time"}, time.Time{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			rt := newDockerTestClient(t, func(req *http.Request) interface{} {
				require.Equal(t, "/v1.44/containers/test-id/json", req.URL.Path)
				calls++
				return types.ContainerJSON{
					ContainerJSONBase: &types.ContainerJSONBase{
						Name: "/app", Created: "2020-01-01T00:00:00Z", State: tc.state, LogPath: "/logs/app.log",
						HostConfig: &dockercontainer.HostConfig{Resources: dockercontainer.Resources{Memory: 1024, NanoCPUs: 1e9}},
					},
					Config: &dockercontainer.Config{Env: []string{"APP=example"}},
				}
			})
			status, err := rt.ContainerStatus("test-id")
			require.NoError(t, err)
			require.True(t, tc.want.Equal(status.StartedAt), "got %s, want %s", status.StartedAt, tc.want)
			require.Equal(t, "/logs/app.log", status.LogPath)
			require.Equal(t, "example", status.Envs["APP"])
			require.EqualValues(t, 1024, status.MemoryLimitInBytes)
			require.EqualValues(t, 1000, status.CPULimitMillicores)
			if tc.state != nil {
				require.Equal(t, 42, status.Pid)
			}
			require.Equal(t, 1, calls)
		})
	}
}

func TestDockerListContainersRefreshesStartedAt(t *testing.T) {
	var startedAt string
	id := "original"
	running := true
	listCalls, inspectCalls := 0, 0
	reply := func(req *http.Request) interface{} {
		switch req.URL.Path {
		case "/v1.44/containers/json":
			listCalls++
			if !running {
				return []types.Container{}
			}
			return []types.Container{{ID: id, Names: []string{"/app"}, Created: 1600000000, State: "running"}}
		case "/v1.44/containers/" + id + "/json":
			inspectCalls++
			return types.ContainerJSON{ContainerJSONBase: &types.ContainerJSONBase{
				State: &types.ContainerState{Pid: 42, StartedAt: startedAt},
			}}
		default:
			t.Fatalf("unexpected Docker request: %s", req.URL)
			return nil
		}
	}
	rt := newDockerTestClient(t, reply)
	first := "2026-11-03T01:02:03.125Z"
	for _, tc := range []struct {
		name, start string
	}{
		{"first observation", first},
		{"still running", first},
		{"manual restart", "2026-11-03T01:02:03.250Z"},
		{"automatic restart", "2026-11-03T01:02:03.500Z"},
		{"invalid timestamp", "invalid"},
		{"timestamp recovers", "2026-11-03T01:02:03.500Z"},
		{"stop then start", "2026-11-03T01:03:00Z"},
		{"DataKit restarts", "2026-11-03T01:03:00Z"},
		{"recreated with new ID", "2026-11-03T01:04:00Z"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "stop then start" {
				running = false
				list, err := rt.ListContainers()
				require.NoError(t, err)
				require.Empty(t, list)
				running = true
			}
			if tc.name == "DataKit restarts" {
				rt = newDockerTestClient(t, reply)
			}
			if tc.name == "recreated with new ID" {
				id = "recreated"
			}
			startedAt = tc.start
			beforeList, beforeInspect := listCalls, inspectCalls
			list, err := rt.ListContainers()
			require.NoError(t, err)
			require.Len(t, list, 1)
			require.Equal(t, id, list[0].ID)
			require.Equal(t, time.Unix(1600000000, 0).UnixNano(), list[0].CreatedAt)
			require.Equal(t, 42, list[0].Pid)
			if tc.start == "invalid" {
				require.True(t, list[0].StartedAt.IsZero())
			} else {
				want, err := time.Parse(time.RFC3339Nano, tc.start)
				require.NoError(t, err)
				require.True(t, want.Equal(list[0].StartedAt))
			}
			require.Equal(t, beforeList+1, listCalls)
			require.Equal(t, beforeInspect+1, inspectCalls)
		})
	}
}
