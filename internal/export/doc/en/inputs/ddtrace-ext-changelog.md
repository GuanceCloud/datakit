---
skip: 'not-searchable-on-index-page'
title: 'DDTrace Extension Changelog'
---

<!-- cspell:ignore Tyrus -->

## Introduction {#intro}

This document records updates to the Java extension package used in DataKit for DDTrace Java instrumentation compatibility scenarios.
This extension is developed based on `DataDog/dd-trace-java` and follows the `Apache License 2.0`.
For legal files, checksums, and source code change details, see the <<<custom_key.brand_name>>> [Java Tracer Extension Notice](../../application-performance-monitoring/java-tracer-extension).

Use this changelog to identify the version where an extension capability first appeared, changed behavior, or was fixed. It is not a complete configuration manual. For a safe rollout:

1. Pin the exact extended-JAR version in the deployment manifest.
1. Use this log to confirm the target capability's minimum version and later behavior changes.
1. Return to the [Java extension guide](ddtrace-ext-java.md) for configuration, data-safety boundaries, and verification.
1. Complete compatibility tests in pre-production before a production upgrade.

Historical entries preserve their release-time meaning. A newer version does not necessarily retain every early experimental behavior.

<!-- markdownlint-disable MD046 MD030 -->
<div class="grid cards" markdown>

