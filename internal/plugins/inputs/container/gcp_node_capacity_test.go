// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package container

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/hashicorp/golang-lru/v2/simplelru"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	containerruntime "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/container/runtime"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

type cloudStatsRuntime struct {
	containerruntime.ContainerRuntime
	top *containerruntime.ContainerTop
}

type cloudNodeAPIServer struct {
	mu       sync.Mutex
	nodes    map[string]*corev1.Node
	requests []string
	denied   bool
}

func newCloudNodeTestClient(t *testing.T, nodes ...*corev1.Node) (*kubernetes.Clientset, *cloudNodeAPIServer) {
	t.Helper()
	state := &cloudNodeAPIServer{nodes: make(map[string]*corev1.Node)}
	for _, node := range nodes {
		state.nodes[node.Name] = node
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		state.mu.Lock()
		defer state.mu.Unlock()
		name := strings.TrimPrefix(r.URL.Path, "/api/v1/nodes/")
		state.requests = append(state.requests, name)
		w.Header().Set("Content-Type", "application/json")
		if state.denied {
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(metav1.Status{Status: "Failure", Reason: metav1.StatusReasonForbidden, Code: http.StatusForbidden})
			return
		}
		node, ok := state.nodes[name]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(metav1.Status{Status: "Failure", Reason: metav1.StatusReasonNotFound, Code: http.StatusNotFound})
			return
		}
		_ = json.NewEncoder(w).Encode(node)
	}))
	t.Cleanup(server.Close)
	client, err := kubernetes.NewForConfig(&rest.Config{Host: server.URL})
	require.NoError(t, err)
	return client, state
}

func (r cloudStatsRuntime) ContainerTop(string) (*containerruntime.ContainerTop, error) {
	return r.top, nil
}

func cloudCapacityNode(name, cpu, memory string) *corev1.Node {
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Status: corev1.NodeStatus{
			Capacity: corev1.ResourceList{
				corev1.ResourceCPU: resource.MustParse(cpu), corev1.ResourceMemory: resource.MustParse(memory),
			},
			Allocatable: corev1.ResourceList{
				corev1.ResourceCPU: resource.MustParse("1"), corev1.ResourceMemory: resource.MustParse("1Gi"),
			},
		},
	}
}

