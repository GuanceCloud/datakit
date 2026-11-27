// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

// Package container collect container metrics/loggings/objects.
package container

import (
	"context"
	"sync"
	"time"

	"k8s.io/client-go/tools/cache"

	"github.com/GuanceCloud/cliutils/logger"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/changes"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/config"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/goroutine"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/container/kubernetes"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/tailer"

	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
)

var (
	_ inputs.ReadEnv   = (*Input)(nil)
	_ inputs.Singleton = (*Input)(nil)
)

type Input struct {
	Endpoints                   []string `toml:"endpoints"`
	DeprecatedDockerEndpoint    string   `toml:"docker_endpoint"`
	DeprecatedContainerdAddress string   `toml:"containerd_address"`

	MetricCollecInterval  time.Duration `toml:"metric_collect_interval"`
	ObjectCollecInterval  time.Duration `toml:"object_collect_interval"`
	LoggingSearchInterval time.Duration `toml:"logging_search_interval"`

	EnableContainerMetric bool `toml:"enable_container_metric"`
	EnableK8sMetric       bool `toml:"enable_k8s_metric"`
	EnablePodMetric       bool `toml:"enable_pod_metric"`
	EnableK8sEvent        bool `toml:"enable_k8s_event"`
	EnableK8sNodeLocal    bool `toml:"enable_k8s_node_local"`
	EnableCollectK8sJob   bool `toml:"enable_collect_k8s_job"`

	EnableExtractK8sLabelAsTags      bool     `toml:"extract_k8s_label_as_tags"` // Deprecated
	ExtractK8sLabelAsTagsV2          []string `toml:"extract_k8s_label_as_tags_v2"`
	ExtractK8sLabelAsTagsV2ForMetric []string `toml:"extract_k8s_label_as_tags_v2_for_metric"`

	ContainerMaxConcurrent int      `toml:"container_max_concurrent"`
	ContainerIncludeLog    []string `toml:"container_include_log"`
	ContainerExcludeLog    []string `toml:"container_exclude_log"`
	PodIncludeMetric       []string `toml:"pod_include_metric"`
	PodExcludeMetric       []string `toml:"pod_exclude_metric"`

	LoggingEnableMultline                 bool              `toml:"logging_enable_multiline"`
	LoggingExtraSourceMap                 map[string]string `toml:"logging_extra_source_map"`
	LoggingSourceMultilineMap             map[string]string `toml:"logging_source_multiline_map"`
	LoggingAutoMultilineExtraPatterns     []string          `toml:"logging_auto_multiline_extra_patterns"`
	LoggingFileFromBeginning              bool              `toml:"logging_file_from_beginning"`
	LoggingFileFromBeginningThresholdSize int64             `toml:"logging_file_from_beginning_threshold_size"`
	LoggingRemoveAnsiEscapeCodes          bool              `toml:"logging_remove_ansi_escape_codes"`
	LoggingFieldWhiteList                 []string          `toml:"logging_field_white_list"`
	LoggingMaxOpenFiles                   int               `toml:"logging_max_open_files"`

	GCPCloudAPIEnabled                   bool          `toml:"gcp_cloud_api_enabled"`
	GCPProjectID                         string        `toml:"gcp_project_id"`
	GCPClusterName                       string        `toml:"gcp_cluster_name"`
	GCPClusterLocation                   string        `toml:"gcp_cluster_location"`
	EnableGCPCloudMonitoring             bool          `toml:"enable_gcp_cloud_monitoring"`
	EnableGCPCloudLogging                bool          `toml:"enable_gcp_cloud_logging"`
	GCPCloudLoggingLookback              time.Duration `toml:"gcp_cloud_logging_lookback"`
	GCPCloudLoggingOverlap               time.Duration `toml:"gcp_cloud_logging_overlap"`
	GCPCloudLoggingStateFile             string        `toml:"gcp_cloud_logging_state_file"`
	GCPCloudLoggingMetadataEnabled       bool          `toml:"gcp_cloud_logging_metadata_enabled"`
	GCPCloudLoggingLabelKeys             []string      `toml:"gcp_cloud_logging_label_keys"`
	GCPCloudLoggingHTTPFields            []string      `toml:"gcp_cloud_logging_http_fields"`
	GCPCloudLoggingMetadataMaxItemBytes  int           `toml:"gcp_cloud_logging_metadata_max_item_bytes"`
	GCPCloudLoggingMetadataMaxTotalBytes int           `toml:"gcp_cloud_logging_metadata_max_total_bytes"`

	Tags map[string]string `toml:"tags"`
	DeprecatedConf

	Feeder     dkio.Feeder
	Tagger     datakit.GlobalTagger
	leader     *leaderGate
	leaderOnce sync.Once

	localNodeName    string
	localPodInformer cache.SharedIndexInformer

	loggingSourceMultilineRules sourceMultilineRules
}