-   :material-language-java: **Java**

    ---

    [SDK :material-download:](https://static.<<<custom_key.brand_main_domain>>>/dd-image/dd-java-agent.jar){:target="_blank"}

</div>
<!-- markdownlint-enable MD046 MD030 -->

## Changelog {#changelog}

## v1.68.2-ext (2026/11/3) {#cl-1.68.2-ext}

### Update {#cl-1.68.2-ext-update}

- Enable log pattern injection by default; set `DD_LOGS_PATTERN_INJECT=false` to disable it. See [Propagation and Logs](ddtrace-ext-java.md#propagation-and-logs).
- Restore Axis, Disruptor, MQTT 5, and other instrumentation; add Moquette and Paho MQTT 3.1/3.1.1 support.

### Fix {#cl-1.68.2-ext-fix}

- Fix scope leaks in ONS, Pulsar, RocketMQ, Dubbo, Thrift, Axis, and Java-WebSocket.
- Fix MQTT 5 message property handling, Pulsar async receive behavior, and missing or incorrect Disruptor trace links.

## v1.68.1-ext (2026/10/29) {#cl-1.68.1-ext}

### New {#cl-1.68.1-ext-new}

- Add text log pattern injection for Logback, Log4j 1.x, and Log4j2 to fill missing correlation fields. It is disabled by default in this version; enable it with `DD_LOGS_PATTERN_INJECT=true`.

## v1.68.0-ext (2026/10/27) {#cl-1.68.0-ext}

### Update {#cl-1.68.0-ext-update}

- Merge DataDog `dd-trace-java` v1.68.0, including security, virtual-thread, and context propagation fixes.

## v1.66.1-ext (2026/10/15) {#cl-1.66.1-ext}

### Fix {#cl-1.66.1-ext-fix}

- Fix zero-valued `dd.trace_id` or `dd.span_id` in Logback event MDC overriding valid trace IDs, while preserving other business MDC fields and valid manually supplied IDs.
- Fix missing INSERT/UPDATE SQL spans for `executeBatch()` on Oracle PreparedStatement and CallableStatement; no additional PreparedStatement class configuration is required.
- Fix empty or missing `response_body` tags for Reactor Netty / Spring WebFlux when response-body capture is enabled, including `text/event-stream` responses within the existing size limit.

## v1.66.0-ext (2026/9/23) {#cl-1.66.0-ext}

### Update {#cl-1.66.0-ext-update}

- Merge DataDog `dd-trace-java` v1.66.0 while retaining GuanceCloud customizations.
- Set low-cardinality `http.route` and resource names on Spring Cloud Gateway entry spans from the final selected Route Path predicate.
- Adapt RocketMQ producer and consumer hooks to the new `ContextStore` API while preserving message context propagation.
- Add K6 benchmark reports for Trace, Profile, and Metrics individually and in combination; these runs used `v1.65.6-ext` and do not directly measure this release.

### Compatibility {#cl-1.66.0-ext-brk}

- Stop writing the extra `trace_128_bit_id` tag on every span. Queries and processors relying on this tag must be updated. The `dd_ext_version` tag is unchanged.

## v1.65.7-ext (2026/9/17) {#cl-1.65.7-ext}

### Update {#cl-1.65.7-ext-update}

- Add the `async_entry=true` Span Tag to identify entry spans created by asynchronous frameworks.
- Add a K6 benchmark report comparing ddtrace and SkyWalking.

## v1.65.6-ext (2026/9/14) {#cl-1.65.6-ext}

### Fix {#cl-1.65.6-ext-fix}

- Correct Netty SSE first non-empty body chunk latency and chunk-count metrics.

## v1.65.5-ext (2026/9/10) {#cl-1.65.5-ext}

### Fix {#cl-1.65.5-ext-fix}

- Fix Redis cluster spans falling back to actual node IPs when configured-hostname naming is enabled.

## v1.65.4-ext (2026/9/4) {#cl-1.65.4-ext}

### Update {#cl-1.65.4-ext-update}

- Add Tyrus 2.x WebSocket client handshake tracing.
- Fix outbound send and active close span parenting when separate WebSocket message traces are disabled.

## v1.65.3-ext (2026/8/28) {#cl-1.65.3-ext}

### Fix {#cl-1.65.3-ext-fix}

- Fix 128-bit Trace ID compatibility with the Datadog HTTP propagation format.

## v1.65.2-ext (2026/8/28) {#cl-1.65.2-ext}

### Update {#cl-1.65.2-ext-update}

- Support Spring RabbitMQ batch consumption and log correlation.
- Add optional CXF Invoker fallback tracing.

## v1.65.0-ext (2026/8/7) {#cl-1.65.0-ext}

### Update {#cl-1.65.0-ext-update}

- Merge DataDog `dd-trace-java` v1.65.0 and add GuanceCloud customizations.
- Add HTTP header/body collection, GWT RPC, JVM metrics, Netty SSE, BES, and Nacos support.

## v1.63.7-ext (2026/7/1) {#cl-1.63.7-ext}

### Update {#cl-1.63.7-ext-fix}

- Support GWT RPC request body tagging.
- Add JVM thread-state and raw GC StatsD metrics.

## v1.63.6-ext (2026/6/29) {#cl-1.63.6-ext}

### Fix {#cl-1.63.6-ext-fix}

- Fix the BES instrumentation root span loss issue.

## v1.63.5-ext (2026/6/24) {#cl-1.63.5-ext}

### Update {#cl-1.63.5-ext-fix}

- Enhance Spring RabbitMQ consumer tracing and log correlation.
- Add BES 11.0 application server instrumentation support.

## v1.63.4-ext (2026/6/10) {#cl-1.63.4-ext}

### New {#cl-1.63.4-ext-fix}

- Add Netty Client SSE response-stream spans with first-chunk latency and chunk-count metrics.

## v1.63.3-ext (2026/6/11) {#cl-1.63.3-ext}

### New {#cl-1.63.3-ext-fix}

- Add an option to derive `peer.hostname` from the Redis client connection configuration.

## v1.63.2-ext (2026/6/8) {#cl-1.63.2-ext}

### Fix {#cl-1.63.2-ext-fix}

- Fix JMXFetch parsing for Java version strings such as `17-ea`.

## v1.63.1-ext (2026/6/4) {#cl-1.63.1-ext}

### New {#cl-1.63.1-ext-fix}

- Add `DD_SERVICE_MAPPING_FILE` to load and merge service mappings from an external file.

## v1.63.0-ext (2026/6/3) {#cl-1.63.0-ext}

### New {#cl-1.63.0-ext-fix}

- Merge the latest code.


## v1.60.4-ext (2026/4/27) {#cl-1.60.4-ext}

### Fix {#cl-1.60.4-ext-fix}

- Fix Redis `service_name` display issue.


## v1.60.3-ext (2026/4/24) {#cl-1.60.3-ext}

### Update {#cl-1.60.3-ext-fix}

- Improve JDBC support for Oracle.


## v1.55.11-ext (2026/3/17) {#cl-1.55.11-ext}

### Update {#cl-1.55.11-ext-fix}

- Lower the RocketMQ instrumentation minimum version from 4.8.0 to 4.5.0.


## v1.55.10-ext (2026/2/1) {#cl-1.55.10-ext}

### New {#cl-1.55.10-ext-fix}

- Add `java-websocket` instrumentation.


## v1.55.7-ext (2025/12/30) {#cl-1.55.7-ext}

### Fix {#cl-1.55.7-ext-fix}

- Fix `Redis` command list type error.


## v1.55.6-ext (2025/12/22) {#cl-1.55.6-ext}

### Fix {#cl-1.55.6-ext-fix}

- Fix the RocketMQ scope limit issue.
- Add Response Body allowlist [configuration](ddtrace-ext-java.md#response_body).

## v1.55.5-ext (2025/12/15) {#cl-1.55.5-ext}

### Update {#cl-1.55.5-ext-update}

- Merge DataDog DDTrace v1.55.0 and update metrics, Dubbo, RocketMQ, and Kingbase support.

## v1.55.2-ext (2025/11/28) {#cl-1.55.2-ext}

### Fix {#cl-1.55.2-ext-fix}

- Fix the RocketMQ scope limit issue and merge v1.55.0.

## v1.53.7-ext (2025/11/28) {#cl-1.53.7-ext}

### Update {#cl-1.53.7-ext-fix}

- Support Apache Dubbo 3.2 streaming and `rocketmq.consume.ignore`.

## v1.53.1-ext (2025/9/24) {#cl-1.53.1-ext}

### fix {#cl-1.53.1-ext-fix}

- Merge DataDog DDTrace Tag: v1.53.0.


## v1.47.6-ext (2025/6/4) {#cl-1.47.6-ext}

### fix {#cl-1.47.6-ext-fix}

- How to enhance the methods in custom Package and Class by using [command to enable function](ddtrace-ext-java.md#package){:target="_blank"}


## v1.47.5-ext (2025/5/22) {#cl-1.47.5-ext}

### fix {#cl-1.47.5-ext-fix}

- Fix: Pulsar consumer bug.
- Fix: Resource catalog bug.

## v1.47.4-ext (2025/5/14) {#cl-1.47.4-ext}

### fix {#cl-1.47.4-ext-fix}

- Attach to trace methods

## v1.47.1-ext (2025/4/17) {#cl-1.47.1-ext}

### fix {#cl-1.47.1-ext-fix}

- Fix the problem that Dubbo Response does not take effect.
- Merge DDTrace Tag: v1.47.1.


## v1.42.8-ext {#cl-1.42.8-ext}

### fix {#cl-1.42.8-ext-fix}

- Fix Response Body: Add config"dd.trace.response.body.blacklist.urls".

## v1.42.7-ext {#cl-1.42.7-ext}

### fix {#cl-1.42.7-ext-fix}

- Fix Response Body ENV Bug
- Merge DDTrace tag v1.42.1 version.

## v1.36.1-ext {#cl-1.36.1-ext}

### fix {#cl-1.36.1-ext-fix}

- Merge DataDog Java Agent tag 1.36.0.
- Add `dd-ext-version` tag.
- Using `mybatis plus`, the SQL statements executed by the batch class are not recorded as span information.

## v1.34.2-ext {#cl-1.34.2-ext}

### fix {#cl-1.34.2-ext-fix}

- Due to excessive memory usage, it has been decided to remove the [add response body](ddtrace-ext-java.md#response_body) feature.

## v1.34.0-ext {#cl-1.34.0-ext}

### new {#cl-1.34.0-ext-fix}

- Merge DataDog v1.34.0

## v1.30.5-ext v1.30.6-ext {#cl-1.30.5-ext}

### fix {#cl-1.30.5-ext-fix}

- Fixed `trace_id` extraction problem under `W3C` protocol.
- Fix `Pulsar OOM` issue.
- `Lettuce5` obtains `peer_ip` in cluster mode.

## v1.30.4-ext (2024/4/25) {#cl-1.30.4-ext}

### fix {#cl-1.30.4-ext-fix}

- Solve the problem that the link cannot be interrupted due to continuous delivery of `Dubbo` service.
- Solve the problem of `Pulsar` not releasing memory.

## v1.30.2-ext (2024/4/3) {#cl-1.30.2-ext}

### fix {#cl-1.30.2-ext-fix}

- Redis SDK `Lettuce` supports viewing `Command` parameters.

## v1.30.1-ext (2024/2/6) {#cl-1.30.1-ext}

### new {#cl-1.30.1-ext-fix}

- Merge DDTrace tag  1.30.0.
- To add HTTP Response Body information in the trace data, [the command to enable it is](ddtrace-ext-java.md#response_body)

## v1.25.2-ext (2024/1/10) {#cl-1.25.2-ext}

### new {#cl-1.25.2-ext-fix}

- By using the environment `dd.trace.headers.enabled=true`, the `header` information can be placed in the `span` tag `servlet_request_header`.

## v1.21.1-ext (2023/11/1) {#cl-1.21.1-ext}

### fix {#cl-1.21.1-ext-fix}

- Add Apache Pulsar consumer batch instructions.

## v1.21.0-ext (2023/10/24) {#cl-1.21.0-ext}

### fix {#cl-1.21.0-ext-fix}

- Merge DDTrace tag v1.21.0.

## v1.20.3-ext (2023/10/13) {#cl-1.20.3-ext}

### add {#cl-1.20.3-ext-fix}

- Add `xxl-job` 2.2 version.

## v1.20.2-ext (2023/9/25) {#cl-1.20.2-ext}

### add {#cl-1.20.2-ext-fix}

- Add Apache Pulsar instructions.

## v1.20.1-ext (2023/9/8) {#cl-1.20.1-ext}

### fix {#cl-1.20.1-ext-fix}

- Merge DDTrace tag v1.20.1 and release new version.

## v1.17.4-ext (2023/7/27) {#cl-1.17.4-ext}

### fix {#cl-1.17.4-ext-fix}

- Fix RocketMQ send span bug.

## v1.17.2-ext v1.17.3-ext (2023/7/20) {#cl-1.17.3-ext}

### fix {#cl-1.17.3-ext-fix}

- Fix bug for Redis not has Spans.
- Delete Info logging of Dubbo.
- Add four JVM metrics: `jvm.total_thread_count`, `jvm.peak_thread_count`, `jvm.daemon_thread_count`, `jvm.gc.code_cache.used`.

## v1.17.1-ext (2023/7/11) {#cl-1.17.1-ext}

### fix {#cl-1.17.1-ext-new}

- RocketMQ returns a value when sending an asynchronous message, which can cause an NPE.
- RocketMQ will replace the message itself cache span with local cache, and users no longer need to turn off the traceContext function.

## v1.17.0-ext (2023/7/7) {#cl-1.17.0-ext}

### fix {#cl-1.17.0-ext-new}

- Merge Datadog v1.17.0.


## v1.15.4-ext (2023/6/12) {#cl-1.15.4-ext}

### new {#cl-1.15.4-ext-new}

- Merge Datadog v1.15.3 tag
- Support PowerJob.


## v1.14.0-ext (2023/5/18) {#cl-1.14.0-ext}

### fix {#cl-1.14.0-ext-new}

- Merge Datadog v1.14.0 version.
- Support `trace-128-bit-id`.


## v1.12.1-ext (2023/5/11) {#cl-1.12.1-ext}

### fix {#cl-1.12.1-ext-new}

- Supported MongoDB obfuscation.
- Supported DM8.


## v1.12.0 (2023/4/20) {#cl-1.12.0}

### fix {#cl-1.12.0-new}

- Merge ddtrace tag:1.12.0.
- Support `DangDang Dubbox`.
- Solve the confusion between jax-rs and Dubbo traces.
- Solve the problem that the order of Dubbo trace topology map is wrong bug.
- Solve the conflict between RocketMQ and customer-defined trace data bug.
- Modify RocketMQ resource name.

## v1.10.2 (2023/4/10) {#cl-1.10.2}

### fix {#cl-1.10.2-new}

- merge ddtrace tag:1.10.
- Fix Dubbo probe does not support @ DubboReference nesting.
- Fixed the issue of failed retrieval of RocketMQ link custom context.

## v1.8.0，v1.8.1，v1.8.3(2023/2/27) {#cl-1.8.0}

### new {#cl-1.8.0-new}

- merge ddtrace 1.8.0 version.
- add `Get the input parameter information of a specific function`.

## v1.4.1(2023/2/27) {#cl-1.4.1}

### new {#cl-1.4.1-new}

- Add support for Alibaba Cloud RocketMQ 4.0 series.

## v1.4.0(2023/1/12) {#cl-1.4.0}

### new {#cl-1.4.0-new}

- Merge latest ddtrace latest branch v1.4.0.

## v1.3.2(2023/1/12) {#cl-1.3.2}

### new {#cl-1.3.2-new}

- Add redis view parameter.
- Modify `dd-java-agent` default port is 9529.
- Alibaba Cloud RocketMQ bug.

## v1.3.0(2022/12/28) {#cl-1.3.0}

### new {#cl-1.3.0-new}

- Merge latest DataDog latest branch v1.3.0.
- Add log patten support.
- Add hsf framework support.
- Added axis1.4 support.
- Add support for Alibaba Cloud RocketMQ 5.0.

## v1.0.1(2022/12/23) {#cl-1.0.1}

### new {#cl-1.0.1-new}

- Merge latest DataDog latest branch v1.0.1.
- Merge attach custom content.

## v0.113.0-attach(2022/11/16) {#cl-0.113.0}

### new {#cl-0.113.0-new}

- The desensitization function adds SQL placeholder (`?`) agent support.

## 0.113.0(2022-10-25) {#cl-0.113.0}

### Function adjustment instructions {#cl-0.113.0-new}

- Based on the 0.113.0 tag, merge the previous code
- Fix thrift `TMultipexedProtocol` model support


## 0.108.1(2022-10-14) {#cl-0.118.0}

Merge DataDog v0.108.1 version, compile while retaining 0.108.1

### Description of function adjustments. {#cl-0.118.0-new}

- add thrift instrumentation（thrift version >=0.9.3）

---

## 0.108.1(2022-09-06) {#cl-0.108.1}

Merge DataDog v0.108.1 and compile it.

### 0.108.1 {#cl-0.108.1-new}

- add `xxl_job` agent ( `xxl_job` version >= 2.3.0)

---

## 0.107.0-ext((2022-08-30)) {#cl-0.107.0}

Merge DataDog 107 version, compile.

---

## 0.105.0-ext(2022-08-23) {#cl-0.105.0}

### new {#cl-0.105.0}

- add RocketMq agent, supported version(not lower than 4.8.0)。
- add Dubbo agent, supported version(not lower than2.7.0)。
- add SQL obfuscation：After opening, add the original SQL statement to the link to facilitate troubleshooting, and add configuration parameters when starting the Agent: `-Ddd.jdbc.sql.obfuscation=true`

:material-bullhorn-outline: DDTrace is a tracing project initiated and open-sourced by Datadog. Copyright belongs to Datadog and other contributors. <<<custom_key.brand_name>>> supports DDTrace data ingestion. Use of DDTrace is subject to the applicable project's open-source license.
