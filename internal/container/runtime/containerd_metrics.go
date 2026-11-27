// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package runtime

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/GuanceCloud/kubernetes/pkg/kubelet/util"
	v1 "github.com/containerd/cgroups/v3/cgroup1/stats"
	v2 "github.com/containerd/cgroups/v3/cgroup2/stats"
	tasks "github.com/containerd/containerd/api/services/tasks/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
)

// Optional I/O statistics should not consume the full CRI request timeout.
const containerdMetricsTimeout = 500 * time.Millisecond

type containerdMetricsClient struct {
	conn  *grpc.ClientConn
	tasks tasks.TasksClient
}

func newContainerdMetricsClient(endpoint string) (*containerdMetricsClient, error) {
	addr, dialer, err := util.GetAddressAndDialer(endpoint)
	if err != nil {
		return nil, err
	}
	conn, err := grpc.DialContext(context.Background(), addr,
		grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(dialer))
	if err != nil {
		return nil, err
	}
	return &containerdMetricsClient{conn: conn, tasks: tasks.NewTasksClient(conn)}, nil
}

func (c *containerdMetricsClient) blockIO(id string) (int64, int64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), containerdMetricsTimeout)
	defer cancel()
	// The CRI plugin stores its tasks in containerd's k8s.io namespace.
	ctx = metadata.AppendToOutgoingContext(ctx, "containerd-namespace", "k8s.io")
	resp, err := c.tasks.Metrics(ctx, &tasks.MetricsRequest{Filters: []string{"id==" + id}})
	if err != nil {
		return 0, 0, err
	}
	for _, metric := range resp.GetMetrics() {
		if metric.GetID() == id {
			return decodeContainerdBlockIO(metric.GetData())
		}
	}
	return 0, 0, fmt.Errorf("containerd task metrics unavailable")
}

func decodeContainerdBlockIO(data *anypb.Any) (read, write int64, err error) {
	if data == nil {
		return 0, 0, fmt.Errorf("containerd task metrics missing data")
	}
	add := func(total *int64, value uint64) error {
		if value > uint64(math.MaxInt64-*total) {
			return fmt.Errorf("containerd IO byte counter overflows int64")
		}
		*total += int64(value)
		return nil
	}
	// MessageIs also accepts containerd's bare protobuf type names.
	switch {
	case data.MessageIs(&v1.Metrics{}):
		var stats v1.Metrics
		if err = proto.Unmarshal(data.Value, &stats); err != nil {
			return 0, 0, err
		}
		var hasRead, hasWrite bool
		for _, entry := range stats.GetBlkio().GetIoServiceBytesRecursive() {
			switch strings.ToLower(entry.GetOp()) {
			case "read":
				hasRead = true
				err = add(&read, entry.GetValue())
			case "write":
				hasWrite = true
				err = add(&write, entry.GetValue())
			}
			if err != nil {
				return 0, 0, err
			}
		}
		if !hasRead || !hasWrite {
			return 0, 0, fmt.Errorf("containerd blkio read/write stats unavailable")
		}
	case data.MessageIs(&v2.Metrics{}):
		var stats v2.Metrics
		if err = proto.Unmarshal(data.Value, &stats); err != nil {
			return 0, 0, err
		}
		// An empty list can also mean io.stat could not be read.
		if len(stats.GetIo().GetUsage()) == 0 {
			return 0, 0, fmt.Errorf("containerd IO stats unavailable")
		}
		for _, entry := range stats.Io.Usage {
			if err = add(&read, entry.GetRbytes()); err != nil {
				return 0, 0, err
			}
			if err = add(&write, entry.GetWbytes()); err != nil {
				return 0, 0, err
			}
		}
	default:
		return 0, 0, fmt.Errorf("unsupported containerd task metrics type")
	}
	return read, write, nil
}
