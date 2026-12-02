// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package container

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/container/filter"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/container/runtime"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	loggingv1alpha1 "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/kubernetes/pkg/apis/datakits/v1alpha1"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/kubernetes/pkg/labels"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/logtail"
)

func testLoggingDefaults() *loggingDefaults {
	return &loggingDefaults{
		feeder:         dkio.DefaultFeeder(),
		setLabelAsTags: func(map[string]string) map[string]string { return nil },
	}
}

func testContainerLogInfo() *containerLogInfo {
	return &containerLogInfo{
		containerID:   "cid-test",
		containerName: "test-container",
		runtime:       "docker",
		image:         "repo/test:latest",
		logPath:       "/tmp/test.log",
		podNamespace:  "default",
		podName:       "pod-a",
	}
}

func taskCount(c *containerLogCoordinator) int {
	return len(c.containerTasks)
}

func TestAddTaskRollbackWhenFiltered(t *testing.T) {
	coordinator := newContainerLogCoordinator(testLoggingDefaults())

	coordinator.addTask("cid-test", testContainerLogInfo(), "", true)

	require.Equal(t, 0, taskCount(coordinator))
}

func TestAddTaskRollbackOnParseError(t *testing.T) {
	coordinator := newContainerLogCoordinator(testLoggingDefaults())

	coordinator.addTask("cid-test", testContainerLogInfo(), "[", false)

	require.Equal(t, 0, taskCount(coordinator))
}

func TestAddTaskRollbackWhenAllDisabled(t *testing.T) {
	coordinator := newContainerLogCoordinator(testLoggingDefaults())

	coordinator.addTask("cid-test", testContainerLogInfo(), `[{"disable":true}]`, false)

	require.Equal(t, 0, taskCount(coordinator))
}

func TestAddTaskPreservesUnchangedPath(t *testing.T) {
	t.Setenv("HOST_ROOT", "/")
	coordinator := newContainerLogCoordinator(testLoggingDefaults())
	info := testContainerLogInfo()
	info.mergedDir = t.TempDir()
	const primary = `{"type":"file","path":"/app.log"}`
	const secondary = `{"type":"file","path":"/extra.log"}`
	coordinator.addTask(info.containerID, info, "["+primary+"]", false)
	t.Cleanup(func() { coordinator.removeTask(info.containerID) })

	task := coordinator.containerTasks[info.containerID]
	original := task.tailers["/app.log"].tailer
	require.NotNil(t, original)

	coordinator.addTask(info.containerID, info, "["+primary+","+secondary+"]", false)
	require.Len(t, task.tailers, 2)
	require.Same(t, original, task.tailers["/app.log"].tailer)

	coordinator.addTask(info.containerID, info, "["+primary+"]", false)
	require.Len(t, task.tailers, 1)
	require.Same(t, original, task.tailers["/app.log"].tailer)

	coordinator.addTask(info.containerID, info, "", true)
	require.Empty(t, task.tailers) // Former explicit config now falls back to filtering.
}

