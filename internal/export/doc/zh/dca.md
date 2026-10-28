
# DCA 客户端

[:octicons-beaker-24: Experimental](index.md#experimental)

---

:fontawesome-brands-linux: :fontawesome-brands-apple: :material-kubernetes: :material-docker:

---

DCA（DataKit Control App）是集中管理 DataKit 的 Web 管控系统，采用 B/S 架构和 WebSocket 双向通信协议对 DataKit 进行统一管理，如 DataKit 列表查看、运行信息、配置文件管理、Pipeline 管理等。

DCA 基本网络拓扑结构如下：

```mermaid
flowchart LR;

dca_server(DCA Server);
dca_web(DCA Web);
dk_upgrader1("Upgrade Manager");

dk1(DataKit);

k8s_dk1(DataKit);

brand_name("<<<custom_key.brand_name>>>");

subgraph HOST DataKit
    direction TB;
    dk_upgrader1 --> dk1;         
end

subgraph "Kubernetes DataKit"
 k8s_dk1
end
    
dk1 -..-> |upload data|brand_name;
k8s_dk1 -..-> |upload data|brand_name;

dca_server <---> |websocket| dk_upgrader1 & k8s_dk1
dca_web -- HTTP --- dca_server;

dca_server -.-> |login/auth| brand_name;
```

## DCA web 服务部署 {#dca-web}

DCA web 服务目前仅支持镜像安装，可通过 Docker 或 Kubernetes 来部署 DCA 服务。

<!-- markdownlint-disable MD046 -->
=== "Docker"

    Docker 安装，可参考[文档](https://docs.docker.com/desktop/install/linux-install/){:target="_blank"}。

    - 下载镜像

    运行容器之前，首先通过 `docker pull` 下载 DCA 镜像。

    ```shell
    <<<% if custom_key.brand_key == 'guance' %>>>
    docker pull pubrepo.<<<custom_key.brand_main_domain>>>/tools/dca:{{.DCAVersion}}
    <<<% else %>>>
    docker pull pubrepo.<<<custom_key.brand_main_domain>>>/truewatch/dca:{{.DCAVersion}}
    <<<% endif %>>>
    ```

    - 运行容器

    通过 `docker run` 命令来创建和启动 DCA 容器，容器默认暴露访问端口是 80。

    ```shell
    <<<% if custom_key.brand_key == 'guance' %>>>
    docker run -d --name dca -p 8000:80 pubrepo.<<<custom_key.brand_main_domain>>>/tools/dca
    <<<% else %>>>
    docker run -d --name dca -p 8000:80 pubrepo.<<<custom_key.brand_main_domain>>>/truewatch/dca
    <<<% endif %>>>
    ```

    - 测试

    容器运行成功后， Web 服务地址为 `http://localhost:8000`, WebSocket 服务地址为 `ws://localhost:8000/ws`。

=== "Kubernetes"

    下载 [*dca.yaml*](https://static.<<<custom_key.brand_main_domain>>>/datakit/dca/dca.yaml){:target="_blank"}，并修改文件里面的相应配置，应用 `dca.yaml` 文件到 Kubernetes 集群中。

    ```shell
    kubectl apply -f dca.yaml
    kubectl get pod -n datakit
    ```
<!-- markdownlint-enable MD046 -->

### 环境变量配置 {#envs}

默认情况下，DCA 会采用系统默认的配置，如果需要自定义配置，可以通过注入环境变量方式来进行修改。目前支持以下环境变量：

 | 环境变量名称          | 类型   | 默认值                                                          | 说明                                                                               |
 | ---------:            | ----:  | ---:                                                            | ------                                                                             |
 | `DCA_CONSOLE_API_URL` | string | `https://console-api.<<<custom_key.brand_main_domain>>>`        | <<<custom_key.brand_name>>> console API 地址，参考 [节点地址](dca.md#node-address) |
 | `DCA_CONSOLE_WEB_URL` | string | `https://console.<<<custom_key.brand_main_domain>>>`            | <<<custom_key.brand_name>>>平台地址，参考 [节点地址](dca.md#node-address)          |
 | `DCA_STATIC_BASE_URL` | string | `https://static.<<<custom_key.brand_main_domain>>>`             | 静态文件服务器地址                                                                 |
 | `DCA_CONSOLE_PROXY`   | string | 无                                                              | <<<custom_key.brand_name>>> API 代理，不代理 DataKit 接口                          |
 | `DCA_LOG_LEVEL`       | string | info                                                            | 日志等级，取值为 debug/info/warn/error（小写）                                         |
 | `DCA_LOG_PATH`        | string | 无                                                              | 日志路径，如果需要输出到 stdout，则设置为 `stdout`                                 |
 | `DCA_TLS_ENABLE`      | string | 无                                                              | 是否开启 TLS，设置该值表示开启                                                     |
 | `DCA_TLS_CERT_FILE`   | string | 无                                                              | 证书文件路径，如： `/etc/ssl/certs/server.crt`                                     |
 | `DCA_TLS_KEY_FILE`    | string | 无                                                              | 私钥文件路径，如： `/etc/ssl/certs/server.key`                                     |
 | `DCA_PROM_LISTEN`     | string | `localhost:9090`，指标暴露的请求路由为 `localhost:9090/metrics` | DCA backend 指标暴露地址                                                           |
 | `DCA_UPLOAD_HOST_STATUS` | string | 否                                                              | 是否开启上传主机状态功能，设置该值表示开启                                         |
 | `DCA_UPLOAD_HOST_STATUS_INTERVAL` | string | `30s`                                                              | 上传主机状态的时间间隔，如： `30s`、 `1m`、 `1h`                                     |

示例：

```shell
<<<% if custom_key.brand_key == 'guance' %>>>
docker run -d --name dca -p 8000:80 -e DCA_LOG_PATH=stdout -e DCA_LOG_LEVEL=info pubrepo.<<<custom_key.brand_main_domain>>>/tools/dca
<<<% else %>>>
docker run -d --name dca -p 8000:80 -e DCA_LOG_PATH=stdout -e DCA_LOG_LEVEL=info pubrepo.<<<custom_key.brand_main_domain>>>/truewatch/dca
<<<% endif %>>>
```

### 节点地址 {#node-address}

<<<% if custom_key.brand_key == 'guance' %>>>
| 部署类型  | 节点名       | `DCA_CONSOLE_API_URL`| `DCA_CONSOLE_WEB_URL`|
|-------|-----------|--------------------------------| --------------------------------|
| SaaS 部署 | 中国区 1（杭州）    | `https://console-api.<<<custom_key.brand_main_domain>>>`    | `https://console.<<<custom_key.brand_main_domain>>>` |
| SaaS 部署 | 中国区 2（宁夏）    | `https://aws-console-api.<<<custom_key.brand_main_domain>>>`| `https://aws-console.<<<custom_key.brand_main_domain>>>` |
| SaaS 部署 | 中国区 4（广州）    | `https://cn4-console-api.<<<custom_key.brand_main_domain>>>`| `https://cn4-console.<<<custom_key.brand_main_domain>>>` |
| SaaS 部署 | 中国区 6（香港）    | `https://cn6-console-api.<<<custom_key.brand_main_domain>>>`| `https://cn6-console.<<<custom_key.brand_main_domain>>>` |
| SaaS 部署 | 海外区 1（俄勒冈）  | `https://us1-console-api.<<<custom_key.brand_main_domain>>>`| `https://us1-console.<<<custom_key.brand_main_domain>>>` |
| SaaS 部署 | 欧洲区 1（法兰克福）| `https://eu1-console-api.<<<custom_key.brand_main_domain>>>`| `https://eu1-console.<<<custom_key.brand_main_domain>>>` |
| SaaS 部署 | 亚太区 1（新加坡）  | `https://ap1-console-api.<<<custom_key.brand_main_domain>>>`| `https://ap1-console.<<<custom_key.brand_main_domain>>>` |
| SaaS 部署 | 亚太区 2（新加坡）  | `https://ap2-console-api.<<<custom_key.brand_main_domain>>>`| `https://ap2-console.<<<custom_key.brand_main_domain>>>` |
| 私有部署版 | 私有部署版     |实际部署地址|实际部署地址 |
<<<% else %>>>
| Deploy Type | Node Name           | `DCA_CONSOLE_API_URL`                                        | `DCA_CONSOLE_WEB_URL`                                    |
| -------     | -----------         | --------------------------------                             | --------------------------------                         |
| SaaS 部署   | 美洲区 1（俄勒冈）   | `https://us1-console-api.<<<custom_key.brand_main_domain>>>` | `https://us1-console.<<<custom_key.brand_main_domain>>>` |
| SaaS 部署   | 欧洲区 1（法兰克福） | `https://eu1-console-api.<<<custom_key.brand_main_domain>>>` | `https://eu1-console.<<<custom_key.brand_main_domain>>>` |
| SaaS 部署   | 亚太区 1（新加坡）   | `https://ap1-console-api.<<<custom_key.brand_main_domain>>>` | `https://ap1-console.<<<custom_key.brand_main_domain>>>` |
| SaaS 部署   | 非洲区 1（南非）     | `https://za1-console-api.<<<custom_key.brand_main_domain>>>` | `https://za1-console.<<<custom_key.brand_main_domain>>>` |
| SaaS 部署   | 印尼区 1（雅加达）   | `https://id1-console-api.<<<custom_key.brand_main_domain>>>` | `https://id1-console.<<<custom_key.brand_main_domain>>>` |
<<<% endif %>>>

## DataKit 客户端配置 {#config}

<!-- markdownlint-disable MD046 -->
???+ note

    不同版本的 DataKit 接口可能存在差异，为了更好地使用 DCA，建议升级 DataKit 为最新版本。


=== "主机安装时启用 DCA 功能"

    > **DataKit 1.x 安装说明**：本节命令默认安装 DataKit `2.x`，因此安装脚本使用 `/datakit-v2/` 路径。如需安装 DataKit `1.x`，请将 URL 中的 `/datakit-v2/` 替换为 `/datakit/`。URL 中的静态资源域名会按当前文档品牌渲染。

    在安装命令前添加以下环境变量：
    
    - `DK_DCA_ENABLE` 

      是否开启，开启设置为 `on`

    - `DK_DCA_WEBSOCKET_SERVER` 
    
      配置 DCA web 服务的 WebSocket 地址 ([:octicons-tag-24: Version-1.64.0](changelog.md#cl-1.64.0))，即 `ws://<dca_server_address>/ws`
    
    示例：
    
    ```shell
    DK_DCA_ENABLE=on DK_DCA_WEBSOCKET_SERVER="ws://<DCA_SERVER_ADDRESS>/ws" DK_DATAWAY=https://openway.<<<custom_key.brand_main_domain>>>?token=<TOKEN> bash -c "$(curl -L https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/install.sh)"
    ```

    安装成功后，DataKit 将自动连接 DCA 服务。

=== "Kubernetes"

    可通过 [设置 DCA 相关环境变量](../datakit/datakit-daemonset-deploy.md#env-dca) 来开启 DCA 功能。

=== "*datakit.conf*"

    修改配置文件 *datakit.conf*:
    
    ```toml
    [dca]
        # 开启
        enable = true

        # DCA 服务地址
        websocket_server = "ws://<dca_server_address>/ws"

    ```

    配置好后，[重启 DataKit](datakit-service-how-to.md#manage-service) 即可。

---


<!-- markdownlint-enable MD046 -->

## DCA 功能使用 {#dca-manage}

### 登录 DCA {#login}

DCA 开启和安装以后，您可在浏览器输入 DCA web 服务地址进行访问。首次访问时，页面将导向一个登录跳转中转页面。点击页面下方「立即前往」按钮后，您将被引导至<<<custom_key.brand_name>>>平台。接下来，按照页面上的说明指引，配置 DCA 的地址。一旦配置完成，您便能够直接通过<<<custom_key.brand_name>>>平台实现无需登录即可访问 DCA 平台的功能。

### 查看 DataKit 列表 {#datakit-list}

登录到 DCA 后，可在左上角选择工作空间管理其对应 DataKit 及采集器，支持通过搜索关键字快速筛选需要查看和管理的主机名称。

主机列表支持按主机名、最后更新时间、注册顺序进行升序或降序排列，默认按注册记录 ID 升序。排序应用于全部搜索和筛选结果，再按页返回；相同排序值以注册记录 ID 确定先后。切换排序会回到第一页并清空批量选择，手动刷新和自动刷新保留当前页与排序方式。

通过 DCA 远程管理的主机分成三种状态：

- running：说明数据上报正常，可通过 DCA 查看 DataKit 的运行情况和配置采集器；
- offline：说明 DataKit 离线状态。
- stopped: DataKit 处于停止状态。
- upgrading： DataKit 处于升级状态。
- restarting： DataKit 处于重启状态。

默认情况下，只能查看当前工作空间里的 DataKit 相关信息，如果需要对 DataKit 进行管理，如 DataKit 升级、采集器、Pipeline 的 新建、删除、修改等，则需要赋予当前帐号**DCA 配置管理**权限，具体设置可参考[角色管理](../management/role-management.md)。

### 查看 DataKit 运行情况 {#view-runtime}

登录到 DCA 后，选择工作空间，即可查看该工作空间下所有已经安装 DataKit 的主机名和 IP 信息。点击 DataKit 主机，即可远程连接到 DataKit ，查看该主机上 DataKit 的运行情况，包括版本、运行时间、发布日期、采集器运行情况等，以及可以对 DataKit 进行重新加载操作。

### 采集器配置管理 {#view-inputs-conf}

远程连接到 DataKit 以后，点击「采集器配置」，即可查看已经配置的采集器列表和 Sample 列表（当前 DataKit 支持配置的所有 Sample 文件）。

- 已配置列表：可查看，编辑和删除其下所有的 conf 文件。
- Sample 列表：可查看和编辑其下所有的 sample 文件。
- 帮助：可查看对应的采集器帮助文档

#### SNMP Profile 管理 {#snmp-profiles}

在「采集器配置」中点击「SNMP Profiles」，可查看内置 Profile，并新建、导入、编辑、校验或删除原生 SNMP `.yaml` Profile。修改操作需要 **DCA 配置管理**权限；容器模式仅支持查看。

- 内置文件位于 `conf.d/snmp/profiles/`，在 DCA 中只读，可通过「复制为自定义」创建副本。
- 自定义文件保存到 `conf.d/snmp/extra_profiles/`。同名自定义文件优先于内置文件加载；删除自定义覆盖文件并重新加载后，会恢复使用内置内容。
- 文件名以字母、数字或下划线开头，仅支持英文字母、数字、下划线、短横线和点，必须以 `.yaml` 结尾，最多 128 个字符；文件内容不得超过 1 MiB。以下划线开头的文件作为继承模板。
- 保存时会校验 YAML、继承关系和指标定义。文件被其他用户修改后，需要刷新并重新编辑，不能直接覆盖；仍被引用且无内置替代的模板不能删除。
- 保存仅写入文件，不会自动生效。保存后，点击「重新加载 DataKit」使配置生效。此操作会重新加载该主机全部采集器，采集会短暂中断；请通过运行状态和日志确认 SNMP 采集结果。

使用 SNMP Profile 管理功能，请将 DCA 更新至 `0.3.0` 或更高版本，并配套更新受管主机上的 DataKit 和 `dk_upgrader`。若页面提示当前版本不支持文件管理或重新加载，请更新相应组件后重试。

当前仅支持原生 SNMP Profile，不包含 Zabbix 或 Prometheus 格式的 Profile。Profile 编写方式参考 [SNMP 采集器](inputs/snmp.md#profile-add)。

### Pipelines 管理 {#view-pipeline}

远程连接到 DataKit 以后，点击「Pipelines」，即可查看，编辑和测试 DataKit 默认自带的 Pipeline 文件。关于 Pipeline 可参考文档 [文本数据处理](../pipeline/use-pipeline/index.md) 。

### 查看黑名单 {#view-filters}

远程连接到 DataKit 以后，点击「黑名单」，即可查看在<<<custom_key.brand_name>>>工作配置的黑名单，如下图所示 `source = default and (status in [unknown])` 即为配置的黑名单条件。

注意：通过<<<custom_key.brand_name>>>创建的黑名单文件统一保存在路径：`/usr/local/datakit/data/.pull` 。

### 查看日志 {#view-log}

远程连接到 DataKit 以后，点击「日志」，即可实时查看 DataKit 的日志，并且可以导出相应的日志到本地。

日志源分为「DataKit 运行日志」和「HTTP 访问日志」。首次打开读取最近 1,000 行，点击「加载更早日志」可每次向前读取最多 1,000 行。日志文件变化后，可能需要重新加载；历史日志查询需配套升级 DCA 和 DataKit。

关键词搜索仅覆盖已加载内容。展示缓存与暂停缓冲区分别默认保留 10,000 行，可选择 5,000 / 10,000 / 50,000 行，每个缓冲区同时受 20 MiB（UTF-8 文本）限制；超过上限时显示淘汰计数。加载历史时优先保留较早内容，可能淘汰较新的缓存行。

默认开启自动换行，关闭后可横向查看长行。筛选命中时会保留同条日志的异常堆栈，点击行号可查看缓存中的前后文。

向上阅读时自动停止跟随，并缓冲新增日志；点击「回到最新」恢复展示。暂停展示期间日志连接继续接收数据。普通断线会有限次自动重试并保留已有内容；重连重新读取文件尾部，可能出现重复或缺口。登录失效时重新登录后继续。

支持自动换行、字号调整、专注查看、复制单行/前后文，以及导出当前筛选结果。具有管理权限的账号还可下载日志文件。清空显示只清除浏览器缓存，不会删除主机上的日志文件。输出到 stdout 的日志暂不支持文件查看。

## 更新日志 {#change-log}

### 0.3.0(2026/10/28) {#cl-0.3.0}

- 重构主机管理页面，支持采集器和标签组合筛选、全局排序、分页、版本展示及批量操作；修复多值正则匹配和无效正则提示。
- 单台和批量升级、重启在提交后继续核验主机状态及版本或启动时间，区分已提交、已验证和超时待确认状态。
- 新增 SNMP Profile 管理，支持新建、导入、编辑、校验、复制和删除自定义文件，内置文件只读；支持能力检测及重载生效提示。
- 统一配置、Pipeline 和 Profile 编辑体验，完善快捷键、查找替换、样本测试及未保存内容保护，修复 Pipeline 测试错误提示。
- 优化日志历史分页、自动换行、筛选和导出，补充路径 Token 脱敏；修复登录恢复后空间及账号信息不刷新、部分控件和运行时间未随语言切换的问题。

### 0.1.9(2026/08/19) {#cl-0.1.9}

- DataKit 列表可分别识别 v1 和 v2 的最新版本，避免跨主版本误判升级状态。

### 0.1.8(2026/08/12) {#cl-0.1.8}

- 优化 DataKit 列表搜索防抖，避免连续输入时重复发起查询以及取消请求导致的错误提示。
- 优化 DCA WebSocket 连接和监听器生命周期，提升连接切换及异常断开场景下的稳定性。

### 0.1.7(2026/06/18) {#cl-0.1.7}

- DataKit 列表页支持工作空间搜索过滤，优化多工作空间场景下的切换体验。
- DataKit 日志页支持连接状态展示、暂停/恢复、清空、搜索高亮、日志等级过滤、自动跟随、重连和日志下载。
- 优化 DataKit 运行状况页，集中展示运行概览、基础信息、已启用采集器和采集器运行指标。
- 优化 DataKit 列表页筛选、搜索和操作交互，提升复杂筛选场景下的可用性。
- 优化重启、升级等不可用操作的提示，明确展示禁用原因。
- 修复部分 DataKit 运行信息缺失时，DCA 页面可能加载失败的问题。
- 修复部分异常场景下日志页无法进入的问题。
- 优化采集器配置、Pipeline 和升级相关操作的稳定性与安全性。

### 0.1.6(2026/01/14) {#cl-0.1.6}

- 新增支持上报 DataKit 存活指标 `dk_host_available`

### 0.1.5(2025/11/06) {#cl-0.1.5}

- 增加 DCA 服务 Prometheus 指标，包括 DataKit 数量和网络请求等指标

### 0.1.4(2025/10/14) {#cl-0.1.4}

- 新增配置时，支持创建采集器配置文件

### 0.1.3(2025/08/13) {#cl-0.1.3}

- 批量操作支持全选所有 DataKit 进行操作
- DataKit 列表筛选时，支持根据版本、操作系统以及用户配置的[全局标签](datakit-conf.md#set-global-tag)等字段进行筛选
- DataKit 列表新增显示列功能，用户可以自定义显示列

### 0.1.2(2025/07/09) {#cl-0.1.2}

- 支持英文版本

### 0.1.1(2025/05/15) {#cl-0.1.1}

- 增加 DCA backend Prometheus 指标暴露环境变量配置（`DCA_PROM_LISTEN`）
- 重构 DCA 构建过程

### 0.1.0(2024/11/27) {#cl-0.1.0}

- 重构 DCA 底层框架，使用 WebSocket 协议进行通信，便于管理不同网络环境下的 DataKit。
- 新增管理 DataKit 主配置的功能。
- 新增支持 TLS 配置。
- 调整 DataKit 的”重新加载“功能为“重启“。
