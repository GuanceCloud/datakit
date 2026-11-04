---
title: 'AWS Firehose HTTP Endpoint'
summary: '通过 AWS Firehose HTTP Endpoint 接入日志，并按需拆分记录内的多行日志'
tagsGroup: '云技术'
tags:
  - 'AWS'
  - '日志'
__int_icon: 'icon/logstreaming'
---

本文介绍 AWS Firehose 向<<<custom_key.brand_name>>>云端接口发送日志的配置。需要将一条 Firehose record 中的多行事件分别作为日志处理时，可通过 common attribute 启用换行拆分。

## 接入地址 {#stream}

在 Firehose 的 HTTP endpoint 目标中填写所在站点或私有部署提供的接收地址，使用工作空间 token：

```text
https://<endpoint-host>/v1/input/firehose?token=<workspace-token>&category=logging
```

`category` 默认是 `logging`。AWS Firehose 的 HTTP endpoint 目标要求 HTTPS 和端口 443。

| 接收端 | 接口路径 | 记录内换行拆分 |
| --- | --- | --- |
| 云端接收接口 | `/v1/input/firehose?token=<workspace-token>&category=logging` | 支持本页的 `firehose_split`，启用前需部署支持该参数的日志处理服务 |
| DataKit Logstreaming | `/v1/write/logstreaming?type=firehose` | 一条 record 对应一条日志，不支持本页的拆分参数 |

DataKit 的配置见 [Logstreaming](logstreaming.md#firehose)。下文的参数和响应约定针对云端接口。

## 配置 common attributes {#common-attributes}

在 Firehose HTTP endpoint 目标的 common attributes 中添加：

| 属性名 | 示例值 | 作用 |
| --- | --- | --- |
| `source` | `cloudtrail` | 日志来源，用于匹配 Pipeline |
| `service` | `audit` | 服务标签 |
| `firehose_split` | `newline` | 可选，按真实换行拆分每条 record |

Firehose 将这些属性放入请求头，例如：

```http
X-Amz-Firehose-Common-Attributes: {"commonAttributes":{"source":"cloudtrail","service":"audit","firehose_split":"newline"}}
```

`firehose_split` 是 common attribute，不是 URL 参数，也不应放进业务日志 JSON。未配置、空值或不支持的值均保持一条 record 对应一条日志；不支持的值会记录配置告警。

换行拆分和本页的同步错误响应约定尚需配套服务端发布。启用前请确认接收服务和所有消费 Firehose 日志的 `kodox` 节点已支持该约定。私有部署应先升级这些服务，再设置 `newline`；旧节点不会拆分记录，并会将该属性作为普通日志标签。

## 拆分规则与示例 {#newline-split}

请求体使用 Firehose JSON 格式，`records[].data` 为记录字节的 Base64 编码。启用 HTTP gzip 压缩时先解压请求体，再解析 JSON、解码 Base64，最后拆分记录。

设置 `firehose_split=newline` 后：

- 按每条 record 内真实的 LF 或 CRLF 拆分，保留记录及行的顺序。
- 忽略分隔产生的空行，保留非空行的前后空格；JSON 字符串中的转义 `\n` 不作为分隔符。
- 每行继承请求的时间、`source`、`request_id`、`arn`、协议版本及普通 common attributes；控制属性 `firehose_split` 不作为日志标签保存。
- 不展开 JSON 数组或 CloudWatch `logEvents` 数组，也不自动提取每行 JSON 的业务字段；字段提取仍由 Pipeline 完成。

例如，以下请求的一条 record 包含两行 JSON：

```json
{
  "requestId": "ed46c141-8086-455a-85bc-6644837c7875",
  "timestamp": 1677654321000,
  "records": [
    {
      "data": "eyJldmVudElEIjoib25lIn0KeyJldmVudElEIjoidHdvIn0K"
    }
  ]
}
```

解码后的内容为：

```text
{"eventID":"one"}
{"eventID":"two"}
```

默认生成一条包含上述两行的日志；开启拆分后生成两条日志，可分别进入 Pipeline 提取 `eventID`。拆分会增加日志条数及后续处理量。

## HTTP 响应与重试 {#response}

| 处理结果 | HTTP 状态 |
| --- | --- |
| 正常接收并成功入队 | `200` |
| 同步发现无效 token、权限、参数或请求大小等发送方问题 | 对应的 `4xx`，如 `400`、`403` |
| 接收服务或内部依赖故障、入队失败 | 对应的 `5xx`，如 `500`、`503` |

响应为 Firehose 协议 JSON，包含 `requestId` 和毫秒时间戳 `timestamp`，失败时还包含 `errorMessage`。`200` 表示请求已接收并入队，不代表日志已解析或落库；后续格式、Pipeline 或存储失败不会改变已返回的响应。

AWS Firehose 将除 `200`、`413` 外的响应视为可重试错误，包括其他 `4xx`。`413` 属于永久失败，且该批次不会进入配置的错误桶。重试可能造成重复投递，不应将成功响应理解为全链路去重保证。协议细节见 [AWS 请求与响应规范](https://docs.aws.amazon.com/firehose/latest/dev/httpdeliveryrequestresponse.html){:target="_blank"}。
