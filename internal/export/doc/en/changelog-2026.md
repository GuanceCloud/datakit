# Changelog

<!-- cspell:ignore upgrader undercounted unsampled uninstallation tablespaces -->

## 2.20.1(2026/12/02) {#cl-2.20.1}

This release includes the following fixes and improvements.

### Bug Fixes {#cl-2.20.1-fix}

- HTTP/1.1 and HTTP/2 over TLS probes now use environment proxy settings, including `NO_PROXY`, when the task proxy is empty. An explicitly configured task proxy takes precedence (#3442)

### Improvements {#cl-2.20.1-opt}

- Improved log collection logic to fix cases where log content was overwritten or incorrectly combined (#3438, #3440, #3443, #3448, #3449, #3451, #3452, #3453)
- The Oracle metrics reference now documents `process_limit` as the percentage of the configured process limit currently in use (#3435)
- The Dameng integration documentation now links to its monitor templates (!4362)

---

## 2.20.0(2026/11/27) {#cl-2.20.0}

This release adds security log ingestion, slot-based EdgeFlow routing, and complete offline installation bundles. It also fixes container collection and leader election issues.

### New Features {#cl-2.20.0-new}

- Added the `security_logging` category and `/v1/write/security_logging` endpoint. File, socket, and container logs default to regular logs and can use security logs or both categories (#3400, #3426)
- logfwd can route security logs by rule. Upgrade DataKit to 2.20.0 before enabling this feature. If you distribute rules through `ClusterLoggingConfig`, also update the CRD and upgrade to Datakit-Operator v1.10.1 (#3427)
- DataKit can discover EdgeFlow slots through a single stable address and send tail-sampling traffic and writes with a shard key directly to the slot owner. This option is disabled by default (#3429)
- Added cumulative disk read and write byte counts for containers running on containerd (#3295)
- `zabbix_exporter` can read metadata from PostgreSQL and authenticate with the Zabbix 7.x API (#3391)
- SQL Server now reports database status, recovery mode, and space usage for data and log files. Connection counts also include sessions when no active queries are found (#3399)
- DCA can authenticate Agent connections and bind them to a workspace. Before enabling authentication, upgrade DCA to 0.6.0, then update DataKit in containers and `dk_upgrader` on hosts. Verify that each node can connect over WSS (#3402)
- Added offline ZIP bundles by platform and version. One download includes the installer, DataKit, Upgrader, and the required signature files (#3432)

### Bug Fixes {#cl-2.20.0-fix}

- Fixed election-enabled inputs running on followers after a Git configuration reload. `promsd` also resumes scraping unchanged targets when the node regains leadership (#3430)
- Fixed `kubernetesprometheus` failing to start cluster-level collection when global election was disabled (#3431)
- Fixed Docker network traffic counters reporting zero and DataKit failing to locate some container log files when running in a Pod (#3334)
- Fixed an OpenTelemetry shutdown error in gRPC-only mode and a startup attempt after worker configuration failed (#3417)
- Fixed token exposure in installer output, logs, and diagnostic files. Fixed `dk_upgrader` downloads from mirror URLs containing query parameters (#3397)

### Compatibility Adjustments {#cl-2.20.0-brk}

- Beacon security findings moved from `E::event` to `SL::beacon_security`. Update queries and alerts. Senders must provide `time_unix_nano` and a string `event_id` attribute (#3398)
- Go profiling through Kubernetes Pod discovery now uploads a raw snapshot on the first capture. See the [migration guide](../integrations/profile-go.md#kubernetes-large-heap) if you use legacy emergency triggers or rely on `profiling_metrics` from these captures (#3389)
- The container multiline environment mapping now evaluates source globs in order. An invalid glob causes the whole mapping to be ignored. Use TOML for literal source names (#3381)

---

## 2.19.2(2026/11/19) {#cl-2.19.2}

This release includes the following fixes and compatibility change.

### Bug Fixes {#cl-2.19.2-fix}

- Fixed an issue that could stop PostgreSQL DBM activity and execution plan collection when the collector refreshed the database version (#3394)
- Fixed Oracle tablespace usage metrics being attributed to the wrong container when multiple containers had tablespaces with the same name (#3395)
- Fixed minor issues in the RUM and local DataKit management APIs (#3396)

### Compatibility Adjustments {#cl-2.19.2-brk}

- For hosts managed by DCA, first upgrade the DCA server to the release intended for DataKit 2.19.2. Then upgrade `dk_upgrader` on each host, followed by DataKit (#3396)

---

## 2.19.1(2026/11/18) {#cl-2.19.1}

This release is an iterative release, with the following main updates:

### New Features {#cl-2.19.1-new}

- The `/v1/pipeline/debug` endpoint now supports `cloud_billing` data and accepts scripts up to 10 MiB each after Base64 decoding, up from 1 MiB (#3392)

### Bug Fixes {#cl-2.19.1-fix}

- Fixed an error when installing DataKit 2.19.0 on Windows (#3386)
- Fixed race conditions in metric collection during concurrent scrapes of the DataKit `/metrics` endpoint (#3390)
- Fixed `ENV_INPUT_CONTAINER_METRIC_COLLEC_INTERVAL` being ignored when setting the collection interval for container and Pod metrics (#3393)
- Fixed several issues in the MySQL, Redis, and PostgreSQL collectors (#3377, #3378, #3379, #3382, #3383, #3384)
- Fixed an issue where probes left behind after an abnormal eBPF collector exit consumed more kernel resources with each restart (#3371)
- Fixed an issue where one remote Pipeline script failing to compile prevented the entire update from taking effect. Rules that do not depend on the failed script can now take effect (#3388)

### Compatibility Adjustments {#cl-2.19.1-brk}

- By default, eBPF attempts startup recovery at 200 or more historical probe candidates. Set `legacy_probe_cleanup_threshold = 0` to disable heuristic recovery and preserve matching third-party probes (#3371)

---

## 2.19.0(2026/11/13) {#cl-2.19.0}

This release is an iterative release, with the following main updates:

### New Features {#cl-2.19.0-new}

- Docker containers now report their most recent start time through the `start_time_seconds` metric (#3351)
- PostgreSQL adds per-second rate fields for cumulative database metrics while retaining the original counters (#3359)

### Bug Fixes {#cl-2.19.0-fix}

- Fixed concurrent SQL cache access during initial Oracle collection and connection lifecycle issues in LOB queries and connection pool replacement (#3358, #3363)
- Fixed SQL Server connection parsing errors potentially exposing database passwords (#3360)
- Corrected SQL Server QPS/TPS, average query duration, and execution progress calculations (#3361)
- Fixed MySQL DBM activity timestamps and numeric overflow for long-running statements (#3364)
- Fixed MySQL metrics for multiple users overwriting one another (#3368)
- Fixed Sinker splitting data with identical tags into separate batches when tag order differs (#3362)
- Improved Windows Remote stability during connection failures, target changes, and collection errors, and corrected host, process, and disk metrics (#3375)

### Improvements {#cl-2.19.0-opt}

- Strengthened signature verification for installation and upgrade artifacts (#3366)
- Reduced memory usage and idle overhead in the Sinker/WAL data delivery path (#3353, #3367)
- Reduced memory overhead for Go Profile delta calculation and metric generation, corrected shared-symbol budget accounting, and added parsing budget configuration per Kubernetes rule (#3365)
- Pinned Python dependency versions in both branded images and added consistency checks to prevent dependency conflicts from breaking builds (#3374)

### Compatibility Adjustments {#cl-2.19.0-brk}

- New installers require signed artifacts. Preserve signature sidecars in private mirrors and offline packages; Linux/macOS requires OpenSSL, and private CAs must be added to the system trust store (#3366)
- SQL Server `percent_complete` now uses a floating-point value. Update processing that requires an integer (#3361)
- Windows Remote corrects the units and values of some metrics and replaces `open_files` with the handle count `handles`. Update dashboards and alerts that depend on the previous fields or values (#3375)

---

## 1.94.4(2026/11/12) {#cl-1.94.4}

### Bug Fixes {#cl-1.94.4-fix}

- Grok now consistently uses regular expressions, fixing performance regressions with some patterns and long logs (#3370)
- Fixed incorrect Linux/systemd service state detection affecting upgrades and reinstalls (#3309, #3310)
- Fixed concurrent access to HTTP client timing statistics (#3369)

### Improvements {#cl-1.94.4-opt}

- Optimized Sinker/WAL data delivery to reduce memory usage and idle overhead (#3367)

---

## 1.94.3(2026/11/09) {#cl-1.94.3}

### Bug Fixes {#cl-1.94.3-fix}

- Fixed Windows installation, upgrade, and uninstallation issues, including failures incorrectly reported as successful (#3254)
- Fixed Sinker splitting data into separate batches because of different tag ordering (#3362)
- Corrected the documentation link shown after TrueWatch installation (#3255)

### Improvements {#cl-1.94.3-opt}

- Updated the CA trust store in Ubuntu images and resolved Python dependency conflicts. Redeploy updated images to apply the changes (#3303, !4286)

---

## 2.18.0(2026/11/04) {#cl-2.18.0}

This release is an iterative release, with the following main updates:

### New Features {#cl-2.18.0-new}

- Added DNS synthetic tests with multiple record types, transport options, combined assertions, execution results, and timing information (#3284)
- Browser synthetic tests can now use Chrome Headless Shell to improve compatibility with cryptographic APIs on some websites. Lightpanda remains the default (#3302, #3308)
- Browser synthetic tests now inject RUM correlation information into pages and retain execution identifiers for each retry attempt (#3306)
- DCA adds an OpenAPI with an independent deployment credential and a batch configuration interface for managing collector configurations and custom SNMP Profiles across hosts, with per-host execution results (#3251, #3252)
- DCA adds DataKit AIX host management, including main-configuration editing, restarts, and upgrades (#3315)
- PostgreSQL adds primary/standby roles, replication connection status, and write, flush, and replay lag monitoring for PostgreSQL 10 and later (#3346)
- GKE Cloud API mode adds container CPU and memory capacity and usage ratios relative to node capacity, with optional forwarding of Cloud Logging trace, HTTP, and label metadata. Metadata forwarding is disabled by default (#3347, #3348)

### Bug Fixes {#cl-2.18.0-fix}

- Fixed PostgreSQL error logs potentially exposing database passwords when connection parsing fails (#3344)
- Fixed missing numeric metric fields in PostgreSQL custom queries (#3345)
- Fixed GKE tail logs losing their known collection settings after Pod deletion or temporary metadata lookup failures (#3349)
- Fixed the documented process-collector tag environment variable not taking effect, while retaining support for the legacy name (!4271)

### Improvements {#cl-2.18.0-opt}

- GKE Cloud Logging now streams records in batches, bounds cache and queue overhead, and improves retries and shutdown behavior (#3350)
- Updated documentation for DDTrace log correlation, Firehose ingestion, proxy installation, and CORS configuration (!4272, !4274, !4276)

### Compatibility Adjustments {#cl-2.18.0-brk}

- Browser synthetic tests now default to a concurrency limit of 8 when omitted. An existing explicit `max_concurrency = 0` remains unlimited. Chrome disables images and web fonts by default; enable them as needed (#3308)
- DCA batch configuration requires DCA 0.5.0 or later, matching DataKit and upgrader updates, and persistent storage for `DCA_DB_PATH`. Container nodes support viewing configurations only (#3251, #3252)
- New node-capacity metrics in GKE Cloud API mode require `get nodes` permission for the Kubernetes ServiceAccount. Unavailable capacity omits the corresponding capacity and ratio fields (#3347)

---

## 2.17.1(2026/10/29) {#cl-2.17.1}

### Bug Fixes {#cl-2.17.1-fix}

- Fixed uploads incorrectly reporting success and losing data during failed retries (#3314)
- Fixed log encoding issues that could drop subsequent logs or stall processing (#3316)
- Fixed missing process names in eBPF early connection failure records (#3317)

### Improvements {#cl-2.17.1-opt}

- Improved upload retries, failure logs, and monitoring metrics to simplify troubleshooting (#3314)

### Compatibility Adjustments {#cl-2.17.1-brk}

- Upload response validation is stricter, and redirects are no longer followed. Configure the final upload address; no DataWay upgrade is required (#3314)

---

## 2.17.0(2026/10/28) {#cl-2.17.0}

This release is an iterative release, with the following main updates:

### New Features {#cl-2.17.0-new}

- Added support for receiving OpenLineage data lineage events through the DDTrace collector (#3297)
- DDTrace now receives request counts, error counts, and latency distributions from Java clients as a preview feature, disabled by default (#3273)
- DCA adds SNMP Profile management for creating, importing, editing, validating, copying, and deleting custom profiles (#3253, #3292)
- MySQL, PostgreSQL, Oracle, and SQL Server add session blocking analysis and execution identities for deduplicating SQL activity samples, helping investigate blocking and long-running SQL (#3265)
- PostgreSQL supports a configurable execution plan helper function, allowing existing database functions to be reused (#3271)
- Helm supports node selectors and affinity rules for deploying DataKit on selected nodes (#3307)

### Bug Fixes {#cl-2.17.0-fix}

- Fixed excessive memory allocation when DDTrace processes malformed requests, which could cause DataKit to exit (#3301)
- Fixed a possible crash when refreshing data filtering rules; failed updates now preserve the existing rules (#3300)
- Fixed fully managed offline installation failures caused by inconsistent upgrader package names (#3298)
- Fixed MySQL table schema collection being interrupted when a table has no creation time (#3299)
- Fixed incorrect eBPF statistics during connection reuse, address translation, and connection closure, and improved protocol parsing and recovery (#3293)
- Fixed eBPF startup failures or unavailable HTTP collection in some ARM environments (#3293)
- Fixed undercounted eBPF traffic for large packets and inaccurate traffic statistics caused by malformed packets (#3313)
- Fixed database activity records being dropped or retaining raw SQL when obfuscation fails; activity information is now preserved with an obfuscation failure marker (#3265)

### Improvements {#cl-2.17.0-opt}

- Improved DCA host filtering, sorting, pagination, and bulk operations, with continued result verification after upgrades and restarts (#3291)
- Unified DCA editing for collector configurations, Pipelines, and Profiles, strengthened unsaved-change protection, and improved log viewing, filtering, and export (#3291)
- eBPF now derives a Go memory budget from the container limit when no memory limit is configured; improved caches, output queues, and monitoring of resource usage and collection issues (#3262, #3293)

### Compatibility Adjustments {#cl-2.17.0-brk}

- SNMP Profile management requires DCA 0.3.0 or later, with matching DataKit and upgrader updates. Container deployments are read only; host deployments require a reload after saving, briefly interrupting collection (#3292)
- Routine eBPF DNS queries and client ports in network traffic are now aggregated, while abnormal DNS queries retain detail. Update queries that rely on individual domains or original client ports (#3293)
- eBPF DNS and network traffic now use the configured `interval` for aggregation, with a default and minimum of 60 seconds (#3293)
- `ebpf-net` restores the `pid` tag and process-level separation for `netflow` and `httpflow`, which may increase time-series counts and HTTP data volume (#3313)
- Oracle, SQL Server, and PostgreSQL activity durations use microseconds and may include idle time after execution; MySQL continues to report statement execution time in nanoseconds (#3265)
- Keep DDTrace client statistics separate from span-derived statistics to avoid double counting. With automatic reporting enabled, clients may discard unsampled traces before upload, affecting DataKit's received and dropped trace counters (#3273)

---

## 2.16.1(2026/10/22) {#cl-2.16.1}

### Bug Fixes {#cl-2.16.1-fix}

- Upgraded the Go build toolchain to 1.26.10 to fix a trust issue involving specific untrusted intermediate certificates. We recommend upgrading as soon as possible (#3294)

---

## 2.16.0(2026/10/21) {#cl-2.16.0}

This release is an iterative release, with the following main updates:

### New Features {#cl-2.16.0-new}

- DDTrace adds `tracing_metric_interval` to configure the tracing metric aggregation window from 1 to 60 seconds, with a default of 60 seconds (#3290)
- Helm adds `extraVolumes` / `extraVolumeMounts`, except in GKE Autopilot Partner mode; certificate updates on `subPath` mounts require Pod replacement (#3285)
- TCP tests add `connection` assertions for established, refused, or timed-out connections; existing tasks without these assertions remain compatible (#3268)

### Bug Fixes {#cl-2.16.0-fix}

- Fixed an unexpected crash in DDTrace telemetry (#3269)

### Compatibility Adjustments {#cl-2.16.0-brk}

- OpenTelemetry now extracts trace attributes by default, up to 500 per span; set `customer_tags_all = false` to restore allowlist mode (#3261)
- DDTrace / OpenTelemetry standardize HTTP hostname attributes as `http_hostname`; update queries and Pipelines using `http_host` (#3270)

---

## 2.15.0(2026/10/14) {#cl-2.15.0}

This release is an iterative release, with the following main updates:

### New Features {#cl-2.15.0-new}

- Added eBPF support for native Linux i386/i686 kernels, node network diagnostic metrics, and diagnostic logs (#3222, #3264)
- Election eligibility now supports Kubernetes Node label selectors; label or rule changes require a restart (#3211)
- Added Oracle Data Guard replication lag metrics, disabled by default (#3240)
- Added SNMP device reachability, optional ICMP latency and packet-loss metrics, and the `datakit snmp walk` command; ICMP is disabled by default (#3245, #3248)
- Added sampled, sanitized MongoDB execution plans, disabled by default (#3247)
- DDTrace now supports custom latency buckets, interface-level SLO metrics, and Span Kind filtering (#3258)

### Bug Fixes {#cl-2.15.0-fix}

- Fixed Windows offline installation replacing files before stopping the service, false success reports, and reinstall/uninstall issues (#3254)
- Fixed MySQL, PostgreSQL, Oracle, SQL Server, OceanBase, and Doris initializing database connections before being elected Leader (#3211, #3263)
- Fixed non-HTTP spans contributing to DDTrace Apdex and related metrics, and reduced tag-processing lock contention (#3259)

### Improvements {#cl-2.15.0-opt}

- Improved Kubernetes Event collection recovery. Startup and Leader transitions replay retained events from the preceding 10 seconds, which may produce duplicates (#3256)
- Updated Pipeline JIT to v0.1.5, improving Go regex and output compatibility (#3260)
- Added Chinese and English guides for ingesting Google Cloud logs through Pub/Sub (!4219)

### Compatibility Adjustments {#cl-2.15.0-brk}

- Network diagnostics are enabled by default with `ebpf-net`, adding metric and log uploads. Logs may include processes, endpoints, and plaintext DNS query names. Set `network_diagnostics = false` to disable diagnostics (#3264)

---

## 2.14.3(2026/10/09) {#cl-2.14.3}

### Bug Fixes {#cl-2.14.3-fix}

- Fixed replication status and lag metric collection for MySQL 8.4 (#3239)

---

## 2.14.2(2026/10/09) {#cl-2.14.2}

### Bug Fixes {#cl-2.14.2-fix}

- Fixed incorrect time precision conversion in DDTrace tracing metrics that caused inaccurate duration statistics (#3257)
- Fixed an incorrect changelog link in the installation script output (#3255)

### Compatibility Adjustments {#cl-2.14.2-brk}

- DDTrace duration metrics now use microseconds. Remove any division by 1000 previously added to queries or Pipelines to compensate for the incorrect units.

---

## 2.14.1(2026/09/28) {#cl-2.14.1}

### Improvements {#cl-2.14.1-opt}

- The Helm Chart now supports configuring `ENV_DATAWAY` through an externally managed Secret (#3246)

---

## 2.14.0(2026/09/23) {#cl-2.14.0}

This release is an iterative release, with the following main updates:

### New Features {#cl-2.14.0-new}

- Profile now discovers Kubernetes Pods without a Sidecar and collects Go pprof on a schedule or when CPU or memory thresholds are exceeded (#3220)
- The Windows `system` and `mem` collectors now report CPU queue length, free system page table entries, and cumulative page reads and writes (#3221)
- Oracle `oracle_system` now reports the PGA target and limit through `pga_aggregate_target` and `pga_aggregate_limit` (#3231)
- Linux and Windows installers can use `DK_ALLOW_V1_FALLBACK=1` to install DataKit 1.x when the system does not support 2.x; this option is disabled by default (#3223)

### Bug Fixes {#cl-2.14.0-fix}

- Improved DataKit connection health and recovery with DCA, and fixed Windows remote upgrade and offline installation issues (#3238)
- Fixed a panic during dialtesting task sync that could start duplicate variable services and eventually stop task updates (#3237)
- Fixed duplicate XML namespace declarations in sanitized SQL Server execution plans; plans are no longer uploaded with original content when sanitization fails (#3233)
- Fixed the SNMP interface count showing zero when a device has 100 interfaces (#3230)

### Improvements {#cl-2.14.0-opt}

- Updated the documented PostgreSQL execution-plan helper to set its transaction to read-only. Existing helper installations must run the updated creation script to receive this protection (#3235)
- Optimized DataKit container image builds to reduce image size (#3232)

---

## 2.13.0(2026/09/16) {#cl-2.13.0}

This release is an iterative release, with the following main updates:

### New Features {#cl-2.13.0-new}

- DDTrace now provides the `tracing_metrics.qps` metric to count received HTTP spans in one-second buckets, with configurable grouping tags; it is disabled by default (#3213)
- Added a GCP Autopilot Partner deployment mode, supporting Helm and YAML deployment with node-level container metrics and Pod log collection; available for TrueWatch only (#3198)

### Bug Fixes {#cl-2.13.0-fix}

- Fixed foreign-key and index query errors on SQL Server 2016 and earlier, restoring table schema collection (#3214)
- Fixed Oracle slow SQL collection failing to advance its time cursor and collecting duplicate records when database and DataKit time zones differed (#3216)
- Fixed the risk of executing multiple SQL statements during PostgreSQL execution plan collection and improved parameterized SQL detection (#3218)
- Fixed dialtesting SSE connections not being canceled on shutdown, causing service stop timeouts, and enabled service restarts from the systemd failed state (#3219)
- Fixed macOS ARM hosts installing amd64 DataKit, adding native arm64 packages with installation and upgrade support (#3224)

### Improvements {#cl-2.13.0-opt}

- Added package and point counters for tail-sampling data falling back to the main DataWay after send failures, making fallback volume observable (#3217)

---

## 2.12.0(2026/09/09) {#cl-2.12.0}

This release is an iterative release, with the following main updates:

### New Features {#cl-2.12.0-new}

- Added a Datakit Operator election backend for elections within Kubernetes clusters, with leases controlling collection activity; requires Datakit Operator v1.9.1 or later (#3210)
- DDTrace now supports extracting numeric values from `span.metrics` into fields through `customer_tags`, while preserving existing `meta` tag extraction (#3206)
- Added DDTrace sampling-priority decision metrics and the `sampling_priority_drop_excludes` setting to bypass early drops for selected priorities. Default behavior remains unchanged, and bypassed data still passes through subsequent filtering and sampling (#3208)

### Bug Fixes {#cl-2.12.0-fix}

- Fixed SQL Server and single-instance Redis collection overwriting user-defined `server` tags, while preserving node identification in Redis cluster and replication modes (#3205)

### Improvements {#cl-2.12.0-opt}

- Kubernetes resource metrics and objects now use informer caches to reduce repeated APIServer queries, with improved cache management during election transitions (#2906)
- Upgraded Lightpanda to `0.4.0-g1` for browser dialtesting, adding optional failure screenshots and adapting resource-loading and private-network access controls (#3207)
- Reorganized and clarified the SNMP sample configuration, with Trap log reception disabled by default and available through explicit configuration; existing configurations are unaffected (#3209)
- Verified Oracle collector compatibility with Oracle 26ai Free (#3212)

---

## 2.11.0(2026/08/27) {#cl-2.11.0}

This release is an iterative release, with the following main updates:

### New Features {#cl-2.11.0-new}

- Added the Windows `winnetflow` collector, which uses ETW to collect process-level TCP/UDP network-flow metrics and HTTP.sys request metrics (#3190)
- The MongoDB collector now provides Database Monitoring (DBM) with Query Metrics, Activity, and Slow Operations, plus database filtering, command obfuscation, and configurable collection limits (#3201)

### Bug Fixes {#cl-2.11.0-fix}

- Fixed compressed tail-sampling payloads being split before decompression and split payloads losing predicate summaries; this is compatible with DataWay 1.19.0 (!4147)

### Improvements {#cl-2.11.0-opt}

- Reordered Pipeline and Aggregator processing so metric pre-aggregation and tail sampling consume Pipeline-processed data; points dropped by Pipeline or filters no longer enter the aggregation path (#3202)

---

## 2.10.0(2026/08/19) {#cl-2.10.0}

This release is an iterative release, with the following main updates:

### New Features {#cl-2.10.0-new}

- The SNMP collector now discovers LLDP/CDP topology links and reports them in `snmp_object`; it also adds the `device_namespace` tag and `interface_index` field (#3197)
- The PostgreSQL collector now supports checkpoint metrics on PostgreSQL 17 and later while preserving the existing `postgresql_bgwriter` metric fields (#3200)

### Improvements {#cl-2.10.0-opt}

- DCA 0.1.9 now distinguishes the latest DataKit v1 and v2 versions to avoid incorrect cross-major upgrade status (#3195)
- Improved tail-sampling packet compression, predicate-summary propagation, and oversized-packet splitting; this requires a compatible DataWay release (!4133)
- Clarified the Kubernetes Node Label global host-tag and log `json_as_fields` configuration documentation (!4136, !4143)

---

## 2.9.0(2026/08/12) {#cl-2.9.0}

This release is an iterative release, with the following main updates:

### New Features {#cl-2.9.0-new}

- DBM statement metrics for MySQL, PostgreSQL, Oracle, and SQL Server now provide normalized SQL search and `normalized_query_hash` for cross-instance grouping, linking statement metrics, SQL objects, activity samples, and execution plans (#3156)
- DataWay uploads now support Protobuf with `zstd` compression. See [Upload Compression](datakit-conf.md#dataway-compression) for configuration details (#3168)
- The dialtesting debug API now supports asynchronous execution with queuing, concurrency control, status polling, and retained results (#3171)
- Pipeline field-generating functions now support custom output-field prefixes (#3174)
- Added the W32Time collector for Windows Time Service status, clock offset, NTP round-trip delay, and available time-source count (#3188)
- Log collection now supports `json_as_fields`, converting top-level JSON object properties into log fields (#3191)
- Browser dialtesting adds actions and polling for assertion actions (#3193)

### Improvements {#cl-2.9.0-opt}

- logfwd no longer adds a default `filename` field to forwarded logs (#3189)
- Upgraded DCA to 0.1.8, improving DataKit list search debouncing and WebSocket connection and watcher lifecycle handling (#3194)
- Improved DDTrace collector documentation (!4124)

---

## 2.8.0(2026/08/06) {#cl-2.8.0}

This release is an iterative release, with the following main updates:

### New Features {#cl-2.8.0-new}

- RUM Session Replay now provides asset upload, existence-check, and retrieval APIs with bounded request body sizes (#3015)
- Flameshot now supports Python profiling through `py-spy` (#3154)
- Global host tags can now take values from Kubernetes Node labels (#3169)
- Flameshot OSS hprof uploads add an `assume_role` authentication mode that obtains and refreshes temporary credentials through Alibaba Cloud STS AssumeRole (#3152)

### Bug Fixes {#cl-2.8.0-fix}

- Fixed existing container log tailers being removed when Kubernetes Pod metadata was temporarily absent from the cache (#3172)

### Improvements {#cl-2.8.0-opt}

- Reduced peak memory usage when splitting and sending oversized tail-sampling payloads (#3176)

---

## 2.7.2(2026/08/04) {#cl-2.7.2}

This release is a hotfix release, contents are as follows:

### Bug Fixes {#cl-2.7.2-fix}

- Fixed a Container collector issue present since version 2.1.5. It could occur only during high-frequency Pod creation and deletion and increase request pressure on the Kubernetes APIServer (#3170)

---

## 2.7.1(2026/07/31) {#cl-2.7.1}

This release is a hotfix release, contents are as follows:

### Bug Fixes {#cl-2.7.1-fix}

- Fixed an issue where an invalid SNMP configuration could start the Trap server too early and block DataKit restarts (#3165)
- Updated the bundled Lightpanda for browser dial testing to GuanceCloud build 0.3.6-g1 (#3167)

---

## 2.7.0(2026/07/29) {#cl-2.7.0}

This release is an iterative release, with the following main updates:

### New Features {#cl-2.7.0-new}

- The Dialtesting collector now supports NetPath online tasks over TCP, UDP, and ICMP, including debug support (#3160)
- DataWay gzip uploads now support optional `gzip-caesar-v1` byte-shift obfuscation. It is disabled by default; enable it only after Kodo is compatible and continue using HTTPS (#3163)
- Flameshot OSS hprof uploads now support STS temporary credentials while preserving static AK/SK compatibility (#3152)

### Bug Fixes {#cl-2.7.0-fix}

- Fixed the Oracle collector not continuously reporting `collector.up` (#3162)

### Improvements {#cl-2.7.0-opt}

- MySQL and SQL Server Object collection added switches and database/table scope filters to reduce collection overhead on large instances (#3161, #3164)
- Upgraded the built-in Lightpanda browser used by browser dial testing to version 0.3.6 (#3167)

---

## 2.6.1(2026/07/23) {#cl-2.6.1}

This release is a hotfix release, contents are as follows:

### Bug Fixes {#cl-2.6.1-fix}

- Fixed Lightpanda encoding `#` as `%23` in browser dial test URLs (#3157)

### Improvements {#cl-2.6.1-opt}

- Added `relabel_configs` to Promsd for filtering and relabeling HTTP and file service discovery targets; Consul is not yet supported (#3138)
- Improved scheduling and resource controls for Prometheus collection configured through the Kubernetes Pod annotation `datakit/prom.instances`, improving configuration refresh and task cleanup reliability (#3155)
- Clarified HTTP listener and security guidance for cross-network APM reporting to host-installed DataKit (!4099)
- Updated outdated DataKit CLI commands and option examples in the documentation (!4101)

---

## 2.6.0(2026/07/16) {#cl-2.6.0}

This release is an iterative release, with the following main updates:

### New Features {#cl-2.6.0-new}

- Dialtesting collector supports one-shot tasks over SSE without affecting periodic schedules; results include `trigger_type`, and manual tasks include `run_batch_id` (#3139)
- Dialtesting node names support `name_i18n` localization with fallback to the legacy field (#3126)
- SNMP Trap added the `source` option for custom log sources and uses `traps` when unset (#3145)
- Added the NetPath collector with TCP, UDP, and ICMP target probing and eBPF-based TCP target discovery (#3143)

### Bug Fixes {#cl-2.6.0-fix}

- Fixed `ENV_INPUT_DIALTESTING_DISABLE_INTERNAL_NETWORK_TASK=false` failing to enable internal-network dial tests in containers (#3147)
- Fixed OpenTelemetry replacing gRPC span service names with `grpc` when `split_service_name` was enabled (#3148)

### Improvements {#cl-2.6.0-opt}

- Standardized change events on unified diff and improved K8s annotation, environment variable, and probe change rendering (#3137)

### Compatibility Adjustments {#cl-2.6.0-brk}

- Helm Chart disables `componentHealthLivenessProbe` by default to keep older images without `/v1/health` from entering CrashLoop; it can be enabled for DataKit 2.5.0 and later

---

## 2.5.0(2026/07/08) {#cl-2.5.0}

This release is an iterative release, with the following main updates:

### New Features {#cl-2.5.0-new}

- Oracle collector added ASM diskgroup metrics (#3136)
- Oracle collector added database open mode, resource limits, and datafile limit metrics (#3136)
- Flameshot added Go language pprof collection support (#3132)
- Flameshot added proactive Heap Dump and hprof upload to OSS/S3 (#3122)

### Bug Fixes {#cl-2.5.0-fix}

- Fixed `gpu_smi` infinite loop risk in GPU drop warning logic (#3144)
- Fixed aggregation tail sampling not grouping by sinker header (#3095)

### Improvements {#cl-2.5.0-opt}

- Redis added `role_status` metric field for master/replica role change detection (#3141)
- Added global `measurement_version` config for unified measurement version during install/upgrade, covering MySQL, Oracle, PostgreSQL, SQLServer, Redis, JVM collectors (#3142)
- Added `/v1/health` endpoint and CRI runtime auto-recovery for better K8s liveness detection (#3140)

---

## 2.4.0(2026/07/02) {#cl-2.4.0}

This release is an iterative release, with the following main updates:

### New Features {#cl-2.4.0-new}

- DataKit now supports adaptive IPv4/IPv6 dual-stack connections to DataWay, preferring IPv6 by default and automatically falling back to IPv4, with configurable IP family policies (#3131)
- Pipeline added the `enable_grok_fast_path` option to explicitly control the Grok fast path optimization, which is disabled by default (#3133)
- SNMP added the user Profile directory `conf.d/snmp/extra_profiles`, allowing user Profiles to override or extend built-in Profiles without being overwritten during upgrades (#3128)

### Bug Fixes {#cl-2.4.0-fix}

- Fixed `gpu_smi` compatibility with NVIDIA SMI v12/v13 XML, including newer power fields and additional GPU metrics (#3129)

### Improvements {#cl-2.4.0-opt}

- SNMP built-in Profile metrics now support `tags_ignore` and `tags_ignore_regexp`, reducing unnecessary time series caused by high-cardinality tags (#3130)
- Corrected types, units, and descriptions for MySQL, MySQL user status, DBM, and InnoDB metrics to distinguish cumulative counters from current-state values (#3135)

### Compatibility Adjustments {#cl-2.4.0-brk}

- The OpenTelemetry collector now supports newer LoongSuite/Alibaba ARMS semantic fields, adding DB, HTTP/Network, messaging, and RPC attribute mappings (#3085)

---

## 2.3.0(2026/06/24) {#cl-2.3.0}

This release is an iterative release, with the following main updates:

### New Features {#cl-2.3.0-new}

- Added GKE Autopilot integration. DataKit can now be deployed as a Deployment through the `datakit-gke-autopilot` Helm Chart/YAML and collect container metrics plus stdout/stderr logs through GCP Cloud APIs (#3107)

### Bug Fixes {#cl-2.3.0-fix}

- Fixed PostgreSQL table object collection compatibility across versions and duplicate index data during batched collection (#3127)

### Improvements {#cl-2.3.0-opt}

- Optimized SNMP collection scheduling: duplicate jobs of the same type for the same IP are skipped, while different collection types remain serialized, reducing duplicate collection and wait overhead (#3121)
- Improved communication efficiency between eBPF and DataKit Operator, reducing query and parsing overhead in large clusters. This requires DataKit Operator v1.8.9 or later (#3125)
- Added the new Kafka Dashboard and Monitor entries to the Kafka integration (#3040)
- Upgraded DCA to 0.1.7, improving management UI stability and interaction experience, with additional frontend and backend unit test coverage (#3065)
- Improved measurement metadata: `measurements-meta.json` now includes `desc_i18n`, and units, tags, and field descriptions have been completed for multiple collectors (!3956)

### Compatibility Adjustments {#cl-2.3.0-brk}

- DataKit metric points now include a `__input_source` tag with values like `dk.<input>` to identify the source collector. Metrics generated through HTTP API and Pipeline also include the corresponding source (#3124)

---

## 2.2.1(2026/06/18) {#cl-2.2.1}

This release is a hotfix release, contents are as follows:

### Bug Fixes {#cl-2.2.1-fix}

- Fixed the PostgreSQL collector excluding the default `postgres` database by default, which prevented metrics for that database from being collected. To exclude it, configure `ignored_databases` explicitly (#3123)

---

## 2.2.0(2026/06/17) {#cl-2.2.0}

This release is an iterative release, with the following updates:

### New Features {#cl-2.2.0-new}

- Added IBM AS/400 (IBM i) external collector, collecting system, disk, job, memory pool, subsystem, job queue, and message queue metrics via ODBC (#3082)
- vSphere collector added VM-level disk storage metrics `disk_used_latest`, `disk_provisioned_latest`, `disk_unshared_latest` (#3111)
- Dialtesting collector added SSL/TLS certificate check task, supporting certificate expiration, TLS version detection, etc. (#3106)
- Pipeline added `json_all` and `pt_kvs_set_map` functions (#3109)
- SNMP collector added `oid_batch_size` and `bulk_max_repetitions` configs, for SNMP agents sensitive to GetBulk requests like iDRAC (#3093)
- PodMonitor/ServiceMonitor switched to informer architecture; YAML modifications take effect dynamically without restarting collection (#2832)

### Bug Fixes {#cl-2.2.0-fix}

- Fixed APM auto-injection failure in certain scenarios (#3120)
- Fixed ICMP dial test misidentifying 0ns response as packet loss on low-latency Windows environments (#3118)
- Fixed PostgreSQL 9.1+ replication delay metrics not being reported due to numeric type conversion (#3114)
- Fixed prom_remote_write collector continuing to process invalid data due to missing `return` after parse failure (#3105)
- Fixed PayloadType field inconsistency after compact Body cache dump/load (#3102)
- Fixed diskio collector unit test occasional doubled read/write rate (#3101)
- Fixed disk usage calculation anomaly under certain conditions (#3090)
- Fixed HTTP API reload losing rate limit and timeout configs; hot-reloaded config now matches initial startup (#3079)

### Improvements {#cl-2.2.0-opt}

- Container log collection now keeps the last config and warns on duplicate paths instead of discarding the task (#3119)
- Browser dial test results now hide low-level Lightpanda startup errors to avoid exposing runtime paths (#3103)
- Dial test node name changes are now automatically synced to task reporting data (#3099)
- Added SNMP custom YAML template documentation (#3116)
- Updated database integration Dashboard path (#3113)
- CI added Go module/golangci-lint cache reuse, Docker buildx supports registry cache (#3096)

### Compatibility Adjustments {#cl-2.2.0-brk}

- DK self-metric collection changed to all-or-nothing mode, whitelist filtering removed; Profile collection changed to manual control (#3110)
- ddtrace collector telemetry tag now compatible with `DD_TRACE_TAGS` field name, correctly writing to JVM metric tags (#3108)

---

## 2.1.5(2026/06/16) {#cl-2.1.5}

This release is a hotfix release, contents are as follows:

### Bug Fixes {#cl-2.1.5-fix}

- Fixed a case where logs could be lost for short-lived Pods (#3117)

---

## 2.1.4(2026/06/12) {#cl-2.1.4}

This release is a hotfix release, contents are as follows:

### Bug Fixes {#cl-2.1.4-fix}

- Fixed an issue where log collection could lose data when a Pod shuts down (#3115)

---

## 2.1.3(2026/06/12) {#cl-2.1.3}

This release is a hotfix release, contents are as follows:

### Bug Fixes {#cl-2.1.3-fix}

- Fixed time series expansion caused by `collector_source_ip` auto-injection in metrics; OpenTelemetry metrics now support disabling global tags via configuration (#3112)

### Improvements {#cl-2.1.3-opt}

- Adjusted the default behavior of `datakit debug --bug-report`: it now only generates and keeps the local zip file by default instead of uploading automatically. Use `--bug-report-dataway` explicitly for Dataway upload, or continue using `--oss` for OSS upload (#3089)

---

## 2.1.2(2026/06/08) {#cl-2.1.2}

This release is a hotfix release, contents are as follows:

### Bug Fixes {#cl-2.1.2-fix}

- Fixed an issue where the `process` collector could miss the `container_id` field in special environments. DataKit now scans all lines in `/proc/{pid}/cgroup` to extract a valid container ID (#3092)
- Fixed excessive Prometheus metric series for log file path scan duration when containers are created and deleted frequently, reducing high memory usage and OOM risk (#3097)
- Fixed a race condition in container log collection that could prevent the `Single` goroutine from exiting when a container is deleted, avoiding goroutine leaks (#3100)

---

## 2.1.1(2026/06/04) {#cl-2.1.1}

This release is a hotfix release, contents are as follows:

### Compatibility Adjustments {#cl-2.1.1-brk}

- Browser dial testing now uses the Lightpanda engine by default, with Lightpanda built into the DataKit image (#3098)

---

## 2.1.0(2026/06/03) {#cl-2.1.0}

This release is an iterative release, with the following main updates:

### New Features {#cl-2.1.0-new}

- Added browser dial testing tasks. `inputs.dialtesting` can now pull and execute `BROWSER` tasks to simulate real browser page access, interactions, and result reporting (#3072)
- DataKit CLI added the `datakit completion` command to generate completion scripts for bash, zsh, fish, and PowerShell (#3066)

### Improvements {#cl-2.1.0-opt}

- Optimized exponential Pipeline performance regression, reducing processing latency for Grok parsing patterns with consecutive `GREEDYDATA` segments (#3094)

### Compatibility Adjustments {#cl-2.1.0-breaking}

- DataKit CLI has been migrated to the Cobra command framework, and related commands have been adjusted. See [service management](datakit-service-how-to.md#manage-service) and [command completion](datakit-tools-how-to.md#completion) for details (#3066)

---

## 2.0.0(2026/05/27) {#cl-2.0.0}

This release is the first DataKit 2.x mainline release and officially enables the independent datakit-v2 install and upgrade source, with the following main updates:

### New Features {#cl-2.0.0-new}

- BPF network logs now support recording HTTP headers, preserving trace-related context in L7 logs (#3081)
- HTTP API now supports the pull interface and allows filter processing to be disabled for a single data upload (#3076)
- Prometheus Remote Write collector added the `keep_exist_metric_name` option to preserve original metric names (#3075)
- Logfwd now supports configuring `from_beginning_threshold_size` through environment variables (#3074)
- DDTrace collector implemented the info interface to improve collector information output (#3073)
- `hostobject` added Kingsoft Cloud KEC metadata support (#3068)
- OceanBase collector added compatibility for 4.x system views (#3067)
- DataKit can now automatically dump its own profile and upload it to the center for online troubleshooting (#3064)
- Redis collector added database object collection and reporting (#2984)

### Bug Fixes {#cl-2.0.0-fix}

- Fixed abnormal HTTP/3 dial testing timing data that caused Download duration to display an invalid long value (#3080)
- Fixed Kubernetes Prometheus collector errors when the ServiceAccount token file expires (#3071)
- Fixed the 6060 pprof service not restarting after it exits following hot reload (#3063)
- Fixed delayed disk and `hostobject` filtering that could trigger automatic mounting on special mount points and affect object reporting (#3044)
- Fixed Flameshot `jcmd` handling and duplicated profile tags (#3062)

### Improvements {#cl-2.0.0-opt}

- Adjusted DataKit v2 file paths on OSS/CDN to support the major version release flow (#3083)
- Optimized default traceroute configuration for the dial testing collector (#3078)
- Adjusted DataKit Sinker header handling so global tags are only carried by point write requests (#3070)
- Improved profile reporting observability by adding info data and related metrics (#3055)
- Added support for newer Docker API versions to improve container environment compatibility (#2991)

### Compatibility Adjustments {#cl-2.0.0-brk}

- DataKit upgraded to major version v2 while keeping a permanent v1 staging branch; upgrade logic now checks whether the current environment supports upgrading to v2 (#3008)
- DataKit v2 now uses an independent install and upgrade source at `https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/`, isolated from the 1.x source `https://static.<<<custom_key.brand_main_domain>>>/datakit/`.
- Automatic upgrades from 1.x will not cross major versions to 2.x; to upgrade from 1.x to 2.x, manually replace `datakit` with `datakit-v2` in the install or upgrade URL.
- DataKit v2 build toolchain has been upgraded to Go 1.26.2; system requirements are now Linux kernel >= 3.2, Windows Server 2016(included)+, or macOS 12+.

---

## 1.94.0(2026/05/13) {#cl-1.94.0}

This release is an iterative release, with the following main updates:

### New Features {#cl-1.94.0-new}

- Socket log collection now records the source IP address using the `collector_source_ip` tag (#3061)
- HTTP dial testing now supports custom protocol versions, covering more HTTP compatibility scenarios (#3041)
- PostgreSQL DBM now reports SQL execution count and QPS metrics (#3046)
- MongoDB now supports database object collection (#3045)
- Doris now supports object collection (#3043)
- Bug report upload now defaults to Dataway-based upload while keeping the existing OSS direct-upload mode (#3028)
- AWS Lambda collection improved function invocation tracing by correlating runtime events with invocation context (#2961)

### Bug Fixes {#cl-1.94.0-fix}

- Fixed 403/404 handling for the 9529 HTTP API when routes are not registered or related inputs are not enabled, reducing troubleshooting ambiguity (#3054)
- Fixed DataKit service status when the HTTP service fails to start; the main process now exits on HTTP startup errors (#3052)
- Fixed APM auto-injection issues caused by arm64 shared library cross-compilation and replacement failures (#3050)
- Fixed occasional `concurrent map writes` in the Redis collector and improved host tag priority handling (#3039)

### Improvements {#cl-1.94.0-opt}

- StatsD now disables DogStatsD event and service check log collection by default, enabling them only through explicit configuration to avoid extra default log volume (#3059)
- Improved `DK_HTTP_LISTEN` parsing so `ip:port` can be used directly, with clearer precedence when `DK_HTTP_PORT` is also configured (#3053)
- Improved Pipeline Grok and JSON processing performance for higher log processing throughput (#3051)
- Removed CGO dependency from the eBPF collector and optimized memory usage across netlog, netflow, L7 flow, and exporter paths with better runtime observability (#3049)
- Continued improving automatic multiline log rules to enhance default multiline detection (#3048)
- Added hot reload support for `cat`, `xfsquota`, `windowsremote`, `logfwdserver`, and related collectors (#3042)
- Optimized DataKit startup by removing unnecessary collection work during initialization, reducing startup time (#3038)
- Refactored the OpenTelemetry collector to reuse shared `cliutils/otlp` parsers, consolidating metrics/logs/traces parsing loops while preserving DataKit-specific semantics (#3026)

---

## 1.94.1(2026/07/08) {#cl-1.94.1}

This release is a hotfix release, contents are as follows:

### Compatibility Adjustments {#cl-1.94.1-brk}

- Added global `measurement_version` config for unified measurement version during install/upgrade, covering MySQL, Oracle, PostgreSQL, SQLServer, Redis, JVM collectors (#3142)

---

## 1.93.0(2026/04/22) {#cl-1.93.0}

This release is an iterative release, with the following main updates:

### New Features {#cl-1.93.0-new}

- Switched MySQL and PostgreSQL DBM collectors to a new implementation, improving database performance and object collection flows (#2998)
- Pipeline scripts now support wildcard matching on `source`, making rule reuse easier (#3036)
- Added `jcmd` and `hprof` collection support to Flameshot for better Java troubleshooting (#3031)

### Bug Fixes {#cl-1.93.0-fix}

- Fixed issues in aggregate send and metric accounting paths, restoring compatibility metrics and concurrent sending behavior (#3024)
- Fixed vSphere event collection time and timeout handling, and added related unit tests (#3037)
- Fixed several stability issues in the dial testing module and completed unit test coverage for core paths (#3018)

### Improvements {#cl-1.93.0-opt}

- Optimized multiline log processing strategy, unifying manual and automatic matching behavior while expanding the default rule set (#3029)
- Refactored the eBPF collector path to use cilium-related capabilities directly, with improved stability and compatibility (#3016)
- Updated DCA documentation and usage guidance (#3032)

---

## 1.92.1(2026/04/16) {#cl-1.92.1}

This release is a hotfix release, contents are as follows:

### Bug Fixes {#cl-1.92.1-fix}

- Fixed the Pipeline `add_key` path not serializing `list/map` values, and now normalizes composite values into strings before writing them (#3035)
- Fixed SQLServer and Oracle `object` collection not strictly honoring the configured collection interval, preventing collection from still running before the next window is reached (#3034)
- Fixed incorrect k8s `requests` field values in container metric collection, ensuring container resource requests are reported correctly (#3033)
- Fixed `datakit import` replay not inheriting DataWay settings from `datakit.conf`, while still keeping command-line URL overrides available (#3030)

### Improvements {#cl-1.92.1-opt}

- Adjusted DK external collector and related component build flows, improving multi-architecture build paths and compilation compatibility (#3013)

---

## 1.92.0(2026/04/09) {#cl-1.92.0}

This release is an iterative release, with the following main updates:

### New Features {#cl-1.92.0-new}

- Added support for data pre-aggregation, covering aggregation and tail-sampling flows (#2892)
- Pipeline now supports processing `llm` data type inputs (#3001)
- Dial testing now reports SSL certificate validity fields, including certificate expiration time and remaining days (#3003)

### Bug Fixes {#cl-1.92.0-fix}

- Fixed OpenTelemetry compatibility issue where newer clients require a non-trivial response body, by completing the gRPC response payload (#3017)
- Fixed DDTrace memory leak by improving large trace recycling logic to avoid OOM (#3012)
- Fixed goroutine leak in log collection, preventing Tailer shutdown paths from blocking on cross-instance waits (#3010)
- Fixed wrapped-url-error caused by an unencoded `X-Global-Tags-V2` header in datakit sinker v2 (#3009)
- Fixed NTP time diff not being cleared automatically after system clock recovery (#3006)

### Improvements {#cl-1.92.0-opt}

- Optimized `database_instance` priority and DBM object naming for SQLServer and Oracle to avoid cross-node data confusion (#3011)
- Removed election tag injection from the NewPoint stage across several database collectors to reduce overhead, and improved Oracle slow query obfuscation (#3004)
- Added a default multiline rule for TiDB slow logs (#3005)
- Added compatibility for higher-version systemd libraries in Journald (#2996)
- Refactored GitLab collector Prometheus metric classification, completed metric fields, and unified measurement naming (#2988)

### Compatibility Adjustments {#cl-1.92.0-brk}

- Removed the HTTP web service from upgrade; upgrade management is now handled through DCA (#3007)

---

## 1.91.0(2026/03/26) {#cl-1.91.0}

This release is an iterative release, with the following main updates:

### New Features {#cl-1.91.0-new}

- Kingbase collector added `server` field configuration support, allowing explicit server identification, defaults to `host:port` format (#3002)
- Bug report now collects external collector logs, automatically gathering `.log` files from `[DataKit Install Dir]/externals` directory (#2989)
- SQLServer and Oracle collectors added `database_instance` dimension, querying database to obtain instance identifier and write as tag (#2999)
- Monitor command added `-Q (--quantile)` option, supporting quantile selection from summary metrics (#2968)

### Bug Fixes {#cl-1.91.0-fix}

- Fixed FireLens log streaming support for nested map/list types, now serializing complex types to JSON strings (#3000)
- Fixed Kingbase collector singleton mode limitation, now supporting multiple concurrent instances (#2995)
- Fixed logfwd 1.86.0 configuration compatibility issue, supporting deprecated `LOGFWD_JSON_CONFIG` environment variable with automatic conversion to new format (#2993)
- Fixed missing election status metrics in DataKit, ensuring election status is reported even when not elected as leader (#2992)
- Fixed OpenTelemetry collector parent_span_id handling when zero value, normalizing `0000000000000000` to `0` (#2987)
- Fixed WAL infinite loop issue caused by malformed HTTP payload during data upload, now identifying and dropping dirty data (#2949)
- Fixed sinker header value containing invalid characters (e.g., `\n`), now URL-encoding header values (#2947)

### Improvements {#cl-1.91.0-opt}

- Improved log collection multiline matching logic, removed deprecated `logging_auto_multiline_detection` config option, optimized multiline pattern validation flow (#2990)
- External collectors now support cross-compilation, improving multi-platform build efficiency (#2994)
- Oracle collector upgraded metrics to v2, supporting grouped collection with configurable intervals by metric type (tablespace/slow_query/process/system) (#2938)

---

## 1.90.0(2026/03/11) {#cl-1.90.0}

This release is an iterative release, with the following main updates:

### Breaking Changes {#cl-1.90.0-breaking}

- Removed legacy completion entry points `datakit tool --setup-completer-script`, `datakit tool --completer-script`, and the static script `datakit-completer.sh`. Use `datakit completion` instead.

### New Features {#cl-1.90.0-new}

- APM injector added PHP application automatic injection support, including PHP interpreter detection, ddtrace extension installation, and configuration management (#2986)
- Logstreaming input added AWS Firehose data source type support, receiving and processing logs from AWS Firehose HTTP endpoints (#2979)
- Oracle and SQLServer collectors added DBM (Database Monitoring) functionality, including query metrics, activity monitoring, session aggregation, connection metrics, query object storage, and execution plan storage (#2904)
- Host installer added collector configuration support during installation, passing collector configs via `DK_INPUT_CONFIGS` environment variable (#2967)
- Journald input added external collector implementation (#2974)

### Bug Fixes {#cl-1.90.0-fix}

- Fixed logfwd storage_index configuration priority error, environment variable `LOGFWD_GLOBAL_STORAGE_INDEX` now takes priority over CRD configuration (#2985)
- Fixed Helm chart DataWay token plaintext exposure issue, supporting automatic creation of Kubernetes Secrets to store tokens securely (#2981)
- Fixed OpenTelemetry metrics missing unit and description fields, now extracting and propagating these fields from OTEL metrics (#2977)

### Improvements {#cl-1.90.0-opt}

- SNMP object collector exposed device information (device_type, device_vendor, device_hostname) and merged interface entries by interface name (#2978)
- DataKit installer added collector configuration support during installation (#2967)
- Updated APM injection documentation to include PHP support (#2986)
- Other optimizations and bug fixes

---

## 1.89.1(2026/02/12) {#cl-1.89.1}

This release is a hotfix release, contents are as follows:

### Bug Fixes {#cl-1.89.1-fix}

- Fixed issue in DK 1.89.0 where global host tag setting `host=__datakit_hostname` did not correctly use k8s node name (#2971)
- Fixed collector resume failure blocking election heartbeat, avoiding frequent election switching (#2970)
- Fixed error triggered when accidentally collecting ECSFargate container logs (#2964)
- Fixed election module state management to ensure metric timestamp updates accurately (#2970)

### Improvements {#cl-1.89.1-opt}

- Flameshot supports obtaining container resource limit information, optimizing threshold calculation accuracy in container environments (#2966)
- DataKit supports accessing k8s Pod data through datakit-operator, providing API Server pressure relief solution for large-scale clusters (#2931)

---

## 1.89.0(2026/02/04) {#cl-1.89.0}

This release is an iterative release, with the following main updates:

### New Features {#cl-1.89.0-new}

- Added host change detection functionality, supporting user, crontab, service, and file change monitoring (#2917)
- Flameshot now supports continuous collection mode, with default scheduled collection and threshold-triggered continuous collection (#2953)
- Added DataKit self log collection configuration functionality (#2950)

### Bug Fixes {#cl-1.89.0-fix}

- Fixed Prometheus collector tags priority error (#2960)
- Fixed issue where global host tag setting `host=__datakit_ip` was ineffective (#2956)
- Fixed issue where eBPF collector caused `istio-init`` containers to not exit (#2955)
- Fixed unnecessary operations in container log collection when using default stdout configuration (#2962)
- Fixed WAL lock file issue using PID that prevented reuse after DataKit exit (#2948)
- Fixed profile collector initialization timing to avoid panic due to uninitialized disk cache (#2946)
- Fixed Statsd collector, add event/service-check collection (#2941)[^2941]

[^2941]: We collect them into logging.

### Improvements {#cl-1.89.0-opt}

- Added more logs and metrics to the election module for detecting frequent election switching and collector pause failures (#2957)
- Updated DataKit HTTP client metrics, adding URL path tags and request body transfer summary metrics (#2952)
- SQLServer collector added `sqlserver_host` tag and changed `instance` tag to `counter_instance` (#2951)
- Bug report now collects git configuration files (#2939)
- Windows process collector added status field support (#2927)
- DDTrace added more `source_type` support（#2958）

---

## 1.88.1(2026/01/16) {#cl-1.88.1}

This release is a hotfix release, contents are as follows:

### Bug Fixes {#cl-1.88.1-fix}

- In version 1.87.2, the appending of global host tags for OpenTelemetry metrics was removed, which caused significant impact. By default, these tags are now appended again; if removal is required, a new flag has been added in this version for configuration (#2942)
- Fixed trigger threshold evaluation issue in Flameshot (#2943)
- Added IPDB configuration capability in Pipeline debugging (#2944)

---

## 1.88.0(2026/01/14) {#cl-1.88.0}

This release is an iterative release, with the following main updates:

### New Features {#cl-1.88.0-new}

- Added data ingestion [canary metric collection](../integrations/ingestion_canary.md) (#2900)
- DCA added DataKit liveness check (#2910)

### Bug Fixes {#cl-1.88.0-fix}

- Fixed the issue of inflated Pod memory collection values (#2933)
- Fixed the issue where KubernetesPrometheus failed to resume collection after Pod restart (#2936)
- Fixed the issue where DDTrace NodeJS profiles could not be collected (#2937) [^2937]
- Fixed multi-step dial testing retry issue (#2915)
- Fixed AWS Lambda extension collection anomaly (#2918)

[^2937]: To fully support DDTrace NodeJS profile collection, the backend still needs to be upgraded to the latest version.

### Improvements {#cl-1.88.0-opt}

- In DataKit log output, a separate file (default is *error.log*) is now provided for `ERROR` level logs to prevent them from being overwhelmed by other logs; meanwhile, the bug report will also include this error log (#2940)
- Optimized the disk cache module (WAL), exposed more metrics and logs, and optimized the impact of *.pos* files on disk IO (#2935)
- Added more YAML configurations for SNMP collection and fixed some legacy issues (#2923)
- Added `from_beginning_threshold_size` configuration item for container log collection and logfwd (#2934)
- Added `collector_source_ip` field to data collected by multiple collectors, indicating the data source (#2819) [^2819]
- Other optimizations (#2928/#2932/#2930)

[^2819]: These collectors include `zipkin/logstreaming/beats_output`, etc.

### Compatibility Adjustments {#cl-1.88.0-brk}

- Removed the redundant `all` field from object data in SNMP collected data (#2923)

:material-bullhorn-outline: DDTrace is a tracing project initiated and open-sourced by Datadog. Copyright belongs to Datadog and other contributors. <<<custom_key.brand_name>>> supports DDTrace data ingestion. Use of DDTrace is subject to the applicable project's open-source license.
