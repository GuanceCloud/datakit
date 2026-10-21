# 更新日志

## 1.87.2(2025/12/24) {#cl-1.87.2}

本次发布属于 hotfix 修复，内容如下：

### 问题修复 {#cl-1.87.2-fix}

- 修复 OpenTelemetry 指标采集对 count 类指标的处理，增加额外的 tag `__temporality`，便于 GuanceDB 处理（#2929）
- 修复 DDTrace 采集器自定义 tag 无效问题，该问题自 1.85.0 版本引入（#2926)

### 兼容调整 {#cl-1.87.2-brk}

- 移除了 OpenTelemetry 指标采集时的 global tag 追加（#2929）

---

## 1.87.1(2025/12/19) {#cl-1.87.1}

本次发布属于 hotfix 修复，内容如下：

### 问题修复 {#cl-1.87.1-fix}

- 修复 OpenTelemetry 采集器崩溃导致丢数据问题（#2924）

---

## 1.87.0(2025/12/17) {#cl-1.87.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-1.87.0-new}

- 新增 Flameshot 用以支持动态 Profile 采集（#2876）
- Cloud meta 同步新增 Google Cloud 云主机支持（#2895）

### 问题修复 {#cl-1.87.0-fix}

- 优化 Pipeline 对 null 字符的处理（#2870）
- 修复 Redis 主从模式中 slow log 采集问题（#2895）
- 修复 Pipeline Refer table 可能崩溃的问题（#2921）
- 修复一处 logfwd service/source 字段错误问题（#2922）

### 功能优化 {#cl-1.87.0-opt}

- 优化 service 启动行为，在启动过程中如果出现报错，会输出跟 service 启动有关的上下文信息，便于错误排查（#2111）
- 优化基于 Jolokia 的 JVM 和 Kafka 指标采集（#2852）
- HTTP API 白名单功能优化，增加基于正则的白名单配置和禁用白名单的选项（#2860）
- 优化 MongoDB 采集中错误日志处理（#2916）
- 优化 Redis 采集中关于权限的说明（#2911）
- 优化 DataKit 自身指标采集配置，新增 interval 配置入口，同时，自身指标中新增 eBPF 进程有关的 CPU/内存指标采集（#2825）
- DDTrace/OpenTelemetry trace 采集中新增 Trace SDK 名称/版本号/语言/公共字段提取（#2920）
- 主机对象采集支持虚拟机/物理机检测，可据此设定不同的采集 tag（#2795）

### 兼容调整 {#cl-1.87.0-brk}

- Kafka 采集器做了较大调整，在这个版本中所有指标都归到 `kafka` 这个指标集下，且所有的指标都根据对应的 MBean 名称自动推导，不用人工配置采集的 MBean 以及其对应的指标命名（#2852）

---

## 1.86.2(2025/12/04) {#cl-1.86.2}

本次发布属于 hotfix 修复，内容如下：

### 问题修复 {#cl-1.86.2-fix}

- 修复日志采集导致 pod 无法删除的问题（#2908）

---

## 1.86.1(2025/12/03) {#cl-1.86.1}

本次发布属于 hotfix 修复，内容如下：

### 问题修复 {#cl-1.86.1-fix}

- 修复 OpenTelemetry/DDTrace 采样时指标统计问题（#2896）
- cgroup 优先使用 v2 版本，避免某些情况下 cgroup 不生效问题（#2897）
- 9529 API 增加更多超时保护，移除原来 gin timeout 中间件（#2901）
- Redis 采集器配置中，默认使用 v2 指标集命名（#2903）
- 优化 eBPF 采集对 Kubernetes API 的消耗（#2907）
- logfwd 补全 from-beginning 有关的配置（#2902）
- 修正 OpenTelemetry 采集器配置中的拼写错误 `split_service_name`（!3781）
- 其它文档修复（#2898）

### 兼容调整 {#cl-1.86.1-brk}

- trace 数据中的 `remote_ip` 字段已经重命名为 `collector_source_ip`，同时 `tracing_metrics` 中移除了 `remote_ip` 字段，重命名之后的 `collector_source_ip` 也没有加入到 `tracing_metrics` 中（#2896）

---

## 1.86.0(2025/11/20) {#cl-1.86.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-1.86.0-new}

- 新增 gRPC 拨测（#2862）[^2862]
- logfwd 采集配置支持通过 CRD 热更新（#2858）

[^2862]: 目前 Studio 尚不支持新建 gRPC 拨测任务，暂时只支持通过 DataKit 本地配置拨测任务。

### 问题修复 {#cl-1.86.0-fix}

- 修复日志采集 CRD 中 `PodTargetLabel` 无效问题（#2880）
- 修复 cgroup 在 Ubuntu 下 CPU 使用率限制失效问题（#2894）
- 修复 profile 指标生成中 tag 设置问题（!3757）

