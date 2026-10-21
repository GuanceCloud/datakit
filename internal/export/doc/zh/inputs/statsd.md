---
title     : 'StatsD'
summary   : '收集 StatsD 上报的指标数据'
tagsGroup: '可观测工具'
tags:
  - '指标'
  - '日志'
__int_icon      : 'icon/statsd'
dashboard :
  - desc  : '暂无'
    path  : '-'
monitor   :
  - desc  : '暂无'
    path  : '-'
---

{{.AvailableArchs}}

---

DDTrace Agent 采集的指标数据会通过 StatsD 数据类型发送到 DK 的 8125 端口上。其中包括 JVM 运行时的 CPU 、内存、线程、类加载信息，也包括开启的各种采集上来的 JMX 指标， 如： Kafka、Tomcat、RabbitMQ 等。

## 配置 {#config}

### 前置条件 {#requrements}

DDTrace 以 agent 形式运行时，不需要用户特意的开通 jmx 端口，如果没有开通端口的话， agent 会随机打开一个本地端口。

DDTrace 默认会采集 JVM 信息。默认情况下会发送到 `localhost:8125`.

如果是 k8s 环境下，需要配置 StatsD host 和 port：

```shell
DD_JMXFETCH_STATSD_HOST=datakit_url
DD_JMXFETCH_STATSD_PORT=8125
```

可以使用 `dd.jmxfetch.<INTEGRATION_NAME>.enabled=true` 开启指定的采集器。

填写 `INTEGRATION_NAME` 之前可以先查看 [默认支持的三方软件](https://docs.datadoghq.com/integrations/){:target="_blank"}

比如 Tomcat 或者 Kafka：

```shell
-Ddd.jmxfetch.tomcat.enabled=true
# or
-Ddd.jmxfetch.kafka.enabled=true
```

### 采集器配置 {#input-config}

<!-- markdownlint-disable MD046 -->
=== "主机安装"

    进入 DataKit 安装目录下的 `conf.d/samples` 目录，复制 `{{.InputName}}.conf.sample` 并命名为 `{{.InputName}}.conf`。示例如下：
    
    ```toml
    {{ CodeBlock .InputSample 4 }}
    ```
    
    配置好后，重启 DataKit 即可。

=== "Kubernetes"

    目前可以通过 [ConfigMap 方式注入采集器配置](../datakit/datakit-daemonset-deploy.md#configmap-setting)来开启采集器。
<!-- markdownlint-enable MD046 -->

<!-- markdownlint-disable MD046 -->
???+ info

    如果日志出现大量 Feed: io busy，可以配置 interval = '1s'，最低 1s。
<!-- markdownlint-enable MD046 -->

### 标记数据源 {#config-mark}

如果想标记 DDTrace 采集的主机，可以使用注入 tags 的方式进行标记：

- 可以使用环境变量，即 [`DD_TAGS`](statsd.md#requrements)，例如：`DD_TAGS=source_key:tomcat,host_key:cn-shanghai-sq5ei`
- 可以使用命令行方式，即 [`dd.tags`](statsd.md#requrements)，例如：`-Ddd.tags=source_key:tomcat,host_key:cn-shanghai-sq5ei`

在上面的例子中，需要在 DataKit 配置中指定 source 的 key 是 `source_key`，host 的 key 是 `host_key`。改成其它的也可以，但必须保证 DataKit 中的配置字段名与 DDTrace 中的字段名一致。

最终的效果是：在使用 `datakit monitor` 时可以看到 `statsd/tomcat/cn-shanghai-sq5ei`，这样可以与其它两样报告给 statsd 采集器的数据源区分开来。如果没有进行以上配置，那么在 datakit monitor 上看到的是默认展示：`statsd/-/-`。

另外，有配置开关 `save_above_key` 决定是否将 `statsd_source_key` 和 `statsd_host_key` 对应的 tag 报告给中心。默认不报告(`false`)。

## 指标 {#metric}

以下所有数据采集，默认会追加名为 `host` 的全局 tag（tag 值为 DataKit 所在主机名），也可以在配置中通过 `[inputs.{{.InputName}}.tags]` 指定其它标签：

``` toml
 [inputs.{{.InputName}}.tags]
  # some_tag = "some_value"
  # more_tag = "some_other_value"
  # ...
```

{{ range $i, $m := .Measurements }}

{{if eq $m.Type "metric"}}

### `{{$m.Name}}`

{{$m.MarkdownTable}}

{{ end }}
{{ end }}

## 日志 {#logging}

statsd 会将部分 event 的数据发送过来，DataKit 目前将其以日志形式来采集。

{{ range $i, $m := .Measurements }}
{{if eq $m.Type "logging"}}

### `{{$m.Name}}`

{{$m.MarkdownTable}}

{{ end }}
{{ end }}

:material-bullhorn-outline: DDTrace 是由 Datadog 发起并开源的链路追踪项目，相关著作权归 Datadog 及其他贡献者所有。<<<custom_key.brand_name>>>支持 DDTrace 的数据上报，具体使用遵循相应项目的开源许可证。
