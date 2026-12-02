// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux
// +build linux

package logfwd

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"net/url"
	"os"
	"sync"
	"time"

	"github.com/GuanceCloud/cliutils/logger"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/tailer"
)

var (
	log         = logger.DefaultSLogger("logfwd")
	loggerLevel = os.Getenv("LOGFWD_LOG_LEVEL")
)

func initLogger() {
	lopt := &logger.Option{
		Level: "info",
		Flags: (logger.OPT_DEFAULT | logger.OPT_STDOUT),
	}

	if loggerLevel == "debug" {
		lopt.Level = "debug"
	}

	if err := logger.InitRoot(lopt); err != nil {
		return
	}

	log = logger.SLogger("logfwd")
}

func StartLogForwarding(ctx context.Context) error {
	initLogger()

	datakitEndpoint, operatorURL, err := getEndpointConfig()
	if err != nil {
		return fmt.Errorf("failed to get endpoint config: %w", err)
	}

	log.Infof("logfwd endpoints: datakit=%s operator=%s",
		datakitEndpoint, operatorURL)

	runner := newRunner(datakitEndpoint, operatorURL)

	// Read and parse pod labels from /etc/podinfo/labels
	podLabels, podLabelsStr, err := readPodLabels("/etc/podinfo/labels")
	if err != nil {
		if operatorURL != "" {
			log.Warnf("failed to read pod labels: %v", err)
		} else {
			log.Debugf("pod labels file not found, skip: %v", err)
		}
		podLabels = make(map[string]string)
		podLabelsStr = ""
	} else {
		log.Infof("loaded %d pod labels", len(podLabels))
	}
	runner.podLabels = podLabels
	runner.podLabelsStr = podLabelsStr

	if err := runner.Start(); err != nil {
		return fmt.Errorf("failed to start runner: %w", err)
	}

	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		runner.watch(ctx)
	}()
	<-ctx.Done()
	runner.Stop(watcherDone)

	log.Info("logfwd stopped")
	return nil
}

const drainTimeout = 10 * time.Second

