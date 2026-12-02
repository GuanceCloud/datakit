// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package container

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/config"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/container/filter"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/container/runtime"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/kubernetes/podutil"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
)

func (c *containerCollector) gatherLogging(trigger string) {
	if !c.enableCollectLogging {
		return
	}

	start := time.Now()
	defer func() {
		loggingDiscoveryCostVec.WithLabelValues(trigger).Observe(time.Since(start).Seconds())
	}()

	ctx, cancel := c.gatherContext()
	defer cancel()
	list, err := runtime.ListContainers(ctx, c.runtime)
	if err != nil {
		if ctx.Err() == nil {
			l.Warnf("not found containers, err: %s", err)
		}
		return
	}

	coordinator := c.logCoordinator
	coordinator.scanMutex.Lock()
	defer coordinator.scanMutex.Unlock()
	if ctx.Err() != nil {
		return
	}

	activeContainers := make(map[string]struct{}, len(list))
	inspectFailures := 0
	for _, item := range list {
		if ctx.Err() != nil {
			return
		}
		if isPauseContainer(item) {
			continue
		}
		activeContainers[item.ID] = struct{}{}
		if item.InspectFailed {
			inspectFailures++
			continue
		}

		info, configStr := c.queryContainerLogInfoAndConfig(item)

		// l.Debugf("find container %s info: %#v", item.Name, info)

		// 检查容器是否匹配日志采集的过滤规则（镜像和命名空间）
		imageMatch := c.logFilter.Match(filter.FilterImage, info.image)
		nsMatch := c.logFilter.Match(filter.FilterNamespace, info.podNamespace)

		// 将过滤结果传递给 addTask，用于决定在没有显式配置时是否创建日志采集任务
		shouldFilter := !(imageMatch && nsMatch)

		coordinator.addTask(item.ID, info, configStr, shouldFilter)
	}

	if inspectFailures > 0 {
		loggingInspectFailures.Add(float64(inspectFailures))
	}
	coordinator.cleanMissingContainerLog(c.logEndpoint, activeContainers)
}

const logConfigAnnotationKeyFormat = "datakit/%slogs"

func (c *containerCollector) queryContainerLogInfoAndConfig(item *runtime.Container) (info *containerLogInfo, configStr string) {
	podName := item.Labels[podNameLabel]
	namespace := item.Labels[podNamespaceLabel]

	info = &containerLogInfo{
		containerID:   item.ID,
		containerName: item.Name,
		runtime:       item.RuntimeName,
		image:         item.Image,
		logPath:       item.LogPath,
		podUID:        item.Labels[podUIDLabel],
		podName:       podName,
		podNamespace:  namespace,
		mergedDir:     item.MergedDir,
		mounts:        item.Mounts,
	}
	if name := item.Labels[containerNameLabel]; name != "" {
		info.containerName = name
	}

	if c.podMetadata != nil && podName != "" {
		if pod, ok := c.getPodMetadata(context.Background(), podMetadataUsageLogging, namespace, podName); ok {
			// ex: datakit/logs
			if v := pod.Annotations[fmt.Sprintf(logConfigAnnotationKeyFormat, "")]; v != "" {
				configStr = v
			}
			// ex: datakit/nginx.logs
			if v := pod.Annotations[fmt.Sprintf(logConfigAnnotationKeyFormat, info.containerName+".")]; v != "" {
				configStr = v
			}

			info.podIP = pod.Status.PodIP
			info.podLabels = pod.Labels
			if info.podLabels == nil {
				info.podLabels = map[string]string{}
			}
			info.ownerKind, info.ownerName = podutil.PodOwner(pod)
			if img := podutil.ContainerImageFromPod(info.containerName, pod); img != "" {
				info.image = img
			}
		} else {
			info.podMetadataUnavailable = true
		}
	}
	// ex: DATAKIT_LOGS_CONFIG
	if item.Envs != nil {
		if str, ok := item.Envs["DATAKIT_LOGS_CONFIG"]; ok && str != "" {
			configStr = str
		}
	}
	return info, configStr
}