func (*Input) SampleConfig() string              { return sampleCfg }
func (*Input) Catalog() string                   { return "container" }
func (*Input) PipelineConfig() map[string]string { return nil }
func (*Input) GetPipeline() []*tailer.Option     { return nil }
func (*Input) RunPipeline()                      { /*nil*/ }
func (*Input) Singleton()                        { /*nil*/ }
func (*Input) SampleMeasurement() []inputs.Measurement {
	return []inputs.Measurement{
		&kubernetes.StatefulsetObject{},
		&kubernetes.StatefulsetMetric{},
		&kubernetes.ReplicasetMetric{},
		&kubernetes.ReplicasetObject{},
		&kubernetes.ServiceMetric{},
		&kubernetes.ServiceObject{},
		&kubernetes.PodMetric{},
		&kubernetes.PodObject{},
		&kubernetes.PersistentvolumeclaimObject{},
		&kubernetes.PersistentvolumeObject{},
		&kubernetes.K8sResourceCount{},
		&kubernetes.ObjectChangeEvent{},
		&kubernetes.CronjobMetric{},
		&kubernetes.CronjobObject{},
		&kubernetes.DaemonsetMetric{},
		&kubernetes.DaemonsetObject{},
		&kubernetes.DeploymentMetric{},
		&kubernetes.DeploymentObject{},
		&kubernetes.DfpvMetric{},
		&kubernetes.DfpvObject{},
		&kubernetes.EndpointMetric{},
		&kubernetes.K8sEventLog{},
		&kubernetes.JobMetric{},
		&kubernetes.JobObject{},
		&kubernetes.NodeMetric{},
		&kubernetes.NodeObject{},

		&containerMetric{},
		&containerObject{},
		&containerLog{},
	}
}
func (*Input) ElectionEnabled() bool { return true }
func (*Input) AvailableArchs() []string {
	return []string{datakit.OSLabelLinux, datakit.LabelK8s, datakit.LabelDocker}
}

func (ipt *Input) Run() {
	l = logger.SLogger(inputName)

	l.Info("container input start")
	if err := ipt.setup(); err != nil {
		l.Errorf("failed to setup container input: %s", err)
		return
	}

	if err := changes.LoadK8sManifest(); err != nil {
		l.Errorf("load manifests fail, err: %s", err)
		return
	}

	var wg sync.WaitGroup
	g := goroutine.NewGroup(goroutine.Option{Name: "container"})

	collectors := newCollectors(ipt)

	for _, collector := range collectors {
		wg.Add(1)
		func(c Collector) {
			g.Go(func(_ context.Context) error {
				defer wg.Done()

				c.StartCollect()
				return nil
			})
		}(collector)
	}

	wg.Wait()
	l.Info("container input exit")
}

