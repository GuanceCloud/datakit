---
title: 'Kubernetes'
summary: 'Collect metrics, objects, and log data for Container and Kubernetes'
tagsGroup: 'Infrastructure'
tags:
  - 'CONTAINER'
  - 'KUBERNETES'
  - 'INFRASTRUCTURE'
  - 'METRICS'
  - 'LOG'
__int_icon:    'icon/kubernetes/'  
dashboard:
  - desc: 'Kubernetes Cluster Overview'
    path: 'dashboard/en/kubernetes'
  - desc: 'Kubernetes Nodes Overview'
    path: 'dashboard/en/kubernetes_nodes_overview'
  - desc: 'Kubernetes Services'
    path: 'dashboard/en/kubernetes_services'
  - desc: 'Kubernetes Deployments'
    path: 'dashboard/en/kubernetes_deployment'
  - desc: 'Kubernetes DaemonSets'
    path: 'dashboard/en/kubernetes_daemonset'
  - desc: 'Kubernetes StatefulSets'
    path: 'dashboard/en/kubernetes_statefulset'
  - desc: 'Kubernetes Pods Overview'
    path: 'dashboard/en/kubernetes_pods_overview'
  - desc: 'Kubernetes Pods Detail'
    path: 'dashboard/en/kubernetes_pod_detail'
  - desc: 'Kubernetes Events'
    path: 'dashboard/en/kubernetes_events'
 
monitor:
  - desc: 'Kubernetes'
    path: 'monitor/en/kubernetes'
---

{{.AvailableArchs}}

---

Collect indicators, objects and log data of container and Kubernetes and report them to <<<custom_key.brand_name>>>.

## Configuration {#config}

### Preconditions {#requrements}

- At present, container supported Docker/Containerd/CRI-O runtime
    - Docker v17.04 and above should be installed, Container v15.1 and above should be installed, CRI-O 1.20.1 and above should be installed.
- Collecting Kubernetes data requires the DataKit to [be deployed as a DaemonSet](../datakit/datakit-daemonset-deploy.md).

