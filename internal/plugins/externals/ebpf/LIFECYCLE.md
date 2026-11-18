# eBPF collector lifecycle

历史 1.x / 2.x 的注册实现、探针类别、旧命名和回收覆盖见
[探针注册与回收覆盖](PROBE_COVERAGE.md)。
整个采集器的职责、启动回滚和退出顺序见 [设计复核](COLLECTOR_DESIGN.md)。
现场的只读基线、分阶段验收及回退条件见 [灰度验收方案](CANARY.md)。
arm64 的独立内核执行、真实 2.16 迁移和强杀重启结果见 [arm64 验证](ARM64_LIFECYCLE.md)。
本实现位于当前 2.x DK，同时承担 1.x 历史残留的识别和迁移；不向 dev1.x 回补。

## Scope and invariants

Full collector lifecycle validation targets Linux 5.4 and newer kernels;
historical bulk recovery also supports upstream Linux 3.10.10+ and standard EL7 x86_64 kernels from 3.10.0-123. See
[kernel compatibility](KERNEL_COMPATIBILITY.md) for evidence and limits. Keep existing BPF
programs and kretprobe capacities: changing attachment semantics and collection
accuracy at the same time would obscure the fix. PMU attachments remain preferred
where the existing library supports them. No new daemon, database or vendor fork.

PMU attachments need ordinary handle/FD teardown, not historical event recovery.
The SDK's PMU perfEvent has no tracefsEvent; its Close closes the perf FD. Actual
destruction requires the last related reference to close: dup/fork/FD transfer
can retain one; CLOEXEC only covers exec. DataKit does not pin or lend these FDs.
Only
tracefs fallback creates a persistent definition that also needs explicit removal.
TraceFSPrefix affects that fallback and does not select the attachment backend.
Keep nonzero kretprobe maxactive where collection requires it: this SDK falls
back to tracefs for the override. Do not set it to zero just to force PMU.

1. Every tracefs kprobe/uprobe created by DataKit has a versioned owner identity.
   An identity contains the procfs mount's PID namespace inode, the PID as numbered
   in that view, and process start ticks. Prefer HOST_PROC when available. A new
   Pod can then inspect the same host PID scope even if its own PID is again 1.
   The kernel objects cannot survive a reboot, so a separate boot journal is not
   needed. The library's per-event random suffix is retained. Names are never
   reused by a later process incarnation.
2. All static and dynamic hooks use the same ownership helper. Failed starts roll
   back; cancellation cannot publish a new hook after shutdown. Stop producers
   before draining readers/output. Never report a failed detach as successful.
3. The external runner gives the eBPF child a graceful shutdown interval. An
   inherited read-only pipe cancels the child if the parent dies. The parent
   reaps the child and attempts bounded recovery of probes proven to belong to
   that child.
4. Before attaching anything, a new collector recovers probes from dead owners
   and checks historical candidates against the configured startup threshold.
   Only compare a PID using a procfs mount with the recorded numbering scope. A complete scan
   of a different namespace does not prove that the owner is dead. Cross-Pod
   recovery requires retaining the host procfs view used for registration
   (HOST_PROC, /rootfs/proc or /host/proc). Inaccessible or missing scopes are
   unknown, not dead. PID reuse is checked with process start time.
   Start ticks are read only from a verified zero-boottime-offset time namespace.
   Pin the reading thread and compare current/time_for_children namespaces; an
   unsupported or unreadable clock view is an error, never proof of a dead owner.
5. Recovery scans both kprobe_events and uprobe_events, including rootfs and debugfs
   aliases, and deduplicates aliases. Snapshot first, then mutate. Stream scans
   with explicit line/record budgets; never silently skip lists over 1 MiB.