func (ipt *Input) setup() error {
	if ipt.DeprecatedDockerEndpoint != "" {
		ipt.Endpoints = append(ipt.Endpoints, ipt.DeprecatedDockerEndpoint)
	}
	if ipt.DeprecatedContainerdAddress != "" {
		ipt.Endpoints = append(ipt.Endpoints, "unix://"+ipt.DeprecatedContainerdAddress)
	}

	ipt.Endpoints = unique(ipt.Endpoints)
	l.Infof("endpoints: %v", ipt.Endpoints)

	if ipt.ContainerMaxConcurrent <= 0 {
		ipt.ContainerMaxConcurrent = datakit.AvailableCPUs + 1
	}

	ipt.MetricCollecInterval = config.ProtectedInterval(minInterval, maxInterval, ipt.MetricCollecInterval)
	ipt.ObjectCollecInterval = config.ProtectedInterval(minInterval, maxInterval, ipt.ObjectCollecInterval)
	ipt.LoggingSearchInterval = config.ProtectedInterval(minInterval, maxInterval, ipt.LoggingSearchInterval)

	if ipt.GCPCloudLoggingLookback <= 0 {
		ipt.GCPCloudLoggingLookback = 2 * time.Minute
	}
	if ipt.GCPCloudLoggingOverlap <= 0 {
		ipt.GCPCloudLoggingOverlap = 2 * time.Minute
	}
	if ipt.GCPCloudLoggingStateFile == "" {
		ipt.GCPCloudLoggingStateFile = datakit.JoinToCacheDir("gcp-cloud-logging-state.json")
	}
	ipt.normalizeCloudLogMetadataLimits()

	if datakit.Docker && config.IsKubernetes() && !ipt.GCPCloudAPIEnabled {
		nodeName, err := config.GetLocalNodeName()
		if err != nil {
			return err
		}
		ipt.localNodeName = nodeName
	}

	electionEnabled := config.Cfg != nil && config.Cfg.Election != nil && config.Cfg.Election.Enable
	ipt.leaderGate().ConfigureElection(electionEnabled)

	return nil
}

func (ipt *Input) Terminate() {
	l.Info("This input does not support Terminate, it is an empty interface.")
}

func (ipt *Input) Pause() error {
	ipt.leaderGate().Pause()
	return nil
}

func (ipt *Input) Resume() error {
	ipt.leaderGate().Resume()
	return nil
}

func (ipt *Input) leaderGate() *leaderGate {
	ipt.leaderOnce.Do(func() {
		if ipt.leader == nil {
			ipt.leader = newLeaderGate()
		}
	})
	return ipt.leader
}

func newInput() *Input {
	return &Input{
		MetricCollecInterval:                 time.Second * 60,
		ObjectCollecInterval:                 time.Minute * 5,
		LoggingSearchInterval:                time.Second * 60,
		EnableContainerMetric:                true,
		EnableK8sMetric:                      true,
		EnableK8sEvent:                       true,
		EnableK8sNodeLocal:                   true,
		EnableCollectK8sJob:                  true,
		Tags:                                 make(map[string]string),
		LoggingEnableMultline:                true,
		LoggingExtraSourceMap:                make(map[string]string),
		LoggingSourceMultilineMap:            make(map[string]string),
		EnableGCPCloudMonitoring:             true,
		EnableGCPCloudLogging:                true,
		GCPCloudLoggingLookback:              2 * time.Minute,
		GCPCloudLoggingOverlap:               2 * time.Minute,
		GCPCloudLoggingMetadataMaxItemBytes:  defaultCloudLogMetadataItemBytes,
		GCPCloudLoggingMetadataMaxTotalBytes: defaultCloudLogMetadataTotalBytes,
		Feeder:                               dkio.DefaultFeeder(),
		Tagger:                               datakit.DefaultGlobalTagger(),
		leader:                               newLeaderGate(),
	}
}

// nolint:gochecknoinits
func init() {
	inputs.Add(inputName, func() inputs.Input {
		return newInput()
	})
	setupMetrics()
}
