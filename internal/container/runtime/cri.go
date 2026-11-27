// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package runtime

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/GuanceCloud/cliutils/logger"
	"github.com/GuanceCloud/kubernetes/pkg/kubelet/cri/remote"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	componenthealth "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/health"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"
	runtimeapi "k8s.io/cri-api/pkg/apis/runtime/v1"
)

const (
	sampleTime           = time.Second
	criConnectionTimeout = 3 * time.Second
	criReconnectInterval = 30 * time.Second
	criFailureTimeout    = 2 * time.Minute
	criSilenceTimeout    = 10 * time.Minute
)

var criLog = logger.DefaultSLogger("container-runtime")

type criRuntimeService interface {
	Version(apiVersion string) (*runtimeapi.VersionResponse, error)
	ListContainers(filter *runtimeapi.ContainerFilter) ([]*runtimeapi.Container, error)
	ContainerStatus(containerID string, verbose bool) (*runtimeapi.ContainerStatusResponse, error)
	ContainerStats(containerID string) (*runtimeapi.ContainerStats, error)
}

type criRuntimeServiceFactory func(string, time.Duration) (criRuntimeService, error)

type criClient struct {
	endpoint       string
	runtimeName    string
	runtimeVersion string

	srvMu sync.RWMutex
	srv   criRuntimeService
	srvID uint64

	reconnectMu          sync.Mutex
	nextReconnectAttempt time.Time
	newRuntimeService    criRuntimeServiceFactory

	healthMu         sync.Mutex
	detailsUnhealthy bool
	healthReporter   componenthealth.Reporter

	procMountPoint string
	taskMetrics    *containerdMetricsClient
}

func NewCRIRuntime(endpoint string, procMountPoint string) (ContainerRuntime, error) {
	reporter := componenthealth.Default.Register("container-runtime", endpoint, componenthealth.Options{
		FailureTimeout: criFailureTimeout,
		SilenceTimeout: criSilenceTimeout,
	})
	client, err := newCRIRuntime(endpoint, procMountPoint, func(endpoint string, timeout time.Duration) (criRuntimeService, error) {
		return remote.NewRemoteRuntimeService(endpoint, timeout)
	})
	if err != nil {
		reporter.Close()
		return nil, err
	}
	client.healthReporter = reporter
	if client.runtimeName == "containerd" {
		client.taskMetrics, err = newContainerdMetricsClient(endpoint)
		if err != nil {
			criLog.Warnf("initialize containerd task metrics: %s", err)
		}
	}
	reporter.Alive()
	return client, nil
}

func newCRIRuntime(endpoint, procMountPoint string, factory criRuntimeServiceFactory) (*criClient, error) {
	srv, versionResp, err := connectCRIRuntime(endpoint, factory)
	if err != nil {
		return nil, fmt.Errorf("invalid container endpoint %s, err: %w", endpoint, err)
	}

	return &criClient{
		endpoint:          endpoint,
		runtimeName:       versionResp.RuntimeName,
		runtimeVersion:    versionResp.RuntimeVersion,
		srv:               srv,
		newRuntimeService: factory,
		procMountPoint:    procMountPoint,
	}, nil
}

func connectCRIRuntime(endpoint string, factory criRuntimeServiceFactory) (criRuntimeService, *runtimeapi.VersionResponse, error) {
	srv, err := factory(endpoint, criConnectionTimeout)
	if err != nil {
		return nil, nil, err
	}

	versionResp, err := srv.Version("")
	if err != nil {
		closeCRIRuntime(srv)
		return nil, nil, fmt.Errorf("could not connect endpoint %s, err: %w", endpoint, err)
	}
	return srv, versionResp, nil
}

func closeCRIRuntime(srv criRuntimeService) {
	if closer, ok := srv.(interface{ Close() error }); ok {
		if err := closer.Close(); err != nil {
			criLog.Warnf("close CRI runtime client failed: %s", err)
		}
	}
}

