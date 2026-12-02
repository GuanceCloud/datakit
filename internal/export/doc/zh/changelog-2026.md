# 更新日志

## 2.20.1(2026/12/02) {#cl-2.20.1}

本次迭代包含以下修复和优化。

### 问题修复 {#cl-2.20.1-fix}

- HTTP/1.1 和基于 TLS 的 HTTP/2 拨测在任务代理留空时会使用环境代理设置，并遵循 `NO_PROXY`。显式设置的任务代理优先（#3442）

### 功能优化 {#cl-2.20.1-opt}

- 优化日志采集逻辑，修复部分内容被覆盖或错误拼接的问题（#3438、#3440、#3443、#3448、#3449、#3451、#3452、#3453）
- Oracle 指标文档补充 `process_limit`，说明其表示当前已用进程数占配置上限的百分比（#3435）
- 达梦数据库集成文档新增监控器模板入口（!4362）

---

## 2.20.0(2026/11/27) {#cl-2.20.0}

本次发布新增安全日志写入、EdgeFlow 按槽位投递和完整离线安装包，并修复容器采集与选举切换问题。

### 新加功能 {#cl-2.20.0-new}

- 新增安全日志类别 `security_logging` 和写入接口 `/v1/write/security_logging`，文件、Socket 和容器日志默认写普通日志，可改写安全日志或双写（#3400、#3426）
- logfwd 支持按规则投递安全日志，启用前需先将 DataKit 升级至 2.20.0。通过 `ClusterLoggingConfig` 下发规则时，还需更新 CRD 并升级至 Datakit-Operator v1.10.1（#3427）
- 支持从一个稳定的 EdgeFlow 地址发现槽位，将尾采样和带分片键的写入请求直发槽位属主，默认关闭（#3429）
- 新增 containerd 容器磁盘 I/O 指标，分别统计读取和写入的累计字节数（#3295）
- `zabbix_exporter` 支持从 PostgreSQL 读取元数据，并支持 Zabbix 7.x API 认证（#3391）
- SQL Server 新增数据库状态、恢复模式及数据文件和日志文件的空间用量，并修正无活动会话时的连接数统计（#3399）
- DCA 支持按 Agent 凭证校验连接并绑定工作空间。启用前先将 DCA 升级至 0.6.0，再升级容器上的 DataKit 和宿主机上的 `dk_upgrader`，确认各节点可通过 WSS 接入（#3402）
- 新增按平台和版本打包的离线 ZIP，一次下载即可取得安装器、DataKit、Upgrader 和所需签名文件（#3432）

### 问题修复 {#cl-2.20.0-fix}

- 修复 Git 热加载后落选节点仍执行选举采集器，以及 `promsd` 再次当选后对未变化目标停止抓取的问题（#3430）
- 修复关闭全局选举时 `kubernetesprometheus` 未启动集群级采集的问题（#3431）
- 修复 Docker 容器网络流量统计为零，以及 DataKit 在 Pod 中无法定位部分容器文件日志的问题（#3334）
- 修复 OpenTelemetry 仅启用 gRPC 时的退出异常，以及 worker 配置无效时仍尝试启动的问题（#3417）
- 修复安装输出、日志和诊断文件中的 token 泄露，以及 `dk_upgrader` 使用带查询参数的镜像地址时下载失败的问题（#3397）

### 兼容调整 {#cl-2.20.0-brk}

