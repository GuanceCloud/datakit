//go:build linux
// +build linux

package run

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/ebpflifecycle"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"

	"github.com/BurntSushi/toml"
	"github.com/GuanceCloud/cliutils/logger"
	"github.com/cilium/ebpf"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/spf13/cobra"
	"golang.org/x/sys/unix"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bashhistory"
	dkct "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/conntrack"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/dnsflow"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l4log"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/protodec"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netflow"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netpath"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/networkdiag"
	dkoffset "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/offset"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/procwatch"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/pkg/cli"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/pkg/dumpstd"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/pkg/stats"

	// nolint:gosec
	_ "net/http/pprof"
)

var (
	enableEbpfBash      = false
	enableEbpfNet       = false
	enableBpfNetlog     = false
	enableEbpfConntrack = false
	enableTrace         = false

	enableHTTPFlow    = false
	enableHTTPFlowTLS = false

	conv2ddID = false

	ipv6Disabled = false

	envAssignAllowed = []string{
		"DKE_SERVICE",
		"DK_BPFTRACE_SERVICE",
		"DD_SERVICE",
		"OTEL_SERVICE_NAME",
	}
)

func resetFeatureFlags() {
	enableEbpfBash = false
	enableEbpfNet = false
	enableBpfNetlog = false
	enableEbpfConntrack = false
	enableTrace = false
	enableHTTPFlow = false
	enableHTTPFlowTLS = false
	conv2ddID = false
	ipv6Disabled = false
}

const InstallDir = "/usr/local/datakit"

var log = logger.DefaultSLogger(inputName)

const (
	inputName = "ebpf"

	inputNameNet    = "ebpf-net"
	inputNameBash   = "ebpf-bash"
	inputNameNetlog = "bpf-netlog"

	pluginNameConntrack = "ebpf-conntrack"
	pluginNameTracing   = "ebpf-trace"

	envGoMemoryLimitRatio     = "DK_EBPF_GO_MEMORY_LIMIT_RATIO"
	defaultGoMemoryLimitRatio = 0.80
)

// init opt, dkutil.DataKitAPIServer, datakitPostURL.

func parseFlags(opt *Flag) (*Flag, map[string]string, error) {
	gTags := map[string]string{}
	resetFeatureFlags()

	for _, item := range opt.Enabled {
		log.Info("enabled plugin: ", item)
		switch item {
		case inputNameNet:
			enableEbpfNet = true
		case inputNameBash:
			enableEbpfBash = true
		case pluginNameTracing:
			enableTrace = true
		case pluginNameConntrack:
			enableEbpfConntrack = true
		case inputNameNetlog:
			enableBpfNetlog = opt.BPFNetLog.EnableLog || opt.BPFNetLog.EnableMetric
			if !enableBpfNetlog {
				log.Info("skip bpf-netlog: both log and metric outputs are disabled")
			}
		}
	}

	if len(opt.EBPFNet.L7NetEnabled) != 0 {
		for _, v := range opt.EBPFNet.L7NetEnabled {
			switch v {
			case "httpflow":
				enableHTTPFlow = true
			case "httpflow-tls":
				enableHTTPFlowTLS = true
			default:
				log.Warnf("unsupported application layer protocol: %s", v)
			}
		}
	} else if len(opt.EBPFNet.L7NetDisabled) != 0 {
		tmpMap := map[string]struct{}{}
		for _, v := range opt.EBPFNet.L7NetDisabled {
			tmpMap[v] = struct{}{}
		}
		if _, ok := tmpMap["httpflow"]; !ok {
			enableHTTPFlow = true
		}

		if _, ok := tmpMap["httpflow-tls"]; !ok {
			enableHTTPFlowTLS = true
		}
	}

	// TLS still needs the shared application runtime and verified socket offsets.
	enableHTTPFlow = enableHTTPFlow || enableHTTPFlowTLS

	ipv6Disabled = opt.EBPFNet.IPv6Disabled
	netflow.SetEnableUDP(opt.EBPFNet.EnableUDP)

	conv2ddID = opt.EBPFTrace.ConvTraceToDD

	for _, item := range opt.Tags {
		log.Info("set tag: ", item)

		tagArr := strings.Split(item, "=")

		if len(tagArr) == 2 {
			tagKey := strings.Trim(tagArr[0], " ")
			tagVal := strings.Trim(tagArr[1], " ")
			if tagKey != "" {
				gTags[tagKey] = tagVal
			}
		}
	}

	if gTags["host"] == "" && opt.HostName == "" {
		var err error
		if gTags["host"], err = os.Hostname(); err != nil {
			log.Error(err)
			gTags["host"] = "no-value"
		}
	} else if opt.HostName != "" {
		gTags["host"] = opt.HostName
	}

	gTags["service"] = opt.Service

	if opt.Log == "" {
		opt.Log = filepath.Join(InstallDir, "externals", "datakit-ebpf.log")
	}

	return opt, gTags, nil
}

func networkPathConfig(fl *Flag, tags map[string]string) netpath.Config {
	flushInterval := parseDurationOrDefault("network_path.flush_interval",
		fl.NetworkPath.FlushInterval, netpath.DefaultFlushInterval)
	httpTimeout := parseDurationOrDefault("network_path.http_timeout",
		fl.NetworkPath.HTTPTimeout, netpath.DefaultTimeout)

	cfgTags := make(map[string]string, len(tags))
	for k, v := range tags {
		cfgTags[k] = v
	}

	return netpath.Config{
		Enabled:       fl.NetworkPath.Enabled,
		API:           fl.NetworkPath.API,
		Token:         fl.NetworkPath.Token,
		FlushInterval: flushInterval,
		BatchSize:     fl.NetworkPath.BatchSize,
		Timeout:       httpTimeout,
		QueueSize:     fl.NetworkPath.QueueSize,
		Host:          tags["host"],
		Tags:          cfgTags,
	}
}

