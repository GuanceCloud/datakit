// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package container

import (
	"context"
	"fmt"
	"time"

	"github.com/GuanceCloud/cliutils/logger"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/config"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/container/filter"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	k8sclient "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/kubernetes/client"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/container/kubernetes"
)

var l = logger.DefaultSLogger(inputName)

type Collector interface {
	StartCollect()
}

func newCollectors(ipt *Input) []Collector {
	collectors := newContainerCollectors(ipt)

	if datakit.Docker && config.IsKubernetes() {
		if k8sCollector, err := newK8sCollectors(ipt); err != nil {
			l.Errorf("failed to init k8s collector: %s", err)
		} else {
			collectors = append(collectors, k8sCollector)
		}
	}

	return collectors
}

func newContainerCollectors(ipt *Input) []Collector {
	var collectors []Collector
	var waitingEndpoints []string

	if ipt.GCPCloudAPIEnabled {
		return newGCPCloudCollectors(ipt)
	}

	if config.IsECSFargate() {
		collector, err := createECSFargateCollector(ipt)
		if err != nil {
			l.Errorf("failed to create ECS Fargate collector: %s", err)
			return collectors
		}
		collectors = append(collectors, collector)
		return collectors
	}

	logCoordinator := newLogCoordinator(ipt)
	podMetadata := createK8sClientIfNeeded(ipt, logCoordinator)

	for _, endpoint := range ipt.Endpoints {
		collector, err := createContainerCollector(ipt, endpoint, podMetadata, logCoordinator)
		if err != nil {
			l.Warnf("failed to create collector for endpoint %s: %s", endpoint, err)
			if isRuntimeConnectionError(err) {
				waitingEndpoints = append(waitingEndpoints, endpoint)
			}
			continue
		}
		collectors = append(collectors, collector)
	}
	if len(collectors) == 0 && len(waitingEndpoints) != 0 {
		collectors = append(collectors, newRuntimeWaitingCollector(waitingEndpoints, func(endpoint string) (Collector, error) {
			return createContainerCollector(ipt, endpoint, podMetadata, logCoordinator)
		}))
	}

	return collectors
}

const runtimeWaitInterval = 10 * time.Second

// runtimeWaitingCollector occupies the container collector slot until one
// configured runtime is ready, then hands control to the real collector.
type runtimeWaitingCollector struct {
	endpoints []string
	create    func(string) (Collector, error)
	interval  time.Duration
	stop      <-chan interface{}
}

func newRuntimeWaitingCollector(endpoints []string, create func(string) (Collector, error)) Collector {
	return &runtimeWaitingCollector{
		endpoints: endpoints,
		create:    create,
		interval:  runtimeWaitInterval,
		stop:      datakit.Exit.Wait(),
	}
}

func (c *runtimeWaitingCollector) StartCollect() {
	endpoints := append([]string(nil), c.endpoints...)
	attempts := 0
	ticker := time.NewTicker(c.interval)
	defer ticker.Stop()

	for {
		select {
		case <-c.stop:
			return
		case <-ticker.C:
		}

		attempts++
		remaining := endpoints[:0]
		for _, endpoint := range endpoints {
			collector, err := c.create(endpoint)
			if err == nil {
				l.Infof("runtime at %s recovered", endpoint)
				collector.StartCollect()
				return
			}
			if !isRuntimeConnectionError(err) {
				l.Infof("stop retrying runtime at %s: %s", endpoint, err)
				continue
			}
			remaining = append(remaining, endpoint)
			if attempts%3 == 0 {
				l.Warnf("runtime at %s is still unavailable: %s", endpoint, err)
			}
		}
		endpoints = remaining
		if len(endpoints) == 0 {
			return
		}
	}
}

func newGCPCloudCollectors(ipt *Input) []Collector {
	var collectors []Collector

	if !config.IsKubernetes() {
		l.Errorf("gcp cloud api mode requires kubernetes")
		return collectors
	}

	ctx, cancel := cloudCollectionContext(context.Background())
	defer cancel()
	if err := resolveGCPCloudConfigWithRetry(ctx, ipt, newGCPMetadataClient(), 30*time.Second); err != nil {
		l.Errorf("failed to resolve GKE cloud configuration: %s", err)
		return collectors
	}
	l.Infof("GKE cloud configuration: project=%s, cluster=%s, location=%s",
		ipt.GCPProjectID, ipt.GCPClusterName, ipt.GCPClusterLocation)

	k8sClient := createK8sClientForCloud()
	httpClient := newGCPHTTPClient()

	if ipt.EnableGCPCloudMonitoring {
		collector, err := newGCPCloudMonitoringCollector(ipt, httpClient, k8sClient)
		if err != nil {
			l.Errorf("failed to create GCP Cloud Monitoring collector: %s", err)
		} else {
			collectors = append(collectors, collector)
		}
	}

	if ipt.EnableGCPCloudLogging {
		collector, err := newGCPCloudLoggingCollector(ipt, httpClient, k8sClient)
		if err != nil {
			l.Errorf("failed to create GCP Cloud Logging collector: %s", err)
		} else {
			collectors = append(collectors, collector)
		}
	}

	return collectors
}

func createK8sClientForCloud() k8sclient.Client {
	if !datakit.Docker || !config.IsKubernetes() {
		return nil
	}

	client, err := k8sclient.NewKubernetesClientInCluster(k8sclient.ComponentContainerGCPCloud)
	if err != nil {
		l.Warnf("unable to connect k8s client for GCP cloud mode: %s", err)
		return nil
	}
	return client
}