func TestGCPCloudNodeCapacityPoints(t *testing.T) {
	for _, tc := range []struct {
		name, cpu, memory                        string
		podUnavailable, unscheduled, nodeMissing bool
		cpuMissing, memoryMissing                bool
		zero                                     bool
		wantCPU, wantMemory                      bool
	}{
		{name: "capacity rather than allocatable", cpu: "8", memory: "32Gi", wantCPU: true, wantMemory: true},
		{name: "missing usage still reports capacity", cpu: "8", memory: "32Gi", cpuMissing: true, memoryMissing: true, wantCPU: true, wantMemory: true},
		{name: "real zero", cpu: "8", memory: "32Gi", zero: true, wantCPU: true, wantMemory: true},
		{name: "cpu usage missing independently", cpu: "8", memory: "32Gi", cpuMissing: true, wantCPU: true, wantMemory: true},
		{name: "memory usage missing independently", cpu: "8", memory: "32Gi", memoryMissing: true, wantCPU: true, wantMemory: true},
		{name: "invalid cpu", cpu: "0", memory: "32Gi", wantMemory: true},
		{name: "fractional cpu", cpu: "1500m", memory: "32Gi", wantMemory: true},
		{name: "invalid memory", cpu: "8", memory: "-1", wantCPU: true},
		{name: "overflowing memory", cpu: "8", memory: "9223372036854775808", wantCPU: true},
		{name: "pod unavailable", cpu: "8", memory: "32Gi", podUnavailable: true},
		{name: "pod unscheduled", cpu: "8", memory: "32Gi", unscheduled: true},
		{name: "node missing", cpu: "8", memory: "32Gi", nodeMissing: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, server := newCloudNodeTestClient(t, cloudCapacityNode("node-a", tc.cpu, tc.memory))
			cache, err := newCloudNodeCapacityCache(client.CoreV1().Nodes())
			require.NoError(t, err)
			pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{UID: "pod-uid"}, Spec: corev1.PodSpec{
				NodeName: "node-a", Containers: []corev1.Container{{Name: "app", Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1"), corev1.ResourceMemory: resource.MustParse("2Gi")},
					Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2"), corev1.ResourceMemory: resource.MustParse("4Gi")},
				}}},
			}}
			if tc.unscheduled {
				pod.Spec.NodeName = ""
			}
			if tc.nodeMissing {
				pod.Spec.NodeName = "missing-node"
			}
			provider := staticPodMetadataProvider{pod: pod}
			if tc.podUnavailable {
				provider = staticPodMetadataProvider{err: errors.New("pod not found")}
			}
			top := &containerruntime.ContainerTop{
				CPUPercent: 40, CPUUsageMillicores: 400, MemoryWorkingSet: 1 << 30,
				CPULimitMillicores: 2000, MemoryLimitInBytes: 4 << 30,
				CPUCapacityMissing: true, CPUUsageMissing: tc.cpuMissing, MemoryUsageMissing: tc.memoryMissing,
			}
			if tc.zero {
				top.CPUPercent, top.CPUUsageMillicores, top.MemoryWorkingSet = 0, 0, 0
			}
			collector := &containerCollector{
				runtime: cloudStatsRuntime{top: top}, podMetadata: provider, cloudNodeCapacity: cache,
				leaderOnly: true, ptsTime: time.Now(), localNodeName: "unrelated-node",
			}
			item := &containerruntime.Container{ID: "cloud/app", Name: "app", RuntimeName: containerruntime.CloudMonitoringRuntime,
				Labels: map[string]string{"io.kubernetes.container.name": "app", "io.kubernetes.pod.name": "pod-a", "io.kubernetes.pod.namespace": "default"},
			}
			for _, build := range []func(context.Context, *containerruntime.Container) *point.Point{collector.buildMetricPoints, collector.buildObjectPoint} {
				pt := build(context.Background(), item)
				assert.Equal(t, containerruntime.CloudMonitoringRuntime, pt.KVs().GetTag("container_runtime"))
				for key := range pt.MapTags() {
					assert.Contains(t, []string{
						"container_id", "container_name", "container_runtime", "container_runtime_version",
						"container_runtime_name", "container_type", "namespace", "pod_name", "pod_uid",
						"host", "name", "state", "image",
					}, key, "capacity enrichment must not introduce source tags")
				}
				assert.Equal(t, tc.wantCPU, pt.Get("cpu_numbers") != nil)
				assert.Equal(t, tc.wantMemory, pt.Get("mem_capacity") != nil)
				assert.Equal(t, tc.wantCPU && !tc.cpuMissing, pt.Get("cpu_usage_base100") != nil)
				assert.Equal(t, tc.wantMemory && !tc.memoryMissing, pt.Get("mem_used_percent") != nil)
				assert.Equal(t, !tc.cpuMissing, pt.Get("cpu_usage") != nil)
				assert.Equal(t, !tc.memoryMissing, pt.Get("mem_usage") != nil)
				assert.Equal(t, !tc.cpuMissing, pt.Get("cpu_usage_base_limit") != nil)
				assert.Equal(t, !tc.memoryMissing, pt.Get("mem_used_percent_base_limit") != nil)
				if !tc.podUnavailable {
					assert.Equal(t, !tc.cpuMissing, pt.Get("cpu_usage_base_request") != nil)
					assert.Equal(t, !tc.memoryMissing, pt.Get("mem_used_percent_base_request") != nil)
				}
				if tc.name == "capacity rather than allocatable" {
					assert.EqualValues(t, 8, pt.Get("cpu_numbers"))
					assert.EqualValues(t, int64(32<<30), pt.Get("mem_capacity"))
					assert.Equal(t, 5.0, pt.Get("cpu_usage_base100"))
					assert.Equal(t, 3.125, pt.Get("mem_used_percent"))
					assert.Equal(t, 20.0, pt.Get("cpu_usage_base_limit"))
					assert.Equal(t, 40.0, pt.Get("cpu_usage_base_request"))
				}
				if tc.zero {
					assert.Equal(t, 0.0, pt.Get("cpu_usage_base100"))
					assert.Equal(t, 0.0, pt.Get("mem_used_percent"))
				}
			}
			wantRequests := 1
			if tc.podUnavailable || tc.unscheduled {
				wantRequests = 0
			}
			assert.Len(t, server.requests, wantRequests, "metric and object collection must share the node cache")
			assert.Zero(t, top.CPUCores, "cached runtime stats must not be modified")
		})
	}
}

