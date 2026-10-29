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


<!-- cspell:ignore HPACK GOAWAY IPVS MASQ uncaptured -->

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

At startup, complete BTF fields from the running kernel at `/sys/kernel/btf/vmlinux` directly provide structure offsets without requiring private-socket probe events. External BTF, cached candidates and incomplete layouts still require validation against actual connections. The offset cache is bound to the complete kernel release and architecture and is resolved again after a kernel update. Failure to confirm required base offsets reports a startup error in the collector log as well as stderr. NAT and HTTP offsets reuse the same BTF parse; complete fields from the current kernel do not trigger additional offset guessing. Without BTF, L7 sequence offsets use the existing bounded private-socket validation instead of assuming their positions relative to RTT fields. Confirmed diagnostic fields are reused without repeating the same challenges. An unavailable optional L7 sequence offset disables that application capability while verified netflow collection continues. Private test sockets, packet rings and temporary probes are released after startup validation.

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

The `interval` setting controls aggregation for ebpf-net netflow/httpflow/dnsflow and bpf-netlog netflow/httpflow; its default and minimum are `60s`. DNS request matching timeouts are independent of this interval. Counts and total latency accumulate directly, with the average weighted by the number of requests rather than by averaging group averages.

DNSFlow uses one packet socket in the collector network namespace to observe visible plaintext DNS traffic. It does not open a socket in each Pod namespace or filter by Kubernetes namespace. Traffic from multiple business namespaces may be visible on the host; traffic confined to interfaces outside that namespace is not guaranteed to be covered. Aggregation keys remain in client/server order, and the local observation side is resolved at export so address discovery during a window does not split its statistics.

DNS enrichment matches the client IP and answer address within the observation scope. Answers captured on the host can also match a Pod socket by the original client IP; the capture netns is not the socket netns. There is no arbitrary-namespace or global IP fallback; cross-scope matching excludes loopback, unspecified, and link-local client addresses. TCP DNS candidates are matched as of connection creation or initial adoption and retained with that socket generation beyond TTL expiry. TTL starts at packet capture time. Initially unresolved bindings retry only on existing report periods, accepting earlier answers processed late while rejecting answers observed after the connection. The cache keeps expired metadata for only one additional cleanup interval (one minute) for these historical lookups; current-time lookups still enforce TTL. It does not retain complete DNS history. Existing stronger application-level enrichment is unchanged. Incoming server_domain uses the local server endpoint; dst_domain continues to describe the raw remote endpoint and cannot stand in for the incoming server domain. Retiring the connection releases the candidate, and new connections consult the current cache. UDP retains observation-time enrichment. Conflicting DNS candidates in one aggregation bucket leave its DNS domain unset without adding dimensions or points. This is DNS inference, not proof of the application hostname; earlier, invisible, or encrypted DNS cannot be reconstructed.

DNSFlow separates routine summaries from diagnostic detail while retaining the `dnsflow` measurement and existing field types:

A `<nil>` client namespace or Pod means that Kubernetes metadata was not matched; it does not identify node traffic by itself. A node client IP can also represent hostNetwork traffic or a DNS forwarder after SNAT. Use `client_ip`, `server_ip` and available Pod tags to distinguish the observed legs; client, forwarding and upstream observations of one resolution must not be summed as unique application queries.

| `aggregation_scope` | Grouping | Retained information |
| --- | --- | --- |
| `service` | Routine queries by client namespace, workload kind/name, DNS server IP/port, query type, response code, transport and address family | Count and average/maximum latency; client IP, Pod name and `query_domain` are `*`, without attributing a whole group to one replica |
| `endpoint` | Routine queries by client IP and DNS endpoint when workload attribution is unavailable | Client IP remains; `query_domain=*`. Unrelated unknown clients are not merged into one service |
| `query` | Error responses, responses taking at least one second, or requests with no response observed within the matching timeout | Client IP, available Pod tags and the complete queried domain |

