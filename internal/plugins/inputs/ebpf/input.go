// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

// Package ebpf wrap ebpf external input to collect eBPF metrics
package ebpf

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/GuanceCloud/cliutils"
	"github.com/GuanceCloud/cliutils/logger"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/metrics"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/external"
)

var (
	_ inputs.ReadEnv   = (*Input)(nil)
	_ inputs.Singleton = (*Input)(nil)
)

var (
	inputName           = "ebpf"
	catalogName         = "host"
	l                   = logger.DefaultSLogger("ebpf")
	AllSupportedPlugins = map[string]bool{
		"ebpf-bash":      true,
		"ebpf-net":       true,
		"ebpf-conntrack": true,
		"ebpf-trace":     true,
		"bpf-netlog":     true,
	}
)

type K8sConf struct {
	URL            string `toml:"kubernetes_url"`
	BearerToken    string `toml:"bearer_token"`
	BearerTokenStr string `toml:"bearer_token_string"`

	WorkloadLabels      []string `toml:"workload_labels"`
	WorkloadLabelPrefix string   `toml:"workload_label_prefix"`
}

type Input struct {
	external.Input
	K8sConf

	NetlogBlacklist  string `toml:"netlog_blacklist"`
	NetlogMetricOnly bool   `toml:"netlog_metric_only"`
	NetlogMetric     bool   `toml:"netlog_metric"`
	NetlogLog        bool   `toml:"netlog_log"`

	NetlogL7LogProtocols []string `toml:"netlog_l7log_protocols"`
	NetlogL7LogHeaders   []string `toml:"netlog_l7log_headers"`

	NetlogFallbackSockets int `toml:"netlog_fallback_sockets"`
	NetlogFallbackBlocks  int `toml:"netlog_fallback_blocks"`
	NetlogSharedBlocks    int `toml:"netlog_shared_blocks"`

	EnabledPlugins              []string `toml:"enabled_plugins"`
	LegacyProbeCleanupThreshold *int     `toml:"legacy_probe_cleanup_threshold"`
	L7NetDisabled               []string `toml:"l7net_disabled"`
	L7NetEnabled                []string `toml:"l7net_enabled"`

	TraceServer string `toml:"trace_server"`
	Conv2DD     bool   `toml:"conv_to_ddtrace"`

	// Deprecated
	TraceAllProcess bool `toml:"trace_all_process"`

	PprofHost string `toml:"pprof_host"`
	PprofPort string `toml:"pprof_port"`

	CPULimit string `toml:"cpu_limit"`
	MemLimit string `toml:"mem_limit"`
	NetLimit string `toml:"net_limit"`

	TraceENVList       []string `toml:"trace_env_list"`
	TraceENVBlacklist  []string `toml:"trace_env_blacklist"`
	TraceNameList      []string `toml:"trace_name_list"`
	TraceNameBlacklist []string `toml:"trace_name_blacklist"`

	EnableUDP                            bool   `toml:"enable_udp"`
	NetworkDiagnostics                   *bool  `toml:"network_diagnostics"`
	NetworkDiagnosticsFullMetrics        bool   `toml:"network_diagnostics_full_metrics"`
	NetworkDiagnosticsMaxGroups          int    `toml:"network_diagnostics_max_groups"`
	NetworkDiagnosticsLogBytesPerMinute  int    `toml:"network_diagnostics_log_bytes_per_minute"`
	NetworkDiagnosticsLogPointsPerMinute int    `toml:"network_diagnostics_log_points_per_minute"`
	IPv6Disabled                         bool   `toml:"ipv6_disabled"`
	EphemeralPort                        int32  `toml:"ephemeral_port"`
	Interval                             string `toml:"interval"`
	SamplingRate                         string `toml:"sampling_rate"`
	SamplingRatePtsPerMin                string `toml:"sampling_rate_pts_per_min"`

	NetworkPathEnabled       bool   `toml:"network_path_enabled"`
	NetworkPathAPI           string `toml:"network_path_api"`
	NetworkPathToken         string `toml:"network_path_token"`
	NetworkPathFlushInterval string `toml:"network_path_flush_interval"`
	NetworkPathBatchSize     int    `toml:"network_path_batch_size"`
	NetworkPathHTTPTimeout   string `toml:"network_path_http_timeout"`
	NetworkPathQueueSize     int    `toml:"network_path_queue_size"`

	OperatorURL string `toml:"operator_url"`

	semStop *cliutils.Sem // start stop signal
}

func (ipt *Input) Singleton() {
}

