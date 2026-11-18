# DataKit 1.x / 2.x 探针注册与历史回收覆盖

核对日期：2026-11-17（Asia/Shanghai）。首次检查本地 212 个 1.x / 2.x 正式 tag，
检查范围包含旧目录 `plugins/externals/ebpf`、新目录 `internal/plugins/externals/ebpf`
及其实际使用的注册库。全 tag 比对用于定位实现变更，代表版本再逐项核对注册、卸载和命名。
它不是 212 个版本的运行测试；二进制测试和内核验证范围另见 `LIFECYCLE.md`。
本次重点复核 182 个 1.x 正式 tag（1.2.0–1.94.2）的实际调用者及三段 SDK 命名实现。
实现继续放在当前 2.x DK：升级后的 DK 负责历史迁移，不修改或回补 dev1.x。

## 结论

- 1.16 的残留纳入历史迁移，但不能用 `dknf_` 规则识别；它使用旧 DataDog 管理库。
- uprobe 必须检查：Bash、OpenSSL/libcrypto 和 Go runtime 都有用户态探针。
- 历史 SDK 命名有非空 UID，不能只匹配 `__PID`。本次补齐了带 UID 的内核/用户探针，
  以及旧内核 maxactive 兼容流程可能留下的 `kprobes/r_<函数>_0`。
- 非空 UID、空 UID、随机组和兼容临时名都不是唯一的 DK 归属凭证。
  小量通用名称保留；符合历史 DK 注册特征的候选总量达到启动阈值时可回收，仍需进程和在用保护。

## 按注册实现区分版本

表中名字均指进入 tracefs 的情况；PMU 成功时不生成这些动态事件记录。
`PID` 指创建采集器使用的 PID 编号，不是被观测业务进程的 PID。

PMU 只需要正常的 link/perf FD 关闭，不做历史探针扫描；DK 当前使用方式下进程退出后
由内核释放相应引用。销毁要求最后一个相关引用释放，FD 被复制、继承或转交时不能仅凭
创建者退出判断；CLOEXEC 只覆盖 exec。tracefs fallback 还会创建持久的动态事件定义，需要 SDK 显式注销，
强杀后再由父进程或下次启动回收。统一前缀只作用于 fallback，不改变 PMU 的选择。
现有非零 maxactive 容量仍保留，不为强制使用 PMU 而改成零。

| 本地 tag / 基线 | 注册实现 | tracefs 命名 |
| --- | --- | --- |
| 1.2.0–1.17.0，含 1.16.0/1.16.1 | `DataDog/ebpf/manager`；k/u 直接写 tracefs | `kprobes/<p或r>_<函数>_<UID>_<PID>`、`uprobes/<p或r>_<函数>_<UID>_<PID>`；UID 可为空 |
| 1.17.1–1.92.1，含 1.26/1.28 | `DataDog/ebpf-manager`；按 attach method / maxactive 选择 PMU 或 tracefs | 同上；函数/UID 可被截断和字符替换；PID 可从 `HOST_PROC/self` 获取 |
| 1.93.0–1.94.2、2.0.0–2.14.3 | cilium + bpfutil；优先 PMU，必要时 fallback | kprobe/uprobe 均可能为 `ebpf_<16位hex随机串>/<符号>` |
| 2.15.0–2.16.1 | 仍是 cilium + bpfutil，部分组件设置 prefix | netflow：`dknf_<PID>_<随机串>/<符号>`；APIFlow 内核探针：`datakit_api_order_<随机串>/<符号>`；其他未设置 prefix 的 k/u 仍可为 `ebpf_…` |
| 本次修改前的主线基线 `7e15895a`（CI_VERSION 2.18.0） | netflow 已增加 namespace 归属和局部启动清理 | netflow：`dknf_<PID>_n<namespace>_<随机串>`；没有统一覆盖 APIFlow 和全部 uprobe |
| 本地修复分支 `3371-fix-ebpf-lifecycle` | kprobe/uprobe 统一注册和回收 | `dk1_<proc视图namespace>_<该视图PID>_<启动ticks>_<组件>_<挂载序号>_<随机串>/<符号>` |

