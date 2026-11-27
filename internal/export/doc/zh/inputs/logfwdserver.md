---
title     : 'Log Forward'
summary   : '通过 sidecar 方式收集 Pod 内日志数据'
tagsGroup: '可观测工具'
tags:
  - '容器'
  - 'Kubernetes'
  - '日志'
__int_icon      : 'icon/logfwd'
dashboard :
  - desc  : '暂无'
    path  : '-'
monitor   :
  - desc  : '暂无'
    path  : '-'
---

{{.AvailableArchs}}

---

logfwdserver 会开启 websocket 功能，和 logfwd 配套使用，负责接收和处理 logfwd 发送的数据。

logfwd 的使用参见[这里](logfwd.md)。

接收端根据 logfwd 规则中的 `output_categories` 投递，字段省略时写入 `logging`。双写时，两份日志各自执行所属类别的 Pipeline 和过滤，只有 `logging` 使用 `storage_index`。

## 配置 {#config}

<!-- markdownlint-disable MD046 -->
=== "主机安装"

    进入 DataKit 安装目录下的 `conf.d/samples` 目录，复制 `{{.InputName}}.conf.sample` 并命名为 `{{.InputName}}.conf`。示例如下：
    
    ```toml
    {{ CodeBlock .InputSample 4 }}
    ```

    配置好后，[重启 DataKit](../datakit/datakit-service-how-to.md#manage-service) 即可。

=== "Kubernetes"

    目前可以通过 [ConfigMap 方式注入采集器配置](../datakit/datakit-daemonset-deploy.md#configmap-setting)来开启采集器。
<!-- markdownlint-enable MD046 -->