### 功能优化 {#cl-1.86.0-opt}

- diskio 采集器支持直接通过计算得到 IOWait 有关的磁盘指标，不再需要 pythond 插件来采集（#2878）
- 移除 DDTrace 采集的 `message` 中已经提取的字段（#2879）
- 优化 DataKit 自身日志行为，不分高频但重要的日志做了 rate limit 处理（#2886）
- 优化 DataKit Lambda 扩展（#2893）

---

## 1.85.1(2025/11/14) {#cl-1.85.1}

本次发布属于 hotfix 修复，内容如下：

### 问题修复 {#cl-1.85.1-fix}

- 修复 Profile 采集器磁盘缓存在容器部署形态下可能导致失败的问题。同时将其磁盘缓存 worker 默认值降低到 1 个（#2885/#2881）
- 修复拨测采集器内网无法拨测问题，该 bug 自 1.84.0 引入（#2887）
- 修复 *datakit.service* 文件中 CPU 限额配置错误问题（#2888）
- 修复容器日志过滤优先级错误的问题，该问题自 1.85.0 版本引入（#2890）
- 开始主动采集 cronjob/job 类容器的日志，不再忽略这类容器的日志采集（#2891）

---

## 1.85.0(2025/11/06) {#cl-1.85.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-1.85.0-new}

- DCA 服务端新增 Prometheus 指标暴露，同时新增其内置视图（#2638）
- SNMP 采集新增基于 LLDP 的网络邻居嗅探数据采集（#2829）

### 问题修复 {#cl-1.85.0-fix}

- 修复默认采集器配置文件生成问题，该问题自 1.83.0 版本引入（#2867）
- 修复 OpenTelemetry 采集中无效字段的处理（#2869）
- 修复 SNMP 采集器在 Windows 下无法找到 profile 的问题（#2877）

### 功能优化 {#cl-1.85.0-opt}

- Kubernetes 变更有关事件新增 `change_id` 字段（#2866）
- 优化 DataKit 自身内存占用（#2862）
- PostgreSQL 新增数据库自发现功能以及 function 有关指标采集（#2856）
- DataKit 增加 Deployment 部署文档说明（#2617）
- Redis 采集器补全低版本上的 `maxclients` 指标采集（#2873）
- 日志采集中新增保护措施，避免文件被 DataKit 长期占据无法删除（#2874）
- 优化 eBPF 采集的内存占用（#2875）
- 其它文档更新（#2843）

### 兼容调整 {#cl-1.85.0-brk}

- OpenTelemetry 采集中移除 HTTP JSON body 支持，目前其 HTTP 协议只支持 Protobuf body（#2869）
- 移除采集器级别的集群选举功能（即通过 DataKit operator 来协调采集器在各个 DataKit 实例上的采集行为），只保留中心选举功能（#2872）

---

## 1.84.1(2025/10/29) {#cl-1.84.1}

本次发布属于 hotfix 修复，内容如下：

### 问题修复 {#cl-1.84.1-fix}

- 修复 Redis 采集器 `up` 字标问题（#2863）
- Kubernetes 对象采集时，移除其 message 中一些噪音数据（#2859）
- 修复 `promv2` 采集器中可能存在的泄露问题（#2864）
- 修复容器日志非挂载采集时通配路径问题（#2861）

---

## 1.84.0(2025/10/22) {#cl-1.84.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-1.84.0-new}

- 新增一种 CRD 方式来辅助 Kubernetes 中的日志采集（#2842）
    - 优化了 annotation 方式来配置日志采集。后续如果更新日志采集的 annotation，不再需要重启应用，DataKit 能动态加载最新的 annotation 配置。
    - 对 Docker/Containerd 运行时的容器内日志采集，不再需要额外挂载 EmptyDir 操作。

### 问题修复 {#cl-1.84.0-fix}

- 修复 Kingbase 采集器数据映射问题（#2848）

### 功能优化 {#cl-1.84.0-opt}

- DDTrace 采集新增 `apmtelemetry_route_enable` 配置允许关闭对象采集（#2841）
- DDTrace/OpenTelemetry 生成的时序指标中，新增 `tracing_metric_tag_whitelist` 配置允许用户在生成的时序指标中新增自定义 tag（#2854）
- DDTrace/OpenTelemetry `custom_tags` 支持正则表达式配置（#2855）
- 优化异常情况下的拨测结果，便于问题定位（#2844）
- DataKit 基础镜像升级到 Ubuntu 22.04（#2846）
- PostgreSQL 新增自身性能有关（`postgresql_dbm_metric/postgresql_dbm_sample/postgresql_dbm_activity`）的数据采集（#2847）
- 优化 statsd 采集器中日志有关代码，避免因其采集冲掉其它重要日志（!3713）

