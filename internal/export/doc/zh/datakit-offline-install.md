<!-- markdownlint-disable MD046 MD034 -->

# 离线部署
---

某些时候，目标机器没有公网访问出口，按照如下方式可离线安装 DataKit。

## 签名文件要求 {#artifact-signatures}

安装器会自动校验 DataKit 和 Upgrader。从 2.20.0 起，完整离线包已包含所需的 `.manifest` 和 `.manifest.sig` 文件。请从官方地址获取安装器或离线包，并通过可信渠道传入内网。自建镜像需同步签名文件。详见[安装制品校验](datakit-install.md#artifact-verification)。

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

全离线安装有两种方式：

- 简单模式：直接将 U 盘内的文件拷贝到每一台主机上，安装 DataKit。但简单模式目前**不支持**安装阶段通过[环境变量来做一些设置](datakit-install.md#extra-envs)。
- 高级模式：在内网部署一个 Nginx，通过 Nginx 构建一个文件服务器，以替代 static.<<<custom_key.brand_main_domain>>>

### 简单模式 {#offline-simple}

<!-- markdownlint-disable MD046 MD034 -->
{{ $source := "datakit" }}{{ if .VersionAtLeast "2.0.0" }}{{ $source = "datakit-v2" }}{{ end }}
{{if .VersionAtLeast "2.20.0"}}

从任意联网电脑上选择目标机器对应的 ZIP（2.20.0 起提供），传到离线机器并解压。以下命令在解压目录中执行。

=== "Linux"

    - **x86-64** · [标准版](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit-offline-linux-amd64-{{.Version}}.zip) · [Lite](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_lite-offline-linux-amd64-{{.Version}}.zip) · [ELinker](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_elinker-offline-linux-amd64-{{.Version}}.zip)
    - **x86-32** · [标准版](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit-offline-linux-386-{{.Version}}.zip) · [Lite](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_lite-offline-linux-386-{{.Version}}.zip) · [ELinker](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_elinker-offline-linux-386-{{.Version}}.zip)
    - **ARM64** · [标准版](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit-offline-linux-arm64-{{.Version}}.zip) · [Lite](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_lite-offline-linux-arm64-{{.Version}}.zip) · [ELinker](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_elinker-offline-linux-arm64-{{.Version}}.zip)
    - **ARM32** · [标准版](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit-offline-linux-arm-{{.Version}}.zip) · [Lite](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_lite-offline-linux-arm-{{.Version}}.zip) · [ELinker](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_elinker-offline-linux-arm-{{.Version}}.zip)

=== "Windows"

    - **x86-64** · [标准版](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit-offline-windows-amd64-{{.Version}}.zip) · [Lite](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_lite-offline-windows-amd64-{{.Version}}.zip) · [ELinker](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_elinker-offline-windows-amd64-{{.Version}}.zip)
    - **x86-32** · [标准版](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit-offline-windows-386-{{.Version}}.zip) · [Lite](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_lite-offline-windows-386-{{.Version}}.zip) · [ELinker](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_elinker-offline-windows-386-{{.Version}}.zip)

=== "macOS"

    - **Intel** · [标准版](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit-offline-darwin-amd64-{{.Version}}.zip) · [Lite](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_lite-offline-darwin-amd64-{{.Version}}.zip) · [ELinker](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_elinker-offline-darwin-amd64-{{.Version}}.zip)
    - **Apple Silicon** · [标准版](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit-offline-darwin-arm64-{{.Version}}.zip) · [Lite](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_lite-offline-darwin-arm64-{{.Version}}.zip) · [ELinker](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_elinker-offline-darwin-arm64-{{.Version}}.zip)

较早版本可使用对应安装器的 `--download-only`。1.x 安装器从 `/datakit/` 获取，2.x 从 `/datakit-v2/` 获取。

{{else}}

在与目标机器系统和架构相同的联网机器上，下载对应版本的安装器（其他架构请替换链接中的 `amd64`）。[Linux x86-64](https://static.<<<custom_key.brand_main_domain>>>/{{ $source }}/installer-linux-amd64-{{.Version}}) · [Windows x86-64](https://static.<<<custom_key.brand_main_domain>>>/{{ $source }}/installer-windows-amd64-{{.Version}}.exe)

将安装器保存为 `installer-linux-amd64` 或 `installer-windows-amd64.exe`，在该目录中运行它并加上 `--download-only`，然后将整个目录复制到离线机器。Lite 或 ELinker 分别加上 `--lite=true` 或 `--elinker=true`。

{{end}}

安装和升级命令以 x86-64 标准版为例。macOS 使用 `darwin`。其他架构或版本类型请按目录中的实际文件名替换。

如需 APM 自动注入，将对应的可选包放入同一目录，并把文件名追加到安装命令的 `--srcs` 中。[Linux x86-64](https://static.<<<custom_key.brand_main_domain>>>/{{ $source }}/datakit-apm-inject-linux-amd64-{{.Version}}.tar.gz) · [Linux ARM64](https://static.<<<custom_key.brand_main_domain>>>/{{ $source }}/datakit-apm-inject-linux-arm64-{{.Version}}.tar.gz)

#### 安装 {#simple-install}

=== "Linux/macOS"

    需以 root 权限运行：

    ```shell
    chmod +x installer-linux-amd64
    ./installer-linux-amd64 --offline --dataway "https://openway.<<<custom_key.brand_main_domain>>>?token=<YOUR-TOKEN>" --srcs datakit-linux-amd64-{{.Version}}.tar.gz,dk_upgrader-linux-amd64{{if .VersionAtLeast "2.17.0"}}-{{.Version}}{{end}}.tar.gz,data.tar.gz
    ```

=== "Windows"

    需以 administrator 权限运行 Powershell 执行：

    ```powershell
    .\installer-windows-amd64.exe --offline --dataway "https://openway.<<<custom_key.brand_main_domain>>>?token=<YOUR-TOKEN>" --srcs datakit-windows-amd64-{{.Version}}.tar.gz,dk_upgrader-windows-amd64{{if .VersionAtLeast "2.17.0"}}-{{.Version}}{{end}}.tar.gz,data.tar.gz
    ```

#### 升级 {#simple-upgrade}

=== "Linux/macOS"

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

### 全托管模式 {#offline-advanced}

全托管模式指，在用户内网构建一个文件服务器，将公网 CDN 安装包全部托管到用户本地环境，以替代公网 CDN 功能。

安装和指定版本升级均使用带版本号的脚本。1.x 的公网目录为 `/datakit/`，2.x 为 `/datakit-v2/`。内网 Nginx 的目录可自行命名。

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

- 以下示例将 Linux 和 Windows 制品下载到 Nginx 服务器的 */datakit* 目录。用于 macOS 时，请按相同方式同步目标架构的 Darwin 安装器、DataKit、Upgrader 和对应的签名文件。

???- Info "下载安装包脚本（点击点开）"

    ```shell
    #!/bin/bash
    
    # NOTE: datakit-apm-inject not support for 32-bit platform and all Windows platform.
    
    mkdir -p /datakit
    mkdir -p /datakit/apm_lib
    base_url="https://static.<<<custom_key.brand_main_domain>>>/{{ $source }}"
    download_artifact() {
      local url="$base_url/$1"
      wget -N -P /datakit "$url"{{if .VersionAtLeast "2.19.0"}} "$url.manifest" "$url.manifest.sig"{{end}} || exit 1
    }

    download_artifact install-{{.Version}}.sh
    download_artifact install-{{.Version}}.ps1
    wget -N -P /datakit "$base_url/data.tar.gz" || exit 1
    
    # linux-amd64
    download_artifact installer-linux-amd64-{{.Version}}
    download_artifact datakit-linux-amd64-{{.Version}}.tar.gz
    download_artifact datakit_lite-linux-amd64-{{.Version}}.tar.gz
    download_artifact dk_upgrader-linux-amd64{{if .VersionAtLeast "2.17.0"}}-{{.Version}}{{end}}.tar.gz
    wget -P /datakit "$base_url/datakit-apm-inject-linux-amd64-{{.Version}}.tar.gz"
    
    # linux-386
    download_artifact installer-linux-386-{{.Version}}
    download_artifact datakit-linux-386-{{.Version}}.tar.gz
    download_artifact datakit_lite-linux-386-{{.Version}}.tar.gz
    download_artifact dk_upgrader-linux-386{{if .VersionAtLeast "2.17.0"}}-{{.Version}}{{end}}.tar.gz
    
    # linux-arm64
    download_artifact installer-linux-arm64-{{.Version}}
    download_artifact datakit-linux-arm64-{{.Version}}.tar.gz
    download_artifact datakit_lite-linux-arm64-{{.Version}}.tar.gz
    download_artifact dk_upgrader-linux-arm64{{if .VersionAtLeast "2.17.0"}}-{{.Version}}{{end}}.tar.gz
    wget -P /datakit "$base_url/datakit-apm-inject-linux-arm64-{{.Version}}.tar.gz"
    
    # linux-arm
    download_artifact installer-linux-arm-{{.Version}}
    download_artifact datakit-linux-arm-{{.Version}}.tar.gz
    download_artifact datakit_lite-linux-arm-{{.Version}}.tar.gz
    download_artifact dk_upgrader-linux-arm{{if .VersionAtLeast "2.17.0"}}-{{.Version}}{{end}}.tar.gz
    
    # windows-amd64
    download_artifact installer-windows-amd64-{{.Version}}.exe
    download_artifact datakit-windows-amd64-{{.Version}}.tar.gz
    download_artifact datakit_lite-windows-amd64-{{.Version}}.tar.gz
    download_artifact dk_upgrader-windows-amd64{{if .VersionAtLeast "2.17.0"}}-{{.Version}}{{end}}.tar.gz
    
    # windows-386
    download_artifact installer-windows-386-{{.Version}}.exe
    download_artifact datakit-windows-386-{{.Version}}.tar.gz
    download_artifact datakit_lite-windows-386-{{.Version}}.tar.gz
    download_artifact dk_upgrader-windows-386{{if .VersionAtLeast "2.17.0"}}-{{.Version}}{{end}}.tar.gz
    
    # 仅当 CDN 的 version 与镜像目标版本相同时，取消以下三行注释以启用自动升级。
    # download_artifact install.sh
    # download_artifact install.ps1
    # download_artifact version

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

在内网机器上，将示例中的 Nginx 地址和 DataWay token 替换为实际值。

<!-- markdownlint-disable MD046 MD034 -->
=== "Linux/Mac"

    ```shell
    export DK_INSTALLER_BASE_URL="http://nginx.example:8080/datakit"
    export HTTPS_PROXY="http://1.2.3.4:9530"
    curl -fL "$DK_INSTALLER_BASE_URL/install-{{.Version}}.sh" -o install-{{.Version}}.sh &&
      DK_DATAWAY="https://openway.<<<custom_key.brand_main_domain>>>?token=<TOKEN>" bash install-{{.Version}}.sh
    ```

=== "Windows"

    ```powershell
{{ InstallCmd 4
(.WithPlatform "windows")
(.WithEnvs "HTTPS_PROXY" "http://1.2.3.4:9530")
(.WithEnvs "DK_INSTALLER_BASE_URL" "http://nginx.example:8080/datakit")
(.WithSourceURL "$env:DK_INSTALLER_BASE_URL")
(.WithVersion (printf "-%s" .Version))
}}
    ```

到此为止，离线安装完成。注意，此处还额外设置了 `HTTPS_PROXY` 以支持代理。

---

#### 升级 {#advance-upgrade}

将目标版本同步到镜像后，在内网机器上执行以下命令。

<!-- markdownlint-disable MD034 -->
=== "Linux/Mac"

    ```shell
    export DK_INSTALLER_BASE_URL="http://nginx.example:8080/datakit"
    curl -fL "$DK_INSTALLER_BASE_URL/install-{{.Version}}.sh" -o install-{{.Version}}.sh &&
      DK_UPGRADE=1 bash install-{{.Version}}.sh
    ```

=== "Windows"

    ```powershell
{{ InstallCmd 4
(.WithPlatform "windows")
(.WithUpgrade true)
(.WithEnvs "DK_INSTALLER_BASE_URL" "http://nginx.example:8080/datakit")
(.WithSourceURL "$env:DK_INSTALLER_BASE_URL")
(.WithVersion (printf "-%s" .Version))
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