版本范围只表示本地现有 tag 的源码比较结果。早期版本功能较少，不代表每个版本都会注册
后文所有候选程序。`r128:` / `r4096:` 中的数字是 kretprobe maxactive，不能据此识别 DK 版本。

## 注册哪些类别

| 组件 | 注册对象及代表目标 | 是否可能出现在动态事件文件 |
| --- | --- | --- |
| 网络 netflow / APIFlow | TCP/UDP 的 send、recv、connect、accept、close、重传、状态转换等；如 `tcp_sendmsg`、`tcp_recvmsg`、`udp_recvmsg`、`tcp_v4_connect` | kprobe/kretprobe fallback 在 `kprobe_events` |
| conntrack / offset / 诊断 | conntrack 插入/删除、getsockopt、版本/偏移探测及网络诊断目标；按内核和功能选择 | kprobe/kretprobe fallback 在 `kprobe_events`，有些仅初始化期间存在 |
| Bash history | `/bin/bash` 的 `readline` 返回探针 | uretprobe fallback 在 `uprobe_events` |
| OpenSSL TLS | 1.16 有 `SSL_read` entry/return、`SSL_write`、`SSL_shutdown`、`SSL_set_fd`、`SSL_set_bio`；2.16 增加 read/write 返回及 `_ex`、`SSL_free`、`SSL_new` 等，按符号可用性选择 | 每个被跟踪库文件可以产生多条 uprobe/uretprobe，fallback 在 `uprobe_events` |
| libcrypto | `BIO_new_socket` entry/return；后续还有 `BIO_free` | uprobe/uretprobe fallback 在 `uprobe_events` |
| Go runtime | `runtime.execute`，对应程序 `uprobe__go_runtime_execute`；随跟踪的可执行文件/进程注册和卸载 | uprobe fallback 在 `uprobe_events` |
| 进程/系统调用/网络 tracepoint | `sched_process_*`、`sys_enter_*` / `sys_exit_*`、socket 状态、skb 等 | 使用已有 tracepoint；不向这两份动态事件列表创建定义 |
| socket filter 等 FD / link 附着 | 包采集、host peer、NAT、诊断等，随版本和功能变化 | 由句柄/FD 生命周期释放，不靠删除 kprobe/uprobe 定义处理 |

实际数量受采集器开关、TLS 库数量、Go 可执行文件数量、IPv6/UDP 配置、内核可用符号、
PMU 能力和运行时动态注册影响。源码候选函数数量不能直接换算为每次启动注册数量。
之前 2.16 实测的 19 条只代表当时那组配置，不能套到全部 1.x/2.x。

## 旧名字举例

```text
# 空 UID：早期 Bash / 网络探针
r:kprobes/r_udp_recvmsg__1 udp_recvmsg+0
r:uprobes/r_readline__123 /bin/bash:0x123

# 非空 UID：TLS / Go 动态探针、APIFlow 内核探针
p:uprobes/p_SSL_write_2r0hspz0u4u21_42 /lib/libssl.so:0x123
p:uprobes/p_runtime_execute_3a74n6j2l_42 /app/server:0x123
p:kprobes/p_tcp_close_tcp_close_apiflow_42 tcp_close+0

# 旧内核 maxactive 兼容的临时自动命名（没有创建者 PID）
r:kprobes/r_tcp_recvmsg_0 tcp_recvmsg+0

# cilium tracefs fallback：entry/return 都可能有，包含 uprobe
p:ebpf_0123456789abcdef/SSL_write /lib/libssl.so:0x123
r128:ebpf_0123456789abcdef/udp_recvmsg udp_recvmsg+0
```

这些是格式示例，偏移和 UID 不是现场实测值。旧 TLS / Go 的 UID 来自路径等信息的哈希
base36 编码；cilium 组后缀是每次注册生成的 16 位随机十六进制串。
旧 SDK 会把 `.` 等字符转换成 `_`，函数和 UID 里也可能有下划线，不能按固定下划线位置拆分。
历史 PID 没有启动时间和完整命名空间信息，不单独拿它在容器 `/proc` 查询后就判为已死。

