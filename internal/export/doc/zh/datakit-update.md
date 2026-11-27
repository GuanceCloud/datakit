
# DataKit 更新
---

DataKit 支持手动更新和自动更新两种方式。

eMudhra 证书事件的修复版本及 v1 处理方式，参见[安全说明](datakit-security.md#emudhra)。

## 前置条件 {#req}

- 远程更新要求 DataKit 版本 >= 1.5.9
- 自动更新要求 DataKit 版本 >= 1.1.6-rc1
- 手动更新暂无版本要求

## 2.x 与 1.x 的升级策略 {#major-version-upgrade}

- 自动升级默认只升级到最新 `2.x`。
- 如果当前主机已经运行 `2.x`，会按升级源中的最新 `2.x` 继续升级。
- 升级源如果异常（例如未提供可用的 `2.x` 安装资源），升级会失败并保持当前版本不变。
- 如果你仍需使用 `1.x`（例如 `1.92.0`），请手动指定目标版本升级。

`2.x` 的系统最低要求：

- Linux：内核版本 >= `3.2`
- Windows：`Windows 10` / `Windows Server 2016` 及以上
- macOS：`macOS 12` 及以上

`2.x` 和 `1.x` 使用不同的升级源：

- `https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/`：`2.x` 升级源，**推荐**。
- `https://static.<<<custom_key.brand_main_domain>>>/datakit/`：`1.x` 升级源，仅用于兼容旧系统。

升级脚本会根据当前路径自动选择对应的版本线，使用默认公网源自动升级时，走 `datakit-v2` 路径。由于两条路径各自独立发布，`datakit-v2` 路径只会升级到最新的 `2.x`，`datakit` 路径只会升级到最新的 `1.x`，互不互通。如需手动升级到 `1.x`，使用带版本号的脚本（如 `install-1.93.0.sh`）。

### 手动更新 {#manual}

直接执行如下命令查看当前 DataKit 版本。如果线上有最新版本，则会提示对应的更新命令，如：

> - 如果 [DataKit < 1.2.7](changelog.md#cl-1.2.7)，此处只能用 `datakit --version`
> - 如果 DataKit < 1.2.0，请[直接使用更新命令](changelog.md#cl-1.2.0-break-changes)

<!-- markdownlint-disable MD046 -->

=== "Linux/macOS"

    ``` shell
    $ datakit version

           Version: 1.2.8
            Commit: e9ccdfbae4
            Branch: testing
     Build At(UTC): 2022-03-11 11:07:06
    Golang Version: go version go1.18.3 linux/amd64
          Uploader: xxxxxxxxxxxxx/xxxxxxx/xxxxxxx
    ReleasedInputs: all
    ---------------------------------------------------
    
    Online version available: 1.2.9, commit 9f5ac898be (release at 2022-03-10 12:03:12)
    
    Upgrade:
{{ InstallCmd 4 (.WithPlatform "unix") (.WithUpgrade true) }}
    ```

=== "Windows"

    ``` powershell
    $ datakit.exe version
    
           Version: 1.2.8
            Commit: e9ccdfbae4
            Branch: testing
     Build At(UTC): 2022-03-11 11:07:36
    Golang Version: go version go1.18.3 linux/amd64
          Uploader: xxxxxxxxxxxxx/xxxxxxx/xxxxxxx
    ReleasedInputs: all
    ---------------------------------------------------
    
    Online version available: 1.2.9, commit 9f5ac898be (release at 2022-03-10 12:03:12)
    
    Upgrade:
{{ InstallCmd 4 (.WithPlatform "windows") (.WithUpgrade true) }}
    ```
<!-- markdownlint-enable MD046 -->

---

如果当前 DataKit 处于被代理模式，自动更新的提示命令中，会自动加上代理设置：

<!-- markdownlint-disable MD046 -->
=== "Linux/macOS"

    ```shell
    HTTPS_PROXY=http://10.100.64.198:9530 DK_UPGRADE=1 ...
    ```

=== "Windows"

    ``` powershell
    $env:HTTPS_PROXY="http://10.100.64.198:9530"; $env:DK_UPGRADE="1" ...
    ```
<!-- markdownlint-enable MD046 -->

### 远程更新服务 {#auto}

[:octicons-tag-24: Version-1.5.9](changelog.md#cl-1.5.9) · [:octicons-beaker-24: Experimental](index.md#experimental)

> 注意：伺服服务不支持 k8s 中安装的 DataKit。

在 DataKit 安装过程中，默认会安装一个升级管理服务，专用于管理和升级 DataKit 版本。如果是较老的 DataKit 版本，则在 DataKit 升级命令中，可以额外指定参数来安装该服务：

<!-- markdownlint-disable MD046 -->

=== "公网安装"

    ```shell hl_lines="2"
    DK_UPGRADE=1 \
      DK_UPGRADE_MANAGER=1 \
      bash -c "$(curl -L https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/install.sh)"
    ```

=== "离线更新"

    [:octicons-tag-24: Version-1.38.0](changelog.md#cl-1.38.0)

    如果已经[线下同步了 DataKit 的安装包](datakit-offline-install.md#offline-advanced)，假定线下安装包地址是 `http://my.static.com/datakit`，则此处的升级命令是

    ```shell hl_lines="3"
    DK_UPGRADE=1 \
      DK_UPGRADE_MANAGER=1 \
      DK_INSTALLER_BASE_URL="http://my.static.com/datakit" \
      bash -c "$(curl -L https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/install.sh)"
    ```

远程升级时，如果 `DK_INSTALLER_BASE_URL` 只指定主机，升级器默认使用 `/datakit-v2`。如果制品在 `/team/datakit-v2`，镜像路径可以填 `/team` 或 `/team/datakit-v2`。路径以 `/datakit` 结尾时，升级器直接从该目录下载。镜像地址带查询参数时，目标版本的签名安装脚本须声明支持传递查询参数。旧脚本缺少该声明时，升级器会在停止 DataKit 前退出。要升级到该版本，请使用无需查询参数的镜像地址。

我们可以通过 DCA 来实现远程更新，具体参见 [DCA 文档](../dca/index.md)。

---

???+ info

    - 升级过程根据网络带宽情况，可能耗时较长（基本等同于手动调用 DataKit 升级命令），请耐心等待。
    - 自版本 [Version-1.91.1](changelog-2026.md#cl-1.91.1) 开始，移除了直接通过 HTTP 服务升级 DataKit 的功能。

<!-- markdownlint-enable MD046 -->

### 离线更新 {#offline-upgrade}

参见[离线安装](datakit-offline-install.md)相关的章节。

### 更新到指定版本 {#downgrade}

如果需要升级或回退到指定版本，可以通过如下命令进行操作：

<!-- markdownlint-disable MD046 -->
=== "Linux/macOS"

    ```shell
{{ InstallCmd 4 (.WithPlatform "unix") (.WithUpgrade true) (.WithVersion "-3.4.5") }}
    ```
=== "Windows"

    ```powershell
{{ InstallCmd 4 (.WithPlatform "windows") (.WithUpgrade true) (.WithVersion "-3.4.5") }}
    ```
<!-- markdownlint-enable MD046 -->

<!-- markdownlint-disable MD046 -->
例如，手动指定升级到 `1.93.0`：

=== "Linux/macOS"

    ```shell
    DK_UPGRADE=1 bash -c "$(curl -L https://static.<<<custom_key.brand_main_domain>>>/datakit/install-1.93.0.sh)"
    ```

=== "Windows"

    ```powershell
    $env:DK_UPGRADE="1";
    Set-ExecutionPolicy Bypass -Scope Process -Force;
    Import-Module bitstransfer;
    Start-BitsTransfer -Source https://static.<<<custom_key.brand_main_domain>>>/datakit/install-1.93.0.ps1 -Destination .install.ps1;
    powershell ./.install.ps1;
    ```

<!-- markdownlint-enable MD046 -->

其中 `1.93.0` 可替换为任意目标 `1.x` 版本号。

上述命令中的 `<版本号>`，可以从 [DataKit 的发布历史](changelog-{{.Year}}.md)页面找到。

若要回退 DataKit 版本，目前只支持退回到 [1.2.0](changelog.md#cl-1.2.0) 以后的版本，之前的 rc 版本不建议回退。

### 额外支持的环境变量 {#extra-envs}

目前在升级命令中也支持和安装命令一致的环境变量[安装命令支持的环境变量](datakit-install.md#extra-envs)，从 [1.62.1](changelog.md#cl-1.62.1) 版本开始支持。

## FAQ {#faq}

### 更新和安装的差异 {#upgrade-vs-install}

如果要升级较新版本的 DataKit，可以通过：

- 重新安装
- [执行升级命令](datakit-update.md#manual)

在已经安装好 DataKit 的主机上，建议通过升级命令来升级到较新的版本，而不是重新安装。如果重新安装，所有 [*datakit.conf* 里面的配置](datakit-conf.md#maincfg-example)都会被重置为默认设置，比如全局 tag 配置、端口设置等等。这可能不是我们所期望的。

不过，不管是重新安装，还是执行升级命令，所有采集相关的配置，都不会因此变更。

### 版本检测失败的处理 {#version-check-failed}

在 DataKit 安装/升级过程中，安装程序会对当前运行的 DataKit 版本进行检测，以确保当前运行的 DataKit 版本就是升级后的版本。

但是某些情况下，老版本的 DataKit 服务并未卸载成功，导致检测过程中中发现，当前运行的 DataKit 版本号还是老的版本号：

```shell
2022-09-22T21:20:35.967+0800    ERROR   installer  installer/main.go:374  checkIsNewVersion: current version: 1.4.13, expect 1.4.16
```

此时我们可以强制停止老版本的 DataKit，并重启 DataKit：

``` shell
datakit service stop  # 停止服务
datakit service start # 启动新的服务

# 如若不行，可以先卸载 DataKit 服务，并重装服务
datakit service uninstall # 卸载服务
datakit service reinstall # 重装服务

# 以上操作完成后，再确认下 DataKit 版本是否是最新版本

datakit version # 确保当前运行的 DataKit 已经是最新的版本

       Version: 1.4.16
        Commit: 1357544bd6
        Branch: master
 Build At(UTC): 2022-09-20 11:43:20
Golang Version: go version go1.18.3 linux/amd64
      Uploader: zy-infra-gitlab-prod-runner/root/xxx
ReleasedInputs: checked
```