// Close releases the runtime connection and unregisters its health reporter.
func (ct *criClient) Close() error {
	if ct.healthReporter != nil {
		ct.healthReporter.Close()
	}
	closeCRIRuntime(ct.currentService())
	if ct.taskMetrics != nil {
		if err := ct.taskMetrics.conn.Close(); err != nil && !errors.Is(err, grpc.ErrClientConnClosing) {
			return err
		}
	}
	return nil
}

var criContainerFilter = &runtimeapi.ContainerFilter{
	State: &runtimeapi.ContainerStateValue{
		State: runtimeapi.ContainerState_CONTAINER_RUNNING,
	},
}

func (ct *criClient) Version() (*VersionInfo, error) {
	srv := ct.currentService()
	info, err := srv.Version("")
	if err != nil {
		return nil, err
	}
	return &VersionInfo{
		PlatformName: info.RuntimeName,
		APIVersion:   info.RuntimeApiVersion,
	}, nil
}

var verbose = true

func (ct *criClient) ListContainers() ([]*Container, error) {
	return ct.ListContainersWithContext(context.Background())
}

func (ct *criClient) ListContainersWithContext(ctx context.Context) ([]*Container, error) {
	return ct.listContainersWithRecovery(ctx, true)
}

func (ct *criClient) listContainersForStats(ctx context.Context) ([]*Container, error) {
	return ct.listContainersWithRecovery(ctx, false)
}

func (ct *criClient) listContainersWithRecovery(ctx context.Context, withDetails bool) ([]*Container, error) {
	recoveryFailed := false
	defer func() {
		if ct.healthReporter == nil || ctx.Err() != nil {
			return
		}
		ct.healthMu.Lock()
		defer ct.healthMu.Unlock()
		if withDetails {
			ct.detailsUnhealthy = recoveryFailed
		}
		// A summary list can succeed even while the detail RPC is unavailable.
		if recoveryFailed || ct.detailsUnhealthy {
			ct.healthReporter.Failure()
		} else {
			ct.healthReporter.Alive()
		}
	}()

	failedSrv, failedSrvID, runtimeName, runtimeVersion := ct.serviceSnapshot()
	containers, err := ct.listContainers(ctx, failedSrv, runtimeName, runtimeVersion, withDetails)

	if ctx.Err() != nil || err == nil || !shouldReconnectCRI(err) {
		return containers, err
	}

	if reconnectErr := ct.reconnect(failedSrvID, err); reconnectErr != nil {
		recoveryFailed = true
		return nil, fmt.Errorf("list containers: %w; reconnect CRI runtime: %v", err, reconnectErr)
	}

	srv, _, runtimeName, runtimeVersion := ct.serviceSnapshot()
	containers, err = ct.listContainers(ctx, srv, runtimeName, runtimeVersion, withDetails)
	if err != nil && shouldReconnectCRI(err) {
		recoveryFailed = true
	}
	return containers, err
}

func (ct *criClient) serviceSnapshot() (criRuntimeService, uint64, string, string) {
	ct.srvMu.RLock()
	defer ct.srvMu.RUnlock()
	return ct.srv, ct.srvID, ct.runtimeName, ct.runtimeVersion
}

func (ct *criClient) currentService() criRuntimeService {
	ct.srvMu.RLock()
	defer ct.srvMu.RUnlock()
	return ct.srv
}

func shouldReconnectCRI(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	code := criErrorCode(err)
	return code == codes.Unavailable || code == codes.DeadlineExceeded
}

func criErrorCode(err error) codes.Code {
	for current := err; current != nil; current = errors.Unwrap(current) {
		if rpcStatus, ok := grpcstatus.FromError(current); ok {
			return rpcStatus.Code()
		}
	}
	return codes.Unknown
}

