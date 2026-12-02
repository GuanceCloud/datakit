// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/filters"
	docker "github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
)

const DockerRuntime = "docker"
const dockerRequestTimeout = 10 * time.Second

var (
	defaultHeaders   = map[string]string{"User-Agent": "engine-api-cli-1.0"}
	dockerListOption = types.ContainerListOptions{
		All:     true,
		Filters: filters.NewArgs(filters.Arg("status", "running")),
	}
)

type dockerClient struct {
	endpoint       string
	runtimeName    string
	runtimeVersion string
	client         *docker.Client

	procMountPoint string
}

func VerifyDockerRuntime(endpoint string) error {
	client, err := docker.NewClientWithOpts(docker.WithHost(endpoint), docker.WithTimeout(dockerRequestTimeout))
	if err != nil {
		return err
	}
	defer func() { _ = client.Close() }()
	_, err = client.Ping(context.Background())
	return err
}

func NewDockerRuntime(endpoint string, procMountPoint string) (ContainerRuntime, error) {
	client, err := docker.NewClientWithOpts(
		docker.WithHTTPHeaders(defaultHeaders),
		docker.WithAPIVersionNegotiation(),
		docker.WithTimeout(dockerRequestTimeout),
		docker.WithHost(endpoint))
	if err != nil {
		return nil, err
	}

	_, err = client.Ping(context.TODO())
	if err != nil {
		_ = client.Close()
		return nil, err
	}

	info, err := client.Info(context.Background())
	if err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("query docker info fail, err: %w", err)
	}

	return &dockerClient{
		endpoint:       endpoint,
		client:         client,
		runtimeName:    DockerRuntime,
		runtimeVersion: info.ServerVersion,
		procMountPoint: procMountPoint,
	}, nil
}

func (d *dockerClient) Close() error { return d.client.Close() }

// dockerEventsWarnInterval bounds how often a failing event stream is logged.
const dockerEventsWarnInterval = time.Minute

// Events returns channels on both success and failure. Signal readiness when
// the daemon actually accepts the subscription, including an idle stream.
type dockerEventsTransport struct {
	http.RoundTripper
	connected func()
}

func (t dockerEventsTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.RoundTripper.RoundTrip(req)
	if err == nil && resp.StatusCode == http.StatusOK {
		t.connected()
	}
	return resp, err
}

