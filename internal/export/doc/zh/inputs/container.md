---
title: 'Kubernetes'
summary: '采集 Container 和 Kubernetes 的指标、对象和日志数据'
__int_icon:    'icon/kubernetes/'  
tagsGroup: '基础设施'
tags:
  - '容器'
  - 'Kubernetes'
  - '基础设施'
  - '指标'
  - '日志'
dashboard:
  - desc: 'Kubernetes Cluster Overview 监控视图'
    path: 'dashboard/zh/kubernetes'
  - desc: 'Kubernetes Nodes Overview 监控视图'
    path: 'dashboard/zh/kubernetes_nodes_overview'
  - desc: 'Kubernetes Services 监控视图'
    path: 'dashboard/zh/kubernetes_services'
  - desc: 'Kubernetes Deployments 监控视图'
    path: 'dashboard/zh/kubernetes_deployment'
  - desc: 'Kubernetes DaemonSets 监控视图'
    path: 'dashboard/zh/kubernetes_daemonset'
  - desc: 'Kubernetes StatefulSets 监控视图'
    path: 'dashboard/zh/kubernetes_statefulset'
  - desc: 'Kubernetes Pods Overview 监控视图'
    path: 'dashboard/zh/kubernetes_pods_overview'
  - desc: 'Kubernetes Pods Detail 监控视图'
    path: 'dashboard/zh/kubernetes_pod_detail'
  - desc: 'Kubernetes Events 监控视图'
    path: 'dashboard/zh/kubernetes_events'
 
monitor:
  - desc: 'Kubernetes'
    path: 'monitor/zh/kubernetes'
---



{{.AvailableArchs}}

---

采集 Container 和 Kubernetes 的指标、对象和日志数据，上报到<<<custom_key.brand_name>>>。

## 采集器配置 {#config}

### 前置条件 {#requrements}

- 目前 container 支持 Docker、Containerd、CRI-O 容器运行时
    - 版本要求：Docker v17.04 及以上版本，Containerd v1.5.1 及以上，CRI-O 1.20.1 及以上
- 采集 Kubernetes 数据需要 DataKit 以 [DaemonSet 方式部署](../datakit/datakit-daemonset-deploy.md)。