func (ct *criClient) reconnect(failedSrvID uint64, cause error) error {
	ct.reconnectMu.Lock()
	defer ct.reconnectMu.Unlock()

	ct.srvMu.RLock()
	serviceChanged := ct.srvID != failedSrvID
	ct.srvMu.RUnlock()
	if serviceChanged {
		return nil
	}

	now := time.Now()
	if now.Before(ct.nextReconnectAttempt) {
		return fmt.Errorf("next reconnect attempt after %s", ct.nextReconnectAttempt.Format(time.RFC3339))
	}
	ct.nextReconnectAttempt = now.Add(criReconnectInterval)

	// Rebuild the whole client instead of relying only on gRPC redial. A runtime
	// restart can recreate its Unix socket while the old ClientConn remains in a
	// prolonged transient-failure state. The interval above prevents reconnect
	// storms while the node is still recovering.
	criLog.Warnf("CRI request failed, rebuilding runtime client for endpoint %s: %s", ct.endpoint, cause)
	newSrv, versionResp, err := connectCRIRuntime(ct.endpoint, ct.newRuntimeService)
	if err != nil {
		return err
	}

	ct.srvMu.Lock()
	oldSrv := ct.srv
	ct.srv = newSrv
	ct.srvID++
	ct.runtimeName = versionResp.RuntimeName
	ct.runtimeVersion = versionResp.RuntimeVersion
	ct.srvMu.Unlock()

	closeCRIRuntime(oldSrv)
	criLog.Infof("CRI runtime client recovered for endpoint %s", ct.endpoint)
	return nil
}

func (ct *criClient) listContainers(ctx context.Context, srv criRuntimeService, runtimeName, runtimeVersion string, withDetails bool) ([]*Container, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cList, err := srv.ListContainers(criContainerFilter)
	if err != nil {
		return nil, err
	}

	var containers []*Container
	var lastErr error
	host := &hostCapacity{}

	for _, c := range cList {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		container := &Container{
			ID:             c.GetId(),
			Name:           c.GetMetadata().GetName(),
			Labels:         copyMap(c.GetLabels()),
			CreatedAt:      c.GetCreatedAt(),
			RuntimeName:    runtimeName,
			RuntimeVersion: runtimeVersion,
			Image:          c.GetImage().GetImage(),
			State:          "Running",
		}

		if !withDetails {
			container.host = host
			containers = append(containers, container)
			continue
		}

		status, err := ct.containerStatus(srv, c.GetId())
		if criErrorCode(err) == codes.NotFound {
			continue // The container exited between list and status.
		}
		if err != nil {
			if shouldReconnectCRI(err) {
				return nil, err
			}
			lastErr = err
		} else {
			container.Pid = status.Pid
			container.LogPath = status.LogPath
			container.Envs = status.Envs
			container.Mounts = status.Mounts
			container.MergedDir = status.MergedDir
			if status.Image != "" {
				container.Image = status.Image
			}
		}

		containers = append(containers, container)
	}

	return containers, lastErr
}

func (ct *criClient) ContainerStatus(id string) (*ContainerStatus, error) {
	srv := ct.currentService()
	return ct.containerStatus(srv, id)
}

