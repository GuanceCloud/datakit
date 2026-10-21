---
title     : 'vSphere'
summary   : '采集 vSphere 的指标数据'
tagsGroup: '基础设施'
tags:
  - '操作系统'
  - '基础设施'
  - '指标'
  - '日志'
__int_icon      : 'icon/vsphere'
dashboard :
  - desc  : 'vSphere'
    path  : 'dashboard/zh/vsphere'
monitor   :
  - desc  : '暂无'
    path  : '-'
---

<!-- markdownlint-disable MD025 -->
# vSphere
<!-- markdownlint-enable MD025 -->

---

{{.AvailableArchs}}

---

本采集器采集 vSphere 集群的资源使用指标，包括 CPU、内存和网络等资源，并把这些数据上报到<<<custom_key.brand_name>>>。

## 配置 {#config}

### 前置条件 {#requirements}

- 创建用户

在 vCenter 的管理界面中创建一个用户 `datakit`，并赋予 `read-only` 权限，并应用到需要监控的资源上。如果需要监控所有子对象，可以勾选 `Propagate to children` 选项。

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

## 指标 {#metric}

以下所有数据采集，默认会追加名为 `host` 的全局 tag（tag 值为 DataKit 所在主机名），也可以在配置中通过 `[inputs.{{.InputName}}.tags]` 指定其它标签：

``` toml
 [inputs.{{.InputName}}.tags]
  # some_tag = "some_value"
  # more_tag = "some_other_value"
  # ...
```

<!-- markdownlint-disable MD046 -->
???+ note

    下面的指标并非全部被采集到，具体可参阅[数据集合级别](https://techdocs.broadcom.com/us/en/vmware-cis/vsphere/vsphere/9-0/vsphere-monitoring-and-performance/monitoring-inventory-objects/data-collection-levels.html){:target="_blank"}中的说明。

<!-- markdownlint-enable MD046 -->
{{ range $i, $m := .Measurements }}

{{if eq $m.Type "metric"}}

### `{{$m.Name}}`

{{$m.Desc}}

{{$m.MarkdownTable}}
{{end}}

{{ end }}

<!-- markdownlint-disable MD024 -->
## 对象 {#object}

{{ range $i, $o := .Measurements }}

{{if eq $o.Type "object"}}

### `{{$o.Name}}`

{{$o.Desc}}

{{$o.MarkdownTable}}
{{end}}

{{ end }}

<!-- markdownlint-enable MD024 -->
## 日志 {#logging}

{{ range $i, $l := .Measurements }}

{{if eq $l.Type "logging"}}

### `{{$l.Name}}`

{{$l.Desc}}

{{$l.MarkdownTable}}
{{end}}

{{ end }}