func appendLegacyProbeCleanupArgs(args []string, threshold *int) []string {
	if threshold != nil {
		return append(args, "--legacy-probe-cleanup-threshold", strconv.Itoa(*threshold))
	}
	return args
}

func (ipt *Input) readLegacyProbeCleanupEnv(envs map[string]string) {
	if v, ok := envs["ENV_INPUT_EBPF_LEGACY_PROBE_CLEANUP_THRESHOLD"]; ok {
		threshold, err := strconv.Atoi(v)
		if err != nil || threshold < 0 || threshold > 500000 {
			threshold = 0
			l.Warn("invalid ENV_INPUT_EBPF_LEGACY_PROBE_CLEANUP_THRESHOLD; bulk historical recovery disabled")
		}
		ipt.LegacyProbeCleanupThreshold = &threshold
	}
}

func appendResourceLimitArgs(args []string, cpuLimit, memLimit, bandwidthLimit string) []string {
	if cpuLimit != "" {
		args = append(args, "--res-cpu", cpuLimit)
	}

	if memLimit != "" {
		args = append(args, "--res-mem", memLimit)
	}

	if bandwidthLimit != "" {
		args = append(args, "--res-bandwidth", bandwidthLimit)
	}

	return args
}

func appendNetlogL7LogArgs(args []string, protocols, headers []string) []string {
	if v := joinTrimmedList(protocols); v != "" {
		args = append(args, "--netlog-protocols", v)
	}
	if v := joinTrimmedList(headers); v != "" {
		args = append(args, "--netlog-l7log-headers", v)
	}

	return args
}

func joinTrimmedList(items []string) string {
	if len(items) == 0 {
		return ""
	}

	out := make([]string, 0, len(items))
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item != "" {
			out = append(out, item)
		}
	}
	return strings.Join(out, ",")
}

