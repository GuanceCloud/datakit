// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package runtime

import (
	"context"
	"math"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	v1 "github.com/containerd/cgroups/v3/cgroup1/stats"
	v2 "github.com/containerd/cgroups/v3/cgroup2/stats"
	tasks "github.com/containerd/containerd/api/services/tasks/v1"
	"github.com/containerd/containerd/api/types"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	runtimeapi "k8s.io/cri-api/pkg/apis/runtime/v1"
)

func TestDecodeContainerdBlockIO(t *testing.T) {
	for _, tc := range []struct {
		name        string
		stats       proto.Message
		read, write int64
		wantErr     bool
	}{
		{name: "v1 devices", stats: &v1.Metrics{Blkio: &v1.BlkIOStat{IoServiceBytesRecursive: []*v1.BlkIOEntry{{Op: "Read", Value: 10}, {Op: "Read", Value: 20}, {Op: "Write", Value: 40}, {Op: "Total", Value: 70}, {Op: "Sync", Value: 70}}}}, read: 30, write: 40},
		{name: "v2 devices", stats: &v2.Metrics{Io: &v2.IOStat{Usage: []*v2.IOEntry{{Rbytes: 10, Wbytes: 20}, {Rbytes: 30, Wbytes: 40}}}}, read: 40, write: 60},
		{name: "v1 zero", stats: &v1.Metrics{Blkio: &v1.BlkIOStat{IoServiceBytesRecursive: []*v1.BlkIOEntry{{Op: "Read"}, {Op: "Write"}}}}},
		{name: "v2 zero", stats: &v2.Metrics{Io: &v2.IOStat{Usage: []*v2.IOEntry{{Major: 8}}}}},
		{name: "v1 empty", stats: &v1.Metrics{Blkio: &v1.BlkIOStat{}}, wantErr: true},
		{name: "v2 empty", stats: &v2.Metrics{Io: &v2.IOStat{}}, wantErr: true},
		{name: "v1 missing", stats: &v1.Metrics{}, wantErr: true},
		{name: "v2 missing", stats: &v2.Metrics{}, wantErr: true},
		{name: "v1 total only", stats: &v1.Metrics{Blkio: &v1.BlkIOStat{IoServiceBytesRecursive: []*v1.BlkIOEntry{{Op: "Total", Value: 20}}}}, wantErr: true},
		{name: "v1 partial", stats: &v1.Metrics{Blkio: &v1.BlkIOStat{IoServiceBytesRecursive: []*v1.BlkIOEntry{{Op: "Read", Value: 20}}}}, wantErr: true},
		{name: "unknown", stats: &tasks.MetricsRequest{}, wantErr: true},
		{name: "overflow", stats: &v2.Metrics{Io: &v2.IOStat{Usage: []*v2.IOEntry{{Wbytes: math.MaxInt64}, {Wbytes: 1}}}}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, err := anypb.New(tc.stats)
			require.NoError(t, err)
			for _, typeURL := range []string{data.TypeUrl, string(tc.stats.ProtoReflect().Descriptor().FullName())} {
				data.TypeUrl = typeURL
				read, write, err := decodeContainerdBlockIO(data)
				if tc.wantErr {
					require.Error(t, err)
				} else {
					require.NoError(t, err)
					require.Equal(t, tc.read, read)
					require.Equal(t, tc.write, write)
				}
			}
		})
	}
	_, _, err := decodeContainerdBlockIO(nil)
	require.Error(t, err)
	_, _, err = decodeContainerdBlockIO(&anypb.Any{TypeUrl: "io.containerd.cgroups.v2.Metrics", Value: []byte{0xff}})
	require.Error(t, err)
}

type testTasksServer struct{ tasks.UnimplementedTasksServer }

func (*testTasksServer) Metrics(ctx context.Context, req *tasks.MetricsRequest) (*tasks.MetricsResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	if ns := md.Get("containerd-namespace"); len(ns) != 1 || ns[0] != "k8s.io" || len(req.Filters) != 1 {
		return nil, status.Error(codes.InvalidArgument, "incorrect namespace or filter")
	}
	id := req.Filters[0]
	switch id {
	case "id==slow":
		<-ctx.Done()
		return nil, status.FromContextError(ctx.Err()).Err()
	case "id==failure":
		return nil, status.Error(codes.Unavailable, "test failure")
	case "id==missing":
		return &tasks.MetricsResponse{}, nil
	}
	io := &v2.IOStat{Usage: []*v2.IOEntry{{Major: 8}}}
	switch id {
	case "id==active":
		io.Usage[0].Rbytes, io.Usage[0].Wbytes = 123, 456
	case "id==zero":
	case "id==empty":
		io.Usage = nil
	default:
		return nil, status.Error(codes.InvalidArgument, "incorrect container filter")
	}
	data, err := anypb.New(&v2.Metrics{Io: io})
	return &tasks.MetricsResponse{Metrics: []*types.Metric{{ID: id[len("id=="):], Data: data}}}, err
}

type testMetricsCRIService struct{ fakeCRIService }

func (*testMetricsCRIService) ContainerStatus(string, bool) (*runtimeapi.ContainerStatusResponse, error) {
	return &runtimeapi.ContainerStatusResponse{Status: &runtimeapi.ContainerStatus{}, Info: map[string]string{"info": `{"pid":1}`}}, nil
}
func (*testMetricsCRIService) ContainerStats(string) (*runtimeapi.ContainerStats, error) {
	return &runtimeapi.ContainerStats{Memory: &runtimeapi.MemoryUsage{WorkingSetBytes: &runtimeapi.UInt64Value{Value: 4096}}}, nil
}

func TestContainerdMetricsConnection(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the Windows CRI dialer does not accept Unix socket endpoints")
	}

	// Keep the Unix socket path below the macOS sockaddr_un limit.
	dir, err := os.MkdirTemp("", "dk-io-")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(dir)) })
	socket := filepath.Join(dir, "tasks.sock")
	listener, err := net.Listen("unix", socket)
	require.NoError(t, err)
	server := grpc.NewServer()
	tasks.RegisterTasksServer(server, &testTasksServer{})
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	t.Cleanup(func() { server.Stop(); require.NoError(t, <-done) })
	client, err := newContainerdMetricsClient("unix://" + socket)
	require.NoError(t, err)
	rt := &criClient{srv: &testMetricsCRIService{}, taskMetrics: client}
	t.Cleanup(func() { require.NoError(t, rt.Close()) })
	for _, id := range []string{"active", "zero", "empty", "missing", "failure", "slow", "active"} {
		t.Run(id, func(t *testing.T) {
			start := time.Now()
			top, err := rt.ContainerTop(id)
			require.NoError(t, err)
			require.EqualValues(t, 4096, top.MemoryWorkingSet, "IO failures must preserve other statistics")
			require.Equal(t, id == "active" || id == "zero", top.BlockIOAvailable)
			if id == "active" {
				require.EqualValues(t, 123, top.BlockRead)
				require.EqualValues(t, 456, top.BlockWrite)
			} else {
				require.Zero(t, top.BlockRead)
				require.Zero(t, top.BlockWrite)
			}
			if id == "slow" {
				require.Less(t, time.Since(start), sampleTime+containerdMetricsTimeout+time.Second)
			}
		})
	}
	require.NoError(t, rt.Close())
	require.Equal(t, connectivity.Shutdown, client.conn.GetState())
}
