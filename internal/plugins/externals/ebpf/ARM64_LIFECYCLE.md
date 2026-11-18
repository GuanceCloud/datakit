# arm64 生命周期内核验证

日期：2026-11-17（Asia/Shanghai）。生产源码基线：`23cfb52dea02880e5e65bfc8149d8e9afd40ab7d`，!4309。
后续仅补充验证记录，并将原生 Go 测试限定到 `goid-fixture`，避免追踪测试节点的其他 Go 进程。

## 环境与隔离

独立 aarch64 Linux `5.4.250-0504250-generic` 客体，QEMU 6.2.0，Cortex-A72，TCG，
2 vCPU / 3 GiB / 4 KiB 页。无网卡、无宿主目录共享；客体根文件系统来自 initramfs。
所有探针注册、强杀、OOM 和删除均在客体内执行，宿主 tracefs 未写入。测试结束后客体已关机。
这是 arm64 指令集及内核执行测试，不是物理 arm64 主机的性能认证。

ARM BPF 对象从本分支 C 源码、arm64 5.4.250 headers 重新编译；父子程序与测试程序均构建为 linux/arm64。
旧程序使用官方下载的 2.16.0 arm64 包，程序版本提交 `d17d711492` 与本地 2.16.0 标签一致。
四份父子程序 ELF 的 e_machine 均为 AArch64（183），不使用构建日志中的宿主 Go 工具链架构判断目标架构。

## 实测结果

| 场景 | 结果 |
| --- | --- |
| 真实 2.16 子程序 SIGKILL | 留下 19 条 tracefs 定义 |
| 更新后的子程序启动迁移 | 旧归属清除，新归属 19 条 |
| 更新后连续两轮 SIGKILL / 重启 | 每轮均为 19 条，无累积 |
| 更新后 SIGTERM | kprobe/uprobe 定义均为 0 |
| 真实更新版 DK 父进程监督子程序 | 退出后回收 19 条，重启维持 19 条；父进程正常退出剩 0 |
| 父进程 SIGKILL / 监督管道 EOF | 子程序退出，剩 0 |
| 网络 + HTTP/TLS + Go tracing + Bash | 强杀重启前后均为 66 条，真实 TLS HTTP 响应通过；正常退出 0 |
| 最后启动的 Bash 初始化失败 | 已启动的网络、HTTP/TLS 等资源回滚，剩 0 |
| 11 条混合历史 kprobe/uprobe | 自动删除 3 条可证明的 DK 残留，保留 8 条歧义旧名；显式迁移删 8 条，再执行删 0 |
| rootfs 别名、PID namespace、两个活跃归属 | 别名不重复删除，活跃归属保留，跨 namespace 强杀回收通过 |
| perf 引用仍在 / enabled 事件 | 保留并报告；释放引用后重试成功 |
| 手动工具宽泛通配符 | 在删除前拒绝，匹配与无关事件均保留 |
| 64 MiB cgroup OOM 夹具 | 内核 OOM kill 和计数断言通过，残留回收通过 |
| PMU / 强制 tracefs fallback | PMU 四类 perf FD 关闭恢复基线；fallback 五类归属及失败回滚通过 |

完整父进程本轮回收 19 条观察到 359 ms。TCG 环境的单次耗时不作为生产清理时间或 CPU 收益承诺。
19 / 66 是这两组配置的实验基线；amd64 组合曾为 65 条，不能给所有架构或配置写死一个数量。

## 真实 ARM 临时节点补测

随后在用户授权的临时 aarch64 云主机上原生执行：Neoverse-N2，2 vCPU，4 KiB 页，
Ubuntu 内核 `6.8.0-147-generic`。该节点无 DK，初始 kprobe/uprobe 清单均为 0。
使用私有 chroot、挂载/网络/UTS 命名空间，保留宿主 PID 编号视图以匹配 BPF 事件；
tracefs 仍属于该临时节点的共享内核。清理仅针对本轮测试资源，未修改系统配置。

