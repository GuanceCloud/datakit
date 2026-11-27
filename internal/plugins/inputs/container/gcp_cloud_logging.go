// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package container

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/GuanceCloud/pipeline-go/lang"
	gcplogging "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/cloudprovider/gcp/logging"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/container/filter"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/container/runtime"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	k8sclient "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/kubernetes/client"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/kubernetes/podutil"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/logtail"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/logtail/ansi"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/pipeline"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
	apicorev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type cloudLoggingState = gcplogging.State
type cloudLoggingListRequest = gcplogging.ListRequest
type cloudLogEntry = gcplogging.Entry

type gcpCloudLoggingCollector struct {
	ipt       *Input
	client    *http.Client
	k8sClient k8sclient.Client
	endpoint  string

	defaults         *loggingDefaults
	logFilter        filter.Filter
	state            cloudLoggingState
	routes           cloudLogRouteCache
	nextRouteWarning time.Time
}

type cloudLogFeedGroup struct {
	outputs      logtail.Outputs
	source       string
	pipeline     string
	storageIndex string
	points       []*point.Point
	keys         []string
}

func newGCPCloudLoggingCollector(ipt *Input, httpClient *http.Client, k8sClient k8sclient.Client) (Collector, error) {
	if ipt.GCPProjectID == "" {
		return nil, fmt.Errorf("gcp project id is required")
	}
	if ipt.GCPClusterName == "" {
		return nil, fmt.Errorf("gke cluster name is required")
	}
	if ipt.GCPClusterLocation == "" {
		return nil, fmt.Errorf("gke cluster location is required")
	}
	if httpClient == nil {
		return nil, fmt.Errorf("http client is required")
	}
	ipt.normalizeCloudLogMetadataLimits()

	logFilter, err := createLogFilter(ipt)
	if err != nil {
		return nil, err
	}

	collector := &gcpCloudLoggingCollector{
		ipt:       ipt,
		client:    httpClient,
		k8sClient: k8sClient,
		endpoint:  gcplogging.DefaultEndpoint,
		defaults:  newLoggingDefaults(ipt),
		logFilter: logFilter,
		state: cloudLoggingState{
			Seen: map[string]int64{},
		},
	}
	collector.defaults.extraTags = inputs.MergeTags(ipt.Tagger.ElectionTags(), ipt.Tags, "")
	if err := collector.loadState(); err != nil {
		l.Warnf("load GCP Cloud Logging state failed: %s", err)
	}
	return collector, nil
}

func (c *gcpCloudLoggingCollector) StartCollect() {
	activationTicker := time.NewTicker(5 * time.Second)
	loggingTicker := time.NewTicker(c.ipt.LoggingSearchInterval)
	defer activationTicker.Stop()
	defer loggingTicker.Stop()

	active := false
	for {
		select {
		case <-datakit.Exit.Wait():
			l.Info("cloud logging collector stopped")
			return

		case <-activationTicker.C:
			if !c.ipt.leaderGate().Allowed() {
				active = false
				continue
			}
			if !active {
				active = true
				c.collect()
			}

		case <-loggingTicker.C:
			if !c.ipt.leaderGate().Allowed() {
				continue
			}
			c.collect()
		}
	}
}

const (
	cloudLogBatchPoints     = 500
	cloudLogBatchBytes      = 1 << 20
	cloudLogPointBytes      = 8 << 20
	cloudLogPodCacheEntries = 256
	cloudLogPodCacheBytes   = 4 << 20
)

type cloudLogPodCache struct {
	pods  map[string]cloudLogPodLookup
	bytes int
}

type cloudLogPodLookup struct {
	pod       *apicorev1.Pod
	queriedAt time.Time
}