func splitTrimmedList(v string) []string {
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func appendNetlogCaptureLimitArgs(args []string, fallbackSockets, fallbackBlocks, sharedBlocks int) []string {
	if fallbackSockets > 0 {
		args = append(args, "--netlog-fallback-sockets", strconv.Itoa(fallbackSockets))
	}
	if fallbackBlocks > 0 {
		args = append(args, "--netlog-fallback-blocks", strconv.Itoa(fallbackBlocks))
	}
	if sharedBlocks > 0 {
		args = append(args, "--netlog-shared-blocks", strconv.Itoa(sharedBlocks))
	}

	return args
}

func appendNetworkDiagnosticArgs(args []string, ipt *Input) []string {
	if ipt == nil {
		return args
	}
	if ipt.NetworkDiagnostics != nil && !*ipt.NetworkDiagnostics {
		args = append(args, "--network-diagnostics-disabled")
	}
	if ipt.NetworkDiagnosticsFullMetrics {
		args = append(args, "--network-diagnostics-full-metrics")
	}
	if ipt.NetworkDiagnosticsMaxGroups > 0 {
		args = append(args, "--network-diagnostics-max-groups", strconv.Itoa(ipt.NetworkDiagnosticsMaxGroups))
	}
	if ipt.NetworkDiagnosticsLogPointsPerMinute > 0 {
		args = append(args, "--network-diagnostics-log-points-per-minute", strconv.Itoa(ipt.NetworkDiagnosticsLogPointsPerMinute))
	}
	if ipt.NetworkDiagnosticsLogBytesPerMinute > 0 {
		args = append(args, "--network-diagnostics-log-bytes-per-minute", strconv.Itoa(ipt.NetworkDiagnosticsLogBytesPerMinute))
	}
	return args
}

func appendNetworkPathArgs(args []string, ipt *Input) []string {
	if ipt == nil || !ipt.NetworkPathEnabled {
		return args
	}
	args = append(args, "--network-path-enabled")
	if ipt.NetworkPathAPI != "" {
		args = append(args, "--network-path-api", ipt.NetworkPathAPI)
	}
	if ipt.NetworkPathFlushInterval != "" {
		args = append(args, "--network-path-flush-interval", ipt.NetworkPathFlushInterval)
	}
	if ipt.NetworkPathBatchSize > 0 {
		args = append(args, "--network-path-batch-size", strconv.Itoa(ipt.NetworkPathBatchSize))
	}
	if ipt.NetworkPathHTTPTimeout != "" {
		args = append(args, "--network-path-http-timeout", ipt.NetworkPathHTTPTimeout)
	}
	if ipt.NetworkPathQueueSize > 0 {
		args = append(args, "--network-path-queue-size", strconv.Itoa(ipt.NetworkPathQueueSize))
	}
	return args
}

// The external input supplies an explicit environment. Keep collector-specific
// settings from the parent; explicit inputs.ebpf.envs entries take precedence.
func appendInheritedEBPFEnvs(envs, inherited []string) []string {
	result := make([]string, 0, len(envs))
	for _, env := range inherited {
		key, _, _ := strings.Cut(env, "=")
		if strings.HasPrefix(key, "DK_EBPF_") || key == "HOST_PROC" || key == "HOST_SYS" || key == "HOST_ROOT" {
			result = append(result, env)
		}
	}
	return append(result, envs...)
}

func appendNetworkPathEnvs(envs []string, ipt *Input) []string {
	if ipt == nil || !ipt.NetworkPathEnabled || ipt.NetworkPathToken == "" {
		return envs
	}
	return append(envs, "DKE_NETWORK_PATH_TOKEN="+ipt.NetworkPathToken)
}

func (ipt *Input) Run() {
	l = logger.SLogger(inputName)
	tick := time.NewTicker(time.Second * 60)
	defer tick.Stop()

loop:
	for {
		if !(runtime.GOOS == "linux" && (runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64" || runtime.GOARCH == "386")) {
			l.Error("unsupport OS/Arch")

			metrics.FeedLastError(inputName,
				fmt.Sprintf("ebpf not support %s/%s ",
					runtime.GOOS, runtime.GOARCH))
		}

		cmd := strings.Split(ipt.Input.Cmd, " ")
		var execFile string
		if len(cmd) > 0 {
			execFile = cmd[0]
		} else {
			execFile = filepath.Join(datakit.InstallDir, "externals", "datakit-ebpf")
			ipt.Input.Cmd = execFile
		}
		if _, err := os.Stat(execFile); err == nil {
			break loop
		} else {
			l.Errorf("please run `datakit install --ebpf`")
		}

		select {
		case <-tick.C:
		case <-datakit.Exit.Wait():
			l.Info("ebpf input exit")
			return

		case <-ipt.semStop.Wait():
			l.Info("ebpf input return")
			return
		}
	}

	matchHost := regexp.MustCompile("--hostname")
	haveHostNameArg := false
	if ipt.Input.Args == nil {
		ipt.Input.Args = []string{}
	}
	ipt.Input.Envs = appendInheritedEBPFEnvs(ipt.Input.Envs, os.Environ())
	for _, arg := range ipt.Input.Args {
		haveHostNameArg = matchHost.MatchString(arg)
		if haveHostNameArg {
			break
		}
	}
	if !haveHostNameArg {
		if datakit.RenamedHostname != "" {
			ipt.Input.Args = append(ipt.Input.Args, "--hostname", datakit.RenamedHostname)
		} else {
			ipt.Input.Args = append(ipt.Input.Args, "--hostname", datakit.DKHost)
		}
	}

	if ipt.URL != "" {
		ipt.Input.Envs = append(ipt.Input.Envs,
			fmt.Sprintf("DKE_K8S_URL=%s", ipt.K8sConf.URL))
	}
	if ipt.BearerToken != "" {
		ipt.Input.Envs = append(ipt.Input.Envs,
			fmt.Sprintf("DKE_K8S_BEARER_TOKEN_PATH=%s", ipt.K8sConf.BearerToken))
	}
	if ipt.BearerTokenStr != "" {
		ipt.Input.Envs = append(ipt.Input.Envs,
			fmt.Sprintf("DKE_K8S_BEARER_TOKEN=%s", ipt.K8sConf.BearerTokenStr))
	}
	if len(ipt.WorkloadLabels) > 0 {
		ipt.Input.Envs = append(
			ipt.Input.Envs,
			fmt.Sprintf("DKE_K8S_WORKLOAD_LABELS=%s",
				strings.Join(ipt.WorkloadLabels, ","),
			),
		)
		if ipt.WorkloadLabelPrefix != "" {
			ipt.Input.Envs = append(
				ipt.Input.Envs,
				fmt.Sprintf("DKE_K8S_WORKLOAD_LABEL_PREFIX=%s",
					ipt.WorkloadLabelPrefix),
			)
		}
	}

	if ipt.OperatorURL != "" {
		ipt.Input.Envs = append(ipt.Input.Envs,
			fmt.Sprintf("DKE_K8S_OPERATOR_URL=%s", ipt.OperatorURL))
	}

	if ipt.NetlogBlacklist != "" {
		ipt.Input.Envs = append(ipt.Input.Envs,
			fmt.Sprintf("DKE_NETLOG_NET_FILTER=%s", ipt.NetlogBlacklist))
	}

	if ipt.L7NetDisabled == nil && ipt.L7NetEnabled == nil {
		ipt.L7NetEnabled = []string{"httpflow"}
	}

	if len(ipt.L7NetEnabled) > 0 {
		ipt.Input.Args = append(ipt.Input.Args,
			"--l7net-enabled", strings.Join(ipt.L7NetEnabled, ","))
	} else if len(ipt.L7NetDisabled) > 0 {
		ipt.Input.Args = append(ipt.Input.Args,
			"--l7net-disabled", strings.Join(ipt.L7NetDisabled, ","))
	}

	if ipt.PprofHost != "" {
		ipt.Input.Args = append(ipt.Input.Args,
			"--pprof-host", ipt.PprofHost)
	}

	if ipt.PprofPort != "" {
		ipt.Input.Args = append(ipt.Input.Args,
			"--pprof-port", ipt.PprofPort)
	}

	ipt.Input.Args = appendNetworkDiagnosticArgs(ipt.Input.Args, ipt)
	ipt.Input.Args = appendLegacyProbeCleanupArgs(ipt.Input.Args, ipt.LegacyProbeCleanupThreshold)
	if ipt.EnableUDP {
		ipt.Input.Args = append(ipt.Input.Args, "--netflow-udp")
	}
	if ipt.IPv6Disabled {
		ipt.Input.Args = append(ipt.Input.Args,
			"--ipv6-disabled")
	}

	if ipt.EphemeralPort >= 0 {
		ipt.Input.Args = append(ipt.Input.Args,
			"--ephemeral_port", strconv.FormatInt(int64(ipt.EphemeralPort), 10))
	}

	if ipt.Interval != "" {
		ipt.Input.Args = append(ipt.Input.Args,
			"--interval", ipt.Interval)
	}
	ipt.Input.Args = appendNetworkPathArgs(ipt.Input.Args, ipt)
	ipt.Input.Envs = appendNetworkPathEnvs(ipt.Input.Envs, ipt)

	{
		var netlogArgs []string
		if ipt.NetlogMetric {
			netlogArgs = append(netlogArgs, "--netlog-metric")
		}
		if !ipt.NetlogMetricOnly || ipt.NetlogLog {
			netlogArgs = append(netlogArgs, "--netlog-log")
		}
		netlogArgs = appendNetlogL7LogArgs(netlogArgs,
			ipt.NetlogL7LogProtocols, ipt.NetlogL7LogHeaders)
		netlogArgs = appendNetlogCaptureLimitArgs(netlogArgs,
			ipt.NetlogFallbackSockets, ipt.NetlogFallbackBlocks, ipt.NetlogSharedBlocks)

		ipt.Input.Args = append(ipt.Input.Args, netlogArgs...)
	}

	if ipt.TraceServer != "" {
		ipt.Input.Args = append(ipt.Input.Args,
			"--trace-server", ipt.TraceServer)
	}

	if ipt.TraceAllProcess {
		ipt.Input.Args = append(ipt.Input.Args,
			"--trace-allprocess")
	}
	if len(ipt.TraceENVList) > 0 {
		ipt.Input.Args = append(ipt.Input.Args,
			"--trace-env-list", strings.Join(ipt.TraceENVList, ","))
	}
	if len(ipt.TraceENVBlacklist) > 0 {
		ipt.Input.Args = append(ipt.Input.Args,
			"--trace-env-blacklist", strings.Join(ipt.TraceENVBlacklist, ","))
	}

	if len(ipt.TraceNameList) > 0 {
		ipt.Input.Args = append(ipt.Input.Args,
			"--trace-name-list", strings.Join(ipt.TraceNameList, ","))
	}
	if len(ipt.TraceNameBlacklist) > 0 {
		ipt.Input.Args = append(ipt.Input.Args,
			"--trace-name-blacklist", strings.Join(ipt.TraceNameBlacklist, ","))
	}

	if ipt.Conv2DD {
		ipt.Input.Args = append(ipt.Input.Args,
			"--conv-to-ddtrace")
	}
	ipt.Input.Args = appendResourceLimitArgs(ipt.Input.Args,
		ipt.CPULimit, ipt.MemLimit, ipt.NetLimit)

	if ipt.SamplingRate != "" {
		ipt.Input.Args = append(ipt.Input.Args,
			"--sampling-rate", ipt.SamplingRate)
	} else if ipt.SamplingRatePtsPerMin != "" {
		ipt.Input.Args = append(ipt.Input.Args,
			"--sampling-rate-ptsperminute", ipt.SamplingRatePtsPerMin)
	}

	if len(ipt.EnabledPlugins) == 0 {
		ipt.EnabledPlugins = []string{"ebpf-net"}
	}

	enablePlugins := []string{}
	for _, nameP := range ipt.EnabledPlugins {
		if v, ok := AllSupportedPlugins[nameP]; ok && v {
			enablePlugins = append(enablePlugins, nameP)
		}
	}
	if len(enablePlugins) > 0 {
		ipt.Input.Args = append(ipt.Input.Args,
			"--enabled", strings.Join(enablePlugins, ","))
		ipt.Input.Args = append([]string{"run"}, ipt.Input.Args...)
		l.Infof("ebpf input started")
		ipt.Input.Run()
	} else {
		l.Warn("no ebpf plugins enabled")
		metrics.FeedLastError(inputName, "no ebpf plugins enabled")
	}
	l.Infof("ebpf input exit")
}

func (ipt *Input) Terminate() {
	if ipt.semStop != nil {
		ipt.semStop.Close()
	}
	ipt.Input.Terminate()
}

func (*Input) Catalog() string { return catalogName }

func (*Input) SampleConfig() string { return configSample }

func (*Input) SampleMeasurement() []inputs.Measurement {
	return []inputs.Measurement{
		&ConnStatsM{},
		&NetworkDiagnosticM{},
		&NetworkEventM{},
		&DNSStatsM{},
		&BashM{},
		&HTTPFlowM{},
		&BPFL4Log{},
		&BPFL7Log{},
		&EBPFTrace{},
	}
}

func (*Input) AvailableArchs() []string {
	return []string{datakit.OSLabelLinux, datakit.LabelK8s}
}

// ReadEnv support envs：
//
// ENV_INPUT_EBPF_ENABLED_PLUGINS : []string
// ENV_INPUT_EBPF_L7NET_ENABLED   : []string
// ENV_INPUT_EBPF_IPV6_DISABLED   : bool
// ENV_INPUT_EBPF_ENABLE_UDP      : bool
// ENV_INPUT_EBPF_LEGACY_PROBE_CLEANUP_THRESHOLD : int
// ENV_INPUT_EBPF_EPHEMERAL_PORT  : int32
// ENV_INPUT_EBPF_INTERVAL        : string
// ENV_INPUT_EBPF_PPROF_HOST      : string
// ENV_INPUT_EBPF_PPROF_PORT      : string
// ENV_INPUT_EBPF_NETWORK_PATH_ENABLED        : bool
// ENV_INPUT_EBPF_NETWORK_PATH_API            : string
// ENV_INPUT_EBPF_NETWORK_PATH_TOKEN          : string
// ENV_INPUT_EBPF_NETWORK_PATH_FLUSH_INTERVAL : string
// ENV_INPUT_EBPF_NETWORK_PATH_BATCH_SIZE     : int
// ENV_INPUT_EBPF_NETWORK_PATH_HTTP_TIMEOUT   : string
// ENV_INPUT_EBPF_NETWORK_PATH_QUEUE_SIZE     : int
//
// ENV_INPUT_EBPF_NETLOG_BLACKLIST   : string
// ENV_INPUT_EBPF_NETLOG_METRIC_ONLY : bool
// ENV_INPUT_EBPF_NETLOG_METRIC      : bool
// ENV_INPUT_EBPF_NETLOG_LOG         : bool
// ENV_INPUT_EBPF_NETLOG_L7LOG_PROTOCOLS : []string
// ENV_INPUT_EBPF_NETLOG_L7LOG_HEADERS   : []string
// ENV_INPUT_EBPF_NETLOG_FALLBACK_SOCKETS : int
// ENV_INPUT_EBPF_NETLOG_FALLBACK_BLOCKS  : int
// ENV_INPUT_EBPF_NETLOG_SHARED_BLOCKS    : int
//
// ENV_INPUT_EBPF_CPU_LIMIT : string
// ENV_INPUT_EBPF_MEM_LIMIT : string
// ENV_INPUT_EBPF_NET_LIMIT : string
//
// ENV_INPUT_EBPF_CONV_TO_DDTRACE      : bool
// ENV_INPUT_EBPF_TRACE_SERVER         : string
// ENV_INPUT_EBPF_TRACE_ENV_LIST       : string
// ENV_INPUT_EBPF_TRACE_ENV_BLACKLIST  : string
// ENV_INPUT_EBPF_TRACE_NAME_LIST      : string
// ENV_INPUT_EBPF_TRACE_NAME_BLACKLIST : string
//
// ENV_INPUT_EBPF_SAMPLING_RATE           : string
// ENV_INPUT_EBPF_SAMPLING_RATE_PTSPERMIN : string.
//
// ENV_INPUT_EBPF_WORKLOAD_LABELS      : []string
// ENV_INPUT_EBPF_WORKLOAD_LABEL_PREFIX: string.
//
// ENV_INPUT_EBPF_OPERATOR_URL : string
//
//   - Example: `https://datakit-operator.datakit.svc:443`
func (ipt *Input) ReadEnv(envs map[string]string) {
	ipt.readLegacyProbeCleanupEnv(envs)
	if v, ok := envs["ENV_INPUT_EBPF_PPROF_HOST"]; ok {
		ipt.PprofHost = v
	}
	if v, ok := envs["ENV_INPUT_EBPF_PPROF_PORT"]; ok {
		ipt.PprofPort = v
	}

	if pluginList, ok := envs["ENV_INPUT_EBPF_ENABLED_PLUGINS"]; ok {
		l.Debugf("add enabled_plugins from ENV: %v", pluginList)
		ipt.EnabledPlugins = strings.Split(pluginList, ",")
	}

	if v, ok := envs["ENV_INPUT_EBPF_WORKLOAD_LABELS"]; ok {
		ipt.WorkloadLabels = strings.Split(v, ",")
	}

	if v, ok := envs["ENV_INPUT_EBPF_WORKLOAD_LABEL_PREFIX"]; ok {
		ipt.WorkloadLabelPrefix = v
	}

	if l7netEnabledList, ok := envs["ENV_INPUT_EBPF_L7NET_ENABLED"]; ok {
		l.Debugf("add l7net_enabled from ENV: %v", l7netEnabledList)
		ipt.L7NetEnabled = strings.Split(l7netEnabledList, ",")
	}

	if envset, ok := envs["ENV_INPUT_EBPF_TRACE_ENV_LIST"]; ok {
		l.Debug("add env list from ENV: %v", envset)
		ipt.TraceENVList = strings.Split(envset, ",")
	}

	if envBlack, ok := envs["ENV_INPUT_EBPF_TRACE_ENV_BLACKLIST"]; ok {
		l.Debug("add env blacklist from ENV: %v", envBlack)
		ipt.TraceENVBlacklist = strings.Split(envBlack, ",")
	}

	if nameset, ok := envs["ENV_INPUT_EBPF_TRACE_NAME_LIST"]; ok {
		l.Debug("add process name list from ENV: %v", nameset)
		ipt.TraceNameList = strings.Split(nameset, ",")
	}

	if nameBlack, ok := envs["ENV_INPUT_EBPF_TRACE_NAME_BLACKLIST"]; ok {
		l.Debug("add process name blacklist from ENV: %v", nameBlack)
		ipt.TraceNameBlacklist = strings.Split(nameBlack, ",")
	}

	ipt.readNetworkEnv(envs)
	if v, ok := envs["ENV_INPUT_EBPF_IPV6_DISABLED"]; ok {
		switch v {
		case "", "f", "false", "FALSE", "False", "0": //nolint:goconst
			ipt.IPv6Disabled = false
		default:
			ipt.IPv6Disabled = true
		}
	}

	if v, ok := envs["ENV_INPUT_EBPF_EPHEMERAL_PORT"]; ok {
		if p, err := strconv.ParseInt(v, 10, 32); err != nil {
			l.Warn("parse ENV_INPUT_EBPF_EPHEMERAL_PORT: %w", err)
		} else {
			ipt.EphemeralPort = int32(p)
		}
	}

	if v, ok := envs["ENV_INPUT_EBPF_INTERVAL"]; ok {
		ipt.Interval = v
	}
	if v, ok := envs["ENV_INPUT_EBPF_NETWORK_PATH_ENABLED"]; ok {
		switch v {
		case "", "f", "false", "FALSE", "False", "0":
			ipt.NetworkPathEnabled = false
		default:
			ipt.NetworkPathEnabled = true
		}
	}
	if v, ok := envs["ENV_INPUT_EBPF_NETWORK_PATH_API"]; ok {
		ipt.NetworkPathAPI = v
	}
	if v, ok := envs["ENV_INPUT_EBPF_NETWORK_PATH_TOKEN"]; ok {
		ipt.NetworkPathToken = v
	}
	if v, ok := envs["ENV_INPUT_EBPF_NETWORK_PATH_FLUSH_INTERVAL"]; ok {
		ipt.NetworkPathFlushInterval = v
	}
	if v, ok := envs["ENV_INPUT_EBPF_NETWORK_PATH_BATCH_SIZE"]; ok {
		if n, err := strconv.Atoi(v); err != nil {
			l.Warnf("parse ENV_INPUT_EBPF_NETWORK_PATH_BATCH_SIZE: %v", err)
		} else {
			ipt.NetworkPathBatchSize = n
		}
	}
	if v, ok := envs["ENV_INPUT_EBPF_NETWORK_PATH_HTTP_TIMEOUT"]; ok {
		ipt.NetworkPathHTTPTimeout = v
	}
	if v, ok := envs["ENV_INPUT_EBPF_NETWORK_PATH_QUEUE_SIZE"]; ok {
		if n, err := strconv.Atoi(v); err != nil {
			l.Warnf("parse ENV_INPUT_EBPF_NETWORK_PATH_QUEUE_SIZE: %v", err)
		} else {
			ipt.NetworkPathQueueSize = n
		}
	}

	if v, ok := envs["ENV_INPUT_EBPF_TRACE_SERVER"]; ok {
		ipt.TraceServer = v
	}

	if v, ok := envs["ENV_INPUT_EBPF_CONV_TO_DDTRACE"]; ok {
		switch v {
		case "", "f", "false", "FALSE", "False", "0":
			ipt.Conv2DD = false
		default:
			ipt.Conv2DD = true
		}
	}

	if v, ok := envs["ENV_NETLOG_BLACKLIST"]; ok {
		ipt.NetlogBlacklist = v
	}

	if v, ok := envs["ENV_INPUT_EBPF_NETLOG_BLACKLIST"]; ok {
		ipt.NetlogBlacklist = v
	}

	if v, ok := envs["ENV_NETLOG_METRIC_ONLY"]; ok {
		switch v {
		case "", "f", "false", "FALSE", "False", "0":
			ipt.NetlogMetricOnly = false
		default:
			ipt.NetlogMetricOnly = true
		}
	}

	if v, ok := envs["ENV_INPUT_EBPF_NETLOG_METRIC_ONLY"]; ok {
		switch v {
		case "", "f", "false", "FALSE", "False", "0":
			ipt.NetlogMetricOnly = false
		default:
			ipt.NetlogMetricOnly = true
		}
	}

	if v, ok := envs["ENV_NETLOG_METRIC"]; ok {
		switch v {
		case "", "f", "false", "FALSE", "False", "0":
			ipt.NetlogMetric = false
		default:
			ipt.NetlogMetric = true
		}
	}

	if v, ok := envs["ENV_INPUT_EBPF_NETLOG_METRIC"]; ok {
		switch v {
		case "", "f", "false", "FALSE", "False", "0":
			ipt.NetlogMetric = false
		default:
			ipt.NetlogMetric = true
		}
	}

	if v, ok := envs["ENV_NETLOG_LOG"]; ok {
		switch v {
		case "", "f", "false", "FALSE", "False", "0":
			ipt.NetlogLog = false
		default:
			ipt.NetlogLog = true
		}
	}

	if v, ok := envs["ENV_INPUT_EBPF_NETLOG_LOG"]; ok {
		switch v {
		case "", "f", "false", "FALSE", "False", "0":
			ipt.NetlogLog = false
		default:
			ipt.NetlogLog = true
		}
	}

	if v, ok := envs["ENV_INPUT_EBPF_NETLOG_L7LOG_PROTOCOLS"]; ok {
		ipt.NetlogL7LogProtocols = splitTrimmedList(v)
	}

	if v, ok := envs["ENV_INPUT_EBPF_NETLOG_L7LOG_HEADERS"]; ok {
		ipt.NetlogL7LogHeaders = splitTrimmedList(v)
	}

	if v, ok := envs["ENV_INPUT_EBPF_NETLOG_FALLBACK_SOCKETS"]; ok {
		if n, err := strconv.Atoi(v); err != nil {
			l.Warnf("parse ENV_INPUT_EBPF_NETLOG_FALLBACK_SOCKETS: %v", err)
		} else {
			ipt.NetlogFallbackSockets = n
		}
	}

	if v, ok := envs["ENV_INPUT_EBPF_NETLOG_FALLBACK_BLOCKS"]; ok {
		if n, err := strconv.Atoi(v); err != nil {
			l.Warnf("parse ENV_INPUT_EBPF_NETLOG_FALLBACK_BLOCKS: %v", err)
		} else {
			ipt.NetlogFallbackBlocks = n
		}
	}

	if v, ok := envs["ENV_INPUT_EBPF_NETLOG_SHARED_BLOCKS"]; ok {
		if n, err := strconv.Atoi(v); err != nil {
			l.Warnf("parse ENV_INPUT_EBPF_NETLOG_SHARED_BLOCKS: %v", err)
		} else {
			ipt.NetlogSharedBlocks = n
		}
	}

	if v, ok := envs["ENV_INPUT_EBPF_CPU_LIMIT"]; ok {
		ipt.CPULimit = v
	}
	if v, ok := envs["ENV_INPUT_EBPF_MEM_LIMIT"]; ok {
		ipt.MemLimit = v
	}
	if v, ok := envs["ENV_INPUT_EBPF_NET_LIMIT"]; ok {
		ipt.NetLimit = v
	}

	// ENV_INPUT_EBPF_SAMPLING_RATE           : string
	// ENV_INPUT_EBPF_SAMPLING_RATE_PTSPERMIN : string
	if v, ok := envs["ENV_INPUT_EBPF_SAMPLING_RATE"]; ok {
		ipt.SamplingRate = v
	}

	if v, ok := envs["ENV_INPUT_EBPF_SAMPLING_RATE_PTSPERMIN"]; ok {
		ipt.SamplingRatePtsPerMin = v
	}

	if v, ok := envs["ENV_INPUT_EBPF_OPERATOR_URL"]; ok {
		ipt.OperatorURL = strings.TrimSpace(v)
	}
}

func init() { //nolint:gochecknoinits
	inputs.Add(inputName, func() inputs.Input {
		ret := &Input{
			semStop:          cliutils.NewSem(),
			EnabledPlugins:   []string{},
			Input:            *external.NewInput(),
			EphemeralPort:    -1,
			NetlogMetric:     true,
			NetlogLog:        false,
			NetlogMetricOnly: true,
		}
		ret.Input.Election = false
		// Allow probe detach and final capture/output draining before fallback kill.
		ret.Input.ShutdownGrace = 20 * time.Second
		configureLifecycle(&ret.Input)
		return ret
	})
}

func (ipt *Input) readNetworkEnv(envs map[string]string) {
	if v, ok := envs["ENV_INPUT_EBPF_ENABLE_UDP"]; ok {
		if enabled, err := strconv.ParseBool(v); err != nil {
			l.Warnf("parse ENV_INPUT_EBPF_ENABLE_UDP: %v", err)
		} else {
			ipt.EnableUDP = enabled
		}
	}
	if v, ok := envs["ENV_INPUT_EBPF_NETWORK_DIAGNOSTICS"]; ok {
		if on, err := strconv.ParseBool(v); err == nil {
			ipt.NetworkDiagnostics = &on
		} else {
			l.Warnf("parse ENV_INPUT_EBPF_NETWORK_DIAGNOSTICS: %v", err)
		}
	}
	if v, ok := envs["ENV_INPUT_EBPF_NETWORK_DIAGNOSTICS_FULL_METRICS"]; ok {
		if on, err := strconv.ParseBool(v); err == nil {
			ipt.NetworkDiagnosticsFullMetrics = on
		} else {
			l.Warnf("parse ENV_INPUT_EBPF_NETWORK_DIAGNOSTICS_FULL_METRICS: %v", err)
		}
	}
	for _, item := range []struct {
		key    string
		target *int
	}{
		{"ENV_INPUT_EBPF_NETWORK_DIAGNOSTICS_MAX_GROUPS", &ipt.NetworkDiagnosticsMaxGroups},
		{"ENV_INPUT_EBPF_NETWORK_DIAGNOSTICS_LOG_BYTES_PER_MINUTE", &ipt.NetworkDiagnosticsLogBytesPerMinute},
		{"ENV_INPUT_EBPF_NETWORK_DIAGNOSTICS_LOG_POINTS_PER_MINUTE", &ipt.NetworkDiagnosticsLogPointsPerMinute},
	} {
		if v, ok := envs[item.key]; ok {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				*item.target = n
			} else {
				l.Warnf("invalid %s=%q", item.key, v)
			}
		}
	}
}
