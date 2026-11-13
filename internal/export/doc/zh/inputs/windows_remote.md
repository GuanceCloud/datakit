---
title     : 'Windows Remote'
summary   : '通过 SNMP 或 WMI 远程采集 Windows 主机'
tagsGroup: '基础设施'
tags:
  - '操作系统'
  - 'Windows'
  - '网络'
  - '指标'
__int_icon      : 'icon/windows'
dashboard :
  - desc  : 'N/A'
    path  : '-'
monitor   :
  - desc  : 'N/A'
    path  : '-'
---


{{.AvailableArchs}}

---

Windows Remote 采集器通过 WMI 或 SNMP 远程采集 Windows 各项基础指标和对象，并将数据上传，帮助监控分析 Windows 各种异常情况。

## 配置 {#config}

### 前置条件 {#requirements}

- 采集服务器运行 Windows Server 2016 或 Windows 10 及以上
- 使用 SNMP 采集方式，需先在 Windows 开启 SNMP 服务（采集器只支持 SNMP v2c）
- 被采集服务器无需安装 DataKit

### Windows SNMP 服务开启方式 {#install-windows-snmp}

在被采集的 Windows Server 上，以管理员身份运行以下 PowerShell 命令：

```shell
# 安装服务
Install-WindowsFeature -Name 'SNMP-Service'

# 配置社区字符串
$regPath = "HKLM:\SYSTEM\CurrentControlSet\services\SNMP\Parameters\ValidCommunities"
New-ItemProperty -Path $regPath -Name "datakit" -PropertyType DWord -Value 4 -Force

# 配置允许主机
$allowedHostsPath = "HKLM:\SYSTEM\CurrentControlSet\services\SNMP\Parameters\PermittedManagers"
New-ItemProperty -Path $allowedHostsPath -Name "1" -PropertyType String -Value "192.0.2.20" -Force

# 防火墙配置
netsh advfirewall firewall add rule name="datakit-snmp" dir=in action=allow protocol=UDP localport=161

# 重启服务
Restart-Service SNMP
```

注意以下几点：

1. 需在以管理员身份运行的 PowerShell 中执行
1. 社区字符串要跟采集器配置文件中的 `inputs.windows_remote.snmp.community` 一致，建议写 `datakit`
1. 将 `192.0.2.20` 替换为采集服务器的 IP 或主机名；多个采集服务器分别添加条目，值名使用 `1`、`2` 等。此处不支持 CIDR 网段
1. 配置防火墙规则，开放 UDP 161 端口（SNMP 标准端口），规则名称 `datakit-snmp` 可自定义
1. 最后需要重启服务使配置生效

通过以下 PowerShell 命令验证服务状态：

```shell
# 检查服务状态，确认服务状态为 Running
Get-Service -Name SNMP

# 查看防火墙规则
netsh advfirewall firewall show rule name="datakit-snmp"

# 使用 SNMP 客户端工具验证连通性（可选） ：
snmpwalk -v 2c -c datakit '192.0.2.10' .1.3.6.1.2.1.1.1.0
```

在 `conf.d/windows_remote/windows_remote.conf` 中设置 `mode = "snmp"`，并使 `community` 与上述社区字符串一致。

### 采集器配置 {#input-config}