type runningTailers struct {
	tailers []*tailer.Tailer
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

func stopTailers(groups ...*runningTailers) {
	for _, group := range groups {
		if group == nil {
			continue
		}
		for _, t := range group.tailers {
			t.Close()
		}
	}
	for _, group := range groups {
		if group != nil {
			group.wg.Wait()
			group.cancel()
		}
	}
}

type runner struct {
	datakitEndpoint             string
	envTailers, operatorTailers *runningTailers
	operatorConfigMD5           string
	wsClient                    *websocketClient
	ctx                         context.Context
	cancel                      context.CancelFunc
	writerDone                  chan struct{}
	operatorClient              *operatorClient
	podLabels                   map[string]string
	podLabelsStr                string
}

func newRunner(datakitEndpoint, operatorURL string) *runner {
	return &runner{datakitEndpoint: datakitEndpoint, operatorClient: newOperatorClient(operatorURL)}
}

func (r *runner) Start() error {
	timeout := 5 * time.Second
	if value := os.Getenv("LOGFWD_WRITE_TIMEOUT"); value != "" {
		var err error
		timeout, err = time.ParseDuration(value)
		if err != nil || timeout <= 0 {
			return fmt.Errorf("LOGFWD_WRITE_TIMEOUT must be a positive duration")
		}
	}
	u, err := url.Parse("ws://" + r.datakitEndpoint + "/logfwd")
	if err != nil {
		return err
	}
	r.wsClient = newWebsocketClient(u, timeout)
	r.ctx, r.cancel = context.WithCancel(context.Background())
	r.writerDone = make(chan struct{})
	go func() {
		defer close(r.writerDone)
		r.wsClient.start(r.ctx)
	}()

	if err := r.handleEnvConfigs(); err != nil {
		log.Errorf("failed to handle env configs: %v", err)
	}
	log.Info("logfwd runner started")
	return nil
}

func (r *runner) Stop(watcherDone <-chan struct{}) {
	// An Operator reload may already be draining when SIGTERM arrives.
	deadline := time.AfterFunc(drainTimeout, r.cancel)
	<-watcherDone
	stopTailers(r.envTailers, r.operatorTailers)
	close(r.wsClient.dataCh)
	<-r.writerDone
	if !deadline.Stop() {
		log.Warn("logfwd shutdown deadline reached, pending logs may be lost")
	}
	r.cancel()
}

func (r *runner) handleEnvConfigs() error {
	logConfigsStr, err := getEffectiveEnvLogConfigs()
	if err != nil {
		return fmt.Errorf("failed to resolve env log configs: %w", err)
	}

	if logConfigsStr == "" {
		return nil
	}

	log.Info("processing environment log configs")
	configs, err := parseLogConfigs(logConfigsStr)
	if err != nil {
		return fmt.Errorf("failed to parse env log configs: %w", err)
	}

	r.envTailers, err = r.createTailers(configs, "env")
	return err
}

func (r *runner) createTailers(configs []*logConfig, name string) (*runningTailers, error) {
	if len(configs) == 0 {
		log.Debugf("no %s configs to create tailers for", name)
		return nil, nil
	}

	ctx, cancel := context.WithCancel(r.ctx)
	group := &runningTailers{cancel: cancel}
	var errors []string
	for _, cfg := range configs {
		if cfg.Disable || cfg.Path == "" {
			continue
		}

		log.Infof("creating tailer for path: %s", cfg.Path)

		forward := forwardFunc(cfg, func(data []byte) error {
			return r.wsClient.enqueue(ctx, data)
		})
		t, err := tailer.NewTailer([]string{cfg.Path}, buildTailerOptions(ctx, cfg, forward)...)
		if err != nil {
			errMsg := fmt.Sprintf("failed to create tailer for path %s: %v", cfg.Path, err)
			log.Warnf(errMsg)
			errors = append(errors, errMsg)
			continue
		}
		group.tailers = append(group.tailers, t)
		group.wg.Go(t.Start)
	}

	// If all tailers failed to create, return an error
	if len(group.tailers) == 0 && len(errors) > 0 {
		cancel()
		return nil, fmt.Errorf("failed to create any %s tailers: %v", name, errors)
	}

	log.Infof("created %d %s tailers", len(group.tailers), name)
	return group, nil
}

func (r *runner) handleOperatorConfigs(ctx context.Context) {
	if r.operatorClient == nil {
		return
	}

	log.Debugf("fetching operator configs for pod: namespace=%s, name=%s, labels=%s",
		podNamespace, podName, r.podLabelsStr)

	apiResp, err := r.operatorClient.fetchOperatorResponse(ctx, podNamespace, podName, r.podLabelsStr)
	if err != nil {
		log.Errorf("failed to fetch operator configs for pod %s/%s: %v", podNamespace, podName, err)
		return
	}

	// Parse configs from response
	var loggingConfigs []logConfig
	if apiResp.Configs != "" {
		if err := json.Unmarshal([]byte(apiResp.Configs), &loggingConfigs); err != nil {
			log.Errorf("failed to unmarshal configs: %v", err)
			return
		}
	}

	configName := "unknown"
	if apiResp.Name != "" {
		configName = apiResp.Name
	}

	// Calculate MD5 of new configs (marshal parsed configs to ensure consistent hash)
	configData, err := json.Marshal(loggingConfigs)
	if err != nil {
		log.Errorf("failed to marshal operator configs for MD5: %v", err)
		return
	}
	h := fnv.New32a()
	_, _ = h.Write(configData)
	newMD5 := fmt.Sprintf("%x", h.Sum(nil))

	// Check if configs have changed
	currentMD5 := r.operatorConfigMD5

	if newMD5 == currentMD5 {
		log.Debugf("operator configs unchanged for pod %s/%s, configName=%s, MD5: %s", podNamespace, podName, configName, currentMD5)
		return
	}

	log.Infof("operator configs changed for pod %s/%s, configName=%s, updating tailers", podNamespace, podName, configName)

	// Process configs
	configs := make([]*logConfig, len(loggingConfigs))
	for i, lc := range loggingConfigs {
		cfg := lc
		processConfig(&cfg)
		setTagsFromPodLabels(&cfg, r.podLabels, apiResp.PodTargetLabels)
		configs[i] = &cfg
	}

	// Update tailers with new configs
	if group := r.operatorTailers; group != nil {
		deadline := time.AfterFunc(drainTimeout, group.cancel)
		stopTailers(group)
		deadline.Stop()
		r.operatorTailers = nil
	}
	if ctx.Err() != nil {
		return
	}
	r.operatorTailers, err = r.createTailers(configs, "operator")
	if err != nil {
		log.Errorf("failed to update operator tailers: %v", err)
		return
	}

	// Update stored MD5
	r.operatorConfigMD5 = newMD5

	log.Infof("operator configs updated successfully for pod %s/%s, configName=%s, %d configs processed",
		podNamespace, podName, configName, len(configs))
}

func (r *runner) watch(ctx context.Context) {
	if r.operatorClient == nil {
		return
	}
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			r.handleOperatorConfigs(ctx)
		}
	}
}
