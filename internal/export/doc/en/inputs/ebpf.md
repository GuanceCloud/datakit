---
title     : 'eBPF'
summary   : 'Collect Linux network data through eBPF'
tagsGroup: 'Infrastructure'
tags:
  - 'NETWORK'
  - 'METRICS'
  - 'LOG'
  - 'TRACING'
  - 'NETWORK DATA'
__int_icon      : 'icon/ebpf'
dashboard :
  - desc  : 'N/A'
    path  : '-'
monitor   :
  - desc  : 'N/A'
    path  : '-'
---


{{.AvailableArchs}}

---

eBPF collector, collecting host network TCP, UDP connection information, Bash execution log, etc. This collector mainly includes `ebpf-net`, `ebpf-conntrack` and `ebpf-bash` three plugins:

- `ebpf-net`:
    - Data category: Network
    - It is composed of netflow, httpflow and dnsflow, which are used to collect host TCP/UDP connection statistics and host DNS resolution information respectively;

- `ebpf-bash`:

    - Data category: Logging
    - Collect Bash execution log, including Bash process number, user name, executed command and time, etc.;

- `ebpf-conntrack`: [:octicons-tag-24: Version-1.8.0](../datakit/changelog.md#cl-1.8.0) · [:octicons-beaker-24: Experimental](../datakit/index.md#experimental)
    - Add two tags `dst_nat_ip` and `dst_nat_port` to the network flow data.


- `ebpf-trace`:
    - Application call relationship tracking.

- `bpf-netlog`:
    - Data categories: `Logging`, `Network`
    - This plugin implements the collection of network logs `bpf_net_l4_log/bpf_net_l7_log`, and can also replace `ebpf-net`'s `netflow/httpflow` data collection when the kernel does not support eBPF;

## Configuration {#config}

### Preconditions {#requirements}

For DataKit before v1.5.6, you need to execute the installation command to install:

- v1.2.13 ~ v1.2.18
    - Install time [specify environment variable](../datakit/datakit-install.md#extra-envs)：`DK_INSTALL_EXTERNALS="datakit-ebpf"`
    - After the DataKit is installed, manually install the eBPF collector: `datakit install --datakit-ebpf`
- v1.2.19+
    - [specify environment variable](../datakit/datakit-install.md#extra-envs)：`DK_INSTALL_EXTERNALS="ebpf"` when installing
    - After the DataKit is installed, manually install the eBPF collector: `datakit install --ebpf`
- v1.5.6+
    - No manual installation required

When deploying in Kubernetes environment, you must mount the host's' `/sys/kernel/debug` directory into pod, refer to the latest `datakit.yaml`;

### Linux Kernel Version Requirement {#kernel}

Native Linux i386/i686 kernels use the `linux/386` DataKit and `datakit-ebpf` binaries. The 32-bit collector checks the kernel architecture at startup. Use `linux/amd64` on an x86_64 kernel. The kernel must enable eBPF, kprobes and perf events, and the collector requires root privileges.

i386 network statistics cover IPv4/IPv6 TCP and UDP, RTT, retransmits, connection failures, processes, network namespaces and DNS association. UDP is disabled by default. Set `enable_udp = true` in `[[inputs.ebpf]]` or use `ENV_INPUT_EBPF_ENABLE_UDP=true`. DNAT association also requires `ebpf-conntrack` and the corresponding kernel modules.

Startup prefers BTF matching the running kernel. Without BTF, actual connections validate structure offsets. The cache is bound to the complete kernel release and architecture and is rediscovered after a kernel update. Failed discovery reports an error instead of using unverified i386 offsets.

In addition to CentOS 7.6+ and Ubuntu 16.04, other distributions recommend that the Linux kernel version is higher than 4.9, otherwise the eBPF collector may not start.

If you want to enable the  *eBPF-conntrack*  plugin, usually requires a higher kernel version, such as v5.4.0 etc., please confirm whether the symbols in the kernel contain `nf_ct_delete` and `__nf_conntrack_hash_insert`, you can execute the following command to view:

```sh
cat /proc/kallsyms | awk '{print $3}' | grep "^nf_ct_delete$\|^__nf_conntrack_hash_insert$"
```
<!-- markdownlint-disable MD046 -->
???+ warning "kernel restrictions"

    When the DataKit version is lower than **v1.5.2**, the httpflow data collection in the eBPF-net category cannot be enabled for CentOS 7.6+, because its Linux 3.10.x kernel does not support the BPF_PROG_TYPE_SOCKET_FILTER type in the eBPF program;

    When the DataKit version is lower than **v1.5.2**, because BPF_FUNC_skb_load_bytes does not exist in Linux Kernel <= 4.4, if you want to enable httpflow, you need Linux Kernel >= 4.5, and this problem will be further optimized;
<!-- markdownlint-enable MD046 -->

### SELinux-enabled System {#selinux}

For SELinux-enabled systems, you need to shut them down (pending subsequent optimization), and execute the following command to shut them down:

```sh
setenforce 0
```

### Collector Configuration {#input-config}

<!-- markdownlint-disable MD046 -->
=== "Host Installation"

    Go to the `conf.d/samples` directory under the DataKit installation directory, copy `{{.InputName}}.conf.sample` and name it `{{.InputName}}.conf`. The example is as follows:
    
    ```toml
    {{ CodeBlock .InputSample 4 }}
    ```
    
    After configuration, restart DataKit.

=== "Kubernetes"

    In Kubernetes, you can enable collection through ConfigMap or directly enable the eBPF collector by default:

    1. For the ConfigMap method, refer to the general [Installation Example](../datakit/datakit-daemonset-deploy.md#configmap-setting).
    2. Add `ebpf` to the environment variable `ENV_ENABLE_INPUTS` in *datakit.yaml*. In this case, the default configuration is used, that is, only `ebpf-net` network data collection is enabled.
    
    ```yaml
    - name: ENV_ENABLE_INPUTS
           value: cpu,disk,diskio,mem,swap,system,hostobject,net,host_processes,container,ebpf
    ```

### Environment variables and configuration items {#input-cfg-field-env}

The following environment variables can be used to adjust the eBPF collection configuration in Kubernetes:

Configuration items:

- `enabled_plugins`:
    - Description: Used to configure the built-in plugins for the collector
    - Environment variable: `ENV_INPUT_EBPF_ENABLED_PLUGINS`
    - Example: `ebpf-net,ebpf-trace`

- `l7net_enabled`
    - Description: Enable http protocol data collection
    - Environment variable: `ENV_INPUT_EBPF_L7NET_ENABLED`
    - Example: `httpflow`

- `interval`
    - Description: Set the sampling time interval
    - Environment variable: `ENV_INPUT_EBPF_INTERVAL`
    - Example: `1m30s`

- `ipv6_disabled`
    - Description: Whether the system does not support IPv6
    - Environment variable: `ENV_INPUT_EBPF_IPV6_DISABLED`
    - Example: `false`

- `ephemeral_port`
    - Description: Ephemeral port start location
    - Environment variable: `ENV_INPUT_EBPF_EPHEMERAL_PORT`
    - Example: `32768`

- `pprof_host`
    - Description: pprof host
    - Environment variable: `ENV_INPUT_EBPF_PPROF_HOST`
    - Example: `127.0.0.1`

- `pprof_port`
    - Description: pprof port
    - Environment variable: `ENV_INPUT_EBPF_PPROF_PORT`
    - Example: `6061`

<!-- - `interval`
    - Description: Data aggregation period
    - Environment variable: `ENV_INPUT_EBPF_INTERVAL`
    - Example: `60s` -->

- `trace_server`
    - Description: The address of DataKit ELinker/DataKit to enable the `ebpftrace` collector
    - Environment variable: `ENV_INPUT_EBPF_TRACE_SERVER`
    - Example: `<ip>:<port>`

- `trace_name_blacklist`
    - Description: The process with the specified process name will be disabled from collecting trace data
    - Environment variable: `ENV_INPUT_EBPF_TRACE_NAME_BLACKLIST`
    - Example:

- `trace_env_blacklist`
    - Description: Any process containing any of the specified environment variable names will be disabled from collecting trace data
    - Environment variable: `ENV_INPUT_EBPF_TRACE_ENV_BLACKLIST`
    - Example: `DKE_DISABLE_ETRACE`

- `trace_env_list`
    - Description: Link data for processes with any specified environment variables will be traced and reported
    - Environment variable: `ENV_INPUT_EBPF_TRACE_ENV_LIST`
    - Example: `DK_BPFTRACE_SERVICE,DD_SERVICE,OTEL_SERVICE_NAME`

- `trace_name_list`
    - Description: Processes whose names are in the specified set will be traced and reported
    - Environment variable: `ENV_INPUT_EBPF_TRACE_NAME_LIST`
    - Example: `chrome,firefox`

- `conv_to_ddtrace`
    - Description: Convert all application side link IDs to decimal strings for compatibility purposes, not used unless necessary
    - Environment variable: `ENV_INPUT_EBPF_CONV_TO_DDTRACE`
    - Example: `false`

- `netlog_blacklist`
    - Description: Used to filter packets after packet capture
    - Environment variable: `ENV_INPUT_EBPF_NETLOG_BLACKLIST`
    - Example: `ip_saddr=='127.0.0.1' \|\| ip_daddr=='127.0.0.1'`

- `netlog_metric`
    - Description: Collect network metrics from network packet analysis
    - Environment variable: `ENV_INPUT_EBPF_NETLOG_METRIC`
    - Example: `true`

- `netlog_log`
    - Description: Collect network logs from network packet analysis
    - Environment variable: `ENV_INPUT_EBPF_NETLOG_LOG`
    - Example: `false`

- `netlog_l7log_protocols`
    - Description: Set the L7 log protocols parsed by `bpf-netlog`. `http` enables both HTTP/1.x and HTTP/2; use `http1` only when HTTP/1.x is needed alone. Available values: `http`, `http1`, `http2`, `grpc`
    - Environment variable: `ENV_INPUT_EBPF_NETLOG_L7LOG_PROTOCOLS`
    - Example: `http,http2,grpc`

- `netlog_l7log_headers`
    - Description: Set the HTTP headers recorded in `bpf-netlog` L7 logs. Empty uses the built-in recommended allowlist; `none` disables header capture. Sensitive headers are always ignored
    - Environment variable: `ENV_INPUT_EBPF_NETLOG_L7LOG_HEADERS`
    - Example: `host,x-request-id,traceparent`

- `netlog_fallback_sockets`
    - Description: Set the maximum number of `bpf-netlog` fallback network namespace capture sockets. Fallback capture is disabled by default in Kubernetes and can be raised when needed
    - Environment variable: `ENV_INPUT_EBPF_NETLOG_FALLBACK_SOCKETS`
    - Example: `8`

- `netlog_fallback_blocks`
    - Description: Set the number of AF_PACKET ring blocks for `bpf-netlog` fallback capture
    - Environment variable: `ENV_INPUT_EBPF_NETLOG_FALLBACK_BLOCKS`
    - Example: `4`

- `netlog_shared_blocks`
    - Description: Set the number of AF_PACKET ring blocks for `bpf-netlog` shared host-peer capture
    - Environment variable: `ENV_INPUT_EBPF_NETLOG_SHARED_BLOCKS`
    - Example: `64`

- `cpu_limit`
    - Description: The maximum number of CPU cores used per unit time. When the upper limit is reached, the collector exits.
    - Environment variable: `ENV_INPUT_EBPF_CPU_LIMIT`
    - Example: "2.0"`

- `mem_limit`
    - Description: Memory size usage limit
    - Environment variable: `ENV_INPUT_EBPF_MEM_LIMIT`
    - Example: `"4GiB"`

- `net_limit`
    - Description: Network bandwidth (any network card) limit
    - Environment variable: `ENV_INPUT_EBPF_NET_LIMIT`
    - Example: `"100MiB/s"`

- `sampling_rate`
    - Description: The sampling rate when the eBPF collector reports data, ranging from `0.01 to 1.00`; Mutually exclusive with the `samping_rate_pts_per_min` setting
    - Environment variable: `ENV_INPUT_EBPF_SAMPLING_RATE`
    - Example: `0.50`

- `sampling_rate_pts_per_min`
    - Description: Set the data volume threshold per minute when the eBPF collector reports data, and dynamically adjust the sampling rate
    - Environment variable: `ENV_INPUT_EBPF_SAMPLING_RATE_PTSPERMIN`
    - Example: `1500`

- `workload_labels`
    - Description: Set all specified labels of the K8s workload to be added to the data
    - Environment variable: `ENV_INPUT_EBPF_WORKLOAD_LABELS`
    - Example: `app,project_id`

- `workload_label_prefix`
    - Description: Add a prefix to the k8s workload label
    - Environment variable: `ENV_INPUT_EBPF_WORKLOAD_LABEL_PREFIX`
    - Example: `k8s_workload_label_`

- `operator_url`
    - Description: Sets the operator address used to collect workload tags from the Kubernetes cluster.
    - Environment variable: `ENV_INPUT_EBPF_OPERATOR_URL`
    - Example: `https://datakit-operator.datakit.svc:443`

<!-- markdownlint-enable MD046 -->

### Advanced Collection Limits {#advanced-collection-limits}

The following are advanced capacity parameters for the `datakit-ebpf` process. They are not recommended for routine tuning. Increase them through `inputs.ebpf.envs` or DaemonSet environment variables only when self-monitoring metrics or the summary log show pressure signals such as `limit`, `queue_full`, `pending_query_limit`, or `bpf_map_fill_ratio` staying close to `1`.

| Environment variable | Default | Max | Scope |
| --- | --- | --- | --- |
| `DK_EBPF_NETFLOW_MAP_MAX_ENTRIES` | `65536` | `1048576` | `ebpf-net` kernel connection map capacity |
| `DK_EBPF_NETFLOW_CLOSED_CONN_CACHE_LIMIT` | `65536` | `1000000` | `ebpf-net` closed connection cache |
| `DK_EBPF_DNSFLOW_PENDING_QUERY_LIMIT` | `65536` | `1000000` | DNS pending query cache |
| `DK_EBPF_DNSFLOW_AGG_LIMIT` | `32768` | `1000000` | DNS aggregation keys |
| `DK_EBPF_DNSFLOW_ANSWER_RECORD_LIMIT` | `65536` | `1000000` | DNS reverse lookup record cache |
| `DK_EBPF_L4LOG_CONN_CACHE_LIMIT` | `65536` | `1000000` | `bpf-netlog` L4 connection cache |
| `DK_EBPF_L4LOG_NETFLOW_AGG_LIMIT` | `32768` | `1000000` | `bpf-netlog` L4 metric aggregation keys |
| `DK_EBPF_L4LOG_HTTP_AGG_LIMIT` | `32768` | `1000000` | `bpf-netlog` HTTP metric aggregation keys |
| `DK_EBPF_L4LOG_HTTP_ELEM_LIMIT` | `1024` | `65536` | `bpf-netlog` per-connection HTTP request states |
| `DK_EBPF_L4LOG_HTTP2_STREAM_LIMIT` | `1024` | `65536` | `bpf-netlog` per-connection HTTP/2 stream states |
| `DK_EBPF_L7FLOW_CONN_MAP_LIMIT` | `65536` | `1000000` | `ebpf-trace`/`httpflow` user-space connection states |
| `DK_EBPF_L7FLOW_HTTP_AGG_LIMIT` | `32768` | `1000000` | `httpflow` HTTP aggregation keys |
| `DK_EBPF_L7FLOW_HTTP2_STREAM_LIMIT` | `1024` | `65536` | `httpflow` per-connection HTTP/2 stream states |
| `DK_EBPF_L7FLOW_MYSQL_PENDING_BUFFER_LIMIT` | `65536` | `4194304` | MySQL protocol partial-packet buffer bytes |
| `DK_EBPF_CONNTRACK_TUPLE_MAP_MAX_ENTRIES` | `65535` | `1048576` | connection-tracking tuple map capacity |
| `DK_EBPF_PROCWATCH_MAP_MAX_ENTRIES` | `12800` | `1048576` | process-watch kernel map capacity |

<!-- markdownlint-enable MD007 -->
## eBPF Tracing function {#ebpf-tracing}

`ebpf-trace` collects and analyzes the network data read and written by the process on the host, and tracks the kernel-level threads/user-level threads (such as golang goroutine) of the process to generate link eBPF Span. This data needs to be collected by `ebpftrace` for further processing.

When using, you need to deploy the eBPF collector with link data collection enabled on multiple nodes, then you need to send all eBPF Span data to the same DataKit ELinker/DataKit with the [`ebpftrace`](./ebpftrace.md#ebpftrace-config) collector plug-in enabled. For more configuration details, see the [eBPF link document](./ebpftrace.md#ebpf-config)

<!-- markdownlint-disable MD013 -->
### The blacklist function of the `bpf-netlog` plug-in {#blacklist}
<!-- markdownlint-enable MD013 -->

Filter rule example:

Single rule:

The following rules filter network data with ip `1.1.1.1` and port 80. (Line breaks allowed after operator)

```py
(ip_saddr == "1.1.1.1" || ip_saddr == "1.1.1.1") &&
      (src_port == 80 || dst_port == 80)
```

Multiple rules:

Use `;` or `\n` to separate the rules. If any rule is met, the data will be filtered.

```py
udp
ip_saddr == "1.1.1.1" && (src_port == 80 || dst_port == 80);
ip_saddr == "10.10.0.1" && (src_port == 80 || dst_port == 80)

ipnet_contains("127.0.0.0/8", ip_saddr); ipv6
```

Data available for filtering:

This filter is used to filter network data. Comparable data is as follows:

| key name      | type | description                                                                             |
| ------------- | ---- | --------------------------------------------------------------------------------------- |
| `tcp`         | bool | Whether it is `TCP` protocol                                                            |
| `udp`         | bool | Whether it is `UDP` protocol                                                            |
| `ipv4`        | bool | Whether it is `IPv4` protocol                                                           |
| `ipv6`        | bool | Whether it is `IPv6` protocol                                                           |
| `src_port`    | int  | Source port (based on the observed network card/host/container as the reference system) |
| `dst_port`    | int  | target port                                                                             |
| `ip_saddr`    | str  | Source `IPv4` network address                                                           |
| `ip_saddr`    | str  | Target `IPv4` network address                                                           |
| `ip6_saddr`   | str  | Source `IPv6` network address                                                           |
| `ip6_daddr`   | str  | Destination `IPv6` network address                                                      |
| `k8s_src_pod` | str  | source `pod` name                                                                       |
| `k8s_dst_pod` | str  | target `pod` name                                                                       |

Operator:

Operators from highest to lowest:

| Priority | Op     | Name                        | Binding Direction |
| -------- | ------ | --------------------------- | ----------------- |
| 1        | `()`   | parentheses                 | left              |
| 2        | `!`    | Logical NOT, unary operator | Right             |
| 3        | `!=`   | Not equal to                | Left              |
| 3        | `>=`   | Greater than or equal to    | Left              |
| 3        | `>`    | greater than                | left              |
| 3        | `==`   | equal to                    | left              |
| 3        | `<=`   | Less than or equal to       | Left              |
| 3        | `<`    | less than                   | left              |
| 4        | `&&`   | Logical AND                 | Left              |
| 4        | `\|\|` | Logical OR                  | Left              |

function:

1. **ipnet_contains**

    Function signature: `fn ipnet_contains(ipnet: str, ipaddr: str) bool`

    Description: Determine whether the address is within the specified network segment

     Example:

    ```py
    ipnet_contains("127.0.0.0/8", ip_saddr)
    ```

    If the `ip_saddr` value is "127.0.0.1", then this rule returns `true` and the TCP connection packet/UDP packet will be filtered.

2. **has_prefix**

    Function signature: `fn has_prefix(s: str, prefix: str) bool`

    Description: Specifies whether the field contains a certain prefix

    Example:

    ```py
    has_prefix(k8s_src_pod, "datakit-") || has_prefix(k8s_dst_pod, "datakit-")
    ```

    This rule returns `true` if the pod name is `datakit-kfez321`.

## Network Diagnostics {#network-diagnostics}

Network diagnostics are enabled by default with `ebpf-net`. Results are uploaded to DataKit and can be investigated without visiting the host's `/debug/netflow` endpoint.

DNAT association uses address family, TCP/UDP protocol, source network namespace and the complete endpoint tuple. Multiple owners for one tuple suspend association only for that tuple. Association can recover without a collector restart once the source version and membership are stable and ownership is unique. Cross-namespace DNAT requires observed packet ingress and a veth relationship verified in both directions. Unverified associations remain `N/A`; not all CNI and traffic-offload paths are guaranteed to be covered. Map admission failures are reported as collection gaps.

Enabling `httpflow-tls` alone starts its application runtime. Failure to initialize optional application offsets or probes preserves independently verified base network collection; startup logs and enabled network diagnostics report the unavailable application capability. DNS reassembly capacity drops invalidate affected pending requests instead of turning known capture gaps into DNS no-response incidents.

| Data | Purpose | Reporting scope |
| --- | --- | --- |
| `netflow` (Network) | Existing traffic aggregates plus observed roles, connection outcomes, hard I/O errors, retransmission-related calls and SRTT snapshot summaries | Existing intervals, tags and sampling; existing field types, units and semantics are preserved |
| `ebpf_network` (Metric) | Node fault trends, freshness, collection capabilities and evidence loss | Once per minute; 40 fixed node fields by default; full metrics add namespaces and interfaces with error increments |
| `ebpf_network_event` (Logging) | Bounded samples with timestamps, process, endpoints, stage and attribution scope | Normally queued within 5 seconds after qualification; hard errors update once per minute per group, ordinary connection clues at most once every 5 minutes |

```toml
# Inside [[inputs.ebpf]]
network_diagnostics = true
network_diagnostics_full_metrics = false
network_diagnostics_max_groups = 4096
network_diagnostics_log_bytes_per_minute = 524288
network_diagnostics_log_points_per_minute = 240
```

Environment variables: `ENV_INPUT_EBPF_NETWORK_DIAGNOSTICS`, `ENV_INPUT_EBPF_NETWORK_DIAGNOSTICS_FULL_METRICS`, `ENV_INPUT_EBPF_NETWORK_DIAGNOSTICS_MAX_GROUPS`, `ENV_INPUT_EBPF_NETWORK_DIAGNOSTICS_LOG_BYTES_PER_MINUTE`, and `ENV_INPUT_EBPF_NETWORK_DIAGNOSTICS_LOG_POINTS_PER_MINUTE`. Effective budgets are 4096–1048576 bytes/minute and 1–4096 records/minute; at most 4096 groups are admitted. Budgets apply per node. UDP collection remains controlled by `enable_udp`. Plaintext DNS capture and namespace counters have independent availability fields.

The netflow `tcp_role_observed` string field describes TCP roles first observed in this metric window: `client`, `server`, or `unknown`; aggregates containing multiple roles use `mixed`. The field is omitted without new role observations. It is not a connection count and does not replace the compatible semantics of `direction` or `conn_side`.

To reduce payload size, additional netflow counters are emitted only for nonzero increments. Connection-duration and SRTT fields are emitted only with a nonzero sample count; valid zero-valued measurements remain present. Existing fields are unaffected. Queries must tolerate absent additional fields and check collection capability and evidence completeness; an absent field alone does not prove the absence of network faults.

### Default Metrics and Timeline Cardinality {#network-diagnostic-cardinality}

With the default `network_diagnostics_full_metrics = false`, each node emits one group of 40 metric fields under its stable global tags, without `netns` or `interface` labels. Source counters, deltas, resets and expiry remain active for fault detection; logs retain namespace/interface attribution and samples. Netflow fields and semantics are unchanged.

| Purpose | Default metric fields |
| --- | --- |
| Capabilities and completeness (8) | `diagnostics_enabled`, `connection_evidence_complete`, `tcp_socket_errno_available`, `tcp_queue_snapshots_available`, `listener_queue_snapshots_available`, `dns_capture_available`, `udp_collection_available`, `namespace_full_scan_available` |
| Freshness and coverage (4) | `namespace_counter_sample_at_ns`, `namespace_candidates`, `namespace_samples`, `namespace_counter_limit_total` |
| Output queues (4) | `diagnostic_queue_bytes`, `diagnostic_queue_oldest_age_seconds`, `netflow_pending_bytes`, `netflow_queue_oldest_age_seconds` |
| Budgets and output loss (7) | `group_admission_failures_total`, `samples_omitted_total`, `logs_limited_total`, `output_dropped_points_total`, `output_rejected_points_total`, `netflow_queue_full_points_total`, `netflow_rejected_points_total` |
| Collection issues (3) | `capture_loss_total`, `capture_unavailable_total`, `map_pressure_total` |
| Connection failures (3) | `connect_refused_total`, `connect_timeout_total`, `connect_unreachable_total` |
| TCP and listener pressure (4) | `tcp_retransmit_total`, `tcp_rto_total`, `listener_overflow_total`, `tcp_receive_drop_total` |
| UDP, IP and interfaces (5) | `udp_receive_error_total`, `udp_receive_buffer_total`, `ip_discard_total`, `icmp_unreachable_total`, `interface_error_total` |
| DNS (2) | `dns_no_response_total`, `dns_error_response_total` |

With one collector instance per node and stable host/global tags, 100, 1000 and 10000 nodes produce approximately 4000, 40000 and 400000 timelines respectively, independently of connection, process, Pod and namespace counts. Changing global tags still creates new timelines. Longer reporting intervals reduce point counts, not the cardinality of distinct label combinations.

For continuous per-source metrics, enable `network_diagnostics_full_metrics = true`, or use standalone `--network-diagnostics-full-metrics` / `DKE_NETWORK_DIAGNOSTICS_FULL_METRICS=true`. Full mode adds collector fields and source cumulative counters, deltas, timestamps and interface counters keyed by `host + netns`; cardinality grows with namespace count and churn. The complete metric definitions below include optional fields not emitted by default.

Full-mode network stack and interface fields use lowercase snake case with explicit protocols and receive/send directions. `*_total` is the kernel source cumulative count; `*_delta` is the observed increase since the previous metric window. An initial or reset sample establishes a new baseline and contributes no increment for that sample; increments already observed earlier in the same metric window are retained. IPv4 uses `ipv4_*`; IPv6 uses `ipv6_*`, `icmpv6_*`, and `udpv6_*`. `icmp_*` and `udp_*` mean ICMPv4 and IPv4 UDP respectively. Counters can overlap and must not be added to derive unique faults or a wire loss rate.

Node-level `udp_no_port_total` counts observed `udp_no_port` diagnostic increments during this collector session. In full mode, the same field under `scope=namespace` is the Linux `Udp.NoPorts` cumulative count and can include history before attachment. These scopes are different views of evidence and must not be summed.

| Example field | Meaning |
| --- | --- |
| `icmpv6_receive_destination_unreachable_delta` | ICMPv6 destination-unreachable messages received during the window |
| `icmpv6_receive_packet_too_big_delta` | ICMPv6 packet-too-big messages received during the window, useful for MTU investigation |
| `tcp_listen_overflows_delta` | Kernel listen queue overflow count during the window |
| `udp_receive_buffer_errors_delta` | IPv4 UDP receive buffer error count during the window |
| `interface_receive_drops_delta` | Receive drop count on this interface during the window |

### Rules and Attribution {#network-diagnostic-rules}

| Observation | Classification | Investigation |
| --- | --- | --- |
| Final connect, socket and hard I/O errors | Refused, timeout, unreachable, resource, permission, message-size or reset errors. Pending, would-block, interrupted and kernel restart returns are excluded | Listener availability, routes, firewall, resource exhaustion; for UDP `EMSGSIZE`, inspect both message length and path MTU |
| Connection pending for 10 seconds, or successful connect taking at least 3 seconds | Informational `connect_pending` / `connect_slow`; application cancellation (`connect_canceled`) and unavailable final outcomes (`connect_unknown`) retain counts and netflow outcomes only | Distinguish handshake waiting and application cancellation from confirmed failure |
| Retransmissions, RTO timer fires, zero-window probes, active/received resets | Independent informational counts; log samples require qualification below | Correlate stage, queues, window, SRTT and both endpoints; hook calls are not wire loss counts |
| Valid queue snapshots no older than 10 seconds | `tcp_ack_stall` when established/CLOSE_WAIT connections have outstanding sequence space and no observed ACK advancement for at least 10 seconds; `tcp_receive_backlog` counts at 64 KiB unread data, with logs requiring repeated fresh observations | Peer/path responsiveness, receive window and local consumer speed; sequence-space snapshots may include SYN/FIN |
| SRTT at least 200 ms; CLOSE_WAIT at least 60 seconds | Informational `tcp_srtt_elevated` / `tcp_close_wait`, at most once per connection per minute | SRTT is a kernel sample; legal half-close is not automatically a network fault |
| Listener pressure, stack discards, UDP buffer errors, ICMP and interface errors | Listener snapshots belong to the bound endpoint; other increments belong to the namespace or interface | Local service and stack pressure; overlapping counters must not be summed as unique losses |
| DNS error response, response taking at least 1 second, no matched response after 6 seconds | Informational `dns_error_response` / `dns_slow` / `dns_no_response`; NXDOMAIN alone is normal | DNS service, transport and response; capture loss invalidates pending matches instead of creating false timeouts |
| Map occupancy at least 90%, admission failure, missed probe/perf records, export backlog | `map_pressure`, `capture_loss`, `output_backlog`, plus cumulative metrics | Check collection quality first; map pressure and lost wake-up hints alone do not prove lost traffic accounting |

Ordinary connection clues pass an additional log qualification step. Raw cumulative counts and netflow data remain available:

| Log clue | Qualification |
| --- | --- |
| `tcp_retransmit`, `tcp_rto`, `tcp_zero_window_probe` | At least 5 observations in the same group during a 60-second count window starting with its first new observation; alternatively, a valid current snapshot shows a handshake waiting at least 10 seconds with at least 3 RTO fires, or an established/CLOSE_WAIT connection with outstanding sequence space and no ACK progress for at least 10 seconds |
| `tcp_active_reset`, `tcp_received_reset` | At least 10 observations in a same-group 60-second count window; the threshold retains a clue rather than confirming a fault |
| `listener_queue_full` | At least 3 pressure observations in a same-group 60-second count window; this does not prove SYN loss |
| `tcp_receive_backlog`, `tcp_srtt_elevated` | Fresh snapshots from the same representative connection repeatedly meet the threshold over at least 30 seconds, with adjacent observations no more than 90 seconds apart; isolated receive bursts or RTT spikes remain counts |
| `connect_pending`, `connect_slow`, `tcp_ack_stall`, `tcp_close_wait` | Retain logs when the handshake, connect duration, ACK stall or half-close rule above is met |
| `connect_canceled`, `connect_unknown` | Application cancellation or an unknown result alone retains counts and netflow outcomes without a problem log |

The first qualified ordinary connection clue normally enters the output queue within 5 seconds. Subsequent qualified updates for the same group are summarized at most once every 5 minutes. Confirmed connect/I/O errors, network stack drops, DNS and collection-quality events retain their one-minute update interval. Qualification does not automatically turn `info` into an alert or change metric fields, netflow fields or raw observation counts. `occurrences` includes observations since the preceding report, including earlier observations below the log threshold; it is not a unique connection count. Qualified evidence remains pending when output budgets are exhausted. Shutdown does not force an unqualified clue into a log.

These are conservative initial investigation rules; informational clues do not automatically become fault alerts. See [connect(2)](https://man7.org/linux/man-pages/man2/connect.2.html){:target="_blank"} for connection results. [UDP asynchronous errors](https://man7.org/linux/man-pages/man7/udp.7.html){:target="_blank"} may refer to an earlier datagram, so UDP I/O error logs retain socket/process scope and omit an unverified peer. See [Linux SNMP counters](https://docs.kernel.org/networking/snmp_counter.html){:target="_blank"} for overlap/offload semantics, [TCP RFC 9293](https://www.rfc-editor.org/rfc/rfc9293.html){:target="_blank"} for half-close, zero windows and sequence space, and [RFC 1035](https://www.rfc-editor.org/rfc/rfc1035.html){:target="_blank"} for DNS response codes.

### Volume, Retention and Delivery {#network-diagnostic-budgets}

Problems are grouped by type and process/service/namespace/service endpoint, with at most three representative samples per group. Business payloads are not collected; plaintext DNS diagnostics may include query names. Logs have both encoded-byte and record token budgets: 512 KiB/minute and 240 records/minute sustained by default; either budget can defer emission. Bursts are capped at 2 MiB and 960 records. Each encoded record is capped at 16 KiB; oversized records increment `output_rejected_points_total`. Unchanged observations in the same group are not repeatedly encoded and rejected; new observations may retry, while factual counts remain retained. For one continuously running collector, sustained new-log admission is bounded by approximately 720 MiB and 345600 records/day per node, plus the initial burst, retries and transport overhead. Both maxima need not be reached together. Existing netflow, additional netflow fields and diagnostic metrics are outside this budget.

Group accounting has a 16 MiB budget; the output queue has an 8 MiB / 2048-batch budget; the source counter table has at most 16384 keys. Groups and queues grow with observations and pending output, without preallocating their full budgets at startup. TCP fault values share the existing connection lifecycle and add 144 bytes plus map key/management overhead per admitted connection. These limits are not an overall RSS limit. Metrics do not use PID, connection ID or remote address as labels. Namespace/interface points are disabled by default; full mode also omits interfaces with no error increments.

Listener endpoints release local slots after 30 minutes without an observed SYN, counted by `listener_idle_evictions_total`. Listener snapshots are sampled clues; a SYN racing idle retirement may be omitted. Inactive problem groups and stale source counters expire after 30 minutes. Restart does not replay memory, and no persistent directory is required. Platform retention is determined by the platform's storage policy. Silence is not recovery: only confirmed hard connect errors can emit `recovered`, after two complete quiet windows with successful connects in the same group. Other clues report observations and updates.

Admission failures, omitted samples, rate limiting, full queues, permanent rejection and undelivered shutdown points are counted explicitly. Byte and record tokens are spent only when a new log enters the queue; queue rejection and metrics do not spend log tokens. Transient failures retry the same encoded batch and `event_id` without spending tokens again. The platform can deduplicate by `collector_session` + `event_id`; end-to-end exactly-once delivery is not guaranteed. Export blockage delays the first log.

### Investigation and Capability Limits {#network-diagnostic-usage}

Busy snapshots increment `flow_snapshot_deferred_total` and make that window incomplete; cumulative traffic waits for the next stable scan, without claiming actual loss.

1. Check `connection_evidence_complete`, `*_available`, `namespace_counter_sample_at_ns`, coverage and collector loss counters in `ebpf_network`; full mode additionally exposes per-source `sample_at_ns` / `sample_age_seconds`. Missing capability or stale data does not mean no fault.
2. Use netflow traffic, outcomes and observed roles to narrow the process, service and peer. Connections predating attachment may have unknown observed roles; existing `conn_side` compatibility behavior is preserved.
3. Search `ebpf_network_event` by time, `problem_type` and `scope`. Its `message` contains `ebpf_network_event/v1`, `entity`, `samples`, `evidence_partial` and capabilities. Process/endpoints are fields; listener/namespace events do not invent a PID.
4. Correlate both endpoints and stack evidence to identify connection stage, service queues, local consumption, DNS or collection problems. A single endpoint usually cannot identify the exact network hop dropping packets.

Socket errno, TCP queues, send windows and listener queues prefer validated kernel BTF fields. Missing BTF or fields trigger startup validation on local TCP sockets. Socket waits and sampling share an eight-second deadline; temporary probes and packet sockets are then released, without increasing runtime sampling frequency. Failed or ambiguous validation, missing kernel functions or missing loopback capture permissions explicitly disable the affected optional capability. Traffic, connection outcomes, I/O errors and stack counters remain available. Terminal queue snapshots are marked unavailable, while socket errors and reset evidence are retained.

Namespace sources cover candidates from observed connections and the collector itself; every 10 seconds at most 128 namespaces are rotated through, with at most 32 interfaces each. Coverage counts are reported. Encrypted DNS, inaccessible namespaces and transient queue pressure between scans are not guaranteed to be observed.

## Network Diagnostic Metrics {#network-diagnostic-metrics}

{{ range $i, $m := .Measurements }}

{{if eq $m.Type "metric"}}

### `{{$m.Name}}`

{{$m.MarkdownTable}}
{{end}}

{{ end }}

## Network aggregation data {#network}

For all of the following data collections, a global tag named `host` is appended by default (the tag value is the host name of the DataKit), or other tags can be specified in the configuration by `[inputs.{{.InputName}}.tags]`:

``` toml
 [inputs.{{.InputName}}.tags]
  # some_tag = "some_value"
  # more_tag = "some_other_value"
  # ...
```

{{ range $i, $m := .Measurements }}

{{if eq $m.Type "network"}}

### `{{$m.Name}}`

{{$m.MarkdownTable}}

{{ end }}

{{ end }}

## Logging {#logging}

{{ range $i, $m := .Measurements }}

{{if eq $m.Type "logging"}}

### `{{$m.Name}}`

{{$m.MarkdownTable}}

{{ end }}

{{ end }}

## Tracing {#tracing}

{{ range $i, $m := .Measurements }}

{{if eq $m.Type "tracing"}}

### `{{$m.Name}}`

{{$m.MarkdownTable}}
{{end}}

{{ end }}

<!-- markdownlint-disable MD007 -->
## Prometheus Self Monitoring {#prometheus-self-metrics}

After `pprof_port` is configured, `datakit-ebpf` exposes both endpoints on the same address:

- `/debug/pprof/`
- `/metrics`

It is recommended to expose them only on localhost or an internal address, for example:

```toml
pprof_host = "127.0.0.1"
pprof_port = "6061"
```

### OOM-focused Metrics {#prometheus-oom-metrics}

The following metrics are the primary signals for OOM investigation:

- `dkebpf_runtime_memory_bytes{type="rss"}`
  - Process resident memory, the closest signal to actual OOM pressure
- `dkebpf_runtime_memory_bytes{type="hwm"}`
  - Historical peak RSS
- `dkebpf_runtime_memory_bytes{type="go_total"}`
  - Major Go runtime memory retained from the OS
- `dkebpf_runtime_memory_bytes{type="heap_alloc"}`
  - Actively allocated Go heap memory
- `dkebpf_runtime_memory_bytes{type="non_go_estimate"}`
  - Approximate value computed as `rss - go_total`
  - Useful when RSS grows faster than Go heap, indicating cgo, native buffers, mmap, or other non-Go memory
- `dkebpf_runtime_memory_ratio{type="non_go_vs_rss"}`
  - Estimated non-Go memory as a ratio of RSS

Additional detailed Go memory breakdowns are also exposed, including:

- `heap_inuse`
- `heap_idle`
- `heap_released`
- `heap_unused`
- `stack_inuse`
- `stack_sys`
- `mspan_inuse`
- `mspan_sys`
- `mcache_inuse`
- `mcache_sys`
- `gc_sys`
- `other_sys`
- `buck_hash_sys`

Supporting metrics:

- `dkebpf_runtime_memory_objects`
- `dkebpf_runtime_memory_ops_total`
- `dkebpf_runtime_gc`
- `dkebpf_runtime_goroutines`

### Aggregation and Cache Pressure Metrics {#prometheus-agg-metrics}

To avoid high-cardinality self metrics, the eBPF collector only exposes low-cardinality aggregation pressure metrics:

- `dkebpf_exporter_agg_entries{component}`
  - Current number of keys in an aggregation pool
- `dkebpf_exporter_agg_flush_points_total{component,result}`
  - Total number of points emitted by flushes
- `dkebpf_exporter_agg_flush_duration_seconds{component,result}`
  - Flush duration
- `dkebpf_exporter_cache_entries{component,cache}`
  - Current cache or queue length

The current coverage includes:

- `netflow`
- `dnsflow`
- `l4log_netflow`
- `l4log_httpflow`
- `l7flow_http`
- `l4log`
- `l4log_host_peer_shared`

It also covers several intermediate states, for example:

- `dnsflow` pending query / packet queue / flush queue
- `l4log` connection pool / two-msl pool / blacklist cache
- `l7flow` conn map / closed conn map / span buffer

### perf and TPacket Metrics {#prometheus-perf-tpacket-metrics}

The collector also exposes cumulative metrics for perf event streams and `afpacket.TPacket` capture rings:

- `dkebpf_exporter_perf_lost_samples_total{component,stream}`
  - Number of lost perf samples observed in user space
- `dkebpf_exporter_perf_read_errors_total{component,stream}`
  - Number of perf reader errors
- `dkebpf_exporter_tpacket_stats_total{component,type}`
  - Cumulative `TPacket` statistics
  - `type` includes:
    - `packets`
    - `drops`
    - `queue_freezes`

These metrics are intentionally exposed as cumulative counters instead of separate rate gauges.
Use Prometheus `rate()` or `irate()` when you need rates.

### Exporter Send-path Metrics {#prometheus-exporter-metrics}

If memory growth is caused by write-path slowdown or send backlog, focus on:

- `dkebpf_exporter_sender_queue_length`
  - Number of pending send tasks
- `dkebpf_exporter_sender_batch_points`
  - Distribution of points per send batch
- `dkebpf_exporter_sender_batch_bytes`
  - Distribution of encoded bytes per send batch
- `dkebpf_exporter_sender_requests_total{result}`
  - Total number of send requests
- `dkebpf_exporter_sender_request_duration_seconds{result}`
  - Send request duration

`result` uses low-cardinality enum values such as:

- `ok`
- `request_error`
- `http_4xx`
- `http_5xx`

### Periodic Summary Log {#periodic-summary-log}

In addition to Prometheus metrics, `datakit-ebpf` also sends one low-frequency summary log to DataKit on each collection interval:

- category: `Logging`
- measurement: `ebpf_monitor`
- source: `ebpf_monitor`
- input: `ebpf-monitor`

This log is intended as a supplement to metrics. A single log contains:

- runtime memory summary
- aggregation and cache sizes
- NIC group counts and route counts
- exporter queue size and send-result deltas
- perf lost / read-error deltas
- TPacket packets / drops / queue-freezes deltas
- BPF map fill ratios
- perf buffer / socket / filter configuration and state summaries
  - for example, perf reader sizing, shared host-peer socket mode, filter attach outcome, and socket-side drops/freezes context

The log contains a larger `message` field encoded as a fixed-schema JSON summary, while keeping a small set of important numeric fields for filtering and search.

For `perf/ringbuf` configuration, socket-buffer-side status, and shared socket/filter mode, prefer the periodic summary log as a supplement instead of introducing more standalone Prometheus metrics. This keeps time-series growth under control and avoids low-value alert noise.

### Troubleshooting Suggestions {#prometheus-troubleshooting}

Use the following order for diagnosis:

1. `rss` keeps growing, while `heap_alloc` and `go_total` do not
   This usually indicates non-Go memory pressure. Check `non_go_estimate` and `non_go_vs_rss`
2. `agg_entries` and `cache_entries` keep growing without falling back
   This usually indicates aggregation or intermediate-state buildup
3. `sender_queue_length` keeps growing and `sender_request_duration_seconds` becomes larger
   This usually indicates write-path slowdown and queued flush results
4. `bpf_map_fill_ratio` stays close to `1`
   This usually indicates kernel-side BPF map pressure and may correlate with event drops

<!-- markdownlint-enable MD007 -->

:material-bullhorn-outline: DDTrace is a tracing project initiated and open-sourced by Datadog. Copyright belongs to Datadog and other contributors. <<<custom_key.brand_name>>> supports DDTrace data ingestion. Use of DDTrace is subject to the applicable project's open-source license.