<!-- markdownlint-disable MD046 -->
=== "主机安装"

    进入 DataKit 安装目录下的 `conf.d/samples` 目录，将 `{{.InputName}}.conf.sample` 复制到 `conf.d/windows_remote/windows_remote.conf`。示例如下：

    ```toml
    {{ CodeBlock .InputSample 4 }}
    ```

    配置好后，[重启 DataKit](../datakit/datakit-service-how-to.md#manage-service) 即可。

<!-- markdownlint-enable MD046 -->

## WMI 数据采集配置指南 {#wmi}

一：前置条件

确保以下服务已开启：

1. Windows Management Instrumentation (WMI) 服务名：`winmgmt`
2. Remote Procedure Call (RPC) 服务名：`RpcSs`
3. 以下配置脚本使用 64 位 Windows PowerShell 5.1（不是 PowerShell 7）。
4. 被采集服务器必须提供所需的 WMI 类和远程访问权限；旧版 Windows 请按其支持的管理工具手动配置。
5. 安装当前版本 DataKit 的采集服务器需要 Windows Server 2016 或 Windows 10 及以上。


二：防火墙配置

在被采集的服务器上，以管理员身份运行 PowerShell，配置以下入站防火墙规则。若已有规则允许采集服务器访问，则无需重复添加。

```powershell
# 允许 WMI DCOM 通信
New-NetFirewallRule -DisplayName "WMI_DCOM" -Direction Inbound -Protocol TCP -LocalPort 135 -Action Allow -Program "%SystemRoot%\system32\svchost.exe" -Service rpcss

# 允许 WMI 服务通信（动态端口）
New-NetFirewallRule -DisplayName "WMI_Service" -Direction Inbound -Protocol TCP -LocalPort Any -Action Allow -Program "%SystemRoot%\system32\svchost.exe" -Service winmgmt

# 允许 WMI 无安全应用通信
New-NetFirewallRule -DisplayName "WMI_UnsecApp" -Direction Inbound -Action Allow -Program "%SystemRoot%\system32\wbem\unsecapp.exe"
```


三：用户权限配置

在被采集的服务器上，以管理员身份运行以下 PowerShell 脚本，创建远程访问账号并授权访问 WMI 命名空间，按提示输入密码。如果已有具备所需 WMI/DCOM 权限的账号，可以复用该账号，跳过创建步骤。

该账号用于采集器的 `inputs.windows_remote.wmi.auth` 配置，可以与采集服务器上的 DataKit 服务运行账号不同。使用显式远程凭据时，无需在采集服务器上创建同名账号。

> 以下脚本为新账号授予 Administrators 等用户组权限。检测到同名账号时会停止，不会删除或重置已有账号；已有账号请按实际需要配置权限。

```powershell
<#
Namespace permission configuration adapted from:
https://github.com/grbray/PowerShell/blob/main/Windows/Set-WMINameSpaceSecurity.ps1
#>
$ErrorActionPreference = 'Stop'
$UserName = 'datakit'
$password = Read-Host 'Password for the new remote WMI account' -AsSecureString
$namespace = 'root/cimv2'

if (Get-LocalUser -Name $UserName -ErrorAction SilentlyContinue) {
    throw "Account '$UserName' already exists. Configure its permissions separately."
}
$localUser = New-LocalUser -Name $UserName -Password $password -Description 'DataKit remote WMI account'

# Resolve built-in groups by SID so localized Windows installations work.
foreach ($sid in 'S-1-5-32-544', 'S-1-5-32-562', 'S-1-5-32-558', 'S-1-5-32-573') {
    $group = Get-LocalGroup -SID $sid
    Add-LocalGroupMember -Group $group -Member $localUser
}

$invokeParams = @{Namespace=$namespace; Path='__systemsecurity=@'}
$output = Invoke-WmiMethod @invokeParams -Name GetSecurityDescriptor
if ($output.ReturnValue -ne 0) {
    throw "GetSecurityDescriptor failed: $($output.ReturnValue)"
}
$acl = $output.Descriptor
$trustee = (New-Object System.Management.ManagementClass('Win32_Trustee')).CreateInstance()
$trustee.SidString = $localUser.SID.Value
$ace = (New-Object System.Management.ManagementClass('Win32_Ace')).CreateInstance()
$ace.AccessMask = 0x23  # Enable, MethodExecute, RemoteAccess
$ace.AceFlags = 0
$ace.AceType = 0  # Allow
$ace.Trustee = $trustee
$acl.DACL += $ace.psobject.immediateBaseObject
$output = Invoke-WmiMethod @invokeParams -Name SetSecurityDescriptor -ArgumentList $acl.psobject.immediateBaseObject
if ($output.ReturnValue -ne 0) {
    throw "SetSecurityDescriptor failed: $($output.ReturnValue)"
}
```


四：配置验证

在采集服务器的 Windows PowerShell 中执行以下命令，使用准备配置给采集器的账号验证远程 WMI 访问。将 `TARGET-HOST` 替换为被采集服务器的 Windows 计算机名，`<TargetIP>` 替换为其 IP；域账号使用 `DOMAIN\datakit`。`Get-WmiObject` 不适用于 PowerShell 7。

```powershell
$credential = Get-Credential -UserName 'TARGET-HOST\datakit' -Message 'Enter the remote WMI account password'
Get-WmiObject -ComputerName '<TargetIP>' -Namespace 'root\cimv2' -Class Win32_OperatingSystem -Credential $credential |
    Select-Object CSName, Caption
```

预期结果：返回被采集服务器的计算机名 `CSName` 和操作系统名称 `Caption`。连接失败时，先检查网络、防火墙、账号所属主机或域，以及 WMI/DCOM 权限。

至此，作为**被采集**的机器已经配置完毕。

---

## DataKit 部署流程 {#install-datakit}

### 一、准备远程认证账号 {#creat-user}

使用前面已在被采集服务器上配置并验证通过的账号，填写采集器的 `inputs.windows_remote.wmi.auth`。账号写法如下：

- 目标主机的本地账号：`TARGET-HOST\datakit`，其中 `TARGET-HOST` 是被采集服务器的 Windows 计算机名。
- 域账号：`DOMAIN\datakit`，并确保该域账号具有目标主机的远程访问权限。

工作组环境下，仅填写 `datakit` 可能因账号所属主机不明确而认证失败，建议显式填写目标主机名。TOML 中可使用单引号保留反斜杠，例如 `username = 'TARGET-HOST\datakit'`；使用双引号时需要转义为 `username = "TARGET-HOST\\datakit"`。

### 二、安装并配置 {#config-wmi}
**目标**：完成 DataKit 安装，配置 WMI 采集模式。

1. **通过官方脚本安装**  
   执行安装命令后，DataKit 将默认部署至：  
   `C:\Program Files\datakit`

2. **修改采集器配置**  
   将 `conf.d/samples/windows_remote.conf.sample` 复制为以下配置文件（目录不存在时先创建）：

   `C:\Program Files\datakit\conf.d\windows_remote\windows_remote.conf`

   设置目标 IP、WMI 模式和远程认证账号，例如：

   ```toml
   [[inputs.windows_remote]]
     ip_list = ["192.0.2.10"]
     mode = "wmi"
     [inputs.windows_remote.wmi]
       port = 135
       log_enable = true
     [inputs.windows_remote.wmi.auth]
       username = 'TARGET-HOST\datakit'
       password = '<REMOTE_ACCOUNT_PASSWORD>'
   ```

   将示例 IP、目标计算机名和密码替换为实际值，保存后[重启 DataKit](../datakit/datakit-service-how-to.md#manage-service)。已有配置时修改对应配置项，无需重复添加采集器。

### 三、按需配置服务账号 {#config-user}

DataKit 的服务运行账号与远程 WMI 认证账号是两个独立配置。配置了有效的目标 WMI 凭据，且网络、防火墙和目标账号权限满足要求时，可以保持 DataKit 服务以 `LocalSystem` 运行，无需改用专用账号。

只有需要使用专用服务账号时，才执行本节步骤。该账号必须存在于采集服务器或其所在域，并具有采集服务器上的「作为服务登录」权限，以及 DataKit 安装目录、配置和运行所需文件的访问权限。此处的 `.\datakit` 指采集服务器上的本地账号。

使用服务管理器配置：

1. 打开服务管理器：  
   `Win + R` → 输入 `services.msc` → 回车

2. 配置 DataKit 服务属性：
   - 右键选择 **DataKit 服务** → **属性**
   - 进入 **登录** 选项卡
   - 选择 **此账户** → 输入：  
     `.\datakit`（本地用户）或 `DOMAIN\datakit`（域用户）
   - 输入预设密码并确认

修改后重启 DataKit 服务，确认服务能够正常启动。若提示登录失败，检查密码、账号状态和「作为服务登录」权限；域策略管理的权限请由管理员调整。

### 四、验证部署结果 {#Verify-results}

1. **检查服务状态**

   ```shell
   Get-Service datakit
   ```

   确认服务状态为 **Running**。

2. **查看采集指标**

   ```shell
   datakit monitor
   ```

   输出应包含 WMI 相关指标（如 `windows_remote` 采集器数据）。

3. **日志排查**

   检查日志文件：
   `C:\Program Files\datakit\log`

## WMI 采集说明 {#collection-behavior}

- 指标和事件日志每分钟采集，主机及进程对象每 5 分钟采集；`scan_interval` 控制目标发现频率，`worker_num` 控制采集并发数。
- `cidrs` 仅支持 IPv4（含 `/31`、`/32`），最多展开 65536 个地址，合并后的目标总数也不超过此值。WMI 需要 TCP 135 和目标 RPC 动态端口，`wmi.port` 固定为 135。
- 连接或查询超过 30 秒会请求取消并在后续周期重连；实际退出时间受 Windows RPC 影响。单次查询最多 4096 行，日志会自动分批；进程对象超限会记录错误，不影响主机指标。
- 事件日志首次及重启后回溯 1 分钟，上报失败会重试，可能重复。日志进度不持久化，无法保证补齐停机期间、已覆盖或延迟写入的事件。

### 采集数据 {#measurements}

| 数据集 | 类型 | 内容 |
| --- | --- | --- |
| `cpu`、`mem`、`disk`、`diskio`、`net` | 指标 | CPU、内存、本地磁盘、磁盘 I/O 和网络；磁盘 I/O 为整机汇总 |
| `HOST` | 对象 | 主机信息及资源使用情况 |
| `host_processes` | 对象 | 进程、内存、CPU 和累计 I/O 信息 |
| `log_event` | 日志 | Windows 事件日志，含 `message`、`status`、`service`、`event_code` 等字段 |

### 字段含义 {#fields}

本次修正了部分字段的历史取值错误。升级时请调整依赖旧取值的图表和告警；原先误报文件数的 `open_files` 已替换为句柄数 `handles`。

| 数据集与字段 | 含义 / 单位 |
| --- | --- |
| `disk.used_percent`；`HOST.cpu_usage`、`mem_used_percent`、`disk_used_percent` | 百分数，例如 80 表示 80%，不再返回 0.8 |
| `diskio.read_bytes/sec`、`write_bytes/sec`；`HOST.diskio_read_bytes_per_sec`、`diskio_write_bytes_per_sec` | 读写速率，字节/秒 |
| `diskio.read_bytes`、`write_bytes`；`reads`、`writes` | 累计读写字节数；累计读写次数 |
| `diskio.read_time`、`write_time`、`io_time` | 累计耗时，毫秒 |
| `host_processes.proc_syscr`、`proc_syscw`；`proc_read_bytes`、`proc_write_bytes` | 累计读写操作次数；累计读写字节数 |
| `host_processes.rss`、`vms` | Working Set、虚拟内存，字节 |
| `host_processes.cpu_usage`、`cpu_usage_top` | 生命周期平均、当前采样 CPU 百分数；多核进程可能超过 100% |
| `host_processes.start_time`、`started_duration` | 启动时间（Unix 毫秒时间戳）、运行时长（秒） |
| `host_processes.handles` | 句柄数量 |

无法获取进程创建时间时，省略 `cpu_usage`、`start_time` 和 `started_duration`。
