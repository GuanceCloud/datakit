
# Offline Deployment
---

In some cases, the target machine does not have a public access exit, so you can install DataKit offline as follows.

## Required signature files {#artifact-signatures}

The installer verifies DataKit and Upgrader automatically. Starting with 2.20.0, the offline bundle includes the required `.manifest` and `.manifest.sig` files. Obtain the installer or bundle from the official source and transfer it through a trusted channel. Private mirrors must also carry the signature files. See [installation artifact verification](datakit-install.md#artifact-verification).

## Agent Installation {#install-via-proxy}

If there is a machine in the intranet that can access the external, a proxy can be deployed at the node to proxy the access traffic of the intranet machine through the machine.

> **Installing DataKit 1.x:** The examples in this section install DataKit `2.x` by default, so public download URLs use the `/datakit-v2/` path. To install DataKit `1.x`, replace `/datakit-v2/` with `/datakit/` in the example URLs. The static resource domain in each URL is rendered for the current documentation brand.

At present, DataKit has a inner proxy collector; The same goal can also be achieved through Nginx forward proxy function. The basic work flow is as follows:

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

### Preconditions {#requrements}

<!-- markdownlint-disable MD046 MD034 -->

- Install a DataKit on a machine with a public network exit [in the normal installation mode](datakit-install.md), and turn on the proxy collector on the DataKit, assuming that the [proxy](../integrations/proxy.md) collector is located in DataKit IP 1.2. 3.4, with the following configuration:

```toml
[[inputs.proxy]]
  ## default bind ip address
  bind = "0.0.0.0" 
  ## default bind port
  port = 9530
```

- Or Nginx ready to configure the forward proxy

???+ warning "Use the complete proxy installation command"

    Use the complete command below for your platform. Adjust the proxy address and port, and set `DK_DATAWAY` to your workspace URL (including the token). Do not just add `HTTPS_PROXY` to the normal installation command copied from Studio.

    The Linux/Mac examples run `curl` inside Bash with the proxy variable already available; the Windows examples pass proxy options to `Start-BitsTransfer`. Preserve the command structure, quotes, and options.

=== "Linux/Mac"

    - Use the DataKit proxy
    
    Use the complete command below, replacing `http://1.2.3.4:9530` with your proxy address:
    
    ```shell
{{ InstallCmd 4 (.WithPlatform "unix") (.WithEnvs "HTTPS_PROXY" "http://1.2.3.4:9530") (.WithProxy true) }}
    ```

    - Using the Nginx proxy
    
    Use the complete command below, adjusting the Nginx address and proxy port to match your configuration:
    
    ```shell
{{ InstallCmd 4 (.WithPlatform "unix") (.WithEnvs "HTTPS_PROXY" "http://1.2.3.4:9530") (.WithProxy true) (.WithEnvs "DK_PROXY_TYPE" "nginx") (.WithEnvs "DK_NGINX_IP" "1.2.3.4") }}
    ```

=== "Windows"

    - Using the DataKit proxy
    
    Use the complete command below, replacing `1.2.3.4:9530` with your proxy address:
    
    ```powershell
{{ InstallCmd 4
(.WithPlatform "windows")
(.WithBitstransferOpts "-ProxyUsage Override -ProxyList $env:HTTPS_PROXY")
(.WithEnvs "HTTPS_PROXY" "1.2.3.4:9530")
}}
    ```

    - Using the Nginx proxy
    
    Use the complete command below, adjusting the Nginx address and proxy port to match your configuration:
    
    ```powershell
{{ InstallCmd 4
(.WithPlatform "windows")
(.WithBitstransferOpts "-ProxyUsage Override -ProxyList $env:DK_NGINX_IP")
(.WithEnvs "DK_PROXY_TYPE" "nginx")
(.WithEnvs "DK_NGINX_IP" "1.2.3.4")
}}
    ```

    > Note: Other setup parameter settings are the same as [normal setup](datakit-install.md).

---

## Full Offline Installation {#offline}

When there is no external network in the environment, the installation package can only be downloaded from the public network to the internal network by moving the hard disk (U disk).

There are two strategies to choose from for full offline installation:

- Simple mode: Directly copy the files in the U disk to each host and install DataKit. However, Simple Mode currently does **not support** [setting through environment variables](datakit-install.md#extra-envs) during installation.
- Advanced mode: Deploy a Nginx on the intranet and build a file server with Nginx instead of static.<<<custom_key.brand_main_domain>>>.

### Simple Mode {#offline-simple}

{{ $source := "datakit" }}{{ if .VersionAtLeast "2.0.0" }}{{ $source = "datakit-v2" }}{{ end }}
{{if .VersionAtLeast "2.20.0"}}

On any computer with internet access, download the ZIP for the target machine (available since 2.20.0). Transfer it to the offline machine, extract it, and run the commands below from the extracted directory.

=== "Linux"

    - **x86-64** · [Standard](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit-offline-linux-amd64-{{.Version}}.zip) · [Lite](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_lite-offline-linux-amd64-{{.Version}}.zip) · [ELinker](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_elinker-offline-linux-amd64-{{.Version}}.zip)
    - **x86-32** · [Standard](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit-offline-linux-386-{{.Version}}.zip) · [Lite](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_lite-offline-linux-386-{{.Version}}.zip) · [ELinker](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_elinker-offline-linux-386-{{.Version}}.zip)
    - **ARM64** · [Standard](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit-offline-linux-arm64-{{.Version}}.zip) · [Lite](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_lite-offline-linux-arm64-{{.Version}}.zip) · [ELinker](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_elinker-offline-linux-arm64-{{.Version}}.zip)
    - **ARM32** · [Standard](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit-offline-linux-arm-{{.Version}}.zip) · [Lite](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_lite-offline-linux-arm-{{.Version}}.zip) · [ELinker](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_elinker-offline-linux-arm-{{.Version}}.zip)

=== "Windows"

    - **x86-64** · [Standard](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit-offline-windows-amd64-{{.Version}}.zip) · [Lite](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_lite-offline-windows-amd64-{{.Version}}.zip) · [ELinker](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_elinker-offline-windows-amd64-{{.Version}}.zip)
    - **x86-32** · [Standard](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit-offline-windows-386-{{.Version}}.zip) · [Lite](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_lite-offline-windows-386-{{.Version}}.zip) · [ELinker](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_elinker-offline-windows-386-{{.Version}}.zip)

=== "macOS"

    - **Intel** · [Standard](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit-offline-darwin-amd64-{{.Version}}.zip) · [Lite](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_lite-offline-darwin-amd64-{{.Version}}.zip) · [ELinker](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_elinker-offline-darwin-amd64-{{.Version}}.zip)
    - **Apple Silicon** · [Standard](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit-offline-darwin-arm64-{{.Version}}.zip) · [Lite](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_lite-offline-darwin-arm64-{{.Version}}.zip) · [ELinker](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit_elinker-offline-darwin-arm64-{{.Version}}.zip)

For earlier versions, use the matching installer with `--download-only`. The installer is under `/datakit/` for 1.x and `/datakit-v2/` for 2.x.

{{else}}

Download the matching installer on an internet-connected machine with the same OS and architecture as the target. For other architectures, replace `amd64` in the URL. [Linux x86-64](https://static.<<<custom_key.brand_main_domain>>>/{{ $source }}/installer-linux-amd64-{{.Version}}) · [Windows x86-64](https://static.<<<custom_key.brand_main_domain>>>/{{ $source }}/installer-windows-amd64-{{.Version}}.exe)

Save the installer as `installer-linux-amd64` or `installer-windows-amd64.exe`, run it from that directory with `--download-only`, and copy the directory to the offline machine. Add `--lite=true` or `--elinker=true` for those editions.

{{end}}

The install and upgrade commands use the x86-64 Standard edition. Use `darwin` for macOS and substitute the filenames in the directory for other architectures or editions.

For APM auto-instrumentation, place the optional package in the same directory and add its filename to `--srcs` when installing. [Linux x86-64](https://static.<<<custom_key.brand_main_domain>>>/{{ $source }}/datakit-apm-inject-linux-amd64-{{.Version}}.tar.gz) · [Linux ARM64](https://static.<<<custom_key.brand_main_domain>>>/{{ $source }}/datakit-apm-inject-linux-arm64-{{.Version}}.tar.gz)

#### Installation {#simple-install}

=== "Linux/macOS"

    To run with root privileges:
    
    ```shell
    chmod +x installer-linux-amd64
    ./installer-linux-amd64 --offline --dataway "https://openway.<<<custom_key.brand_main_domain>>>?token=<YOUR-TOKEN>" --srcs datakit-linux-amd64-{{ .Version }}.tar.gz,dk_upgrader-linux-amd64{{if .VersionAtLeast "2.17.0"}}-{{.Version}}{{end}}.tar.gz,data.tar.gz
    ```

=== "Windows"

    You need to run the Powershell with administrator privileges to execute:
    
    ```powershell
    .\installer-windows-amd64.exe --offline --dataway "https://openway.<<<custom_key.brand_main_domain>>>?token=<YOUR-TOKEN>" --srcs datakit-windows-amd64-{{.Version}}.tar.gz,dk_upgrader-windows-amd64{{if .VersionAtLeast "2.17.0"}}-{{.Version}}{{end}}.tar.gz,data.tar.gz
    ```

#### Upgrade {#simple-upgrade}

=== "Linux/macOS"

    To run with root privileges:

    ```shell
    chmod +x installer-linux-amd64
    ./installer-linux-amd64 --offline --upgrade --srcs datakit-linux-amd64-{{ .Version }}.tar.gz,data.tar.gz
    ```

=== "Windows"

    You need to run the Powershell with administrator privileges to execute:

    ```powershell
    .\installer-windows-amd64.exe --offline --upgrade --srcs datakit-windows-amd64-{{.Version}}.tar.gz,data.tar.gz
    ```

### Fully Managed Mode {#offline-advanced}

Fully Managed Mode refers to building a file server within the user's internal network, hosting all public CDN installation packages in the user's local environment to replace the functionality of the public CDN.

Use the versioned scripts for installation and for upgrades to a specific release. The public directory is `/datakit/` for 1.x and `/datakit-v2/` for 2.x. You can choose the local Nginx directory name.

Currently, DataKit's installation address is a public network address, and all binary data as well as installation scripts are downloaded from the CDN site static.<<<custom_key.brand_main_domain>>>. For machines that cannot access this site, a file server can be deployed within the internal network to replace the static.<<<custom_key.brand_main_domain>>> site.

The workflow of Fully Managed Mode is as follows:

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

Prepare a machine that can be accessed on the intranet, install Nginx on the machine, and download (or copy) the files required for DataKit installation to the Nginx server, so that other machines can download the installation files from the Nginx file server to complete the installation.

#### Setting up the Nginx file server {#nginx-config}

Add configuration in nginx.conf

```txt
server {
    listen 8080;
    server_name _;
    ## Map to the following directory
    location / {
        root /;
        autoindex on;
        autoindex_exact_size off;
        autoindex_localtime on;
        charset utf-8,gbk;
    }
}
```

Restart Nginx：

```shell
nginx -t        # test configuration
nginx -s reload # reload configuration
```

- The example downloads Linux and Windows artifacts to */datakit* on the Nginx server. For macOS, also mirror the Darwin installer, DataKit, and Upgrader for the target architecture, with their signature files where applicable.

???- Info "Download packages"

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
    
    # For automatic upgrades, uncomment these lines only when the CDN version matches the mirrored release.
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

Keep the version in the `dk_upgrader` package name and match it to the DataKit version being installed, for example *dk_upgrader-linux-amd64-{{.Version}}.tar.gz*. The installer downloads the versioned package first. Only if that file returns HTTP 404 does it try *dk_upgrader-linux-amd64.tar.gz* in the same directory, for compatibility with older offline sources that only provide the package without a version suffix.

If an older installer still requests the `dk_upgrader` package without a version suffix and receives HTTP 404, copy the matching versioned package on the file server to provide a compatibility file. For Linux amd64 with files stored in */datakit*, run:

```shell
cp /datakit/dk_upgrader-linux-amd64-{{.Version}}.tar.gz \
   /datakit/dk_upgrader-linux-amd64.tar.gz
```

Confirm that `http://[Nginx-Server]:8080/datakit/dk_upgrader-linux-amd64.tar.gz` is downloadable, then rerun the original installation command. Substitute the appropriate OS and architecture for other platforms.

#### Install {#advance-install}

On the intranet machine, replace the example Nginx address and DataWay token with your own values.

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

So far, the offline installation is complete. Note that HTTPS_PROXY is additionally set here.

---

#### Upgrade {#advance-upgrade}

After mirroring the target release, run the following command on the intranet machine.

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

## Kubernetes Offline Deployment {#k8s-offline}

### Bash Script Assisted Installation {#Auxiliary-installation}

Here is a simple script to help you complete the tasks of password free login, file distribution and image decompression.

???- note "`datakit_tools.sh` (Stand-alone open)"
    ```shell
    #!/bin/bash
    # Please modify the host IP to be password-free
    host_ip=(
      10.200.14.112
      10.200.14.113
      10.200.14.114
    )
    # Please change the login password
    psd='123.com'

    menu() {
      echo -e "\e[33m------Please select the required operation------\e[0m"
      echo -e "\e[33m1. Set SSH remote keyless login\e[0m"
      echo -e "\e[33m2. Scp remote transfer file\e[0m"
      echo -e "\e[33m3. Remote decompression image\e[0m"
      read -p "Please enter an option:" num
    }

    # Send ssh-copy-id to the host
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
    read  -p "Please enter the file name to transfer (multiple files can be passed in): " file_name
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
    read -p "Please enter the file name to extract: " file_name
    # Remotely unzip image packets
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
            
      echo -e "\e[31mPlease enter the number in the option{1|2|3}\e[0m"
    esac
    }

    menu
    CASE
    read -p "Do you want to continue with the list operation? [y/n]：" a
    while [ "${a}" == "y" ]
      do
        menu 
        CASE
        read -p "Do you want to continue with the list operation? [y/n]：" a
        continue
    done
    ```

```shell
# You need to modify the host IP and login password in the script, and then complete the operation according to the guidance.
chmod +x datakit_tools.sh
./datakit_tools.sh
```

### Agent Installation {#k8s-install-via-proxy}

**If there is a machine in the intranet that can connect to the internet, you can deploy a nginx server on this node to use as the image acquisition.**

> **Installing DataKit 1.x:** The `datakit.yaml` download URL in this section points to the DataKit `2.x` `/datakit-v2/` path by default. To install DataKit `1.x`, replace `/datakit-v2/` with `/datakit/` in the URL. The static resource domain in each URL is rendered for the current documentation brand.

- Download `datakit.yaml` and DataKit image files

```shell
wget https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit.yaml -P /home/guance/
```

- Download the DataKit image and make it into a package

```shell
# Pull the image of the amd64 architecture and make it into an image package
docker pull --platform amd64 pubrepo.<<<custom_key.brand_main_domain>>>/datakit/datakit:{{.Version}}
docker save -o datakit-amd64-{{.Version}}.tar pubrepo.<<<custom_key.brand_main_domain>>>/datakit/datakit:{{.Version}}
mv datakit-amd64-{{.Version}}.tar /home/guance

# Pull the image of the arm64 architecture and make it into an image package
docker pull --platform arm64 pubrepo.<<<custom_key.brand_main_domain>>>/datakit/datakit:{{.Version}}
docker save -o datakit-arm64-{{.Version}}.tar pubrepo.<<<custom_key.brand_main_domain>>>/datakit/datakit:{{.Version}}
mv datakit-arm64-{{.Version}}.tar /home/guance

# Check whether the image architecture is correct
docker image inspect pubrepo.<<<custom_key.brand_main_domain>>>/datakit/datakit:{{.Version}} |grep Architecture

```

- Modify Nginx configuration agent

???- note "/etc/nginx/nginx.conf"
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

- Other intranet machines execute commands.

```shell
wget http://<nginx-server-ip>:8080/datakit.yaml 
wget http://<nginx-server-ip>:8080/datakit-amd64-{{.Version}}.tar 
```

- Unzip image command

```shell
# docker 
docker load -i /k8sdata/datakit/datakit-amd64-{{.Version}}.tar

# containerd
ctr -n=k8s.io image import /k8sdata/datakit/datakit-amd64-{{.Version}}.tar

```

- Start DataKit container

```shell
kubectl apply -f datakit.yaml
```

### Full Offline Installation {#k8s-offilne-all}

When there is no external network in the environment, the installation package needs be downloaded from the public network to the internal network through mobile hard disk (U disk).

- Unzip image command

```shell
# docker 
docker load -i datakit-amd64-{{.Version}}.tar

# containerd
ctr -n=k8s.io image import datakit-amd64-{{.Version}}.tar

```

- The cluster controller executes the start command

```shell
kubectl apply -f datakit.yaml
```

- Update command

```shell
# You need to decompress the image first
kubectl patch -n datakit daemonsets.apps datakit -p '{"spec": {"template": {"spec": {"containers": [{"image": "pubrepo.<<<custom_key.brand_main_domain>>>/datakit/datakit:<version>","name": "datakit"}]}}}}'
```