### 兼容调整 {#cl-1.84.0-brk}

- 针对 Redis 采集器做了重构，新增集群采集模式和主从采集模式。**已经将其时序指标集全部命名为 `redis`**，如果要采用原有的指标集命名，可以在采集配置中将 `v2` 切换回 `v1`（#2732）

---

## 1.83.1(2025/09/30) {#cl-1.83.1}

本次发布属于 hotfix 修复，内容如下：

### 问题修复 {#cl-1.83.1-fix}

- 修复默认采集器配置目录问题（#2810）
- Prometheus Service Discover 支持 bearer token 文件配置（#2840）
- 修复 DDTrace 服务对象采集导致的内存泄漏问题（#2841）

---

## 1.83.0(2025/09/24) {#cl-1.83.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-1.83.0-new}

- 调整 DataKit 容器镜像使得其 Kubernetes 部署时可以选择[非 root 用户运行](datakit-daemonset-deploy.md#security-context)（#2665）
- 拨测采集支持 crontab 形式的定时任务（#2811）
- KubernetesPrometheus 采集增加 `prometheus.io/param_tags` 支持（#2834）

### 问题修复 {#cl-1.83.0-fix}

- 修复 OpenTelemetry 串联时 `span_id` 高位补 0 问题（#2828）
- 修复 SQLServer `log_size` 采集问题（#2833）
- 修复 KubernetesPrometheus 指标集命名问题（#2835）

### 功能优化 {#cl-1.83.0-opt}

- 优化 PostgreSQL 指标采集（#2805）
- 优化升级程序对 *datakit.conf* 文件的影响（#2821）
- 优化 ICMP 拨测（#2823）
- 优化 *datakit.conf* 配置中关于 CPU 利用率限制的设定（#2830）
- 优化资源限制（cgroup）的设定以及 monitor 面板中的展示效果（#2827）
- Remote Job 优化（#2824）
    - 针对多容器的 Pod，DataKit 会选择默认容器进行 dump
    - dump 文件的上传目录增加 service 名层级目录
    - 优化 dump 脚本的错误处理

### 兼容调整 {#cl-1.83.0-brk}

- 除 DDTrace 外其它几个 Trace 采集均移除 `operation` 这个冗余字段（#2816）
- 由于修改了 DataKit 运行权限控制，所有采集器的配置示例全部转移到 *conf.d/samples* 目录下，且后续不再区分 *conf.d/* 目录下的二级目录。以 CPU 采集器为例，原来的配置示例位于 *conf.d/host/cpu.conf.sample*，现在调整为 *conf.d/samples/cpu.conf.sample*。但采集器配置仍然可以存放在 *conf.d* 下面的二级目录，此次更新只是调整了 sample 文件的存放位置。

---

## 1.82.0(2025/09/12) {#cl-1.82.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-1.82.0-new}

- Prometheus Service Discovery 新增基于文件支持（#2790）

### 问题修复 {#cl-1.82.0-fix}

- 修复 Kubernetes 下 event 以及变更采集意外终止的问题（#2806）

### 功能优化 {#cl-1.82.0-opt}

- 优化 eBPF 在 Kubernetes 下采集性能，降低对 Kubernetes API server 压力（#2782/#2756）
- 优化 APM Automatic Instrumentation 安装包下载（#2785）
- Kubernetes 对象中统一增加 `workload_name` 字段（#2818）
- OpenTelemetry/DDTrace 等 trace/指标有关采集增加 `remote_ip` 字段（#2819）
- 调整 DataKit HTTP API 限流默认值，从 20 调整到 100，同时增加 ttl/burst 配置（#2817）
- 完善 vSphere 采集（#2754）
- 优化 ICMP 拨测（#2789）

---

## 1.81.1(2025/09/05) {#cl-1.81.1}

本次发布属于 hotfix 修复，内容如下：

### 问题修复 {#cl-1.81.1-fix}

- 修复 Prometheus Service Discovery 中 URL 配置不生效问题（#2810）
- DDTrace/OpenTelemetry 指标采集默认关闭，同时 `tracing_metrics` 指标集中，默认屏蔽掉 `resource/operation` 这两个 tag（#2809）
- OpenTelemetry `http_status_code` 强制改为 string 类型（#2807）
    - OpenTelemetry V1 SDK 在版本变更过程中，发过来的原始数据中 http-status-code 类型发生了变更（目前从 string 变成了 int），导致了这个问题。现在 DataKit 强制将该字段转成 string。

---

## 1.81.0(2025/08/29) {#cl-1.81.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-1.81.0-new}

- 新增配置文件变更检测采集（#2797）
- 新增 DDTrace/OpenTelemetry trace 指标采集。*该功能默认开启，额外新增指标集名为 `tracing_metrics` 的时间线*（#2778）

### 问题修复 {#cl-1.81.0-fix}

- 修复 logfwd 采集多行失效问题（#2793）
- DataKit Linux 安装脚本不再依赖 */tmp* 临时目录（#2798）
- 进程对象 `cmdline` 为空时，默认以进程名来填补（#2801）
- Kubernetes 中的 Pod/Container 等对象会主动采集 annotation 中的 `source_code` 字段（#2803）
- 修复 eBPF trace 数据上报问题（#2792）

### 功能优化 {#cl-1.81.0-opt}

- DDTrace 采集时，移除 message 中 `trace_id/span_id/parent_id` 三个字段（#2764）
- 主机进程指标增加 `cmdline` tag（#2796）

### 兼容调整 {#cl-1.81.0-brk}

- Prometheus Exporter 相关的采集默认以 payload 中自带的时间戳（单位 ms）作为数据点时间戳（#2788）

---

## 1.80.1(2025/08/18) {#cl-1.80.1}

本次发布属于 hotfix 修复，内容如下：

### 问题修复 {#cl-1.80.1-fix}

- 修复 OpenTelemetry 字段配置拼写错误（#2786）
- 修复 Profiling 上报时错误添加了分流标志的问题（#2786）
    - 该问题在高版本 DataWay（>=1.8.0）上会被当做分流请求处理，导致数据丢失

---

## 1.80.0(2025/08/13) {#cl-1.80.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-1.80.0-new}

- Prometheus Service Discovery 采集器增加 Consul 支持（#2776）
- 拨测采集器在任务定义中支持简单模板函数（#2771）
- Kubernetes 容器的指标/对象采集支持采集频率调节（#2740）
- Socket 日志采集支持字符编码和颜色字符处理（#2739）
- 主机安装时支持通过环境变量设置 UDS（Unix Domain Socket） 文件路径（#2780）
- OpenTelemetry 新增采集开关（需手动开启），用以提取所有 attributes（#2779）

### 问题修复 {#cl-1.80.0-fix}

- 修复 OpenTelemetry `base_service` 字段设置（#2763）
- 修复容器内日志采集多目录挂载导致的采集问题（#2773）

### 功能优化 {#cl-1.80.0-opt}

- 调整 eBPF 中 DNS 有关的标签字段名（#2781）
- 其它优化（#2774/#2783）

---

## 1.79.0(2025/07/31) {#cl-1.79.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-1.79.0-new}

- 新增 Prometheus Service Discovery 采集器（#2698）

### 问题修复 {#cl-1.79.0-fix}

- 修复本地 Pipeline 不生效问题（#2721）
- 修复 DataKit 在 Kubernetes 部署时部分功能上缺少 host 的问题（#2775）
- 修复默认采集器可能不生效的问题（#2772）
- 修复主机对象中磁盘总体使用率计算问题（#2768）

---

## 1.78.0(2025/07/23) {#cl-1.78.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-1.78.0-new}

- 网络拨测增加 Windows 平台支持（#2755）
- 新增 SQLServer 数据库对象采集（#2728）
- DataKit 新增数据点时间戳自动校正功能，对于时差在 2 小时以上的数据，自动纠正为当前时间（#2753）
    - 2 小时时差不能调整，但可以关闭这个时间矫正功能
    - 一旦数据点时间戳被矫正，在数据点上会额外增加一个 field（`__orig_time`）来记录数据的原始时间
    - 在上传数据包之前，会检测数据包是否过期（该过期时间默认设置为 12h，可调整），以避免 WAL 磁盘缓存中的历史数据影响存储性能

### 问题修复 {#cl-1.78.0-fix}

- 修复离线安装时因网络不可用导致的安装失败问题（#2757）
- 修复 KubernetesPrometheus 采集过程中服务变更导致的采集问题（#2765）

### 功能优化 {#cl-1.78.0-opt}

- 优化数据库采集有关的连接池设置（#2758/#2767）
- 优化离线安装（#2762）
- 其它文档优化（!3616）

---

## 1.77.1(2025/07/16) {#cl-1.77.1}

本次发布属于 hotfix 修复，内容如下：

### 问题修复 {#cl-1.77.1-fix}

- 修复 Kubernetes event 采集时间字段取值问题（#2752）
- Kubernetes 变更事件允许追加相关资源的关联 label 作为 tag（#2750）
- DCA 镜像发布追加 `latest` 版本（#2748）
- DataKit yaml 中 service 端口增加命名（#2747）
- 修复 Oracle 采集 `oracle_process` 字段无法采集的问题（#2746）
- 修复无法采集 EBS/CSI 磁盘的问题（#2644）

---

## 1.77.0(2025/07/09) {#cl-1.77.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-1.77.0-new}

- DCA UI 增加多语言支持（#2724）
- 新增 Oracle 数据库对象采集（#2728）
- 新增达梦数据库采集支持（#2708）

### 问题修复 {#cl-1.77.0-fix}

- 修复 Zipkin Trace ID 高位补 0 问题（#2741）
- 修复 Pipeline 数组下标越界问题（#2743）

### 功能优化 {#cl-1.77.0-opt}

- Pipeline 新增函数 `strlen()` (#2743)
- OpenTelemetry gRPC 支持 body 大小调整，默认大小从 10MiB 改成 16MiB（#2738）
- Kubernetes 对象变更完善（#2723）
- 数据库指标统一加上 `server` tag 以便跟对应的对象做关联（#2730）
- 优化 eBPF 网络采集字段（#2737）
- 其它优化（#2735）

---

## 1.76.1(2025/07/01) {#cl-1.76.1}

本次发布属于 hotfix 修复，内容如下：

### 问题修复 {#cl-1.76.1-fix}

- OpenTelemetry 采集器：
    - 修复自定义 tag 无法提取的问题，该问题自 1.76.0 引入（#2733）
    - 默认丢弃部分 `message` 字段中的冗余字段，只在 attributes 中冗余了转换之后的 `trace_id` 字段

- Oracle 采集器
    - 修复无法禁用特定指标的问题，该问题自 1.74.0 引入（#2729）
    - 修复 SQL 缓存问题

- 修复 SQLServer 采集器因 `interval` 配置导致的崩溃问题

---

## 1.76.0(2025/06/25) {#cl-1.76.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-1.76.0-new}

- 日志采集中支持指定直通索引（#2687）
- 新增 PostgreSQL 对象采集（#2719）
- 新增 Kingbase 数据库采集器（#2648）

### 问题修复 {#cl-1.76.0-fix}

- 修复 Prometheus Export 指标采集耗时显示问题（!3574）
- 修复 OpenTelemetry 采集 CPU 消耗太大问题（#2726）
- 修复 DataKit 服务初始化问题（#2727）

### 功能优化 {#cl-1.76.0-opt}

- 支持通过额外的环境变量来忽略目标进程或容器的 APM 自动注入（#2722）

---

## 1.75.1(2025/06/18) {#cl-1.75.1}

本次发布属于 hotfix 修复，内容如下：

### 问题修复 {#cl-1.75.1-fix}

- 修复 Windows 上日志采集路径配置问题（#2718）
- 修复 OpenTelemetry 指标采集问题（#2720）
- 修复 Jenkins CI 采集问题，同时增加 GitLab Pipeline 排队指标采集（#2725）
- 修复 WAL 引入后导致的高磁盘 IO 问题（#2717）

---

## 1.75.0(2025/06/11) {#cl-1.75.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-1.75.0-new}

- 数据采集时间增加[校准功能](datakit-conf.md#ntp)，采集时间以 DataWay 时间为准（#2664）
- HTTP 拨测增加表单类型的 body 支持（#2630）
- 拨测采集器增选举功能（#2649）

### 问题修复 {#cl-1.75.0-fix}

- 修复 SNMP 采集器在某些情况下不能正常退出问题（#2705）

### 功能优化 {#cl-1.75.0-opt}

- 调整 Kubernetes 事件变更字段（#2716）
- 完善 MySQL 对象采集（#2709）
- 默认增加 statsd 采集器的开启，且优化 Helm 安装包（#2706）

---

## 1.74.2(2025/06/04) {#cl-1.74.2}

本次发布属于 hotfix 修复，内容如下：

### 问题修复 {#cl-1.74.2-fix}

- 修复 Kubernetes 中 pod count 指标缺少全局 tag 问题（#2715）

---

## 1.74.1(2025/06/03) {#cl-1.74.1}

本次发布属于 hotfix 修复，内容如下：

### 问题修复 {#cl-1.74.1-fix}

- 修复 Helm 包中 ClusterRole 重复定义问题（#2711）
- Helm 中增加变量 `.Values.datakit.cache.mountPath` 来设置磁盘缓存路径（默认 */root/datakit_cache*）（#2707）

---

## 1.74.0(2025/05/28) {#cl-1.74.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-1.74.0-new}

- 新增 PHP-FPM 采集器（#2608）
- MySQL 新增对象采集（#2679）

### 问题修复 {#cl-1.74.0-fix}

- 修复 DDTrace 资源目录上报不全问题（#2600）
- 修复 Kafka/Jenkins/Jolokia 采集器选举无效问题（#2688）
- 修复升级程序强制修改已有资源限制的 bug，此问题自 1.73 版本引入（#2695）
- 修复 Kubernetes 对象计数以及对象变更中缺失 cluster tag 问题（#2696）
- 修复数据录制/回放失效问题（#2699）
- 修复 KubernetesPrometheus *up* 指标在 endpoint 不可用时设置错误问题（#2704）
- 修复 SNMP 不支持 `SHA224/SHA256/SHA384/SHA512` 问题（#2697）

### 功能优化 {#cl-1.74.0-opt}

- DDTrace 新增 `out_host` 字段提取
- DataKit 请求 DataWay 接口时，统一追加了 HTTP header `Referer: DataKit`（#2703）
- Kubernetes 基础设施对象 PV/PVC 新增采集字段 `age/capacity_storage/access_modes/requests_storage`（#2667）
- 优化纯容器环境中容器 CPU/Mem limit 指标采集（#2669）
- 优化 OpenTelemetry 日志采集中超长日志的处理（#2671）
- 优化容器日志 include/exclude 采集策略（#2672/#2686）
- 优化 Helm 默认配置，移除 KSM 并增设 `ENV_CLUSTER_NAME_K8S` 配置入口（#2683）
- 优化 Oracle 指标采集，新增 locked-session/waiting-event 有关的指标，同时重构其内置视图（#2684）
- 拨测采集器新增自定义 timeout 配置（#2693）
- 其它更新（#2702）：
    - 新增 APM 采样最佳实践文档（#2673）
    - 更新一批内置视图（!3513/!3498/!3494）

---

## 1.73.0(2025/05/14) {#cl-1.73.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-1.73.0-new}

- 新增 `/v1/ntp` HTTP 接口，主要用户 RUM 数据接入时校验数据点时间戳（#2666）

### 问题修复 {#cl-1.73.0-fix}

- 修复 HTTP 拨测正确设置 DataKit 自身 User-Agent 问题（#2662）
- 修复 Java 子进程 APM 自动注入问题（#2645）
- 修复 1.72.0 版本中主机安装模式下无法采集容器日志问题（#2650）
- 修复 1.72.0 版本引入的 DDTrace 采样失效问题（#2670）

### 功能优化 {#cl-1.73.0-opt}

- 调整 Kubernetes 中对象变更字段（#2647）
- Windows 磁盘采集器中补齐 `mount_point` 字段（#2652）
- DDTrace/OpenTelemetry APM 采集器将数据库有关的 meta 信息提取到一级字段（#2635）
- 中心下发的 KV 机制增加 Kubernetes Pod 日志（在 annotation 上配置 KV）和指标采集（在 KubernetesPrometheus 采集器 conf 中配置 KV）支持（#2635）
- 其它调整（#2663/#2651/#2646/#2627/#2624/#2564/#2598/#2422）

---

## 1.72.0(2025/04/23) {#cl-1.72.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-1.72.0-new}

- 新增 Windows Remote 采集器，支持通过 SNMP/WMI 远程采集 Windows 主机的基础信息（#2591）
- 新增主要 Kubernetes 对象变更采集（#2514）
- DataKit HTTP API 新增 RUM 环境变量 API（#2622）

### 问题修复 {#cl-1.72.0-fix}

- 修复 `LoggingSourceMultilineMap` 配置未生效问题（#2625）

### 功能优化 {#cl-1.72.0-opt}

- 主流数据库采集器中，自定义指标采集支持设置单独的采集间隔（#2604）
- 日志采集中，默认日志等级从 `unkown` 改为 `info`（#2628）
- Kubernetes 中主机对象采集新增云同步禁用环境变量（#2631）
- 其它调整（#2564/#2603）

---

## 1.71.0(2025/04/10) {#cl-1.71.0}
本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-1.71.0-new}

- Pyroscope 新增 Rust 语言支持（该功能需较新版本底座配套支持）(#2602）

### 问题修复 {#cl-1.71.0-fix}

- 修复 monitor 某些情况下可能导致崩溃的问题（#2610）
- 修复 APM 自动注入失败问题（#2607）
- 部分采集器自带的日志采集中补全日志长度自动分段，避免长日志丢失（#2613）
- 修复拨测采集器自定义 tag 无法上报的问题（#2616）

### 功能优化 {#cl-1.71.0-opt}

- DataKit 上传的数据包请求 HTTP 头中增加 X-Pkg-ID，用于数据包追踪（#2587）
- Kubernetes event 采集的数据中新增 `source_host/source_component` 字段（#2606）
- DDTrace 资源目录采集中将用户自定义注入的 tag 提到一级字段，便于做数据分流（#2609）
- 优化 DDTrace 采样策略（#2614）
- WAL 磁盘缓存允许部分数据分类在磁盘写满的情况下不丢弃数据（#2620）
- Profile 和 RUM session replay 数据增加 global tag 便于做分流（#2621）
- eBPF 采集增加更多 Kubernetes 标签，如 `cronjob/daemonset/statefulset` 等（#2571）
- 其它优化（#2615）

---

## 1.70.0(2025/03/26) {#cl-1.70.0}

本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-1.70.0-new}

- KubernetesPrometheus 新增 up 指标（#2577）

### 问题修复 {#cl-1.70.0-fix}

- 修复 Pod stdout 日志屏蔽采集，在某些情况下无效的问题（#2570）
- 优化超长（超过最大允许的 HTTP Post 长度）多行日志的处理（#2572）
- 修复 OpenTelemetry 在接收前端推送的 trace 数据时的跨域问题（#2592）
- 修复 APM 自动注入失效问题（#2594）
- 修复磁盘采集器获取用量失败的问题（#2597）
- 修复 Zipkin 采集器处理 `application/json; charset=utf-8` 问题（#2599）

### 功能优化 {#cl-1.70.0-opt}

- SQLServer 采集器增加 2008 版本支持（#2584）
- 数据库采集器（MySQL/Oracle/PostgreSQL/SQLServer）新增指标屏蔽功能（部分指标不予采集以缓解采集本身给数据库带来的压力），同时对采集过程中的 SQL 执行消耗做了指标记录（#2579）
- DDTrace 采集的资源目录中新增用户自定义的 tag（#2593）
- NFS 采集器增加读写延时指标（#2601）
- 修复 lsblk 采集器内存泄漏问题（!3458）

---

## 1.69.1(2025/03/18) {#cl-1.69.1}

本次发布属于 hotfix 修复，内容如下：

### 问题修复 {#cl-1.69.1-fix}

- 修复 Docker 容器 CPU 采集有误问题（#2589）
- 修复拨测采集器多步拨测的脚本执行导致的内存泄露问题（#2588）
- 优化多步拨测错误信息（#2567）
- 部分文档更新（#2590）

---

## 1.69.0(2025/03/12) {#cl-1.69.0}
本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-1.69.0-new}

- APM 自动注入增加注入 statsd 支持（#2573）
- Pipeline 新增 key event 类数据的处理（#2585）

### 问题修复 {#cl-1.69.0-fix}

- 修复主机重启后 `host_ip` 获取不到的问题（#2543）

### 功能优化 {#cl-1.69.0-opt}

- 优化进程采集器，增加若干跟进程有关的指标（#2366）
- DDTrace 优化 trace-id 字段的处理（#2569）
- OpenTelemetry 采集中增加 `base_service` 字段（#2575）
- 调整 WAL 默认设置，worker 数默认改成 CPU 限额核心数 * 8，同时安装/升级阶段支持指定 worker 数以及磁盘缓存大小（#2582）
- DataKit 容器环境下运行时，移除 pid 检测（#2586）

### 兼容调整 {#cl-1.69.0-brk}

- 优化磁盘采集器，默认屏蔽一些文件系统类型以及挂载点（#2566）

    调整磁盘指标采集，同时更新了主机对象中的磁盘列表采集，主要有如下差异：

    1. 新增了挂载点忽略选项：该调整主要是为了优化 Kubernetes 中 DataKit 获取磁盘列表时，过滤掉一些不必要的挂载点，比如 ConfigMap 配置挂载（`/usr/local/datakit/.*`）和 Pod 日志采集导致的挂载（`/run/containerd/.*`）；同时避免了新增的无效时间线（这些新增的时间线主要是挂载点不同导致的）。
    1. 新增文件系统忽略选项：对一些不太需要采集的文件系统（比如 `tmpfs/autofs/devpts/overlay/proc/squashfs` 等）默认做了忽略
    1. 主机对象采集中，也和 disk 指标采集做了同等的默认忽略策略。

    这样调整之后，时间线能大幅度减少，同时，我们在配置监控的时候，也更好理解，避免了挂载点繁多带来的困扰。


---

## 1.68.1(2025/02/28) {#cl-1.68.1}

本次发布属于 hotfix 修复，内容如下：

### 问题修复 {#cl-1.68.1-fix}

- 修复 OpenTelemetry 指标采集内存消耗问题（#2568）
- 修复 eBPF 解析 PostgreSQL 协议导致的崩溃问题（!3420）

---

## 1.68.0(2025/02/27) {#cl-1.68.0}
本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-1.68.0-new}

