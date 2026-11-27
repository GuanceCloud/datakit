
# Host Installation
---

<!-- markdownlint-disable MD046 -->

This article describes the basic installation of DataKit.

## 2.x and 1.x Version Policy {#major-version}

- `2.x` is the current mainline (for example `2.1.0`, `2.2.0`) and is the recommended target for new installs and future upgrades.
- `1.x` is the legacy mainline (for example `1.92.0`) for older systems or explicitly pinned legacy deployments.
- Auto-upgrade follows the latest version from the configured upgrade source. If the host is already running `2.x`, it can continue upgrading to the latest `2.x`.
- For hosts that cannot run `2.x`, use a manually specified `1.x` version when needed.

Minimum OS requirements for `2.x`:

- Linux: kernel >= `3.2`
- Windows: `Windows 10` / `Windows Server 2016` or newer
- macOS: `macOS 12` or newer, on Intel (amd64) or Apple Silicon (arm64)

`2.x` and `1.x` use separate install sources. Use `datakit-v2` (recommended):

- `https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/`：`2.x` install/upgrade source, **recommended for all new installs and upgrades**.
- `https://static.<<<custom_key.brand_main_domain>>>/datakit/`：`1.x` install/upgrade source, for legacy systems only.

The install script automatically selects the matching version line based on the download path. Since the two paths are independently published, `datakit-v2` only installs/upgrades to the latest `2.x`, and `datakit` only installs/upgrades to the latest `1.x` — they do not share version information. To manually install a `1.x` version, use a versioned script (for example `install-1.93.0.sh`).

Exception: With updated Linux and Windows scripts that support fallback, set `DK_ALLOW_V1_FALLBACK=1` to automatically use `1.x` for installation or upgrade when the OS does not support `2.x`.

## Installation artifact verification {#artifact-verification}

