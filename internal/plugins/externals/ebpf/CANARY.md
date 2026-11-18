# eBPF 生命周期现场灰度验收

适用 !4309；这是执行方案，尚未在客户节点实施。探针生命周期、历史残留回收、
主进程 OOM 和 system CPU 分开记录结论。隔离 VM 通过不等于现场问题已经解决。

## 1. 先做只读基线

选一台灰度节点和一台配置、流量相近的对照节点，记录内核、CPU 架构、父子程序版本及 SHA256、
eBPF 开关、容器内存限制。升级必须同时包含 DataKit 和 datakit-ebpf。
变更前至少保留 30 分钟基线，变更后保持相同配置，观察至少 24 小时并覆盖业务高峰。

在拥有宿主机挂载的容器内指定实际路径；宿主机终端改成 `/proc` 和实际 tracefs 路径：

```bash
P=/rootfs/proc
T=/rootfs/sys/kernel/debug/tracing
test -r "$P/stat" && test -r "$T/kprobe_events" && test -r "$T/uprobe_events"

# 各控制文件只读一次；只选择一个实际挂载，避免与 tracing/rootfs 别名重复计数。
awk 'END { print "kprobe_definitions=" NR }' "$T/kprobe_events"
awk 'END { print "uprobe_definitions=" NR }' "$T/uprobe_events"
awk '/^(MemAvailable|Slab|SReclaimable|SUnreclaim):/ {print}' "$P/meminfo"
awk '$1 == "oom_kill" {print}' "$P/vmstat"

# 新版子程序只读归属盘点，预览最多 20 条，保留完整汇总及错误。
/usr/local/datakit/externals/datakit-ebpf cleanup --host-proc "$P"

# 按名称盘点全部定义和重复统计，默认只读。
/usr/local/datakit/externals/datakit-ebpf tracefs-cleanup --tracefs "$T"
```

不可读应记录错误，不记作 0。`vmstat` 的 oom_kill 是整台主机累计值，不等于 DK OOM 次数。
重复数量只作线索；干净的实验配置也有重复，不参与自动删除授权。

下面命令每 30 秒采一条主机 CPU，持续 30 分钟，只输出 60 条 CSV。
总时间取 user/nice/system/idle/iowait/irq/softirq/steal；guest 已包含在 user/nice 中，不重复相加。
保存每次窗口的结果，不用面板跨变更时间的 Avg 比较前后。

```bash
awk -v file="$P/stat" 'BEGIN {
  print "epoch,system_pct,irq_pct,softirq_pct"
  for (n=0; n<=60; n++) {
    if ((getline row < file) <= 0) exit 1
    close(file)
    split(row, f); total=0
    for (i=2; i<=9; i++) total+=f[i]
    if (n>0) {
      delta=total-prev
      if (delta<=0 || f[4]<sys || f[7]<irq || f[8]<soft) exit 1
      printf "%d,%.2f,%.2f,%.2f\n", systime(), 100*(f[4]-sys)/delta, 100*(f[7]-irq)/delta, 100*(f[8]-soft)/delta
    }
    prev=total; sys=f[4]; irq=f[7]; soft=f[8]
    if (n<60 && system("sleep 30") != 0) exit 1
  }
}' > cpu-baseline.csv
```

同时保留相同时间段的业务 QPS、连接率、DK/子程序 RSS、启动时间和退出日志。
容器重启和仅 eBPF 子进程重启分别计数；两者不是同一个指标。
Kubernetes 可按实际 namespace、Pod 和容器名执行以下只读命令，开始和结束各保存一次：

```bash
kubectl -n <namespace> get pod <pod> -o jsonpath='{.metadata.uid}{"\n"}{range .status.containerStatuses[*]}{.name}{" restart="}{.restartCount}{" last_reason="}{.lastState.terminated.reason}{" exit="}{.lastState.terminated.exitCode}{" finished="}{.lastState.terminated.finishedAt}{"\n"}{end}'
```

Pod 被替换时累计次数会重新开始，需同时记录 Pod UID。子程序重启以父进程的启动/退出日志逐次核对，
不能用容器 RestartCount 代替。有 cgroup v2 时另保存目标容器的 `memory.events` 和 `memory.max`；
cgroup v1 保存 `memory.oom_control`、`memory.failcnt` 和内存限额。failcnt 不是 OOM kill 的证明。

