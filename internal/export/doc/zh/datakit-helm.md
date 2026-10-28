# Helm 安装

本文介绍如何通过 Helm 在 Kubernetes 中安装、配置和升级 DataKit。自定义配置统一写入 *values.yaml*，由 Chart 生成 Kubernetes 部署资源。

## 安装和配置 {#instal-config}

### 前置条件 {#helm-prerequisites}

- 已安装 Helm 3 及以上版本和 kubectl，并可访问目标 Kubernetes 集群。
- 具有创建 DataKit 工作负载及其所需资源的权限。
- 已准备完整的 DataWay URL（包括 token），或保存该 URL 的 Kubernetes Secret。

本文使用 `datakit` 作为 Helm release 名称和 namespace，命令均在保存 *values.yaml* 的目录中执行。

### 选择版本 {#version-install}

Helm Chart 版本和 DataKit 镜像版本分别控制安装模板与运行程序：

- `--version` 指定 Chart 版本。下面的命令以 `2.14.1` 为例，可替换为需要安装的已发布版本。
- `image.tag` 指定 DataKit 镜像版本。未设置时使用 Chart 的 `appVersion`。只升级 Chart、希望保持镜像版本时，请在 *values.yaml* 中将 `image.tag` 设为当前使用的镜像版本。

```shell
CHART_VERSION=2.14.1
```

### 查看默认配置 {#dowbload-config}

查看所选版本的完整默认配置：

```shell
helm show values datakit \
  --repo https://pubrepo.<<<custom_key.brand_main_domain>>>/chartrepo/datakit \
  --version "$CHART_VERSION"
```

### 准备 values.yaml {#values-configuration}

在当前目录创建 *values.yaml*，填入下一节中选择的一种 DataWay 配置。其余参数按需添加，未填写的参数使用 Chart 默认值，无需复制整份默认配置。

合并本文的配置示例时，将同一层级的参数放在一起。例如，一个文件中只保留一个顶层 `datakit`，其下可以同时配置 `dataway_url` 和 `global_tags`。

### 配置 DataWay {#helm-dataway}

以下三种方式均用于设置容器的 `ENV_DATAWAY` 环境变量，适用于 DaemonSet 和 Deployment。请选择其中一种：

| 配置方式             | `dataway_secret_enabled` | `dataway_secret_create` | 凭证来源                    |
| -------------------- | ------------------------ | ----------------------- | --------------------------- |
| 直接填写 URL（默认） | `false`                  | 不生效                  | Helm values                 |
| 由 Chart 创建 Secret | `true`                   | `true`（默认）          | Helm values                 |
| 引用已有 Secret      | `true`                   | `false`                 | 用户或其他系统维护的 Secret |

#### 直接填写 URL {#literal-dataway}

将示例地址和 token 替换为实际值：

```yaml
datakit:
  dataway_url: "https://openway.<<<custom_key.brand_main_domain>>>?token=<YOUR-TOKEN>"
```

#### 由 Chart 创建 Secret {#create-dataway-secret}

Chart 使用 `dataway_url` 创建 Secret，并让容器从该 Secret 获取 `ENV_DATAWAY`：

```yaml
datakit:
  dataway_url: "https://openway.<<<custom_key.brand_main_domain>>>?token=<YOUR-TOKEN>"
  dataway_secret_enabled: true
  dataway_secret_create: true
  dataway_secret_name: datakit-dataway-secret
  dataway_secret_key: ENV_DATAWAY
```

`dataway_secret_create` 默认值为 `true`，已有 Secret 模式的配置无需修改。此方式仍需在 Helm values 中提供完整 URL；Secret 中的 Base64 编码不等同于加密。凭证不能进入 Helm values 时，请使用下一种方式。

#### 引用已有 Secret {#external-dataway-secret}

Helm Chart **2.14.1 及以上版本**支持引用由用户或其他系统维护的 Secret。Helm values 中只需填写 Secret 的名称和键名，无需提供凭证。此能力由 Chart 提供，无需为此升级 DataKit 镜像。

例如，在 DataKit Pod 所在的 namespace 中准备名为 `datakit-dataway` 的 Secret，其中的 `url` 键保存完整的 DataWay URL（包括 token）。在 *values.yaml* 中配置：

```yaml
datakit:
  dataway_url: ""
  dataway_secret_enabled: true
  dataway_secret_create: false
  dataway_secret_name: datakit-dataway
  dataway_secret_key: url
```

- `dataway_secret_name`：要引用的 Secret 名称，必须与 DataKit Pod 位于同一 namespace。
- `dataway_secret_key`：Secret 中保存完整 URL 的键名，可以是 `url` 或其他名称，不必是 `ENV_DATAWAY`。
- 容器中的环境变量始终为 `ENV_DATAWAY`，不要在 `extraEnvs` 中重复定义。