func (c *gcpCloudLoggingCollector) collect() {
	ctx, cancel := collectionContext(c.ipt.leaderGate().Context())
	defer cancel()
	now := time.Now()
	start := now.Add(-c.ipt.GCPCloudLoggingLookback)
	if !c.state.Watermark.IsZero() {
		start = c.state.Watermark.Add(-c.ipt.GCPCloudLoggingOverlap)
	} else {
		// Establish the earliest requested boundary before the first attempt. On
		// failure/restart the extra overlap may replay older logs, but the original
		// request cannot slide out of the initial lookback window.
		c.state.Watermark = start
	}
	evicted := c.state.Evicted
	if err := c.collectWindow(ctx, start, now); err != nil {
		l.Warnf("collect GCP Cloud Logging failed: %s", err)
	} else {
		gcplogging.AdvanceWatermark(&c.state, now)
		// Retain accepted destinations while replaying an unfinished window.
		// Remember still enforces the entry and byte limits on every insert.
		c.state.Prune(now, c.ipt.GCPCloudLoggingOverlap)
	}
	// Persist accepted batches even when a later page fails, without advancing
	// the watermark past entries that have not been processed.
	if err := c.saveState(); err != nil {
		l.Warnf("save GCP Cloud Logging state failed: %s", err)
	}
	if c.state.Evicted > evicted {
		l.Warnf("cloud logging dedup capacity evicted %d keys; replay may contain duplicates", c.state.Evicted-evicted)
	}
}