## 原版本会清理什么

| 实现 | 正常退出/卸载 | 跨进程重启的历史回收 |
| --- | --- | --- |
| 旧 DataDog 管理库 | `Stop` / `DetachHook` / 底层 detach 关闭 perf FD，并显式注销已持有的 k/u 事件 | 没有统一的历史探针扫描；强杀跳过用户态卸载 |
| 1.16、1.26、1.92 的 Bash Run 路径 | 已核对的 Run 取消分支仅关闭 stopCh，没有调用该局部 manager 的 Stop | 不能假定 Bash 的正常退出都会执行显式 uprobe 注销 |
| cilium + bpfutil，至 2.16.1 | Runtime Close/Shutdown 和动态 DetachHook 对当前持有的 link 执行 Close；tracefs 需要 SDK 显式删除 | 没有覆盖所有旧 k/u 名称的统一历史扫描；SIGKILL/OOM 仍可遗留 |
| 本次修改前的 2.18 主线基线 | 保留 Runtime 正常卸载 | `CleanupStaleKprobes("dknf")` 仅扫描 kprobe_events、匹配 dknf，读取上限 1 MiB；不会完整回收 APIFlow、通用 ebpf 组及 uprobe |

“关闭 FD 会停止当前程序附着”和“注销 tracefs 动态事件定义”是两步。
本次的历史回收针对后者；不会删除系统内置 tracepoint，也不会全局删除其他工具的 BPF 对象。

## 修复分支现在会清理什么

| 对象 | 默认自动回收 | 显式历史迁移 |
| --- | --- | --- |
| `dk1_…` 新归属格式的 k/u | 在匹配的 procfs 编号视图中核对 PID + 启动时间，确认原进程退出后回收 | 不需要额外授权参数 |
| `dknf_<PID>_…`、带 namespace 的 dknf、`datakit_api_order_…` | 有足够可靠的进程证据才回收；证据不足计为 unknown，活跃归属保留 | 提供完整宿主机进程视图；旧无 namespace 名称要求没有其他 DK eBPF 采集器运行 |
| `ebpf_<16位hex>/…`，包含 k/u | 小量/未知定义计为 ambiguous；历史 DK 兼容候选总量达到阈值时可自动回收 | 确认匹配候选属于 DK、停止相关采集器并禁用重启后，`--legacy-generic --apply` |
| `kprobes` / `uprobes` 下 `<p或r>_<函数>_<UID>_<PID>`，包含空 UID / TLS / Go / APIFlow UID | 同上；本次补齐非空 UID，suffix 从末尾解析 | 同上；不能据此把所有旧 SDK 名称自动认定为 DK |
| 兼容临时名 `kprobes/r_<函数>_0` | 同上；无创建者身份 | 同上；也可能来自其他工具，需人工确认 |
| 无法识别/无法确认属于 DK 的其他名称 | 保留 | 不通过模糊前缀或清空整个文件来删除 |

两个动态事件文件都会处理；原生路径、debugfs、`/rootfs`、`/host` 等别名去重。
新 2.x 默认历史 DK 兼容的独立候选总量至少 200 条时尝试启动回收。
`legacy_probe_cleanup_threshold` 调整累计阈值，0 禁用。上游 Linux 3.10.10+ 及标准 EL7 x86_64
`3.10.0-123` 起的内核可使用此策略。其他旧或未知内核保留并报错。回收仍要求完整宿主进程视图、
没有其他 DK 采集器运行，并检查启用状态和内核引用。
这不等于证明归属；其他 SDK 用户相同的大量闲置定义可能被纳入，共存场景可禁用或提高阈值。
先完整盘点再逐条删除，支持进度、中断重跑。已退出且尚未 reap 的单线程僵尸可回收；
仅主线程变僵尸、工作线程仍运行时保留。所有入口在删除前共用 enable 检查，
仍启用的条目保留并计为 enabled；状态不可读时不删除。enable=0 仍不能证明没有 perf 引用，
被内核以 EBUSY 拒绝的条目保留并统计。释放使用方后可重试，不主动禁用其他使用方。
不能把所有旧内核的删除保护视为一致；历史回收已有 x86_64 Linux 4.4.0 首版及两架构 5.4 验证，
包括 kernel/user 的 disabled perf FD；CentOS 7 `3.10.0-1160.el7.x86_64` 也通过相同回收夹具。
另外在 CentOS 7 `3.10.0-123` 和 `3.10.0-1160` 容器布局中，通过 `/rootfs` 实测缺少 `NSpid` 时回收 1.x 风格残留。
真实事件包含空 UID 的 UDP kretprobe 和 readline uretprobe、带 UID 的 TLS/APIFlow、兼容临时名及晚期随机组。
默认阈值下共回收 998 条，启用、perf 引用和外部事件保留。使用的是旧版命名和注册格式夹具。
完整内核边界见 [兼容性说明](KERNEL_COMPATIBILITY.md)。
归属核对要求读取方使用已确认的零 boottime 偏移视图；非零或无法确认的 time namespace
会报错并保留，不能用不可比的启动时间证明原进程已退出。