The three scopes have disjoint counts: abnormal requests are not counted again in routine summaries. Fast NXDOMAIN remains a routine result with its own `rcode=3` summary; slow NXDOMAIN retains diagnostic detail. Abnormal observations also continue through the existing `ebpf_network_event` channel when enabled, under its existing log budgets. Disabling that channel does not remove `query` scope DNSFlow data. This change adds no capture socket, proc scan or namespace switch. Service attribution uses existing Kubernetes metadata in memory, cached within the aggregation window under the DNS aggregate entry limit. Reverse domain enrichment continues to consume original DNS answers.

- `ipv6_disabled`
    - Description: Whether the system does not support IPv6
    - Environment variable: `ENV_INPUT_EBPF_IPV6_DISABLED`
    - Example: `false`

- `ephemeral_port`
    - Description: Ephemeral port threshold used only for UDP direction inference. TCP roles require connection or protocol evidence, rather than port magnitude. Netflow/httpflow aggregates with a known role roll up the client port to `*` and preserve the server port. Unknown roles roll up both ports to `*`, retain address pairs and traffic totals, and omit derived client/server fields. Connection details and local diagnostics retain the original ports.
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
| `DK_EBPF_L4LOG_HTTP_ELEM_LIMIT` | `1024` | `65536` | `bpf-netlog` per-connection unfinished HTTP request states |
| `DK_EBPF_L4LOG_HTTP2_STREAM_LIMIT` | `1024` | `65536` | `bpf-netlog` per-connection unfinished HTTP/2 stream states |
| `DK_EBPF_L7FLOW_CONN_MAP_LIMIT` | `65536` | `1000000` | `ebpf-trace`/`httpflow` user-space connection states |
| `DK_EBPF_L7FLOW_HTTP_AGG_LIMIT` | `32768` | `1000000` | `httpflow` HTTP aggregation keys |
| `DK_EBPF_L7FLOW_HTTP2_STREAM_LIMIT` | `1024` | `65536` | `httpflow` per-connection unfinished HTTP/2 stream states |
| `DK_EBPF_L7FLOW_MYSQL_PENDING_BUFFER_LIMIT` | `65536` | `4194304` | MySQL protocol partial-packet buffer bytes |
| `DK_EBPF_CONNTRACK_TUPLE_MAP_MAX_ENTRIES` | `65535` | `1048576` | connection-tracking tuple map capacity |
| `DK_EBPF_PROCWATCH_MAP_MAX_ENTRIES` | `12800` | `1048576` | process-watch kernel map capacity |

DataKit forwards `DK_EBPF_*` environment variables to `datakit-ebpf`; explicit entries in `inputs.ebpf.envs` take precedence for the same key. Connection map capacity is applied when the collector starts and still defaults to `65536`. After configuring a larger capacity, verify the effective `capacity` / `max_entries` for the relevant maps in self-monitoring; support for tuning or an edited configuration does not resize a running map.

For bpf-netlog, the HTTP/HTTP2 limits above constrain unfinished transactions. A batch of completed transactions wakes the consumer without waiting for the 8-second maintenance interval. All connections in one capture instance share a 16 MiB allowance for completed data awaiting log encoding or aggregation, released after consumption. This accounts for retained structures, strings and request/response headers; it is not a process RSS limit. If prolonged output blocking exhausts the allowance, completed-record eviction is included in collection-quality counters with reason completed_budget.