func (c *gcpCloudLoggingCollector) collectWindow(ctx context.Context, start, end time.Time) error {
	cache := &cloudLogPodCache{pods: map[string]cloudLogPodLookup{}}
	groups := map[string]*cloudLogFeedGroup{}
	pending := map[string]struct{}{}
	count, bytes := 0, 0
	defer func() {
		for _, g := range groups {
			datakit.PutbackPoints(g.points...)
		}
	}()
	flush := func() error {
		if err := c.feedGroups(ctx, groups); err != nil {
			return err
		}
		clear(groups)
		clear(pending)
		count, bytes = 0, 0
		return nil
	}
	err := gcplogging.WalkEntries(ctx, c.client, gcplogging.Config{
		ProjectID: c.ipt.GCPProjectID, ClusterName: c.ipt.GCPClusterName, Location: c.ipt.GCPClusterLocation, Endpoint: c.endpoint,
	}, start, end, func(entry *cloudLogEntry) error {
		timestamp, ok := cloudLogTimestamp(entry)
		if !ok {
			return nil
		}
		key := cloudLogEntryKey(entry)
		if _, ok := c.state.Seen[key]; ok {
			return nil
		}
		if _, ok := pending[key]; ok {
			return nil
		}
		cfg, info, enabled := c.resolveCachedLogConfig(ctx, entry, timestamp, cache)
		if err := ctx.Err(); err != nil {
			return err
		}
		outputs, ok := c.remainingLogOutputs(key, cfg, enabled)
		if !ok {
			return nil
		}
		message := cloudLogMessage(entry)
		if message == "" {
			return nil
		}
		if cfg.RemoveAnsiEscapeCodes || c.defaults.removeAnsiEscapeCodes {
			message = string(ansi.Strip([]byte(message)))
		}
		pt := c.buildLogPoint(entry, timestamp, message, cfg, info)
		index := cfg.StorageIndex
		if outputs == logtail.SecurityOnly {
			index = ""
		}
		groupKey := strings.Join([]string{cfg.Source, cfg.Pipeline, index, strconv.Itoa(int(outputs))}, "\x00")
		// Point validation may shorten tag strings without copying their backing
		// storage. Charge the original values, not just the visible Point size.
		size := pt.Size() + len(key) + len(groupKey) + len(cfg.Service) + 256
		for tag, value := range cfg.Tags {
			size += len(tag) + len(value) + 96
		}
		if size > cloudLogPointBytes {
			datakit.PutbackPoints(pt)
			return fmt.Errorf("cloud logging point exceeds %d byte budget", cloudLogPointBytes)
		}
		copies := 1
		if outputs == logtail.Both {
			copies = 2
		}
		size *= copies
		if count > 0 && (count+copies > cloudLogBatchPoints || bytes+size > cloudLogBatchBytes) {
			if err := flush(); err != nil {
				datakit.PutbackPoints(pt)
				return err
			}
		}
		group := groups[groupKey]
		if group == nil {
			group = &cloudLogFeedGroup{source: cfg.Source, pipeline: cfg.Pipeline, storageIndex: index, outputs: outputs}
			groups[groupKey] = group
		}
		group.points = append(group.points, pt)
		group.keys = append(group.keys, key)
		pending[key] = struct{}{}
		count += copies
		bytes += size
		if count >= cloudLogBatchPoints || bytes >= cloudLogBatchBytes {
			return flush()
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return flush()
}

// remainingLogOutputs applies the current rule to the unfinished part of a dual write.
func (c *gcpCloudLoggingCollector) remainingLogOutputs(key string, cfg *logConfig, enabled bool) (logtail.Outputs, bool) {
	var pending logtail.Outputs
	if _, sent := c.state.Seen[point.CL+":"+key]; sent {
		pending = logtail.SecurityOnly
	} else if _, sent := c.state.Seen[point.CSL+":"+key]; sent {
		pending = logtail.LoggingOnly
	} else if enabled {
		return cfg.OutputCategories, true
	} else {
		return logtail.LoggingOnly, false
	}

	if enabled && (cfg.OutputCategories == logtail.Both || cfg.OutputCategories == pending) {
		return pending, true
	}
	// The current rule discarded the remaining copy. Finish the entry so an
	// overlapping query cannot revive it after another configuration change.
	c.state.Remember(key, time.Now().Unix())
	return pending, false
}

func (c *gcpCloudLoggingCollector) advanceWatermark(now time.Time) {
	gcplogging.AdvanceWatermark(&c.state, now)
}

func (c *gcpCloudLoggingCollector) lookupPod(ctx context.Context, entry *cloudLogEntry, cache *cloudLogPodCache) cloudLogPodLookup {
	if c.k8sClient == nil {
		return cloudLogPodLookup{}
	}
	namespace := entry.Resource.Labels["namespace_name"]
	podName := entry.Resource.Labels["pod_name"]
	if namespace == "" || podName == "" {
		return cloudLogPodLookup{}
	}

	key := namespace + "/" + podName
	if result, ok := cache.pods[key]; ok {
		if result.pod == nil || time.Since(result.queriedAt) < c.routeTTL() {
			return result
		}
		// A long collection must re-query rather than revive an expired result.
		clear(cache.pods)
		cache.bytes = 0
	}

	queryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	pod, err := c.k8sClient.GetPods(namespace).Get(
		queryCtx,
		podName,
		metav1.GetOptions{ResourceVersion: "0"},
	)
	if err != nil {
		pod = nil
	}
	result := cloudLogPodLookup{pod: pod, queriedAt: time.Now()}
	size := len(key) + 96
	if pod != nil {
		size += pod.Size()
	}
	if size <= cloudLogPodCacheBytes {
		if len(cache.pods) >= cloudLogPodCacheEntries || cache.bytes+size > cloudLogPodCacheBytes {
			clear(cache.pods)
			cache.bytes = 0
		}
		cache.pods[key] = result
		cache.bytes += size
	}
	return result
}

func (c *gcpCloudLoggingCollector) resolveLogConfig(
	entry *cloudLogEntry,
	pod *apicorev1.Pod,
) (*logConfig, *containerLogInfo, bool) {
	containerName := entry.Resource.Labels["container_name"]
	namespace := entry.Resource.Labels["namespace_name"]
	podName := entry.Resource.Labels["pod_name"]

	info := &containerLogInfo{
		containerID:   cloudLogContainerID(c.ipt.GCPClusterName, namespace, podName, containerName),
		containerName: containerName,
		runtime:       runtime.CloudMonitoringRuntime,
		podName:       podName,
		podNamespace:  namespace,
	}
	if pod != nil {
		info.podUID = string(pod.UID)
		info.podIP = pod.Status.PodIP
		info.podLabels = pod.Labels
		info.ownerKind, info.ownerName = podutil.PodOwner(pod)
		info.image = podutil.ContainerImageFromPod(containerName, pod)
		if id := containerIDFromPod(containerName, pod); id != "" {
			info.containerID = id
		}
	}

	if !c.logFilter.Match(filter.FilterImage, info.image) ||
		!c.logFilter.Match(filter.FilterNamespace, namespace) {
		return nil, nil, false
	}

	cfg := &logConfig{Type: "cloud_logging", Source: containerName}
	if pod != nil {
		configText := pod.Annotations[fmt.Sprintf(logConfigAnnotationKeyFormat, "")]
		if specific := pod.Annotations[fmt.Sprintf(logConfigAnnotationKeyFormat, containerName+".")]; specific != "" {
			configText = specific
		}
		if configText != "" {
			parsed, ok := cloudStdoutLogConfig(configText)
			if !ok {
				return nil, nil, false
			}
			cfg = parsed
		}
	}

	if cfg.Disable {
		return nil, nil, false
	}
	cfg.fillDefaultSource(info)
	if cfg.Service == "" {
		cfg.Service = cfg.Source
	}
	cfg.addTags(info.buildTags())
	cfg.addTags(c.defaults.extraTags)
	cfg.addTags(c.defaults.setLabelAsTags(info.podLabels))
	if pod != nil && pod.Spec.NodeName != "" {
		cfg.addTags(map[string]string{"node_name": pod.Spec.NodeName, "host": pod.Spec.NodeName})
	}
	cfg.replacedTagsKey()
	cfg.setExtraSourceMap(c.defaults)
	return cfg, info, true
}

func cloudStdoutLogConfig(configText string) (*logConfig, bool) {
	var configs []*logConfig
	if err := json.Unmarshal([]byte(configText), &configs); err != nil {
		l.Warnf("parse cloud logging annotation failed: %s", err)
		return nil, false
	}
	for _, cfg := range configs {
		if cfg == nil {
			continue
		}
		switch cfg.Type {
		case "", "stdout", "cloud_logging", runtime.DockerRuntime, "containerd", "crio", "cri-o":
			return cfg, true
		}
	}
	return nil, false
}

func (c *gcpCloudLoggingCollector) buildLogPoint(
	entry *cloudLogEntry,
	timestamp time.Time,
	message string,
	cfg *logConfig,
	info *containerLogInfo,
) *point.Point {
	var kvs point.KVs
	kvs = kvs.Add("message", message)
	kvs = kvs.AddTag("status", cloudLogStatus(entry.Severity))
	kvs = kvs.AddTag("service", cfg.Service)
	kvs = kvs.AddTag("stream", cloudLogStream(entry.LogName))
	kvs = kvs.Add("filepath", entry.LogName)
	kvs = kvs.Add("gcp_insert_id", entry.InsertID)
	kvs = kvs.AddTag("gcp_project_id", c.ipt.GCPProjectID)
	kvs = kvs.AddTag("gcp_location", c.ipt.GCPClusterLocation)
	kvs = kvs.AddTag("cluster_name_k8s", c.ipt.GCPClusterName)
	if info.podName != "" && info.podIP != "" {
		kvs = kvs.AddTag("pod_ip", info.podIP)
	}
	for key, value := range cfg.Tags {
		kvs = kvs.AddTag(key, value)
	}
	if c.ipt.GCPCloudLoggingMetadataEnabled {
		kvs = buildCloudLogMetadata(entry, c.ipt, kvs)
	}

	return point.NewPoint(
		cfg.Source,
		kvs,
		append(point.DefaultLoggingOptions(), point.WithTime(timestamp))...,
	)
}

func (c *gcpCloudLoggingCollector) feedGroups(ctx context.Context, groups map[string]*cloudLogFeedGroup) error {
	keys := make([]string, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	for _, key := range keys {
		group := groups[key]
		if len(group.points) == 0 {
			continue
		}

		if err := ctx.Err(); err != nil {
			return err
		}
		pts := group.points
		group.points = nil // Feeder owns the batch even on error.
		var succeeded point.Category
		err := group.outputs.Feed(pts, func(cat point.Category, batch []*point.Point) error {
			if err := c.feedLogCategory(ctx, group, cat, batch); err != nil {
				return err
			}
			succeeded = cat
			return nil
		})
		seenAt := time.Now().Unix()
		if err != nil {
			if succeeded != point.UnknownCategory {
				for _, key := range group.keys {
					c.state.Remember(succeeded.Alias()+":"+key, seenAt)
				}
			}
			return err
		}
		for _, key := range group.keys {
			c.state.Remember(key, seenAt)
		}
		collectPtsVec.WithLabelValues("cloud-logging").Add(float64(len(pts)))
	}
	return nil
}

func (c *gcpCloudLoggingCollector) feedLogCategory(ctx context.Context, group *cloudLogFeedGroup, cat point.Category, batch []*point.Point) error {
	if err := ctx.Err(); err != nil {
		datakit.PutbackPoints(batch...)
		return err
	}
	feedName := dkio.FeedSource("logging", group.source)
	opts := []dkio.FeedOption{
		dkio.WithQueueContext(ctx),
		dkio.WithPipelineContext(ctx),
		dkio.WithElection(true),
	}
	if cat == point.Logging && group.storageIndex != "" {
		feedName = dkio.FeedSource(feedName, group.storageIndex)
		opts = append(opts, dkio.WithStorageIndex(group.storageIndex))
	}
	if group.pipeline != "" {
		opts = append(opts, dkio.WithPipelineOption(&lang.LogOption{
			ScriptMap: map[string]string{group.source: group.pipeline},
		}))
	}

	return c.ipt.Feeder.Feed(cat, batch, append(opts, dkio.WithSource(feedName))...)
}

func (c *gcpCloudLoggingCollector) loadState() error {
	state, err := gcplogging.LoadState(c.ipt.GCPCloudLoggingStateFile)
	if err != nil {
		return err
	}
	c.state = state
	if state.Evicted > 0 {
		l.Warnf("cloud logging state exceeded dedup capacity; discarded %d keys, replay may contain duplicates", state.Evicted)
	}
	return nil
}

func (c *gcpCloudLoggingCollector) saveState() error {
	return gcplogging.SaveState(c.ipt.GCPCloudLoggingStateFile, c.state)
}

func cloudLogTimestamp(entry *cloudLogEntry) (time.Time, bool) {
	return gcplogging.Timestamp(entry)
}

func cloudLogEntryKey(entry *cloudLogEntry) string {
	return gcplogging.EntryKey(entry)
}

func cloudLogMessage(entry *cloudLogEntry) string {
	return gcplogging.Message(entry)
}

func cloudLogStatus(severity string) string {
	switch strings.ToUpper(severity) {
	case "DEBUG":
		return "debug"
	case "WARNING":
		return "warning"
	case "ERROR":
		return "error"
	case "CRITICAL":
		return "critical"
	case "ALERT":
		return "alert"
	case "EMERGENCY":
		return "emerg"
	case "NOTICE":
		return "notice"
	default:
		return pipeline.DefaultStatus
	}
}

func cloudLogStream(logName string) string {
	if strings.HasSuffix(logName, "/stderr") {
		return "stderr"
	}
	return "stdout"
}

func cloudLogContainerID(cluster, namespace, podName, containerName string) string {
	return strings.Join([]string{runtime.CloudMonitoringRuntime, cluster, namespace, podName, containerName}, "/")
}

func containerIDFromPod(containerName string, pod *apicorev1.Pod) string {
	statuses := append([]apicorev1.ContainerStatus{}, pod.Status.InitContainerStatuses...)
	statuses = append(statuses, pod.Status.ContainerStatuses...)
	for _, status := range statuses {
		if status.Name != containerName || status.ContainerID == "" {
			continue
		}
		if idx := strings.Index(status.ContainerID, "://"); idx >= 0 {
			return strings.Clone(status.ContainerID[idx+3:])
		}
		return status.ContainerID
	}
	return ""
}