新命令不是旧正式 1.16/2.16 二进制自带的功能。需使用本修复分支构建产物或包含该变更的发布版本。
操作步骤见 [生命周期与清理说明](LIFECYCLE.md#运维说明)。

## 验证范围

- 本地 212 个正式 tag 做源码比较，代表版本检查了 SDK 命名、调用者和卸载路径。
- Linux 5.4 隔离虚拟机中创建 11 条混合历史格式的真实事件，包含 kprobe、uprobe、
  空 UID、TLS/Go UID、APIFlow UID 和兼容临时名；rootfs 别名同时存在。
- 默认只删除 3 条能确认的 DK 命名，保留 8 条通用候选；显式迁移后删除其余 8 条，
  再次执行删除数为 0。这验证了命名识别、删除指令、策略和幂等性。
- 这些 1.x 格式事件根据旧源码手动构造，没有运行真实 1.16 完整二进制。
- arm64 Linux 5.4.250 独立虚拟机中，旧 manager / cilium 格式的 kprobe、uprobe
  共 4 条在启用时由共享回收入口保留并计为 enabled=4，停用后回收 4 条，再次执行为 0。
- 真实 2.16 二进制强杀留下的 19 条、更新后多次重启不增长及父子进程生命周期也已通过。
- PMU 专项验证覆盖 kernel/user 的 entry/return 四种探针：注册新增 4 个 perf FD，
  tracefs 列表不变；Close 后 FD 数量恢复基线，全程不调用历史回收。

## 关键源码

- [1.16 名称生成和 k/u 注册/删除](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/1.16.0/vendor/github.com/DataDog/ebpf/manager/utils.go#L177)
- [1.16 TLS UID 和动态挂载](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/1.16.0/internal/plugins/externals/ebpf/sysmonitor/dynamic_lib.go#L47)
- [1.16 Bash 取消路径](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/1.16.0/internal/plugins/externals/ebpf/bashhistory/bash_history.go#L155)
- [1.26 名称生成、截断和删除](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/1.26.0/vendor/github.com/DataDog/ebpf-manager/utils.go#L189)
- [1.26 创建者 PID 的选择](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/1.26.0/vendor/github.com/DataDog/ebpf-manager/utils.go#L633)
- [1.93 直接使用 cilium 的注册入口](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/1.93.0/internal/plugins/externals/ebpf/internal/bpfutil/session_linux.go)
- [2.16 fallback 随机组](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2.16.0/vendor/github.com/cilium/ebpf/link/kprobe.go#L324)
- [2.16 APIFlow 内核 prefix / TLS 符号](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2.16.0/internal/plugins/externals/ebpf/internal/l7flow/l7flow.go#L193)
- [2.16 netflow prefix](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2.16.0/internal/plugins/externals/ebpf/internal/netflow/utils.go#L1405)

## 代表版本候选程序明细

下面按源码中的注册声明列出候选程序 ID / section 字符串，用于检查覆盖。
它们包括互斥的内核版本适配和可选功能，不表示一台主机同时附着全部程序；
程序 ID 也不一定等于最终内核符号（还有 HookFuncName / KernelSymbol / ELF offset 解析）。
已排除测试文件和纯前缀字符串；完整 tag 结果另存 `probe-history-audit.json`。

### 1.16.0

**kprobe**：`kprobe/__nf_conntrack_hash_insert`、`kprobe/do_sendfile`、`kprobe/inet6_bind`、`kprobe/inet_bind`、`kprobe/inet_csk_listen_stop`、`kprobe/ip_make_skb`、`kprobe/nf_ct_delete`、`kprobe/sock_common_getsockopt`、`kprobe/sockfd_lookup_light`、`kprobe/tcp_cleanup_rbuf`、`kprobe/tcp_close`、`kprobe/tcp_getsockopt`、`kprobe/tcp_retransmit_skb`、`kprobe/tcp_sendmsg`、`kprobe/tcp_set_state`、`kprobe/tcp_v6_connect`、`kprobe/udp_destroy_sock`、`kprobe/udp_recvmsg`。

**kretprobe**：`kretprobe/do_sendfile`、`kretprobe/inet6_bind`、`kretprobe/inet_bind`、`kretprobe/inet_csk_accept`、`kretprobe/sock_common_getsockopt`、`kretprobe/sockfd_lookup_light`、`kretprobe/tcp_v6_connect`、`kretprobe/udp_recvmsg`。

**uprobe**：`uprobe/BIO_new_socket`、`uprobe/SSL_read`、`uprobe/SSL_set_bio`、`uprobe/SSL_set_fd`、`uprobe/SSL_shutdown`、`uprobe/SSL_write`。

**uretprobe**：`uretprobe/BIO_new_socket`、`uretprobe/SSL_read`、`uretprobe/readline`。

**tracepoint**：`tracepoint/syscalls/sys_enter_close`、`tracepoint/syscalls/sys_enter_read`、`tracepoint/syscalls/sys_enter_readv`、`tracepoint/syscalls/sys_enter_recvfrom`、`tracepoint/syscalls/sys_enter_sendfile64`、`tracepoint/syscalls/sys_enter_sendto`、`tracepoint/syscalls/sys_enter_write`、`tracepoint/syscalls/sys_enter_writev`、`tracepoint/syscalls/sys_exit_read`、`tracepoint/syscalls/sys_exit_readv`、`tracepoint/syscalls/sys_exit_recvfrom`、`tracepoint/syscalls/sys_exit_sendfile64`、`tracepoint/syscalls/sys_exit_sendto`、`tracepoint/syscalls/sys_exit_write`、`tracepoint/syscalls/sys_exit_writev`。

### 1.26.0

**kprobe**：`kprobe___nf_conntrack_hash_insert`、`kprobe__do_sendfile`、`kprobe__inet6_bind`、`kprobe__inet_bind`、`kprobe__inet_csk_listen_stop`、`kprobe__ip_make_skb`、`kprobe__nf_ct_delete`、`kprobe__sock_common_getsockopt`、`kprobe__sockfd_lookup_light`、`kprobe__tcp_cleanup_buf`、`kprobe__tcp_close`、`kprobe__tcp_getsockopt`、`kprobe__tcp_retransmit_skb`、`kprobe__tcp_sendmsg`、`kprobe__tcp_set_state`、`kprobe__tcp_v6_connect`、`kprobe__udp_destroy_sock`、`kprobe__udp_recvmsg`。

**kretprobe**：`kretprobe__do_sendfile`、`kretprobe__inet6_bind`、`kretprobe__inet_bind`、`kretprobe__inet_csk_accept`、`kretprobe__sockfd_lookup_light`、`kretprobe__tcp_v6_connect`、`kretprobe__udp_recvmsg`。

**uprobe**：`uprobe__BIO_new_socket`、`uprobe__SSL_read`、`uprobe__SSL_set_bio`、`uprobe__SSL_set_fd`、`uprobe__SSL_shutdown`、`uprobe__SSL_write`、`uprobe__go_runtime_execute`。

**uretprobe**：`uretprobe__BIO_new_socket`、`uretprobe__SSL_read`、`uretprobe__readline`。

**tracepoint**：`tracepoint__sched_process_exec`、`tracepoint__sched_process_exit`、`tracepoint__sched_process_fork`、`tracepoint__sys_enter_read`、`tracepoint__sys_enter_readv`、`tracepoint__sys_enter_recvfrom`、`tracepoint__sys_enter_sendfile64`、`tracepoint__sys_enter_sendto`、`tracepoint__sys_enter_write`、`tracepoint__sys_enter_writev`、`tracepoint__sys_exit_read`、`tracepoint__sys_exit_readv`、`tracepoint__sys_exit_recvfrom`、`tracepoint__sys_exit_sendfile64`、`tracepoint__sys_exit_sendto`、`tracepoint__sys_exit_write`、`tracepoint__sys_exit_writev`。

**socket**：`socket__packet_tcp_header`。

### 2.14.0

**kprobe**：`kprobe___nf_conntrack_confirm`、`kprobe___nf_conntrack_hash_insert`、`kprobe__do_sendfile`、`kprobe__inet6_bind`、`kprobe__inet_bind`、`kprobe__inet_csk_listen_stop`、`kprobe__ip6_make_skb`、`kprobe__ip_make_skb`、`kprobe__nf_conntrack_hash_check_insert`、`kprobe__nf_ct_delete`、`kprobe__sched_getaffinity`、`kprobe__sock_common_getsockopt`、`kprobe__sockfd_lookup_light`、`kprobe__tcp_cleanup_buf`、`kprobe__tcp_close`、`kprobe__tcp_getsockopt`、`kprobe__tcp_retransmit_skb`、`kprobe__tcp_sendmsg`、`kprobe__tcp_set_state`、`kprobe__tcp_v6_connect`、`kprobe__udp_destroy_sock`、`kprobe__udp_recvmsg`。

**kretprobe**：`kretprobe__do_sendfile`、`kretprobe__inet6_bind`、`kretprobe__inet_bind`、`kretprobe__inet_csk_accept`、`kretprobe__sockfd_lookup_light`、`kretprobe__tcp_v6_connect`、`kretprobe__udp_recvmsg`。

**uprobe**：`uprobe__BIO_new_socket`、`uprobe__SSL_read`、`uprobe__SSL_set_bio`、`uprobe__SSL_set_fd`、`uprobe__SSL_shutdown`、`uprobe__SSL_write`、`uprobe__go_runtime_execute`。

**uretprobe**：`uretprobe__BIO_new_socket`、`uretprobe__SSL_read`、`uretprobe__readline`。

**tracepoint**：`tracepoint__sched_process_exec`、`tracepoint__sched_process_exit`、`tracepoint__sys_enter_read`、`tracepoint__sys_enter_readv`、`tracepoint__sys_enter_recvfrom`、`tracepoint__sys_enter_sendfile64`、`tracepoint__sys_enter_sendto`、`tracepoint__sys_enter_write`、`tracepoint__sys_enter_writev`、`tracepoint__sys_exit_read`、`tracepoint__sys_exit_readv`、`tracepoint__sys_exit_recvfrom`、`tracepoint__sys_exit_sendfile64`、`tracepoint__sys_exit_sendto`、`tracepoint__sys_exit_write`、`tracepoint__sys_exit_writev`。

**socket**：`socket__host_peer_filter`、`socket__packet_tcp_header`。

### 2.16.0

**kprobe**：`kprobe___kfree_skb`、`kprobe___nf_conntrack_confirm`、`kprobe___nf_conntrack_hash_insert`、`kprobe__diagnostic_syn`、`kprobe__do_tcp_sendpages`、`kprobe__ip6_append_data`、`kprobe__ip6_flush_pending_frames`、`kprobe__ip6_make_skb`、`kprobe__ip_append_data`、`kprobe__ip_make_skb`、`kprobe__nf_conntrack_free`、`kprobe__nf_conntrack_hash_check_insert`、`kprobe__nf_ct_delete`、`kprobe__sk_destruct`、`kprobe__sock_common_getsockopt`、`kprobe__tcp_cleanup_rbuf`、`kprobe__tcp_close`、`kprobe__tcp_connect`、`kprobe__tcp_done`、`kprobe__tcp_finish_connect`、`kprobe__tcp_getsockopt`、`kprobe__tcp_getsockopt_diagnostics`、`kprobe__tcp_read_sock`、`kprobe__tcp_recvmsg`、`kprobe__tcp_reset`、`kprobe__tcp_retransmit_skb`、`kprobe__tcp_retransmit_timer`、`kprobe__tcp_send_active_reset`、`kprobe__tcp_send_probe0`、`kprobe__tcp_sendmsg`、`kprobe__tcp_sendmsg_locked`、`kprobe__tcp_sendpage`、`kprobe__tcp_sendpage_locked`、`kprobe__tcp_set_state`、`kprobe__tcp_splice_read`、`kprobe__tcp_v4_conn_request`、`kprobe__tcp_v4_connect`、`kprobe__tcp_v4_destroy_sock`、`kprobe__tcp_v6_conn_request`、`kprobe__tcp_v6_connect`、`kprobe__udp_destroy_sock`、`kprobe__udp_recvmsg`、`kprobe__udp_sendmsg`、`kprobe__udp_v6_push_pending_frames`、`kprobe__udpv6_destroy_sock`、`kprobe__udpv6_recvmsg`、`kprobe__udpv6_sendmsg`。

**kretprobe**：`kretprobe____skb_recv_udp`、`kretprobe__do_tcp_sendpages`、`kretprobe__inet_csk_accept`、`kretprobe__tcp_read_sock`、`kretprobe__tcp_recvmsg`、`kretprobe__tcp_sendmsg`、`kretprobe__tcp_sendmsg_locked`、`kretprobe__tcp_sendpage`、`kretprobe__tcp_sendpage_locked`、`kretprobe__tcp_splice_read`、`kretprobe__tcp_v4_connect`、`kretprobe__tcp_v4_syn_recv_sock`、`kretprobe__tcp_v6_connect`、`kretprobe__tcp_v6_syn_recv_sock`、`kretprobe__udp_recvmsg`、`kretprobe__udp_sendmsg`、`kretprobe__udpv6_recvmsg`、`kretprobe__udpv6_sendmsg`。

**uprobe**：`uprobe__BIO_free`、`uprobe__BIO_new_socket`、`uprobe__SSL_free`、`uprobe__SSL_read`、`uprobe__SSL_read_ex`、`uprobe__SSL_set_bio`、`uprobe__SSL_set_fd`、`uprobe__SSL_write`、`uprobe__SSL_write_ex`、`uprobe__go_runtime_execute`。

**uretprobe**：`uretprobe__BIO_new_socket`、`uretprobe__SSL_new`、`uretprobe__SSL_read`、`uretprobe__SSL_read_ex`、`uretprobe__SSL_set_fd`、`uretprobe__SSL_write`、`uretprobe__SSL_write_ex`、`uretprobe__readline`。

**tracepoint**：`tracepoint__inet_sock_set_state`、`tracepoint__netif_receive_skb`、`tracepoint__sched_process_exec`、`tracepoint__sched_process_exit`、`tracepoint__sys_enter_read`、`tracepoint__sys_enter_readv`、`tracepoint__sys_enter_recvfrom`、`tracepoint__sys_enter_sendfile64`、`tracepoint__sys_enter_sendto`、`tracepoint__sys_enter_socketcall`、`tracepoint__sys_enter_write`、`tracepoint__sys_enter_writev`、`tracepoint__sys_exit_read`、`tracepoint__sys_exit_readv`、`tracepoint__sys_exit_recvfrom`、`tracepoint__sys_exit_sendfile64`、`tracepoint__sys_exit_sendto`、`tracepoint__sys_exit_write`、`tracepoint__sys_exit_writev`、`tracepoint__tcp_destroy_sock`、`tracepoint__tcp_set_state`。

**socket**：`socket__diagnostic_header`、`socket__host_peer_filter`、`socket__nat_maintenance`、`socket__nat_prune`、`socket__packet_tcp_header`。