6. New-format ownership is sufficient for automatic recovery. Legacy dknf and
   datakit_api_order events are migrated only with reliable owner/process evidence.
   Generic ebpf_<hex> and old kprobes/uprobes names (empty/nonempty UID and
   maxactive compatibility names) are ambiguous: inventory by
   default. Startup may reclaim excessive historical DK-compatible candidates
   under the bounded policy below. Small/unknown buckets still require explicit
   operator assertion through the cleanup CLI. Kernel EBUSY is a final
   safeguard, not an ownership test. Every deletion entry point also checks the
   event's tracefs enable state and preserves enabled/unreadable events. A zero
   enable value does not prove that perf references are absent. Do not disable
   another consumer to force recovery. No global truncation or force detach.
7. Recovery is serial, cancellable between writes, idempotent and observable.
   It reports selected/removed/enabled/busy/unknown/failed counts and periodic progress.
   A blocking kernel write is not promised to obey a userspace deadline. Known
   unresolved DK orphans prevent another attachment cycle; other DK inputs run.
8. Userspace cannot execute cleanup after all supervising processes are killed.
   For tracefs fallback, the guarantee is recovery by a surviving parent or next
   collector start, not instantaneous deletion after a whole-cgroup kill.

## Implementation sequence

- [x] Shared Linux ownership, procfs identity checking and tracefs inventory.
- [x] Safe recovery, legacy classification and explicit cleanup CLI.
- [x] Apply ownership to every bpfutil kprobe/uprobe attachment.
- [x] Collector startup/final recovery; rollback and shutdown concurrency.
- [x] Parent lifeline, graceful stop and bounded after-exit recovery.
- [x] Unit/race tests, Linux 5.4 native lifecycle tests and builds.
- [x] Record validation evidence and remaining operational limits below.

## Verification matrix

| Case | Required result |
| --- | --- |
| SIGINT/SIGTERM; repeated Close | No owned event remains; no deadlock |
| SIGKILL/OOM of child | Reap, recover, then restart without cumulative growth |
| Parent death | Child receives pipe EOF and stops; next start recovers leftovers |
| Parent and child killed | Next start recovers, including another PID namespace |
| Partial initialization / dynamic attach racing Close | Rollback and no late hook |
| PID reuse / two collectors / inaccessible proc | Preserve live or unknown owners |
| Legacy dknf/API/generic/old manager, kprobes and uprobes | Correct policy per class |
| Busy events / unrelated controls | Preserve and report |
| More than 1 MiB / 40,000 definitions / aliases | Complete inventory; no duplicates |
| Cancellation / interrupted cleanup / second invocation | Progress, safe retry |
| No bpftool / PMU only / absent tracefs | No unnecessary tool dependency |

## References

- https://docs.kernel.org/trace/kprobetrace.html
- https://docs.kernel.org/trace/uprobetracer.html
- https://man7.org/linux/man-pages/man2/perf_event_open.2.html
- https://github.com/cilium/ebpf/blob/v0.11.0/link/kprobe.go
- https://github.com/gregkh/linux/blob/v5.4.250/kernel/kprobes.c
- https://github.com/torvalds/linux/blob/v5.4/kernel/exit.c
- https://github.com/torvalds/linux/blob/v3.10/kernel/trace/trace_uprobe.c

## Validation results

Supplemented on 2026-11-17 (Asia/Shanghai): the lifecycle tests and full parent/
child binaries ran inside an independent aarch64 Linux 5.4.250 QEMU guest, using
TCG with two vCPUs and 3 GiB RAM, no network device or shared host directories.
Real 2.16 SIGKILL left 19 definitions; the updated collector recovered them and
remained at 19 across two SIGKILL/restart rounds. Normal exit and parent SIGKILL
left zero. The ARM network/HTTP/TLS/Go/Bash combination remained at 66 across a
restart and rolled back to zero after a final Bash startup failure. Mixed legacy
kprobe/uprobe migration, rootfs aliases, busy/enabled protection, cgroup OOM
fixture and PMU/fallback tests passed too. The guest is shut down. See
[ARM64_LIFECYCLE.md](ARM64_LIFECYCLE.md) for provenance and limits: this is actual
arm64 kernel execution under CPU emulation, not physical-hardware performance
certification. No production implementation changed in this follow-up.

