// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package container

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/cache"
)

func runningPod(rv, containerID string, restarts int32) *corev1.Pod {
	return &corev1.Pod{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{Name: "app", Namespace: "default", UID: "app", ResourceVersion: rv},
		Spec:       corev1.PodSpec{NodeName: "node-a"},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{{
				Name:         "app",
				ContainerID:  containerID,
				RestartCount: restarts,
				State:        corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
			}},
		},
	}
}

// TestPodWatcherScansOnContainerRestart: when a container restarts inside a
// pod that stays Running (crash, OOM kill, failed liveness probe), the new
// container ID gets a new log file. The pod phase does not change, so the
// restart used to be found only by the next periodic scan (60 s by default),
// and a busy container rotates log files away in that window.
func TestPodWatcherScansOnContainerRestart(t *testing.T) {
	requirePodUpdateScan(t, runningPod("2", "containerd://second", 1))
}

func TestPodWatcherScansOnEphemeralContainerStart(t *testing.T) {
	pod := runningPod("2", "containerd://first", 0)
	pod.Status.EphemeralContainerStatuses = []corev1.ContainerStatus{{
		Name: "debug", ContainerID: "containerd://debug",
		State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
	}}
	requirePodUpdateScan(t, pod)
	require.False(t, hasNewRunningContainer(pod, pod), "an already running ephemeral container must not trigger another scan")
}

func requirePodUpdateScan(t *testing.T, updated *corev1.Pod) {
	t.Helper()
	sendUpdate := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if req.URL.Query().Get("watch") == "true" {
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			select {
			case <-sendUpdate:
				_ = json.NewEncoder(w).Encode(&metav1.WatchEvent{Type: "MODIFIED",
					Object: runtime.RawExtension{Object: updated}})
				w.(http.Flusher).Flush()
			case <-req.Context().Done():
				return
			}
			<-req.Context().Done()
			return
		}
		_ = json.NewEncoder(w).Encode(&corev1.PodList{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PodList"},
			ListMeta: metav1.ListMeta{ResourceVersion: "1"},
			Items:    []corev1.Pod{*runningPod("1", "containerd://first", 0)}})
	}))
	t.Cleanup(server.Close)

	client, err := kubernetes.NewForConfig(&rest.Config{Host: server.URL})
	require.NoError(t, err)
	watcher := newPodWatcher(client, newContainerLogCoordinator(nil), "node-a")
	t.Cleanup(watcher.stop)
	go watcher.informer.Run(watcher.stopCh)
	require.True(t, cache.WaitForCacheSync(watcher.stopCh, watcher.informer.HasSynced))

	// The initial Add schedules scans at 0, 1 and 3 s; consume them.
	require.Eventually(t, func() bool { return watcher.queue.Len() == len(podLoggingScanRetryDelays) },
		5*time.Second, 10*time.Millisecond)
	for range podLoggingScanRetryDelays {
		item, _ := watcher.queue.Get()
		watcher.queue.Done(item)
	}
	require.Zero(t, watcher.queue.Len())

	close(sendUpdate)
	require.Eventually(t, func() bool { return watcher.queue.Len() > 0 }, 2*time.Second, 10*time.Millisecond,
		"a new running container ID must request a logging scan")
}