func parseDurationOrDefault(name, value string, fallback time.Duration) time.Duration {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	d, err := time.ParseDuration(value)
	if err != nil || d <= 0 {
		log.Warnf("invalid %s=%q, use default %s", name, value, fallback)
		return fallback
	}
	return d
}

func NewRunCmd() *cobra.Command {
	opt := Flag{}
	var cfgFilePath string

	cmd := &cobra.Command{
		Use:   "run",
		Short: "start datakit-ebpf",
		RunE: func(cmd *cobra.Command, args []string) error {
			newOpt, err := mergeOption(&cfgFilePath, &opt)
			if err != nil {
				return err
			}
			if err := runCmd(&cfgFilePath, newOpt); err != nil {
				// stderr is redirected; keep startup failures in the configured log too.
				log.Errorf("datakit-ebpf run failed: %v", err)
				return err
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&cfgFilePath, "config", "",
		"set config file path")
	cmd.Flags().StringVar(&opt.DataKitAPIServer, "datakit-apiserver", "0.0.0.0:9529",
		"set DataKit API server")
	cmd.Flags().StringVar(&opt.EBPFTrace.TraceServer, "trace-server", "",
		"set eBPF trace generation server address")
	cmd.Flags().BoolVar(&opt.EBPFTrace.EnableUprobe, "trace-uprobe", false,
		"enable procwatch/uprobe target-process attach for ebpf-trace")
	cmd.Flags().BoolVar(&opt.EBPFTrace.TraceAllProc, "trace-allprocess", false,
		"trace all processes")

	cmd.Flags().StringVar(&opt.HostName, "hostname", "", "set host name")
	cmd.Flags().StringVar(&opt.Interval, "interval", "60s", "set gather interval")
	cmd.Flags().StringVar(&opt.PIDFile, "pidfile", "", "set pid file")
	cmd.Flags().IntVar(&opt.LegacyProbeCleanupThreshold, "legacy-probe-cleanup-threshold", ebpflifecycle.DefaultLegacyProbeThreshold,
		"total historical DK-compatible candidates triggering automatic recovery; 0 disables")

	cmd.Flags().StringVar(&opt.Log, "log", "", "set log file path")
	cmd.Flags().StringVar(&opt.LogLevel, "log-level", "info", "set log level")

	cmd.Flags().StringSliceVar(&opt.Tags, "tags", []string{}, "additional tags in 'a=b,c=d,...' format")
	cmd.Flags().StringSliceVar(&opt.Enabled, "enabled", []string{}, "enabled plugins list in 'a,b,...' format")

	cmd.Flags().StringSliceVar(&opt.ContainerInfo.Endpoints, "container-endpoints", []string{}, "container endpoints list in 'a,b,...' format")

	cmd.Flags().BoolVar(&opt.BPFNetLog.EnableMetric, "netlog-metric", false, "netlog metric")
	cmd.Flags().BoolVar(&opt.BPFNetLog.EnableLog, "netlog-log", false, "netlog log")
	cmd.Flags().StringSliceVar(&opt.BPFNetLog.L7LogProtocols, "netlog-protocols", []string{"http"},
		"netlog protocols list in 'a,b,...' format")
	cmd.Flags().StringSliceVar(&opt.BPFNetLog.L7LogHeaders, "netlog-l7log-headers", []string{},
		"L7 log HTTP headers to record; empty uses recommended defaults, 'none' disables")
	cmd.Flags().IntVar(&opt.BPFNetLog.FallbackSockets, "netlog-fallback-sockets", 0,
		"max fallback AF_PACKET sockets for bpf-netlog, 0 uses default")
	cmd.Flags().IntVar(&opt.BPFNetLog.FallbackBlocks, "netlog-fallback-blocks", 0,
		"AF_PACKET ring blocks for fallback netns capture, 0 uses default")
	cmd.Flags().IntVar(&opt.BPFNetLog.SharedRingBlocks, "netlog-shared-blocks", 0,
		"AF_PACKET ring blocks for shared host-peer capture, 0 uses default")

	cmd.Flags().Int32Var(&opt.EBPFNet.EphemeralPort, "ephemeral_port", 0, "set ephemeral port")
	cmd.Flags().Int32Var(&opt.EBPFNet.EphemeralPort, "ephemeral-port", 0, "set ephemeral port")

	cmd.Flags().StringSliceVar(&opt.EBPFNet.L7NetDisabled, "l7net-disabled", []string{},
		"disabled sub plugins of epbf-net list in 'a,b,...' format")
	cmd.Flags().StringSliceVar(&opt.EBPFNet.L7NetEnabled, "l7net-enabled", []string{},
		"enabled sub plugins of epbf-net list in 'a,b,...' format")

	cmd.Flags().BoolVar(&opt.EBPFNet.DiagnosticsDisabled, "network-diagnostics-disabled", false, "disable network diagnostic metrics and bounded problem logs")
	cmd.Flags().BoolVar(&opt.EBPFNet.DiagnosticFullMetrics, "network-diagnostics-full-metrics", false, "export all collector, namespace and interface metrics; increases timeline cardinality")
	cmd.Flags().IntVar(&opt.EBPFNet.DiagnosticMaxGroups, "network-diagnostics-max-groups", networkdiag.DefaultGroups, "maximum network problem groups (hard maximum 4096)")
	cmd.Flags().IntVar(&opt.EBPFNet.DiagnosticLogBytesPerMinute, "network-diagnostics-log-bytes-per-minute", networkdiag.DefaultLogBytesPerMinute, "encoded network problem log bytes per minute")
	cmd.Flags().IntVar(&opt.EBPFNet.DiagnosticLogPointsPerMinute, "network-diagnostics-log-points-per-minute", networkdiag.DefaultLogPointsPerMinute, "network problem log records per minute (hard maximum 4096)")
	cmd.Flags().BoolVar(&opt.EBPFNet.EnableUDP, "netflow-udp", false, "collect UDP connection metrics")
	cmd.Flags().BoolVar(&opt.EBPFNet.IPv6Disabled, "ipv6-disabled", false, "ipv6 is not enabled on the system")

	cmd.Flags().BoolVar(&opt.NetworkPath.Enabled, "network-path-enabled", false,
		"send netpath candidates to DataKit")
	cmd.Flags().StringVar(&opt.NetworkPath.API, "network-path-api", netpath.DefaultAPI,
		"DataKit netpath candidate API")
	cmd.Flags().StringVar(&opt.NetworkPath.Token, "network-path-token", "",
		"netpath candidate API token")
	cmd.Flags().StringVar(&opt.NetworkPath.FlushInterval, "network-path-flush-interval",
		netpath.DefaultFlushInterval.String(), "netpath candidate flush interval")
	cmd.Flags().IntVar(&opt.NetworkPath.BatchSize, "network-path-batch-size",
		netpath.DefaultBatchSize, "netpath candidate batch size")
	cmd.Flags().StringVar(&opt.NetworkPath.HTTPTimeout, "network-path-http-timeout",
		netpath.DefaultTimeout.String(), "netpath candidate API HTTP timeout")
	cmd.Flags().IntVar(&opt.NetworkPath.QueueSize, "network-path-queue-size",
		netpath.DefaultQueueSize, "netpath candidate queue size")

	cmd.Flags().StringVar(&opt.PprofHost, "pprof-host", "", "set pprof host")
	cmd.Flags().StringVar(&opt.PprofPort, "pprof-port", "", "set pprof port")

	cmd.Flags().StringVar(&opt.Service, "service", "ebpf", "set service")

	cmd.Flags().StringSliceVar(&opt.EBPFTrace.TraceProtoList, "trace-protos", []string{}, "trace specified protocols")
	cmd.Flags().StringSliceVar(&opt.EBPFTrace.TraceProtoBlacklist, "trace-protos-blacklist", []string{}, "deny tracking specified protocols")

	cmd.Flags().StringSliceVar(&opt.EBPFTrace.TraceEnvList, "trace-env-list", []string{},
		"trace all processes containing any specified environment variable")

	cmd.Flags().StringSliceVar(&opt.EBPFTrace.TraceNameList, "trace-name-list", []string{},
		"trace all processes containing any specified process names")

	cmd.Flags().StringSliceVar(&opt.EBPFTrace.TraceEnvBlacklist, "trace-env-blacklist", []string{},
		"deny tracking any process containing any specified environment variable")

	cmd.Flags().StringSliceVar(&opt.EBPFTrace.TraceNameBlacklist, "trace-name-blacklist", []string{},
		"deny tracking any process containing any specified process names")

	cmd.Flags().BoolVar(&opt.EBPFTrace.ConvTraceToDD, "conv-to-ddtrace", false, "conv trace id to ddtrace")

	cmd.Flags().StringVar(&opt.K8sInfo.KubeConfig, "kubeconfig", "", "kubeconfig file path")
	cmd.Flags().StringVar(&opt.K8sInfo.OperatorURL, "operator-url", "", "operator url")

	cmd.Flags().Float64Var(&opt.ResourceLimit.LimitCPU, "res-cpu", 0, "set max cpu resource limit")
	cmd.Flags().StringVar(&opt.ResourceLimit.LimitMem, "res-mem", "", "set max memory resource limit")
	cmd.Flags().StringVar(&opt.ResourceLimit.LimitBandwidth, "res-bandwidth", "", "set max bandwidth resource limit")

	cmd.Flags().StringVar(&opt.Sampling.Rate, "sampling-rate", "", "sampling rate, from 0.01 to 1.00")
	cmd.Flags().StringVar(&opt.Sampling.RatePtsPerMinute, "sampling-rate-ptsperminute", "",
		"samping rate(pts/min), recommended value is 1500")
	_ = cmd.MarkFlagRequired("enabled")

	return cmd
}

func mergeOption(cfgFilePath *string, opt *Flag) (*Flag, error) {
	if cfgFilePath != nil && *cfgFilePath != "" {
		fp := filepath.Clean(*cfgFilePath)
		fs, err := os.Stat(fp)
		if err != nil {
			return nil, err
		}
		if fs.IsDir() {
			return nil, fmt.Errorf("the specified path is a directory")
		}

		data, err := bpfutil.ReadFileLimit(fp, 1<<20)
		if err != nil {
			return nil, err
		}

		newOpt := Flag{LegacyProbeCleanupThreshold: ebpflifecycle.DefaultLegacyProbeThreshold}
		if _, err := toml.Decode(string(data), &newOpt); err != nil {
			return nil, err
		}
		opt = &newOpt
	}

	readEnv(opt)
	return opt, nil
}

func recoverStartupProbes(ctx context.Context, threshold int) error {
	if threshold < 0 || threshold > ebpflifecycle.MaxLegacyProbeThreshold {
		return fmt.Errorf("legacy probe cleanup threshold must be between 0 and %d", ebpflifecycle.MaxLegacyProbeThreshold)
	}
	report, err := ebpflifecycle.Recover(ctx, ebpflifecycle.Options{Apply: true, Startup: true, LegacyProbeThreshold: threshold,
		Progress: func(r ebpflifecycle.Report) { log.Infof("eBPF startup recovery: %s", r) },
		Statistics: func(stats ebpflifecycle.DefinitionStatistics) {
			for _, row := range stats.Top {
				log.Infof("eBPF repeated probe definition: count=%d control=%s kind=%s target=%.200s (diagnostic only)", row.Count, row.Type, row.Kind, row.Target)
			}
		},
	})
	if err != nil {
		return fmt.Errorf("recover eBPF probes before startup (%s): %w", report, err)
	}
	return nil
}

//nolint:funlen
func runCmd(cfgFile *string, fl *Flag) (result error) {
	_ = cfgFile
	if err := checkKernelArchitecture(); err != nil {
		return err
	}
	fl, gTags, err := parseFlags(fl)
	if err != nil {
		return err
	}
	openPprof(fl.PprofHost, fl.PprofPort)

	if err = initLogger(&log, inputName, fl.Log, fl.LogLevel); err != nil {
		return err
	}

	if err := dumpstd.DumpStderr2File(InstallDir); err != nil {
		log.Warn(err.Error())
	}

	pidFile := filepath.Join(InstallDir, "externals", "datakit-ebpf.pid")

	if fl.PIDFile != "" {
		pidFile = fl.PIDFile
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	stopParent, err := ebpflifecycle.WatchParent(ctx, cancel)
	if err != nil {
		return fmt.Errorf("watch DataKit parent: %w", err)
	}
	defer stopParent()
	releasePID, err := acquirePIDFile(pidFile)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, releasePID()) }()
	lifecycle := &collectorLifecycle{cancel: cancel}
	defer func() { result = errors.Join(result, lifecycle.Close()) }()
	if err := recoverStartupProbes(ctx, fl.LegacyProbeCleanupThreshold); err != nil {
		return err
	}

	outputCtx, outputCancel := context.WithCancel(context.Background())
	lifecycle.addFunc("exporter", func() {
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutdownCancel()
		exporter.Close(shutdownCtx)
		outputCancel()
	})
	lifecycle.add("tracefs recovery", func() error {
		cleanupCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		report, err := ebpflifecycle.Recover(cleanupCtx, ebpflifecycle.Options{Apply: true, Self: true})
		log.Infof("eBPF final recovery: %s", report)
		if err != nil {
			return fmt.Errorf("final eBPF recovery (%s): %w", report, err)
		}
		return nil
	})
	stopAdmission := bpfutil.SetProbeContext(ctx)
	lifecycle.addFunc("probe admission", stopAdmission)
	exporter.Init(
		outputCtx,
		exporter.WithAPIServer(fl.DataKitAPIServer),
		exporter.WithBPFTracingServer(fl.EBPFTrace.TraceServer),
		exporter.WithSamplingRate(fl.Sampling.Rate),
		exporter.WithSamplingRatePtsPerMin(fl.Sampling.RatePtsPerMinute),
	)

	if strings.TrimSpace(fl.ResourceLimit.LimitMem) == "" {
		applyAutomaticGoMemoryLimit()
	}
	limitCh := initResLimiter(ctx, fl, cancel)

	interval := time.Minute
	if v, err := time.ParseDuration(fl.Interval); err == nil {
		if v > interval {
			interval = v
		} else {
			log.Warnf("%s is less than the minimum interval of 60s", v)
		}
	} else {
		log.Warnf("parse interval failed: %s", err.Error())
	}

	log.Infof("set the time interval to %s", interval)
	exporter.StartSummaryLogger(ctx, interval, gTags)

	log.Info("datakit-ebpf starting ...")

	if len(fl.K8sInfo.WorkloadLabels) > 0 {
		log.Infof("append k8s workload labels: `%s`, label prefix: `%s`",
			strings.Join(fl.K8sInfo.WorkloadLabels, ","),
			fl.K8sInfo.WorkloadLabelPrefix)
	}

	ApplyDefaultOperatorURLIfReachable(fl)

	stopCh := make(chan struct{})
	go func() {
		<-ctx.Done()
		close(stopCh)
	}()
	var k8sinfo *cli.K8sInfo
	var c *cli.K8sClient

	if fl.K8sInfo.KubeConfig != "" {
		c, err = cli.NewK8sClientFromKubeConfig(stopCh, fl.K8sInfo)
		if err != nil {
			log.Warn(err)
		} else if c != nil {
			if fl.K8sInfo.OperatorURL != "" {
				log.Infof("use kubeconfig + datakit-operator k8s api for cluster info")
			} else {
				log.Info("use kubeconfig to connect to k8s cluster")
			}
		}
	} else {
		c, err = cli.NewK8sClientFromBearer(fl.K8sInfo, stopCh)
		if err != nil {
			log.Warn(err)
		} else if c != nil {
			if fl.K8sInfo.OperatorURL != "" {
				log.Info("use bearer token + datakit-operator k8s api for cluster info")
			} else {
				log.Info("use bearer token to connect to k8s cluster")
			}
		}
	}

	if fl.K8sInfo.OperatorURL != "" {
		if err := cli.AttachOperator(c, fl.K8sInfo.OperatorURL); err != nil {
			log.Warnf("attach operator failed: %v", err)
		} else {
			log.Infof("attach operator(%s) success", fl.K8sInfo.OperatorURL)
		}
	} else {
		log.Info("attach operator skipped")
	}

	if c != nil {
		criLi, _ := cli.NewCRIDefault()
		k8sinfo = cli.NewK8sInfo(c, criLi)
	}
	if k8sinfo != nil {
		lifecycle.addFunc("Kubernetes metadata", k8sinfo.Close)
		k8sinfo.AutoUpdate(ctx, time.Minute*2)
		netflow.SetK8sNetInfo(k8sinfo)
		dnsflow.SetK8sNetInfo(k8sinfo)
		l4log.SetK8sNetInfo(k8sinfo)
	}

	if enableEbpfNet || enableBpfNetlog {
		stopListeners := l4log.StartListenerMonitor(ctx)
		lifecycle.addFunc("listener monitor", stopListeners)
	}
	if enableEbpfNet {
		traceAttachEnabled := enableTrace && fl.EBPFTrace.EnableUprobe && fl.EBPFTrace.TraceServer != ""

		var envWhitelist []string
		var envBlacklist []string

		for _, e := range fl.EBPFTrace.TraceEnvList {
			e = strings.TrimSpace(e)
			if e != "" {
				envWhitelist = append(envWhitelist, e)
			}
		}

		for _, e := range fl.EBPFTrace.TraceEnvBlacklist {
			e = strings.TrimSpace(e)
			if e != "" {
				envBlacklist = append(envBlacklist, e)
			}
		}

		nameBlacklist := []string{"datakit-ebpf", "datakit"}
		var nameWhitelist []string

		for _, p := range fl.EBPFTrace.TraceNameList {
			p = strings.TrimSpace(p)
			if p != "" {
				nameWhitelist = append(nameWhitelist, p)
			}
		}

		for _, p := range fl.EBPFTrace.TraceNameBlacklist {
			p = strings.TrimSpace(p)
			if p != "" {
				nameBlacklist = append(nameBlacklist, p)
			}
		}

		traceTargetConfigured := fl.EBPFTrace.TraceAllProc || len(envWhitelist) > 0 || len(nameWhitelist) > 0
		if enableTrace && !fl.EBPFTrace.EnableUprobe {
			log.Info("ebpf-trace target-process uprobe attach is disabled by default; set enable_uprobe/--trace-uprobe to turn it on")
		}
		if enableTrace && fl.EBPFTrace.EnableUprobe && fl.EBPFTrace.TraceServer == "" {
			log.Warn("ebpf-trace enabled without trace_server; target-process attach is disabled by default for safety")
		}
		if traceAttachEnabled && !traceTargetConfigured {
			log.Warn("ebpf-trace enabled without trace_all_proc or explicit trace allowlist; target-process attach is disabled by default for safety")
		}

		enableProtos := map[protodec.L7Protocol]struct{}{protodec.ProtoHTTP: {}}
		traceProtos := map[protodec.L7Protocol]struct{}{}
		if traceAttachEnabled {
			protoLi := netproto(fl.EBPFTrace.TraceProtoList, fl.EBPFTrace.TraceProtoBlacklist)
			var protoStr []string
			for _, p := range protoLi {
				enableProtos[p] = struct{}{}
				traceProtos[p] = struct{}{}
				protoStr = append(protoStr, p.StringLower())
			}
			log.Info("trace feature enabled")
			log.Info("trace protocols: ", strings.Join(protoStr, ","))
		}

		log.Infof("service env: %v, env w: %v, b: %v, proc w: %v, b: %v",
			envAssignAllowed, envWhitelist, envBlacklist, nameWhitelist, nameBlacklist)

		catalog := procwatch.NewCatalog(context.WithoutCancel(ctx),
			procwatch.WithSelfPID(os.Getpid()),
			procwatch.WithServiceEnv(envAssignAllowed),
			procwatch.WithEnvBlacklist(envBlacklist),
			procwatch.WithEnvWhitelist(envWhitelist),
			procwatch.WithNameBlacklist(nameBlacklist),
			procwatch.WithNameWhitelist(nameWhitelist),
			procwatch.WithTracing(traceAttachEnabled),
			procwatch.WithTraceAllProc(fl.EBPFTrace.TraceAllProc),
		)
		lifecycle.addFunc("process catalog", catalog.Close)

		probeWatcher, err := procwatch.NewProbeWatcher(catalog)
		if err != nil {
			log.Warnf("process tracing unavailable; continue network collection: %v", err)
			traceAttachEnabled = false
		} else {
			if err := probeWatcher.Start(ctx); err != nil {
				log.Warnf("process tracing unavailable; continue network collection: %v", err)
				traceAttachEnabled = false
			}
			lifecycle.add("process probe watcher", probeWatcher.Stop)
		}

		netflow.SetEphemeralPortMin(fl.EBPFNet.EphemeralPort)
		log.Infof("ephemeral port start from: %d",
			fl.EBPFNet.EphemeralPort)
		offset, err := dkoffset.LoadOffset(InstallDir)
		if err != nil {
			offset = nil
			log.Warn(err)
		}
		offsetPlan, err := dkoffset.ResolveKernelOffsets(offset, enableHTTPFlow, ipv6Disabled)
		if err != nil {
			return fmt.Errorf("get offset failed: %w", err)
		}
		offset = offsetPlan.Guess

		log.Debugf("%+v", offset)

		err = dkoffset.DumpOffset(InstallDir, offset)
		if err != nil {
			log.Warn(err)
		}

		constEditor := append(offsetPlan.Patches, dkoffset.NetflowOffsetPatches(offsetPlan.Patches, !fl.EBPFNet.DiagnosticsDisabled)...)

		var ctPatches []bpfutil.ConstantPatch
		if enableEbpfConntrack {
			ctPlan, err := dkoffset.ResolveConntrackOffsets(dkoffset.ConntrackGuessFromOffset(offset))
			if err != nil {
				log.Warnf("skip conntrack offsets: %v", err)
			} else if ctPlan != nil {
				dkoffset.ApplyConstantPatches(offset, ctPlan.Patches)
				if err := dkoffset.DumpOffset(InstallDir, offset); err != nil {
					log.Warn(err)
				}
				ctPatches = ctPlan.Patches
			}
		}
		diagnostics := networkdiag.New(networkdiag.Config{Enabled: !fl.EBPFNet.DiagnosticsDisabled, FullMetrics: fl.EBPFNet.DiagnosticFullMetrics, MaxGroups: fl.EBPFNet.DiagnosticMaxGroups, LogBytesPerMinute: fl.EBPFNet.DiagnosticLogBytesPerMinute, LogPointsPerMinute: fl.EBPFNet.DiagnosticLogPointsPerMinute}, gTags)
		diagnostics.Start()
		lifecycle.addFunc("network diagnostics", diagnostics.Close)
		diagnostics.Health(nil, map[string]bool{"dns_capture": false, "conntrack_dnat": false})
		// Load authoritative flow maps first, then attach NAT before any data
		// probe can publish a socket. Failed attach retries discard both sets.
		prepareConntrack := func(flows *bpfutil.Runtime) (*bpfutil.Runtime, func(), error) {
			if len(ctPatches) == 0 {
				return nil, nil, nil
			}
			var shared map[string]*ebpf.Map
			if flows != nil {
				shared = map[string]*ebpf.Map{}
				for _, name := range []string{"bpfmap_sockets", "bpfmap_flows"} {
					mp, err := flows.LookupMap(name)
					if err != nil {
						return nil, nil, fmt.Errorf("NAT socket generation map: %w", err)
					}
					shared[name] = mp
				}
			}
			rt, err := dkct.NewConntrackRuntime(ctPatches, shared)
			if err != nil {
				log.Warnf("skip conntrack runtime: %v", err)
				return nil, nil, nil
			}
			release := func() {
				if err := rt.Shutdown(); err != nil {
					log.Warnf("release conntrack runtime: %v", err)
				}
			}
			if err := rt.StartRuntime(); err != nil {
				log.Warnf("start conntrack runtime failed, continue without conntrack: %v", err)
				release()
				return nil, nil, nil
			}
			ipvsReady := dkct.AttachIPVSEvidence(rt)
			tuple, tupleErr := rt.LookupMap("bpfmap_conntrack_tuple")
			owners, ownerErr := rt.LookupMap("bpfmap_conntrack_owners")
			revisions, revisionErr := rt.LookupMap("bpfmap_conntrack_revisions")
			if err := errors.Join(tupleErr, ownerErr, revisionErr); err != nil {
				log.Warnf("conntrack maps unavailable: %v", err)
				release()
				return nil, nil, nil
			}
			dkct.SetTupleMap(tuple, owners, revisions)
			stopObserver := dkct.StartMapObserver(ctx, rt, time.Minute, diagnostics)
			diagnostics.Health(nil, map[string]bool{"conntrack_dnat": true, "conntrack_ipvs": ipvsReady})
			return rt, func() {
				stopObserver()
				dkct.SetTupleMap(nil)
				diagnostics.Health(nil, map[string]bool{"conntrack_dnat": false, "conntrack_ipvs": false})
				release()
			}, nil
		}
		netflowTracer := netflow.NewNetFlowTracer(catalog)
		netflowTracer.SetDiagnostics(diagnostics)
		if fl.NetworkPath.Enabled {
			pathConfig := networkPathConfig(fl, gTags)
			pathScheduler := netpath.NewScheduler(pathConfig)
			lifecycle.addFunc("network path scheduler", pathScheduler.Close)
			netflowTracer.SetPathScheduler(pathScheduler)
			log.Infof("netpath candidate reporting enabled, api=%s", pathConfig.API)
		}
		ebpfNetRuntime, err := netflowTracer.StartRuntime(constEditor, nil, ipv6Disabled, prepareConntrack)
		netflowReady := err == nil
		if err != nil {
			if enableEbpfBash || enableBpfNetlog {
				log.Warnf("skip ebpf-net runtime: %v", err)
			} else {
				return fmt.Errorf("start netflow runtime: %w", err)
			}
		} else {
			log.Info(" >>> datakit ebpf-net tracer(ebpf) starting ...")
			lifecycle.add("netflow runtime", ebpfNetRuntime.Shutdown)
		}

		if netflowReady {
			// used for dns reverse
			dnsRecord := dnsflow.NewDNSRecord()
			netflow.SetDNSRecord(dnsRecord)

			// DNS belongs to the successfully running netflow feature. A later
			// netflow startup failure must release capture while other inputs run.
			var stopDNS func()
			if tp, err := dnsflow.NewTPacketDNS(); err != nil {
				log.Error(err)
			} else {
				dnsTracer := dnsflow.NewDNSFlowTracer()
				dnsTracer.SetDiagnostics(diagnostics)
				dnsDone := make(chan struct{})
				dnsCtx, cancelDNS := context.WithCancel(ctx)
				go func() { defer close(dnsDone); dnsTracer.Run(dnsCtx, tp, gTags, dnsRecord, interval) }()
				stopDNS = func() { cancelDNS(); <-dnsDone }
				lifecycle.addFunc("DNS capture", stopDNS)
			}

			// run netflow
			err = netflowTracer.Run(ctx, ebpfNetRuntime, gTags, interval)
			if err != nil {
				if stopDNS != nil {
					stopDNS()
				}
				netflowTracer.Close()
				if shutdownErr := ebpfNetRuntime.Shutdown(); shutdownErr != nil {
					log.Warnf("release failed netflow runtime: %v", shutdownErr)
				}
				if enableEbpfBash || enableBpfNetlog {
					log.Warnf("run ebpf-net failed, continue without netflow: %v", err)
					netflowReady = false
				} else {
					return fmt.Errorf("run netflow: %w", err)
				}
			} else {
				lifecycle.addFunc("netflow collector", netflowTracer.Close)
			}
		}

		// Packet logging can remain available when netflow cannot start. Keep
		// its original conservative tuple-based NAT fallback in that case.
		if !netflowReady && len(ctPatches) > 0 {
			_, stop, err := prepareConntrack(nil)
			if err != nil {
				log.Warnf("standalone conntrack runtime: %v", err)
			}
			if stop != nil {
				lifecycle.addFunc("standalone conntrack", stop)
			}
		}

		diagnostics.Health(nil, map[string]bool{"httpflow": false, "httpflow_tls": false, "process_tracing": traceAttachEnabled})
		if enableHTTPFlow {
			startApplication := func() (*l7flow.APIFlowTracer, error) {
				if !netflowReady {
					return nil, fmt.Errorf("netflow runtime unavailable")
				}
				if offsetPlan.TCPSeqError != nil {
					return nil, fmt.Errorf("TCP continuity offsets: %w", offsetPlan.TCPSeqError)
				}
				httpPlan, err := dkoffset.ResolveHTTPFlowOffsets(offset)
				if err != nil {
					return nil, fmt.Errorf("HTTP offsets: %w", err)
				}
				if httpPlan != nil {
					constEditor = append(constEditor, httpPlan.Patches...)
				}
				if err := dkoffset.DumpOffset(InstallDir, offset); err != nil {
					log.Warn(err)
				}
				shared, _ := probeWatcher.SharedMaps()
				bmaps := make(map[string]*ebpf.Map, len(shared)+2)
				for name, mp := range shared {
					bmaps[name] = mp
				}
				for _, name := range []string{"bpfmap_sockets", "bpfmap_flows"} {
					mp, err := ebpfNetRuntime.LookupMap(name)
					if err != nil {
						return nil, fmt.Errorf("L7 socket NAT map: %w", err)
					}
					bmaps[name] = mp
				}
				tracer := l7flow.NewAPIFlowTracer(ctx,
					l7flow.WithSelfPid(os.Getpid()), l7flow.WithTags(gTags), l7flow.WithConv2dd(conv2ddID),
					l7flow.WithEnableTrace(traceAttachEnabled), l7flow.WithCatalog(catalog),
					l7flow.WithProtos(enableProtos), l7flow.WithTraceProtos(traceProtos), l7flow.WithK8sNetInfo(k8sinfo))
				if err := tracer.Run(ctx, constEditor, bmaps, enableHTTPFlowTLS, interval); err != nil {
					return nil, err
				}
				return tracer, nil
			}
			tracer, appErr := startApplication()
			if appErr != nil {
				log.Warnf("application collection unavailable; continue other plugins: %v", appErr)
				diagnostics.Observe(networkdiag.Observation{Entity: networkdiag.Entity{Scope: "collector", Service: "httpflow"},
					Type: "capture_unavailable", Level: "warn", Count: 1, Partial: true,
					Sample: networkdiag.Sample{AtNS: time.Now().UnixNano(), Stage: "collection", Detail: "requested application collection could not initialize; inspect the collector startup log"}})
			} else {
				diagnostics.Health(nil, map[string]bool{"httpflow": true, "httpflow_tls": enableHTTPFlowTLS})
				lifecycle.addFunc("application collector", tracer.Close)
			}
		}
	}

	// ebpf-bash
	if enableEbpfBash {
		log.Info(" >>> datakit ebpf-bash tracer(ebpf) starting ...")
		bashTracer := bashhistory.NewBashTracer()
		err := bashTracer.Run(ctx, gTags, interval)
		if err != nil {
			return fmt.Errorf("run bash tracer: %w", err)
		}
		lifecycle.addFunc("Bash collector", bashTracer.Close)
	}

	if enableBpfNetlog {
		log.Info(" >>> datakit bpf-netlog tracer(ebpf) starting ...")
		blacklist := fl.BPFNetLog.NetFilter
		l4log.ConfigFunc(fl.BPFNetLog.EnableLog, fl.BPFNetLog.EnableMetric,
			fl.BPFNetLog.L7LogProtocols, fl.BPFNetLog.L7LogHeaders)

		var fnSetEndpoints l4log.CfgFn

		if len(fl.ContainerInfo.Endpoints) > 0 {
			fnSetEndpoints = l4log.WithCtrEndpointOverride(fl.ContainerInfo.Endpoints)
		} else {
			var rootfs string
			if v := os.Getenv("HOST_ROOT"); v != "" {
				rootfs = v
			}
			fnSetEndpoints = l4log.WithCtrEndpointOverride(l4log.DefaultEndpoint(rootfs))
		}

		netlogDone := make(chan struct{})
		go func() {
			defer close(netlogDone)
			l4log.NetLog(ctx,
				l4log.WithGlobalTags(gTags),
				l4log.WithAggregationInterval(interval),
				l4log.WithBlacklist(blacklist),
				l4log.WithCaptureLimits(fl.BPFNetLog.FallbackSockets, fl.BPFNetLog.FallbackBlocks, fl.BPFNetLog.SharedRingBlocks),
				fnSetEndpoints,
			)
		}()
		lifecycle.addFunc("packet logging", func() { <-netlogDone })
	}

	if enableEbpfBash || enableEbpfNet || enableBpfNetlog {
		var limitReason string
		select {
		case reason, ok := <-limitCh:
			if ok && reason != "" {
				limitReason = reason
			}
		case <-ctx.Done():
			// The resource limiter cancels ctx after sending a reason.
			select {
			case reason, ok := <-limitCh:
				if ok && reason != "" {
					limitReason = reason
				}
			default:
			}
		}
		cancel()

		if limitReason != "" {
			log.Errorf("datakit-ebpf stopping after resource limit exceeded: %s", limitReason)
			log.Info("datakit-ebpf exit")
			return fmt.Errorf("resource limit exceeded: %s", limitReason)
		}
		log.Infof("datakit-ebpf stopping: %v", ctx.Err())
	}

	log.Info("datakit-ebpf exit")

	return nil
}

func netproto(protos []string, blacklist []string) []protodec.L7Protocol {
	bk := map[protodec.L7Protocol]struct{}{}
	for _, p := range blacklist {
		bk[protodec.ProtocalNum(p)] = struct{}{}
	}
	var vals []protodec.L7Protocol
	if len(protos) != 0 {
		for _, p := range protos {
			pNum := protodec.ProtocalNum(p)
			if pNum == protodec.ProtoUnknown {
				continue
			}
			if _, ok := bk[pNum]; !ok {
				vals = append(vals, pNum)
			}
		}
	} else {
		for _, p := range protodec.AllProtos {
			if _, ok := bk[p]; !ok {
				vals = append(vals, p)
			}
		}
	}
	return vals
}

func openPprof(host, port string) {
	if port != "" {
		go func() {
			var addr string
			if host != "" {
				if port == "" {
					port = "6061"
				}
				addr = fmt.Sprintf("%s:%s", host, port)
			} else {
				addr = fmt.Sprintf(":%s", port)
			}
			http.HandleFunc("/debug/netflow", netflow.ServeDiagnostics)
			http.HandleFunc("/debug/conntrack", dkct.ServeDiagnostics)
			http.Handle("/metrics", promhttp.HandlerFor(stats.GetRegistry(), promhttp.HandlerOpts{}))
			_ = http.ListenAndServe(addr, nil)
		}()
	}
}

func initLogger(log **logger.Logger, name, path, level string) error {
	logOpt := logger.Option{
		Path:  path,
		Level: level,
		Flags: logger.OPT_DEFAULT,
	}

	if err := logger.InitRoot(&logOpt); err != nil {
		return fmt.Errorf("set root log fail: %w", err)
	}

	*log = logger.SLogger(name)
	l := *log

	exporter.SetLogger(l)
	dkoffset.SetLogger(l)
	procwatch.SetLogger(l)

	netflow.SetLogger(l)
	l4log.SetLogger(l)

	dnsflow.SetLogger(l)
	l7flow.Init(l)

	bashhistory.SetLogger(l)

	return nil
}

func initResLimiter(ctx context.Context, fl *Flag, cancel context.CancelFunc) <-chan string {
	if ctx == nil {
		ctx = context.Background()
	}
	if fl == nil || (fl.ResourceLimit.LimitCPU <= 0 &&
		strings.TrimSpace(fl.ResourceLimit.LimitMem) == "" &&
		strings.TrimSpace(fl.ResourceLimit.LimitBandwidth) == "") {
		return nil
	}

	resLimiter, err := procwatch.NewResourceQuota(
		fl.ResourceLimit.LimitCPU,
		fl.ResourceLimit.LimitMem,
		fl.ResourceLimit.LimitBandwidth)
	if err != nil {
		log.Error(err)
		return nil
	}

	applyGoMemoryLimit(resLimiter.MemBytes)

	limitCh := make(chan string, 1)
	go func() {
		defer close(limitCh)
		ch := resLimiter.Monitor(ctx)
		select {
		case reason, ok := <-ch:
			if ok && reason != "" {
				log.Errorf("resource limit exceed: %s", reason)
				limitCh <- reason
				if cancel != nil {
					cancel()
				}
			}
		case <-ctx.Done():
		}
	}()
	return limitCh
}

func applyGoMemoryLimit(memBytes float64) {
	if memBytes <= 0 {
		return
	}

	if strings.TrimSpace(os.Getenv("GOMEMLIMIT")) != "" {
		log.Infof("skip Go memory limit: GOMEMLIMIT is already set")
		return
	}

	ratio := goMemoryLimitRatio()
	limit := int64(memBytes * ratio)
	if limit <= 0 {
		return
	}

	debug.SetMemoryLimit(limit)
	log.Infof("set Go memory limit %.3fMiB (%.0f%% of memory resource limit)",
		float64(limit)/(1024*1024), ratio*100)
}

func goMemoryLimitRatio() float64 {
	ratio := defaultGoMemoryLimitRatio
	if value := strings.TrimSpace(os.Getenv(envGoMemoryLimitRatio)); value != "" {
		parsed, err := strconv.ParseFloat(value, 64)
		if err != nil || parsed <= 0 || parsed > 1 {
			log.Warnf("ignore invalid %s=%q, use %.2f", envGoMemoryLimitRatio, value, ratio)
			return ratio
		}
		ratio = parsed
	}
	return ratio
}

func checkKernelArchitecture() error {
	if runtime.GOARCH != "386" {
		return nil
	}
	var uname unix.Utsname
	if err := unix.Uname(&uname); err != nil {
		return fmt.Errorf("read kernel architecture: %w", err)
	}
	machine := unix.ByteSliceToString(uname.Machine[:])
	if !nativeI386Kernel(machine) {
		return fmt.Errorf("linux/386 eBPF requires a 32-bit x86 kernel, got %q; use the collector matching the kernel architecture", machine)
	}
	return nil
}

func nativeI386Kernel(machine string) bool {
	return machine == "i386" || machine == "i486" || machine == "i586" || machine == "i686"
}