func newK8sCollectors(ipt *Input) (Collector, error) {
	client, err := k8sclient.NewKubernetesClientInCluster(k8sclient.ComponentContainerKubernetes)
	if err != nil {
		return nil, fmt.Errorf("failed to create k8s client: %w", err)
	}

	cfg := buildK8sConfig(ipt)
	cfg.NodeName = ipt.localNodeName
	cfg.LocalPodInformer = ipt.localPodInformer
	collector, err := kubernetes.NewKubeCollector(client, &cfg)
	if err != nil {
		return nil, err
	}
	ipt.leaderGate().Subscribe(collector.SetLeader)
	return collector, nil
}

func createECSFargateCollector(ipt *Input) (Collector, error) {
	var baseURL string

	if v4 := config.ECSFargateBaseURIV4(); v4 != "" {
		baseURL = v4
		l.Infof("connecting to ECS Fargate v4 at %s", v4)
	} else if v3 := config.ECSFargateBaseURIV3(); v3 != "" {
		baseURL = v3
		l.Infof("connecting to ECS Fargate v3 at %s", v3)
	} else {
		return nil, fmt.Errorf("no valid ECS Fargate URL found, only v3 and v4 are supported")
	}

	collector, err := newECSFargate(ipt, baseURL)
	if err != nil {
		return nil, fmt.Errorf("failed to create ECS Fargate collector: %w", err)
	}

	return collector, nil
}

func createK8sClientIfNeeded(
	ipt *Input,
	logCoordinator *containerLogCoordinator,
) podMetadataProvider {
	if !datakit.Docker || !config.IsKubernetes() {
		return nil
	}

	client, err := k8sclient.NewKubernetesClientInCluster(k8sclient.ComponentContainerRuntime)
	if err != nil {
		l.Warnf("unable to connect k8s client: %s", err)
		return nil
	}

	crdWatcherG.Go(func(_ context.Context) error {
		startLoggingConfigWatcher(client, logCoordinator)
		return nil
	})

	podWatcher := newPodWatcher(client.KubernetesClientset(), logCoordinator, ipt.localNodeName)
	ipt.localPodInformer = podWatcher.informer
	podWatcherG.Go(func(_ context.Context) error {
		startPodWatcher(podWatcher)
		return nil
	})

	return podWatcher.podMetadata
}

func createContainerCollector(
	ipt *Input,
	endpoint string,
	podMetadata podMetadataProvider,
	logCoordinator *containerLogCoordinator,
) (Collector, error) {
	if err := checkEndpoint(endpoint); err != nil {
		return nil, fmt.Errorf("invalid endpoint %s: %w", endpoint, err)
	}

	collector, err := newContainerCollector(ipt, endpoint, getMountPoint(), podMetadata, logCoordinator)
	if err != nil {
		return nil, fmt.Errorf("failed to create container collector: %w", err)
	}

	l.Infof("connected to runtime at %s", endpoint)
	return collector, nil
}

func buildK8sConfig(ipt *Input) kubernetes.Config {
	tags := inputs.MergeTags(ipt.Tagger.ElectionTags(), ipt.Tags, "")
	if name := getClusterNameK8s(); name != "" {
		tags["cluster_name_k8s"] = name
	}

	labelOptions := buildLabelOptions(ipt)
	podFilter := createPodFilter(ipt)

	l.Infof("use labels %s for k8s non-metric", labelOptions.nonMetric.keys)
	l.Infof("use labels %s for k8s metric", labelOptions.metric.keys)

	return kubernetes.Config{
		NodeLocal:        ipt.EnableK8sNodeLocal,
		EnableK8sMetric:  ipt.EnableK8sMetric,
		EnableK8sObject:  true,
		EnablePodMetric:  ipt.EnablePodMetric,
		EnableK8sEvent:   ipt.EnableK8sEvent,
		EnableCollectJob: ipt.EnableCollectK8sJob,

		MetricCollecInterval: ipt.MetricCollecInterval,
		ObjectCollecInterval: ipt.ObjectCollecInterval,

		PodFilterForMetric:            podFilter,
		EnableExtractK8sLabelAsTagsV1: ipt.EnableExtractK8sLabelAsTags,
		LabelAsTagsForMetric: kubernetes.LabelsOption{
			All:  labelOptions.metric.all,
			Keys: labelOptions.metric.keys,
		},
		LabelAsTagsForNonMetric: kubernetes.LabelsOption{
			All:  labelOptions.nonMetric.all,
			Keys: labelOptions.nonMetric.keys,
		},
		ExtraTags: tags,
		Feeder:    ipt.Feeder,
	}
}

func createPodFilter(ipt *Input) filter.Filter {
	if len(ipt.PodIncludeMetric) == 0 && len(ipt.PodExcludeMetric) == 0 {
		return nil
	}

	podFilter, err := filter.NewFilter(ipt.PodIncludeMetric, ipt.PodExcludeMetric)
	if err != nil {
		l.Warnf("failed to create pod filter: %s", err)
		return nil
	}
	return podFilter
}

func newLogCoordinator(ipt *Input) *containerLogCoordinator {
	defaults := newLoggingDefaults(ipt)
	return newContainerLogCoordinator(defaults)
}
