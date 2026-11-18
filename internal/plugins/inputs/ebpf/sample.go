// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package ebpf

//nolint:lll
const configSample = `
[[inputs.ebpf]]
  daemon = true
  name = 'ebpf'
  cmd = "/usr/local/datakit/externals/datakit-ebpf"
  args = [
    "--datakit-apiserver", "0.0.0.0:9529",
  ]
  envs = []

  ## Recover excessive historical candidates before registering new probes.
  ## Only DK-compatible definitions count; duplicate definitions are not required.
  ## Default total threshold: 200. Zero disables heuristic recovery.
  ## Requires upstream Linux 3.10.10+ or standard EL7 x86_64 3.10.0-123+,
  ## complete HOST_PROC and no other DK eBPF collector. See KERNEL_COMPATIBILITY.md.
  ## Enabled/perf-busy events are preserved. Small inventories stay conservative.
  legacy_probe_cleanup_threshold = 200

  ## Resource limits.
  ## The collector automatically exits when the limit is exceeded.
  ## Can configure the number of cpu cores, memory size and network bandwidth.
  ##
  # cpu_limit = "2.0"
  # mem_limit = "4GiB"
  # net_limit = "100MiB/s"

  ## automatically takes effect when running DataKit in 
  ## Kubernetes daemonset mode
  ##
  # kubernetes_url = "https://kubernetes.default:443"
  # bearer_token = "/run/secrets/kubernetes.io/serviceaccount/token"
  ##
  ## or 
  # bearer_token_string = "<your-token-string>"
  
  ## k8s workload labels
  ##
  # workload_labels = ["app"]  
  # workload_label_prefix = ""

  ## operator url
  ##
  # operator_url = "https://datakit-operator.datakit.svc:443"

  ## all supported plugins:
  ## - "ebpf-net"  :
  ##     contains L4-network(netflow), L7-network(httpflow, dnsflow) collection
  ## - "ebpf-bash" :
  ##     log bash
  ## - "ebpf-conntrack":
  ##     add two tags "dst_nat_ip" and "dst_nat_port" to the network flow data
  ## - "ebpf-trace":
  ##     param trace_server must be set simultaneously.
  ## - "bpf-netlog":
  ##     contains L4-network log (bpf_net_l4_log), L7-network log (bpf_net_l7_log), 
  ##              L4-network(netflow), L7-network(httpflow, dnsflow) collection
  enabled_plugins = [
    "ebpf-net",
  ]

  ## Collect UDP flows in addition to TCP.
  enable_udp = false

  ## Network diagnostic metrics and bounded structured problem logs.
  ## These use their own budgets, independent of netflow sampling.
  network_diagnostics = true
  ## Default: 40 node metric timelines with stable global tags.
  ## Full metrics add collector fields and per-netns/interface timelines.
  network_diagnostics_full_metrics = false
  # network_diagnostics_max_groups = 4096
  ## Both limits apply; allow four minutes of burst tokens.
  # network_diagnostics_log_bytes_per_minute = 524288
  # network_diagnostics_log_points_per_minute = 240

  ## If you enable the ebpf-net plugin, you can configure:
  ##  - "httpflow" (* enabled by default)
  ##  - "httpflow-tls"
  ##
  l7net_enabled = [
    "httpflow",
    # "httpflow-tls"
  ]


  ## datakit-ebpf pprof service
  pprof_host = "127.0.0.1"
  pprof_port = "6061"

  ## netlog blacklist
  ##
  # netlog_blacklist = "ip_saddr=='127.0.0.1' || ip_daddr=='127.0.0.1'"

  ## bpf-netlog plugin collection metric and log
  ##
  netlog_metric = true
  netlog_log = false

  ## bpf-netlog L7 log protocols.
  ## "http" enables both HTTP/1.x and HTTP/2. Use "http1" only when HTTP/1.x is needed alone.
  ## Available values: "http", "http1", "http2", "grpc".
  ##
  # netlog_l7log_protocols = ["http"]

  ## bpf-netlog L7 log HTTP headers.
  ## Empty uses the built-in recommended allowlist, ["none"] disables header capture.
  ##
  # netlog_l7log_headers = [
  #   "host",
  #   "x-request-id",
  #   "traceparent",
  # ]

  ## bpf-netlog AF_PACKET capture ring limits.
  ## In Kubernetes, datakit-ebpf uses smaller defaults to reduce resident memory.
  ##
  # netlog_fallback_sockets = 0
  # netlog_fallback_blocks = 0
  # netlog_shared_blocks = 0

  ## Advanced datakit-ebpf capacity tuning can be added to envs above.
  ## Prefer changing these only when self-monitoring shows drops caused by limits.
  ##
  ##   "DK_EBPF_NETFLOW_MAP_MAX_ENTRIES=131072",
  ##   "DK_EBPF_L4LOG_CONN_CACHE_LIMIT=131072",
  ##   "DK_EBPF_L7FLOW_CONN_MAP_LIMIT=131072",
  
  ## eBPF trace generation server center address.
  trace_server = ""

  ## trace all processes containing any specified environment variable
  trace_env_list = [
    # "DK_BPFTRACE_SERVICE",
    # "DD_SERVICE",
    # "OTEL_SERVICE_NAME",
  ]
  
  ## deny tracking any process containing any specified environment variable
  trace_env_blacklist = []
  
  ## trace all processes containing any specified process names,
  ## can be used with trace_namedenyset
  ##
  trace_name_list = []
  
  ## deny tracking any process containing any specified process names
  ##
  trace_name_blacklist = [
    
    ## The following two processes are hard-coded to never be traced,
    ## and do not need to be set:
    ##
    # "datakit",
    # "datakit-ebpf",
  ]

  ## conv other trace id to datadog trace id (base 10, 64-bit) 
  conv_to_ddtrace = false

  ## If the system does not enable ipv6, it needs to be changed to true
  ##
  ipv6_disabled = false

  ## ephemeral port strart from <ephemeral_port>
  ##
  # ephemeral_port = 10001

  ## Dynamic network path discovery.
  ## datakit-ebpf only reports candidates; DataKit netpath runs traceroute
  ## and uploads netpath points.
  ##
  # network_path_enabled = false
  # network_path_api = "http://127.0.0.1:9529/v1/netpath/candidates"
  # network_path_token = ""
  # network_path_flush_interval = "10s"
  # network_path_batch_size = 100
  # network_path_http_timeout = "3s"
  # network_path_queue_size = 4096

  # interval = "60s"

  # sampling_rate = "0.50"
  # sampling_rate_pts_per_min = "1500"

  [inputs.ebpf.tags]
    # some_tag = "some_value"
    # more_tag = "some_other_value"

#############################
## Parameter description (if marked * is required)
#############################
##  --hostname               : Host name, this parameter can change the value of the host tag when the collector uploads data, the priority is: specify this parameter >
##                             ENV_HOSTNAME value in datakit.conf (if it is not empty, this parameter will be added automatically at startup) >
##                             collector Get it yourself (the default).
##  --datakit-apiserver      : DataKit API Server address, default value 0.0.0.0:9529 .
##  --log                    : Log output path, default <DataKitInstallDir>/externals/datakit-ebpf.log.
##  --log-level              : Log level, the default value is 'info'.
##  --service                : The default value is 'ebpf'.
`
