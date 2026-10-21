---
title     : 'OpenTelemetry 扩展更新历史'
summary   : 'OpenTelemetry Java 扩展版本的功能更新和问题修复'
__int_icon: 'icon/opentelemetry'
tags      :
  - 'OTEL'
  - '链路追踪'
  - 'APM'
---

> *作者： 刘锐、宋龙奇*

## 简介 {#intro}

原生 OpenTelemetry agent 对部分主流框架支持有限。扩展版本增强了兼容性和关键链路追踪能力。

当前已提供如下扩展方向：

<!-- markdownlint-disable MD046 MD030 -->
<div class="grid cards" markdown>

-   :material-language-java: **Java**

    ---

    [SDK 下载 :material-download:](https://static.<<<custom_key.brand_main_domain>>>/dd-image/opentelemetry-javaagent.jar){:target="_blank"}

</div>
<!-- markdownlint-enable MD046 MD030 -->

> V1 已停止维护，当前使用 V2 稳定版本。

## 更新历史 {#changelog}

## 2.20.0-ext (2025/9/24) {#cl-2.20.0-ext}

### 新加功能 {#cl-2.20.0-ext-new}

- 合并 OpenTelemetry 2.20.0
- 与上游合并 SQL 脱敏能力

## 1.28.0-ext (2023/7/7) {#cl-1.28.0-ext}

### 新加功能 {#cl-1.28.0-ext-new}

- 合并 OpenTelemetry 最新主干版本

## 1.26.2-ext (2023/6/15) {#cl-1.26.2-ext}
当前版本 jar 下载： [v1.26.2-ext](https://static.<<<custom_key.brand_main_domain>>>/dd-image/opentelemetry-javaagent-1.26.2-ext.jar){:target="_blank"}

### 新加功能 {#cl-1.26.2-ext-new}

- 增加数据库语句脱敏能力

## 1.26.1-ext (2023/6/9) {#cl-1.26.1-ext}

### 新加功能 {#cl-1.26.1-ext-new}

- 支持非侵入式方式采集特定方法入参
- 集成阿里云 HSF 框架

## 1.26.0-ext (2023/6/1) {#cl-1.26.0-ext}

### 新加功能 {#cl-1.26.0-ext-new}

- 合并 OpenTelemetry `v1.26.0`
- 支持国产 Dameng 数据库

## 1.25.0-ext (2023/5/10) {#cl-1.25.0-ext}

### 新加功能 {#cl-1.25.0-ext-new}

- 合并 OpenTelemetry `v1.25.0`
- 支持 xxl-job 2.3
- 支持阿里巴巴 Dubbo 与 Dubbox 框架
- 增加 Thrift 支持
