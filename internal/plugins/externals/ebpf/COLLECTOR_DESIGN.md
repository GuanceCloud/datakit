# eBPF 采集器生命周期设计复核

复核日期：2026-11-17（Asia/Shanghai）。实现分支：`3371-fix-ebpf-lifecycle`。

## 设计结论

重构运行编排、资源所有权和失败回滚；沿用现有 BPF Runtime、采集/解析器、
有界队列和内存预算。所有组件不必实现一套新的公共插件框架，也不引入守护进程或数据库。

生命周期分成三个职责：

1. `bpfutil.Runtime` 持有 link、perf reader、map 和 program，处理注册、动态 hook、卸载及失败句柄。
2. `cmd/run` 持有本次采集器运行的组件，先取消工作，再按依赖逆序停止并等待，汇总错误。
3. `ebpflifecycle` 回收 tracefs 持久定义，供父进程、子进程和手动工具复用；PMU 不做历史扫描。

## 运行与退出

```mermaid
flowchart TD
    A[父进程管道和进程锁] --> B[恢复已确认的 tracefs 残留]
    B --> C[初始化发送器和共享元数据]
    C --> D[逐个启动组件并登记所有权]
    D --> E[运行]
    D -->|初始化失败| F[取消生产者]
    E -->|信号或资源限制| F
    F --> G[逆序停止组件并等待]
    G --> H[回收本次归属的 tracefs 残留]
    H --> I[排空发送器并关闭输出]
    I --> J[释放进程锁和监督管道]
```

运行上下文与发送器、共享元数据的存活期区分。取消生产者不等于它们已经停止，
必须完成 Close/Stop/Wait；进程元数据要保留至最终批次处理完毕，发送器最后关闭。
初始化失败也走同一条退出路径，已获取的资源立即有对应清理步骤。

父进程确认子进程退出后，只回收确认为该子进程所有的探针，保留 5 秒预算。
新子进程在注册探针前检查历史定义。可确认归属已退出的旧 DataKit 定义按归属回收；符合历史特征的
通用候选达到配置阈值时执行启发式回收，默认阈值为 200，设为 0 可禁用该策略。
独立通用工具与自动回收共用盘点、别名去重和安全写入。重复计数仅供诊断。

组件错误继续采用当前策略：进程追踪、TLS 等可选功能失败时报告不可用并保留其他采集；
必要网络能力失败仍按现有配置决定退出。统一生命周期不改变数据计算和功能开关语义。

## 此次确认的问题和修正

| 问题 | 处理 |
| --- | --- |
| ProbeWatcher 枚举进程失败却返回 nil | 返回实际错误，回滚已经获取的 runtime、取消函数和缓存 |
| Bash 在工作已取消时仍可能开始获取资源 | Run 开始检查取消，避免已取消的启动继续加载 runtime |
| 退出动作散布，部分停止错误被忽略 | 本次运行统一登记清理；取消后逆序执行，汇总带组件名的错误 |
| 共享 Catalog 随工作上下文过早关闭 | 为最终采集保留存活期，显式 Close 并等待解析循环结束 |
| /proc/PID/stat 启动时间受读取方 time namespace 影响 | 归属检查只接受已确认的零 boottime 偏移视图；特殊视图保留并报错，不猜测 PID 复用 |
| timens_offsets 对应 time_for_children，可能不同于当前线程 | 核对实际读取线程及其偏移所属命名空间，并固定读取线程 |
| 手动工具只拒绝字面量 `*`，`**` 等仍能选中全部名称 | 执行前要求 group/event 含明确名称片段；新增单测先复现，再验证隔离内核拒绝且事件保持不变（#3385） |

非零 boottime 偏移视图目前不支持启动/执行归属回收，应从零偏移视图运行。
这是一项明确的兼容限制，不声称完成了任意 time namespace 之间的启动时间换算。
缺少该功能的旧内核走兼容路径；Linux 5.4 完整父子进程回归已通过。

## 对前期判断的修正

- PMU 的销毁取决于最后一个相关引用释放。FD 被 dup、继承或转交后，创建者退出不代表引用已清零。
  CLOEXEC 防止 exec 后遗留，不会禁止 fork 时复制。当前 DK 未 pin/外借 perf 句柄，保留统一 Close。
- SDK 的 Close 报错后，不保证再次 Close 能重试 tracefs 注销；当前 SDK 会先把事件标为关闭。
  保留错误，最终退出、父进程或下次启动需要重新盘点 tracefs；不重试裸 FD 号。
- EBUSY 是内核的在用检查，不是 DK 归属证明；enable=0 也不是引用数为零。
- 4 万条定义不能等同于 4 万个活跃 BPF 程序。旧的禁用探针可能在相同地址有活跃探针时增加遍历开销，
  全部关闭后又可能停止触发。现场 CPU 降幅仍需结合 perf 热点和同负载对照归因。
- 19 条是某组 2.16 配置实测值。动态 TLS/Go 探针会随库、进程和配置变化，不能固定换算全部重启次数。
- 历史 probe 回收与 DataKit 用户态 OOM 分开验证；不能用内核残留直接解释主进程所有内存增长。

## 资源预算