type loggingDefaults struct {
	feeder            dkio.Feeder
	enableDebugFields bool
	enableMultiline   bool
	extraSourceMap    map[string]string

	sourceMultilineMap         map[string]string
	sourceMultilineRules       sourceMultilineRules
	autoMultilineExtraPatterns []string
	maxMultilineLength         int64

	fileFromBeginning     bool
	fileSizeThreshold     int64
	removeAnsiEscapeCodes bool
	fieldWhitelist        []string
	maxOpenFiles          int
	ignoreDeadLog         time.Duration

	extraTags      map[string]string
	setLabelAsTags func(map[string]string) map[string]string
}

func newLoggingDefaults(ipt *Input) *loggingDefaults {
	optForNonMetric := buildLabelsOption(ipt.ExtractK8sLabelAsTagsV2, config.Cfg.Dataway.GlobalCustomerKeys)
	l.Infof("use labels %s for logging", optForNonMetric.keys)

	return &loggingDefaults{
		feeder:            ipt.Feeder,
		enableDebugFields: config.Cfg.EnableDebugFields,
		enableMultiline:   ipt.LoggingEnableMultline,
		extraSourceMap:    ipt.LoggingExtraSourceMap,

		sourceMultilineMap:         ipt.LoggingSourceMultilineMap,
		sourceMultilineRules:       ipt.loggingSourceMultilineRules,
		autoMultilineExtraPatterns: ipt.LoggingAutoMultilineExtraPatterns,
		maxMultilineLength:         int64(float64(config.Cfg.Dataway.MaxRawBodySize) * 0.8),

		fileFromBeginning:     ipt.LoggingFileFromBeginning,
		fileSizeThreshold:     ipt.LoggingFileFromBeginningThresholdSize,
		removeAnsiEscapeCodes: ipt.LoggingRemoveAnsiEscapeCodes,
		fieldWhitelist:        ipt.LoggingFieldWhiteList,
		maxOpenFiles:          ipt.LoggingMaxOpenFiles,
		ignoreDeadLog:         time.Hour * 1,

		extraTags: inputs.MergeTags(ipt.Tagger.HostTags(), ipt.Tags, ""),
		setLabelAsTags: func(labels map[string]string) map[string]string {
			return setLabelAsTags(ipt.EnableExtractK8sLabelAsTags, optForNonMetric, labels)
		},
	}
}

func setLabelAsTags(enableExtractK8sLabelAsTagsV1 bool, podLabelAsTagsForNonMetric labelsOption, labels map[string]string) map[string]string {
	if len(labels) == 0 {
		return nil
	}

	tags := make(map[string]string)
	if enableExtractK8sLabelAsTagsV1 || podLabelAsTagsForNonMetric.all {
		for k, v := range labels {
			tags[k] = v
		}
	} else {
		for _, key := range podLabelAsTagsForNonMetric.keys {
			v, ok := labels[key]
			if !ok {
				continue
			}
			tags[key] = v
		}
	}
	return tags
}

const defaultContainerLogMountPoint = "/rootfs"

func joinLogsAtRootfs(logs string) string {
	if !datakit.Docker && !config.IsKubernetes() {
		return logs
	}
	if v := os.Getenv("HOST_ROOT"); v != "" {
		return filepath.Join(v, logs)
	}
	return filepath.Join(defaultContainerLogMountPoint, logs)
}

func trimLogsFromRootfs(logs string) string {
	if v := os.Getenv("HOST_ROOT"); v != "" {
		return strings.TrimPrefix(logs, v)
	}
	return strings.TrimPrefix(logs, defaultContainerLogMountPoint)
}

func replaceLabelKey(s string) string {
	return strings.ReplaceAll(s, ".", "_")
}