func TestGCPCloudNodeCapacityExpiryAndDeniedPermission(t *testing.T) {
	now := time.Now()
	client, server := newCloudNodeTestClient(t, cloudCapacityNode("node-a", "8", "32Gi"))
	cache, err := newCloudNodeCapacityCache(client.CoreV1().Nodes())
	require.NoError(t, err)
	cache.now = func() time.Time { return now }
	assert.EqualValues(t, 8, cache.get(context.Background(), "node-a").cpu)
	server.mu.Lock()
	server.denied = true
	server.mu.Unlock()
	now = now.Add(cloudNodeCapacityTTL - time.Second)
	assert.EqualValues(t, 8, cache.get(context.Background(), "node-a").cpu)
	now = now.Add(time.Second)
	assert.Equal(t, cloudNodeCapacity{}, cache.get(context.Background(), "node-a"), "expired capacity must not survive a failed refresh")
	server.mu.Lock()
	server.denied = false
	server.nodes["node-a"] = cloudCapacityNode("node-a", "16", "64Gi")
	server.mu.Unlock()
	assert.Equal(t, cloudNodeCapacity{}, cache.get(context.Background(), "node-a"), "permission errors are cached briefly")
	assert.Len(t, server.requests, 2)
	now = now.Add(cloudNodeCapacityErrorTTL)
	assert.EqualValues(t, 16, cache.get(context.Background(), "node-a").cpu)
	assert.Len(t, server.requests, 3, "permission recovery must retry without restarting")
}

func TestGCPCloudNodeCapacityConcurrentAndBounded(t *testing.T) {
	client, server := newCloudNodeTestClient(t, cloudCapacityNode("node-a", "8", "32Gi"), cloudCapacityNode("node-b", "4", "16Gi"), cloudCapacityNode("node-c", "2", "8Gi"))
	cache, err := newCloudNodeCapacityCache(client.CoreV1().Nodes())
	require.NoError(t, err)
	cache.entries, err = simplelru.NewLRU[string, cloudNodeCapacityEntry](2, nil)
	require.NoError(t, err)
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Go(func() { assert.EqualValues(t, 8, cache.get(context.Background(), "node-a").cpu) })
	}
	wg.Wait()
	assert.Len(t, server.requests, 1)
	for _, name := range []string{"node-b", "node-a", "node-c", "node-b"} {
		cache.get(context.Background(), name)
	}
	assert.Len(t, server.requests, 4)
	assert.Equal(t, 2, cache.entries.Len())
}

func TestContainerNonCloudStatsRemainCompatible(t *testing.T) {
	collector := &containerCollector{runtime: cloudStatsRuntime{top: &containerruntime.ContainerTop{}}}
	pt := collector.buildMetricPoints(context.Background(), &containerruntime.Container{RuntimeName: "containerd"})
	assert.EqualValues(t, 0, pt.Get("cpu_numbers"))
	assert.Equal(t, 0.0, pt.Get("cpu_usage"))
	assert.EqualValues(t, 0, pt.Get("mem_usage"))
}

func TestGCPCloudNodeCapacityShutdown(t *testing.T) {
	started := make(chan struct{}, 1)
	canceled := make(chan struct{}, 1)
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		started <- struct{}{}
		<-r.Context().Done()
		canceled <- struct{}{}
	}))
	defer server.Close()
	client, err := kubernetes.NewForConfig(&rest.Config{Host: server.URL})
	require.NoError(t, err)
	cache, err := newCloudNodeCapacityCache(client.CoreV1().Nodes())
	require.NoError(t, err)
	stop := make(chan interface{})
	var once sync.Once
	stopRequests := func() { once.Do(func() { close(stop) }) }
	defer stopRequests()
	cache.stop = stop
	finished := make(chan cloudNodeCapacity, 33)
	go func() { finished <- cache.get(context.Background(), "node-a") }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("node request did not start")
	}
	// Waiters for the same node must exit without issuing another request.
	for i := 0; i < 32; i++ {
		go func() { finished <- cache.get(context.Background(), "node-a") }()
	}
	stopRequests()
	deadline := time.After(2 * time.Second)
	for i := 0; i < 33; i++ {
		select {
		case result := <-finished:
			assert.Equal(t, cloudNodeCapacity{}, result)
		case <-deadline:
			t.Fatal("capacity lookup did not stop promptly")
		}
	}
	select {
	case <-canceled:
	case <-deadline:
		t.Fatal("in-flight Node GET was not canceled")
	}
	assert.Equal(t, cloudNodeCapacity{}, cache.get(context.Background(), "node-b"))
	assert.Equal(t, int64(1), requests.Load())
	assert.Zero(t, cache.entries.Len(), "shutdown must not cache a lookup failure")
}