func TestContainerLogsDrainRemovedFileUnderHostRoot(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOST_ROOT", root)
	t.Setenv("KUBERNETES_SERVICE_PORT", "443")
	info := testContainerLogInfo()
	info.mergedDir = "/var/lib/docker/overlay2/test/merged"
	stdout := filepath.Join(root, info.logPath)
	file := filepath.Join(root, info.mergedDir, "app.log")
	appendLine := func(path, line string) {
		t.Helper()
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		require.NoError(t, err)
		_, err = f.WriteString(line + "\n")
		require.NoError(t, f.Close())
		require.NoError(t, err)
	}
	require.NoError(t, os.MkdirAll(filepath.Dir(stdout), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
	appendLine(stdout, `{"log":"stdout-open\n","stream":"stdout"}`)
	appendLine(file, "file-open")

	feeder := dkio.NewMockedFeeder()
	defaults := testLoggingDefaults()
	defaults.feeder = feeder
	defaults.fileFromBeginning = true
	c := newContainerLogCoordinator(defaults)
	t.Cleanup(func() {
		c.removeTask(info.containerID)
		require.NoError(t, containerLogTailerG.Wait())
	})
	c.addTask(info.containerID, info, `[{"type":"stdout"},{"type":"file","path":"/app.log"}]`, false)
	require.Contains(t, c.containerTasks, info.containerID)
	task := c.containerTasks[info.containerID]
	stdoutTailer := task.tailers[info.logPath].tailer
	first, err := feeder.NPoints(2, 5*time.Second)
	require.NoError(t, err)

	appendLine(file, "file-last")
	c.addTask(info.containerID, info, `[{"type":"stdout"}]`, false)
	require.NotContains(t, task.tailers, "/app.log")
	require.Same(t, stdoutTailer, task.tailers[info.logPath].tailer)
	appendLine(stdout, `{"log":"stdout-after-removal\n","stream":"stdout"}`)
	last, err := feeder.NPoints(2, 5*time.Second)
	require.NoError(t, err)
	c.removeTask(info.containerID)
	require.NoError(t, containerLogTailerG.Wait())

	var messages []string
	for _, pt := range append(first, last...) {
		message, ok := pt.GetS("message")
		require.True(t, ok)
		messages = append(messages, message)
	}
	require.ElementsMatch(t, []string{"stdout-open", "file-open", "file-last", "stdout-after-removal"}, messages)
	_, err = feeder.AnyPoints(10 * time.Millisecond)
	require.ErrorIs(t, err, dkio.ErrTimeout)
}

func TestAddTaskKeepsExistingTailerOnInvalidUpdate(t *testing.T) {
	t.Setenv("HOST_ROOT", "/")
	coordinator := newContainerLogCoordinator(testLoggingDefaults())
	info := testContainerLogInfo()
	info.logPath = filepath.Join(t.TempDir(), "container.log")
	coordinator.addTask(info.containerID, info, "", false)
	t.Cleanup(func() { coordinator.removeTask(info.containerID) })

	task := coordinator.containerTasks[info.containerID]
	original := task.tailers[info.logPath].tailer
	require.NotNil(t, original)
	for _, input := range []string{
		`[`,
		`[null]`,
		`[{"type":"file","path":"/new.log"}]`, // Missing volume and rootfs mapping.
	} {
		coordinator.addTask(info.containerID, info, input, false)
		require.Len(t, task.tailers, 1)
		require.Same(t, original, task.tailers[info.logPath].tailer)
	}
	info.mergedDir = t.TempDir()
	coordinator.addTask(info.containerID, info, `[{"type":"file","path":"/replacement.log","character_encoding":"invalid-encoding"}]`, false)
	require.Len(t, task.tailers, 1)
	require.Same(t, original, task.tailers[info.logPath].tailer)

	coordinator.addTask(info.containerID, info, "null", false)
	require.Empty(t, task.tailers)
}

func TestAddTaskRefreshesDefaultConfigAfterPodMetadataBecomesAvailable(t *testing.T) {
	defaults := testLoggingDefaults()
	defaults.setLabelAsTags = func(labels map[string]string) map[string]string { return labels }
	coordinator := newContainerLogCoordinator(defaults)

	initialInfo := testContainerLogInfo()
	initialInfo.logPath = filepath.Join(t.TempDir(), "container.log")
	initialInfo.podMetadataUnavailable = true
	coordinator.addTask(initialInfo.containerID, initialInfo, "", false)
	t.Cleanup(func() { coordinator.removeTask(initialInfo.containerID) })
	task := coordinator.containerTasks[initialInfo.containerID]
	require.Len(t, task.tailers, 1)
	initialHash := task.tailers[initialInfo.logPath].configHash

	enrichedInfo := *initialInfo
	enrichedInfo.podLabels = map[string]string{"app": "example"}
	enrichedInfo.podMetadataUnavailable = false

	coordinator.addTask(initialInfo.containerID, &enrichedInfo, "", false)

	require.Same(t, &enrichedInfo, task.info)
	require.NotEqual(t, initialHash, task.tailers[initialInfo.logPath].configHash)
}

func TestContainerLogOutputChangesWhenCRDBecomesAvailable(t *testing.T) {
	coordinator := newContainerLogCoordinator(testLoggingDefaults())
	info := testContainerLogInfo()
	info.logPath = filepath.Join(t.TempDir(), "stdout.log")
	info.podMetadataUnavailable = true
	coordinator.addTask(info.containerID, info, "", false)
	t.Cleanup(func() { coordinator.removeTask(info.containerID) })
	task := coordinator.containerTasks[info.containerID]
	require.NotNil(t, task)
	initial := task.tailers[info.logPath]
	require.NotNil(t, initial.tailer)

	rule := &loggingv1alpha1.ClusterLoggingConfig{}
	rule.Spec.Configs = []loggingv1alpha1.Config{{OutputCategories: []string{"security_logging"}}}
	crd, err := newCRDLoggingConfig("audit", rule)
	require.NoError(t, err)
	coordinator.updateCRDLoggingConfig("audit", crd)
	ready := *info
	ready.podMetadataUnavailable = false
	coordinator.addTask(info.containerID, &ready, "", false)
	configs, err := coordinator.matchCRDConfigs(task)
	require.NoError(t, err)
	require.Len(t, configs, 1)
	require.Equal(t, logtail.SecurityOnly, configs[0].OutputCategories)
	current := task.tailers[info.logPath]
	require.Equal(t, configs[0].getStructHash(), current.configHash)
	require.NotEqual(t, initial.configHash, current.configHash)
	require.Same(t, initial.tailer, current.tailer)

	coordinator.addTask(info.containerID, info, "", false)
	require.Equal(t, current, task.tailers[info.logPath])
}

func TestAddTaskPreservesCustomTailerWhenPodMetadataUnavailable(t *testing.T) {
	t.Setenv("HOST_ROOT", "/")
	coordinator := newContainerLogCoordinator(testLoggingDefaults())
	info := testContainerLogInfo()
	info.logPath = filepath.Join(t.TempDir(), "container.log")
	info.mergedDir = t.TempDir()
	info.podLabels = map[string]string{"app": "example"}

	const annotationConfig = `[{"type":"file","path":"/custom/app.log","source":"custom"}]`
	coordinator.addTask(info.containerID, info, annotationConfig, false)
	t.Cleanup(func() { coordinator.removeTask(info.containerID) })

	task := coordinator.containerTasks[info.containerID]
	require.NotNil(t, task)
	require.Len(t, task.tailers, 1)
	originalTailer := task.tailers["/custom/app.log"].tailer

	cacheMissInfo := *info
	cacheMissInfo.podLabels = nil
	cacheMissInfo.podMetadataUnavailable = true
	coordinator.addTask(info.containerID, &cacheMissInfo, "", false)

	require.Same(t, info, task.info)
	require.Len(t, task.tailers, 1)
	require.Same(t, originalTailer, task.tailers["/custom/app.log"].tailer)
}

func TestAddTaskPreservesPodMetadataWithEnvConfigOnCacheMiss(t *testing.T) {
	defaults := testLoggingDefaults()
	defaults.setLabelAsTags = func(labels map[string]string) map[string]string { return labels }
	coordinator := newContainerLogCoordinator(defaults)
	info := testContainerLogInfo()
	info.logPath = filepath.Join(t.TempDir(), "container.log")
	info.podLabels = map[string]string{"app": "example"}

	const envConfig = `[{"source":"custom"}]`
	coordinator.addTask(info.containerID, info, envConfig, false)
	t.Cleanup(func() { coordinator.removeTask(info.containerID) })

	task := coordinator.containerTasks[info.containerID]
	require.NotNil(t, task)
	require.Len(t, task.tailers, 1)
	originalTailer := task.tailers[info.logPath].tailer

	cacheMissInfo := *info
	cacheMissInfo.podLabels = nil
	cacheMissInfo.podMetadataUnavailable = true
	coordinator.addTask(info.containerID, &cacheMissInfo, envConfig, false)

	require.Same(t, info, task.info)
	require.Same(t, originalTailer, task.tailers[info.logPath].tailer)
}

func TestCRDSelectorDistinguishesUnknownAndEmptyLabels(t *testing.T) {
	selector, err := labels.Parse("!app")
	require.NoError(t, err)
	coordinator := newContainerLogCoordinator(testLoggingDefaults())
	task := &containerLogTask{containerID: "cid-test", info: testContainerLogInfo()}
	crd := &crdLoggingConfig{podLabelSelector: "!app", podLabelSelectorMatch: selector}

	require.False(t, coordinator.matchesCRDConfig(task, crd))
	task.info.podLabels = map[string]string{}
	require.True(t, coordinator.matchesCRDConfig(task, crd))
}

func TestAddTaskDoesNotStoreConfigWhenTailerCreationFails(t *testing.T) {
	coordinator := newContainerLogCoordinator(testLoggingDefaults())
	info := testContainerLogInfo()
	info.logPath = "["

	coordinator.addTask(info.containerID, info, "", false)
	coordinator.addTask(info.containerID, info, "", false)

	task := coordinator.containerTasks[info.containerID]
	require.Nil(t, task)
}

func TestRemoveTaskDeletesFromMap(t *testing.T) {
	coordinator := newContainerLogCoordinator(testLoggingDefaults())
	coordinator.containerTasks["cid-test"] = &containerLogTask{
		containerID: "cid-test",
	}

	coordinator.removeTask("cid-test")

	require.Equal(t, 0, taskCount(coordinator))
}

type loggingTestRuntime struct {
	runtime.ContainerRuntime
	list []*runtime.Container
	err  error
}

func (r *loggingTestRuntime) ListContainers() ([]*runtime.Container, error) {
	return r.list, r.err
}

func TestLoggingDiscoveryKeepsTasksFromOtherEndpoints(t *testing.T) {
	coordinator := newContainerLogCoordinator(testLoggingDefaults())
	logFilter, err := filter.NewFilter(nil, nil)
	require.NoError(t, err)
	item := &runtime.Container{ID: "shared", Name: "app", RuntimeName: runtime.DockerRuntime,
		LogPath: filepath.Join(t.TempDir(), "app.log")}
	rtA := &loggingTestRuntime{list: []*runtime.Container{item}}
	rtB := &loggingTestRuntime{list: []*runtime.Container{item}}
	a := &containerCollector{runtime: rtA, logEndpoint: "A", enableCollectLogging: true, logCoordinator: coordinator, logFilter: logFilter}
	b := &containerCollector{runtime: rtB, logEndpoint: "B", enableCollectLogging: true, logCoordinator: coordinator, logFilter: logFilter}

	b.gatherLogging("initial")
	task := coordinator.containerTasks[item.ID]
	require.NotNil(t, task)
	original := task.tailers[item.LogPath].tailer
	require.NotNil(t, original)
	t.Cleanup(func() { coordinator.removeTask(item.ID) })

	a.gatherLogging("initial")
	require.Same(t, original, coordinator.containerTasks[item.ID].tailers[item.LogPath].tailer)

	rtA.list = nil
	a.gatherLogging("ticker")
	require.Same(t, original, coordinator.containerTasks[item.ID].tailers[item.LogPath].tailer)

	rtB.list, rtB.err = nil, errors.New("runtime unavailable")
	b.gatherLogging("ticker")
	require.Same(t, original, coordinator.containerTasks[item.ID].tailers[item.LogPath].tailer)

	rtB.err = nil
	rtB.list = []*runtime.Container{{ID: item.ID, InspectFailed: true}}
	b.gatherLogging("ticker")
	require.Same(t, original, coordinator.containerTasks[item.ID].tailers[item.LogPath].tailer)

	rtB.list = nil
	b.gatherLogging("ticker")
	require.Empty(t, coordinator.containerTasks)
}

func TestRequestLoggingScanBroadcastAndMerge(t *testing.T) {
	coordinator := newContainerLogCoordinator(testLoggingDefaults())
	first := coordinator.registerLoggingScanSignal()
	second := coordinator.registerLoggingScanSignal()

	coordinator.requestLoggingScan()
	coordinator.requestLoggingScan()

	require.Len(t, first, 1)
	require.Len(t, second, 1)
}