// WatchContainerStarts coalesces starts and requests a catch-up scan on each
// successful subscription. Closing the channel acknowledges cancellation.
func (d *dockerClient) WatchContainerStarts(ctx context.Context) <-chan struct{} {
	out := make(chan struct{}, 1)
	signal := func() {
		select {
		case out <- struct{}{}:
		default:
		}
	}

	go func() {
		defer close(out)
		// Bound the handshake, leaving the lifetime of the stream to ctx.
		streamHTTP := &http.Client{
			Transport:     &http.Transport{ResponseHeaderTimeout: dockerRequestTimeout},
			CheckRedirect: docker.CheckRedirect,
		}
		client, err := docker.NewClientWithOpts(
			docker.WithHTTPClient(streamHTTP), docker.WithHost(d.client.DaemonHost()),
			docker.WithVersion(d.client.ClientVersion()), docker.WithHTTPHeaders(defaultHeaders),
		)
		if err != nil {
			criLog.Warnf("cannot initialize Docker events client: %s", err)
			return
		}
		defer func() { _ = client.Close() }()
		// The SDK has now configured the socket transport and fixed the API
		// version. This dedicated client only issues GET /events.
		streamHTTP.Transport = dockerEventsTransport{streamHTTP.Transport, signal}
		opts := types.EventsOptions{Filters: filters.NewArgs(filters.Arg("type", "container"), filters.Arg("event", "start"))}
		var lastWarn time.Time
		for ctx.Err() == nil {
			msgs, errs := client.Events(ctx, opts)
			reason := "interrupted"
		stream:
			for {
				select {
				case <-msgs:
					signal()
				case err, open := <-errs:
					if !open { // The SDK has closed the response body.
						break stream
					}
					if errdefs.IsUnauthorized(err) || errdefs.IsForbidden(err) || errors.Is(err, os.ErrPermission) {
						reason = "access denied"
					}
				}
			}
			if ctx.Err() != nil {
				return
			}
			if time.Since(lastWarn) >= dockerEventsWarnInterval {
				criLog.Warnf("Docker start event stream %s, retrying in 5s", reason)
				lastWarn = time.Now()
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
		}
	}()
	return out
}

func (d *dockerClient) Version() (*VersionInfo, error) {
	info, err := d.client.ServerVersion(context.TODO())
	if err != nil {
		return nil, err
	}
	return &VersionInfo{
		PlatformName: info.Platform.Name,
		APIVersion:   info.APIVersion,
	}, nil
}

func (d *dockerClient) ListContainers() ([]*Container, error) {
	return d.ListContainersWithContext(context.Background())
}

func (d *dockerClient) ListContainersWithContext(ctx context.Context) ([]*Container, error) {
	return d.listContainers(ctx, true)
}

func (d *dockerClient) listContainersForStats(ctx context.Context) ([]*Container, error) {
	return d.listContainers(ctx, false)
}

func (d *dockerClient) listContainers(ctx context.Context, withDetails bool) ([]*Container, error) {
	cList, err := d.client.ContainerList(ctx, dockerListOption)
	if err != nil {
		return nil, err
	}

	var containers []*Container
	host := &hostCapacity{}

	for _, c := range cList {
		container := &Container{
			ID:             c.ID,
			Name:           GetDockerContainerName(c.Names),
			CreatedAt:      time.Unix(c.Created, 0).UnixNano(),
			Labels:         copyMap(c.Labels),
			RuntimeName:    d.runtimeName,
			RuntimeVersion: d.runtimeVersion,
			Image:          c.Image,
			State:          c.State,
			Status:         c.Status,
		}

		if !withDetails {
			container.host = host
			containers = append(containers, container)
			continue
		}

		status, err := d.containerStatus(ctx, c.ID)
		if errdefs.IsNotFound(err) {
			continue // The container exited between list and inspect.
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if docker.IsErrConnectionFailed(err) {
			return nil, err
		}
		if err != nil {
			container.InspectFailed = true
		} else {
			container.Pid = status.Pid
			container.StartedAt = status.StartedAt
			container.LogPath = status.LogPath
			container.Envs = status.Envs
			container.MergedDir = status.MergedDir
			container.Mounts = status.Mounts
		}

		containers = append(containers, container)
	}

	return containers, nil
}

func (d *dockerClient) ContainerStatus(id string) (*ContainerStatus, error) {
	return d.containerStatus(context.Background(), id)
}

func (d *dockerClient) containerStatus(ctx context.Context, id string) (*ContainerStatus, error) {
	inspect, err := d.client.ContainerInspect(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("inspect docker fail, err: %w", err)
	}
	if inspect.ContainerJSONBase == nil {
		return nil, fmt.Errorf("docker returned no inspect details for container %s", id)
	}

	status := ContainerStatus{
		ID:      id,
		Name:    inspect.Name,
		LogPath: inspect.LogPath,
	}

	if inspect.GraphDriver.Name == "overlay2" {
		if mergedDir, exists := inspect.GraphDriver.Data["MergedDir"]; exists {
			status.MergedDir = mergedDir
		}
	}

	for _, mount := range inspect.Mounts {
		status.Mounts = append(
			status.Mounts,
			Mount{Type: string(mount.Type), Destination: mount.Destination, Source: mount.Source},
		)
	}

	if inspect.Config != nil {
		status.Envs = parseDockerEnv(inspect.Config.Env)
	}

	if inspect.State != nil {
		status.Pid = inspect.State.Pid
		// An unavailable start time must not discard the other container metrics.
		if startedAt, err := time.Parse(time.RFC3339Nano, inspect.State.StartedAt); err == nil && startedAt.Unix() > 0 {
			status.StartedAt = startedAt
		}
	}

	if inspect.HostConfig != nil {
		status.MemoryLimitInBytes = inspect.HostConfig.Resources.Memory

		if nanoCPUs := inspect.HostConfig.Resources.NanoCPUs; nanoCPUs != 0 {
			status.CPULimitMillicores = nanoCPUs / 1e6 // milli
		} else if inspect.HostConfig.Resources.CPUPeriod != 0 {
			limit := float64(inspect.HostConfig.Resources.CPUQuota) / float64(inspect.HostConfig.Resources.CPUPeriod)
			status.CPULimitMillicores = int64(limit * 1e3) // milli
		}
	}

	return &status, nil
}

func (d *dockerClient) ContainerTop(id string) (*ContainerTop, error) {
	return d.containerTopFor(context.Background(), &Container{ID: id})
}

func (d *dockerClient) containerTopFor(ctx context.Context, item *Container) (*ContainerTop, error) {
	status, err := d.containerStatus(ctx, item.ID)
	if err != nil {
		if errdefs.IsNotFound(err) {
			return nil, ErrContainerGone
		}
		return nil, err
	}
	item.Pid = status.Pid
	item.StartedAt = status.StartedAt

	if status.Pid <= 0 {
		return nil, fmt.Errorf("unexpected pid %d for container %s", status.Pid, status.Name)
	}

	pid := status.Pid
	top := ContainerTop{ID: item.ID, Pid: pid}

	stats, err := d.containerStats(ctx, item.ID)
	if err != nil {
		return nil, err
	}

	// cpu usage
	top.CPUPercent, top.CPUUsageMillicores = calculateCPUUsageUnix(stats)
	// cpu cores
	top.CPUCores = int64(stats.CPUStats.OnlineCPUs)
	// cpu limit millicores
	top.CPULimitMillicores = status.CPULimitMillicores

	// block io
	top.BlockRead, top.BlockWrite = calculateBlockIO(stats.BlkioStats)

	// network
	if len(stats.Networks) != 0 {
		var rx, tx uint64
		for name, network := range stats.Networks {
			if name == "lo" {
				continue
			}

			rx += network.RxBytes
			tx += network.TxBytes
		}
		top.NetworkRcvd = int64(rx)
		top.NetworkSent = int64(tx)
	} else {
		top.NetworkRcvd, top.NetworkSent, _ = getNetworkStat(d.procMountPoint, pid)
	}

	// memory usage
	top.MemoryWorkingSet = calculateMemUsageUnixNoCache(stats.MemoryStats)
	// memory limit
	top.MemoryLimitInBytes = status.MemoryLimitInBytes
	// memory capacity
	top.MemoryCapacity = item.hostStats(d.procMountPoint, false).memory

	return &top, nil
}

func (d *dockerClient) containerStats(ctx context.Context, id string) (*types.StatsJSON, error) {
	resp, err := d.client.ContainerStats(ctx, id, false /*no stream*/)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.OSType == "windows" {
		return nil, fmt.Errorf("not support windows docker/container")
	}

	var v *types.StatsJSON
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		return nil, err
	}
	if v == nil {
		return nil, fmt.Errorf("docker returned null stats for container %s", id)
	}

	return v, nil
}

// calculateMemUsageUnixNoCache calculate memory usage of the container.
// Cache is intentionally excluded to avoid misinterpretation of the output.
//
// On cgroup v1 host, the result is `mem.Usage - mem.Stats["total_inactive_file"]` .
// On cgroup v2 host, the result is `mem.Usage - mem.Stats["inactive_file"] `.
//
// This definition is consistent with cadvisor and containerd/CRI.
// * https://github.com/google/cadvisor/commit/307d1b1cb320fef66fab02db749f07a459245451
// * https://github.com/containerd/cri/commit/6b8846cdf8b8c98c1d965313d66bc8489166059a
//
// On Docker 19.03 and older, the result was `mem.Usage - mem.Stats["cache"]`.
// See https://github.com/moby/moby/issues/40727 for the background.
func calculateMemUsageUnixNoCache(mem types.MemoryStats) int64 {
	// cgroup v1
	if v, isCgroup1 := mem.Stats["total_inactive_file"]; isCgroup1 && v < mem.Usage {
		return int64(mem.Usage - v)
	}
	// cgroup v2
	if v := mem.Stats["inactive_file"]; v < mem.Usage {
		return int64(mem.Usage - v)
	}
	return int64(mem.Usage)
}

// calculateCPUUsageUnix return usage percent and millicores.
func calculateCPUUsageUnix(v *types.StatsJSON) (float64, int64) {
	var cpuPercent float64
	var cpuUsageMillicores int64

	var (
		// calculate the change for the cpu usage of the container in between readings
		cpuDelta = float64(v.CPUStats.CPUUsage.TotalUsage) - float64(v.PreCPUStats.CPUUsage.TotalUsage)
		// calculate the change for the entire system between readings
		systemDelta = float64(v.CPUStats.SystemUsage) - float64(v.PreCPUStats.SystemUsage)
		onlineCPUs  = float64(v.CPUStats.OnlineCPUs)
	)

	if onlineCPUs == 0.0 {
		onlineCPUs = float64(len(v.CPUStats.CPUUsage.PercpuUsage))
	}
	if systemDelta > 0.0 && cpuDelta > 0.0 {
		cpuUsagePercentage := (cpuDelta / systemDelta) * onlineCPUs
		cpuPercent = cpuUsagePercentage * 100.0
		cpuUsageMillicores = int64(cpuUsagePercentage * 1e3)
	}

	return cpuPercent, cpuUsageMillicores
}

func calculateBlockIO(blkio types.BlkioStats) (int64, int64) {
	var blkRead, blkWrite int64
	for _, bioEntry := range blkio.IoServiceBytesRecursive {
		if len(bioEntry.Op) == 0 {
			continue
		}
		switch bioEntry.Op[0] {
		case 'r', 'R':
			blkRead += int64(bioEntry.Value)
		case 'w', 'W':
			blkWrite += int64(bioEntry.Value)
		}
	}
	return blkRead, blkWrite
}

func GetDockerContainerName(names []string) string {
	if len(names) > 0 {
		return strings.TrimPrefix(names[0], "/")
	}
	return "unknown"
}