- Beacon 安全发现从 `E::event` 迁至 `SL::beacon_security`。请更新查询和告警，发送端需提供 `time_unix_nano` 和字符串属性 `event_id`（#3398）
- Kubernetes Pod 自动发现采集 Go Profile 时，首次采集即可上传原始快照。使用旧紧急触发配置或依赖该来源 `profiling_metrics` 的用户请参见[迁移说明](../integrations/profile-go.md#kubernetes-large-heap)（#3389）
- 容器多行日志的环境变量映射支持按顺序匹配 source glob。含无效 glob 的整组映射会被忽略，需按字面匹配的名称可移至 TOML（#3381）

---

## 2.19.2(2026/11/19) {#cl-2.19.2}

本次迭代包含以下修复和兼容调整。

### 问题修复 {#cl-2.19.2-fix}

- 修复 PostgreSQL 采集器刷新数据库版本时，可能导致 DBM 活动和执行计划停止采集的问题（#3394）
- 修复 Oracle 在多个容器中存在同名表空间时，表空间使用量指标关联到错误容器的问题（#3395）
- 修复 RUM 和 DataKit 本地管理接口的一些细节问题（#3396）

### 兼容调整 {#cl-2.19.2-brk}

- 使用 DCA 管理主机上的 DataKit 时，先将 DCA 服务端升级到与 DataKit 2.19.2 配套的版本，再升级各主机的 `dk_upgrader`，最后升级 DataKit（#3396）

---

## 2.19.1(2026/11/18) {#cl-2.19.1}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-2.19.1-new}

- Pipeline 调试接口 `/v1/pipeline/debug` 支持调试 `cloud_billing` 云账单数据，单个脚本经 Base64 解码后的大小上限从 1 MiB 提高到 10 MiB（#3392）

### 问题修复 {#cl-2.19.1-fix}

- 修复 DataKit 2.19.0 在 Windows 上安装时报错的问题（#3386）
- 修复并发抓取 DataKit `/metrics` 时指标采集中的竞态问题（#3390）
- 修复 `ENV_INPUT_CONTAINER_METRIC_COLLEC_INTERVAL` 对容器和 Pod 指标采集间隔不生效的问题（#3393）
- 修复 MySQL、Redis 和 PostgreSQL 采集器中的若干细节问题（#3377, #3378, #3379, #3382, #3383, #3384）
- 修复 eBPF 采集器异常退出后探针残留、反复重启导致内核资源持续累积的问题（#3371）
- 修复单个远程 Pipeline 脚本编译失败导致整包更新失效的问题，其他不依赖该脚本的规则仍可生效（#3388）

### 兼容调整 {#cl-2.19.1-brk}

- eBPF 启动时默认在历史候选探针达到 200 条后尝试回收。如需保留同型的第三方探针，可设 `legacy_probe_cleanup_threshold = 0` 关闭启发式回收（#3371）

---

## 2.19.0(2026/11/13) {#cl-2.19.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-2.19.0-new}

- Docker 容器新增最近一次启动时间指标 `start_time_seconds`（#3351）
- PostgreSQL 新增数据库累计指标对应的每秒速率字段，保留原有累计值（#3359）

### 问题修复 {#cl-2.19.0-fix}

- 修复 Oracle 首次采集时的 SQL 缓存并发问题，以及 LOB 查询和连接池切换中的连接生命周期问题（#3358, #3363）
- 修复 SQL Server 连接解析失败时，错误信息可能泄露数据库密码的问题（#3360）
- 修正 SQL Server 的 QPS/TPS、平均查询耗时和执行进度计算（#3361）
- 修复 MySQL DBM 的活动时间戳及长耗时数值溢出问题（#3364）
- 修复 MySQL 多用户指标相互覆盖的问题（#3368）
- 修复 Sinker 因标签顺序不同而将相同标签的数据拆分到不同批次的问题（#3362）
- 修复 Windows Remote 在连接异常、目标变化和采集失败时的稳定性问题，并修正主机、进程及磁盘指标（#3375）

### 功能优化 {#cl-2.19.0-opt}

- 增强数据签名验证（#3366）
- 降低 Sinker/WAL 数据发送链路的内存占用和空闲开销（#3353, #3367）
- 降低 Go Profile 差量计算及指标生成的内存开销，修正共享符号的预算计费，并支持按 Kubernetes 规则调整解析预算（#3365）
- 固定两种品牌镜像的 Python 依赖版本并增加一致性检查，避免依赖冲突导致构建失败（#3374）

### 兼容调整 {#cl-2.19.0-brk}

- 新安装器仅接受已签名制品；私有镜像及离线包需保留签名附件，Linux/macOS 需 OpenSSL，私有 CA 需加入系统信任库（#3366）
- SQL Server 的 `percent_complete` 改为浮点数，依赖整数类型的处理逻辑需调整（#3361）
- Windows Remote 修正了部分指标的单位和取值，并将 `open_files` 替换为句柄数 `handles`；依赖旧字段或旧取值的图表和告警需调整（#3375）

---

## 1.94.4(2026/11/12) {#cl-1.94.4}

### 问题修复 {#cl-1.94.4-fix}

- Grok 统一使用正则匹配，修复部分规则和长日志场景的性能退化（#3370）
- 修复 Linux/systemd 服务状态误判导致的升级和重装异常（#3309, #3310）
- 修复 HTTP 客户端耗时统计的并发读写问题（#3369）

### 功能优化 {#cl-1.94.4-opt}

- 优化 Sinker/WAL 数据发送，降低内存占用和空闲开销（#3367）

---

## 1.94.3(2026/11/09) {#cl-1.94.3}

### 问题修复 {#cl-1.94.3-fix}

- 修复 Windows 安装、升级和卸载异常，以及失败仍提示成功的问题（#3254）
- 修复 Sinker 因标签顺序不同导致的数据拆包问题（#3362）
- 修正 TrueWatch 安装完成提示中的文档链接（#3255）

### 功能优化 {#cl-1.94.3-opt}

- 更新 Ubuntu 镜像 CA 信任库并修复 Python 依赖冲突，需更新并重新部署镜像生效（#3303, !4286）

---

## 2.18.0(2026/11/04) {#cl-2.18.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-2.18.0-new}

- 新增 DNS 拨测，支持多类记录、多种传输方式及组合断言，提供执行结果和耗时信息（#3284）
- 浏览器拨测支持选择 Chrome Headless Shell，改善部分网页加密 API 的兼容性，默认仍使用 Lightpanda（#3302, #3308）
- 浏览器拨测支持向页面注入 RUM 关联信息，并保留各次重试的执行标识，便于关联分析（#3306）
- DCA 新增独立凭证 OpenAPI 和页面批量配置，支持管理多台主机的采集器配置及 SNMP 自定义 Profile，并查看逐台执行结果（#3251, #3252）
- DCA 新增 DataKit AIX 主机管理，支持主配置编辑、重启和升级（#3315）
- PostgreSQL 新增主备角色、复制连接状态及写入、刷盘、回放延迟监控，适用于 PostgreSQL 10 及以上版本（#3346）
- GKE Cloud API 模式补充容器 CPU、内存容量及占节点比例，并支持按需保留 Cloud Logging 的链路、HTTP 和标签元数据；元数据转发默认关闭（#3347, #3348）

### 问题修复 {#cl-2.18.0-fix}

- 修复 PostgreSQL 连接解析失败时，错误日志可能泄露数据库密码的问题（#3344）
- 修复 PostgreSQL 自定义查询中 numeric 类型指标字段丢失的问题（#3345）
- 修复 GKE Pod 删除或元数据查询暂时失败后，尾部日志丢失已有采集配置的问题（#3349）
- 修复进程采集器标签环境变量不生效的问题，并兼容旧变量名（!4271）

### 功能优化 {#cl-2.18.0-opt}

- GKE Cloud Logging 改为流式分批处理，限制缓存和队列开销，改进失败重试及退出行为（#3350）
- 完善 DDTrace 日志关联、Firehose 接入、代理安装及 CORS 配置说明（!4272, !4274, !4276）

### 兼容调整 {#cl-2.18.0-brk}

- 浏览器拨测未配置并发上限时默认限制为 8；已有显式配置 `max_concurrency = 0` 仍不限制。Chrome 默认不加载图片和网页字体，可按需开启（#3308）
- DCA 批量配置需使用 DCA 0.5.0 及以上，配套更新 DataKit 和升级器，并持久化 `DCA_DB_PATH`；容器节点仅支持查看配置（#3251, #3252）
- GKE Cloud API 模式新增节点容量指标需要 Kubernetes ServiceAccount 具有 `get nodes` 权限；容量不可用时省略对应容量及比例字段（#3347）

---

## 2.17.1(2026/10/29) {#cl-2.17.1}

### 问题修复 {#cl-2.17.1-fix}

- 修复数据上传异常时误报成功，以及失败重试时丢失数据的问题（#3314）
- 修复日志编码可能导致后续日志丢失或处理卡住的问题（#3316）
- 修复 eBPF 早期建连失败记录中进程名缺失的问题（#3317）

### 功能优化 {#cl-2.17.1-opt}

- 优化上传重试策略，完善异常日志和监控指标，便于排查上传故障（#3314）

### 兼容调整 {#cl-2.17.1-brk}

- 上传响应校验更严格，不再跟随重定向；需配置最终上传地址，无需升级 DataWay（#3314）

---

## 2.17.0(2026/10/28) {#cl-2.17.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-2.17.0-new}

- 支持通过 DDTrace 采集器接入 OpenLineage 数据血缘事件（#3297）
- DDTrace 支持接收 Java 客户端的请求量、错误量和耗时分布统计，作为预览功能提供，默认关闭（#3273）
- DCA 新增 SNMP Profile 管理，支持创建、导入、编辑、校验、复制和删除自定义配置（#3253, #3292）
- MySQL、PostgreSQL、Oracle 和 SQL Server 增加会话阻塞分析及 SQL 执行采样去重能力，便于排查阻塞和长时间运行的 SQL（#3265）
- PostgreSQL 支持配置自定义执行计划辅助函数，方便复用已有数据库配置（#3271）
- Helm 支持节点选择和亲和性配置，可将 DataKit 部署到指定节点（#3307）

### 问题修复 {#cl-2.17.0-fix}

- 修复 DDTrace 处理异常请求时可能大量占用内存、导致 DataKit 退出的问题（#3301）
- 修复数据过滤规则刷新时可能导致进程退出的问题；更新失败时保留原有规则（#3300）
- 修复全托管离线安装因升级器安装包名称不一致而失败的问题（#3298）
- 修复 MySQL 部分表缺少创建时间时，影响同库表结构采集的问题（#3299）
- 修复 eBPF 在连接复用、地址转换和连接关闭时的统计错配，改进协议解析及异常恢复（#3293）
- 修复 eBPF 在部分 ARM 环境启动失败或无法采集 HTTP 的问题（#3293）
- 修复 eBPF 大包流量统计偏低，以及异常报文导致流量统计不准确的问题（#3313）
- 修复数据库活动记录在 SQL 脱敏失败时被丢弃或保留原文的问题，改为保留活动信息并标记脱敏失败（#3265）

### 功能优化 {#cl-2.17.0-opt}

- DCA 优化主机筛选、排序、分页和批量操作，升级及重启后可继续核验执行结果（#3291）
- DCA 统一采集器配置、Pipeline 和 Profile 的编辑体验，增强未保存内容保护，并优化日志查看、筛选和导出（#3291）
- eBPF 在未配置内存限制时，根据容器上限设置 Go 内存预算；优化缓存与发送队列，增强资源占用和采集异常监控（#3262, #3293）

### 兼容调整 {#cl-2.17.0-brk}

- SNMP Profile 管理需使用 DCA 0.3.0 及以上，并配套更新 DataKit 和升级器；容器部署仅支持查看，主机部署保存后需重新加载，采集会短暂中断（#3292）
- eBPF 正常 DNS 查询和网络流量客户端端口改为聚合统计，异常 DNS 保留明细；逐域名或原始端口查询需调整（#3293）
- eBPF DNS 和网络流量统一按 `interval` 配置聚合，默认及最小周期为 60 秒（#3293）
- `ebpf-net` 的 `netflow` 和 `httpflow` 恢复 `pid` 标签并按进程区分，时间线数量及 HTTP 数据量可能增加（#3313）
- Oracle、SQL Server 和 PostgreSQL 的活动耗时以微秒计，可能包含执行后的空闲时间；MySQL 仍以纳秒统计语句执行耗时（#3265）
- DDTrace 客户端统计与链路统计应分开使用，避免重复汇总；启用自动上报后，客户端可能提前丢弃未采样链路，影响 DataKit 的接收及丢弃计数（#3273）

---

## 2.16.1(2026/10/22) {#cl-2.16.1}

### 问题修复 {#cl-2.16.1-fix}

- Go 构建工具链升级至 1.26.10，修复对特定不可信中间证书的信任问题，建议尽快升级（#3294）

---

## 2.16.0(2026/10/21) {#cl-2.16.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-2.16.0-new}

- DDTrace 新增链路指标统计窗口配置 `tracing_metric_interval`，支持 1–60 秒，默认 60 秒（#3290）
- Helm 支持 `extraVolumes` / `extraVolumeMounts`，GKE Autopilot Partner 模式除外；`subPath` 证书更新需重建 Pod（#3285）
- TCP 拨测新增 `connection` 断言（建立、拒绝、超时），兼容未配置该断言的旧任务（#3268）

### 问题修复 {#cl-2.16.0-fix}

- 修复 DDTrace telemetry 的一处异常崩溃问题（#3269）

### 兼容调整 {#cl-2.16.0-brk}

- OpenTelemetry 默认提取链路属性，每个 Span 最多 500 个；设置 `customer_tags_all = false` 可恢复白名单模式（#3261）
- DDTrace / OpenTelemetry 将 HTTP 主机名统一为 `http_hostname`，使用 `http_host` 的查询及 Pipeline 需调整（#3270）

---

## 2.15.0(2026/10/14) {#cl-2.15.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-2.15.0-new}

- eBPF 支持原生 Linux i386/i686 内核，新增节点网络诊断指标和异常日志（#3222, #3264）
- 选举白名单支持 Kubernetes Node Labels 筛选，标签或规则变更需重启生效（#3211）
- Oracle 新增 Data Guard 同步延迟指标，默认关闭（#3240）
- SNMP 新增设备可达性、可选 ICMP 时延和丢包率采集，以及 `datakit snmp walk` 命令；ICMP 默认关闭（#3245, #3248）
- MongoDB 支持抽样采集脱敏执行计划，默认关闭（#3247）
- DDTrace 支持自定义延迟桶、接口级 SLO 统计及 Span Kind 过滤（#3258）

### 问题修复 {#cl-2.15.0-fix}

- 修复 Windows 离线安装未先停服、失败误报成功及重装、卸载问题（#3254）
- 修复 MySQL、PostgreSQL、Oracle、SQL Server、OceanBase 和 Doris 未当选 Leader 时仍初始化数据库的问题（#3211, #3263）
- 修复非 HTTP Span 误入 DDTrace Apdex 等指标的问题，并减少标签处理的锁竞争（#3259）

### 功能优化 {#cl-2.15.0-opt}

- 增强 Kubernetes Event 采集恢复，启动及 Leader 切换时补采最近 10 秒内仍保留的事件，可能重复上报（#3256）
- Pipeline JIT 更新至 v0.1.5，改进 Go 正则和输出兼容性（#3260）
- 新增 Google Cloud 日志通过 Pub/Sub 接入的中英文指南（!4219）

### 兼容调整 {#cl-2.15.0-brk}

- `ebpf-net` 默认开启网络诊断，增加指标和日志上报；日志可能包含进程、端点及明文 DNS 查询名。可设置 `network_diagnostics = false` 关闭（#3264）

---

## 2.14.3(2026/10/09) {#cl-2.14.3}

### 问题修复 {#cl-2.14.3-fix}

- 修复 MySQL 8.4 复制状态及延迟指标采集失败的问题（#3239）

---

## 2.14.2(2026/10/09) {#cl-2.14.2}

### 问题修复 {#cl-2.14.2-fix}

- 修复 DDTrace 链路指标的时间精度换算错误，纠正时长统计不准确的问题（#3257）
- 修复安装脚本中更新日志链接提示错误的问题（#3255）

### 兼容调整 {#cl-2.14.2-brk}

- DDTrace 时长指标修正为微秒；若查询或 Pipeline 曾为补偿旧版单位错误而除以 1000，升级后请移除该换算。

---

## 2.14.1(2026/09/28) {#cl-2.14.1}

### 功能优化 {#cl-2.14.1-opt}

- Helm Chart 支持通过外部管理的 Secret 配置 `ENV_DATAWAY`（#3246）

---

## 2.14.0(2026/09/23) {#cl-2.14.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-2.14.0-new}

- Profile 支持无 Sidecar 的 Kubernetes Pod 自动发现，并按周期或 CPU/内存异常采集 Go pprof（#3220）
- Windows 的 `system` 和 `mem` 采集器新增 CPU 队列长度、可用系统页表条目数及页面读写累计数指标（#3221）
- Oracle `oracle_system` 新增 PGA 目标内存和内存上限指标 `pga_aggregate_target`、`pga_aggregate_limit`（#3231）
- Linux 和 Windows 安装脚本支持通过 `DK_ALLOW_V1_FALLBACK=1`，在系统不兼容 DataKit 2.x 时自动改装 1.x；默认不开启（#3223）

### 问题修复 {#cl-2.14.0-fix}

- 改进 DataKit 与 DCA 的连接保活和断线重连，并修复 Windows 远程升级及离线安装包处理问题（#3238）
- 修复拨测任务同步发生 panic 后重复启动变量服务、最终停止同步任务变更的问题（#3237）
- 修复 SQL Server 执行计划脱敏后 XML 命名空间声明重复的问题；脱敏失败的计划不再回退上报原文（#3233）
- 修复 SNMP 设备接口数达到 100 时接口数量显示为 0 的问题（#3230）

### 功能优化 {#cl-2.14.0-opt}

- PostgreSQL 执行计划采集文档中的 helper 创建脚本增加只读事务保护；已部署的 helper 需重新执行创建脚本才能获得此保护（#3235）
- 优化 DataKit 容器镜像构建，减小镜像体积（#3232）

---

## 2.13.0(2026/09/16) {#cl-2.13.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-2.13.0-new}

- DDTrace 新增 `tracing_metrics.qps` 指标，按秒统计接收到的 HTTP Span，支持自定义分组标签，默认关闭（#3213）
- 新增基于 GCP Autopilot Partner 部署模式，支持 Helm 和 YAML 部署及节点侧容器指标、Pod 日志采集；仅支持 TrueWatch（#3198）

### 问题修复 {#cl-2.13.0-fix}

- 修复 SQL Server 2016 及更早版本的外键和索引查询错误，恢复表结构信息采集（#3214）
- 修复 Oracle 慢 SQL 采集因数据库与 DataKit 时区不一致导致时间游标无法更新、重复采集的问题（#3216）
- 修复 PostgreSQL 执行计划采集的多语句执行风险，并改进参数化 SQL 的识别（#3218）
- 修复拨测 SSE 长连接未随退出信号取消导致服务停止超时的问题，并支持在 systemd 服务处于失败状态时重新启动（#3219）
- 修复 macOS ARM 主机安装 amd64 DataKit 的问题，补齐 arm64 原生安装包及安装、升级支持（#3224）

### 功能优化 {#cl-2.13.0-opt}

- 新增尾采样发送失败后回退主 DataWay 的包数和点数指标，便于观察回退规模（#3217）

---

## 2.12.0(2026/09/09) {#cl-2.12.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-2.12.0-new}

- 新增 Datakit Operator 中心选举后端，支持在 Kubernetes 集群内完成选举，并通过租约控制采集启停；需配合 Datakit Operator v1.9.1 及以上版本使用（#3210）
- DDTrace 支持通过 `customer_tags` 将 `span.metrics` 中的数值提取为字段，同时保留原有 `meta` 标签提取行为（#3206）
- DDTrace 新增采样优先级决策指标和 `sampling_priority_drop_excludes` 配置，可按需跳过指定优先级的早期丢弃判断。默认行为不变，放行数据仍会经过后续过滤和采样（#3208）

### 问题修复 {#cl-2.12.0-fix}

- 修复 SQL Server 和 Redis 单实例采集覆盖用户自定义 `server` 标签的问题，同时保留 Redis 集群及主从模式的节点区分（#3205）

### 功能优化 {#cl-2.12.0-opt}

- Kubernetes 资源指标和对象采集改用 informer 缓存，减少对 APIServer 的重复查询，并优化选举切换时的缓存管理（#2906）
- 浏览器拨测升级 Lightpanda 至 `0.4.0-g1`，支持按需采集失败截图，并适配新版资源加载和内网访问控制参数（#3207）
- 优化 SNMP 示例配置的分组和说明，默认关闭 Trap 日志接收，需要时可显式开启；已有配置不受影响（#3209）
- Oracle 采集器完成 Oracle 26ai Free 兼容性验证（#3212）

---

## 2.11.0(2026/08/27) {#cl-2.11.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-2.11.0-new}

- 新增 Windows `winnetflow` 采集器，基于 ETW 采集进程级 TCP/UDP 网络流和 HTTP.sys 请求指标（#3190）
- MongoDB 采集器新增数据库监控（DBM），支持 Query Metrics、Activity 和 Slow Operations，并提供数据库过滤、命令脱敏及采集数量配置（#3201）

### 问题修复 {#cl-2.11.0-fix}

- 修复压缩尾采样包拆分前未解压以及拆分段未继承谓词摘要的问题，并兼容 DataWay 1.19.0（!4147）

### 功能优化 {#cl-2.11.0-opt}

- 调整 Pipeline 与 Aggregator 的处理顺序，使指标预聚合和尾采样使用 Pipeline 处理后的数据；被 Pipeline 或过滤器丢弃的数据不再进入聚合链路（#3202）

---

## 2.10.0(2026/08/19) {#cl-2.10.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-2.10.0-new}

- SNMP 采集器支持采集 LLDP/CDP 拓扑关系，并在 `snmp_object` 中上报链路；新增 `device_namespace` 标签和 `interface_index` 字段（#3197）
- PostgreSQL 采集器支持 PostgreSQL 17 及以上版本的检查点指标，并保持既有 `postgresql_bgwriter` 指标字段兼容（#3200）

### 功能优化 {#cl-2.10.0-opt}

- DCA 0.1.9 可分别识别 DataKit v1 和 v2 的最新版本，避免跨主版本误判升级状态（#3195）
- 优化尾采样数据包的压缩、谓词摘要继承与大包拆分处理，需与配套 DataWay 版本联合发布（!4133）
- 完善 Kubernetes Node Label 全局主机标签及日志 `json_as_fields` 配置文档（!4136, !4143）

---

## 2.9.0(2026/08/12) {#cl-2.9.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-2.9.0-new}

- MySQL、PostgreSQL、Oracle 和 SQL Server 的 DBM 语句指标新增归一化 SQL 搜索与 `normalized_query_hash`，支持跨实例聚合，并关联语句指标、SQL 对象、活动采样和执行计划（#3156）
- DataWay 数据上报新增 Protobuf + `zstd` 压缩支持，配置方法参见[选择数据上传的压缩算法](datakit-conf.md#dataway-compression)（#3168）
- 拨测调试接口支持异步执行，并提供排队、并发控制、状态查询和结果保留能力（#3171）
- Pipeline 部分字段生成函数支持自定义字段名前缀（#3174）
- 新增 W32Time 采集器，采集 Windows 时间服务运行状态、时间偏差、NTP 往返延迟和可用时间源数量（#3188）
- 日志采集新增 `json_as_fields` 模式，可将 JSON 对象的顶层属性转换为日志字段（#3191）
- 浏览器拨测新增 Action，并为断言类 Action 增加轮询能力（#3193）

### 功能优化 {#cl-2.9.0-opt}

- logfwd 不再默认添加 `filename` 字段，避免转发日志携带无效文件名（#3189）
- DCA 升级至 0.1.8，优化 DataKit 列表搜索防抖及 WebSocket 连接与监听器生命周期（#3194）
- 完善 DDTrace 采集文档（!4124）

---

## 2.8.0(2026/08/06) {#cl-2.8.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-2.8.0-new}

- RUM Session Replay 新增资源上传、存在性检查和读取 API，并限制请求体大小（#3015）
- Flameshot 新增通过 `py-spy` 采集 Python Profiling 数据的能力（#3154）
- 全局主机标签支持从 Kubernetes Node Labels 获取值（#3169）
- Flameshot OSS hprof 上传新增 `assume_role` 认证模式，可通过阿里云 STS AssumeRole 获取并刷新临时凭证（#3152）

### 问题修复 {#cl-2.8.0-fix}

- 修复 Kubernetes Pod 元数据暂时未命中缓存时移除已有容器日志 tailer 的问题（#3172）

### 功能优化 {#cl-2.8.0-opt}

- 优化尾采样大包的分片和发送流程，降低峰值内存占用（#3176）

---

## 2.7.2(2026/08/04) {#cl-2.7.2}

本次发布属于 hotfix 修复，内容如下：

### 问题修复 {#cl-2.7.2-fix}

- 修复自 2.1.5 版本起存在的 Container 采集器问题；该问题仅在 Pod 高频创建、删除时触发，可能增加 Kubernetes APIServer 的请求压力（#3170）

---

## 2.7.1(2026/07/31) {#cl-2.7.1}

本次发布属于 hotfix 修复，内容如下：

### 问题修复 {#cl-2.7.1-fix}

- 修复 SNMP 配置无效时仍提前启动 Trap 服务，导致 DataKit 重启受阻的问题（#3165）
- 浏览器拨测内置 Lightpanda 更新至 GuanceCloud 0.3.6-g1 修订版（#3167）

---

## 2.7.0(2026/07/29) {#cl-2.7.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-2.7.0-new}

- 拨测采集器新增 NetPath 在线任务，支持 TCP、UDP 和 ICMP 网络路径探测及 debug 调试（#3160）
- DataWay gzip 数据上报支持可选的 `gzip-caesar-v1` 字节位移混淆，默认关闭；启用前需确保 Kodo 已兼容，并继续使用 HTTPS（#3163）
- Flameshot OSS hprof 上传支持 STS 临时凭证，同时保持静态 AK/SK 方式兼容（#3152）

### 问题修复 {#cl-2.7.0-fix}

- 修复 Oracle 采集器未持续上报 `collector.up` 的问题（#3162）

### 功能优化 {#cl-2.7.0-opt}

- MySQL 和 SQL Server Object 结构采集新增开关及库表范围过滤，降低大规模实例的采集开销（#3161, #3164）
- 浏览器拨测内置的 Lightpanda 升级至 0.3.6（#3167）

---

## 2.6.1(2026/07/23) {#cl-2.6.1}

本次发布属于 hotfix 修复，内容如下：

### 问题修复 {#cl-2.6.1-fix}

- 修复 Lightpanda 将浏览器拨测 URL 中的 `#` 编码为 `%23` 的问题（#3157）

### 功能优化 {#cl-2.6.1-opt}

- Promsd 采集器新增 `relabel_configs`，支持筛选及重标记 HTTP 和 File 服务发现目标，暂不支持 Consul（#3138）
- 优化通过 Kubernetes Pod 注解 `datakit/prom.instances` 配置的 Prometheus 采集调度与资源控制，提升配置刷新和任务清理稳定性（#3155）
- 完善主机部署 DataKit 接收跨网络 APM 上报时的 HTTP 监听与安全说明（!4099）
- 更新文档中过时的 DataKit CLI 命令与参数示例（!4101）

---

## 2.6.0(2026/07/16) {#cl-2.6.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-2.6.0-new}

- 拨测采集器支持通过 SSE 执行一次性任务，不影响周期调度；拨测结果新增 `trigger_type`，手动任务新增 `run_batch_id`（#3139）
- 拨测节点名称支持 `name_i18n` 多语言适配，并保留旧字段回退（#3126）
- SNMP Trap 新增 `source` 配置，支持自定义日志 Source，未配置时使用 `traps`（#3145）
- 新增 NetPath 网络路径采集器，支持 TCP、UDP、ICMP 目标探测及基于 eBPF 的 TCP 目标发现（#3143）

### 问题修复 {#cl-2.6.0-fix}

- 修复容器环境中 `ENV_INPUT_DIALTESTING_DISABLE_INTERNAL_NETWORK_TASK=false` 无法开启内网拨测的问题（#3147）
- 修复 OpenTelemetry 开启 `split_service_name` 后将 gRPC span 服务名替换为 `grpc` 的问题（#3148）

### 功能优化 {#cl-2.6.0-opt}

- 变更事件统一使用 unified diff，并优化 K8s annotation、env 和 probe 的变更展示（#3137）

### 兼容调整 {#cl-2.6.0-brk}

- Helm Chart 默认关闭 `componentHealthLivenessProbe`，避免旧版镜像因缺少 `/v1/health` 进入 CrashLoop；DataKit 2.5.0 及以上版本可手动开启

---

## 2.5.0(2026/07/08) {#cl-2.5.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-2.5.0-new}

- Oracle 采集器新增 ASM 磁盘组指标采集（#3136）
- Oracle 采集器新增数据库打开模式、资源上限及数据文件限额指标（#3136）
- Flameshot 新增 Go 语言 pprof 采集支持（#3132）
- Flameshot 新增主动 Heap Dump 与 hprof 上传至 OSS/S3（#3122）

### 问题修复 {#cl-2.5.0-fix}

- 修复 `gpu_smi` 掉卡告警逻辑死循环风险（#3144）
- 修复聚合链路 tail sampling 未按 sinker header 分组的问题（#3095）

### 功能优化 {#cl-2.5.0-opt}

- Redis 新增 `role_status` 指标字段，支持主从角色变化检测（#3141）
- 新增全局 `measurement_version` 配置，支持安装/升级时统一指定指标集版本，覆盖 MySQL、Oracle、PostgreSQL、SQLServer、Redis、JVM 等采集器（#3142）
- 新增 `/v1/health` 端点与 CRI 运行时故障自恢复，优化 K8s liveness 检测（#3140）

---

## 2.4.0(2026/07/02) {#cl-2.4.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-2.4.0-new}

- DataKit 连接 DataWay 时支持 IPv4/IPv6 双栈自适应，默认优先 IPv6 并自动回退到 IPv4，同时支持配置地址族策略（#3131）
- Pipeline 新增 `enable_grok_fast_path` 配置项，可显式控制 Grok fast path 优化，默认关闭（#3133）
- SNMP 新增用户 Profile 目录 `conf.d/snmp/extra_profiles`，支持覆盖或继承内置 Profile，避免升级时覆盖用户配置（#3128）

### 问题修复 {#cl-2.4.0-fix}

- 修复 `gpu_smi` 采集器对 NVIDIA SMI v12/v13 XML 的兼容问题，支持新版功耗字段及新增 GPU 指标（#3129）

### 功能优化 {#cl-2.4.0-opt}

- SNMP 内置 Profile 指标支持 `tags_ignore` 和 `tags_ignore_regexp` 过滤，减少高基数 tag 产生的无效时间线（#3130）
- 修正 MySQL、MySQL 用户状态、DBM 和 InnoDB 指标的类型、单位及描述，明确累计计数与当前状态值（#3135）

### 兼容调整 {#cl-2.4.0-brk}

- OpenTelemetry 采集器兼容 LoongSuite/Alibaba ARMS 的新版语义字段，补充 DB、HTTP/Network、MQ 和 RPC 属性映射（#3085）

---

## 2.3.0(2026/06/24) {#cl-2.3.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-2.3.0-new}

- 新增 GKE Autopilot 集成，通过 `datakit-gke-autopilot` Helm Chart/YAML 以 Deployment 方式部署 DataKit，并通过 GCP Cloud API 采集容器指标和 stdout/stderr 日志（#3107）

### 问题修复 {#cl-2.3.0-fix}

- 修复 PostgreSQL 表对象采集在不同版本间的兼容性问题，并修复分批采集时索引信息可能重复的问题（#3127）

### 功能优化 {#cl-2.3.0-opt}

- SNMP 采集调度优化：同一 IP 的同类采集任务会跳过重复执行，不同类型采集仍保持串行，降低重复采集和等待开销（#3121）
- 优化 eBPF 与 DataKit Operator 的通信效率，降低大规模集群下的查询和解析开销；该能力需要 DataKit Operator v1.8.9 及以上版本支持（#3125）
- Kafka 集成补充新版 Dashboard 和 Monitor 入口（#3040）
- DCA 升级至 0.1.7，优化管理端稳定性和交互体验，并补充前后端单元测试覆盖（#3065）
- 完善指标集元数据，`measurements-meta.json` 新增 `desc_i18n` 描述，并补充多个采集器的单位、标签和字段说明（!3956）

### 兼容调整 {#cl-2.3.0-brk}

- DataKit 上报的指标点新增 `__input_source` tag，取值形如 `dk.<input>`，用于标识指标来源采集器；HTTP API 和 Pipeline 生成的指标也会写入对应来源（#3124）

---

## 2.2.1(2026/06/18) {#cl-2.2.1}

本次发布属于 hotfix 修复，内容如下：

### 问题修复 {#cl-2.2.1-fix}

- 修复 PostgreSQL 采集器默认排除 `postgres` 数据库，导致默认库相关指标无法采集的问题；如需排除该数据库，可继续通过 `ignored_databases` 配置显式指定（#3123）

---

## 2.2.0(2026/06/17) {#cl-2.2.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-2.2.0-new}

- 新增 IBM AS/400 (IBM i) 外部采集器，通过 ODBC 连接采集系统、磁盘、作业、内存池、子系统、作业队列和消息队列等指标（#3082）
- vSphere 采集器新增虚拟机维度磁盘存储指标 `disk_used_latest`、`disk_provisioned_latest`、`disk_unshared_latest`（#3111）
- 拨测采集器新增 SSL/TLS 证书检测任务，支持证书过期时间、剩余天数、TLS 版本等检测（#3106）
- Pipeline 新增 `json_all` 和 `pt_kvs_set_map` 函数（#3109）
- SNMP 采集器新增 `oid_batch_size` 和 `bulk_max_repetitions` 配置，适配 iDRAC 等对 GetBulk 请求敏感的 SNMP Agent（#3093）
- PodMonitor/ServiceMonitor 改为 informer 架构，创建后修改 YAML 可动态生效，无需重启采集（#2832）

### 问题修复 {#cl-2.2.0-fix}

- 修复 APM 自动注入在特定场景下失败的问题（#3120）
- 修复 Windows 低延迟场景下 ICMP 拨测将 0ns 回包误判为丢包的问题（#3118）
- 修复 PostgreSQL 9.1+ 主从复制延迟指标因 numeric 类型转换失败导致无法上报的问题（#3114）
- 修复 prom_remote_write 采集器解析失败时缺少 `return` 导致继续处理无效数据的问题（#3105）
- 修复 compact Body 缓存 dump/load 后 PayloadType 字段不一致的 bug（#3102）
- 修复 diskio 采集器单测中读写速率偶发翻倍的稳定性问题（#3101）
- 修复磁盘使用率在特定条件下计算异常的问题（#3090）
- 修复 HTTP API reload 后请求限流和超时配置丢失的问题，热加载后配置与首次启动保持一致（#3079）

### 功能优化 {#cl-2.2.0-opt}

- 容器日志采集出现重复路径时，改为保留最后一条配置并告警，不再直接丢弃采集任务（#3119）
- 浏览器拨测结果中隐藏 Lightpanda 底层启动错误细节，避免暴露运行环境路径信息（#3103）
- 拨测节点名称变更后自动同步到 Dialtesting 任务的上报数据中（#3099）
- 补充 SNMP 自定义 YAML 模版字段格式说明文档（#3116）
- 更新数据库集成 Dashboard 路径指向新的 dashboard（#3113）
- CI 增加 Go module/golangci-lint 缓存复用，Docker buildx 支持 registry cache 加速镜像构建（#3096）

### 兼容调整 {#cl-2.2.0-brk}

- DK 自身指标采集改为全量/关闭模式，不再支持白名单过滤；Profile 采集改为手动控制（#3110）
- ddtrace 采集器 telemetry tag 兼容 `DD_TRACE_TAGS` 字段名，正确写入 JVM 指标 tags（#3108）

---

## 2.1.5(2026/06/16) {#cl-2.1.5}

本次发布属于 hotfix 修复，内容如下：

### 问题修复 {#cl-2.1.5-fix}

- 修复短生命周期 Pod 可能丢失日志的情况（#3117）

## 2.1.4(2026/06/12) {#cl-2.1.4}

本次发布属于 hotfix 修复，内容如下：

### 问题修复 {#cl-2.1.4-fix}

- 修复日志采集在 Pod 关闭时可能丢失数据的问题（#3115）

## 2.1.3(2026/06/12) {#cl-2.1.3}

本次发布属于 hotfix 修复，内容如下：

### 问题修复 {#cl-2.1.3-fix}

- 修复指标自动注入 `collector_source_ip` 导致时间线膨胀的问题，指标不再添加该标签；OpenTelemetry 指标新增关闭全局标签的配置项（#3112）

### 功能优化 {#cl-2.1.3-opt}

- 调整 `datakit debug --bug-report` 默认行为：默认仅生成并保留本地 zip，不再自动上传；需要上传时可显式使用 `--bug-report-dataway` 或继续使用 `--oss`（#3089）

---

## 2.1.2(2026/06/08) {#cl-2.1.2}

本次发布属于 hotfix 修复，内容如下：

### 问题修复 {#cl-2.1.2-fix}

- 修复 `process` 采集器在特殊环境下可能丢失 `container_id` 字段的问题，现在会遍历 `/proc/{pid}/cgroup` 中所有行以提取合法容器 ID（#3092）
- 修复日志采集在容器频繁创建/删除场景下可能产生过多路径扫描耗时指标，导致 Prometheus 指标内存占用过高甚至 OOM 风险的问题（#3097）
- 修复容器日志采集在容器删除竞态场景下可能导致 `Single` goroutine 无法退出的问题，避免 goroutine 泄露（#3100）

---

## 2.1.1(2026/06/04) {#cl-2.1.1}

本次发布属于 hotfix 修复，内容如下：

### 兼容调整 {#cl-2.1.1-brk}

- 浏览器拨测统一切换为 Lightpanda 引擎，并将 Lightpanda 内置到 DataKit 镜像中（#3098）

---

## 2.1.0(2026/06/03) {#cl-2.1.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-2.1.0-new}

- 新增浏览器拨测任务 `BROWSER`，可用于模拟真实浏览器访问页面、执行交互和上报拨测结果（#3072）
- DataKit CLI 新增 `datakit completion` 命令，支持生成 bash、zsh、fish、PowerShell 补全脚本（#3066）

### 功能优化 {#cl-2.1.0-opt}

- 优化 Pipeline 指数级性能回退问题，降低连续 `GREEDYDATA` Grok 解析场景下的处理耗时（#3094）

### 兼容调整 {#cl-2.1.0-breaking}

- DataKit CLI 迁移到 Cobra 命令框架，相关命令进行了调整，具体可查看[服务管理](datakit-service-how-to.md#manage-service)和[命令补全](datakit-tools-how-to.md#completion)文档（#3066）

---

## 2.0.0(2026/05/27) {#cl-2.0.0}

本次发布是 DataKit 首个 2.x 主线版本，正式启用独立的 datakit-v2 安装/升级源，主要有如下更新：

### 新加功能 {#cl-2.0.0-new}

- BPF 网络日志支持记录 HTTP header，便于在 L7 日志中保留 trace 相关上下文（#3081）
- HTTP API 新增 pull 接口支持，并支持单次数据上报时关闭 filter 处理（#3076）
- Prometheus Remote Write 采集器新增 `keep_exist_metric_name` 配置，支持保留原始指标名（#3075）
- Logfwd 支持通过环境变量配置 `from_beginning_threshold_size`（#3074）
- DDTrace 采集器实现 info 接口，完善采集器信息输出能力（#3073）
- `hostobject` 支持金山云 KEC 元数据适配（#3068）
- OceanBase 采集器兼容 4.x 版本系统视图（#3067）
- DataKit 支持自动 dump 自身 profile 并上报到中心，便于线上问题定位（#3064）
- Redis 采集器新增 database object 采集上报能力（#2984）

### 问题修复 {#cl-2.0.0-fix}

- 修复 HTTP/3 拨测 Timing 字段采集异常导致 Download 显示异常时长的问题（#3080）
- 修复 Kubernetes Prometheus 采集器遇到 ServiceAccount token 文件过期时的异常问题（#3071）
- 修复热加载后 6060 pprof 服务退出后不再重启的问题（#3063）
- 修复磁盘和 `hostobject` 采集过滤时机偏晚，可能触发特殊挂载点自动挂载并影响 object 上报的问题（#3044）
- 修复 Flameshot 中 `jcmd` 相关处理与 profile tag 重复问题（#3062）

### 功能优化 {#cl-2.0.0-opt}

- 调整 OSS/CDN 上 DataKit v2 相关文件路径，适配大版本发布流程（#3083）
- 优化拨测采集器 traceroute 默认配置（#3078）
- 调整 DataKit Sinker Header 处理，仅 point 写入类请求携带 global tag（#3070）
- 优化 profile 上报可观测性，补充 info 信息和相关指标（#3055）
- 支持新的 Docker API 版本，提升容器环境兼容性（#2991）

### 兼容调整 {#cl-2.0.0-brk}

- DataKit 升级到 v2 大版本，并保留 v1 永久暂存分支；升级逻辑会检测当前环境是否支持升级到 v2（#3008）
- DataKit v2 启用独立安装/升级源 `https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/`，与 1.x 源 `https://static.<<<custom_key.brand_main_domain>>>/datakit/` 相互隔离且不互通。
- 1.x 自动升级不会跨代到 2.x；从 1.x 升级到 2.x 需要手动将安装或升级 URL 中的 `datakit` 替换为 `datakit-v2`。
- DataKit v2 构建工具链升级到 Go 1.26.2；系统要求调整为 Linux kernel >= 3.2、Windows Server 2016 及以上、macOS 12+。

---

## 1.94.0(2026/05/13) {#cl-1.94.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-1.94.0-new}

- 日志采集 socket logs 支持记录来源 IP，并使用 `collector_source_ip` 作为来源地址 tag（#3061）
- 拨测 HTTP 任务支持自定义协议版本，便于覆盖不同 HTTP 协议兼容性场景（#3041）
- PostgreSQL DBM 新增 SQL 执行量与 QPS 指标采集上报能力（#3046）
- MongoDB 支持 database object 采集上报（#3045）
- Doris 支持 object 采集上报（#3043）
- bug report 默认支持通过 Dataway 上传，并保留 OSS 直传方式（#3028）
- AWS Lambda 采集器完善函数调用链路，补充运行时事件与调用上下文关联能力（#2961）

### 问题修复 {#cl-1.94.0-fix}

- 修复 9529 HTTP API 未注册路由与未启用采集器路由的 403/404 返回策略，减少用户排障误导（#3054）
- 修复 DataKit HTTP 服务启动失败时主进程状态仍显示正常的问题，现在 HTTP 服务异常会使主进程退出（#3052）
- 修复 APM 自动注入在 arm64 动态库交叉编译与替换过程中的异常问题（#3050）
- 修复 Redis 采集器偶现 `concurrent map writes` 的问题，并优化 host tag 优先级处理（#3039）

### 功能优化 {#cl-1.94.0-opt}

- StatsD 默认关闭 DogStatsD event 与 service check 日志采集，仅在用户显式配置后开启，避免默认产生额外日志量（#3059）
- 优化 `DK_HTTP_LISTEN` 识别逻辑，支持直接填写 `ip:port`，并明确其与 `DK_HTTP_PORT` 的优先级（#3053）
- 优化 Pipeline 中 Grok 与 JSON 处理性能，提升日志处理吞吐（#3051）
- eBPF 采集器移除 CGO 依赖，并优化 netlog/netflow/L7/exporter 内存使用与运行时观测能力（#3049）
- 持续补充并优化日志自动多行规则，提升默认多行识别效果（#3048）
- 补齐 `cat`、`xfsquota`、`windowsremote`、`logfwdserver` 等采集器热加载能力（#3042）
- 优化 DataKit 启动过程，移除初始化阶段不必要的采集行为，降低启动耗时（#3038）
- OpenTelemetry 采集器复用 `cliutils/otlp` 共享解析器，收敛 metrics/logs/traces 解析主循环并保持 DataKit 本地语义（#3026）

---

## 1.94.1(2026/07/08) {#cl-1.94.1}

本次发布属于 hotfix 修复，内容如下：

### 兼容调整 {#cl-1.94.1-brk}

- 新增全局 `measurement_version` 配置，支持安装/升级时统一指定指标集版本，覆盖 MySQL、Oracle、PostgreSQL、SQLServer、Redis、JVM 等采集器（#3142）

---

## 1.93.0(2026/04/22) {#cl-1.93.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-1.93.0-new}

- MySQL 与 PostgreSQL DBM 采集器切换到新实现，完善数据库性能与对象采集链路（#2998）
- Pipeline 脚本支持对 `source` 做通配匹配，便于复用处理规则（#3036）
- Flameshot 新增 `jcmd` 与 `hprof` 采集支持，增强 Java 问题定位能力（#3031）

### 问题修复 {#cl-1.93.0-fix}

- 修复 aggregate 聚合链路中的发送与指标统计问题，完善兼容指标与并发发送行为（#3024）
- 修复 vSphere 事件采集时间与超时处理问题，并补充相关单元测试（#3037）
- 修复拨测模块若干稳定性问题，补全核心路径单元测试（#3018）

### 功能优化 {#cl-1.93.0-opt}

- 优化日志采集多行处理策略，统一手动/自动匹配行为并扩展默认规则集（#3029）
- 重构 eBPF 采集器链路，改为直接使用 cilium 相关能力并补强稳定性与兼容性（#3016）
- 更新 DCA 相关文档，补充控制台与使用说明（#3032）

---

## 1.92.1(2026/04/16) {#cl-1.92.1}

本次发布属于 hotfix 修复，内容如下：

### 问题修复 {#cl-1.92.1-fix}

- 修复 Pipeline 中 `add_key` 对 `list/map` 类型值未序列化的问题，现在会将复合类型规范化为字符串后再写入（#3035）
- 修复 SQLServer 和 Oracle `object` 采集未严格遵循采集间隔的问题，避免未到时间窗口时仍继续执行采集（#3034）
- 修复容器指标采集时 k8s `requests` 字段取值错误的问题，确保正确上报容器资源请求量（#3033）
- 修复 `datakit import` 回放场景下未继承 `datakit.conf` 中 DataWay 配置的问题，支持导入回放沿用主配置并保留命令行覆盖能力（#3030）

### 功能优化 {#cl-1.92.1-opt}

- 调整 DK 外部采集器与相关组件构建流程，完善多架构构建路径与编译兼容性（#3013）

---

## 1.92.0(2026/04/09) {#cl-1.92.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-1.92.0-new}

- 新增数据预聚合处理支持，覆盖聚合与尾采样链路（#2892）
- Pipeline 新增对 `llm` 类型数据的处理支持（#3001）
- 拨测采集器新增 SSL 证书有效期字段上报，支持输出证书过期时间和剩余天数（#3003）

### 问题修复 {#cl-1.92.0-fix}

- 修复 OpenTelemetry 在新版本校验下响应体过小导致的兼容性问题，完善 gRPC 响应内容（#3017）
- 修复 DDTrace 内存泄漏问题，优化大 trace 回收逻辑，避免 OOM（#3012）
- 修复日志采集中的 goroutine 泄漏问题，避免 Tailer 关闭路径跨实例等待导致资源无法回收（#3010）
- 修复 datakit sinker v2 中 `X-Global-Tags-V2` 未编码导致的 wrapped-url-error 问题（#3009）
- 修复 NTP 时间差在系统时间恢复后未自动清零的问题（#3006）

### 功能优化 {#cl-1.92.0-opt}

- 优化 SQLServer 和 Oracle 的 `database_instance` 优先级与 DBM 对象命名规则，避免跨节点数据混淆（#3011）
- 清理多个数据库采集器在 NewPoint 阶段注入 election tag 的逻辑，减少额外开销，并优化 Oracle 慢查询脱敏实现（#3004）
- 日志多行匹配新增 TiDB 慢日志默认规则（#3005）
- Journald 支持兼容更高版本的 systemd 库（#2996）
- 重构 GitLab 采集器 Prometheus 指标分类逻辑，补全指标字段并统一指标集命名（#2988）

### 兼容调整 {#cl-1.92.0-brk}

- 移除 upgrade 服务中的 HTTP Web 服务，升级管理统一转由 DCA 方式处理（#3007）

---

## 1.91.0(2026/03/26) {#cl-1.91.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-1.91.0-new}

- Kingbase 采集器新增 `server` 字段配置支持，可显式指定服务器标识，默认为 `host:port` 格式（#3002）
- bug report 新增外部采集器日志收集功能，自动收集 `[DataKit 安装目录]/externals` 目录下的 `.log` 文件（#2989）
- SQLServer 和 Oracle 采集器新增 `database_instance` 维度，通过查询数据库获取实例标识并作为 tag 写入（#2999）
- monitor 命令新增 `-Q (--quantile)` 选项，支持从 summary 指标中选择分位数（#2968）

### 问题修复 {#cl-1.91.0-fix}

- 修复 FireLens 日志流对嵌套 map/list 类型支持问题，现在将复合类型序列化为 JSON 字符串保存（#3000）
- 修复 Kingbase 采集器单例模式限制，现在支持多实例并发运行（#2995）
- 修复 logfwd 1.86.0 版本配置兼容性问题，支持 deprecated `LOGFWD_JSON_CONFIG` 环境变量自动转换为新格式（#2993）
- 修复 DataKit 缺少选举状态指标问题，确保未当选时也能正确上报选举状态指标（#2992）
- 修复 OpenTelemetry 采集器 parent_span_id 为零值时处理问题，将 `0000000000000000` 规范化为 `0`（#2987）
- 修复数据上传时 HTTP 请求格式错误导致 WAL 无限循环读取问题，现在会识别并丢弃脏数据（#2949）
- 修复 sinker header 值包含非法字符（如 `\n`）问题，现在对 header 值进行 URL 编码（#2947）

### 功能优化 {#cl-1.91.0-opt}

- 完善日志采集的多行匹配逻辑，移除已弃用的 `logging_auto_multiline_detection` 配置项，优化多行规则验证流程（#2990）
- 外部采集器支持交叉编译，提升多平台构建效率（#2994）
- Oracle 采集器升级指标集到 v2 版本，支持按指标类型分组配置采集间隔（tablespace/slow_query/process/system）（#2938）

---

## 1.90.0(2026/03/11) {#cl-1.90.0}

本次发布属于迭代发布，主要有如下更新：

### Breaking Change {#cl-1.90.0-breaking}

- 删除旧的命令补全入口 `datakit tool --setup-completer-script`、`datakit tool --completer-script` 以及静态脚本 `datakit-completer.sh`，统一改为使用 `datakit completion`

### 新加功能 {#cl-1.90.0-new}

- APM 注入器新增 PHP 应用自动注入支持，包括 PHP 解释器检测、ddtrace 扩展安装和配置管理（#2986）
- Logstreaming 输入新增 AWS Firehose 数据源类型支持，接收并处理来自 AWS Firehose HTTP 端点的日志（#2979）
- Oracle 和 SQLServer 采集器新增 DBM（数据库监控）功能，包括查询指标、活动监控、会话聚合、连接指标、查询对象存储和执行计划存储（#2904）
- 主机安装器支持在安装时添加采集器配置，通过 `DK_INPUT_CONFIGS` 环境变量传递采集器配置（#2967）
- Journald 新增外部采集器实现（#2974）

### 问题修复 {#cl-1.90.0-fix}

- 修复 logfwd storage_index 配置优先级错误，环境变量 `LOGFWD_GLOBAL_STORAGE_INDEX` 现在优先于 CRD 配置（#2985）
- 修复 Helm chart DataWay token 明文暴露问题，支持自动创建 Kubernetes Secret 安全存储 token（#2981）
- 修复 OpenTelemetry 指标缺少 unit 和 description 字段问题，现在从 OTEL 指标中提取并传播这些字段（#2977）

### 功能优化 {#cl-1.90.0-opt}

- SNMP object 采集器暴露设备信息（device_type、device_vendor、device_hostname）并按接口名称合并接口条目（#2978）
- DataKit 安装器支持安装时配置采集器（#2967）
- 更新 APM 注入文档，包含 PHP 支持（#2986）
- 其他优化和问题修复

---

## 1.89.1(2026/02/12) {#cl-1.89.1}

本次发布属于 hotfix 修复，内容如下：

### 问题修复 {#cl-1.89.1-fix}

- 修复 DK 1.89.0 版本中，全局 `host` 标签设置 `host=__datakit_hostname` 时未正确使用 k8s 节点名称的问题（#2971）
- 修复采集器恢复失败阻塞选举心跳的问题，避免选举频繁切换（#2970）
- 修复意外采集 ECSFargate 容器日志时触发的错误（#2964）
- 修复选举模块状态管理，确保指标时间戳准确更新（#2970）

### 功能优化 {#cl-1.89.1-opt}

- flameshot 支持获取容器资源限制信息，优化容器环境下阈值计算准确性（#2966）
- DataKit 支持通过 datakit-operator 访问 k8s Pod 数据，为大规模集群提供 API Server 压力缓解方案（#2931）

---

## 1.89.0(2026/02/04) {#cl-1.89.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-1.89.0-new}

- 新增主机变更检测功能，支持用户、crontab、服务及文件变更监控（#2917）
- flameshot 支持持续采集模式，增加默认定时采集和阈值触发持续采集功能（#2953）
- 新增 DataKit 自身日志采集配置功能（#2950）

### 问题修复 {#cl-1.89.0-fix}

- 修复 Prometheus export 采集器 tags 优先级错误问题（#2960）
- 修复全局 `host` 标签设置 `host=__datakit_ip` 时无效的问题（#2956）
- 修复 eBPF 采集器导致 `istio-init` 容器不退出的问题（#2955）
- 修复容器日志采集使用默认 stdout 配置时存在无用操作的问题（#2962）
- 修复 WAL 锁文件使用 PID 导致退出后无法重用的问题（#2948）
- 修复 profile 采集器初始化时机问题，避免磁盘缓存未初始化导致的 panic（#2946）
- 修复 Statsd 指标采集，新增 event/service check 采集，这俩类数据目前以日志形式来采集（#2941）

### 功能优化 {#cl-1.89.0-opt}

- 为选举模块增加更多日志和指标，便于检测选举频繁切换和采集器暂停失败问题（#2957）
- 更新 DataKit HTTP 客户端指标，增加 URL 路径标签和请求体传输汇总指标（#2952）
- SQLServer 采集器新增 `sqlserver_host` 标签，并将 `instance` 标签改为 `counter_instance`（#2951）
- bug report 新增 Git 配置文件收集功能（#2939）
- Windows 进程采集器新增 status 字段支持（#2927）
- DDTrace 采集新增更多 `source_type` 支持（#2958）

---

## 1.88.1(2026/01/16) {#cl-1.88.1}

本次发布属于 hotfix 修复，内容如下：

### 问题修复 {#cl-1.88.1-fix}

- 在 1.87.2 版本中，OpenTelemetry 指标移除了全局主机 tag 追加，这一移除会造成比较大的影响，默认情况下还是追加这些 tag，如果需要移除，本版本新加一个 flag 来配置（#2942）
- Flameshot 中修复触发阈值判断问题（#2943）
- Pipeline 调试中增加 IPDB 配置功能（#2944）

---

## 1.88.0(2026/01/14) {#cl-1.88.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-1.88.0-new}

- 新增数据采集[可用性指标采集](../integrations/ingestion_canary.md)（#2900）
- DCA 新增 DataKit 存活检测（#2910）

### 问题修复 {#cl-1.88.0-fix}

- 修复 Pod 内存采集数值虚高问题（#2933）
- 修复 Pod 重启后 KubernetesPrometheus 未能重新采集的问题（#2936）
- 修复无法采集 DDTrace 中 NodeJS profile 的问题（#2937）[^2937]
- 修复多步拨测重试问题（#2915）
- 修复 AWS Lambda 扩展采集异常问题（#2918）

[^2937]: 要完整支持 DDTrace NodeJS profile 采集，底座仍需升级到最新版本。

### 功能优化 {#cl-1.88.0-opt}

- DataKit 日志输出中，给 `ERROR` 级别的日志单独一个文件（默认为 *error.log*），避免其被其它日志覆盖掉，同时 bug report 中也会带上这个错误日志（#2940）
- 优化磁盘缓存模块（WAL），新增更多指标和日志暴露，同时优化 *.pos* 文件对磁盘 io 的影响（#2935）
- SNMP 采集新增更多 yaml 配置，修复一些历史遗留问题（#2923）
- 容器日志采集和 logfwd 新增 `from_beginning_threshold_size` 配置项（#2934）
- 多个采集器采集的数据上增加了 `collector_source_ip` 字段，表示其数据来源（#2819）[^2819]
- 其它优化（#2928/#2932/#2930）

[^2819]: 这些采集器包括 `zipkin/logstreaming/beats_output` 等。

### 兼容调整 {#cl-1.88.0-brk}

- SNMP 采集的数据中移除了对象数据中的 `all` 冗余字段（#2923）

:material-bullhorn-outline: DDTrace 是由 Datadog 发起并开源的链路追踪项目，相关著作权归 Datadog 及其他贡献者所有。<<<custom_key.brand_name>>>支持 DDTrace 的数据上报，具体使用遵循相应项目的开源许可证。