- 新增多步拨测功能（#2482）

### 问题修复 {#cl-1.68.0-fix}

- 修复日志采集多行缓存清理问题（!3419）
- 修复 xfsquota 默认配置问题（!3419）

### 功能优化 {#cl-1.68.0-opt}

- Zabbix Exporter 采集器增加低版本（v4.2+）兼容（#2555）
- Pipeline 处理日志时提供了 `setopt()` 函数来定制化日志等级的处理（#2545）
- OpenTelemetry 采集器在采集直方图（Histogram）类型的指标时，默认将其转换成 Prometheus 风格的直方图（#2556）
- 调整主机安装 DataKit 时的 CPU 限额方式，新装的 DataKit 默认使用基于 CPU 核心数的 limit 机制（#2557）
- Proxy 采集器增加来源 IP 白名单机制（#2558）
- Kubernetes 容器和 Pod 指标采集允许针对 namespace/image 等方式来进行定向采集（#2562）
- Kubernetes 容器和 Pod 的内存/CPU 补全基于 Limit 和 Request 的百分比采集（#2563）
- AWS 云同步新增 IPv6 支持（#2559）
- 其它问题修复（!3418/!3416）

### 兼容调整 {#cl-1.68.0-brk}

- OpenTelemetry 指标收集时，调整了指标集名字，原来的 `otel-service` 改成了 `otel_service`（!3412）

