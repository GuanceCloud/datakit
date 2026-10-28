# DataKit 安全说明

本文说明 DataKit 的 CA 信任库更新，以及 Kubernetes 节点部署中的常见权限及调整方法。

## eMudhra 证书事件处理说明 {#emudhra}

2026 年 10 月，eMudhra 的 8 张中间 CA 证书被发现使用弱密钥，攻击者可利用这些密钥伪造证书并冒充服务端，影响仍信任相关证书链的客户端。详情参见 [Cloudflare 事件说明](https://blog.cloudflare.com/emudhra-certificate-compromise/){:target="_blank"}。

**DataKit v2** 已在 [2.16.1](changelog-2026.md#cl-2.16.1) 升级至 Go 1.26.10，在证书验证时拒绝受影响的证书链。建议升级至该版本或更高版本。

**DataKit v1** 因兼容性要求锁定 Go 1.19.12，需按部署方式更新 CA 信任库：

1. **容器镜像**：1.94.3 已纳入 CA 信任库更新。目前该版本尚未发布，待 UOS 基础镜像更新后统一发布；届时请拉取新镜像并重新部署。
2. **Linux 主机**：用户需自行更新系统 CA 并重启 DataKit。Ubuntu 按 [USN-8944-1](https://ubuntu.com/security/notices/USN-8944-1){:target="_blank"} 安装对应系统版本的修复包，例如 Ubuntu 22.04 的 `ca-certificates` 至少为 `20260816ubuntu0.22.04.1`。其他发行版或离线环境按各自供应商方案处理；仅升级 DataKit 安装包不会更新系统 CA。
3. **Windows 主机**：确认已收到 Microsoft 针对此事件的证书信任列表（CTL）更新，已收到者无需额外导入 CA。禁用自动更新或离线的主机，由管理员按 [Microsoft 指南](https://learn.microsoft.com/en-us/windows-server/identity/ad-cs/configure-trusted-roots-disallowed-certificates){:target="_blank"} 补齐更新，再重启 DataKit。

若配置了 `ca_certs`，或在 Linux 上为 DataKit 设置了 `SSL_CERT_FILE` / `SSL_CERT_DIR`，请同时检查并更新对应的 CA 文件或目录。

更新后，以管理员权限执行 `datakit service -R` 重启 DataKit v1，检查运行日志中是否有证书验证错误，并确认平台持续收到新采集的数据。

## 权限详解 {#permission-details}

DataKit 的部分采集功能需要读取主机文件、访问主机网络或加载 eBPF 程序。所需权限取决于启用的采集器和部署方式。

### Pod 级权限 {#pod-permissions}

| 配置 | 用途与影响 |
| --- | --- |
| `hostPID: true` | 使用主机的进程命名空间，使容器可以查看主机进程。关闭后，依赖该进程视角的采集功能会受影响。 |
| `hostNetwork: true` | 使用主机的网络命名空间，允许 DataKit 访问主机网络接口并在节点地址上监听端口。关闭后，需按新的网络配置检查数据发送端的目标地址。 |

### 容器级权限 {#container-permissions}

| 配置 | 用途与影响 |
| --- | --- |
| `securityContext.privileged: true` | 为容器提供广泛的内核和设备访问权限。普通节点部署模板默认启用，用于 eBPF 等需要相关权限的采集功能。 |
| 以 root 用户运行 | 读取受保护的文件和目录。改用非 root 用户时，需确认采集目录和运行时目录的访问权限。 |
| `ports.hostPort` | 将容器端口映射到节点端口，供应用发送数据。移除后，可通过 Kubernetes Service 提供数据接收入口。 |
| `securityContext.readOnlyRootFilesystem: false` | 允许写入容器根文件系统。设为 `true` 前，需将缓存、日志等运行时写入路径配置到可写卷。 |

权限与宿主机目录挂载共同决定容器可访问的资源。关闭某个权限开关后，已有的 `hostPath` 挂载仍需单独检查。各字段的含义参见 [Kubernetes 安全上下文](https://kubernetes.io/docs/tasks/configure-pod-container/security-context/){:target="_blank"}。

## 配置调整 {#recommends}

1. 确认需要保留的采集器及其访问的主机目录、网络和设备，再调整相应权限。关闭一个采集器不代表其他采集器不再需要同一权限。
2. 若数据接收改用 Kubernetes Service，同步修改应用的发送地址和端口，并检查网络连通性。
3. 通过 `nodeSelector` 或节点亲和性限定部署节点；节点有污点时，按需配置 `tolerations`。
4. 修改后检查采集器启动日志和实际上报的数据，确认所需采集功能仍然可用。

GKE Autopilot 使用专用部署配置，参见 [GCP GKE Autopilot 部署](gcp-gke-autopilot.md)。
