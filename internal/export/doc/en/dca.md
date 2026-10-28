
# DCA Client

[:octicons-beaker-24: Experimental](index.md#experimental)

---

:fontawesome-brands-linux: :fontawesome-brands-apple: :material-kubernetes: :material-docker:

---

DCA(DataKit Control App) is a web-based management system for centralized DataKit administration. Utilizing a B/S architecture and WebSocket bidirectional communication protocol, it enables unified management of DataKit, such as DataKit list view, runtime info, configuration file management and Pipeline management.

DCA network topology model explained:

```mermaid
flowchart LR;

dca_server(DCA Server);
dca_web(DCA Web);
dk_upgrader1("Upgrade Manager");

dk1(DataKit);

k8s_dk1(DataKit);

brand_name("<<<custom_key.brand_name>>>");

subgraph HOST DataKit
    direction TB;
    dk_upgrader1 --> dk1;         
end

subgraph "Kubernetes DataKit"
 k8s_dk1
end
    
dk1 -..-> |upload data|brand_name;
k8s_dk1 -..-> |upload data|brand_name;

dca_server <---> |websocket| dk_upgrader1 & k8s_dk1
dca_web -- HTTP --- dca_server;

dca_server -.-> |login/auth| brand_name;
```

## DCA Web Service {#dca-web}

The DCA web service currently supports deployment via container images only, which can be implemented through either Docker or Kubernetes.

<!-- markdownlint-disable MD046 -->
=== "Docker"

    Docker installation can be found in the document [installing Docker](https://docs.docker.com/desktop/install/linux-install/){:target="_blank"}.

    - Download image

    Before running the container, first download the DCA image through `docker pull`.

    ```shell
    <<<% if custom_key.brand_key == 'guance' %>>>
    docker pull pubrepo.<<<custom_key.brand_main_domain>>>/tools/dca:{{.DCAVersion}}
    <<<% else %>>>
    docker pull pubrepo.<<<custom_key.brand_main_domain>>>/truewatch/dca:{{.DCAVersion}}
    <<<% endif %>>>
    ```

    - Run the container

    The DCA container is created and started with the `docker run` command, and the default exposed access port of the container is 80.

    ```shell
    <<<% if custom_key.brand_key == 'guance' %>>>
    docker run -d --name dca -p 8000:80 pubrepo.<<<custom_key.brand_main_domain>>>/tools/dca
    <<<% else %>>>
    docker run -d --name dca -p 8000:80 pubrepo.<<<custom_key.brand_main_domain>>>/truewatch/dca
    <<<% endif %>>>
    ```

    - Testing

    After the container runs successfully, it can be accessed through the browser: http://localhost:8000. And the websocket address is `ws://localhost:8000/ws`.

=== "Kubernetes"

    Download [*dca.yaml*](https://static.<<<custom_key.brand_main_domain>>>/datakit/dca/dca.yaml){:target="_blank"}. Edit the configuration parameters in the file and apply `dca.yaml` to your Kubernetes cluster.

    ```shell
    $ kubectl apply -f dca.yaml
    $ kubectl get pod -n datakit
    ```

<!-- markdownlint-enable MD046 -->
### Environment Variable Configuration {#envs}

By default, DCA will adopt the default configuration of the system. If you need to customize the configuration, you can modify it by injecting environment variables. The following environment variables are currently supported:

 | Environment Variable Name | Type   | Default Value                                                    | Description                                                                                |
 | :---------                | ----:  | :---                                                             | ------                                                                                     |
 | `DCA_CONSOLE_API_URL`     | string | `https://console-api.<<<custom_key.brand_main_domain>>>`         | <<<custom_key.brand_name>>> console API address, refer [node address](dca.md#node-address) |
 | `DCA_CONSOLE_WEB_URL`     | string | `https://console.<<<custom_key.brand_main_domain>>>`             | <<<custom_key.brand_name>>> page address, refer [node address](dca.md#node-address)        |
 | `DCA_STATIC_BASE_URL`     | string | `https://static.<<<custom_key.brand_main_domain>>>`              | static resource address                                                                    |
 | `DCA_CONSOLE_PROXY`       | string | None                                                             | <<<custom_key.brand_name>>> API proxy, but does not proxy the DataKit API                  |
 | `DCA_LOG_LEVEL`           | string | info                                                             | Log level, the value is debug/info/warn/error (lowercase).                                   |
 | `DCA_LOG_PATH`            | string | None                                                             | The log path. If you need to write the log to `stdout`, you can set it to `stdout`         |
 | `DCA_TLS_ENABLE`          | string | None                                                             | enable TLS when the value is not empty                                                     |
 | `DCA_TLS_CERT_FILE`       | string | None                                                             | the cert file path, such as `/etc/ssl/certs/server.crt`                                    |
 | `DCA_TLS_KEY_FILE`        | string | None                                                             | the key file path, such as `/etc/ssl/certs/server.key`                                     |
 | `DCA_PROM_LISTEN`         | string | `localhost:9090`, metrics scrape URL is `localhost:9090/metrics` | DCA backend metrics export HTTP listen |
 | `DCA_UPLOAD_HOST_STATUS`  | string | no                                                             | enable host status upload function when the value is not empty                             |
 | `DCA_UPLOAD_HOST_STATUS_INTERVAL` | string | `30s`                                                         | interval for uploading host status, such as `30s`, `1m`, `1h`                               |

Example:

```shell
<<<% if custom_key.brand_key == 'guance' %>>>
docker run -d --name dca -p 8000:80 -e DCA_LOG_PATH=stdout -e DCA_LOG_LEVEL=info pubrepo.<<<custom_key.brand_main_domain>>>/tools/dca
<<<% else %>>>
docker run -d --name dca -p 8000:80 -e DCA_LOG_PATH=stdout -e DCA_LOG_LEVEL=info pubrepo.<<<custom_key.brand_main_domain>>>/truewatch/dca
<<<% endif %>>>
```

### Node address {#node-address}

<<<% if custom_key.brand_key == 'guance' %>>>
| Deploy Type | Node Name                | `DCA_CONSOLE_API_URL`                                        | `DCA_CONSOLE_WEB_URL`                                    |
| -------     | -----------              | --------------------------------                             | --------------------------------                         |
| SaaS        | China 1(Hangzhou)        | `https://console-api.<<<custom_key.brand_main_domain>>>`     | `https://console.<<<custom_key.brand_main_domain>>>`     |
| SaaS        | China 2(Ningxia)         | `https://aws-console-api.<<<custom_key.brand_main_domain>>>` | `https://aws-console.<<<custom_key.brand_main_domain>>>` |
| SaaS        | China 4(Guangzhou)       | `https://cn4-console-api.<<<custom_key.brand_main_domain>>>` | `https://cn4-console.<<<custom_key.brand_main_domain>>>` |
| SaaS        | China 6(Hong Kong)       | `https://cn6-console-api.<<<custom_key.brand_main_domain>>>` | `https://cn6-console.<<<custom_key.brand_main_domain>>>` |
| SaaS        | Overseas Region1(Oregon) | `https://us1-console-api.<<<custom_key.brand_main_domain>>>` | `https://us1-console.<<<custom_key.brand_main_domain>>>` |
| SaaS        | European 1(Frankfurt)    | `https://eu1-console-api.<<<custom_key.brand_main_domain>>>` | `https://eu1-console.<<<custom_key.brand_main_domain>>>` |
| SaaS        | Asia 1(Singapore)        | `https://ap1-console-api.<<<custom_key.brand_main_domain>>>` | `https://ap1-console.<<<custom_key.brand_main_domain>>>` |
| SaaS        | Asia 2(Singapore)        | `https://ap2-console-api.<<<custom_key.brand_main_domain>>>` | `https://ap2-console.<<<custom_key.brand_main_domain>>>` |
| Private     | Private                  | Deployment address                                           | Deployment address                                       |
<<<% else %>>>
 | Deploy Type | Node Name                  | `DCA_CONSOLE_API_URL`                                        | `DCA_CONSOLE_WEB_URL`                                    |
 | -------     | -----------                | --------------------------------                             | --------------------------------                         |
 | SaaS        | Americas 1 (Oregon)        | `https://us1-console-api.<<<custom_key.brand_main_domain>>>` | `https://us1-console.<<<custom_key.brand_main_domain>>>` |
 | SaaS        | Europe 1 (Frankfurt)       | `https://eu1-console-api.<<<custom_key.brand_main_domain>>>` | `https://eu1-console.<<<custom_key.brand_main_domain>>>` |
 | SaaS        | Asia-Pacific 1 (Singapore) | `https://ap1-console-api.<<<custom_key.brand_main_domain>>>` | `https://ap1-console.<<<custom_key.brand_main_domain>>>` |
 | SaaS        | Africa 1 (South Africa)    | `https://za1-console-api.<<<custom_key.brand_main_domain>>>` | `https://za1-console.<<<custom_key.brand_main_domain>>>` |
 | SaaS        | Indonesia 1 (Jakarta)      | `https://id1-console-api.<<<custom_key.brand_main_domain>>>` | `https://id1-console.<<<custom_key.brand_main_domain>>>` |
<<<% endif %>>>

## DataKit config {#config}

<!-- markdownlint-disable MD046 -->
???+ note

    Different versions of DataKit interfaces may differ, and it is recommended to upgrade DataKit to the latest version in order to better use DCA.

=== "DCA enabled on host installation"

    > **Installing DataKit 1.x:** The command in this section installs DataKit `2.x` by default, so the install script uses the `/datakit-v2/` path. To install DataKit `1.x`, replace `/datakit-v2/` with `/datakit/` in the URL. The static resource domain in the URL is rendered for the current documentation brand.

    Add the following environment variables before installing the command:
    
    - `DK_DCA_ENABLE`: Whether to turn on, turn on set to `on`
    - `DK_DCA_WEBSOCKET_SERVER`: DCA websocket server address.([:octicons-tag-24: Version-1.64.0](changelog.md#cl-1.64.0))
    
    Example:
    
    ```shell
    DK_DCA_ENABLE=on DK_DCA_WEBSOCKET_SERVER="ws://127.0.0.1:8000/ws" DK_DATAWAY=https://openway.<<<custom_key.brand_main_domain>>>?token=<TOKEN> bash -c "$(curl -L https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/install.sh)"
    ```
    
    After successful installation, the DataKit will automatically connect to the DCA service.。

=== "Kubernetes"

    Can be turned on by [setting DCA related environment variable](../datakit/datakit-daemonset-deploy.md#env-dca).

=== "*datakit.conf*"

    Modify configuration file *datakit.conf*:
    
    ```toml
    [dca]
        # Open
        enable = true
    
        # websocket server address
        websocket_server = "ws://<dca_server_address>/ws"
    
    ```
    
    Once configured, [restart DataKit](datakit-service-how-to.md#manage-service).

---

<!-- markdownlint-enable MD046 -->
## DCA management {#dca-manage}

### Login to DCA {#login}

After the DCA is enabled and installed, you can access it by entering the address `localhost:8000` in your browser. When you visit it for the first time, the page will redirect you to a login transition page. After clicking the "Go Now" button at the bottom of the page, you will be guided to the <<<custom_key.brand_name>>>. Then, follow the instructions on the page to configure the DCA address. Once the configuration is completed, you will be able to directly access the DCA platform through the <<<custom_key.brand_name>>> platform without logging in.

### View DataKit list {#datakit-list}

After logging in to DCA, you can select the workspace in the upper left corner to manage its corresponding DataKit and collector, which supports quick filtering of host names to be viewed and managed by searching keywords.

The host list supports ascending or descending sorting by host name, last update time, or registration order. The default is ascending registration ID. Sorting applies to all matching search and filter results before pagination, with registration ID breaking ties. Changing sorting returns to page one and clears bulk selection. Manual and automatic refresh retain the current page and sorting.

Hosts remotely managed through DCA are divided into three states:

- running: indicating that the data report is normal, you can view the operation of DataKit and configure the collector through DCA;
- offline: It means that the DataKit is off line.
- stopped: It means that the DataKit is stopped.
- upgrading: It means that the DataKit is upgrading.
- restarting: It means that the DataKit is restarting.

By default, you can only view information of the DataKit in the current workspace. If you need to manage DataKit, such as upgrading it, creating, deleting, or modifying DataKit collector config file, pipelines, you need to grant current user DCA configuration management permission. Please refer to [role management](../management/role-management.md) for specific settings.

### View How DataKit is Running {#view-runtime}

After logging in to DCA, select a workspace to view the hostname and IP information of all DataKits installed in that workspace. Click on the DataKit host to connect to the DataKit remotely, and view the running status of the DataKit on the host, including version, running time, publishing data and collector running status.

### View Collector Configuration {#view-inputs-conf}

After connecting to the DataKit remotely, click "Collector Configuration" to view the list of collectors and Sample that have been configured (all Sample files that are currently supported by DataKit).

- Configured list: you can view all conf files under it.
- Sample list: You can view all the sample files under it.
- Help: You can view the corresponding collector help document

#### SNMP Profile Management {#snmp-profiles}

Open **Collector Configuration → SNMP Profiles** to view built-in profiles and create, import, edit, validate or delete native SNMP `.yaml` profiles. Changes require **DCA configuration management** permission. Container deployments are read only.

- Built-in files in `conf.d/snmp/profiles/` are read only. Use **Copy to custom** to create an editable copy.
- Custom files are saved to `conf.d/snmp/extra_profiles/` and take precedence over built-in files with the same name. Deleting an override restores the built-in definition after reload.
- File names must start with an ASCII letter, digit or underscore, contain only ASCII letters, digits, underscores, hyphens and dots, end in `.yaml`, and be no longer than 128 characters. Content is limited to 1 MiB. Prefix inheritance templates with `_`.
- Saving validates YAML, inheritance and metric definitions. Refresh before editing a file changed by another user. Referenced templates cannot be deleted unless a built-in replacement exists.
- Saving only writes the file; it does not apply changes automatically. After saving, select **Reload DataKit** to apply changes. This reloads all collectors on the host and briefly pauses collection. Check runtime status and logs to confirm SNMP collection.

To manage SNMP profiles, use DCA `0.3.0` or later and update DataKit and `dk_upgrader` on the managed host together. If the page reports that the current version does not support file management or reloading, update the relevant components and retry.

This feature supports native SNMP profiles; Zabbix and Prometheus profile formats are outside its scope. See [SNMP](inputs/snmp.md#profile-add) for profile authoring instructions.

### View Log Pipeline {#view-pipeline}

After connecting to the DataKit remotely, click「Pipelines」to view the Pipeline file that comes with the DataKit by default. Refer to the document [text data processing](../pipeline/index.md) for Pipeline.

### View the Blacklist {#view-filters}

After connecting to DataKit remotely, click "Blacklist" to view the blacklist configured in the <<<custom_key.brand_name>>>. As shown in the following figure, `source = default and (status in [unknown])` is the configured blacklist condition.

Note: The blacklist files created through <<<custom_key.brand_name>>> are stored in the path: `/usr/local/datakit/data/.pull`.

### View DataKit log {#view-log}

After connecting to DataKit remotely, click "Log" to view the logs of DataKit and also the logs can be exported.

Select **DataKit runtime logs** or **HTTP access logs**. The initial snapshot reads the latest 1,000 lines. Load earlier logs in pages of up to 1,000 lines. Changes to the log file may require reloading; viewing historical logs requires matching DCA and DataKit updates.

Search covers loaded content only. Display and paused buffers each default to 10,000 lines, selectable as 5,000 / 10,000 / 50,000, with a separate 20 MiB UTF-8 text cap per buffer and discarded-line counts. Paging back retains earlier content and may evict newer cached rows.

Wrapping is enabled by default; turn it off to scroll horizontally through long lines. Matching entries retain their stack traces; click a line number to inspect surrounding cached lines.

Scrolling up stops following and buffers new logs. **Back to latest** resumes display. Pausing display keeps receiving data. Transient failures retry a bounded number of times while retaining existing content. Reconnection reads the file tail again, so duplicates or gaps may occur. Sign in again after session expiration to continue.

Controls include wrapping, font size, focus view, copying a line/context, and exporting filtered results. Management accounts can also download the log file. Clearing the display removes browser buffers only; it does not delete the host log file. File viewing is unavailable for stdout logging.

## Changelog {#change-log}

### 0.3.0 (2026/10/28) {#cl-0.3.0}

- Redesigned host management with collector and tag filters, global sorting, pagination, version display and bulk operations; fixed multi-value regular expression matching and invalid expression feedback.
- Single-host and bulk upgrades and restarts verify host status and the resulting version or start time after submission, distinguishing submitted, verified and timed-out unconfirmed operations.
- Added SNMP Profile management for creating, importing, editing, validating, copying and deleting custom files, with read-only built-in files, capability detection and reload guidance.
- Unified configuration, Pipeline and Profile editing with keyboard shortcuts, find and replace, sample testing and unsaved-change protection; fixed Pipeline test error messages.
- Improved log history pagination, wrapping, filtering and export, and added URL path token redaction. Fixed workspace and account refresh after session recovery and language switching for controls and relative times.

### 0.1.9 (2026/08/19) {#cl-0.1.9}

- DataKit list now distinguishes the latest v1 and v2 versions to avoid incorrect cross-major upgrade status.

### 0.1.8 (2026/08/12) {#cl-0.1.8}

- Improved DataKit list search debouncing to avoid duplicate queries and error notifications caused by canceled requests during rapid input.
- Improved DCA WebSocket connection and watcher lifecycle handling for better stability during connection changes and unexpected disconnections.

### 0.1.7 (2026/06/18) {#cl-0.1.7}

- DataKit list now supports workspace search filtering, improving workspace switching in multi-workspace scenarios.
- DataKit log page now supports connection status, pause/resume, clear, search highlighting, log level filtering, auto-follow, reconnect, and log download.
- Improved the DataKit running status page to show runtime overview, basic information, enabled collectors, and collector runtime metrics.
- Improved DataKit list filtering, searching, and operation interactions for better usability in advanced filtering scenarios.
- Improved disabled action hints for reload and upgrade operations by showing the unavailable reason.
- Fixed page loading failures when some DataKit runtime information is unavailable.
- Fixed log page access failures in some error scenarios.
- Improved the stability and security of collector configuration, Pipeline, and upgrade operations.

### 0.1.6 (2026/01/14) {#cl-0.1.6}

- Add support for reporting DataKit availability metric `dk_host_available`

### 0.1.5 (2025/11/06) {#cl-0.1.5}

- Add DCA service Prometheus metrics, including DataKit count and network request metrics.

### 0.1.4 (2025/10/14) {#cl-0.1.4}

- Support creating DataKit collector configuration file.

### 0.1.3 (2025/08/13) {#cl-0.1.3}

- Batch operations now support selecting all DataKits for batch processing.
- When filtering the DataKit list, filtering is supported based on fields such as version, operating system, and user-configured [global tags](datakit-conf.md#set-global-tag).
- A new column display feature is added to the DataKit list, allowing users to customize the displayed columns.

### 0.1.2(2025/07/09) {#cl-0.1.2}

- Add support for English version

### 0.1.1(2025/05/15) {#cl-0.1.1}

- Add container ENV for DCA backend Prometheus exporter URL (`DCA_PROM_LISTEN`)
- Refactor DCA build

### 0.1.0(2024/11/27) {#cl-0.1.0}

- Refactored the DCA underlying framework to use WebSocket protocol for communication, making it easier to manage DataKit in different network environments.
- Added the functionality to manage the main configuration of DataKit.
- Added support for TLS configuration.
- Changed the "Reload" feature of DataKit to "Restart".