During online installation, the bootstrap script and installer fetch the signature files automatically. For offline installation, see [offline bundles](datakit-offline-install.md#offline-simple).

Signature-aware installers verify HTTPS certificates and authenticate DataKit packages and their installation/upgrade chain with RSA/SHA-256 signatures, version, platform, size, and SHA-256 checks before extraction, replacement, or execution. Missing or invalid signatures and untrusted certificates stop the affected installation operation; verification is never silently disabled. For private HTTPS mirrors, add the enterprise CA to the operating system trust store.

The Linux/macOS bootstrap script requires `openssl`; Windows uses the system .NET implementation. Obtain the initial bootstrap script through a trusted channel: subsequent verification cannot establish that script's own authenticity. An already trusted Upgrader verifies release metadata and upgrade scripts before executing them. Automatic upgrades reject version downgrades; an explicitly requested version may still select an older signed release.

Private mirrors must preserve each artifact's `.manifest` and `.manifest.sig` files. Verification uses public keys fixed at build time, never replacement keys from the mirror, and has no runtime bypass. A new installer cannot install unsigned legacy artifacts: the publisher must sign them, or administrators must use a separately managed legacy installation procedure. Do not automatically retry that legacy procedure after verification fails.

With `DK_ALLOW_V1_FALLBACK=1` explicitly set, an OS incompatible with `2.x` uses the separate `1.x` installation chain, which is outside the signature protection described above; signature verification failures never trigger this fallback.

Shared `data.tar.gz`, APM launcher, and Java/PHP resources do not require signatures and retain their existing download flow. Signatures cover DataKit packages (including Lite/ELinker), installer, Upgrader, installation scripts, and version metadata. Shared resources still rely on trusted download channels and controlled offline delivery. Signatures do not protect against a compromised signing key or build system.


## Register/log in to <<<custom_key.brand_name>>> {#regist-login}

<<<% if custom_key.brand_key == 'guance' %>>>
The browser visits the [<<<custom_key.brand_name>>> registration](https://auth.<<<custom_key.brand_main_domain>>>/redirectpage/register){:target="_blank"} portal, fills in the corresponding information, and then [logs in to <<<custom_key.brand_name>>>](https://console.<<<custom_key.brand_main_domain>>>/pageloading/login){:target="_blank"}.
<<<% else %>>>
The browser visits the [<<<custom_key.brand_name>>> registration](https://ap1-auth.<<<custom_key.brand_main_domain>>>/businessRegister){:target="_blank"} portal, fills in the corresponding information, and then [logs in to TrueWatch](https://console.<<<custom_key.brand_main_domain>>>/pageloading/login){:target="_blank"}.
<<<% endif %>>>

## Get the Installation Command {#get-install}

Log in to the workspace, click "Integration" on the left and select "DataKit" at the top, and you can see the installation commands of various platforms.

> Note that the following Linux/Mac/Windows installer can automatically identify the hardware platform (arm/x86, 32bit/64bit) without making a hardware platform selection.

On macOS, the installation script selects the native arm64 package on Apple Silicon, including when run from a Rosetta terminal, and the amd64 package on Intel Macs.

=== "Linux/macOS"

    The current 2.x installation script requires Bash. Make sure `bash` is installed:

    ```shell
{{ InstallCmd 4 (.WithPlatform "unix") }}
    ```

    After the installation is completed, you will see a prompt that the installation is successful at the terminal.

=== "Windows"

    Installation on Windows requires a Powershell command line installation and must run Powershell as an administrator. Press the Windows key, enter powershell to see the pop-up powershell icon, and right-click and select "Run as an administrator".
    
    ```powershell
{{ InstallCmd 4 (.WithPlatform "windows") }}
    ```

### Install DataKit lite {#lite-install}

You can specify the environment variable `DK_LITE` to install DataKit lite ([:octicons-tag-24: Version-1.14.0](changelog.md#cl-1.14.0)):

=== "Linux/macOS"

    ```shell
{{ InstallCmd 4 (.WithPlatform "unix") (.WithEnvs "DK_LITE" "1" ) }}
    ```

=== "Windows"

    ```powershell
{{ InstallCmd 4 (.WithPlatform "windows") (.WithEnvs "DK_LITE" "1" ) }}
    ```

DataKit lite only contains collectors as below:

| Collector Name                                                 | Description                                                                                                   |
| -------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------- |
| [`cpu`](../integrations/cpu.md)                                | Collect the CPU usage of the host                                                                             |
| [`disk`](../integrations/disk.md)                              | Collect disk occupancy                                                                                        |
| [`diskio`](../integrations/diskio.md)                          | Collect the disk IO status of the host                                                                        |
| [`mem`](../integrations/mem.md)                                | Collect the memory usage of the host                                                                          |
| [`swap`](../integrations/swap.md)                              | Collect Swap memory usage                                                                                     |
| [`system`](../integrations/system.md)                          | Collect the load of host operating system                                                                     |
| [`net`](../integrations/net.md)                                | Collect host network traffic                                                                                  |
| [`host_processes`](../integrations/host_processes.md)          | Collect the list of resident (surviving for more than 10min) processes on the host                            |
| [`hostobject`](../integrations/hostobject.md)                  | Collect basic information of host computer (such as operating system information, hardware information, etc.) |
| [DataKit(dk)](../integrations/dk.md)                           | Collect DataKit running metrics                                                                               |
| [RUM(rum)](../integrations/rum.md)                             | Collect user access monitoring data                                                                           |
| [Net dialtesting(dialtesting)](../integrations/dialtesting.md) | Collect the data generated by dialing test                                                                    |
| [Prom (prom)](../integrations/prom.md)                         | Collect data exposed by Prometheus Exporters                                                                  |
| [logging](../integrations/logging.md)                          | Collect file log data                                                                                         |

### Install DataKit eBPF Span Linker Version {#elinker-install}

You can specify the environment variable `DK_ELINKER` to install DataKit ELinker ([:octicons-tag-24: Version-1.30.0](changelog.md#cl-1.30.0)):

=== "Linux/macOS"

    ```shell
{{ InstallCmd 4 (.WithPlatform "unix") (.WithEnvs "DK_ELINKER" "1" ) }}
    ```

=== "Windows"

    ```powershell
{{ InstallCmd 4 (.WithPlatform "windows") (.WithEnvs "DK_ELINKER" "1" ) }}
    ```

DataKit ELinker only contains collectors as below:

| Collector Name                                | Description                                                                                                   |
| --------------------------------------------- | ------------------------------------------------------------------------------------------------------------- |
| [`cpu`](../integrations/cpu.md)               | Collect the CPU usage of the host                                                                             |
| [`disk`](../integrations/disk.md)             | Collect disk occupancy                                                                                        |
| [`diskio`](../integrations/diskio.md)         | Collect the disk IO status of the host                                                                        |
| [`ebpftrace`](../integrations/ebpftrace.md)   | Receive eBPF trace span and link these spans to generate trace id                                             |
| [`mem`](../integrations/mem.md)               | Collect the memory usage of the host                                                                          |
| [`swap`](../integrations/swap.md)             | Collect Swap memory usage                                                                                     |
| [`system`](../integrations/system.md)         | Collect the load of host operating system                                                                     |
| [`net`](../integrations/net.md)               | Collect host network traffic                                                                                  |
| [`hostobject`](../integrations/hostobject.md) | Collect basic information of host computer (such as operating system information, hardware information, etc.) |
| [`DataKit(dk)`](../integrations/dk.md)        | Collect DataKit running metrics                                                                               |

### Install Specific Version {#version-install}

You can install a specific DataKit version, for example 2.12.0:

```shell
{{ InstallCmd 0 (.WithPlatform "unix") (.WithVersion "-2.12.0") }}
```

And the same as Windows:

```powershell
{{ InstallCmd 0 (.WithPlatform "windows") (.WithVersion "-2.12.0") }}
```

## Extra Environments {#extra-envs}

If you need to define some DataKit configuration during the installation phase, you can add environment variables to the installation command, just append them before `DK_DATAWAY` For example, append the `DK_NAMESPACE` setting:

=== "Linux/macOS"

    ```shell
{{ InstallCmd 4 (.WithPlatform "unix") (.WithEnvs "DK_NAMESPACE" "[NAMESPACE]" ) }}
    ```

=== "Windows"

    ```powershell
{{ InstallCmd 4 (.WithPlatform "windows") (.WithEnvs "DK_NAMESPACE" "[NAMESPACE]" ) }}
    ```

The setting format of the two environment variables is:

```shell
# Windows: Multiple environment variables are divided by semicolons
$env:NAME1="value1"; $env:Name2="value2"

# Linux/Mac: Multiple environment variables are divided by spaces
NAME1="value1" NAME2="value2"
```

The environment variables supported by the installation script are as follows (supported by the whole platform).

???+ note

    These environment variable settings are not supported for [full offline installation](datakit-offline-install.md#offline). However, these environment variables can be set by [proxy](datakit-offline-install.md#install-via-proxy) and [setting local installation address](datakit-offline-install.md#offline-advanced).

### Most Commonly Used Environment Variables {#common-envs}

- `DK_DATAWAY`: Specify the DataWay address, and the DataKit installation command has been brought by default
- `DK_GLOBAL_TAGS`: Deprecated, DK_GLOBAL_HOST_TAGS instead
- `DK_GLOBAL_HOST_TAGS`: Support the installation phase to fill in the global host tag, format example: `host=__datakit_hostname,host_ip=__datakit_ip` (multiple tags are separated by English commas)
- `DK_GLOBAL_ELECTION_TAGS`: Support filling in the global election tag during the installation phase，format example: `project=my-porject,cluster=my-cluster` (support filling in the global election tag during the installation phase)
- `DK_MEASUREMENT_VERSION`: Support writing the global measurement version during installation/upgrade. Available values: `v1`/`v2`. Empty by default; when it is not empty, it has higher runtime priority than `measurement_version` in input configuration files
- `DK_DEF_INPUTS`: List of collector names opened by default, format example: `cpu,mem,disk`. We can also ban some default inputs by putting a `-` prefix at input name, such as `-cpu,-mem,-disk`. But if mixed them, such as `cpu,mem,-disk,-system`, we only accept the banned list, the effect is only `disk` and `system` disabled, but others enabled.
- `DK_CLOUD_PROVIDER`: Support filling in cloud vendors during installation (Currently support following clouds `aliyun/aws/tencent/hwcloud/azure`). **Deprecated:** DataKit can infer cloud type automatically.
- `DK_LITE`： When installing the simplified DataKit, you can set this variable to `1`. ([:octicons-tag-24: Version-1.14.0](changelog.md#cl-1.14.0))

???+ tip "Disable all default inputs[:octicons-tag-24: Version-1.5.5](changelog.md#cl-1.5.5)"

    We can set `DK_DEF_INPUTS` to `-` to disable all default inputs:

    ```shell
    DK_DEF_INPUTS="-" \
    DK_DATAWAY=https://openway.<<<custom_key.brand_main_domain>>>?token=<TOKEN> \
    bash -c "$(curl -L https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/install.sh)"
    ```

    Beside, if DataKit has been installed before, we must delete all default inputs *.conf* files manually. During installing, DataKit able to add new inputs configure, not cant delete them.

### Non-Administrator User Installation {#non-admin-install}

DataKit installation requires relatively high user permissions, so it is installed as the `root` user by default. If necessary, it can also be installed using other high-privilege users.

First, create the corresponding non-`root` user and user group (e.g., `datakit`). The following commands are for reference only:

=== "CentOS/RedHat"

    ```sh
    # Create system user group 'datakit'
    groupadd --system datakit

    # Create system user 'datakit' and add it to the 'datakit' group (both username and group name are 'datakit' here)
    adduser --system --no-create-home datakit -g datakit

    # Disable login for the 'datakit' user (for CentOS/RedHat-based Linux)
    usermod -s /sbin/nologin datakit

    # Set Docker socket permissions (if used)
    chgrp datakit /var/run/docker.sock
    chmod g+r /var/run/docker.sock

    # Set Containerd socket permissions (if used)
    chgrp datakit /var/run/containerd/containerd.sock
    ```

=== "Ubuntu/Debian"

    ```sh
    # On Ubuntu, the command to create a user and add it to a group simultaneously may report an error; in this case, split it into two steps

    # Create system user group 'datakit'
    groupadd --system datakit

    # Create system user 'datakit'
    adduser --system --no-create-home datakit

    # Add the 'datakit' user to the 'datakit' group
    usermod -a -G datakit datakit

    # Disable login for the 'datakit' user (for Ubuntu/Debian-based Linux)
    usermod -s /usr/sbin/nologin datakit

    # Set Docker socket permissions (if used)
    chgrp datakit /var/run/docker.sock
    chmod g+r /var/run/docker.sock

    # Set Containerd socket permissions (if used)
    chgrp datakit /var/run/containerd/containerd.sock
    chmod g+r /var/run/containerd/containerd.sock
    ```

=== "Other Linux Distributions"

    ```sh
    # On other Linux distributions, the command to create a user and add it to a group simultaneously may report an error; in this case, split it into two steps

    # Create system user group 'datakit'
    groupadd --system datakit

    # Create system user 'datakit'
    adduser --system --no-create-home datakit

    # Add the 'datakit' user to the 'datakit' group
    usermod -a -G datakit datakit

    # Disable login for the 'datakit' user (for other Linux distributions)
    usermod -s /bin/false datakit

    # Set Docker socket permissions (if used)
    chgrp datakit /var/run/docker.sock
    chmod g+r /var/run/docker.sock

    # Set Containerd socket permissions (if used)
    chgrp datakit /var/run/containerd/containerd.sock
    chmod g+r /var/run/containerd/containerd.sock
    ```

After creating the user and user group, you can specify the `datakit` username during the installation phase to install DataKit:

```sh
DK_USER_NAME="datakit" DK_DATAWAY="..." bash -c ...
```

???+ note "Notes"

    - Non-administrator user installation currently only supports Linux; the Windows platform still requires the `administrator` user for installation.
    - Due to permission restrictions, if you modify the DataKit service runtime username to a non-`root` user via `DK_USER_NAME`, the following collectors will not be usable:

        - [eBPF](../integrations/ebpf.md){:target="_blank"}

    - If the previous version was installed as the `root` user and you want to switch to a non-root user midway (by changing `datakit_user` in *datakit.conf* to a non-`root` user), in addition to the above user and user group settings, you also need to perform the following additional steps:

    ```shell
    # Modify permissions for these directories
    chown -R datakit conf.d/
    chown -R datakit cache/

    # Reinstall the DataKit service
    datakit service uninstall
    datakit service reinstall
    ```

### Logging {#env-logging}

- `DK_LOG_LEVEL`: Optional info/debug
- `DK_LOG`: If changed to stdout, the log will not be written to the file, but will be output by the terminal.
- `DK_GIN_LOG`: If changed to stdout, the log will not be written to the file, but will be output by the terminal.

### pprof {#env-pprof}

- `DK_ENABLE_PPROF`(deprecated): whether to turn on `pprof`
- `DK_PPROF_LISTEN`: `pprof` service listening address

> [:octicons-tag-24: Version-1.9.2](changelog.md#cl-1.9.2) enabled pprof by default.

### Election {#env-election}

- `DK_ENABLE_ELECTION`: Open the election, not by default. If you need to open it, give any non-empty string value to the environment variable. (eg `True`/`False`)
- `DK_NAMESPACE`: Supports namespaces specified during installation (for election)

### HTTP/API {#env-http-api}

- `DK_HTTP_LISTEN`: Support specifying the DataKit HTTP service binding interface or listen address during installation (default `localhost`, for example `0.0.0.0` or `0.0.0.0:9529`)
- `DK_HTTP_PORT`: Support specifying the port of the DataKit HTTP service binding during installation (default `9529`; if `DK_HTTP_LISTEN` already contains a port and this variable is also set, this variable takes precedence)
- `DK_RUM_ORIGIN_IP_HEADER`: RUM-specific
- `DK_DISABLE_404PAGE`: Disable the DataKit 404 page (commonly used when deploying DataKit RUM on the public network. Such as `True`/`False`)
- `DK_INSTALL_IPDB`: Specify the IP library at installation time (currently only `iploc` and `geolite2` is supported)
- `DK_HTTP_PUBLIC_APIS`: Specify which DataKit HTTP APIs can be accessed by remote, generally config combined with RUM input，support from DataKit [1.9.2](changelog.md#cl-1.9.2).
- `DK_HTTP_SOCKET`: Set HTTP domain socket path(not support Windows).[:octicons-tag-24: Version-1.80.0](changelog-2025.md#cl-1.80.0)

???+ warning "Sending APM data across networks through the 9529 HTTP API"

    A host-installed DataKit listens on `localhost:9529` by default and accepts loopback connections only. If the APM Agent shares the same network namespace as DataKit—for example, a native process on the same host—and reports to `localhost:9529`, no listener change is required.

    If the APM Agent cannot reach DataKit through the loopback address, as is common with containers, virtual machines, or remote hosts, or it connects through the DataKit host IP/DNS, configure DataKit to listen on an address reachable from the sender:

    - During installation, set `DK_HTTP_LISTEN="0.0.0.0:9529"`.
    - For an existing installation, update `[http_api].listen` as described in [HTTP service configuration](datakit-conf.md#update-http-server-host), and then [restart DataKit](datakit-service-how-to.md#manage-service).

    `0.0.0.0` is a server bind address only. Configure the APM Agent to use the actual DataKit IP address or domain name, for example `http://<DataKit-IP>:9529`; do not use `0.0.0.0` as the reporting destination.

    Listening on `0.0.0.0` exposes the service on all IPv4 interfaces. Prefer binding to a specific private IP address, or restrict access to TCP/9529 with a firewall or security group.

### DCA {#env-dca}

- `DK_DCA_ENABLE`: Support DCA service to be turned on during installation (not turned on by default)
- `DK_DCA_WEBSOCKET_SERVER`:  DCA websocket server address that can be accessed by DataKit

### External Collectors {#env-external-inputs}

- `DK_INSTALL_EXTERNALS`: Used to install external collectors not packaged with DataKit

### Confd {#env-connfd}

| Environment Variable Name | Type   | Applicable Scenario           | Description            | Sample Value                               |
| ------------------------- | ------ | ----------------------------- | ---------------------- | ------------------------------------------ |
| DK_CONFD_BACKEND          | string | All                           | Backend Source Type    | `etcdv3`, `zookeeper`, `redis` or `consul` |
| DK_CONFD_BASIC_AUTH       | string | `etcdv3`, `consul`            | Optional               |                                            |
| DK_CONFD_CLIENT_CA_KEYS   | string | `etcdv3`, `consul`            | Optional               |                                            |
| DK_CONFD_CLIENT_CERT      | string | `etcdv3`, `consul`            | Optional               |                                            |
| DK_CONFD_CLIENT_KEY       | string | `etcdv3`, `consul` or `redis` | Optional               |                                            |
| DK_CONFD_BACKEND_NODES    | string | All                           | Backend Source Address | `[IP:2379,IP address 2:2379]`              |
| DK_CONFD_PASSWORD         | string | `etcdv3`, `consul`            | Optional               |                                            |
| DK_CONFD_SCHEME           | string | `etcdv3`, `consul`            | Optional               |                                            |
| DK_CONFD_SEPARATOR        | string | `redis`                       | Optional default 0     |                                            |
| DK_CONFD_USERNAME         | string | `etcdv3`, `consul`            | Optional               |                                            |

### Git {#env-gitrepo}

- `DK_GIT_URL`: The remote git repo address for managing configuration files. (e.g. `http://username:password@github.com/username/repository.git`)
- `DK_GIT_KEY_PATH`: The full path of the local PrivateKey. (e.g.  `/Users/username/.ssh/id_rsa`)
- `DK_GIT_KEY_PW`: The password to use the local PrivateKey. (e.g.  `passwd`)
- `DK_GIT_BRANCH`: Specify the branch to pull. **If it is empty, it is the default**, and the default is the remotely specified main branch, which is usually `master`.
- `DK_GIT_INTERVAL`: The interval of the timed pull. (e.g. `1m`)

### WAL {#env-wal}

- `DK_WAL_WORKERS`: Set WAL workers, default to limited-CPU-cores * 4
- `DK_WAL_CAPACITY`: Set single WAL max disk size, default to 2GB

### Sinker {#env-sink}

`DK_SINKER_GLOBAL_CUSTOMER_KEYS` used to setup sinker tag/field keys, here is the example:

=== "Linux/macOS"

    ```shell
{{ InstallCmd 4 (.WithPlatform "unix") (.WithEnvs "DK_SINKER_GLOBAL_CUSTOMER_KEYS" "key1,key2" ) (.WithEnvs "DK_DATAWAY_ENABLE_SINKER" "on" ) }}
    ```

=== "Windows"

    ```powershell
{{ InstallCmd 4 (.WithPlatform "windows") (.WithEnvs "DK_SINKER_GLOBAL_CUSTOMER_KEYS" "key1,key2" ) (.WithEnvs "DK_DATAWAY_ENABLE_SINKER" "on" ) }}
    ```

???+ note "Notes"

    Since [:octicons-tag-24: Version-2.0.0](changelog-2026.md#cl-2.0.0), DataKit Sinker headers apply as follows:

    - Only point upload requests (`/v1/write/*`) carry Dataway Sinker headers.
    - Profiling upload (`/v1/upload/profiling`) and RUM replay (`/v1/write/rum/replay`) keep their explicit `X-Global-Tags` behavior.
    - Other Dataway APIs do not carry `X-Global-Tags` or `X-Global-Tags-V2`, such as `/v1/datakit/pull`, `/v1/datakit/usage_trace`, `/v1/election`, `/v1/query/raw`, `/v1/aggregate`, `/v1/tail_sampling`, and `/v1/tail_sampling_config`.

### Resource Limit {#env-cgroup}

Only Linux and Windows ([:octicons-tag-24: Version-1.15.0](changelog.md#cl-1.15.0)) operating system are supported.

- `DK_LIMIT_DISABLED`: Turn off Resource limit function (on by default)
- `DK_LIMIT_CPUMAX`: Maximum CPU power, default 30.0
- `DK_LIMIT_MEMMAX`: Limit memory (including swap), default 4096 (4GB)

### APM Instrumentation {#apm-instrumentation}

[:octicons-tag-24: Version-1.62.0](changelog.md#cl-1.62.0) · [:octicons-beaker-24: Experimental](index.md#experimental)

By specifying `DK_APM_INSTRUMENTATION_ENABLED` in the installation command, you can automatically inject APM for Java/Python/PHP applications:

- Enable host inject

```shell
DK_APM_INSTRUMENTATION_ENABLED=host \
  DK_DATAWAY=https://openway.<<<custom_key.brand_main_domain>>>?token=<TOKEN>  \
  bash -c "$(curl -L https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/install.sh)"
```

- Enable host inject:

```shell
DK_APM_INSTRUMENTATION_ENABLED=docker \
  DK_DATAWAY=https://openway.<<<custom_key.brand_main_domain>>>?token=<TOKEN> \
  bash -c "$(curl -L https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/install.sh)"
```

For host deployment, after DataKit is installed, reopen a terminal and restart the corresponding Java/Python/PHP application.

For containerized PHP and Python applications, the corresponding APM libraries need to be packaged into the image.

For a specific process on the host or in a container, you can disable the automatic injection feature by injecting the environment variable `ENV_DATAKIT_DISABLE_APM_INS` and setting the value to `true`.

To enable or disable this feature, modify the value of the `instrumentation_enabled` configuration under `[apm_inject]` in the `datakit.conf` file:

- Value `"host"`, `"docker"` or `"host,docker"`, enable
- Value `""` or `"disable"`, disable

Notes:

1. Before deleting the files in the DataKit installation directory, you need to uninstall the feature first. Please execute **`datakit tool --remove-apm-auto-inject`** to clean up the system settings and Docker settings.

2. For Docker injection, additional steps are required to install and configure Docker injection and delete injection-related files in the DataKit installation directory

   - After installing and configuring Docker injection, if you need to make it effective for the created container:

   ```shell
   # stop docker service
   systemctl stop docker docker.socket

   # change the runtime of the created container from runc to dk-runc provided by datakit
   datakit tool --change-docker-containers-runtime dk-runc

   # start docker service
   systemctl start docker

   # restart the container that exited due to dockerd restart
   docker start <container_id1> <container_id2> ...
   ```

   - After uninstalling the feature (with Docker injection enabled), if you need to delete all files in the DataKit installation directory:

   ```shell
   # stpp docker service
   systemctl stop docker docker.socket

   # Change the runtime of the created container from dk-runc back to runc
   datakit tool --change-docker-containers-runtime runc

   # start docker service
   systemctl start docker

   # restart the container that exited due to dockerd restart
   docker start <container_id1> <container_id2> ...
   ```

Operating environment requirements:

- Linux system
    - CPU architecture: x86_64 or arm64
    - The standard DataKit package is statically built and supports glibc 2.4 or later and musl
    - Java 8 and above
    - Python 3.7 and above
    - PHP 7 and above

In Kubernetes, you can inject APM through the [DataKit Operator](operator-ddtrace.md).

### Other Installation Options {#env-others}

| Environment Variable Name        | Sample                      | Description                                                                                                                                                                                 |
| -------------------------------- | --------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `DK_INSTALL_ONLY`                | `on`                        | Install only, not run                                                                                                                                                                       |
| `DK_HOSTNAME`                    | `some-host-name`            | Support custom configuration hostname during installation                                                                                                                                   |
| `DK_UPGRADE`                     | `1`                         | Upgrade to the latest version                                                               |
| `DK_ALLOW_V1_FALLBACK`           | `1`                         | Set to `1` to allow Linux/Windows installation or upgrade to fall back to `1.x` from the same source's `/datakit` directory when the OS does not support `2.x`. Disabled by default. Download or installation failures do not trigger fallback. |
| `DK_UPGRADE_MANAGER`             | `on`                        | Whether to also install or upgrade the **DataKit upgrade management service** when upgrading DataKit. Used together with `DK_UPGRADE`, supported since [1.5.9](changelog.md#cl-1.5.9) |
| `DK_INSTALLER_BASE_URL`          | `https://your-url`          | You can choose the installation script for different environments, default to `https://static.<<<custom_key.brand_main_domain>>>/datakit-v2`                                                                           |
| `DK_PROXY_TYPE`                  | -                           | Proxy type. The options are: `datakit` or `nginx`, both lowercase                                                                                                                           |
| `DK_NGINX_IP`                    | -                           | Proxy server IP address (only need to fill in IP but not port). With the highest priority, this is mutually exclusive with the above "HTTP_PROXY" and "HTTPS_PROXY" and will override both. |
| `DK_INSTALL_LOG`                 | -                           | Set the setup log path, default to *install.log* in the current directory, if set to `stdout`, output to the command line terminal.                                                         |
| `HTTPS_PROXY`                    | `IP:Port`                   | Install through a DataKit proxy using the [complete proxy installation command](datakit-offline-install.md#install-via-proxy).                                                               |
| `DK_INSTALL_RUM_SYMBOL_TOOLS`    | `on`                        | Install source map tools for RUM, support from DataKit [1.9.2](changelog.md#cl-1.9.2).                                                                                                      |
| `DK_VERBOSE`                     | `on`                        | Enable more verbose info during install(only for Linux/Mac)[:octicons-tag-24: Version-1.19.0](changelog.md#cl-1.19.0)                                                                       |
| `DK_CRYPTO_AES_KEY`              | `0123456789abcdfg`          | Use the encrypted password decryption key to protect plaintext passwords in the collector.  [:octicons-tag-24: Version-1.31.0](changelog.md#cl-1.31.0)                                      |
| `DK_CRYPTO_AES_KEY_FILE`         | `/usr/local/datakit/enc4dk` | Another way to configure the secret key takes priority over the previous one. Put the key into the file and configure the configuration file path through environment variables.            |

## FAQ {#faq}
<!-- markdownlint-disable MD013 -->
### How to Deal with the Unfriendly Host Name {#bad-hostname}
<!-- markdownlint-enable MD013 -->
Because DataKit uses Hostname as the basis for data concatenation, in some cases, some host names are not very friendly, such as  `iZbp141ahn....`, but for some reasons, these host names cannot be modified, which brings some troubles to use. In DataKit, this unfriendly host name can be overwritten in the main configuration.

In `datakit.conf`, modify the following configuration and the DataKit will read `ENV_HOSTNAME` to overwrite the current real hostname:

```toml
[environments]
    ENV_HOSTNAME = "your-fake-hostname-for-datakit"
```

> Note: If a host has collected data for a period of time, after changing the host name, the historical data will no longer be associated with the new host name. Changing the host name is equivalent to adding a brand-new host.

<!-- markdownlint-disable MD013 -->
### Issue on macOS installation {#mac-failed}
<!-- markdownlint-enable MD013 -->

If it appears during the installation/upgrade process when installing on macOS:

```shell
"launchctl" failed with stderr: /Library/LaunchDaemons/com.datakit.plist: Service is disabled
```

Execute:

```shell
sudo launchctl enable system/datakit
```

Then execute the following command:

```shell
sudo launchctl load -w /Library/LaunchDaemons/com.datakit.plist
```

<!-- markdownlint-disable MD013 -->
### Are there any high-risk operations on files and data in DataKit? {#danger-ops}
<!-- markdownlint-enable MD013 -->

During its operation, DataKit reads a significant amount of system information based on the collection configuration, such as process lists, hardware and software information (e.g., OS information, CPU, memory, disk, network card, etc.). However, it does not proactively execute deletion or modification of data outside of itself. About file reading and writing, there are two parts: one related to data collection read file/port operations, and one for the necessary file reading and writing operations during DataKit's own runtime.

Host files read/write during data collecting:

- During process information collection and hardware and software information collection, Linux systems will read relevant information from the */proc* directory; Windows systems mainly use WMI and the Golang Windows SDK to obtain these information.

- If log collection is configured, DataKit will scan and read logs that match the configuration (e.g., syslog, user application logs, etc.).

- Port usage: DataKit may open some ports to receive external data for interfacing with other systems. [These ports](datakit-port.md) are opened as needed based on the collector.

- eBPF collection: Due to its particularity, eBPF requires more binary information of the Linux kernel and processes, resulting in the following actions:

    - Analyze the binary files of all (or specified) running programs (dynamic libraries, processes within containers) for symbols and addresses.
    - Read and write files under the kernel DebugFS mount point or interact with the PMU (Performance Monitoring Unit) to place kprobe/uprobe/tracepoint eBPF probes.
    - uprobe probes will modify the CPU instructions of user processes to read relevant data.

In addition to collection, DataKit performs the following file reading and writing operations:

- Its own log files

On Linux, these are located in the */var/log/datakit/* directory; on Windows, they are located in the *C:\Program Files\datakit* directory.

Log files will automatically rotate when they reach a specified size (default 32MB), with a maximum number of rotations (default maximum of 5 + 1 segments).

- Disk cache

Some data collection requires the use of disk cache functionality (which must be manually enabled). This cache will involve file creation and deletion during the generation and consumption process. Disk cache also has a maximum capacity setting; when full, it will automatically perform FIFO deletion operations to prevent disk overflow.

<!-- markdownlint-disable MD013 -->
### How does DataKit control its own resource consumption? {#resource-limit}
<!-- markdownlint-enable MD013 -->

DataKit's resource usage can be limited through mechanisms such as cgroup. For more information, see [here](datakit-conf.md#resource-limit). If DataKit is deployed in Kubernetes, see [here](datakit-daemonset-deploy.md#requests-limits).

<!-- markdownlint-disable MD013 -->
### What is DataKit's own observability? {#self-obs}
<!-- markdownlint-enable MD013 -->

During its operation, DataKit exposes many [internal metrics](datakit-metrics.md). By default, DataKit collects these metrics using the [built-in collector](../integrations/dk.md) and reports them to the user's workspace.

In addition, DataKit also comes with a [monitor command-line](datakit-monitor.md) tool that allows users to view the current operational status as well as the collection and reporting status.

<!-- markdownlint-disable MD013 -->
## More Readings {#more-reading}
<!-- markdownlint-enable MD013 -->

- [Getting started with DataKit](datakit-service-how-to.md)

:material-bullhorn-outline: DDTrace is a tracing project initiated and open-sourced by Datadog. Copyright belongs to Datadog and other contributors. <<<custom_key.brand_name>>> supports DDTrace data ingestion. Use of DDTrace is subject to the applicable project's open-source license.
