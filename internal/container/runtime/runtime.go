// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

// Package runtime wraps docker and CRI functions
package runtime

import (
	"context"
	"errors"
	"time"
)

// ErrContainerGone means the container disappeared after it was listed.
var ErrContainerGone = errors.New("container disappeared")

type ContainerRuntime interface {
	ListContainers() ([]*Container, error)
	ContainerStatus(id string) (*ContainerStatus, error)
	ContainerTop(id string) (*ContainerTop, error)
	Version() (*VersionInfo, error)
}

type VersionInfo struct {
	PlatformName string
	APIVersion   string
}

type Container struct {
	ID      string
	Pid     int // process id on the host
	Name    string
	Image   string
	Labels  map[string]string
	Envs    map[string]string
	LogPath string

	StartedAt time.Time // latest Docker start; zero means unavailable

	CreatedAt      int64  // unit nanoseconds
	RuntimeName    string // example: "crio"
	RuntimeVersion string // example: "1.20.1"
	State          string // example: "Running"

	// example: "Up 5 hours"
	// https://github.com/moby/moby/blob/73e09ddecf03477c690b2016a613b06156b54969/container/state.go#L76
	Status string

	MergedDir string
	Mounts    Mounts

	// InspectFailed marks a Docker list entry whose container details could not be read.
	InspectFailed bool

	// Shared by containers from one metric or object collection.
	host *hostCapacity
}

// ListContainersForStats defers local container details to the stat workers.
func ListContainersForStats(ctx context.Context, rt ContainerRuntime) ([]*Container, error) {
	if local, ok := rt.(interface {
		listContainersForStats(context.Context) ([]*Container, error)
	}); ok {
		return local.listContainersForStats(ctx)
	}
	return ListContainers(ctx, rt)
}

// ListContainers returns container details for discovery, passing ctx to runtimes that support cancellation.
func ListContainers(ctx context.Context, rt ContainerRuntime) ([]*Container, error) {
	if contextual, ok := rt.(interface {
		ListContainersWithContext(context.Context) ([]*Container, error)
	}); ok {
		return contextual.ListContainersWithContext(ctx)
	}
	return rt.ListContainers()
}

// CollectContainerTop collects stats and fills fields from the same status
// request on a local container from ListContainersForStats. The caller owns item.
func CollectContainerTop(ctx context.Context, rt ContainerRuntime, item *Container) (*ContainerTop, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if local, ok := rt.(interface {
		containerTopFor(context.Context, *Container) (*ContainerTop, error)
	}); ok {
		return local.containerTopFor(ctx, item)
	}
	return rt.ContainerTop(item.ID)
}

type ContainerStatus struct {
	ID      string
	Name    string
	Pid     int
	Image   string
	LogPath string
	Envs    map[string]string

	StartedAt time.Time // latest Docker start; zero means unavailable

	CPULimitMillicores int64
	MemoryLimitInBytes int64

	MergedDir string
	Mounts    Mounts
}

type ContainerTop struct {
	ID  string
	Pid int

	CPUPercent         float64
	CPUUsageMillicores int64
	CPULimitMillicores int64
	CPUCores           int64

	// Cloud APIs can omit individual samples. The zero value preserves the
	// existing behavior of runtimes that return a complete stats snapshot.
	CPUUsageMissing    bool
	CPUCapacityMissing bool
	MemoryUsageMissing bool

	// unit bytes
	MemoryWorkingSet   int64
	MemoryLimitInBytes int64
	MemoryCapacity     int64 // host memory

	// unit bytes
	NetworkRcvd int64
	NetworkSent int64
	BlockRead   int64
	BlockWrite  int64
	// Distinguish an explicitly measured zero from unavailable block I/O.
	BlockIOAvailable bool
}
