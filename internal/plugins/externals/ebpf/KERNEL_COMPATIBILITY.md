# 历史探针自动回收的内核边界

历史候选批量回收支持 **上游 Linux 3.10.10 起，以及标准 EL7 x86_64 的 3.10.0-123 起**。
同一内核系列的补丁版本共用规则，默认总量阈值为 200。

| 内核 | 本次处理 | 依据 |
| --- | --- | --- |
| 上游 3.10.10 及更新正式版本 | 可执行按量自动回收 | 3.10.10 已回补引用检查和 kprobe/uprobe 注销错误传播 |
| 标准 EL7 x86_64 `3.10.0-123.el7` 及后续补丁 | 可执行按量自动回收 | 首个 EL7 基线已包含修复，实测覆盖 CentOS 7 的 123 和 1160 构建 |
| 上游 3.10.9 及以前、其他未识别的旧内核 | 保留，手动删除报错 | 缺少相关补丁的证据 |

## 识别规则

DataKit 读取 `uname` 的内核 release。上游版本以 3.10.10 的修复为基线，发行版附加的第四段数字不改变该基线。EL7 规则接受标准数字构建号、
维护版本号、可选的 `.el7_9` 等点版本后缀以及 `.x86_64`，例如 `3.10.0-1160.119.1.el7_9.x86_64`。
EL7 实时内核和其他架构的自有回补系列需单独审核。匹配规则假设该内核保留对应系列的修复。
自定义内核如果复用官方 release，单凭 release 无法发现它删掉了哪些补丁。

实际回收时检查控制文件、文件系统、事件启用状态和宿主进程视图。已有引用的探针由内核返回 `EBUSY` 后保留。
`datakit-ebpf cleanup --apply` 和 `datakit-ebpf tracefs-cleanup --apply` 使用相同的内核删除保护校验。
启动时保护性跳过历史候选会计入回收报告，采集器继续注册。
`enable=0` 只能说明事件未启用。用在用事件做删除测试可能触发未修复内核的缺陷，因此能力实测只在隔离虚拟机做。

## 源码核对

核对原生 3.10、3.11、3.12、3.13、3.16、3.18、4.0、4.4、4.9、4.14、4.19、5.4 的
`trace_kprobe.c`、`trace_uprobe.c`、`trace_events.c`。

原生 3.10.0 的 uprobe 注销调用直接删除列表并释放对象。修复进入上游 3.11 和稳定分支 3.10.10 后，
`trace_remove_event_call` 检查 perf 引用和启用状态，kprobe/uprobe 在注销失败时停止释放。
CentOS 7 的 123 和 1160 源码包均包含这条删除保护路径。
4.4 的 kprobe/uprobe 路径保留这些检查及错误传播，不需要等到 5.4 才具有这类保护。
用户态 enable 检查仍保留，enable=0 不能替代内核的 perf 引用检查。

- [3.10 uprobe 注销路径](https://github.com/torvalds/linux/blob/v3.10/kernel/trace/trace_uprobe.c)
- [3.11 uprobe 错误传播](https://github.com/torvalds/linux/blob/v3.11/kernel/trace/trace_uprobe.c)
- [3.10.10 回补的保护修复](https://cdn.kernel.org/pub/linux/kernel/v3.x/ChangeLog-3.10.10)
- [CentOS 7 123 源码包](https://vault.centos.org/7.0.1406/os/Source/SPackages/kernel-3.10.0-123.el7.src.rpm)
- [CentOS 7 1160 源码包](https://vault.centos.org/7.9.2009/os/Source/SPackages/kernel-3.10.0-1160.el7.src.rpm)
- [4.4 kprobe 注销路径](https://github.com/torvalds/linux/blob/v4.4/kernel/trace/trace_kprobe.c)
- [4.4 uprobe 注销路径](https://github.com/torvalds/linux/blob/v4.4/kernel/trace/trace_uprobe.c)
- [4.4 事件引用检查](https://github.com/torvalds/linux/blob/v4.4/kernel/trace/trace_events.c)

## 本次执行验证

独立 x86_64 虚拟机运行 Ubuntu mainline 4.4.0-040400-generic（4.4 首版），
安装包来自 Ubuntu mainline 归档并核对 SHA-256；无网络设备和共享宿主目录，未修改宿主 tracefs。

创建 202 条真实 kprobe/uprobe，含 201 条 DK 历史兼容候选和 1 条外部工具事件。
验证时以 1000 为阈值保留小量候选，改用 200 后删除 198 条，保留 1 条启用事件、
1 条 kprobe disabled perf FD 引用、1 条 uprobe disabled perf FD 引用及外部工具事件。
释放引用后总量低于阈值，恢复保守保留；测试结束只清理自身精确 ID，两个事件列表归零。

这个验证针对历史回收，不表示新采集器的所有 BPF 程序和功能都在 4.4 执行通过。
既有 5.4 的完整父子进程、真实旧 2.16 迁移及 ARM 验证保持原有范围。

CentOS 7 `3.10.0-123.el7.x86_64` 和 `3.10.0-1160.el7.x86_64` 在独立无网络客体中通过相同 202 条历史回收夹具。
源码构建的上游 3.10.10 客体也通过。构建时固定 x86 早期启动的 IDT 跳转长度以适配 GNU as，
tracefs 和 perf 源码取自原始 3.10.10。Linux 5.4 arm64 回归通过。
屏蔽 1160 客体的 `/sys/kernel/notes` 后，另一次测试回收 200 条候选并保留外部事件。
模拟无法识别的 release 时，201 条记录完整保留。

## 3.10 容器与宿主 procfs

容器使用独立 PID namespace 时，`/rootfs/proc` 必须指向宿主初始 PID namespace 的完整 procfs，且进程可读。
DataKit 自动发现该路径，也支持 `HOST_PROC=/rootfs/proc`。探针控制文件需要可从容器原生路径或 `/rootfs` 访问并写入。
仅挂容器自己的 procfs，或宿主 procfs 使用 `hidepid` 限制可见性时，保留历史候选。

旧内核缺少 `NSpid` 时，DataKit 用宿主 procfs 的 PID 定位自身和其他进程，读取进程名及命令行识别采集器。
这足以对通用旧命名执行批量回收。带 PID namespace 的旧记录仍需要核对该 namespace 内的 PID，无法映射时保留。

隔离实测覆盖 CentOS 7 `3.10.0-123`、`3.10.0-1160` 及 Linux 5.4 amd64。测试进程在独立 PID 和 mount namespace，
通过 `/rootfs/proc` 和 `/rootfs/sys/kernel/debug/tracing` 访问宿主视图。两个 3.10 客体均缺少 `NSpid`。
以 1000 为阈值，从 1,002 条真实事件识别 1,001 条历史候选，回收 998 条。保留 1 条启用项、
2 条带 perf 引用项和 1 条外部事件。模拟仅有容器 procfs、宿主设置 `hidepid=2` 及其他采集器仍运行，均为零删除。
测试涵盖 1.x 风格的 kprobe、uprobe 和晚期随机组，完整采集功能按各自内核要求运行。
