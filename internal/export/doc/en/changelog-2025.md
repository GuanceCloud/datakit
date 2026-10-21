# Changelog

## 1.87.2(2025/12/24) {#cl-1.87.2}

This release is a hotfix release, contents are as follows:

### Bug Fixes {#cl-1.87.2-fix}

- Fixed OpenTelemetry metric collection handling for count-type metrics by adding an extra tag `__temporality` to facilitate GuanceDB processing (#2929)
- Fixed the issue where DDTrace collector custom tags were invalid; this issue was introduced in version 1.85.0 (#2926)

### Compatibility Adjustments {#cl-1.87.2-brk}

- Removed global tag appending during OpenTelemetry metric collection (#2929)

---

## 1.87.1(2025/12/19) {#cl-1.87.1}

This release is a hotfix with the following updates:

### Bug Fixes {#cl-1.87.1-fix}

- Fixed bug on OpenTelemetry crash (#2924)

---

## 1.87.0(2025/12/17) {#cl-1.87.0}

This release is an iterative release, with the following main updates:

### New Features {#cl-1.87.0-new}

- Added Flameshot to support dynamic Profile collection (#2876)
- Cloud meta synchronization added support for Google Cloud hosts (#2895)

### Bug Fixes {#cl-1.87.0-fix}

- Optimized Pipeline handling of null characters (#2870)
- Fixed slow log collection issue in Redis master-slave mode (#2895)
- Fixed potential crash issue in Pipeline Refer table (#2921)
- Fixed bug on logfwd service/source configure error (#2922)

### Improvements {#cl-1.87.0-opt}

- Optimized service startup behavior. If an error occurs during startup, context information related to service startup will be output to facilitate troubleshooting (#2111)
- Optimized Jolokia-based JVM and Kafka metric collection (#2852)
- Optimized HTTP API whitelist function, added regex-based whitelist configuration and option to disable whitelist (#2860)
- Optimized error log handling in MongoDB collection (#2916)
- Optimized permission instructions in Redis collection document (#2911)
- Optimized DataKit self-metric collection configuration, added `interval` configuration entry; meanwhile, added eBPF process-related CPU/memory metric collection to self-metrics (#2825)
- Added extraction of Trace SDK name/version/language common fields in DDTrace/OpenTelemetry trace collection (#2920)
- Host object collection supports virtual/physical machine detection, allowing different collection tags to be set accordingly (#2795)

### Compatibility Adjustments {#cl-1.87.0-brk}

- The Kafka collector has undergone major adjustments. In this version, all metrics are grouped under the `kafka` measurement, and all metrics are automatically derived based on corresponding MBean names, without requiring manual configuration of collected MBeans and their corresponding metric naming (#2852)

---

## 1.86.2 (2025/12/04) {#cl-1.86.2}

This release is a hotfix with the following updates:

### Bug Fixes {#cl-1.86.2-fix}

- Fixed issue where log collection was preventing pod deletion (#2908)

---

## 1.86.1 (2025/12/03) {#cl-1.86.1}

This release is a hotfix with the following updates:

### Bug Fixes {#cl-1.86.1-fix}

- Fixed metric statistics issue during OpenTelemetry/DDTrace sampling (#2896)
- Prioritize cgroup v2 to avoid cgroup failure in certain scenarios (#2897)
- Added more timeout protection for 9529 API and removed the original gin timeout middleware (#2901)
- Redis collector configuration now uses v2 metric set naming by default (#2903)
- Optimized eBPF collection's consumption of Kubernetes API resources (#2907)
- Added missing `from-beginning` related configurations for logfwd (#2902)
- Fix typo `split_service_name` in OpenTelemetry collector (!3781)
- Other documentation fixes (#2898)

### Compatibility Changes {#cl-1.86.1-brk}

- The `remote_ip` field in trace data has been renamed to `collector_source_ip`. The `remote_ip` field has been removed from `tracing_metrics`, and the renamed `collector_source_ip` is also not included in `tracing_metrics` (#2896)

---

## 1.86.0(2025/11/20) {#cl-1.86.0}

This release is a feature update with the following changes:

### New Features {#cl-1.86.0-new}

- Added gRPC dial testing (#2862)[^2862]
- logfwd collection configuration now supports hot updates via CRD (#2858)

[^2862]: Currently, Studio does not support creating gRPC dial testing tasks yet. Only local DataKit configuration is available for now.

### Bug Fixes {#cl-1.86.0-fix}

- Fixed `PodTargetLabel` issue in log collection CRD (#2880)
- Fixed CPU usage limit failure for cgroup on Ubuntu (#2894)
- Fixed tag setting issue in profile metric generation (!3757)

### Optimizations {#cl-1.86.0-opt}

- diskio collector now supports direct calculation of IOWait-related disk metrics, no longer requiring pythond plugin (#2878)
- Removed already extracted fields from `message` in DDTrace collection (#2879)
- Optimized DataKit's own logging behavior, applying rate limiting to high-frequency but important logs (#2886)
- Enhanced DataKit Lambda extension (#2893)

---

## 1.85.1(2025/11/14) {#cl-1.85.1}

This release is a hotfix containing the following fixes:

### Bug Fixes {#cl-1.85.1-fix}

- Fixed Profile collector disk cache issue that could cause failures in container deployment mode. Also reduced the default disk cache worker count to 1 (#2885/#2881)
- Fixed dial testing collector that failed on internal network task, a bug introduced since version 1.84.0 (#2887)
- Fixed CPU limit configuration error in *datakit.service* file (#2888)
- Fixed container log filtering priority issue, a bug introduced since version 1.85.0 (#2890)
- Started actively collecting logs for cronjob/job containers, no longer ignoring log collection for these container types (#2891)

---

## 1.85.0(2025/11/06) {#cl-1.85.0}

This release is a feature update with the following changes:

### New Features {#cl-1.85.0-new}

- DCA server now exposes Prometheus metrics and includes built-in dashboard (#2638)
- SNMP collector adds LLDP-based network neighbor discovery collection (#2829)

### Bug Fixes {#cl-1.85.0-fix}

- Fixed default collector configuration file generation issue introduced since version 1.83.0 (#2867)
- Fixed OpenTelemetry invalid fields processing (#2869)
- Fixed SNMP collector issue that can't find profiles on Windows (#2877)

### Optimizations {#cl-1.85.0-opt}

- Added `change_id` field to Kubernetes change events (#2866)
- Optimized DataKit memory usage (#2862)
- PostgreSQL adds database auto-discovery and function-related metric collection (#2856)
- Added Kubernetes Deployment documentation for DataKit (#2617)
- Redis collector now collects `maxclients` metric for Redis old versions (#2873)
- Added protection in log collection to prevent files from being locked by DataKit indefinitely (#2874)
- Optimized eBPF collection memory usage (#2875)
- Other documentation updates (#2843)

### Breaking Changes {#cl-1.85.0-brk}

- Removed HTTP JSON body support in OpenTelemetry collection, now only supports Protobuf body for HTTP (#2869)
- Removed collector-level cluster election feature (coordinating collector behavior across DataKit instances via DataKit operator), retaining only central election functionality (#2872)

---

## 1.84.1(2025/10/29) {#cl-1.84.1}

This release is a hotfix containing the following fixes:

### Bug Fixes {#cl-1.84.1-fix}

- Fixed Redis collector `up` metric issue (#2863)
- Removed noise data on field `message` for Kubernetes objects (#2859)
- Fixed potential goroutine leak in `promv2` collector (#2864)
- Fixed wildcard path issue in container log non-mount collection (#2861)

---

## 1.84.0(2025/10/22) {#cl-1.84.0}

This release is a feature update with the following changes:

### New Features {#cl-1.84.0-new}

- Added a CRD-based approach to assist log collection in Kubernetes (#2842)
    - Optimized annotation-based log collection configuration. Updates to log collection annotations no longer require application restarts, as DataKit can now dynamically reload the latest annotation configurations.
    - For container log collection under Docker/Containerd runtime, mounting EmptyDir is no longer required.

### Bug Fixes {#cl-1.84.0-fix}

- Fixed data mapping issues in the Kingbase collector (#2848)

### Optimizations {#cl-1.84.0-opt}

- DDTrace collection now includes `apmtelemetry_route_enable` configuration to disable object collection (#2841)
- Added `tracing_metric_tag_whitelist` configuration for DDTrace/OpenTelemetry metrics, allowing users to add custom tags to generated measurement `tracing_metrics` (#2854)
- `custom_tags` for DDTrace/OpenTelemetry added support for regex (#2855)
- Improved dial-testing results under abnormal conditions for easier troubleshooting (#2844)
- Upgraded DataKit docker image to Ubuntu 22.04 (#2846)
- PostgreSQL collector now supports performance-related data collection (`postgresql_dbm_metric/postgresql_dbm_sample/postgresql_dbm_activity`) (#2847)
- Optimized logging-related code in the statsd collector to prevent interference with other critical logs (!3713)

### Breaking Changes {#cl-1.84.0-brk}

- Redis collector has been refactored with new cluster mode and master-slave mode support. **All measurement names have been renamed to `redis`**. We can switch back to old measurement naming by change `v2` to `v1` (#2732)

---

## 1.83.1(2025/09/30) {#cl-1.83.1}

This release is a hotfix containing the following updates:

### Bug Fixes {#cl-1.83.1-fix}

- Fixed default collector configuration directory issue (#2810)
- Prometheus Service Discovery now supports bearer token file configuration (#2840)
- Fixed memory leak issue caused by DDTrace service object collection (#2841)

---

## 1.83.0 (2025/09/24) {#cl-1.83.0}

This release is an iterative update with the following key changes:

### New Features {#cl-1.83.0-new}

- Adjusted the DataKit container image to support running as a [non-root user](datakit-daemonset-deploy.md#security-context) when deployed in Kubernetes (#2665)
- Added support for crontab-style scheduled tasks in probing collection (#2811)
- Added `prometheus.io/param_tags` support for KubernetesPrometheus collection (#2834)

### Bug Fixes {#cl-1.83.0-fix}

- Fixed the issue where high-order bits of `span_id` were padded with zeros during OpenTelemetry tracing propagation (#2828)
- Fixed the `log_size` collection issue for SQLServer (#2833)
- Fixed the metric set naming issue in KubernetesPrometheus (#2835)

### Improvements {#cl-1.83.0-opt}

- Optimized PostgreSQL metric collection (#2805)
- Optimized the impact of the upgrade process on the *datakit.conf* file (#2821)
- Optimized ICMP probing (#2823)
- Optimized the CPU utilization limit settings in the *datakit.conf* configuration (#2830)
- Optimized resource limit (cgroup) settings and their display effect in the monitor panel (#2827)
- Remote Job optimizations (#2824)
    - For Pods with multiple containers, DataKit will select the default container for dumping
    - Added a service name-level directory to the upload path of dump files
    - Optimized error handling for dump scripts

### Compatibility Adjustments {#cl-1.83.0-brk}

- Removed the redundant `operation` field from all Trace collectors except DDTrace (#2816)
- Due to changes in DataKit's runtime permission control, all collector configuration examples have been moved to the *conf.d/samples/* directory, and subsequent releases will no longer use subdirectories under the *conf.d/* directory. Taking the CPU collector as an example, the original configuration example, which was located at *conf.d/host/cpu.conf.sample*, has now been adjusted to *conf.d/samples/cpu.conf.sample*. However, collector configurations can still be stored in subdirectories under *conf.d*. This update only adjusts the storage location of sample files.

---

## 1.82.0 (2025/09/12) {#cl-1.82.0}

This release is an iterative update with the following key changes:

### New Features {#cl-1.82.0-new}

- Added file-based support for Prometheus Service Discovery (#2790)

### Bug Fixes {#cl-1.82.0-fix}

- Fixed an issue where event and change collection in Kubernetes terminated unexpectedly (#2806)

### Improvements {#cl-1.82.0-opt}

- Optimized eBPF collection performance in Kubernetes to reduce pressure on the Kubernetes API server (#2782/#2756)
- Enhanced download process for APM Automatic Instrumentation packages (#2785)
- Unified addition of `workload_name` field in Kubernetes objects (#2818)
- Added `remote_ip` field to trace/metric collection for OpenTelemetry/DDTrace (#2819)
- Adjusted DataKit HTTP API rate limiting defaults from 20 to 100 requests/sec, with added `ttl` and `burst` configurations (#2817)
- Improved vSphere data collection (#2754)
- Optimized ICMP probing logic (#2789)

---

## 1.81.1 (2025/09/05) {#cl-1.81.1}

This release is a hotfix update, containing the following changes:

### Bug Fixes {#cl-1.81.1-fix}

- Fixed an issue where URL configuration in Prometheus Service Discovery did not take effect (#2810)
- Disabled DDTrace/OpenTelemetry metric collection by default. In the `tracing_metrics` measurement, tags `resource` and `operation` are now excluded by default (#2809)
- Forcefully converted OpenTelemetry `http_status_code` to string type (#2807)
    - During the version change process of the OpenTelemetry V1 SDK, the data type of `http-status-code` in the original data sent changed (from string to int), causing this issue. DataKit now enforces conversion of this field to string.

---

## 1.81.0(2025/08/29) {#cl-1.81.0}

This release is an iterative update with the following main changes:

### New Features {#cl-1.81.0-new}

- Added configuration file change detection collection (#2797)
- Added DDTrace/OpenTelemetry trace metrics collection (#2778)

### Bug Fixes {#cl-1.81.0-fix}

- Fixed logfwd multi-line collection failure issue (#2793)
- DataKit Linux installation script no longer depends on */tmp* temporary directory (#2798)
- When process object `cmdline` is empty, it defaults to filling with process name (#2801)
- Kubernetes Pod/Container objects will actively collect the `source_code` field from annotations (#2803)
- Fix eBPF trace uploading bug (#2792)

### Optimizations {#cl-1.81.0-opt}

- Removed `trace_id/span_id/parent_id` fields from message during DDTrace collection (#2764)
- Added `cmdline` tag to host process metrics (#2796)

### Compatibility Adjustments {#cl-1.81.0-brk}

- Prometheus Exporter related collections now defaults to using the timestamp (in ms) from the payload as the data point timestamp (#2788)

---

## 1.80.1(2025/08/18) {#cl-1.80.1}

This release is a hotfix containing the following fixes:

### Bug Fixes {#cl-1.80.1-fix}

- Fixed spelling error in OpenTelemetry field configuration (#2786)
- Fixed issue where profiling upload incorrectly added a sinker flag (#2786)
    - This issue would cause data loss on newer DataWay versions (>=1.8.0) as the requests would be processed as sharded requests

---

## 1.80.0(2025/08/13) {#cl-1.80.0}

This release is an iterative update with the following main changes:

### New Features {#cl-1.80.0-new}

- Prometheus Service Discovery collector now supports Consul (#2776)
- Dialtesting collector now supports simple template functions in task definitions (#2771)
- Kubernetes container metric/object collection now supports adjustable collection frequency (#2740)
- Socket logging collection now supports character encoding and color character processing (#2739)
- Added support for setting UDS (Unix Domain Socket) file path via environment variables during host installation (#2780)
- OpenTelemetry now includes a collection flag (requires manual activation) to extract all attributes (#2779)

### Bug Fixes {#cl-1.80.0-fix}

- Fixed OpenTelemetry `base_service` field setting (#2763)
- Fixed collector issues caused by multiple directory mounts in container logging collection (#2773)

### Optimizations {#cl-1.80.0-opt}

- Adjusted DNS-related tag field names in eBPF (#2781)
- Other optimizations (#2774/#2783)

---

## 1.79.0(2025/07/31) {#cl-1.79.0}

This release is an iterative update with the following main changes:

### New Features {#cl-1.79.0-new}

- Added Prometheus Service Discovery collector (#2698)

### Bug Fixes {#cl-1.79.0-fix}

- Fixed issue where local Pipeline might not take effect (#2721)
- Fixed missing host information for some features when DataKit is deployed in Kubernetes (#2775)
- Fixed potential issue where default collectors might not work (#2772)
- Fixed disk overall usage calculation in host object metrics (#2768)

---

## 1.78.0(2025/07/23) {#cl-1.78.0}

This release is an iterative update with the following main changes:

### New Features {#cl-1.78.0-new}

- Network dial-testing now supports Windows platform (#2755)
- Added SQLServer database object collection (#2728)
- DataKit now supports automatic timestamp correction for data points. For data with time differences exceeding 2 hours, timestamps will be automatically corrected to current time (#2753)
    - Time differences within 2 hours won't be adjusted, but this correction feature can be disabled
    - When a data point's timestamp is corrected, an additional field (`__orig_time`) will be added to record the original timestamp
    - Before uploading data packets, expiration checks will be performed (default expiration time is set to 12h and can be adjusted) to prevent historical data in WAL disk cache from affecting storage performance

### Bug Fixes {#cl-1.78.0-fix}

- Fixed installation failure caused by network unavailability during offline installation (#2757)
- Fixed collection issues caused by service changes during KubernetesPrometheus collection (#2765)

### Optimizations {#cl-1.78.0-opt}

- Improved database collection connection pool settings (#2758/#2767)
- Enhanced offline installation process (#2762)
- Other documentation improvements (!3616)

---

## 1.77.1(2025/07/16) {#cl-1.77.1}

This release is a hotfix containing the following fixes:

### Bug Fixes {#cl-1.77.1-fix}

- Fixed Kubernetes event collection timestamp field issue (#2752)
- Kubernetes change events now allow adding associated resource labels as tags (#2750)
- DCA image release now includes `latest` tag (#2748)
- Added naming for service ports in DataKit yaml (#2747)
- Fixed Oracle collection issue with `oracle_process` field (#2746)
- Fixed EBS/CSI disk collection failure (#2644)

---

## 1.77.0(2025/07/09) {#cl-1.77.0}

This release is an iterative update with the following main changes:

### New Features {#cl-1.77.0-new}

- Added multilingual support to DCA UI (#2724)
- Added Oracle database object collection (#2728)
- Add collector for Dameng database (#2708)

### Bug Fixes {#cl-1.77.0-fix}

- Fixed Zipkin Trace ID high-bit zero-padding issue (#2741)
- Fixed Pipeline array index out-of-bounds issue (#2743)

### Optimizations {#cl-1.77.0-opt}

- Pipeline added new function `strlen()` (#2743)
- OpenTelemetry gRPC now supports body size adjustment, default size changed from 10MiB to 16MiB (#2738)
- Kubernetes object changes improvements (#2723)
- Database metrics now uniformly include `server` tag for correlation with corresponding objects (#2730)
- Optimized eBPF network collection fields (#2737)
- Other optimizations (#2735)

---

## 1.76.1(2025/07/01) {#cl-1.76.1}

This release is a hotfix containing the following fixes:

### Bug Fixes {#cl-1.76.1-fix}

- OpenTelemetry collector:
    - Fixed the issue where custom tags could not be extracted, introduced in 1.76.0 (#2733)
    - By default, redundant fields in the `message` field are now discarded, keeping only the converted `trace_id` field in attributes

- Oracle collector:
    - Fixed the inability to disable specific metrics, introduced in 1.74.0 (#2729)
    - Fixed SQL caching issues

- Fixed crash issue in SQLServer Collector caused by `interval` configuration

---

## 1.76.0(2025/06/25) {#cl-1.76.0}

This release is an iterative update with the following main changes:

### New Features {#cl-1.76.0-new}

- Added support for specifying direct indexes in log collection (#2687)
- Added PostgreSQL object collection (#2719)
- Added Kingbase database collector (#2648)

### Bug Fixes {#cl-1.76.0-fix}

- Fixed Prometheus Export metrics collection time display issue (!3574)
- Fixed high CPU consumption issue in OpenTelemetry collection (#2726)
- Fixed DataKit service initialization issue (#2727)

### Optimizations {#cl-1.76.0-opt}

- Added support for ignoring APM auto-injection for target processes or containers via additional environment variables (#2722)

---

## 1.75.1(2025/06/18) {#cl-1.75.1}

This release is a hotfix containing the following updates:

### Bug Fixes {#cl-1.75.1-fix}

- Fixed log collection path configuration issue on Windows (#2718)
- Fixed OpenTelemetry metrics collection issue (#2720)
- Fixed Jenkins CI collection issue and added GitLab Pipeline queue metrics collection (#2725)
- Fixed high disk IO issue caused by WAL implementation (#2717)

---

## 1.75.0 (2025/06/11) {#cl-1.75.0}

This is an iterative release with the following key updates:

### New Features {#cl-1.75.0-new}

- Added [time calibration function](datakit-conf.md#ntp) for data collection, where the collection time is based on DataWay time (#2664).
- Added `multipart/form-data` on HTTP dial-testing body (#2630).
- Added election feature to the dial-testing collector (#2649).

### Issue Fixes {#cl-1.75.0-fix}

- Fixed an issue where the SNMP collector could not exit normally in certain scenarios (#2705).

### Function Optimizations {#cl-1.75.0-opt}

- Adjusted Kubernetes event change fields (#2716).
- Enhanced MySQL object collection (#2709).
- Enabled the statsd collector by default and optimized the Helm installation package (#2706).

---

## 1.74.2(2025/06/04) {#cl-1.74.2}

This release is a hotfix, with the following updates:

### Bug Fixes {#cl-1.74.2-fix}

- Fixed global tags missing on Kubernetes pod count metric (#2715)

---

## 1.74.1(2025/06/03) {#cl-1.74.1}

This release is a hotfix, with the following updates:

### Bug Fixes {#cl-1.74.1-fix}

- Fixed duplicated ClusterRole definition in Helm package (#2711)
- Add `.Values.datakit.cache.mountPath` to set cache mount path(default */root/datakit_cache*) (#2707)

---

## 1.74.0 (2025/05/28) {#cl-1.74.0}

This is an iterative release with the following key updates:

### New Features {#cl-1.74.0-new}

- Added PHP-FPM collector (#2608).
- Added object collection for MySQL (#2679).

### Issue Fixes {#cl-1.74.0-fix}

- Fixed incomplete collection on DDTrace resource (#2600).
- Fixed election not working for Kafka/Jenkins/Jolokia collectors (#2688).
- Fixed bug introduced in v1.73 that force-modified existing resource limits during install/upgrade (#2695).
- Fixed the missing `cluster` tag in Kubernetes object counting and object changes (#2696).
- Fixed data record/playback not working (#2699).
- Fixed bug on KubernetesPrometheus *up* metrics when endpoints are unavailable (#2704).
- Enabled support for `SHA224/SHA256/SHA384/SHA512` in SNMP (#2697).

### Function Optimizations {#cl-1.74.0-opt}

- DDTrace added `out_host` field.
- Added a unified HTTP header `Referer: DataKit` to DataKit requests to DataWay APIs (#2703).
- Added new fields `age/capacity_storage/access_modes/requests_storage` for Kubernetes PV/PVC objects (#2667).
- Optimized collection of container CPU/memory limit metrics in pure container environments (#2669).
- Improved handling of large logs for OpenTelemetry logging collection (#2671).
- Optimized log include/exclude collection strategies (#2672/#2686).
- Optimized Helm default configuration, removed KSM, and added an `ENV_CLUSTER_NAME_K8S` configuration entry (#2683).
- Enhanced Oracle metric collection by adding metrics related to locked-sessions and waiting-events, and refactored Oracle dashboard (#2684).
- Added custom timeout configuration for the dialtesting collector (#2693).
- Other updates (#2702):
    - Added best practices documentation for APM sampling (#2673).
    - Updated a batch of dashboards (!3513/!3498/!3494).


---

## 1.73.0 (2025/05/14) {#cl-1.73.0}

This release is an iterative release, and the main updates are as follows:

### New Features {#cl-1.73.0-new}

- Added `/v1/ntp` HTTP API, which is mainly used to verify the point timestamps on RUM data (#2666).

### Issue Fixes {#cl-1.73.0-fix}

- Fix the HTTP header `User-Agent` of DataKit itself for HTTP dialtesting (#2662).
- Fix APM automatic injection for Java subprocess (#2645).
- Fix container logs cannot be collected in the host installation mode introduced in version 1.72.0 (#2650).
- Fix ineffective DDTrace sampling introduced introduced in version 1.72.0 (#2670).

### Function Optimizations {#cl-1.73.0-opt}

- Adjust the change event fields for Kubernetes objects (#2647).
- Add the `mount_point` field in the Windows disk collector (#2652).
- Extract the database-related meta information to the first-level fields in the DDTrace/OpenTelemetry APM collector (#2635).
- The KV mechanism issued by the center adds support for Kubernetes Pod logs (configure KV in the annotation) and metric collection (configure KV in the KubernetesPrometheus collector conf) (#2635).
- Other adjustments (#2663/#2651/#2646/#2627/#2624/#2564/#2598/#2422).

---


## 1.72.0 (2025/04/23) {#cl-1.72.0}

This release is an iterative update, with the following key changes:

### New Features {#cl-1.72.0-new}

- Added the Windows Remote collector, which supports remote collection of basic information from Windows hosts via SNMP/WMI (#2591).
- Added collection for major Kubernetes object changes (#2514).
- Added a RUM environment variable API to the DataKit HTTP API (#2622).

### Bug Fixes {#cl-1.72.0-fix}

- Fixed an issue where the `LoggingSourceMultilineMap` configuration was not taking effect (#2625).

### Function Optimizations {#cl-1.72.0-opt}

- In major database collectors, custom metric collection now supports setting independent collection intervals (#2604).
- In log collection, the default log level has been changed from `unknown` to `info` (#2628).
- Add environment to disable host cloud-meta sync (#2631)
- Other adjustments (#2564/#2603).

---

## 1.71.0 (Thu Apr 10 CST 2025) {#cl-1.71.0}

This release is an iterative release, with the following main updates:

### New Features {#cl-1.71.0-new}

- Pyroscope added support for Rust (#2602).

### Bug Fixes {#cl-1.71.0-fix}

- Fixed the issue that monitor may crash in some cases (#2610).
- Fixed the issue of APM automatic instrumentation failure (#2607).
- In the log collection of some collectors, the automatic segmentation of the log length was supplemented to avoid the loss of long logs (#2613).
- Fixed the issue that the custom tags of the dial test collector cannot be reported (#2616).

### Function Optimization {#cl-1.71.0-opt}

- Added X-Pkg-ID to the HTTP header for data packet tracking (#2587).
- Added the `source_host/source_component` fields to the data collected from Kubernetes events (#2606).
- In the DDTrace resource catalog collection, the user-defined tags were promoted to first-level fields to enable sinking (#2609).
- Optimized the DDTrace sampling strategy. For traces with sampler-keep, DataKit will no longer sample but directly retain them (#2614).
- The WAL disk cache allows some data categories not to discard data when the disk is full (#2620).
- Added global tags to Profile and RUM session replay data to enable sinking (#2621).
- The eBPF collection added more Kubernetes labels, such as `cronjob/daemonset/statefulset`, etc. (#2571).
- Other optimizations (#2615).

---

## 1.70.0 (March 26, 2025) {#cl-1.70.0}

This release is an iterative release, with the following main updates:

### New Features {#cl-1.70.0-new}

- KubernetesPrometheus added the up metric (#2577).

### Bug Fixes {#cl-1.70.0-fix}

- Fixed the issue that the disable of Pod stdout log collection is ineffective in some cases (#2570).
- Optimized the handling of extremely long multi-line logs (exceeding the maximum allowed HTTP Post length) (#2572).
- Fixed the cross-origin issue when OpenTelemetry receives the trace data pushed by the front end (#2592).
- Fixed the issue of APM auto-injection failure (#2594).
- Fixed the issue that the disk collector fails to obtain the disk usage (#2597).
- Fixed the issue of the Zipkin collector handling `application/json; charset=utf-8` (#2599).
- Fixed memory leak in lsblk collector (!3458)

### Function Optimization {#cl-1.70.0-opt}

- The SQLServer collector added support for the 2008 version (#2584).
- The database collectors (MySQL/Oracle/PostgreSQL/SQLServer) added a metric disable feature (some metrics are not collected to relieve the pressure on the database caused by the collection itself). At the same time, metrics are recorded were made for the SQL execution during the collection process (#2579).
- User-defined tags were added to the custom objects collected by DDTrace (#2593).
- The NFS collector added read and write latency metrics (#2601).

---

## 1.69.1 (March 18, 2025) {#cl-1.69.1}

This release is a hotfix, with the following updates:

### Bug Fixes {#cl-1.69.1 - fix}

- Fixed the issue of incorrect CPU collection for Docker containers (#2589).
- Fixed the memory leak problem caused by the script execution of the dial-testing collector (#2588).
- Optimized the error messages of the multi-step dial test (#2567).
- Other documentation update (#2590)

---

## 1.69.0 (March 12, 2025) {#cl-1.69.0}

This release is an iterative release, with the following updates:

### New Features {#cl-1.69.0-new}

- APM auto instructions adds support for injecting statsd (#2573).
- Pipeline adds support for key event data (#2585).

### Bug Fixes {#cl-1.69.0-fix}

- Fixed the issue that `host_ip` cannot be obtained after the host restarts (#2543).

### Function Optimization {#cl-1.69.0-opt}

- Optimized the process collector and added several process related metrics (#2366).
- Optimized the processing of the trace-id field in DDTrace (#2569).
- Added the `base_service` field in OpenTelemetry collection (#2575).
- Adjusted the default settings of WAL. The number of workers is defaulted to the CPU-limit cores * 8, and the number of workers and the disk cache size can be specified during the installation/upgrade stage (#2582).
- Removed the pid detection when DataKit runs in the container environment (#2586).

### Compatibility Adjustments {#cl-1.69.0-brk}

- Optimized the disk collector to ignore some file system types and mount points (#2566).

    Adjusted the disk metric collection and updated the disk list collection in the host object. The main differences are as follows:

    1. Added the mount point ignore option: This adjustment is mainly to optimize the process of DataKit obtaining the disk list in Kubernetes, filtering out some unnecessary mount points, such as the ConfigMap configuration mount (`/usr/local/datakit/.*`) and the mount caused by Pod log collection (`/run/containerd/.*`); meanwhile, it avoids the addition of invalid time series(these new time series are mainly caused by different mount points).
    1. Added the file system ignore option: Some file systems that are not necessary to collect, such as `tmpfs/autofs/devpts/overlay/proc/squashfs`, etc., are default ignored.
    1. In the host object collection, the same default ignore strategy as the disk metric collection is adopted.

    After such adjustments, the number of time series can be greatly reduced. Meanwhile, when we configure monitoring, it is easier to understand and avoid the trouble caused by numerous mount points.

---

## 1.68.1 (February 28, 2025) {#cl-1.68.1}

This release is a hotfix, the content is as follows:

### Bug Fixes {#cl-1.68.1-fix}

- Fixed the memory consumption problem of OpenTelemetry metric collection (#2568).
- Fixed the crash problem caused by eBPF parsing the PostgreSQL protocol (!3420).

---

## 1.68.0 (February 27, 2025) {#cl-1.68.0}

This release is an iterative release, with the following updates:

### New Features {#cl-1.68.0-new}

- Added the multi-step dial-test function (#2482).

### Bug Fixes {#cl-1.68.0-fix}

- Fixed the problem of clearing the multi-line cache in log collection (!3419).
- Fixed the default configuration problem of xfsquota (!3419).

### Function Optimization {#cl-1.68.0-opt}

- The Zabbix Exporter collector added compatibility with lower versions (v4.2+) (#2555).
- The `setopt()` function is provided to customize the processing of log levels when Pipeline processes logs (#2545).
- When the OpenTelemetry collector collects histogram metrics, it is defaulted to convert them into Prometheus style histograms (#2556).
- Adjusted the CPU-limit method when installing DataKit on the host. The newly installed DataKit defaults to using the limit mechanism based on the number of CPU cores (#2557).
- The Proxy collector added the source IP whitelist mechanism (#2558).
- The collection of Kubernetes container and Pod metrics allows for targeted collection by namespace/image, etc. (#2562).
- The memory/CPU completion of Kubernetes containers and Pods is collected based on the percentage of Limit and Request (#2563).
- AWS cloud synchronization added IPv6 support (#2559).
- Other problem fixes (!3418/!3416).

### Compatibility Adjustments {#cl-1.68.0-brk}

- When collecting OpenTelemetry metrics, the name of the measurement was adjusted. The original `otel-service` was changed to `otel_service` (!3412).

---

## 1.67.0 (February 12, 2025) {#cl-1.67.0}

This release is an iterative release, with the following updates:

### New Features {#cl-1.67.0-new}

- KubernetesPrometheus supports adding HTTP header settings during collection and, incidentally, supports configuring the bearer token in string form (#2554).
- Added the xfsquota collector (#2550).
- AWS cloud synchronization added IMDSv2 support (#2539).
- Added the Pyroscope collector for collecting Java/Golang/Python Profiling data based on Pyroscope (#2496).

### Bug Fixes {#cl-1.67.0-fix}
### Function Optimization {#cl-1.67.0-opt}

- Improved the documentation related to DCA configuration (#2553).
- OpenTelemetry collection supports extracting the event field as a first-level field (#2551).
- Improved the DDTrace Golang documentation and added instructions for compile time instrumentation (#2549).

---

## 1.66.2(2025/01/17) {#cl-1.66.2}

This release is a hotfix update, with the following enhancements and fixes:

### Bug Fixes {#cl-1.66.2-fix}

- Fixed Pipeline debug API compatible issue (!3392)
- Fixed UDS listen bug (#25344)
- Added `linux/arm64` support for UOS images (#2529)
- Fixed prom v2 tag precedence bug (#2546) and Bearer Token bug (#2547)

---

## 1.66.1 (2025/01/10) {#cl-1.66.1}

This release is a hotfix update, with the following enhancements and fixes:

### Bug Fixes {#cl-1.66.1-fix}

- Fixed the timestamp precision issue in the prom v2 collector (#2540).
- Resolved the conflict between the PostgreSQL `index` tag and DQL keywords (#2537).
- Fixed the missing `service_instance` field in SkyWalking collection (#2542).
- Removed unnecessary configuration fields in OpenTelemetry and fixed the missing `unit` tags for some metrics (#2541).

---

## 1.66.0 (2025/01/08) {#cl-1.66.0}

This release is an iterative release. The main updates are as follows:

### New Features {#cl-1.66.0-new}

- Added KV mechanism to support pulling updates for collector configurations (#2449)
- Added AWS/Huawei Cloud object storage support for remote job (#2475)
- Added new [NFS collector](../integrations/nfs.md) (#2499)
- The test data for the Pipeline debugging API supports more HTTP `Content-Type` (#2526)
- Added Docker container support for APM Automatic Instrumentation (#2480)

### Bug Fixes {#cl-1.66.0-fix}

- Fixed the issue where the OpenTelemetry collector could not handle micrometer data (#2495)

### Optimizations {#cl-1.66.0-opt}

- Optimized disk metric collection and disk collection in host objects (#2523)
- Optimized Redis slow log collection, adding client information to the slow log. Meanwhile, slow log provides some support for low-version (<4.0) Redis (such as Codis) (#2525)
- Adjusted the error-retry mechanism of the KubernetesPrometheus collector during metric collection. When the target service is temporarily offline, it will no longer be removed from collection (#2530)
- Optimized the default configuration of the PostgreSQL collector (#2532)
- Added a configuration entry for trimming metric names for Prometheus metrics collected by KubernetesPrometheus (#2533)
- DDTrace/OpenTelemetry collectors now support actively extracting the `pod_namespace` tag (#2534)
- Enhanced the log collection scan mechanism by mandating a 1-minute scan interval to prevent log file missing in extreme scenarios (#2536).

:material-bullhorn-outline: DDTrace is a tracing project initiated and open-sourced by Datadog. Copyright belongs to Datadog and other contributors. <<<custom_key.brand_name>>> supports DDTrace data ingestion. Use of DDTrace is subject to the applicable project's open-source license.
