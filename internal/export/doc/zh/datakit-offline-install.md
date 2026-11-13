<!-- markdownlint-disable MD046 MD034 -->

# 离线部署
---

某些时候，目标机器没有公网访问出口，按照如下方式可离线安装 DataKit。

## 签名文件要求 {#artifact-signatures}

使用支持签名校验的安装器时，离线传递或镜像同步必须同时携带 DataKit/Upgrader 安装包及其 `<制品文件名>.manifest`、`<制品文件名>.manifest.sig`。`installer --download-only` 会验证并保存这些安装包和签名附件，同时下载不要求签名的 `data.tar.gz`。APM launcher、Java/PHP 资源也不要求签名。

`--srcs` 仍只列安装包，不列签名文件。若将 `datakit.tar.gz` 重命名为 `.datakit.tar.gz`，两个附属文件也应重命名为 `.datakit.tar.gz.manifest` 和 `.datakit.tar.gz.manifest.sig`；不要编辑其内容。安装器在停止服务前预检离线包，并在实际解包前再次核验，拒绝缺少签名、内容变化、版本或平台不匹配的 DataKit/Upgrader 包。未签名的资源包不能覆盖 DataKit/Upgrader 程序文件。

首次运行的 installer 必须通过可信渠道取得并核验；仅把安装器、公钥和签名从同一个不可信镜像复制过来，不能建立可信起点。更多边界见[安装制品校验](datakit-install.md#artifact-verification)。


## 代理安装 {#install-via-proxy}

如果内网有可以通外网的机器，可以在该节点部署一个 proxy，将内网机器的访问流量通过该机器代理出来。

> **DataKit 1.x 安装说明**：本节示例默认安装 DataKit `2.x`，因此公网下载地址使用 `/datakit-v2/` 路径。如需安装 DataKit `1.x`，请将示例 URL 中的 `/datakit-v2/` 替换为 `/datakit/`。URL 中的静态资源域名会按当前文档品牌渲染。

当前 DataKit 自己内置了一个 proxy 采集器；也能通过 Nginx 正向代理功能来实现同一目的。基本流程如下：

```mermaid
sequenceDiagram
autonumber
participant cdn as CDN

box Proxy
participant proxy as Nginx Or DataKit
end

participant dk as DataKit host
participant dw as DataWay

dk -->> proxy: Install packages
proxy -->> cdn: Install via Proxy
cdn -->> dk: Install ok
dk -->> proxy: Upload data
proxy -->> dw: Proxy request to DataWay
```

### 前置条件 {#requrements}

- 通过[正常安装方式](datakit-install.md)，在有公网出口的机器上安装一个 DataKit，开通该 DataKit 上的 [proxy](../integrations/proxy.md) 采集器，假定 proxy 采集器所在 DataKit IP 为 1.2.3.4，有如下配置：

```toml
[[inputs.proxy]]
  ## default bind ip address
  bind = "0.0.0.0" 
  ## default bind port
  port = 9530
```

- 或者准备配置好正向代理的 Nginx

???+ warning "请使用完整的代理安装命令"

    请以本节完整命令为基础，替换代理地址、端口和工作空间的 `DK_DATAWAY`（含 Token），不要仅在 Studio 复制的普通安装命令中追加 `HTTPS_PROXY`。

    Linux/Mac 示例让 `curl` 在已获得代理变量的 Bash 中执行；Windows 示例为 `Start-BitsTransfer` 指定了代理参数。请保留命令结构、引号和参数。

=== "Linux/Mac"

    - 使用 DataKit 代理
    
    使用以下完整命令，代理地址 `http://1.2.3.4:9530` 请按实际配置修改：
    
    ```shell
{{ InstallCmd 4 (.WithPlatform "unix") (.WithEnvs "HTTPS_PROXY" "http://1.2.3.4:9530") (.WithProxy true) }}
    ```

    - 使用 Nginx 代理
    
    使用以下完整命令，Nginx 地址和代理端口请按实际配置修改：
    
    ```shell
{{ InstallCmd 4 (.WithPlatform "unix") (.WithEnvs "HTTPS_PROXY" "http://1.2.3.4:9530") (.WithProxy true) (.WithEnvs "DK_PROXY_TYPE" "nginx") (.WithEnvs "DK_NGINX_IP" "1.2.3.4") }}
    ```

=== "Windows"

    - 使用 DataKit 代理
    
    使用以下完整命令，代理地址 `1.2.3.4:9530` 请按实际配置修改：
    
    ```powershell
{{ InstallCmd 4 (.WithPlatform "windows") (.WithBitstransferOpts "-ProxyUsage Override -ProxyList $env:HTTPS_PROXY") (.WithEnvs "HTTPS_PROXY" "1.2.3.4:9530") }}
    ```

    - 使用 Nginx 代理
    
    使用以下完整命令，Nginx 地址和代理端口请按实际配置修改：
    
    ```powershell
{{ InstallCmd 4
(.WithPlatform "windows")
(.WithBitstransferOpts "-ProxyUsage Override -ProxyList $env:DK_NGINX_IP")
(.WithEnvs "DK_PROXY_TYPE" "nginx")
(.WithEnvs "DK_NGINX_IP" "1.2.3.4")
}}
    ```

    > 注意：其它安装参数设置，跟[正常安装](datakit-install.md) 无异。
<!-- markdownlint-enable MD046 MD034 -->

---

## 全离线安装 {#offline}

当环境完全没有外网的情况下，只能通过移动硬盘（U 盘）等方式将安装包从公网下载到内网。

全离线安装有两张策略可以选择：

- 简单模式：直接将 U 盘内的文件拷贝到每一台主机上，安装 DataKit。但简单模式目前**不支持**安装阶段通过[环境变量来做一些设置](datakit-install.md#extra-envs)。
- 高级模式：在内网部署一个 Nginx，通过 Nginx 构建一个文件服务器，以替代 static.<<<custom_key.brand_main_domain>>>

### 简单模式 {#offline-simple}

以下文件的地址，可通过 wget 等下载工具，也可以直接在浏览器中输入对应的 URL 下载。

> **DataKit 1.x 安装说明**：本节下载链接默认指向 DataKit `2.x` 的 `/datakit-v2/` 路径。如需安装 DataKit `1.x`，请将 URL 中的 `/datakit-v2/` 替换为 `/datakit/`。URL 中的静态资源域名会按当前文档品牌渲染。

<!-- markdownlint-disable MD046 MD034 -->
???+ note

    Safari 浏览器下载时，后缀名可能不同（如将 `.tar.gz` 文件下载成 `.tar`），会导致安装失败。建议用 Chrome 浏览器下载。

- 先下载数据包 [data.tar.gz](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/data.tar.gz)，每个平台都一样。

- 然后再下载其他所需安装程序：

<!-- markdownlint-disable MD046 MD034 -->
=== "Linux"

    - **X86 32 位**
        - [`Installer`](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/installer-linux-386){:target="_blank"}
        - [`DataKit`](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit-linux-386-{{.Version}}.tar.gz){:target="_blank"}
        - [`DataKit-Lite`](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_lite-linux-386-{{.Version}}.tar.gz){:target="_blank"}
        - [`Upgrader`](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/dk_upgrader-linux-386-{{ .Version }}.tar.gz){:target="_blank"}

    - **X86 64 位**
        - [`Installer`](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/installer-linux-amd64){:target="_blank"}
        - [`DataKit`](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit-linux-amd64-{{.Version}}.tar.gz){:target="_blank"}
        - [`DataKit-Lite`](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_lite-linux-amd64-{{.Version}}.tar.gz){:target="_blank"}
        - [`Upgrader`](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/dk_upgrader-linux-amd64-{{ .Version }}.tar.gz){:target="_blank"}
        - [`APM Auto Instrumentation`](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit-apm-inject-linux-amd64-{{ .Version }}.tar.gz){:target="_blank"}

    - **Arm 32 位**
        - [`Installer`](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/installer-linux-arm){:target="_blank"}
        - [`DataKit`](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit-linux-arm-{{.Version}}.tar.gz){:target="_blank"}
        - [`DataKit-Lite`](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_lite-linux-arm-{{.Version}}.tar.gz){:target="_blank"}
        - [`Upgrader`](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/dk_upgrader-linux-arm-{{ .Version }}.tar.gz){:target="_blank"}

    - **Arm 64 位**
        - [`Installer`](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/installer-linux-arm64){:target="_blank"}
        - [`DataKit`](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit-linux-arm64-{{.Version}}.tar.gz){:target="_blank"}
        - [`DataKit-Lite`](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_lite-linux-arm64-{{.Version}}.tar.gz){:target="_blank"}
        - [`Upgrader`](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/dk_upgrader-linux-arm64-{{ .Version }}.tar.gz){:target="_blank"}
        - [`APM Auto Instrumentation`](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit-apm-inject-linux-arm64-{{ .Version }}.tar.gz){:target="_blank"}

=== "Windows"

    Windows 安装目前只支持 X86 平台。

    - **32 位**
        - [`Installer`](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/installer-windows-386.exe){:target="_blank"}
        - [`DataKit`](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit-windows-386-{{.Version}}.tar.gz){:target="_blank"}
        - [`DataKit-Lite`](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_lite-windows-386-{{.Version}}.tar.gz){:target="_blank"}
        - [`Upgrader`](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/dk_upgrader-windows-386-{{ .Version }}.tar.gz){:target="_blank"}

    - **64 位**
        - [`Installer`](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/installer-windows-amd64.exe){:target="_blank"}
        - [`DataKit`](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit-windows-amd64-{{.Version}}.tar.gz){:target="_blank"}
        - [`DataKit-Lite`](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_lite-windows-amd64-{{.Version}}.tar.gz){:target="_blank"}
        - [`Upgrader`](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/dk_upgrader-windows-amd64-{{ .Version }}.tar.gz){:target="_blank"}

<!-- markdownlint-enable MD046 MD034 -->

下载完后，应该有以下文件（此处 *[OS-ARCH]* 指特定平台的安装包，如 `linux-amd64`）：

- *datakit-[OS-ARCH]-{{.Version}}.tar.gz*
- *dk_upgrader-[OS-ARCH]-{{.Version}}.tar.gz*
- *installer-[OS-ARCH]* 或 *installer-[OS-ARCH].exe*
- *data.tar.gz*
- *datakit-apm-inject-[OS-ARCH]-{{.Version}}.tar.gz*

将这些文件拷贝到对应机器上（通过 U 盘或 `scp` 等命令）。

<!-- markdownlint-disable MD046 MD034 -->
???+ note

    这些文件务必每个都完整下载，在各个版本之间，它们不一定能复用，比如 installer 程序在不同的 DataKit 版本之间，其行为也不同，因为 installer 可能会调整 DataKit 的默认配置，而不同 DataKit 的配置是有不同程度的增删的。最好 1.2.3 版本的 DataKit 就用 1.2.3 版本对应的 installer 程序来安装或升级。

#### 安装 {#simple-install}

> 如果是离线安装精简版版本的 DataKit，需指定带 `_lite` 后缀的安装包，比如 *datakit_lite-linux-amd64-{{.Version}}.tar.gz*。

=== "Linux"

    需以 root 权限运行：

    ```shell
    chmod +x installer-linux-amd64
    ./installer-linux-amd64 --offline --dataway "https://openway.<<<custom_key.brand_main_domain>>>?token=<YOUR-TOKEN>" --srcs datakit-linux-amd64-{{.Version}}.tar.gz,dk_upgrader-linux-amd64-{{.Version}}.tar.gz,data.tar.gz
    ```

=== "Windows"

    需以 administrator 权限运行 Powershell 执行：

    ```powershell
    .\installer-windows-amd64.exe --offline --dataway "https://openway.<<<custom_key.brand_main_domain>>>?token=<YOUR-TOKEN>" --srcs datakit-windows-amd64-{{.Version}}.tar.gz,dk_upgrader-windows-amd64-{{.Version}}.tar.gz,data.tar.gz
    ```

#### 升级 {#simple-upgrade}

> 如果是离线升级 lite 版本的 DataKit，需指定带 `_lite` 后缀的安装包，比如 `datakit_lite-linux-amd64-{{.Version}}.tar.gz`。

=== "Linux"

    需以 root 权限运行：

    ```shell
    chmod +x installer-linux-amd64
    ./installer-linux-amd64 --offline --upgrade --srcs datakit-linux-amd64-{{.Version}}.tar.gz,data.tar.gz
    ```

=== "Windows"

    需以 administrator 权限运行 Powershell 执行：

    ```powershell
    .\installer-windows-amd64.exe --offline --upgrade --srcs datakit-windows-amd64-{{.Version}}.tar.gz,data.tar.gz
    ```

???+ tip "离线安装如何指定更多的配置参数"

    非离线安装时，我们可以通过[环境变量 `DK_XXX=YYY` 的方式](datakit-install.md#extra-envs)来指定一些默认参数，这些默认参数实际上是通过 *install.sh*（Windows 下为 *install.ps1*）来生效的，但是这些环境变量对安装程序 *installer-xxx* 无效，我们只能使用 *installer-xxx* 的命令行参数来额外添加这些选项，通过如下命令，我们可以得知安装程序支持的参数：

    ```shell
    ./installer-linux-amd64 --help
    ```

    比如，上面我们指定 Dataway 地址就是通过 `--dataway` 方式来指定的。另外，这些额外的命令行参数设置，只有在安装模式才能生效，离线模式下，这些是不生效的。

### 全托管模式 {#offline-advanced}

全托管模式指，在用户内网构建一个文件服务器，将公网 CDN 安装包全部托管到用户本地环境，以替代公网 CDN 功能。

> **DataKit 1.x 安装说明**：本节公网下载示例默认同步 DataKit `2.x` 的 `/datakit-v2/` 路径。如需同步并安装 DataKit `1.x`，请将公网 URL 中的 `/datakit-v2/` 替换为 `/datakit/`。内网 Nginx 的目录名称可自行设置，无需随公网路径调整；URL 中的静态资源域名会按当前文档品牌渲染。

DataKit 目前的安装地址是公网地址，所有二进制数据以及安装脚本都是从 CDN static.<<<custom_key.brand_main_domain>>> 站点下载。对于不能访问该站点的机器，可以通过在内网部署一个文件服务器，以替代 static.<<<custom_key.brand_main_domain>>> 站点。

全托管模式的工作流程如下：

```mermaid
sequenceDiagram
autonumber
participant cdn as CDN

box Proxy
participant fs as Nginx File Server
participant proxy as Nginx Or DataKit
end

participant dk as DataKit
participant dw as DataWay

cdn -->> fs: Download packages
dk -->> fs: Install packages
fs -->> dk: Install ok
dk -->> proxy: Upload data
proxy -->> dw: Proxy request to DataWay
```

先准备一台内网均可访问的机器，在该机器上安装 Nginx， 将 DataKit 安装所需的文件下载（或通过 U 盘拷贝）到 Nginx 服务器上，这样其它机器可以从 Nginx 文件服务器上下载安装文件来完成安装。

#### 设置 Nginx 文件服务器 {#nginx-config}

- 在 *nginx.conf* 中添加配置：

``` nginx
server {
    listen 8080;
    server_name _;
    ## 映射到跟目录下
    location / {
        root /;
        autoindex on;
        autoindex_exact_size off;
        autoindex_localtime on;
        charset utf-8,gbk;
    }
}
```

重启 Nginx：

```shell
nginx -t        # 测试配置
nginx -s reload # reload 配置
```

- 将文件下载到 Nginx 服务器所在的 */datakit* 目录下，这里以 wget 下载安装包为例：

???- Info "下载安装包脚本（点击点开）"

    ```shell
    #!/bin/bash
    
    # NOTE: datakit-apm-inject not support for 32-bit platform and all Windows platform.
    
    mkdir -p /datakit
    mkdir -p /datakit/apm_lib
    wget -P /datakit https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/install.sh  # for Linux
    wget -P /datakit https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/install.ps1 # for Windows
    wget -P /datakit https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/version
    wget -P /datakit https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/data.tar.gz
    
    # linux-amd64
    wget -P /datakit https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/installer-linux-amd64-{{.Version}}
    wget -P /datakit https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit-linux-amd64-{{.Version}}.tar.gz
    wget -P /datakit https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_lite-linux-amd64-{{.Version}}.tar.gz
    wget -P /datakit https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/dk_upgrader-linux-amd64-{{.Version}}.tar.gz
    wget -P /datakit https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit-apm-inject-linux-amd64-{{.Version}}.tar.gz
    
    # linux-386
    wget -P /datakit https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/installer-linux-386-{{.Version}}
    wget -P /datakit https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit-linux-386-{{.Version}}.tar.gz
    wget -P /datakit https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_lite-linux-386-{{.Version}}.tar.gz
    wget -P /datakit https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/dk_upgrader-linux-386-{{.Version}}.tar.gz
    
    # linux-arm64
    wget -P /datakit https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/installer-linux-arm64-{{.Version}}
    wget -P /datakit https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit-linux-arm64-{{.Version}}.tar.gz
    wget -P /datakit https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_lite-linux-arm64-{{.Version}}.tar.gz
    wget -P /datakit https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/dk_upgrader-linux-arm64-{{.Version}}.tar.gz
    wget -P /datakit https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit-apm-inject-linux-arm64-{{.Version}}.tar.gz
    
    # linux-arm
    wget -P /datakit https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/installer-linux-arm-{{.Version}}
    wget -P /datakit https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit-linux-arm-{{.Version}}.tar.gz
    wget -P /datakit https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_lite-linux-arm-{{.Version}}.tar.gz
    wget -P /datakit https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/dk_upgrader-linux-arm-{{.Version}}.tar.gz
    
    # windows-amd64
    wget -P /datakit https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/installer-windows-amd64-{{.Version}}.exe
    wget -P /datakit https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit-windows-amd64-{{.Version}}.tar.gz
    wget -P /datakit https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_lite-windows-amd64-{{.Version}}.tar.gz
    wget -P /datakit https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/dk_upgrader-windows-amd64-{{.Version}}.tar.gz
    
    # windows-386
    wget -P /datakit https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/installer-windows-386-{{.Version}}.exe
    wget -P /datakit https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit-windows-386-{{.Version}}.tar.gz
    wget -P /datakit https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_lite-windows-386-{{.Version}}.tar.gz
    wget -P /datakit https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/dk_upgrader-windows-386-{{.Version}}.tar.gz
    
    wget -P /datakit/apm_lib https://static.<<<custom_key.brand_main_domain>>>/dd-image/dd-java-agent.jar
    
    # Optional resource: for RUM sourcemap
    # These resources are still published under /datakit/, not /datakit-v2/.
    sources=(
      "/datakit/sourcemap/jdk/OpenJDK11U-jdk_x64_linux_hotspot_11.0.16_8.tar.gz"
      "/datakit/sourcemap/jdk/OpenJDK11U-jdk_aarch64_linux_hotspot_11.0.16_8.tar.gz"
      "/datakit/sourcemap/R8/commandlinetools-linux-8512546_simplified.tar.gz"
      "/datakit/sourcemap/proguard/proguard-7.2.2.tar.gz"
      "/datakit/sourcemap/ndk/android-ndk-r25-x64-linux-simplified.tar.gz"
      "/datakit/sourcemap/atosl/atosl-darwin-x64"
      "/datakit/sourcemap/atosl/atosl-darwin-arm64"
      "/datakit/sourcemap/atosl/atosl-linux-x64"
      "/datakit/sourcemap/atosl/atosl-linux-arm64"
    )
    
    mkdir -p /datakit/sourcemap/jdk \
      /datakit/sourcemap/R8       \
      /datakit/sourcemap/proguard \
      /datakit/sourcemap/ndk      \
      /datakit/sourcemap/atosl
    
    for((i=0;i<${#sources[@]};i++)); do
      wget https://static.<<<custom_key.brand_main_domain>>>${sources[$i]} -O ${sources[$i]}
    done
    ```

`dk_upgrader` 包应保留版本号，并与要安装的 DataKit 版本一致，例如 *dk_upgrader-linux-amd64-{{.Version}}.tar.gz*。安装器优先下载带版本号的包，仅在该文件返回 HTTP 404 时尝试同目录下的 *dk_upgrader-linux-amd64.tar.gz*，以兼容只保存无版本号包的旧离线源。

如果使用旧版安装器，仍因请求无版本号的 `dk_upgrader` 包而返回 HTTP 404，可在文件服务器上复制同版本的包作为兼容文件。以下以 Linux amd64、文件目录为 */datakit* 为例：

```shell
cp /datakit/dk_upgrader-linux-amd64-{{.Version}}.tar.gz \
   /datakit/dk_upgrader-linux-amd64.tar.gz
```

确认 `http://[Nginx-Server]:8080/datakit/dk_upgrader-linux-amd64.tar.gz` 可以下载后，重新执行原安装命令。其它平台请替换相应的系统和架构名称。

#### 安装 {#advance-install}

在内网机器上，通过设置 `DK_INSTALLER_BASE_URL`，将其指向 Nginx 文件服务器：

<!-- markdownlint-disable MD046 MD034 -->
=== "Linux/Mac"

    ```shell
{{ InstallCmd 4
(.WithPlatform "unix")
(.WithSourceURL "${DK_INSTALLER_BASE_URL}")
(.WithEnvs "DK_INSTALLER_BASE_URL" "http://[Nginx-Server]:8080/datakit")
(.WithEnvs "HTTPS_PROXY" "http://1.2.3.4:9530")
(.WithProxy true)
}}
    ```

=== "Windows"

    ```powershell
{{ InstallCmd 4
(.WithPlatform "windows")
(.WithSourceURL "${DK_INSTALLER_BASE_URL}")
(.WithEnvs "HTTPS_PROXY" "1.2.3.4:9530")
(.WithEnvs "DK_INSTALLER_BASE_URL" "http://[Nginx-Server]:8080/datakit")
}}
    ```

到此为止，离线安装完成。注意，此处还额外设置了 `HTTPS_PROXY` 以支持代理。

---

#### 升级 {#advance-upgrade}

如果有新的 DataKit 版本，可以将其安装上面的方式下载下来，执行如下命令来升级：

<!-- markdownlint-disable MD034 -->
=== "Linux/Mac"

    ```shell
{{ InstallCmd 4
(.WithPlatform "unix")
(.WithUpgrade true)
(.WithSourceURL "${DK_INSTALLER_BASE_URL}")
(.WithEnvs "DK_INSTALLER_BASE_URL" "http://[Nginx-Server]:8080/datakit")
}}
    ```

=== "Windows"

    ```powershell
{{ InstallCmd 4
(.WithPlatform "windows")
(.WithUpgrade true)
(.WithSourceURL "${DK_INSTALLER_BASE_URL}")
(.WithEnvs "DK_INSTALLER_BASE_URL" "http://[Nginx-Server]:8080/datakit")
}}
    ```
<!-- markdownlint-enable MD034 -->

## Kubernetes 离线部署 {#k8s-offline}

### 脚本辅助安装 {#Auxiliary-installation}

这里我们提供一个简单脚本来帮助大家完成免密登录、分发文件、解压镜像的任务。

<!-- markdownlint-disable MD046 MD034 -->
???- info "*datakit_tools.sh* (单击点开)"

    ```shell
    #!/bin/bash
    # 请修改要免密的主机 IP
    host_ip=(
      10.200.14.112
      10.200.14.113
      10.200.14.114
    )
    # 请修改登陆密码
    psd='123.com'

    menu() {
      echo -e "\e[33m------请选择需要的操作------\e[0m"
      echo -e "\e[33m1、设置 SSH 远程免密登录\e[0m"
      echo -e "\e[33m2、远程传输文件\e[0m"
      echo -e "\e[33m3、远程解压镜像\e[0m"
      read -p "请输入选项：" num
    }

    # 远程免密
    SSH-COPY(){
    yum install -y expect
    ssh-keygen -t rsa -P '' -f ~/.ssh/id_rsa
    for i in ${host_ip[@]}
      do
        /usr/bin/expect<<EOF
        spawn ssh-copy-id ${i}
        expect {
              "(yes/no)" {send "yes\r";exp_continue}
              "password" {send "${psd}\r"}
    }
    expect eof
    EOF
    done
    }

    SCP(){
    read  -p "请输入要传输的文件名（可传入多个）：" file_name
    for i in ${host_ip[@]}
      do
      for j in ${file_name[@]}
        do
          echo -e "\e[33m------${i}---${j}------\e[0m"
          scp ${j} root@${i}:/root/
      done
    done
    }

    SSH(){
    read -p "请输入要解压的文件名：" file_name
    # 远程解压镜像包
    for i in ${host_ip[@]}
      do
        echo -e "\e[33m------${i}------\e[0m"
        # ssh root@${i} "docker load -i ${file_name}"
        ssh root@${i} " ctr -n=k8s.io image import ${file_name} "
    done
    }
    #menu
    CASE(){
    case ${num} in
    1)
    SSH-COPY
            echo -e "\e[33m------------------------------------------------------\e[0m"
    ;;
    2)
    SCP
            echo -e "\e[33m------------------------------------------------------\e[0m"
    ;;
    3)
    SSH
            echo -e "\e[33m------------------------------------------------------\e[0m"
      ;;
    *)
            
      echo -e "\e[31m 请输入选项中的数字{1|2|3}:\e[0m"
      echo -e "\e[31m 请输入选项中的数字{1|2|3}:\e[0m"
    esac
    }

    menu
    CASE
    read -p "是否继续执行列表操作？[y/n]：" a
    while [ "${a}" == "y" ]
      do
        menu 
        CASE
        read -p "是否继续执行列表操作？[y/n]：" a
        continue
    done
    ```

```shell
# 需对脚本中的主机 ip 和登陆密码进行修改，之后便根据引导完成操作。
chmod +x datakit_tools.sh
./datakit_tools.sh
```

### 代理安装 {#k8s-install-via-proxy}

**如果内网有可以通外网的机器，可以在该节点部署一个 NGINX 服务器，当作获取镜像使用。**

> **DataKit 1.x 安装说明**：本节 `datakit.yaml` 下载地址默认指向 DataKit `2.x` 的 `/datakit-v2/` 路径。如需安装 DataKit `1.x`，请将 URL 中的 `/datakit-v2/` 替换为 `/datakit/`。URL 中的静态资源域名会按当前文档品牌渲染。

- 下载 *datakit.yaml* 文件

```shell
wget https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit.yaml -P /home/guance/
```

- 下载 DataKit 镜像并打包

```shell
# 拉取 amd 镜像并打包
docker pull --platform amd64 pubrepo.<<<custom_key.brand_main_domain>>>/datakit/datakit:{{.Version}}
docker save -o datakit-amd64-{{.Version}}.tar pubrepo.<<<custom_key.brand_main_domain>>>/datakit/datakit:{{.Version}}
mv datakit-amd64-{{.Version}}.tar /home/guance

# 拉取 arm 镜像并打包
docker pull --platform arm64 pubrepo.<<<custom_key.brand_main_domain>>>/datakit/datakit:{{.Version}}
docker save -o datakit-arm64-{{.Version}}.tar pubrepo.<<<custom_key.brand_main_domain>>>/datakit/datakit:{{.Version}}
mv datakit-arm64-{{.Version}}.tar /home/guance

# 查看镜像架构是否正确
docker image inspect pubrepo.<<<custom_key.brand_main_domain>>>/datakit/datakit:{{.Version}} |grep Architecture

```

- 修改 NGINX 配置代理

<!-- markdownlint-disable MD046 MD034 -->
???- info "/etc/nginx/nginx.conf (单击点开)"

    ```shell
    #user  nobody;
    worker_processes  1;

    #error_log  logs/error.log;
    #error_log  logs/error.log  notice;
    #error_log  logs/error.log  info;

    #pid        logs/nginx.pid;


    events {
        worker_connections  1024;
    }


    http {
        include       mime.types;
        default_type  application/octet-stream;

        #log_format  main  '$remote_addr - $remote_user [$time_local] "$request" '
        #                  '$status $body_bytes_sent "$http_referer" '
        #                  '"$http_user_agent" "$http_x_forwarded_for"';

        #access_log  logs/access.log  main;

        sendfile        on;
        #tcp_nopush     on;

        #keepalive_timeout  0;
        keepalive_timeout  65;

        #gzip  on;

        server {
            listen       8080;
            server_name  localhost;
            root /home/guance;
            autoindex on;

            #charset koi8-r;

            #access_log  logs/host.access.log  main;


            #error_page  404              /404.html;

            # redirect server error pages to the static page /50x.html
            #

            # proxy the PHP scripts to Apache listening on 127.0.0.1:80
            #
            #location ~ \.php$ {
            #    proxy_pass   http://127.0.0.1;
            #}

            # pass the PHP scripts to FastCGI server listening on 127.0.0.1:9000
            #
            #location ~ \.php$ {
            #    root           html;
            #    fastcgi_pass   127.0.0.1:9000;
            #    fastcgi_index  index.php;
            #    fastcgi_param  SCRIPT_FILENAME  /scripts$fastcgi_script_name;
            #    include        fastcgi_params;
            #}

            # deny access to .htaccess files, if Apache's document root
            # concurs with nginx's one
            #
            #location ~ /\.ht {
            #    deny  all;
            #}
        }


        # another virtual host using mix of IP-, name-, and port-based configuration
        #
        #server {
        #    listen       8000;
        #    listen       somename:8080;
        #    server_name  somename  alias  another.alias;

        #    location / {
        #        root   html;
        #        index  index.html index.htm;
        #    }
        #}


        # HTTPS server
        #
        #server {
        #    listen       443 ssl;
        #    server_name  localhost;

        #    ssl_certificate      cert.pem;
        #    ssl_certificate_key  cert.key;

        #    ssl_session_cache    shared:SSL:1m;
        #    ssl_session_timeout  5m;

        #    ssl_ciphers  HIGH:!aNULL:!MD5;
        #    ssl_prefer_server_ciphers  on;

        #    location / {
        #        root   html;
        #        index  index.html index.htm;
        #    }
        #}

    }
    ```

- 其余内网机器执行命令

```shell
wget http://<nginx-server-ip>:8080/datakit.yaml 
wget http://<nginx-server-ip>:8080/datakit-amd64-{{.Version}}.tar 
```

- 解压镜像命令

```shell
# docker 
docker load -i /k8sdata/datakit/datakit-amd64-{{.Version}}.tar

# containerd
ctr -n=k8s.io image import /k8sdata/datakit/datakit-amd64-{{.Version}}.tar

```

- 启动 DataKit 容器

```shell
kubectl apply -f datakit.yaml
```

### 全离线安装 {#k8s-offilne-all}

当环境完全没有外网的情况下，只能通过移动硬盘（U 盘）等方式将安装包从公网下载到内网。

- 解压镜像命令

```shell
# docker 
docker load -i datakit-amd64-{{.Version}}.tar

# containerd
ctr -n=k8s.io image import datakit-amd64-{{.Version}}.tar
```

- 集群控制机执行启动命令

``` shell
kubectl apply -f datakit.yaml
```

- 更新命令

```shell
# 需先解压镜像
kubectl patch -n datakit daemonsets.apps datakit -p '{"spec": {"template": {"spec": {"containers": [{"image": "pubrepo.<<<custom_key.brand_main_domain>>>/datakit/datakit:{{.Version}}","name": "datakit"}]}}}}'
```
