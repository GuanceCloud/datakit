# Helm 额外卷与挂载验收记录

关联 [Issue #3285](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/issues/3285) · [MR !4232](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/merge_requests/4232)。

2026-10-21，验证源码 `c9cd10269f`；旧 Chart 基线为 `b0eac32a75`。测试包由源模板本地生成，未发布 testing 制品。

## 模板与兼容性

- `python3 charts/tests/gke-autopilot-partner.py` 通过，包含 Helm lint、Chart 打包及现有回归。
- 66 个冲突用例在 Helm 渲染阶段失败，错误指出参数、索引和重复值；覆盖内置项和新增列表内部重复，以及普通 DaemonSet、Deployment、Cloud API 的可选挂载开关。
- 空扩展、仅增加卷、仅增加挂载、同卷不同路径、嵌套路径、Secret/ConfigMap 挂载、Partner 拒绝扩展均通过。
- 四种模式均保留 `dkconfig` 的历史空值行为：null、空列表、空对象、false、0、空字符串；列表中的空条目仍被忽略。
- 与旧 Chart 比较 30 组完整清单，包含缺失/null/空扩展、可选挂载及 `dkconfig` 空条目，仅排除已有随机 `checksum/config` 注解，其余相同。
- 修改的中英文 Helm 文档、README 模板通过 Markdown lint，`git diff --check` 通过。

## Kind 实际验收

环境：`kind-kind-cluster`，Kubernetes 1.36.1，两个 Linux ARM64 节点；DataKit 2.15.0、Helm 3.12.0、[Argo CD Core 3.5.6](https://github.com/argoproj/argo-cd/blob/v3.5.6/manifests/core-install.yaml)。

共 14 项通过。旧 values 包含 `dkconfig: false`。接收端为内部 CA 签发证书的本地 HTTPS 测试服务，成功项均确认两个节点来源的实际 `/v1/write/metric` 请求；失败项确认两个 DataKit Pod 的 x509 错误且无 HTTPS 指标请求。全程未设置 `ENV_DATAWAY_TLS_INSECURE`。

| 检查 | 结果 |
| --- | --- |
| 旧 Chart 安装、旧 values 升级 | HTTP 指标上报成功，升级前后 Pod spec 相同 |
| 未挂 CA、挂错 CA | 均因未知签发者而拒绝上报 |
| 挂入正确 CA | HTTPS 指标上报成功，两个 Pod 的 CA 文件哈希匹配，原 CA bundle 保留 |
| Pod 重建、重复 Helm 升级 | CA 挂载及 HTTPS 上报保持有效 |
| 重复卷名、重复挂载路径 | Helm 渲染失败，在提交集群前拦截 |
| 同名 Secret 的 CA 轮换 | Secret 和服务端证书换为新 CA 后，旧 subPath 挂载仍为旧 CA，上报失败；滚动重建后新 CA 生效，上报恢复 |
| Argo CD 首次同步 | 实际控制器从集群内 Helm 仓库拉包、按 values 同步，操作 Succeeded，上报成功 |
| Argo CD 再次同步 | 人为移除卷和挂载后上报失败；再次同步恢复两项配置，操作 Succeeded，上报恢复 |

Argo CD 测试仅忽略 Chart 原有随机 `checksum/config` 注解的差异；卷、挂载和其他工作负载字段正常参与同步。测试 Secret 独立维护，Chart 只引用。

临时 Helm release、应用/测试命名空间、Argo CD 组件及其创建的 CRD/RBAC、节点测试缓存、生成的私钥均已清理。

## 自查与范围

规范审查和 Issue 逐项审查均无遗留发现。自查发现并修复了抽取模板时遗漏的 `dkconfig` 空值兼容行为，已增加回归。

实际运行范围为本地 Kind/Linux ARM64 的 DaemonSet 与测试接收端；Deployment、Cloud API、Partner 做模板检查。未连接真实 DataWay、客户证书或 GKE 集群；本次没有 Go、CGO、eBPF、DCA 改动，未运行这些构建/测试或全仓库检查。
