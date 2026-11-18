//go:build linux
// +build linux

// Package run implements datakit-ebpf run command
package run

import (
	"crypto/tls"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	k8sclient "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/kubernetes/client"
	k8scli "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/pkg/cli"
)

var (
	EnvPrefix = "DKE_"

	EnvK8sURL = "K8S_URL"

	//nolint:gosec
	EnvBearerToken = "K8S_BEARER_TOKEN"
	//nolint:gosec
	EnvBearerTokenPath = "K8S_BEARER_TOKEN_PATH"
	EnvKubeConfig      = "K8S_KUBECONFIG"
	EnvOperatorURL     = "K8S_OPERATOR_URL"
	EnvK8sOperatorOnly = "K8S_OPERATOR_ONLY"

	EnvWorkloadLabels      = "K8S_WORKLOAD_LABELS"
	EnvWorkloadLabelPrefix = "K8S_WORKLOAD_LABEL_PREFIX"

	EnvNetlogNetFilter       = "NETLOG_NET_FILTER"
	EnvNetlogFallbackSockets = "NETLOG_FALLBACK_SOCKETS"
	EnvNetlogFallbackBlocks  = "NETLOG_FALLBACK_BLOCKS"
	EnvNetlogSharedBlocks    = "NETLOG_SHARED_BLOCKS"
	EnvNetlogL7LogHeaders    = "NETLOG_L7LOG_HEADERS"

	EnvNetworkPathEnabled       = "NETWORK_PATH_ENABLED"
	EnvNetworkPathAPI           = "NETWORK_PATH_API"
	EnvNetworkPathToken         = "NETWORK_PATH_TOKEN" //nolint:gosec
	EnvNetworkPathFlushInterval = "NETWORK_PATH_FLUSH_INTERVAL"
	EnvNetworkPathBatchSize     = "NETWORK_PATH_BATCH_SIZE"
	EnvNetworkPathHTTPTimeout   = "NETWORK_PATH_HTTP_TIMEOUT"
	EnvNetworkPathQueueSize     = "NETWORK_PATH_QUEUE_SIZE"
)

type Flag struct {
	DataKitAPIServer string `toml:"datakit_api"`
	PprofHost        string `toml:"pprof_host"`
	PprofPort        string `toml:"pprof_port"`

	HostName string   `toml:"hostname"`
	Service  string   `toml:"service"`
	Tags     []string `toml:"tags"`

	Interval string `toml:"interval"`

	Log      string `toml:"log"`
	LogLevel string `toml:"log_level"`

	PIDFile                     string `toml:"pidfile"`
	LegacyProbeCleanupThreshold int    `toml:"legacy_probe_cleanup_threshold"`

	Enabled []string `toml:"enabled"`

	K8sInfo       k8scli.K8sConfig `toml:"k8s_info"`
	ContainerInfo FlagContainer    `toml:"container_info"`
	EBPFNet       FlagNet          `toml:"ebpf_net"`
	EBPFTrace     FlagTrace        `toml:"ebpf_trace"`
	BPFNetLog     FlagBPFNetLog    `toml:"bpf_netlog"`
	NetworkPath   FlagNetworkPath  `toml:"network_path"`
	ResourceLimit FlagResLimit     `toml:"resource_limit"`

	Sampling FlagSampling `toml:"sampling"`
}

type FlagSampling struct {
	Rate             string `toml:"rate"`
	RatePtsPerMinute string `toml:"rate_pts_per_min"`
}

type FlagNet struct {
	EnableUDP                    bool     `toml:"enable_udp"`
	DiagnosticsDisabled          bool     `toml:"diagnostics_disabled"`
	DiagnosticFullMetrics        bool     `toml:"diagnostic_full_metrics"`
	DiagnosticMaxGroups          int      `toml:"diagnostic_max_groups"`
	DiagnosticLogBytesPerMinute  int      `toml:"diagnostic_log_bytes_per_minute"`
	DiagnosticLogPointsPerMinute int      `toml:"diagnostic_log_points_per_minute"`
	L7NetEnabled                 []string `toml:"l7net_enabled"`
	L7NetDisabled                []string `toml:"l7net_disabled"`

	EphemeralPort int32 `toml:"ephemeral_port"`
	IPv6Disabled  bool  `toml:"ipv6_diabled"`
}

type FlagNetworkPath struct {
	Enabled       bool   `toml:"enabled"`
	API           string `toml:"api"`
	Token         string `toml:"token"`
	FlushInterval string `toml:"flush_interval"`
	BatchSize     int    `toml:"batch_size"`
	HTTPTimeout   string `toml:"http_timeout"`
	QueueSize     int    `toml:"queue_size"`
}

type FlagBPFNetLog struct {
	EnableLog        bool     `toml:"enable_log"`
	EnableMetric     bool     `toml:"enable_metric"`
	L7LogProtocols   []string `toml:"l7log_protocols"`
	L7LogHeaders     []string `toml:"l7log_headers"`
	NetFilter        string   `toml:"net_filter"`
	FallbackSockets  int      `toml:"fallback_sockets"`
	FallbackBlocks   int      `toml:"fallback_blocks"`
	SharedRingBlocks int      `toml:"shared_ring_blocks"`
}

type FlagTrace struct {
	TraceServer         string   `toml:"trace_server"`
	EnableUprobe        bool     `toml:"enable_uprobe"`
	TraceAllProc        bool     `toml:"trace_all_proc"`
	TraceEnvList        []string `toml:"trace_env_list"`
	TraceNameList       []string `toml:"trace_name_list"`
	TraceProtoList      []string `toml:"trace_proto_list"`
	TraceEnvBlacklist   []string `toml:"trace_env_blacklist"`
	TraceNameBlacklist  []string `toml:"trace_name_blacklist"`
	TraceProtoBlacklist []string `toml:"trace_proto_blacklist"`
	ConvTraceToDD       bool     `toml:"conv_trace_to_dd"`
}