<!-- markdownlint-disable MD046 -->
???+ info

    - Container collection supports both Docker and Containerd runtime[:octicons-tag-24: Version-1.5.7](../datakit/changelog.md#cl-1.5.7), and both are enabled by default.


=== "host installation"

    In the case of a pure Docker or Containerd environment, the DataKit can only be installed on the host machine.
    
    Go to the *conf.d/samples* directory under the DataKit installation directory, copy *{{.InputName}}.conf.sample* and name it *{{.InputName}}.conf*. Examples are as follows:
    
    ``` toml
    {{ CodeBlock .InputSample 4 }}
    ```



=== "Kubernetes"

    Can be turned on by [ConfigMap Injection Collector Configuration](../datakit/datakit-daemonset-deploy.md#configmap-setting) or [Config ENV_DATAKIT_INPUTS](../datakit/datakit-daemonset-deploy.md#env-setting) .

    Can also be turned on by environment variables, (needs to be added as the default collector in ENV_DEFAULT_ENABLED_INPUTS):

{{ CodeBlock .InputENVSample 4 }}

    Additional description of environment variables:

    - ENV_INPUT_CONTAINER_TAGS: If there is a tag with the same name in the configuration file (*container.conf*), it will be overwritten by the configuration here.
    
    - ENV_INPUT_CONTAINER_LOGGING_EXTRA_SOURCE_MAP: Specifying the replacement source with the argument format `regular expression=new_source`, which is replaced by new_source when a source matches the regular expression. If the replacement is successful, the source（[:octicons-tag-24: Version-1.4.7](../datakit/changelog.md#cl-1.4.7)）configured in `annotations/labels` is no longer used. If you want to make an exact match, you need to use `^` and `$` to enclose the content. For example, if a regular expression is written as `datakit`, it can not only match the word `datakit` , but also match `datakit123`; Written as `^datakit$` , you can only match `datakit`.
    
    - ENV_INPUT_CONTAINER_LOGGING_SOURCE_MULTILINE_MAP_JSON: Used to specify the mapping of source to multi-row configuration. If a log is not configured with `multiline_match`, the corresponding `multiline_match` is found and used here based on its source. Because the `multiline_match` value is a regular expression, it is more complex, so the value format is a JSON string that can be coded and compressed into a single line using [json.cn](https://www.json.cn/){:target="_blank"}.


???+ note

    - The default object collection interval is 5 minutes and the default metric collection interval is 60 seconds.
    - Acquired log has a maximum length of ~800KB per line (including after `multiline_match` processing), the excess will split into new logging lines.

### GKE Autopilot Cloud API Mode {#gke-autopilot-cloud-api}

DataKit 2.3.0 and later can collect container metrics and objects through Cloud Monitoring, and Pod stdout/stderr through Cloud Logging. Run a Deployment with Workload Identity and API permissions; see [GKE Autopilot deployment](../datakit/gcp-gke-autopilot.md#cloud-api). Google API data can be delayed. This mode does not read files inside containers.

Node-capacity ratios, optional log metadata, and the Pod log-configuration cache described below require DataKit 2.18.0 or later.

Container capacity comes from the corresponding Node's `status.capacity`. The Kubernetes ServiceAccount needs `get nodes` permission:

| Field | Meaning |
| --- | --- |
| `cpu_numbers` | Node logical CPU count |
| `cpu_usage_base100` | Container share of node CPU; 400m / 8 cores = 5% |
| `mem_capacity` | Node memory capacity in bytes |
| `mem_used_percent` | Container share of node memory; 1 GiB / 32 GiB = 3.125% |

The values use total node capacity, not Allocatable, requests, or limits. Memory usage remains Google's `non-evictable` value, which may differ from the Partner working set. Missing capacity or usage omits the corresponding fields and ratios; actual zero usage remains 0. The source tag remains `container_runtime=cloud_monitoring`.

Successful node-capacity lookups are cached for 5 minutes; failed lookups for 30 seconds. Expired entries are queried again.

#### Log Collection Notes {#gcp-log-polling}

Failed collections retry automatically. Oversize logs report an error and interrupt that collection; check the source log if this persists. Google API delays and quotas can affect log arrival times.

Restarts or retries can produce duplicates. Deduplication state is stored in `gcp_cloud_logging_state_file`; retaining this file reduces duplicates after restart but cannot eliminate them completely. `gcp_cloud_logging_lookback` controls initial backfill and `gcp_cloud_logging_overlap` covers late arrivals. Both default to 2 minutes; logs outside these ranges may be missed.

#### Pod Log Configuration {#gcp-log-pod-config-cache}

Pod-wide `datakit/logs` and container-specific `datakit/<container-name>.logs` annotations are supported; the container-specific setting takes precedence. Cloud API applies image/namespace log filters first and does not read container ENV or ClusterLoggingConfig. After Pod deletion or a temporary API failure, unexpired known source, service, Pipeline, storage index, tags, and disable settings continue to apply to tail logs. A successful query observing annotation removal restores defaults.

Known settings are cached temporarily in memory; failed queries do not extend their lifetime. Logs predating a replacement Pod do not use its settings. After restart, cache expiry, or unavailable settings, logs fall back to default routing, so the original annotation's Pipeline may not run.

#### Optional Log Metadata {#gcp-log-metadata}

Outer metadata is disabled by default. Enable it in the existing `[[inputs.container]]` section and select the labels and HTTP members you need:

```toml
  gcp_cloud_logging_metadata_enabled = true
  gcp_cloud_logging_label_keys = ["app", "team"]
  gcp_cloud_logging_http_fields = ["requestMethod", "requestUrl", "status", "latency"]
```

| Google property | DataKit field | Type |
| --- | --- | --- |
| `trace` / `spanId` | `gcp_trace` / `gcp_span_id` | string, original value |
| `traceSampled` | `gcp_trace_sampled` | bool, including explicit false |
| Allowed top-level `labels` | `gcp_log_labels` | JSON string |
| Allowed `httpRequest` members | `gcp_http_request` | JSON string |

Both allowlists match exact, case-sensitive names and are empty by default. See [Google HttpRequest](https://cloud.google.com/logging/docs/reference/v2/rest/v2/LogEntry#HttpRequest){:target="_blank"} for HTTP members. These fields are available to Pipeline without automatically creating spans or correlating traces.

Defaults are 4 KiB per item and 16 KiB of added metadata per log, configurable through `gcp_cloud_logging_metadata_max_item_bytes` and `gcp_cloud_logging_metadata_max_total_bytes`. Invalid types, size limits, or name conflicts omit the affected item while preserving the log body. `gcp_metadata_omitted` records the reason without original values.

These settings also accept environment variables formed from `ENV_INPUT_CONTAINER_` plus the uppercase configuration name. Lists use JSON arrays, for example `ENV_INPUT_CONTAINER_GCP_CLOUD_LOGGING_HTTP_FIELDS='["requestUrl","status"]'`. Allow only required members, particularly when URL query parameters may contain sensitive information.

### Docker and Containerd Sock File Configuration {#sock-config}

If the sock path of Docker or Containerd is not the default, you need to specify the sock file path. According to different deployment methods of DataKit, the methods are different. Take Containerd as an example:

=== "Host deployment"

    Modify the `containerd_address` configuration entry of container.conf to set it to the corresponding sock path.

=== "Kubernetes"

    Change *datakit.yaml*, mount the directory that contains the socket into DataKit, and configure `ENV_INPUT_CONTAINER_ENDPOINTS`:
    
    ``` yaml hl_lines="3 4 7 8 13 14"
    # add envs
    - env:
      - name: ENV_INPUT_CONTAINER_ENDPOINTS
        value: '["unix:///path/to/new/containerd/containerd.sock"]'
    
    # mount the directory that contains the socket
      - mountPath: /path/to/new/containerd
        name: containerd-run
        readOnly: true
    
    # modify volumes
    volumes:
    - hostPath:
        path: /path/to/new/containerd
        type: Directory
      name: containerd-run
    ```

    Prefer mounting the directory that contains the socket. Avoid `subPath` or mounting only the socket file. A container runtime may delete and recreate its socket during restart. A directory mount exposes the new file to DataKit, while a single-file mount may continue to reference the stale file.
---
<!-- markdownlint-enable MD046 -->

Environment Variables `ENV_INPUT_CONTAINER_ENDPOINTS` is added to the existing endpoints configuration, and the actual endpoints configuration may have many items. The collector will remove duplicates and connect and collect them one by one.

The default endpoints configuration is:

```yaml
  endpoints = [
    "unix:///var/run/docker.sock",
    "unix:///var/run/containerd/containerd.sock",
    "unix:///var/run/crio/crio.sock",
  ] 
```

Using Environment Variables `ENV_INPUT_CONTAINER_ENDPOINTS` is`["unix:///path/to/new//run/containerd.sock"]`,The final endpoints configuration is as follows:

```yaml
  endpoints = [
    "unix:///var/run/docker.sock",
    "unix:///var/run/containerd/containerd.sock",
    "unix:///var/run/crio/crio.sock",
    "unix:///path/to/new//run/containerd.sock",
  ] 
```

The collector will connect and collect these containers during runtime. If the sock file does not exist, an error log will be output when the first connection fails, which does not affect subsequent collection.

### Node Failure Recovery {#runtime-recovery}

When DataKit runs as a DaemonSet, it accesses the container runtime on each node to discover containers and manage log collection tasks. A node, containerd, or kubelet failure can interrupt container discovery and log collection. In exceptional cases, the DataKit process remains running after node recovery while container collection does not recover.

DataKit provides the following safeguards and recovery behavior:

- If the container runtime is not ready when DataKit starts, DataKit keeps retrying. It also rebuilds the connection after runtime communication failures. Once the dependency recovers, container discovery and log collection resume without restarting DataKit.
- The independent `/v1/health` endpoint reports component health without relying on Prometheus metrics or log keywords.
- DataKit continues self-recovery after a container runtime connection failure and does not restart immediately. Health fails after recovery keeps failing for two minutes or no state is reported for ten minutes. By default, the DaemonSet liveness probe checks every 15 seconds and restarts DataKit after four consecutive failures.
- `/v1/ping` only confirms that the main process is running and does not prove that container log collection is healthy.

Use the current stable release and validate node restart, containerd restart, and kubelet restart scenarios after upgrading. Ensure the runtime endpoint matches the DaemonSet directory mount. If the issue recurs, preserve a Bug Report before the Pod restarts and collect the node runtime logs and failure time range.

### Prometheus Exporter Metrics Collection {#k8s-prom-exporter}

<!-- markdownlint-disable MD024 -->
If the Pod/container has exposed Prometheus metrics, there are two ways to collect them, see [here](kubernetes-prom.md).


### Log Collection {#logging-config}

See [here](container-log.md) for the relevant configuration of log collection.

---

## Metric {#metric}

For all of the following data collections, a global tag named `host` is appended by default (the tag value is the host name of the DataKit), or other tags can be specified in the configuration by `[inputs.container.tags]`:

```toml
 [inputs.container.tags]
  # some_tag = "some_value"
  # more_tag = "some_other_value"
  # ...
```


{{ range $i, $m := .Measurements }}

{{if eq $m.Type "metric"}}

### `{{$m.Name}}`

{{$m.Desc}}

{{$m.MarkdownTable}}{{end}}

{{ end }}

## Object {#object}

{{ range $i, $m := .Measurements }}

{{if eq $m.Type "object"}}

### `{{$m.Name}}`

{{$m.Desc}}

{{$m.MarkdownTable}}
{{end}}

{{ end }}

## Logs {#logging}

Kubernetes Event collection automatically recovers from WATCH disconnects and expired resource versions. Startup and Leader changes replay retained events whose last occurrence was within the preceding 10 seconds, which may produce duplicates; live WATCH events are not time-filtered. Handoff gaps longer than 10 seconds, deleted events and overwritten intermediate versions may leave unrecoverable gaps. DataKit logs the replay window and event statistics.

{{ range $i, $m := .Measurements }}

{{if eq $m.Type "logging"}}

### `{{$m.Name}}`

{{$m.Desc}}

{{$m.MarkdownTable}}{{end}}

{{ end }}

## Change Events {#keyevent}

{{ range $i, $m := .Measurements }}

{{if eq $m.Type "keyevent"}}

### `{{$m.Name}}`

{{$m.Desc}}

{{$m.MarkdownTable}}{{end}}

{{ end }}
<!-- markdownlint-enable MD024 -->

## Link Dataway Sink Function {#link-dataway-sink}

Dataway Sink [see documentation](../deployment/dataway-sink.md).

All collected Kubernetes resources will have a Label that matches the CustomerKey. For example, if the CustomerKey is `name`, DaemonSets, Deployments, Pods, and other resources will search for `name` in their own current Labels and add it to tags.

Containers will add Customer Labels of the Pods they belong to.

## FAQ {#faq}

### Filtering Metrics Collection by Pod Namespace {#config-metric-on-pod-namespace}

When Kubernetes Pod metrics collection is enabled (`enable_pod_metric = true`), DataKit will collect metrics data for all Pods in the cluster. Since this can result in a large volume of data, you can filter the metrics collection by the Pod's `namespace` field to only collect metrics from Pods in specific namespaces.

You can control which Pods are included or excluded from metrics collection by configuring `pod_include_metric` and `pod_exclude_metric`.

<!-- markdownlint-disable md046 -->
=== "Host Installation"

    ``` toml
      ## Collect metrics for Pods whose namespace matches `datakit`
      pod_include_metric = ["namespace:datakit"]
    
      ## Exclude all Pods with namespace `kodo`
      pod_exclude_metric = ["namespace:kodo"]
    ```
    
    - Both `include` and `exclude` settings must start with a field name, formatted as a [glob pattern](https://en.wikipedia.org/wiki/glob_(programming)): `"<field name>:<glob rule>"`.
    - Currently, only the `namespace` field is supported for filtering, e.g., `namespace:datakit-ns`.
    
    If both `include` and `exclude` are configured, the Pod must meet the following conditions:
    
    - It must satisfy the `include` rule
    - It must not satisfy the `exclude` rule
    
    For example, the following configuration will filter out all Pods:
    
    ```toml
      ## Collect only Pods in `namespace:datakit` and exclude all namespaces
      pod_include_metric = ["namespace:datakit"]
      pod_exclude_metric = ["namespace:*"]
    ```

=== "Kubernetes"

    In a Kubernetes environment, you can configure the following environment variables:
    
    - `ENV_INPUT_CONTAINER_POD_INCLUDE_METRIC`
    - `ENV_INPUT_CONTAINER_POD_EXCLUDE_METRIC`
    
    For example, if you want to collect metrics only for Pods in the `kube-system` namespace, you can set the `ENV_INPUT_CONTAINER_POD_INCLUDE_METRIC` environment variable as shown below:
    
    ```yaml
      - env:
          - name: ENV_INPUT_CONTAINER_POD_INCLUDE_METRIC
            value: namespace:kube-system  # Specify the namespace to collect metrics from
    ```
    
    By using this method, you can flexibly control the range of Pods from which DataKit collects metrics, reducing the collection of unnecessary data and optimizing system performance and resource usage.

<!-- markdownlint-disable MD013 -->
### Kubernetes RBAC Permissions {#rbac-nodes-stats}
<!-- markdownlint-enable MD013 -->

<div id="rbac-pv-pvc"></div>

The default installation YAML already includes the permissions required for NODE_LOCAL mode and PV/PVC object collection. When using an older or custom YAML, ensure that DataKit's ClusterRole includes the following rules:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: datakit
rules:
- apiGroups: [""]
  resources: ["nodes", "nodes/stats", "persistentvolumes", "persistentvolumeclaims"]
  verbs: ["get", "list", "watch"]
```

The `ENV_INPUT_CONTAINER_ENABLE_K8S_NODE_LOCAL` mode is recommended only for DaemonSet deployments. It requires access to kubelet and `hostNetwork: true`.

### Kubernetes Object YAML Field Filtering {#yaml-filter-fields}

The `yaml` field in object data contains a simplified resource configuration. It omits `status`, system-generated metadata, and some platform management annotations, so it is not a complete copy of the original YAML.

<!-- markdownlint-disable MD013 -->
### Kubernetes YAML Sensitive Field Mask {#yaml-secret}
<!-- markdownlint-enable MD013 -->

DataKit collects yaml configurations for resources such as Kubernetes Pod or Service and stores them in the `yaml` field of the object data. If the yaml contains sensitive data (such as passwords), DataKit does not support manually configuring and shielding sensitive fields for the time being. It is recommended to use Kubernetes' official practice, that is, to use ConfigMap or Secret to hide sensitive fields.

For example, you now need to add a password to the env, which would normally be like this:

```yaml
    containers:
    - name: mycontainer
      image: redis
      env:
        - name: SECRET_PASSWORD
    value: password123
```

When orchestrating yaml configuration, passwords will be stored in clear text, which is very unsafe. You can use Kubernetes Secret to implement hiding as follows:

Create a Secret：

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: mysecret
type: Opaque
data:
  username: username123
  password: password123
```

Execute:

```shell
kubectl apply -f mysecret.yaml
```

Using Secret in env:

```yaml
    containers:
    - name: mycontainer
      image: redis
      env:
        - name: SECRET_PASSWORD
    valueFrom:
          secretKeyRef:
            name: mysecret
            key: password
            optional: false
```

See [doc](https://kubernetes.io/zh-cn/docs/concepts/configuration/secret/#using-secrets-as-environment-variables){:target="_blank"}.

## More Readings {#more-reading}

- [eBPF Collector: Support flow collection in container environment](ebpf.md)
- [Proper use of regular expressions to configure](../datakit/datakit-input-conf.md#debug-regex)
- [Several configurations of DataKit under Kubernetes](../datakit/k8s-config-how-to.md)