HTTP/2 supports negotiated HPACK dynamic-table size changes. In-band table-size updates drive decoding and dictionary eviction, so cross-direction syscall completion order does not impose a second negotiation state machine; see [RFC 9113](https://www.rfc-editor.org/rfc/rfc9113.html#section-6.5.3) and [RFC 7541](https://www.rfc-editor.org/rfc/rfc7541.html#section-4.2). Dynamic-table decoding is bounded to 64 KiB per direction. A larger advertisement alone does not allocate an equally large table; an encoded update exceeding the bound stops decoding that connection and increments collection-quality counters. `httpflow` exports a complete transaction after both request and response sides end. Cancellation and GOAWAY rejection release unfinished state without generating a successful transaction.

For RST_STREAM observed before the corresponding request event, HTTP/2 retains a terminal marker in the existing connection index until that request is observed. Markers do not consume the allowance for unfinished transactions; their count is bounded by the same stream setting. Exhausting that marker allowance stops decoding the connection and records terminal_limit in collection-quality counters. Server-push transactions are not exported, but their headers are still decompressed to maintain the HPACK dictionary without occupying normal request capacity.

DNS-over-TCP request/response matching includes a local connection generation to distinguish reconnects reusing ports and DNS IDs. This identity adds no exported field, tag or aggregation dimension. SYN-ACK validation includes observed SYN data for Fast Open. A reset must match the current direction's contiguous sequence position; handshake refusals instead validate the SYN acknowledgement interval, preventing old packets from retiring a new connection.

FIN validation checks the reassembly sequence range and the observed peer acknowledgement range before changing close state; unmatched controls leave the current connection intact. Idle cleanup expires incomplete payloads while retaining clean sequence identities within the existing 4096 directional-entry limit, allowing split messages after idle reuse. Admission pressure reclaims closed or mutually idle identities first. Expired incomplete payloads invalidate pending queries as a collection gap rather than reporting a network DNS timeout.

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

TCP first retains a packet-proven NAT destination in the flow snapshot identified by the socket pointer and birth time. The evidence stays with its counters until user space consumes them, so conntrack deletion or source-port reuse does not erase an unconsumed association. Conflicting destinations for one TCP generation remain `N/A`.

With IPVS conntrack enabled and the required kernel hooks available, the MASQ/NAT path associates the actual skb with conntrack reply publication. Preexisting connections use the completed mapping after the IPVS update function returns. Without BTF, two distinct conntrack owners must uniquely confirm the same skb pointer field before it is used. Unproved preexisting mappings remain `N/A` during calibration or after conflicting evidence. The steady path does not traverse the IPVS connection table or retain packet history.

UDP and connections without this socket proof use a fallback lookup based on address family, TCP/UDP protocol, source network namespace and the complete endpoint tuple. Multiple owners suspend only that tuple’s fallback association. It can recover without a collector restart once the source version and membership are stable and ownership is unique. UDP does not pin one backend to its entire socket lifetime. Cross-namespace DNAT requires observed packet ingress and a veth relationship verified in both directions. Unverified associations remain `N/A`; not all CNI and traffic-offload paths are guaranteed to be covered. Map admission failures are reported as collection gaps.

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

The netflow `tcp_role_observed` string field describes TCP roles first observed in this metric window: `client`, `server`, or `unknown`; aggregates containing multiple roles use `mixed`. The field is omitted without new role observations. It is not a connection count. `direction` and `conn_side` use available connection or protocol evidence; unproven TCP roles remain `unknown`, rather than inferring a server from port magnitude.

For TCP connections established before attachment, ebpf-net and bpf-netlog share listener snapshots refreshed per network namespace. Connect/accept or packet handshake evidence takes precedence over verified protocol roles, which take precedence over local listener inference. A missing listener does not establish a client role. Matching checks address family, address and port. Failed refreshes preserve complete snapshots; listener inference expires after 30 seconds without a successful refresh. Inference is not latched as handshake evidence and can be corrected by later direct evidence. ebpf-net moves contributions already counted in the current window. bpf-netlog aggregates live connections with their latest roles at the reporting boundary and settles connections removed earlier when they leave, without an additional per-connection migration ledger. Both retain traffic totals and leave previously exported windows unchanged. Discovery does not manufacture historical establishments, handshake latency or traffic before attachment. In network diagnostics, `role_source=listener` identifies listener inference; `tcp_role_observed` retains its kernel-observed meaning and can differ from an inferred `direction`. Refreshes reuse the namespace inventory and INET_DIAG queries without walking process FDs or requiring BTF.

When TCP handshake capture is missed, bpf-netlog can join translated packet endpoints to the original socket during gathering and use its observed role or separately identified listener evidence to identify the service port. This requires a unique NAT mapping, a verified source namespace and a matching connection lifetime; conntrack original/reply orientation alone does not establish application roles. Conflicting or retired mappings and sockets without role evidence remain `unknown`, including closing counters that may be aggregated separately. Traffic totals are retained, and detail logs keep the endpoints observed by packet capture.

bpf-netlog counts captured unique TCP sequence ranges without waiting for protocol reassembly to fill gaps. A changed initial sequence distinguishes tuple reuse from SYN retransmission. The old generation is settled before replacement, keeping connection states separate without inventing an unobserved close. Deduplication retains bounded sequence ranges, without extra packet payloads. Incomplete range history is exposed through the local collection-quality counter `dkebpf_exporter_bpf_events_dropped_total{component="l4log",event="tcp_accounting",reason="range_history"}`.

Known L7 admission-loss markers belong to exact socket generations. Live generations do not lose their markers merely through expiry, and birth times do not ban unrelated older connections. Marker capacity is bounded; inability to retain one records `event="admission_marker",reason="limit"` and uses the existing loss-epoch protection against silent mismatches. Four fixed listener workers schedule due namespaces independently and prioritize renewal of confirmed listeners. Namespace inventory discovery runs separately from listener reads.

To reduce payload size, additional netflow counters are emitted only for nonzero increments. Connection-duration and SRTT fields are emitted only with a nonzero sample count; valid zero-valued measurements remain present. Existing fields are unaffected. Queries must tolerate absent additional fields and check collection capability and evidence completeness; an absent field alone does not prove the absence of network faults.

### Default Metrics and Timeline Cardinality {#network-diagnostic-cardinality}

With the default `network_diagnostics_full_metrics = false`, each node emits one group of 41 metric fields under its stable global tags, without `netns` or `interface` labels. Source counters, deltas, resets and expiry remain active for fault detection; logs retain namespace/interface attribution and samples. Netflow fields and semantics are unchanged.

| Purpose | Default metric fields |
| --- | --- |
| Capabilities and completeness (9) | `diagnostics_enabled`, `connection_evidence_complete`, `tcp_socket_errno_available`, `tcp_queue_snapshots_available`, `tcp_retransmit_counter_available`, `listener_queue_snapshots_available`, `dns_capture_available`, `udp_collection_available`, `namespace_full_scan_available` |
| Freshness and coverage (4) | `namespace_counter_sample_at_ns`, `namespace_candidates`, `namespace_samples`, `namespace_counter_limit_total` |
| Output queues (4) | `diagnostic_queue_bytes`, `diagnostic_queue_oldest_age_seconds`, `netflow_pending_bytes`, `netflow_queue_oldest_age_seconds` |
| Budgets and output loss (7) | `group_admission_failures_total`, `samples_omitted_total`, `logs_limited_total`, `output_dropped_points_total`, `output_rejected_points_total`, `netflow_queue_full_points_total`, `netflow_rejected_points_total` |
| Collection issues (3) | `capture_loss_total`, `capture_unavailable_total`, `map_pressure_total` |
| Connection failures (3) | `connect_refused_total`, `connect_timeout_total`, `connect_unreachable_total` |
| TCP and listener pressure (4) | `tcp_retransmit_total`, `tcp_rto_total`, `listener_overflow_total`, `tcp_receive_drop_total` |
| UDP, IP and interfaces (5) | `udp_receive_error_total`, `udp_receive_buffer_total`, `ip_discard_total`, `icmp_unreachable_total`, `interface_error_total` |
| DNS (2) | `dns_no_response_total`, `dns_error_response_total` |

`connection_evidence_complete` describes collection completeness for connection evidence on the node, not successful platform ingestion. If DataKit rejects a feed, it returns HTTP 503 and the collector retains queued data for retry. HTTP 200 acknowledges acceptance by DataKit; Pipeline, filtering and output still affect the final result. `netflow_queue_full_points_total` counts points discarded before queue admission. These points are not retried, so assess completeness using queue and output-loss counter increments as well.

With one collector instance per node and stable host/global tags, 100, 1000 and 10000 nodes produce approximately 4100, 41000 and 410000 timelines respectively, independently of connection, process, Pod and namespace counts. Changing global tags still creates new timelines. Longer reporting intervals reduce point counts, not the cardinality of distinct label combinations.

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

TCP `retransmits`, `tcp_retransmit_total`, and `tcp_retransmit` log counts use increments of the socket kernel `total_retrans` counter, including TLP, rather than the requested segment budget at function entry. They are not unique lost packets, failed requests, or an end-to-end loss rate; local transmit failures can still occur after kernel retransmit accounting. Existing connections first adopted through I/O use their first observed value as a baseline, excluding pre-attachment history.

`tcp_retransmit_counter_available=false` means a verified counter offset is unavailable; zero does not establish an absence of retransmissions. Without BTF, bounded private-socket self-tests validate the field during startup offset resolution only. Disabling network diagnostics preserves the original netflow retransmit counter; its BTF-less fallback validates only this field without a packet ring or other diagnostic challenges. Log `capabilities.tcp_retransmit_events` indicates whether the successful-retransmit tracepoint is available. When available, it refreshes queue evidence on retransmission; otherwise cumulative counters catch up on a later retransmit attempt, I/O, or final connection sample. Compare `at_ns` with `snapshot_at_ns`: an older snapshot cannot establish recovery.

Each connection sample also includes `retransmits_since_observed`, `tcp_retransmit_counter_available`, `socket_errno`, and `socket_error_observed_at_ns`. The retransmit count is the cumulative increment since this collector adopted the socket, rather than a count for the log aggregation window. An unavailable counter does not establish an absence of retransmissions. Socket errno and its observation time remain independent of application I/O errors. Closed connections no longer expose current queue values, but retain observed retransmits, RTO fires, and socket errors. Ordinary clue logs group observations by service and problem type, retaining at most three connection samples per group. Severe connection evidence is retained as described below.

`ack_progress_observed_at_ns` is the observed reference for the no-progress check. It updates on ACK advancement, an empty unacknowledged queue, or the first observation of newly outstanding data. It is not the exact time of the first packet loss; a preceding idle period does not count as a stalled send.

ACK-stall detection requires locally outstanding send data. When the peer has acknowledged a request but the response is lost on its return path, the client can show zero retransmits, zero unacknowledged data and no RST or socket error. These zero values do not rule out a network failure; `connection_evidence_complete` does not mean every failure type is covered. HTTP transactions from `httpflow` do not provide MySQL request-wait observations. Investigate such database connections using client request/read-timeout evidence, server logs or peer-side TCP retransmissions. `TCP_USER_TIMEOUT` bounds transmission waits for unacknowledged/unsent data and does not replace an application response-read timeout.

An established TCP connection with a valid ACK-stall snapshot (outstanding sequence space and at least 10 seconds without progress) or an observed hard socket/I/O error also produces `problem_type=tcp_connection_issue`. It uses the existing `ebpf_network_event/v1` schema and a `connection_id` field, never a connection ID metric label. Each group belongs to one connection and retains at most three snapshots: the first abnormal observation, the latest significant change, and closure, identified by `phase=started/updated/closed` and `reason`. Initial and final evidence enter the existing output loop promptly; intermediate changes are reported at most once every five minutes. The same ACK stall no longer emits a duplicate service-level sample log, while its aggregate counter remains. For this log type, `occurrences` counts evidence updates; read `retransmits_since_observed` for retransmit counts.

At the first severe connection observation, the existing PID-to-Pod cache supplies `k8s_pod_name`, `k8s_namespace` and `k8s_workload_name` when available. They remain log fields and `message.entity` context through closure. An unmapped PID leaves them absent; a later Pod reusing the IP is not used to backfill an old connection. This adds no file or namespace scans, metric tags, or aggregation dimensions to normal netflow.

`event_status=closed` means TCP CLOSE or final socket retirement was observed; an application close call need not have occurred yet. `first_seen_ns` is the first abnormal observation, not the exact first packet-loss time, and connection age is not issue duration. A missing start or collection coverage gap sets `evidence_partial=true`. A timeout errno alone cannot distinguish retransmission exhaustion, TCP_USER_TIMEOUT, or TCP keep-alive timeout. Existing group, memory, queue, and log budgets apply. Groups are released when their final log is queued, and inactive groups retain the existing 30-minute expiry. Budget pressure, export rejection, or capture loss can prevent complete retention; inspect the existing drop and completeness metrics. Healthy connections and isolated retransmissions do not start this record.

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
| `tcp_retransmit`, `tcp_rto`, `tcp_zero_window_probe` | At least 5 count units in the same group during a 60-second window starting with its first new observation (kernel segment increments for retransmits; hook calls for RTO/zero-window probes); alternatively, a valid current snapshot shows a handshake waiting at least 10 seconds with at least 3 RTO fires, or an established/CLOSE_WAIT connection with outstanding sequence space and no ACK progress for at least 10 seconds |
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
2. Use netflow traffic, outcomes and observed roles to narrow the process, service and peer. Connections predating attachment may lack role evidence: `direction` and `conn_side` then remain `unknown`, aggregates retain address-pair traffic totals, and raw ports remain available in connection details or local diagnostics.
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

## Probe and System Overhead {#probe-overhead}

Go association is enabled only when tracing targets are configured. It prefers probes with lower overhead and automatically falls back when they are unsupported. Related probes are detached after the last target and its approximately 30-second reuse window expire, and reinstalled when a new target appears.

TLS probes are shared across targets and retained for up to approximately 30 seconds after the last target disappears, reducing repeated attachment during brief restarts. Idle probes are reclaimed early under resource pressure and cleaned up when the collector stops. These optimizations do not change exported fields or data formats.

File read budgets are not disk I/O rate limits or read timeouts. Assess actual resource usage using node metrics.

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

When neither the collector memory limit nor `GOMEMLIMIT` is explicitly set, the collector reads the effective cgroup v1/v2 limit at startup, including visible ancestors and the v1 hierarchical limit. A DataKit child uses 35% of that limit as its Go runtime soft budget; a standalone collector uses 70%. An unreadable parent identity selects 35%. For a shared 2000 MiB cgroup, the child's Go budget is approximately 700 MiB. Detection runs once at startup; restart the collector after changing its container limit.

This soft limit encourages Go GC. It excludes AF_PACKET/perf mmap, kernel BPF maps and the DataKit parent, and does not guarantee that total container RSS stays below the cgroup limit. An existing `GOMEMLIMIT` takes precedence. Explicit `mem_limit` retains its resource-limit/exit behavior and sets the Go budget using `DK_EBPF_GO_MEMORY_LIMIT_RATIO` (default 0.8). Hosts without a finite cgroup limit receive no automatic Go limit.

The idle L7 event pool has seven size classes, each bounded to approximately 512 KiB (at most 3.5 MiB total accounted capacity). Active events remain charged to async queues and decoder budgets. TCP gap retries reuse syscall-event ordering state. Network fields and connection/byte accounting semantics are unchanged.

When an L7 worker queue or its byte budget is full, admission rejects the current event immediately and marks the affected socket generation. The perf callback does not wait for queue space or acquire that connection's decoder lock. Its worker releases decoder state and pending data that is no longer in sync, and suppresses a suspect result produced concurrently with admission loss. A bounded lifetime tombstone prevents later records from starting mid-stream when no user-space pipe existed yet. Queue and decoder memory budgets are unchanged; sustained overload can still lose samples. Inspect async-event, perf-lost and decoder-budget counters for coverage.

On kernels that return perf overflow errors, L7 events use the existing bounded recovery queue and resume perf delivery after ordered recovery. `dkebpf_exporter_perf_lost_samples_total` counts perf transport notifications; an increase does not establish the same number of lost L7 transactions. Also inspect `dkebpf_exporter_l7_event_recovery_total{result="delivered"}` and actual sequence or decoder gaps. Some older kernels, including Linux 4.15, return success even after perf overflow, so this return value cannot recover those events. Sequence gaps that cannot be recovered still invalidate collection evidence and must not be interpreted as complete transactions. Sustained recovery-queue overload can also leave unrecoverable gaps.

A stream confirmed as unable to recover synchronization releases pending payloads and decoder state promptly, rather than continuing to consume healthy connections' budgets. Already queued close notifications still retire the socket generation. Known HTTP body gaps that can be safely recovered retain their existing handling.

`httpflow` captures application I/O through eBPF syscall/socket probes, with supported uprobes for TLS plaintext. It no longer starts supplemental L7 AF_PACKET capture, namespace listeners or TCP payload caches. Independent `bpf-netlog` and DNS packet capture retain their existing behavior.

`sendfile` / `splice` may expose completed byte ranges without their payload. Observed HTTP headers and known body lengths allow byte accounting to advance. Unobserved headers or chunk framing produce explicit capture gaps rather than complete transactions; later L7 transactions on that connection are not guaranteed to recover. TCP connection and byte accounting remain independent.

Application I/O capture is bounded. When the HTTP body length is known, the parser advances by completed I/O bytes and can skip uncaptured body data. Missing headers, chunk framing or other protocol boundaries invalidate decoding and stop unreliable transaction pairing. Inspect deliberate truncation, user-memory read failures and perf/queue event loss separately; none directly represents a transaction loss rate.

The following metrics are the primary signals for OOM investigation:

- `dkebpf_runtime_memory_bytes{type="rss"}`
  - Process resident memory, the closest signal to actual OOM pressure
- `dkebpf_runtime_memory_bytes{type="hwm"}`
  - Historical peak RSS
- `dkebpf_runtime_memory_bytes{type="go_limit"}`
  - Current finite Go runtime soft budget; not a total RSS cap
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

The sender keeps at most 16 MiB of queued plus in-flight encoded data. Batches contain at most 64 points and normally at most 4 MiB; an indivisible larger point retains all fields and is rejected as `batch_too_large` if it cannot fit its admission budget. Raw packet logs and detailed tracing cannot consume the last 2 MiB reserved for other inputs. Detached packet logs and detailed tracing may wait up to 5 seconds for admission; ordinary input waits, including DNS consumption, remain bounded to 1 second. `DK_EBPF_EXPORTER_ENQUEUE_TIMEOUT` overrides both defaults. Persistent downstream overload still causes explicitly counted drops; headroom does not guarantee delivery or reserve HTTP workers.

Diagnostic map admission failures are additionally split by the fixed `map` labels `flow_faults`, `connect_failures`, `udp_errors`, `listener_stats` and `reason` labels `capacity`, `memory`, `exists`, `missing`, `other` in the local self metric `dkebpf_exporter_diagnostic_map_update_failures_total{map,reason}`. These counters and `health.diagnostic_map_failures` in `/debug/netflow` supplement the existing aggregate failure count; they are not additional platform measurements. Map occupancy includes the error sample and listener maps.

Connection-failure and UDP hard-error samples use completion time plus PID/TID as their internal map key, so simultaneous tasks do not collide on one timestamp. Sample start/end times and existing exported fields keep their original meaning.

Error-sample consumption starts before data probes attach and runs independently of full flow scans and namespace file reads, with a bounded pass every 100 ms. Supported kernels atomically retrieve/delete batches; older kernels reuse native buffers for individual operations. Neither path introduces an unbounded queue or increases map capacity.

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
- BPF map entries, capacities, fill ratios, and update-failure deltas
- Actual output-queue discarded-point deltas, distinct from temporary queuing or retries
- perf buffer / socket / filter configuration and state summaries
  - for example, perf reader sizing, shared host-peer socket mode, filter attach outcome, and socket-side drops/freezes context

New map update failures, output-queue drops, or perf read errors set the summary status to `warn`. Unchanged historical failure totals are not counted as new failures. Existing `cache.entries` details remain available; `cache_entries_total` and `cache.total_entries` exclude failure counters, cumulative counters, and loss epochs.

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
