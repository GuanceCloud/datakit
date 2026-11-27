// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package container

import (
	"context"
	"regexp"
	"sync"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/container/runtime"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/goroutine"
	loggingv1alpha1 "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/kubernetes/pkg/apis/datakits/v1alpha1"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/kubernetes/pkg/labels"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/logtail"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/tailer"
)

type containerLogCoordinator struct {
	// Serialize application of scan results across endpoints. Runtime queries
	// happen outside this lock.
	scanMutex        sync.Mutex
	activeByEndpoint map[string]map[string]struct{}

	containerTasks map[string]*containerLogTask

	crdConfigs  []*crdLoggingConfig
	configMutex sync.RWMutex

	defaults           *loggingDefaults
	loggingScanMutex   sync.RWMutex
	loggingScanSignals []chan struct{}
}

type containerLogTask struct {
	containerID string
	info        *containerLogInfo
	tailers     map[string]logTailer
}

type logTailer struct {
	hostPath   string
	configHash string
	tailer     *tailer.Tailer
}

var containerLogTailerG = goroutine.G("container-log-tailer")

func newContainerLogCoordinator(defaults *loggingDefaults) *containerLogCoordinator {
	return &containerLogCoordinator{
		activeByEndpoint: make(map[string]map[string]struct{}),
		containerTasks:   make(map[string]*containerLogTask),
		crdConfigs:       make([]*crdLoggingConfig, 0),
		defaults:         defaults,
	}
}

func (c *containerLogCoordinator) registerLoggingScanSignal() <-chan struct{} {
	signal := make(chan struct{}, 1)

	c.loggingScanMutex.Lock()
	c.loggingScanSignals = append(c.loggingScanSignals, signal)
	c.loggingScanMutex.Unlock()

	return signal
}

func (c *containerLogCoordinator) requestLoggingScan() {
	c.loggingScanMutex.RLock()
	defer c.loggingScanMutex.RUnlock()

	for _, signal := range c.loggingScanSignals {
		select {
		case signal <- struct{}{}:
		default:
		}
	}
}

// addTask and removeTask are called with scanMutex held.
func (c *containerLogCoordinator) addTask(containerID string, info *containerLogInfo, configStr string, shouldFilter bool) {
	task, exists := c.containerTasks[containerID]
	if !exists {
		task = &containerLogTask{
			containerID: containerID,
			tailers:     make(map[string]logTailer),
		}
	}

	// A failed Pod metadata lookup is temporary. Keep the last successful
	// reconciliation for an existing Pod task instead of treating missing
	// annotation/CRD metadata as an empty configuration.
	// New tasks still use any available config, falling back to stdout until the
	// informer cache catches up.
	if exists && info.podMetadataUnavailable {
		l.Debugf("pod metadata unavailable, preserving existing log task for container %s", containerID)
		return
	}

	// Refresh metadata independently from log configuration reconciliation. The
	// initial scan may run before the Pod informer cache is synced; a later scan
	// must make the enriched Pod metadata available to CRD matching and tailer
	// option generation for the same container.
	task.info = info

	var configs []*logConfig
	var err error
	if configStr != "" {
		configs, _, err = newLogConfigs(c.defaults, info, configStr)
	} else {
		configs, err = c.matchCRDConfigs(task)
		if err == nil && configs == nil && !shouldFilter {
			configs, _, err = newLogConfigs(c.defaults, info, "")
		}
	}
	if err != nil {
		l.Warnf("invalid log config for container %s: %v", containerID, err)
		return
	}

	c.reconcileTailers(task, configs)
	if exists || len(task.tailers) != 0 {
		c.containerTasks[containerID] = task
	}
}

// cleanMissingContainerLog is called under scanMutex after a successful list.
func (c *containerLogCoordinator) cleanMissingContainerLog(endpoint string, active map[string]struct{}) {
	previous := c.activeByEndpoint[endpoint]
	c.activeByEndpoint[endpoint] = active
	for id := range previous {
		if _, present := active[id]; !present && !c.isContainerActive(id) {
			c.removeTask(id)
		}
	}
}

func (c *containerLogCoordinator) isContainerActive(id string) bool {
	for _, active := range c.activeByEndpoint {
		if _, present := active[id]; present {
			return true
		}
	}
	return false
}

func (c *containerLogCoordinator) removeTask(containerID string) {
	task, exists := c.containerTasks[containerID]
	if !exists {
		return
	}
	delete(c.containerTasks, containerID)
	for _, it := range task.tailers {
		it.tailer.Close()
	}
	l.Infof("removed task for container %s", containerID)
}