---

## 1.67.0(2025/02/12) {#cl-1.67.0}
本次发布属于迭代发布，主要有如下更新：

### 新加功能 {#cl-1.67.0-new}

- KubernetesPrometheus 支持采集时增加 HTTP header 设置，顺便支持通过字符串方式配置 bearer token（#2554）
- 增加 xfsquota 采集器（#2550）
- AWS 云同步增加 IMDSv2 支持（#2539）
- 新增 Pyroscope 采集器用于采集基于 Pyroscope 的 Java/Golang/Python Profiling 数据（#2496）

### 问题修复 {#cl-1.67.0-fix}
### 功能优化 {#cl-1.67.0-opt}

- 完善 DCA 配置有关的文档（#2553）
- OpenTelemetry 采集支持提取 event 字段为一级字段（#2551）
- 完善 DDTrace-Golang 文档，增加编译时插桩说明（#2549）

---

## 1.66.2(2025/01/17) {#cl-1.66.2}

本次发布属于 hotfix 修复，同时增加一些细节功能。内容如下：

### 问题修复 {#cl-1.66.2-fix}

- 修复 Pipeline 调试接口兼容性问题（!3392）
- 修复 UDS 监听问题（#2544）
- UOS 镜像增加 `linux/arm64` 支持（#2529）
- 修复 prom v2 采集器中 tag 优先级问题（#2546）以及 Bearer Token 问题（#2547）