Chart 只生成引用，不创建或读取该 Secret，也不使用 `dataway_url`。名称和键名必须非空。渲染时不要求 Secret 已存在；启动时若 Secret 或键缺失，Kubernetes 会等待并重试，不会回退到直接配置的 URL。

**更新凭证**：Secret 更新不会改变已运行容器中的环境变量。确认 Secret 已更新后，滚动重启对应工作负载。按实际资源名称和 namespace 调整命令，并选择其中一种：

```shell
# DaemonSet
kubectl rollout restart daemonset/datakit -n datakit

# Deployment
kubectl rollout restart deployment/datakit -n datakit
```

**从 Chart 管理的 Secret 迁移**：先用新名称准备外部 Secret，确认就绪后，再修改 values 并升级。切换后，Helm 升级可能删除原先由 Chart 创建的 Secret；使用新名称可以避免影响新引用。外部 Secret 的生命周期由其管理方负责。

### 执行安装 {#datakit-install}

```shell
helm install datakit datakit \
  --repo https://pubrepo.<<<custom_key.brand_main_domain>>>/chartrepo/datakit \
  --version "$CHART_VERSION" \
  -n datakit --create-namespace \
  -f values.yaml
```

### 检查运行状态 {#helm-status}

```shell
helm list -n datakit
kubectl get daemonset,deployment,pod -n datakit -l app.kubernetes.io/instance=datakit
```

默认使用 DaemonSet 部署。等待工作负载就绪后，可在<<<custom_key.brand_name>>>中检查采集数据。

## 常用配置 {#common-configuration}