The same date also includes native execution on a user-authorized temporary
Neoverse-N2 ARM cloud node running Linux 6.8.0-147. Private root/mount/network
isolation retains the host PID numbering required by BPF events. Real old 2.16
uses its IPv4 mode there because its default IPv6 discovery hits an old bound:
13 residual definitions migrated to 15 current ones; two SIGKILL/restarts remained
at 15, and the combined collector remained at 75. Normal stop, rollback and parent
SIGKILL ended at zero. The host tracefs baseline was restored, with no test
processes/mounts remaining and the temporary directory removed. Host OOM was not
provoked; that fixture ran only in the independent 5.4 guest. Go native test
discovery now selects only its fixture, preserving the teardown assertions.

Re-reviewed on 2026-11-16 (Asia/Shanghai). Generic operator cleanup rejected only
the literal `*`; equivalent broad glob variants could bypass the scope guard
(#3385). A regression first reproduced the bypass. Apply now requires a literal
name fragment outside character classes in at least one selector. Native tests
reject `**`, `?*` and `[a-zA-Z_]*` before deletion and preserve the selected and
unrelated definitions; scoped enabled/EBUSY protection and retry still pass.
The full Linux 5.4 suite was rebuilt and rerun: both full collector combinations,
real 2.16 migration and parent supervision passed. Parent recovery removed 19
events in 310 ms. At that review arm64 was cross-build only; the 2026-11-17
supplement above closes the lifecycle kernel-execution gap.

Re-reviewed on 2026-11-15 (Asia/Shanghai): added the collector ownership stack,
process-watcher startup rollback, explicit Catalog teardown, and the time-namespace
guard. The clock regression was reproduced before fixing it: a still-running
parent was classified as dead from a different boottime-offset view. Read-only
tests on WSL Linux 6.18.54.1 cover both an offset reader and a distinct
time_for_children namespace. The full Linux 5.4 validation was rerun successfully
after these changes, including rebuilt main and child binaries. Parent recovery
removed 19 events in 319 ms in that run; normal stop and parent SIGKILL left zero.

Final review and expanded tests on the same date cover actual Bash, OpenSSL and
Go dynamic collectors. Bash now rejects an already canceled startup. Runtime
rollback/Close retains reader teardown errors as well as probe detach errors.
The fixture's startup-failure diagnostic is in the configured log because stderr
is redirected; its assertion checks that log too. The complete rerun passed.

Integration target is the repository's default `dev` branch, whose CI_VERSION is
2.19.0. The original implementation was based on 2.18.0; it was rebased onto
`7b753c4fa397d221c5b1845351c233b0b03321d9` without conflicts or overlapping upstream
collector changes. Both parent and child were rebuilt after integration; the full
native suite, unit/race tests and vet passed again. Parent recovery removed 19
events in 311 ms in this final run.

Final local review covered dead-owner proof and PID reuse, namespaces and rootfs
aliases, legacy ambiguity, deletion budgets and retry behavior, dynamic attach
racing cancellation, startup rollback, teardown ordering and parent supervision.
No unresolved blocking finding remained. Preserve the documented unknown-owner,
old-kernel and time-namespace limits; native tests are not production OOM or
all-kernel compatibility certification.

Completed on 2026-11-11 (Asia/Shanghai), using Go 1.26.10. Base commit:
`7e15895a1b824c7bc7c80e4cc2d25ae08437d6d8` (2.18.0), branch `3371-fix-ebpf-lifecycle`.
Tracking issue: [#3371](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/issues/3371).

Follow-up review on the same date added recovery of unreaped, fully exited
collectors. A zombie leader with surviving workers is still live; missing thread
information is preserved. Both recovery and the legacy PID-file guard use this
rule. The regression includes a real unreaped child and mixed legacy families.

| Verification | Observed result |
| --- | --- |
| Unit tests for all eBPF internal packages | Passed |
| Collector reverse teardown, cancellation before wait, concurrent Close and error retention | Passed, including race tests |
| Process watcher startup failures and final-batch Catalog lifetime | Passed, including race tests |
| Actual Bash readline events and four concurrent Close calls | 2 real commands drained; tracefs/perf/BPF FD baseline restored |
| Actual HTTP/TLS runtime with OpenSSL entry/return hooks | Partial library attachment rolled back; repeated discovery reused hooks; detach/reattach restored kernel resources |
| Actual Go process exec, dynamic runtime.execute, target exit and cancellation with target alive | Discovered twice; both retirement and shutdown restored kernel resources |
| Network + HTTP/TLS + Go tracing + Bash full collector combination | 65 definitions before kill and after restart; real TLS HTTP response received; graceful exit leaves 0 |
| Full collector: force Bash startup failure after HTTP/network initialization | Nonzero exit, all earlier acquisitions rolled back, 0 definitions remain |
| Offset time namespace and distinct time_for_children view | Both pass; unsupported clock views preserved and reported, using a read-only process check on Linux 6.18 |
| Race tests: ownership/recovery, bpfutil, L7, command lifecycle, external runner, eBPF input | Passed |
| go vet on changed packages; copyright; prohibited-function check; diff whitespace | Passed |
| CI-matching golangci-lint 2.11.4 on affected packages against origin/dev | 0 issues; pre-existing unknown stylecheck directive warning only |
| Old procfs clock layout without thread-self | Unit fixtures passed; reject missing self/PID metadata or incomplete time-namespace view; not a Linux 3.10 runtime certification |
| Independent generic cleanup binary, non-DK kernel/user names | Native preview/statistics, enabled/EBUSY preservation, release-and-retry, idempotence and unrelated control preservation passed |
| Actual DK parent callback with old dknf/API names | Legacy events recovered; ambiguous generic name retained |
| Duplicate definitions | Clean single-start 19-event fixture has 6 extra definitions; 4096 ambiguous duplicates never authorize automatic deletion |
| DataKit and datakit-ebpf, Linux amd64, CGO disabled | Built |
| Linux arm64 lifecycle and full collector binaries | Independent aarch64 5.4.250 guest under QEMU TCG passed, including real 2.16 migration and SIGKILL/restart; no physical-hardware performance claim |
| Lifecycle package Linux 386; eBPF input Windows amd64 | Cross-compiled (not executed) |
| Native Linux 5.4.250, real tracefs kprobes and uprobes | Passed |
| SIGTERM; SIGKILL; independent PID namespace; two simultaneous owners | Passed; live owner preserved |
| cgroup v1 64 MiB OOM | Kernel SIGKILL and oom_kill=1 verified; both remnants recovered |
| Another perf FD still references a dead owner's probe | EBUSY preserved; deletion succeeds after FD closes |
| Legacy PID-only/namespace dknf, API, r128 generic, old manager empty/nonempty UID k/u, maxactive compatibility r_function_0 | Passed; generic classes require explicit migration |
| 11 mixed historical definitions, including Bash/TLS/Go and APIFlow UID names | 3 proven DK names removed by default; 8 ambiguous names kept, then removed by explicit migration; retry removes 0 |
| 1.x/2.x historical source audit | 212 local formal tags compared, with representative registration/teardown paths inspected; real 1.16 binary was not executed |
| Rootfs alias and unrelated control event | No duplicate deletion; unrelated control preserved |
| Control file disappears / points to a regular file | Failed recovery, no false "absent" success; no regular-file write |
| Unreaped exited collector / zombie leader with live workers | Exited collector recovered; live workers or missing thread information preserved; real unreaped child does not block PID-file acquisition |
| Cleanup CLI with ambiguous legacy events | Read-only preserves; --apply returns nonzero while preserving; explicit --legacy-generic --apply removes confirmed candidates |
| Forced PMU fallback: entry/return kernel probes and entry/return user probes | All 5 events owned and removed; failed initialization rolls back |
| PMU entry/return kernel and user probes, in a separate process from the fallback fixture | 4 additional perf FDs while active; tracefs definitions unchanged; Close restores the FD baseline without historical recovery |
| Real 2.16 binary killed, then updated child starts | 19 historical events recovered; 19 new events active |
| Updated child repeatedly SIGKILL/restarted | Event count remains 19; SIGTERM leaves 0 |
| Real modified DataKit supervises modified child | Parent recovers 19 events in the observed run, then restarts child with 19 |
| Real modified parent SIGTERM / SIGKILL | Child stops; final event count 0 |
| 40,000-definition inventory exceeding 1 MiB | Unit test passed, including aliases, interrupted apply and read-only retry |

The native tests ran only inside a disposable 2-vCPU/4-GiB KVM guest. The host's
tracefs was not modified. BPF objects were built from the unchanged 2.18 source
with Linux 5.15 headers and executed on the 5.4 guest. The VM is shut down.

The 2.16 main process was used as the API server during the binary migration
phase; the final supervision phase used both newly built main and child binaries.
The OOM case uses the native lifecycle fixture, with actual kernel events and
perf FDs; it is not a claim that the full collector was forced into OOM.

Native fixtures are guarded by `DK_EBPF_NATIVE_LIFECYCLE=1` and
`DK_EBPF_NATIVE_HOOK_TESTS=1`: run only on a disposable kernel, not a customer node.
Expanded collector tests require `DK_EBPF_NATIVE_COLLECTORS=1`. They deliberately
hide both probe PMUs to verify fallback; the disposable VM must provide mounted
tracefs/devpts, `/bin/bash` with readline, OpenSSL libraries, and a CGO-disabled
build of `vm/goid-fixture`. Set `DK_EBPF_TEST_LIBSSL`, `DK_EBPF_TEST_LIBCRYPTO`, and
`DK_EBPF_TEST_GO_BIN` to those fixture paths. Run the named native tests in
separate package processes. `vm/lifecycle-features.sh` additionally expects the
VM's `/datakit-ebpf`, DataKit API on 127.0.0.1:9529, `/usr/bin/openssl`, `/tls.crt`,
`/tls.key`, and `/goid-fixture`; these are test fixtures, never production assets.
Reproduction artifacts are in `/home/vico/labs/dk-ebpf-lifecycle-20261110/`:
`prepare.py`, `full-flow.bash`, `final-native.log`, `boot-final.log`, and the built
executables. The final log ends with `FULL_COLLECTOR_LIFECYCLE_PASS` and
`NATIVE_LIFECYCLE_VALIDATION_PASS`.

Useful non-privileged validation commands from the worktree root:

```bash
go test ./internal/plugins/externals/ebpf/internal/...
go test -race ./internal/ebpflifecycle \
  ./internal/plugins/externals/ebpf/internal/bpfutil \
  ./internal/plugins/externals/ebpf/internal/l7flow \
  ./internal/plugins/externals/ebpf/internal/procwatch \
  ./internal/plugins/externals/ebpf/internal/cmd/... \
  ./internal/plugins/inputs/external ./internal/plugins/inputs/ebpf
go vet ./internal/ebpflifecycle \
  ./internal/plugins/externals/ebpf/internal/bpfutil \
  ./internal/plugins/externals/ebpf/internal/l7flow \
  ./internal/plugins/externals/ebpf/internal/procwatch \
  ./internal/plugins/externals/ebpf/internal/cmd/... \
  ./internal/plugins/inputs/external ./internal/plugins/inputs/ebpf
```

Generate the embedded BPF objects before testing a fresh checkout. This run used
`make bpfobjs DK_BPF_KERNEL_SRC_PATH=/usr/src/linux-headers-5.15.0-202-generic
DK_BPF_KERNEL_COMMON_SRC_PATH=/usr/src/linux-headers-5.15.0-202 -j2` from
`internal/plugins/externals/ebpf`, and `make prepare` from the worktree root.

## 运维说明

eBPF 采集器启动前恢复历史探针，退出时回收自己注册的探针。DK 父进程仅在子进程异常退出后，
按启动时记录的进程身份兜底回收。同一 PID 视图下可以直接确认身份，跨视图时由下次启动恢复。
仍在运行的归属保留；小量通用旧名保持保守，大量历史候选按下文的限定策略自动回收。

日志新增 `repeated_targets`、`extra_definitions` 和 `statistics_omitted`。
统计忽略随机 group/event 名称，按控制文件类型、探针容量、定义中的目标及参数聚合；CLI 和启动恢复日志最多显示前 10 项。
重复可能是正常注册；回收由历史候选总量触发，重复仅作诊断，不把数量当成确定归属证明。
最多跟踪 8192 种定义，超出部分明确报告，避免诊断统计本身占用无界内存。

`datakit-ebpf tracefs-cleanup` 按人工指定的 group/event 处理动态 kprobe/uprobe，也支持其他程序注册的探针。

**PMU 不做历史探针扫描或删除。** 正常退出和初始化回滚统一关闭 link/perf FD；
在 DK 当前不 pin、不外借这些句柄的使用方式下，进程被杀后由内核释放相应引用。
PMU 销毁要求最后一个相关引用释放；若 FD 被复制、继承或转交，不能只根据创建者退出判断。
历史清理命令只处理 `kprobe_events` / `uprobe_events` 的 tracefs 动态定义。
设置统一归属前缀仅用于 fallback，不会迫使原本能用 PMU 的探针改走 tracefs。
现有非零 maxactive 的返回探针仍保留容量，避免为改用 PMU 而改变采集行为。

本次分成两部分：**历史残留做一次性迁移，新探针纳入统一生命周期**。

新 2.x 在注册任何新探针前，默认检查历史候选总量。初始策略是：

- 候选同时符合旧 SDK 名称和已审计 DK 目标特征；不纳入未知函数、自定义 fetch 参数、非零内核偏移或多定义共享事件。
- 符合这些特征的独立历史事件累计至少 200 条时，自动尝试回收；定义分散、没有大量重复也能触发。
- 按控制文件、探针类型/容量、目标和参数聚合并输出重复最多的前 10 项；重复统计不作为必需条件。
- 要求上游 Linux 3.10.10+ 或标准 EL7 x86_64 `3.10.0-123` 起的内核、完整宿主机 procfs（容器通常为 `HOST_PROC=/rootfs/proc`）、没有其他 DK eBPF 采集器运行。
- 容器的宿主 procfs 须指向初始 PID namespace，且进程可见性不受 `hidepid` 限制。老内核没有 `NSpid` 时仍可发现其他采集器并回收通用旧名。需要跨 namespace 核对旧 PID 的条目，缺少映射时保留。
- 历史候选仍启用、有 perf 引用、归属无法确认或内核删除保护未核实时，保留并记录原因，采集器继续启动。
- 控制文件读写失败、取消或已确认的新探针未能安全回收时，启动仍会报错。

这是一项处理严重历史堆积的启发式策略，不是确定归属证明。同一 SDK 的其他工具若创建了相同的
大量闲置定义，也存在被纳入的可能；共存此类工具的节点可提高阈值或设为 0 禁用该策略。
200 是可调整的回收策略值。
在 `[[inputs.ebpf]]` 中配置 `legacy_probe_cleanup_threshold = 200`，
或在容器部署使用 `ENV_INPUT_EBPF_LEGACY_PROBE_CLEANUP_THRESHOLD=200`。范围为 0–500000。
空值、错误或越界的环境配置会禁用启发式回收并告警。子程序参数为 `--legacy-probe-cleanup-threshold`，
子程序 TOML 也支持同名字段，省略时使用默认值 200。每次启动重新判断。
部分回收后，剩余候选总量低于阈值时恢复保守保留，不能凭之前数量多继续扩大删除。
父进程兜底仅匹配刚退出的子进程归属。启动恢复统一处理旧 `dknf_`、`datakit_api_order_` 和通用历史名称。
手动确认归属后，仍可使用现有 `cleanup --legacy-generic --apply` 完成小量历史迁移。

| 情况 | 处理 |
| --- | --- |
| 新探针 | 所有 kprobe/uprobe 共用归属规则，记录 PID 编号视图、PID 和启动时间 |
| 初始化失败、正常退出 | 停止注册，卸载已创建的探针；卸载失败保留记录并报错 |
| 子进程强杀或 OOM | 父进程确认退出后回收，下次启动先恢复再注册 |
| 父进程死亡 | 子进程收到管道关闭后退出；整组同时被杀则由下次启动回收 |
| 已知 DK 历史命名 | 有可靠进程证据才自动回收 |
| 通用随机历史命名 | 小量保留；符合 DK 历史特征的候选总量达到阈值时回收，其余通过显式迁移 |

无需单独扫描所有进程的 perf FD 或计算引用数。归属和进程存活检查保留，
删除时遇到 EBUSY 则保留并统计。不能把所有 3.x、4.x 内核都视为具有相同的
在用保护，尤其早期 uprobe 删除路径存在差异。历史回收已在 x86_64 Linux 4.4.0 首版验证，
包含 kprobe/uprobe 的 disabled perf FD 和启用保护；5.4 还覆盖两种架构及完整采集器流程。
老内核依据上游修复版本和 EL7 回补基线判断。标准 EL7 x86_64 的后续补丁版本共用规则，
无需逐个维护 build ID。未识别的旧系列保留探针，手动删除会报错。内核系列规则适用于 tracefs 回收写入，
采集器功能的内核要求见 [内核边界](KERNEL_COMPATIBILITY.md)。

本实现最初基于 2.18.0，已同步到 CI_VERSION 为 2.19.0 的 dev 分支；
回收覆盖 2.16.0 的 `dknf_<PID>_<随机串>`、
`datakit_api_order_<随机串>`，以及后续带 namespace 的 `dknf` 名称。
完整修复需要同时更新 DataKit 主进程与 `datakit-ebpf`；仅替换子程序不能改变旧父进程的强杀行为。

新名称为 `dk1_<proc视图namespace>_<该视图PID>_<启动ticks>_<组件>_<挂载序号>_<随机串>`。
回收也识别此前省略挂载序号的格式。
数值使用 base 36 编码以满足内核 63 字符限制。它描述创建者所在的 PID 编号视图，
不能把其中的 PID 直接拿到另一个容器的 `/proc` 查找。

主机安装在未配置 `HOST_PROC` 且没有宿主机 procfs 挂载时，使用初始 PID namespace 的本机 `/proc`。
标准 DaemonSet 将宿主机根目录挂到 `/rootfs`，并配置 `HOST_PROC=/rootfs/proc`。
这两种部署都要求可读取完整的宿主机 procfs。
启动和归属回收要求读取方的 boottime 偏移为零，且偏移文件属于当前线程的时间命名空间。
非零偏移或无法核实的视图会明确报错，须从零偏移视图执行，不会据此猜测进程已死。
`HOST_PROC`、`HOST_SYS`、`HOST_ROOT` 会从主进程传给子程序，显式 input env 配置优先。
历史无 namespace 的名称无法自行证明来源容器，回收要求完整、可访问的宿主机进程视图；
无法读取或仍有其他 DK eBPF 采集器运行时保留相应记录。启动时，符合历史特征的通用候选达到阈值才尝试回收。

下面的 `cleanup` 是**本分支新增的子命令**，现有正式 2.16.0 / 2.18.0 二进制均没有此入口；
需要使用本分支构建或包含该变更的后续发布版本。
无需 bpftool。可以在主 DataKit 运行时清理，但迁移旧名称前应停掉该节点上所有旧 eBPF
采集器并关闭自动重启。两份 tracefs 列表都会检查，输出最多预览 20 条。

先只读检查：

```bash
/usr/local/datakit/externals/datakit-ebpf cleanup --host-proc /rootfs/proc
```

回收能够确认已退出的 DK 归属：

```bash
/usr/local/datakit/externals/datakit-ebpf cleanup --host-proc /rootfs/proc --apply
```

确认通用 `ebpf_<随机串>`、旧管理库 `kprobes` / `uprobes` 下的
`<p或r>_<函数>_<UID>_<PID>`（UID 可为空），以及兼容临时名 `kprobes/r_<函数>_0`
等候选均属于 DK 后，显式纳入一次性迁移。1.16 的 Bash/TLS 和后续 Go uprobe 也在此范围：

```bash
/usr/local/datakit/externals/datakit-ebpf cleanup --host-proc /rootfs/proc --legacy-generic --apply
```

在宿主机终端把 `--host-proc /rootfs/proc` 改为 `--host-proc /proc`。

### 按名称清理探针

`tracefs-cleanup` 随新版 `datakit-ebpf` 一起发布。先用只读模式核对匹配项，再停掉相应的注册程序和自动重启。
`--apply` 要求 group/event 至少一项含有明确的名称片段。正在启用或有 perf 引用的探针会保留，释放后可重试。

```bash
# 主机上预览，最多显示 20 条和重复定义汇总
datakit-ebpf tracefs-cleanup --group 'old_profiler_*'

# DaemonSet 内按宿主机 tracefs 目录预览
datakit-ebpf tracefs-cleanup --tracefs /rootfs/sys/kernel/debug/tracing --group 'old_profiler_*'

# 确认范围并停止相应注册程序后，删除所选探针
datakit-ebpf tracefs-cleanup --tracefs /rootfs/sys/kernel/debug/tracing --group 'old_profiler_*' --apply
```

如挂载使用 `/rootfs/sys/kernel/tracing`，将 `--tracefs` 改为该目录。
在可丢弃的虚拟机中设置 `DK_EBPF_NATIVE_LIFECYCLE=1` 和 `DK_EBPF_NATIVE_BINARY` 可运行原生命令回归。
`--host-proc` 必须指向完整宿主机视图，不能以容器自身的 procfs 冒充。
通用前缀也可能来自其他工具，程序不能靠前缀自动认定其归属。

结果中的 `removed` 为本次删除，`absent` 为已被其他清理者删除，`live` 为保留的活跃归属，
`ambiguous` 为未授权纳入的通用旧名称，`unknown` 为无法证明归属已退出。
`enabled` / `busy` / `failed` / `pending` 或待确认的 DK 归属会令执行返回非零；保留错误记录并重试，
不要截断整个事件文件。大量删除每 5 秒报告进度，可在事件之间用 Ctrl+C 中断后重跑。

手动 `--apply` 后如果仍有 `ambiguous`，同样返回非零并说明需要确认，避免被当作
“历史残留全部清理完成”。默认只读盘点返回成功不代表探针已经删除。
自动启动对通用旧名采用上文的限定阈值策略；禁用后只回收有明确归属证据的条目。

4 万条扫描有单元测试覆盖；本次没有重新制造/删除 4 万条真实探针。
5.4 内核逐个注销可能等待 RCU，不能承诺把存量清理压缩成几秒，也不能保证正在执行的
单次内核 write 能立即被用户态超时中断。父进程退出回收预算为 5 秒，启动恢复不设该短预算，
避免有大量历史残留时一边回收一边重新挂载热点函数。