保留现有队列字节/条目上限、map 容量和 perf/packet buffer 限制。当前自动 Go 内存预算已经区分
DataKit 子进程（cgroup 的 35%）与独立运行（70%），不再叠加一套自动预算系统。
显式 GOMEMLIMIT / 资源限制仍按当前优先级生效。Go 内存限制是软限制，且不覆盖所有 mmap/BPF 内存，
不能把它当成整个容器不会 OOM 的保证。父进程 OOM 仍须单独诊断。

## 验证与边界

- 统一退出：启动失败、取消发生在组件等待之前、逆序停止、错误继续汇总、重复/并发 Close。
- 进程探针：进程枚举失败和取消后的启动都必须返回错误并回滚。
- Catalog：工作上下文取消后最终批次仍可读元数据；显式 Close 等待循环和缓存退出。
- 内核：PMU 四类 hook 关闭、tracefs fallback、强杀、OOM 夹具、父进程死亡及历史迁移。
- 时钟：在隔离 time namespace 中加 300 秒，仍运行的父进程不能判为死；同时检查偏移文件所属视图。
- 历史名称及操作限制见 [PROBE_COVERAGE.md](PROBE_COVERAGE.md)，完整验证见 [LIFECYCLE.md](LIFECYCLE.md)。

2026-11-15 实测：全部 eBPF internal 单元测试、相关 race/vet 和仓库静态检查通过。
Linux 5.4.250 隔离 VM 中，真实 2.16 强杀残留 19 条，更新版本启动回收后持有 19 条，
两次强杀重启不增长，正常退出为 0；更新后的真实父进程确认子进程退出后回收 19 条，
观察到耗时 319 ms，随后重启维持 19 条。父进程 SIGTERM/SIGKILL 路径均通过。
这不是大量残留删除的耗时保证，也不是现场 OOM 已解决的证明。

2026-11-16 再次完整执行 Linux 5.4.250 隔离内核回归，包括新增的手动清理范围保护。
真实 2.16 残留迁移、两轮强杀重启、父进程退出、PMU/fallback、Bash/TLS/Go 以及部分启动失败均通过；
19/65 条实验基线保持不增长，正常退出均为 0。父进程本轮回收 19 条耗时 310 ms。
现场操作及验收门槛见 [灰度验收方案](CANARY.md)。

2026-11-17 已补齐独立 aarch64 Linux 5.4.250 内核执行，详情见 [arm64 验证](ARM64_LIFECYCLE.md)。
真实 2.16 强杀留下 19 条，更新版本迁移后及两轮强杀重启均为 19 条，正常退出为 0。
网络/HTTP/TLS/Go/Bash 组合强杀重启前后均为 66 条，正常退出与部分启动失败回滚均为 0。
真实父进程回收、父进程强杀、混合历史 kprobe/uprobe、rootfs、在用保护及 PMU/fallback 也通过。
测试使用 QEMU TCG，不是物理 arm64 主机的性能认证；宿主 tracefs 未改动。

同日又在用户授权的 Neoverse-N2 ARM 临时云主机（Linux 6.8.0-147）原生执行。
旧 2.16 IPv4 模式强杀后为 13 条，更新版迁移后及两轮强杀重启均为 15 条；组合采集器重启前后为 75 条。
正常退出、失败回滚与父进程强杀后均为 0。宿主 tracefs 恢复零基线，测试进程、挂载及临时目录均已清理。
Go 原生夹具限定到测试目标，避免追踪节点上的其他 Go 进程；生产实现未修改。

最终补测覆盖真实 Bash（2 条 readline 命令排空）、OpenSSL TLS 分组的部分注册回滚与重复发现、
Go exec 动态 uprobe 的目标退出和取消回收。网络、HTTP/TLS、Go tracing、Bash 同时启用时，
强杀前和重启后均为 65 条，正常退出为 0；真实 TLS 请求得到 HTTP 响应。
让最后启动的 Bash 缺少 readline 符号，已启动的网络和 HTTP/TLS 组件也能全部回滚，残留为 0。

现场根因验证还需要同负载下对比 eBPF 开关、残留清理前后的 CPU、probe 数量、slab 和 perf 热点。
本地内核试验只能证明机制和修复路径，不能代替现场全部性能归因。

## 一手资料

- [Linux perf kprobe/uprobe 销毁路径](https://github.com/torvalds/linux/blob/v5.4/kernel/trace/trace_event_perf.c#L269)
- [close：最后引用、错误处理](https://man7.org/linux/man-pages/man2/close.2.html)
- [perf_event_open：CLOEXEC](https://man7.org/linux/man-pages/man2/perf_event_open.2.html)
- [Linux 聚合探针遍历](https://github.com/torvalds/linux/blob/v5.4/kernel/kprobes.c#L1024)
- [Linux proc stat 的时钟偏移](https://github.com/torvalds/linux/blob/v6.6/fs/proc/array.c#L545)
- [Linux time_for_children 偏移文件](https://github.com/torvalds/linux/blob/v6.6/kernel/time/namespace.c#L345)
- [Go 取消函数不等待任务退出](https://pkg.go.dev/context#CancelFunc)
- [Go 软内存限制和非 Go 内存](https://go.dev/doc/gc-guide#Memory_limit)