---

## 1.66.1(2025/01/10) {#cl-1.66.1}

本次发布属于 hotfix 修复，同时增加一些细节功能。内容如下：

### 问题修复 {#cl-1.66.1-fix}

- 修复 prom v2 采集器时间戳精度问题（#2540）
- 修复 PostgreSQL index 这个 tag 跟 DQL 关键字冲突问题（#2537）
- 修复 SkyWalking 采集中 `service_instance` 字段缺失问题（#2542）
- 移除 OpenTelemetry 中无用配置字段，修复部分指标单位 tag（`unit`）缺失问题（#2541）

---

## 1.66.0(2025/01/08) {#cl-1.66.0}

本次发布为迭代发布，主要更新内容如下：

### 新功能 {#cl-1.66.0-new}

- 增加 KV 机制，支持通过拉取更新采集配置（#2449）
- 任务下发功能中，存储类型增加 AWS/华为云存储支持（#2475）
- 新增 [NFS 采集器](../integrations/nfs.md)（#2499）
- Pipeline 调试接口的测试数据支持更多 HTTP `Content-Type`（#2526）
- APM Automatic Instrumentation 新增 Docker 容器支持（#2480）

### 问题修复 {#cl-1.66.0-fix}

- 修复 OpenTelemetry 采集器无法接入 micrometer 数据的问题（#2495）

### 功能优化 {#cl-1.66.0-opt}

- 优化磁盘指标采集和对象中的磁盘采集（#2523）
- 优化 Redis slow log 采集，在 slow log 中新增客户端信息。同时，slow log 对低版本（<4.0）的 Redis（如 Codis）做了选择性支持（#2525）
- 调整 KubernetesPrometheus 采集器在采集指标过程中的错误重试机制，当目标服务短暂不在线时不再将其剔除采集（#2530）
- 优化 PostgreSQL 采集器默认配置（#2532）
- KubernetesPrometheus 采集的 Prometheus 指标，新增指标名裁剪配置入口（#2533）
- DDTrace/OpenTelemetry 采集器支持主动提取 `pod_namespace` 这个 tag（#2534）
- 完善日志采集 scan 机制，强制增加一个 1min 的 scan 机制，避免极端情况下的日志文件遗漏（#2536）

---

:material-bullhorn-outline: DDTrace 是由 Datadog 发起并开源的链路追踪项目，相关著作权归 Datadog 及其他贡献者所有。<<<custom_key.brand_name>>>支持 DDTrace 的数据上报，具体使用遵循相应项目的开源许可证。