func (ct *criClient) containerStatus(srv criRuntimeService, id string) (*ContainerStatus, error) {
	resp, err := srv.ContainerStatus(id, verbose)
	if err != nil {
		return nil, fmt.Errorf("query cri status fail, err: %w", err)
	}

	if resp.GetStatus() == nil {
		return nil, fmt.Errorf("parse cri status fail, err: status is nil")
	}
	if resp.GetInfo() == nil {
		return nil, fmt.Errorf("parse cri info fail, err: info is nil")
	}

	info, err := ParseCriInfo(resp.GetInfo()["info"])
	if err != nil {
		return nil, fmt.Errorf("parse cri info fail, err: %w", err)
	}

	status := &ContainerStatus{
		ID:      id,
		Pid:     info.getPid(),
		LogPath: resp.GetStatus().GetLogPath(),
		Envs:    info.getConfigEnvs(),
		// Currently containerd share similar rootfs mount base on most distros
		MergedDir: fmt.Sprintf("/run/containerd/io.containerd.runtime.v2.task/k8s.io/%s/rootfs", id),
	}

	if metadata := resp.GetStatus().GetMetadata(); metadata != nil {
		status.Name = metadata.GetName()
	}
	if image := resp.GetStatus().GetImage(); image != nil {
		status.Image = image.GetImage()
	}

	if resource := resp.GetStatus().GetResources(); resource != nil {
		if resource.Linux != nil {
			status.MemoryLimitInBytes = resource.Linux.MemoryLimitInBytes

			if resource.Linux.CpuPeriod != 0 {
				limit := float64(resource.Linux.CpuQuota) / float64(resource.Linux.CpuPeriod)
				status.CPULimitMillicores = int64(limit * 1e3) // milli
			}
		}
	}

	for _, mount := range resp.GetStatus().GetMounts() {
		status.Mounts = append(
			status.Mounts,
			Mount{Type: "bind", Destination: mount.GetContainerPath(), Source: mount.GetHostPath()},
		)
	}

	return status, nil
}

func (ct *criClient) ContainerTop(id string) (*ContainerTop, error) {
	return ct.containerTopFor(context.Background(), &Container{ID: id})
}

func (ct *criClient) containerTopFor(ctx context.Context, item *Container) (*ContainerTop, error) {
	srv := ct.currentService()
	status, err := ct.containerStatus(srv, item.ID)
	if err != nil {
		if criErrorCode(err) == codes.NotFound {
			return nil, ErrContainerGone
		}
		return nil, err
	}
	item.Pid = status.Pid
	if status.Image != "" {
		item.Image = status.Image
	}

	if status.Pid <= 0 {
		return nil, fmt.Errorf("unexpected pid %d for container %s", status.Pid, status.Name)
	}

	pid := status.Pid
	top := ContainerTop{ID: item.ID, Pid: pid}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stats, err := srv.ContainerStats(item.ID)
	if err != nil {
		return nil, err
	}

	if err := datakit.SleepContext(ctx, sampleTime); err != nil {
		return nil, err
	}

	newStats, err := srv.ContainerStats(item.ID)
	if err != nil {
		return nil, err
	}

	before, after := stats.GetCpu(), newStats.GetCpu()
	prevUsage, usage := before.GetUsageCoreNanoSeconds(), after.GetUsageCoreNanoSeconds()
	prevTime, currentTime := before.GetTimestamp(), after.GetTimestamp()
	if prevUsage == nil || usage == nil || prevTime <= 0 || currentTime <= prevTime || usage.Value < prevUsage.Value {
		top.CPUUsageMissing = true
	} else {
		cores := float64(usage.Value-prevUsage.Value) / float64(currentTime-prevTime)
		top.CPUPercent = cores * 100
		top.CPUUsageMillicores = int64(cores * 1e3)
	}
	top.CPULimitMillicores = status.CPULimitMillicores

	host := item.hostStats(ct.procMountPoint, true)
	top.CPUCores = host.cores

	// memory
	top.MemoryWorkingSet = int64(stats.GetMemory().GetWorkingSetBytes().GetValue())
	top.MemoryLimitInBytes = status.MemoryLimitInBytes
	// memory capacity
	top.MemoryCapacity = host.memory

	// network
	if rx, tx, err := getNetworkStat(ct.procMountPoint, pid); err == nil {
		top.NetworkRcvd = rx
		top.NetworkSent = tx
	}

	if ct.taskMetrics != nil {
		if read, write, err := ct.taskMetrics.blockIO(item.ID); err == nil {
			top.BlockRead, top.BlockWrite = read, write
			top.BlockIOAvailable = true
		} else {
			criLog.Debugf("collect containerd block IO for %s: %s", item.ID, err)
		}
	}

	return &top, nil
}