以下配置可按需合并到 *values.yaml*，安装前添加，或通过 [Helm 升级](datakit-helm.md#datakit-upgrade)应用到已有部署。

### 限制部署节点 {#helm-scheduling}

通过 *values.yaml* 中的 `nodeSelector` 或 `affinity` 指定 DataKit 的部署节点，适用于 DaemonSet 和 Deployment。两者使用 Kubernetes 原生结构，默认均为 `{}`，不添加调度限制；默认 DaemonSet 仍覆盖所有符合调度条件的节点。

例如，节点已有 `example.com/project=project-a` 标签时，使用以下配置让 DataKit 只部署到这些节点：

```yaml
nodeSelector:
  example.com/project: "project-a"
```

`nodeSelector` 的标签值使用字符串。需要选择多个项目标签值时，可改用节点硬亲和，例如允许 `project-a` 和 `project-a-shared`：

```yaml
affinity:
  nodeAffinity:
    requiredDuringSchedulingIgnoredDuringExecution:
      nodeSelectorTerms:
        - matchExpressions:
            - key: example.com/project
              operator: In
              values:
                - project-a
                - project-a-shared
```

- 同时设置 `nodeSelector` 和节点硬亲和时，两者必须同时满足；没有匹配节点时，不会部署到其他节点。软亲和不能保证这一限制。
- 节点选择只控制部署位置，不会自动缩小集群级采集或访问权限范围。未部署 DataKit 的节点会缺少本地日志和指标采集。
- 多项目独立部署时，使用不同的 Helm release 名称和 namespace，并保持节点范围互不重叠。若设置 `fullnameOverride`，各项目也应使用不同值，避免集群级资源重名。

安装和[升级](datakit-helm.md#datakit-upgrade)时，持续通过 `-f values.yaml` 使用上述配置。

### 启用采集器 {#helm-default-config}

`datakit.default_enabled_inputs` 是逗号分隔的采集器列表。设置该参数会替换整个列表；添加采集器时，应保留所选 Chart 版本中需要继续启用的采集器。

以下示例在默认列表末尾添加 `rum`：

```yaml
datakit:
  default_enabled_inputs: statsd,dk,cpu,disk,diskio,mem,swap,system,hostobject,net,host_processes,container,kubernetesprometheus,rum
```

### 配置采集选举 {#helm-election}

采集选举用于避免多个 DataKit 重复采集共享数据。Chart 的默认配置如下：

```yaml
datakit:
  enabled_election: true
  election_operator_url: ""
```

`election_operator_url` 为空时，由 DataWay/Kodo 协调选举。使用 DataKit Operator 时，将其设为 Operator 的 HTTPS 地址；版本、权限要求和后端选择规则见 [DataKit Operator 选举](election.md#operator-election)。

### 设置全局标签 {#helm-tag}

以下示例保留默认主机标签，并添加 `env=prod`。多个标签使用英文逗号分隔：

```yaml
datakit:
  global_tags: host=__datakit_hostname,host_ip=__datakit_ip,env=prod
```

### 设置环境变量 {#helm-env}

通过 `extraEnvs` 添加环境变量。例如，将 DataKit 自身指标的采集间隔设为 30 秒：

```yaml
extraEnvs:
  - name: ENV_INPUT_DK_INTERVAL
    value: "30s"
```

已有 `extraEnvs` 时，将新条目追加到该列表。DataWay 使用前述专用配置；其他变量参见[容器环境变量](datakit-daemonset-deploy.md#using-k8-env)和相应采集器文档。

### 挂载额外文件 {#helm-extra-volumes}

`extraVolumes` 定义额外的 Pod 卷，`extraVolumeMounts` 将卷挂载到 DataKit 容器；默认均为空，不影响已有挂载。新增卷名和挂载路径不能与已有条目重复，GKE Autopilot Partner 模式不支持这两个参数。

例如，将内部 CA 的 PEM 证书保存到同一 namespace 的 `datakit-internal-ca` Secret，键名为 `internal-ca.crt`，再配置：

```yaml
extraVolumes:
  - name: datakit-internal-ca
    secret:
      secretName: datakit-internal-ca
extraVolumeMounts:
  - name: datakit-internal-ca
    mountPath: /etc/ssl/certs/internal-ca.crt
    subPath: internal-ca.crt
    readOnly: true
```

Secret 由用户维护，Chart 只引用。DataWay 地址需使用 HTTPS，并保持证书校验开启：`tls_insecure=false`，不设置 `ENV_DATAWAY_TLS_INSECURE`（设置为字符串 `false` 也会跳过校验）。DataWay 服务端证书的域名须与访问地址匹配，证书须在有效期内，并提供完整的证书链。使用 `subPath` 挂载时，更新 Secret 后需滚动重建 Pod。

### 挂载采集器配置 {#helm-config}

通过 `dkconfig` 挂载采集器配置文件。`path` 是容器内的文件路径，需位于 */usr/local/datakit/conf.d/* 下；`name` 是文件名称；`value` 是配置内容。

普通 Chart 将主机根目录挂载到容器的 */rootfs*。以下示例采集主机上的 */var/log/syslog*，容器内路径为 */rootfs/var/log/syslog*；请按实际日志文件位置调整：

```yaml
dkconfig:
  - path: "/usr/local/datakit/conf.d/logging.conf"
    name: logging.conf
    value: |-
      [[inputs.logging]]
        logfiles = ["/rootfs/var/log/syslog"]
        source = "syslog"
```

完整采集配置参见[日志采集器](../integrations/logging.md)，也可参考容器中 */usr/local/datakit/conf.d/* 下的对应 sample 文件。

### 挂载 Pipeline {#helm-pipeline}

Pipeline 文件也通过 `dkconfig` 挂载，路径需位于 */usr/local/datakit/pipeline/* 下。以下示例为日志添加 `env` 字段：

```yaml
dkconfig:
  - path: "/usr/local/datakit/pipeline/test.p"
    name: test.p
    value: |-
      add_key(env, "prod")
```

同时挂载采集器配置和 Pipeline 时，将两项放入同一个 `dkconfig` 列表。要让前述日志采集器使用该脚本，在其 `[[inputs.logging]]` 配置中增加 `pipeline = "test.p"`。更多用法参见 [Pipeline 文档](../pipeline/index.md)。

## 升级 {#datakit-upgrade}

保留现有 *values.yaml*，查看目标 Chart 的默认配置并按需调整。若原文件丢失，可导出当前 release 的自定义值：

```shell
helm get values datakit -n datakit -o yaml > values.yaml
```

指定目标 Chart 版本并升级：

```shell
CHART_VERSION=2.14.1
helm upgrade datakit datakit \
  --repo https://pubrepo.<<<custom_key.brand_main_domain>>>/chartrepo/datakit \
  --version "$CHART_VERSION" \
  -n datakit \
  -f values.yaml
```

如需保持 DataKit 镜像版本，在 *values.yaml* 中显式设置 `image.tag`。升级后按[检查运行状态](datakit-helm.md#helm-status)确认部署结果。

## 卸载 {#datakit-uninstall}

```shell
helm uninstall datakit -n datakit
```

卸载会删除该 release 管理的资源，包括由 Chart 创建的 DataWay Secret。仅被 Chart 引用、由外部独立管理的 Secret 不会随此 release 删除。

## 特殊环境部署 {#special-environments}

### GKE Autopilot {#gke-autopilot}

在 Google Kubernetes Engine 的 Autopilot 集群中部署时，请参见 [GCP GKE Autopilot 部署](gcp-gke-autopilot.md)，按该文档选择采集方式、Chart 和权限配置。

## 常用参数参考 {#config-reference}

下表列出普通 DataKit Chart 的常用参数。完整配置和所选版本的默认值以 `helm show values` 的输出为准，见[查看默认配置](datakit-helm.md#dowbload-config)。

| 参数                             | 默认值                         | 说明                                                       |
| -------------------------------- | ------------------------------ | ---------------------------------------------------------- |
| `datakit.dataway_url`            | 需填写实际地址                 | 完整 DataWay URL；引用已有 Secret 时不使用                 |
| `datakit.dataway_secret_enabled` | `false`                        | 是否从 Secret 获取 `ENV_DATAWAY`                           |
| `datakit.dataway_secret_create`  | `true`                         | Secret 模式下是否由 Chart 创建 Secret，Chart 2.14.1 起支持 |
| `datakit.dataway_secret_name`    | `datakit-dataway-secret`       | Secret 名称                                                |
| `datakit.dataway_secret_key`     | `ENV_DATAWAY`                  | Secret 中保存完整 DataWay URL 的键名                       |
| `datakit.default_enabled_inputs` | 见所选版本的默认配置           | 启用的采集器列表，设置时替换整个列表                       |
| `datakit.global_tags`            | 见所选版本的默认配置           | 全局标签，多个标签以英文逗号分隔                           |
| `datakit.log_level`              | `info`                         | DataKit 日志级别                                           |
| `datakit.http_listen`            | `0.0.0.0:9529`                 | DataKit HTTP 服务监听地址                                  |
| `workload.kind`                  | `DaemonSet`                    | 工作负载类型，也支持 `Deployment`                          |
| `workload.replicas`              | `1`                            | Deployment 的副本数                                        |
| `nodeSelector`                   | `{}`                           | 节点标签选择器，标签值使用字符串                           |
| `affinity`                       | `{}`                           | Kubernetes 原生亲和性配置，严格限制节点时使用硬亲和       |
| `image.tag`                      | 空，使用 Chart 的 `appVersion` | DataKit 镜像版本                                           |
| `extraEnvs`                      | 无额外环境变量                 | 附加环境变量列表                                           |
| `extraVolumes`                   | `[]`                           | 额外的 Pod 卷                                             |
| `extraVolumeMounts`              | `[]`                           | DataKit 容器的额外挂载                                     |
| `dkconfig`                       | `[]`                           | 采集器配置和 Pipeline 文件列表                             |
| `resources`                      | 见所选版本的默认配置           | 容器 CPU 和内存的请求及限制                                |
| `iploc.enable`                   | `false`                        | 是否安装 IP 地理位置库                                     |
| `kubeStateMetricsEnabled`        | `false`                        | 是否部署附带的 `kube-state-metrics`                        |
| `MetricsServerEnabled`           | `false`                        | 是否部署附带的 `metrics-server`                            |

## 故障排查 {#faq}

### DataWay Secret 配置 {#secure-dataway}

Helm 的 Secret 配置见[配置 DataWay](datakit-helm.md#helm-dataway)。使用 Secret 后容器无法启动时，检查 Secret 是否与 Pod 位于同一 namespace，以及名称和键名是否与 values 一致。

使用原生 Kubernetes YAML 安装时，请参见 [通过 Secret 配置 DataWay](datakit-daemonset-deploy.md#env-dataway-secret)。

### 旧版本的 PodSecurityPolicy 问题 {#pod-security-policy}

Kubernetes 1.25 已移除 `PodSecurityPolicy`。升级集群后，如果旧 Helm release 仍保存该资源，例如早期启用的 `kube-state-metrics` 依赖，后续升级可能出现：

```text
no matches for kind "PodSecurityPolicy" in version "policy/v1beta1"
```

#### 备份当前配置 {#get-values}

```shell
helm get values datakit -n datakit -o yaml > values.yaml
helm get manifest datakit -n datakit > release-manifest.yaml
```

上述文件用于检查和恢复配置，不能替代完整的 Helm release 备份。它们可能包含凭证，请按敏感文件保管。

#### 迁移旧 release 记录 {#delete-values}

先选择兼容当前 Kubernetes 版本的 Chart，再按 [Helm 废弃 API 迁移说明](https://helm.sh/docs/topics/kubernetes_apis/#updating-api-versions-of-a-release-manifest){:target="_blank"}备份并迁移集群中保存的 release 记录。不要通过删除 `sh.helm.release.v1.*` Secret 来清空历史，这会使 Helm 丢失对原有 release 的管理信息。

#### 迁移后升级 {#reinstall}

完成迁移后，使用前述[升级命令](datakit-helm.md#datakit-upgrade)部署兼容版本。后续升级 Kubernetes 前，应先检查并更新仍使用废弃 API 的 Chart 和已部署的 release。