func (c *containerLogCoordinator) updateCRDLoggingConfig(key string, config *crdLoggingConfig) {
	c.configMutex.Lock()
	defer c.configMutex.Unlock()

	// 根据 key 替换已存在的配置；若不存在则追加到末尾，保持匹配顺序稳定
	replaced := false
	for i := range c.crdConfigs {
		if c.crdConfigs[i] != nil && c.crdConfigs[i].key == key {
			c.crdConfigs[i] = config
			replaced = true
			break
		}
	}
	if !replaced {
		c.crdConfigs = append(c.crdConfigs, config)
	}

	l.Infof("updated CRD config for key %s, current total=%d", key, len(c.crdConfigs))
}

func (c *containerLogCoordinator) deleteCRDLoggingConfig(key string) {
	c.configMutex.Lock()
	defer c.configMutex.Unlock()

	// 按 key 删除，同时保持切片顺序不变
	for i := range c.crdConfigs {
		if c.crdConfigs[i] != nil && c.crdConfigs[i].key == key {
			c.crdConfigs = append(c.crdConfigs[:i], c.crdConfigs[i+1:]...)
			break
		}
	}
	l.Infof("deleted CRD config for key %s, current total=%d", key, len(c.crdConfigs))
}

func (c *containerLogCoordinator) matchCRDConfigs(task *containerLogTask) ([]*logConfig, error) {
	c.configMutex.RLock()
	defer c.configMutex.RUnlock()

	// 遍历 CRD 配置，返回第一个匹配项，以确保匹配顺序稳定
	for _, crdConfig := range c.crdConfigs {
		if c.matchesCRDConfig(task, crdConfig) {
			return fillLogConfigsWithCRDLogging(c.defaults, task.info, crdConfig)
		}
	}
	return nil, nil
}

func (c *containerLogCoordinator) matchesCRDConfig(task *containerLogTask, crdConfig *crdLoggingConfig) bool {
	info := task.info

	if crdConfig.namespaceMatch != nil && !crdConfig.namespaceMatch.MatchString(info.podNamespace) {
		l.Debugf("matchesCRDConfig: container=%s namespace not match, ns=%s regex=%s", task.containerID, info.podNamespace, crdConfig.namespaceRegex)
		return false
	}
	if crdConfig.podMatch != nil && !crdConfig.podMatch.MatchString(info.podName) {
		l.Debugf("matchesCRDConfig: container=%s pod not match, pod=%s regex=%s", task.containerID, info.podName, crdConfig.podRegex)
		return false
	}
	if crdConfig.containerMatch != nil && !crdConfig.containerMatch.MatchString(info.containerName) {
		l.Debugf("matchesCRDConfig: container=%s container not match, name=%s regex=%s", task.containerID, info.containerName, crdConfig.containerRegex)
		return false
	}
	if crdConfig.podLabelSelectorMatch != nil {
		if info.podLabels == nil {
			l.Debugf("matchesCRDConfig: container=%s pod labels unavailable", task.containerID)
			return false
		}
		if !crdConfig.podLabelSelectorMatch.Matches(labels.Set(info.podLabels)) {
			l.Debugf("matchesCRDConfig: container=%s pod labels not match selector=%s", task.containerID, crdConfig.podLabelSelector)
			return false
		}
	}
	l.Debugf("matchesCRDConfig: container=%s matched", task.containerID)
	return true
}

func (c *containerLogCoordinator) reconcileTailers(task *containerLogTask, configs []*logConfig) {
	desired := make(map[string]bool, len(configs))
	creationFailed := false
	for _, cfg := range configs {
		desired[cfg.Path] = !cfg.Disable
		if cfg.Disable {
			continue
		}
		path := cfg.hostFilePath
		if path == "" {
			path = cfg.Path // stdout paths come from the runtime.
		}
		path = joinLogsAtRootfs(path)
		hash := cfg.getStructHash()
		current := task.tailers[cfg.Path]
		if current.tailer != nil && current.hostPath == path {
			if current.configHash != hash {
				if err := current.tailer.UpdateOptions(c.buildTailerOptions(cfg)); err != nil {
					l.Warnf("update tailer for container %s: %v", task.containerID, err)
					continue
				}
				current.configHash = hash
				task.tailers[cfg.Path] = current
			}
			continue
		}

		next, err := tailer.NewTailer([]string{path}, c.buildTailerOptions(cfg)...)
		if err != nil {
			l.Warnf("create tailer for container %s: %v", task.containerID, err)
			creationFailed = true
			continue
		}
		if current.tailer != nil {
			current.tailer.Close()
		}
		task.tailers[cfg.Path] = logTailer{hostPath: path, configHash: hash, tailer: next}
		containerLogTailerG.Go(func(context.Context) error {
			next.Start()
			return nil
		})
	}

	for path, current := range task.tailers {
		enabled, specified := desired[path]
		// During a failed replacement keep old paths unless explicitly disabled.
		if !enabled && (!creationFailed || specified) {
			current.tailer.Close()
			delete(task.tailers, path)
		}
	}
}