<!-- markdownlint-disable MD046 -->
???+ info

    - 容器采集支持 Docker 和 Containerd 两种运行时[:octicons-tag-24: Version-1.5.7](../datakit/changelog.md#cl-1.5.7)，且默认都开启采集。

=== "主机安装"

    如果是纯 Docker 或 Containerd 环境，那么 DataKit 只能安装在宿主机上。
    
    进入 DataKit 安装目录下的 *conf.d/samples* 目录，复制 *{{.InputName}}.conf.sample* 并命名为 *{{.InputName}}.conf*。示例如下：
    
    ``` toml
    {{ CodeBlock .InputSample 4 }}
    ```

=== "Kubernetes"

    可通过 [ConfigMap 方式注入采集器配置](../datakit/datakit-daemonset-deploy.md#configmap-setting) 或 [配置 ENV_DATAKIT_INPUTS](../datakit/datakit-daemonset-deploy.md#env-setting) 开启采集器。

    也支持以环境变量的方式修改配置参数（需要在 ENV_DEFAULT_ENABLED_INPUTS 中加为默认采集器）：

{{ CodeBlock .InputENVSampleZh 4 }}

    环境变量额外说明：
    
    - ENV_INPUT_CONTAINER_TAGS：如果配置文件（*container.conf*）中有同名 tag，将会被这里的配置覆盖掉。
    
    - ENV_INPUT_CONTAINER_LOGGING_EXTRA_SOURCE_MAP：指定替换 source，参数格式是「正则表达式=new_source」，当某个 source 能够匹配正则表达式，则这个 source 会被 new_source 替换。如果能够替换成功，则不再使用 `annotations/labels` 中配置的 source（[:octicons-tag-24: Version-1.4.7](../datakit/changelog.md#cl-1.4.7)）。如果要做到精确匹配，需要使用 `^` 和 `$` 将内容括起来。比如正则表达式写成 `datakit`，不仅可以匹配 `datakit` 字样，还能匹配到 `datakit123`；写成 `^datakit$` 则只能匹配到的 `datakit`。
    
    - ENV_INPUT_CONTAINER_LOGGING_SOURCE_MULTILINE_MAP_JSON：用来指定 source 到多行配置的映射，如果某个日志没有配置 `multiline_match`，就会根据它的 source 来此处查找和使用对应的 `multiline_match`。因为 `multiline_match` 值是正则表达式较为复杂，所以 value 格式是 JSON 字符串，可以使用 [json.cn](https://www.json.cn/){:target="_blank"} 辅助编写并压缩成一行。

???+ note

    - 对象数据默认采集间隔是 5 分钟，指标数据默认采集间隔是 60 秒。
    - 采集到的日志，单行（包括经过 `multiline_match` 处理后）最大长度默认为 800KB 左右，超出部分会被分割成多条日志

### GKE Autopilot Cloud API 模式 {#gke-autopilot-cloud-api}

DataKit 2.3.0 及以上版本支持通过 Cloud Monitoring 采集容器指标、对象，通过 Cloud Logging 采集 Pod stdout/stderr。使用 Deployment 部署，配置 Workload Identity 和 API 权限，步骤见 [GKE Autopilot 部署](../datakit/gcp-gke-autopilot.md#cloud-api)。Google API 数据存在延迟，此模式不读取容器内文件日志。

本节的节点容量占比、可选日志元数据和 Pod 日志配置缓存从 DataKit 2.18.0 开始提供。

容器容量取对应 Node 的 `status.capacity`，Kubernetes ServiceAccount 需要 `get nodes` 权限：

| 字段 | 口径 |
| --- | --- |
| `cpu_numbers` | 节点逻辑 CPU 数 |
| `cpu_usage_base100` | 容器 CPU 占节点比例；400m / 8 核 = 5% |
| `mem_capacity` | 节点内存容量，单位 bytes |
| `mem_used_percent` | 容器内存占节点比例；1 GiB / 32 GiB = 3.125% |

这里使用节点总容量，不使用 Allocatable、request 或 limit。内存用量沿用 Google `non-evictable`，与 Partner 模式的 working set 不保证等价。容量或用量缺失时省略相应字段及比例，真实零用量保留 0。来源仍为 `container_runtime=cloud_monitoring`。

节点容量成功查询后缓存 5 分钟；查询失败缓存 30 秒，过期后重新查询。

#### 日志采集注意事项 {#gcp-log-polling}

采集失败会自动重试，异常超大日志会报错并影响该轮采集，需要检查源日志。Google API 延迟和配额可能影响日志到达时间。

重启或重试可能产生重复日志。去重状态保存在 `gcp_cloud_logging_state_file`，保留该文件可减少重启后的重复，但不能保证完全消除重复。`gcp_cloud_logging_lookback` 控制启动补采范围，`gcp_cloud_logging_overlap` 控制迟到日志的补采范围，默认均为 2 分钟；超出范围的日志可能漏采。

#### Pod 日志配置 {#gcp-log-pod-config-cache}

支持 Pod 通用 `datakit/logs` 和容器专属 `datakit/<container-name>.logs` Annotation，后者优先。Cloud API 先应用 image/namespace 日志过滤，不使用容器 ENV 或 ClusterLoggingConfig。Pod 删除或 API 暂时失败后，未过期的已知 source、service、Pipeline、存储索引、标签及禁用配置继续用于尾部日志；成功查询发现 Annotation 删除后恢复默认配置。

缓存仅在运行时临时保留已知配置，查询失败不会延长有效期。同名 Pod 重建前的日志不套用新配置。重启、缓存过期或配置不可用时回退默认路由，不能保证执行原 Annotation 的 Pipeline。

#### 可选日志元数据 {#gcp-log-metadata}

外层元数据默认不转发。在已有 `[[inputs.container]]` 中开启，并按需选择 labels 和 HTTP 成员：

```toml
  gcp_cloud_logging_metadata_enabled = true
  gcp_cloud_logging_label_keys = ["app", "team"]
  gcp_cloud_logging_http_fields = ["requestMethod", "requestUrl", "status", "latency"]
```

| Google 属性 | DataKit 字段 | 类型 |
| --- | --- | --- |
| `trace` / `spanId` | `gcp_trace` / `gcp_span_id` | string，保留原值 |
| `traceSampled` | `gcp_trace_sampled` | bool，保留显式 false |
| 顶层 `labels` 白名单项 | `gcp_log_labels` | JSON string |
| `httpRequest` 白名单成员 | `gcp_http_request` | JSON string |

两个白名单精确匹配、区分大小写，默认空列表不转发。HTTP 成员见 [Google HttpRequest](https://cloud.google.com/logging/docs/reference/v2/rest/v2/LogEntry#HttpRequest){:target="_blank"}。这些字段可交给 Pipeline 处理，不会自动创建 Span 或关联 Trace。

默认单项 4 KiB、每条日志新增元数据共 16 KiB，可用 `gcp_cloud_logging_metadata_max_item_bytes` 和 `gcp_cloud_logging_metadata_max_total_bytes` 调整。类型错误、超限或同名冲突时省略对应项，保留正文，在 `gcp_metadata_omitted` 中记录原因，不包含原始值。

以上选项均支持对应的 `ENV_INPUT_CONTAINER_` 加大写配置名环境变量；列表使用 JSON 数组，例如 `ENV_INPUT_CONTAINER_GCP_CLOUD_LOGGING_HTTP_FIELDS='["requestUrl","status"]'`。仅放行确实需要的成员，尤其注意 URL 查询参数中可能含有敏感信息。

### Docker 和 Containerd sock 文件配置 {#sock-config}

如果 Docker 或 Containerd 的 sock 路径不是默认的，则需要指定一下 sock 文件路径，根据 DataKit 不同部署方式，其方式有所差别，以 Containerd 为例：

=== "主机部署"

    修改 container.conf 的 `endpoints` 配置项，将其设置为对应的 sock 路径。

=== "Kubernetes"

    更改 *datakit.yaml*，将 sock 所在目录 mount 到 DataKit 中，同时配置环境变量 `ENV_INPUT_CONTAINER_ENDPOINTS`：

    ``` yaml hl_lines="3 4 7 8 13 14"
    # 添加 env
    - env:
      - name: ENV_INPUT_CONTAINER_ENDPOINTS
        value: '["unix:///path/to/new/containerd/containerd.sock"]'
    
    # 挂载 sock 所在目录
      - mountPath: /path/to/new/containerd
        name: containerd-run
        readOnly: true
    
    # 修改 volumes
    volumes:
    - hostPath:
        path: /path/to/new/containerd
        type: Directory
      name: containerd-run
    ```

    应优先挂载 sock 所在目录，不建议使用 `subPath` 或只挂载 sock 文件。容器运行时重启时可能删除并重新创建 sock 文件；目录挂载可以让 DataKit 看到新文件，单文件挂载则可能仍指向已经失效的旧文件。
<!-- markdownlint-enable MD046 -->

环境变量 `ENV_INPUT_CONTAINER_ENDPOINTS` 是追加到现有的 endpoints 配置，最终实际 endpoints 配置可能有很多项，采集器会去重然后逐一连接、采集。

默认的 endpoints 配置是：

```yaml
  endpoints = [
    "unix:///var/run/docker.sock",
    "unix:///var/run/containerd/containerd.sock",
    "unix:///var/run/crio/crio.sock",
  ] 
```

使用环境变量 `ENV_INPUT_CONTAINER_ENDPOINTS` 为 `["unix:///path/to/new//run/containerd.sock"]`，最终 endpoints 配置如下：

```yaml
  endpoints = [
    "unix:///var/run/docker.sock",
    "unix:///var/run/containerd/containerd.sock",
    "unix:///var/run/crio/crio.sock",
    "unix:///path/to/new//run/containerd.sock",
  ] 
```

采集器会连接和采集这些容器运行时，如果 sock 文件不存在，会在第一次连接失败时输出报错日志，不影响后续采集。

### 节点或容器运行时故障后的恢复 {#runtime-recovery}

DataKit 以 DaemonSet 方式运行时，需要访问节点上的容器运行时以发现容器并管理日志采集任务。节点、containerd 或 kubelet 故障期间，容器发现和日志采集可能中断。极端情况下，节点恢复后 DataKit 主进程仍处于运行状态，但容器采集没有正常恢复。

针对该场景，DataKit 提供以下预防和恢复措施：

- DataKit 启动时容器运行时尚未就绪，会持续重试；运行期间通信失败时会主动重建连接。依赖恢复后，无需重启 DataKit 即可重新发现容器并恢复日志采集任务。
- 通过独立的 `/v1/health` 接口检查组件健康状态，不依赖 Prometheus 指标或日志关键字。
- 容器运行时连接失败时会继续自愈，不会立即重启 DataKit。连续恢复失败 2 分钟，或 10 分钟没有状态更新后，健康检查失败。DaemonSet liveness probe 默认每 15 秒检查一次，连续失败 4 次后自动重启 DataKit。
- `/v1/ping` 只能说明主进程存活，不能代表容器日志采集链路正常。

建议使用当前稳定版本，并在升级后分别验证节点重启、containerd 重启和 kubelet 重启三类恢复场景。同时确保容器运行时 endpoint 与 DaemonSet 目录挂载一致。如果问题仍然出现，应在 Pod 自动重启前保留 Bug Report，并同时收集节点容器运行时日志和故障时间范围。

### Prometheus Exporter 指标采集 {#k8s-prom-exporter}

<!-- markdownlint-disable MD024 -->
如果 Pod/容器有暴露 Prometheus 指标，有两种方式可以采集，参见[这里](kubernetes-prom.md)


### 日志采集 {#logging-config}

日志采集的相关配置详见[此处](container-log.md)。

---

## 指标 {#metric}

以下所有数据采集，默认会追加名为 `host` 的全局 tag（tag 值为 DataKit 所在主机名），也可以在配置中通过 `[inputs.{{.InputName}}.tags]` 指定其它标签：

```toml
 [inputs.{{.InputName}}.tags]
  # some_tag = "some_value"
  # more_tag = "some_other_value"
  # ...
```

{{ range $i, $m := .Measurements }}

{{if eq $m.Type "metric"}}

### `{{$m.Name}}`

{{$m.DescZh}}
{{$m.MarkdownTable}}
{{end}}

{{ end }}

## 对象 {#object}

{{ range $i, $o := .Measurements }}

{{if eq $o.Type "object"}}

### `{{$o.Name}}`

{{$o.DescZh}}

{{$o.MarkdownTable}}
{{end}}

{{ end }}

## 日志 {#logging}

Kubernetes Event 采集会在 WATCH 断流或资源版本过期后自动恢复。启动或 Leader 切换时，补采最后发生时间在此前 10 秒内且仍保留的事件，可能重复上报；正常 WATCH 不按时间过滤。切换空窗超过 10 秒、事件已删除或中间版本被覆盖时，可能无法补回。DataKit 日志记录补采窗口及事件统计。

{{ range $i, $l := .Measurements }}

{{if eq $l.Type "logging"}}

### `{{$l.Name}}`

{{$l.DescZh}}

{{$l.MarkdownTable}}
{{end}}

{{ end }}

## 变更事件 {#keyevent}

{{ range $i, $o := .Measurements }}

{{if eq $o.Type "keyevent"}}

### `{{$o.Name}}`

{{$o.DescZh}}

{{$o.MarkdownTable}}
{{end}}

{{ end }}
<!-- markdownlint-enable MD024 -->

## 联动 Dataway Sink 功能 {#link-dataway-sink}

Dataway Sink [详见文档](../deployment/dataway-sink.md)。

所有的 Kubernetes 资源采集，都会添加与 CustomerKey 匹配的 Label。例如 CustomerKey 是 `name`，DaemonSet、Deployment、Pod 等资源，会在自己当前的 Labels 中找到 `name`，并将其添加到 tags。

容器会添加其所属 Pod 的 Customer Labels。


## FAQ {#faq}

### 根据 Pod Namespace 过滤指标采集 {#config-metric-on-pod-namespace}

在启用 Kubernetes Pod 指标采集（`enable_pod_metric = true`）后，DataKit 将采集集群中所有 Pod 的指标数据。由于这可能会生成大量数据，因此可以通过 Pod 的 `namespace` 字段来过滤指标采集，从而仅采集特定命名空间中的 Pod 指标。

通过配置 `pod_include_metric` 和 `pod_exclude_metric`，可以控制哪些命名空间的 Pod 会被包含或排除在指标采集之外。

<!-- markdownlint-disable md046 -->
=== "主机安装"

    ``` toml
      ## 当 Pod 的 namespace 能够匹配 `datakit` 时，采集该 Pod 的指标
      pod_include_metric = ["namespace:datakit"]
    
      ## 忽略所有 namespace 是 `kodo` 的 Pod
      pod_exclude_metric = ["namespace:kodo"]
    ```
    
    - `include` 和 `exclude` 配置项必须以字段名开头，格式为类似于 [glob 通配符](https://en.wikipedia.org/wiki/glob_(programming)) 的表达式：`"<字段名>:<glob 规则>"`。
    - 目前，`namespace` 字段是唯一支持的过滤字段。例如：`namespace:datakit-ns`。
    
    如果同时设置了 `include` 和 `exclude` 配置，Pod 必须满足以下条件：
    
    - 必须满足 `include` 的规则
    - 且不满足 `exclude` 的规则
    
    例如，以下配置会导致所有 Pod 都被过滤掉：
    
    ```toml
      ## 只采集 `namespace:datakit` 的 Pod，排除所有命名空间
      pod_include_metric = ["namespace:datakit"]
      pod_exclude_metric = ["namespace:*"]
    ```

=== "Kubernetes"

    对于 Kubernetes 环境，可以通过以下环境变量来进行配置：
    
    - `ENV_INPUT_CONTAINER_POD_INCLUDE_METRIC`
    - `ENV_INPUT_CONTAINER_POD_EXCLUDE_METRIC`
    
    例如，如果希望只采集 `namespace` 为 `kube-system` 的 Pod 指标，可以设置 `ENV_INPUT_CONTAINER_POD_INCLUDE_METRIC` 环境变量，如下所示：
    
    ```yaml
      - env:
          - name: ENV_INPUT_CONTAINER_POD_INCLUDE_METRIC
            value: namespace:kube-system  # 指定需要采集的命名空间
    ```
    
    通过这种方式，可以灵活地控制 DataKit 采集的 Pod 指标范围，避免采集不需要的数据，从而优化系统性能和资源利用率。

<!-- markdownlint-disable MD013 -->
### Kubernetes 权限检查 {#rbac-nodes-stats}
<!-- markdownlint-enable MD013 -->

<div id="rbac-pv-pvc"></div>

默认安装 YAML 已包含 NODE_LOCAL 模式及 PV/PVC 对象采集所需的权限。使用旧版或自定义 YAML 时，确认 DataKit 的 ClusterRole 中包含以下规则：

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

`ENV_INPUT_CONTAINER_ENABLE_K8S_NODE_LOCAL` 模式只推荐用于 DaemonSet 部署，需要访问 kubelet 并启用 `hostNetwork: true`。

<!-- markdownlint-disable MD013 -->
### Kubernetes 对象 YAML 字段过滤 {#yaml-filter-fields}
<!-- markdownlint-enable MD013 -->

对象数据的 `yaml` 字段保存精简后的资源配置，会省略 `status`、系统生成的元数据和部分平台管理注解，并非原始 YAML 的完整副本。

<!-- markdownlint-disable MD013 -->
### Kubernetes YAML 敏感字段屏蔽 {#yaml-secret}
<!-- markdownlint-enable MD013 -->

DataKit 会采集 Kubernetes Pod 或 Service 等资源的 yaml 配置，并存储到对象数据的 `yaml` 字段中。如果该 yaml 中包含敏感数据（例如密码），DataKit 暂不支持手动配置屏蔽敏感字段，推荐使用 Kubernetes 官方的做法，即使用 ConfigMap 或者 Secret 来隐藏敏感字段。

例如，现在需要在 env 中添加一份密码，正常情况下是这样：

```yaml
    containers:
    - name: mycontainer
      image: redis
      env:
        - name: SECRET_PASSWORD
      value: password123
```

在编排 yaml 配置会将密码明文存储，这是很不安全的。可以使用 Kubernetes Secret 实现隐藏，方法如下：

创建一个 Secret：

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

执行：

```shell
kubectl apply -f mysecret.yaml
```

在 env 中使用 Secret：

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

详见[官方文档](https://kubernetes.io/zh-cn/docs/concepts/configuration/secret/#using-secrets-as-environment-variables){:target="_blank"}。

## 延伸阅读 {#more-reading}

- [eBPF 采集器：支持容器环境下的流量采集](ebpf.md)
- [正确使用正则表达式来配置](../datakit/datakit-input-conf.md#debug-regex)
- [Kubernetes 下 DataKit 的几种配置方式](../datakit/k8s-config-how-to.md)