| 场景 | 原生 6.8 结果 |
| --- | --- |
| 真实 2.16 强杀制造残留 | IPv4 模式留下 13 条 |
| 更新版启动迁移 | 旧归属移除，持有 15 条新定义 |
| 更新版连续两轮 SIGKILL / 重启 | 每轮 15 条，正常退出 0 |
| 完整 DK 父进程监督、正常退出、强杀退出 | 回收及重启通过，最终 0；一次回收 15 条观察到 61 ms |
| 网络 + HTTP/TLS + Go tracing + Bash | 强杀重启前后 75 条，TLS HTTP 响应通过，退出和部分启动失败均为 0 |
| 历史混合 kprobe/uprobe、rootfs、并行归属、在用保护、PMU/fallback | 全部通过，策略与 5.4 客体一致 |
| 机器清场 | 宿主 kprobe/uprobe 恢复 0；无遗留测试进程或挂载，临时测试目录已移除 |

旧 2.16 在 6.8 上以默认 IPv6 配置启动时报告 `IPv6 cork discovery exceeded 256 bytes`；
旧版残留制造阶段显式使用其已有的 `--ipv6-disabled`。更新版和组合测试仍覆盖 IPv6 启动。
这是旧版内核兼容限制，不能把 IPv4 模式的结果写成旧 2.16 默认配置在 6.8 上通过。
本轮没有在该临时节点制造 OOM，OOM 夹具只在独立 5.4 客体内执行。

硬件节点的测试环境先后修正了 chroot 根目录未绑定为挂载点、额外 PID 隔离导致事件 PID 不匹配、
以及重复运行复用 FIFO 的准备问题；随后重新执行完整流程通过。挂载保持私有，临时文件使用独立 tmpfs。
Go 原生夹具及组合中的 Go 跟踪均明确限定测试目标，保留正常退出、目标退出和取消后的资源恢复断言。
`hardware-final.json` 保存宿主清场状态和实际执行二进制 SHA256；`hardware-console.log` 保存完整通过记录。

## 复现入口

运行记录与准备脚本保存在 `/home/vico/labs/dk-ebpf-arm64-lifecycle-20261117/`。
`bootstrap.py` 下载并解包 Ubuntu arm64 kernel/headers、BusyBox 和运行库，以及 QEMU；不安装到宿主系统。
`prepare-native.py` / `boot-native.py` 运行核心夹具；`build-full.py` / `prepare-full.py` 运行完整采集器。
完整夹具复用本仓库 `vm/lifecycle-features.sh` 与前期父子进程测试流，只增加 TCG 就绪等待时间，
并去掉独立负载发生器；真实网络请求由 TLS 夹具执行。断网环境的版本显示使用 `--upgrade-info-off`。

QEMU 使用以下隔离参数；Image、initrd 均为实验文件：

```bash
qemu-system-aarch64 -machine virt,gic-version=3 -cpu cortex-a72 \
  -accel tcg,thread=multi -smp 2 -m 3072 \
  -display none -monitor none -no-reboot -nic none \
  -kernel Image -initrd full-initrd.gz \
  -append 'console=ttyAMA0 rdinit=/init panic=-1 quiet' \
  -serial file:full-console.log
```

仅在该可丢弃客体内启用 `DK_EBPF_NATIVE_LIFECYCLE=1`、`DK_EBPF_NATIVE_HOOK_TESTS=1`、
`DK_EBPF_NATIVE_COLLECTORS=1`。不要在宿主机或客户节点运行原生夹具。
`result.json`、`full-identity.json` 保存源提交、下载来源、二进制及 BPF 对象 SHA256；控制台日志包含完整断言结果。

## 边界

本轮不修改生产实现；之前“arm64 仅交叉构建”的生命周期缺口已补上独立 arm64 内核执行证据。
虽已在原生 ARM 云主机执行生命周期回归，仍未做性能认证，也未覆盖 64 KiB 页、所有旧内核或发行版补丁；
1.16 仍仅按历史命名构造事件，没有运行完整旧二进制。
OOM 使用原生生命周期夹具，不能据此宣称整个 DataKit 的用户态内存增长或客户现场 OOM 已解决。
客户现场 system CPU 仍按 [灰度验收方案](CANARY.md) 做同负载对照。

内核来源：[Ubuntu mainline 5.4.250 arm64](https://kernel.ubuntu.com/mainline/v5.4.250/arm64/)。
虚拟平台说明：[QEMU virt](https://www.qemu.org/docs/master/system/arm/virt.html)。