func (c *containerLogCoordinator) buildTailerOptions(cfg *logConfig) []tailer.Option {
	opts := []tailer.Option{
		tailer.WithFeeder(c.defaults.feeder),
		tailer.WithStorageIndex(cfg.StorageIndex),
		tailer.WithOutputs(cfg.OutputCategories),
		tailer.WithJSONAsFields(cfg.JSONAsFields),
		tailer.WithSource(cfg.Source),
		tailer.WithService(cfg.Service),
		tailer.WithPipeline(cfg.Pipeline),
		tailer.EnableDebugFields(c.defaults.enableDebugFields),

		tailer.WithCharacterEncoding(cfg.CharacterEncoding),
		tailer.WithExtraTags(cfg.Tags),
		tailer.WithFromBeginning(cfg.FromBeginning || c.defaults.fileFromBeginning),
		tailer.WithFileSizeThreshold(c.defaults.fileSizeThreshold),
		tailer.WithRemoveAnsiEscapeCodes(cfg.RemoveAnsiEscapeCodes || c.defaults.removeAnsiEscapeCodes),

		tailer.EnableMultiline(c.defaults.enableMultiline),
		tailer.WithMaxMultilineLength(c.defaults.maxMultilineLength),

		tailer.WithMaxOpenFiles(c.defaults.maxOpenFiles),
		tailer.WithIgnoreDeadLog(c.defaults.ignoreDeadLog),
		tailer.WithFieldWhitelist(c.defaults.fieldWhitelist),
	}
	if cfg.autoMultiline {
		opts = append(opts, tailer.WithAutoMultilineExtraPatterns(cfg.extraPatterns))
	} else {
		opts = append(opts, tailer.WithMultilinePattern(cfg.multilinePattern))
	}

	if cfg.FromBeginningThresholdSize > 0 {
		opts = append(opts, tailer.WithFileSizeThreshold(cfg.FromBeginningThresholdSize))
	}

	switch cfg.Type {
	case "file":
		opts = append(opts, tailer.WithTextParserMode(tailer.FileMode))
	case runtime.DockerRuntime:
		opts = append(opts, tailer.WithTextParserMode(tailer.DockerJSONLogMode))
	default:
		opts = append(opts, tailer.WithTextParserMode(tailer.CriLogdMode))
	}

	return append(opts, tailer.WithInsideFilepathFunc(cfg.insideFilepath))
}

type crdLoggingConfig struct {
	key string

	namespaceRegex   string
	podRegex         string
	podLabelSelector string
	containerRegex   string

	namespaceMatch        *regexp.Regexp
	podMatch              *regexp.Regexp
	containerMatch        *regexp.Regexp
	podLabelSelectorMatch labels.Selector

	podTargetLabels []string
	configs         []*logConfig
}

func newCRDLoggingConfig(key string, item *loggingv1alpha1.ClusterLoggingConfig) (*crdLoggingConfig, error) {
	cfg := &crdLoggingConfig{
		key:              key,
		namespaceRegex:   item.Spec.Selector.NamespaceRegex,
		podRegex:         item.Spec.Selector.PodRegex,
		podLabelSelector: item.Spec.Selector.PodLabelSelector,
		containerRegex:   item.Spec.Selector.ContainerRegex,
		podTargetLabels:  make([]string, len(item.Spec.PodTargetLabels)),
	}
	_ = copy(cfg.podTargetLabels, item.Spec.PodTargetLabels)

	var err error

	if cfg.namespaceRegex != "" {
		cfg.namespaceMatch, err = regexp.Compile(cfg.namespaceRegex)
		if err != nil {
			return nil, err
		}
	}
	if cfg.podRegex != "" {
		cfg.podMatch, err = regexp.Compile(cfg.podRegex)
		if err != nil {
			return nil, err
		}
	}
	if cfg.containerRegex != "" {
		cfg.containerMatch, err = regexp.Compile(cfg.containerRegex)
		if err != nil {
			return nil, err
		}
	}
	if cfg.podLabelSelector != "" {
		cfg.podLabelSelectorMatch, err = labels.Parse(cfg.podLabelSelector)
		if err != nil {
			return nil, err
		}
	}

	for _, config := range item.Spec.Configs {
		outputs, err := logtail.ParseOutputs(config.OutputCategories)
		if err != nil {
			return nil, err
		}
		cfg.configs = append(cfg.configs, &logConfig{
			Type:                       config.Type,
			Source:                     config.Source,
			Disable:                    config.Disable,
			Path:                       config.Path,
			StorageIndex:               config.StorageIndex,
			OutputCategories:           outputs,
			Service:                    config.Service,
			CharacterEncoding:          config.CharacterEncoding,
			Pipeline:                   config.Pipeline,
			Multiline:                  config.Multiline,
			RemoveAnsiEscapeCodes:      config.RemoveAnsiEscapeCodes,
			FromBeginning:              config.FromBeginning,
			FromBeginningThresholdSize: config.FromBeginningThresholdSize,
			Tags:                       config.Tags,
		})
	}

	return cfg, nil
}