type FlagContainer struct {
	Endpoints []string `toml:"endpoints"`
}

type FlagResLimit struct {
	LimitCPU       float64 `toml:"limit_cpu"`
	LimitMem       string  `toml:"limit_mem"`
	LimitBandwidth string  `toml:"limit_bandwidth"`
}

func readEnv(flag *Flag) {
	for _, env := range os.Environ() {
		i := strings.Index(env, "=")
		if i < 0 {
			continue
		}
		key := env[:i]
		key = strings.TrimSpace(key)
		if strings.HasPrefix(key, EnvPrefix) {
			key = strings.TrimPrefix(key, EnvPrefix)
		} else {
			continue
		}

		var v string
		if i+1 < len(env) {
			v = env[i+1:]
			v = strings.TrimSpace(v)
		}

		switch key {
		case EnvK8sURL:
			flag.K8sInfo.URL = v
		case EnvBearerToken:
			flag.K8sInfo.BearerToken = v
		case EnvBearerTokenPath:
			flag.K8sInfo.BearerTokenPath = v
		case EnvKubeConfig:
			flag.K8sInfo.KubeConfig = v
		case EnvOperatorURL:
			flag.K8sInfo.OperatorURL = strings.TrimSpace(v)
		case EnvWorkloadLabels:
			s := strings.Split(v, ",")
			for i := range s {
				s[i] = strings.TrimSpace(s[i])
			}
			flag.K8sInfo.WorkloadLabels = s
		case EnvWorkloadLabelPrefix:
			flag.K8sInfo.WorkloadLabelPrefix = v
		case "NETWORK_DIAGNOSTICS":
			if on, err := strconv.ParseBool(v); err == nil {
				flag.EBPFNet.DiagnosticsDisabled = !on
			}
		case "NETWORK_DIAGNOSTICS_FULL_METRICS":
			if on, err := strconv.ParseBool(v); err == nil {
				flag.EBPFNet.DiagnosticFullMetrics = on
			}
		case "NETWORK_DIAGNOSTICS_MAX_GROUPS":
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				flag.EBPFNet.DiagnosticMaxGroups = n
			}
		case "NETWORK_DIAGNOSTICS_LOG_BYTES_PER_MINUTE":
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				flag.EBPFNet.DiagnosticLogBytesPerMinute = n
			}
		case "NETWORK_DIAGNOSTICS_LOG_POINTS_PER_MINUTE":
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				flag.EBPFNet.DiagnosticLogPointsPerMinute = n
			}
		case "NETFLOW_UDP":
			flag.EBPFNet.EnableUDP = parseBool(v)
		case EnvNetlogNetFilter:
			flag.BPFNetLog.NetFilter = v
		case EnvNetlogL7LogHeaders:
			flag.BPFNetLog.L7LogHeaders = splitTrimmedList(v)
		case EnvNetlogFallbackSockets:
			if n, err := strconv.Atoi(v); err == nil {
				flag.BPFNetLog.FallbackSockets = n
			}
		case EnvNetlogFallbackBlocks:
			if n, err := strconv.Atoi(v); err == nil {
				flag.BPFNetLog.FallbackBlocks = n
			}
		case EnvNetlogSharedBlocks:
			if n, err := strconv.Atoi(v); err == nil {
				flag.BPFNetLog.SharedRingBlocks = n
			}
		case EnvNetworkPathEnabled:
			flag.NetworkPath.Enabled = parseBool(v)
		case EnvNetworkPathAPI:
			flag.NetworkPath.API = v
		case EnvNetworkPathToken:
			flag.NetworkPath.Token = v
		case EnvNetworkPathFlushInterval:
			flag.NetworkPath.FlushInterval = v
		case EnvNetworkPathBatchSize:
			if n, err := strconv.Atoi(v); err == nil {
				flag.NetworkPath.BatchSize = n
			}
		case EnvNetworkPathHTTPTimeout:
			flag.NetworkPath.HTTPTimeout = v
		case EnvNetworkPathQueueSize:
			if n, err := strconv.Atoi(v); err == nil {
				flag.NetworkPath.QueueSize = n
			}
		}
	}
}

func parseBool(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "0", "f", "false", "no", "off":
		return false
	default:
		return true
	}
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

const operatorProbeTimeout = 2 * time.Second

// probeOperatorURL 检测 operator 地址是否可达（短超时），用于未配置 operator_url 时尝试默认地址。
func probeOperatorURL(baseURL string) bool {
	if baseURL == "" {
		return false
	}
	url := strings.TrimSuffix(baseURL, "/") + "/v1/cluster/api/v1/pods"
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	client := &http.Client{
		Timeout: operatorProbeTimeout,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // nolint:gosec
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()

	// 2xx 表示服务存在
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}

// ApplyDefaultOperatorURLIfReachable 若未配置 operator_url，则探测 DefaultOperatorBaseURL，可达则设为默认。
func ApplyDefaultOperatorURLIfReachable(flag *Flag) {
	if flag.K8sInfo.OperatorURL != "" {
		return
	}

	if probeOperatorURL(k8sclient.DefaultOperatorBaseURL) {
		flag.K8sInfo.OperatorURL = k8sclient.DefaultOperatorBaseURL
	} else {
		log.Warn("Default operator address is not reachable, please set operator_url manually")
	}
}