## 2. 分开进行历史清理和升级

先审阅只读归属结果，明确哪些是活跃、已死、未知或通用旧名称。
已知 DK 名称也要有可靠进程证据；通用 `ebpf_*`、旧 `kprobes/uprobes` 需要人工确认来源、
停止相关采集器及其自动重启后再迁移。命令和边界见 [LIFECYCLE.md](LIFECYCLE.md#运维说明)。
与第三方探针共存且需要保留同型空闲探针时，升级前将 `legacy_probe_cleanup_threshold` 设为 `0`，关闭启动时的启发式回收。

现场升级、停用、强杀、清理都须先明确节点、窗口和操作范围并取得对应授权；本方案不自动执行这些操作。
清理前后保持采集开关和业务负载一致；采集器开关实验另开窗口。
不要把关闭采集、清理残留、升级和负载变化混成一次 CPU 对照。

升级后以该节点配置的稳定事件数量为 N0，记录动态 TLS/Go 目标数量及正常变化范围。
实验中的 19/65 条不能作为所有客户节点的固定阈值。
在获准的测试节点分别验证一次正常重启、一次仅子进程 SIGKILL，以及父进程退出路径。
强杀不在未授权的生产节点执行，不在生产主动制造 OOM。
每次记录：退出时间、回收报告、重新就绪时间、探针数和数据恢复时间。

## 3. 验收门槛

| 项目 | 通过条件 |
| --- | --- |
| 重启与回收 | 每个已退出的新归属均清理完成；每轮重启后回到 N0 的配置/动态目标正常范围，没有阶梯增长 |
| 历史残留 | 已确认的 DK 残留 removed/absent，busy/failed/pending/unknown 为 0；未知通用名称单列来源和处置，不写“全清完” |
| 进程稳定性 | 观察窗口没有新增非预期 OOM/重启；若仍发生，单独追查主/子进程、RSS、cgroup 与内核 OOM 证据 |
| 采集完整性 | 原启用的网络、HTTP/TLS、Go tracing、Bash 功能仍可用，测试流量有数据；无新增持续丢失/发送积压 |
| CPU | 同负载窗口比较 median/p95 system，并保留 irq/softirq；不以关闭采集后的低 CPU 作为完整性通过依据 |
| 内存 | 分开观察 DK/子进程 RSS、SUnreclaim 和目标 cgroup 使用量；无持续单调增长，限额与预算不变 |

灰度前约定性能暂停门槛：同负载下 system 连续 15 分钟较基线或对照恶化超过
`max(3 个百分点, 基线的 20%)` 时暂停扩容。这是工程门槛，不是本修复承诺的性能收益。
QPS/连接率变化超过 10% 的窗口不用于性能归因，应补同负载窗口。
探针回收通过但仍 OOM，结论应为“生命周期回收通过，稳定性验收未通过”。
探针不再增长但 CPU 没改善，继续查 perf 热点，不能直接写 system 根因已解决。

## 4. 停止扩容与回退

出现持续重启、采集缺失、误归属风险、未完成回收或上述性能退化，先停止扩容并保存证据。
通过原部署方式成对回退父子程序和配置，须经现场授权；不要边运行边删除 `.pid.lock`。
回退不能恢复已删除的 tracefs 定义，也不能自动清除已留下的孤儿；旧版本恢复运行后可能再次泄露。
回退时先让当前采集器正常退出并核对自身回收，历史未知名称仍按明确范围单独确认。

arm64 生命周期内核执行已于 2026-11-17 补齐，见 [arm64 验证](ARM64_LIFECYCLE.md)：
在独立 aarch64 Linux 5.4.250 客体中，正常退出、强杀/恢复、PMU/fallback、kprobe/uprobe、
在用保护、历史迁移和完整父子进程回归均通过。采用 QEMU TCG，不作为物理主机的性能基线。
随后在授权的 Neoverse-N2 ARM 临时云主机（Linux 6.8.0-147）完成原生生命周期回归并恢复零基线。
原生 ARM 性能、64 KiB 页及更多内核仍需单独验证。

指标口径参考 [Linux proc 文档](https://docs.kernel.org/filesystems/proc.html)；
动态事件注册/删除接口参考 [Linux kprobe 文档](https://docs.kernel.org/trace/kprobetrace.html)。
