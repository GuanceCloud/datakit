---
title     : 'Log Streaming'
summary   : 'Report log data via HTTP'
tagsGroup: 'Observability Tools'
tags:
  - 'LOG'
__int_icon      : 'icon/logstreaming'
dashboard :
  - desc  : 'N/A'
    path  : '-'
monitor   :
  - desc  : 'N/A'
    path  : '-'
---


{{.AvailableArchs}}

---

Start an HTTP Server, receive the log text data and report it to <<<custom_key.brand_name>>>.

HTTP URL is fixed as: `/v1/write/logstreaming`, that is, `http://Datakit_IP:PORT/v1/write/logstreaming`

Note: If DataKit is deployed in Kubernetes as a daemonset, it can be accessed as a Service at `http://datakit-service.datakit:9529`

## Configuration {#config}

### Collector Configuration {#input-config}

<!-- markdownlint-disable MD046 -->
=== "Host Installation"

    Go to the `conf.d/samples` directory under the DataKit installation directory, copy `{{.InputName}}.conf.sample` and name it `{{.InputName}}.conf`. Examples are as follows:
    
    ```toml
    {{ CodeBlock .InputSample 4 }}
    ```
    
    Once configured, [restart DataKit](../datakit/datakit-service-how-to.md#manage-service).

=== "Kubernetes"

    The collector can now be turned on by [ConfigMap Injection Collector Configuration](../datakit/datakit-daemonset-deploy.md#configmap-setting).
<!-- markdownlint-enable MD046 -->

### JSON Fields Mode {#json-as-fields}

Set `json_as_fields = true` in `[inputs.logstreaming]` to convert the JSON root object of each line for the default text type into fields. See [JSON Fields Mode](logging.md#json-as-fields) for the conversion rules. This setting does not apply to the `influxdb`, `firelens`, or `firehose` types and is not an HTTP URL parameter.

### Support Parameter {#args}

logstreaming supports adding parameters to the HTTP URL to manipulate log data. The list of parameters is as follows:

- `type`: Data format; supports `influxdb`, `firelens`, and `firehose`.
    - When `type` is `influxdb` (`/v1/write/logstreaming?type=influxdb`), the data itself is in row protocol format (default precision is `s`), and only built-in Tags will be added and nothing else will be done
    - When `type` is `firelens` (`/v1/write/logstreaming?type=firelens`), the data format should be multiple logs in JSON format
    - When `type` is `firehose` (`/v1/write/logstreaming?type=firehose`), the data format is AWS Firehose data source types.
    - When this value is empty, the data will be processed such as branching and Pipeline
- `source`: Identify the source of the data, that is, the measurement of the line protocol. Such as `nginx` or `redis` (`/v1/write/logstreaming?source=nginx`). This value is not valid when `type` is `influxdb`. Default is `default`.
- `service`: Add a service label field, such as (`/v1/write/logstreaming?service=nginx_service`). Default to `source` value.
- `pipeline`: Specify the Pipeline name required for the data, such as `nginx.p`(`/v1/write/logstreaming?pipeline=nginx.p`)
- `tags`: Add custom tags, split by `,`, such as `key1=value1` and `key2=value2`(`/v1/write/logstreaming?tags=key1=value1,key2=value2`)
- `storage_index`: Set log index name(The index name must begin with a letter and can only contain lowercase letters, numbers or the underscores character.) [:octicons-tag-24: Version-1.76.0](../datakit/changelog-2025.md#cl-1.76.0)

#### FireLens data source types {#firelens}

The `log`, `source`, and `date` fields in this type of data will be treated specially. Data example:

```json
[
  {
    "date": 1705485197.93957,
    "container_id": "xxxxxxxxxxx-xxxxxxx",
    "container_name": "nginx_demo",
    "source": "stdout",
    "log": "127.0.0.1 - - [19/Jan/2024:11:49:48 +0800] \"GET / HTTP/1.1\" 403 162 \"-\" \"curl/7.81.0\"",
    "ecs_cluster": "Cluster_demo"
  },
  {
    "date": 1705485197.943546,
    "container_id": "f68a9aeb3d64493595e89f8821fa3f86-4093234565",
    "container_name": "javatest",
    "source": "stdout",
    "log": "2024/01/19 11:49:48 [error] 1316#1316: *1 directory index of \"/var/www/html/\" is forbidden, client: 127.0.0.1, server: _, request: \"GET / HTTP/1.1\", host: \"localhost\"",
    "ecs_cluster": "Cluster_Demo"
  }
]
```

After extracting the two logs in the list, `log` will be used as the `message` field of the data, `date` will be converted to the time of the log, and `source` will be renamed to `firelens_source`.

#### AWS Firehose Data Source Type {#firehose}

Send Firehose-formatted data with `POST /v1/write/logstreaming?type=firehose`. Each `records[].data` value is the Base64 encoding of the original record bytes. For example:

```json
{
  "requestId": "ed46c141-8086-455a-85bc-6644837c7875",
  "timestamp": 1677654321000,
  "records": [
    {
      "data": "dGhpcyBpcyBsb2cgbWVzc2FnZQ=="
    },
    {
      "data": "bG9nIGRhdGEuLi4="
    }
  ]
}
```

The decoded messages are `this is log message` and `log data...`. Each record produces one log; newlines inside a record remain in `message`.

Set `source` and `service` to help select the Pipeline. Firehose common attributes are sent in the `X-Amz-Firehose-Common-Attributes` header; its `source` takes precedence over the URL parameter.

For cloud ingestion and optional newline splitting, see [AWS Firehose HTTP Endpoint](aws_firehose_http_endpoint.md#stream). That page's `/v1/input/firehose` is the cloud ingestion endpoint. Its `firehose_split=newline` common attribute does not apply to this DataKit endpoint, which does not split records based on that attribute.

### Usage {#usage}

- Fluentd uses Influxdb Output [doc](https://github.com/fangli/fluent-plugin-influxdb){:target="_blank"}
- Fluentd uses HTTP Output [doc](https://docs.fluentd.org/output/http){:target="_blank"}
- Logstash uses Influxdb Output [doc](https://www.elastic.co/guide/en/logstash/current/plugins-outputs-influxdb.html){:target="_blank"}
- Logstash uses HTTP Output [doc](https://www.elastic.co/guide/en/logstash/current/plugins-outputs-http.html){:target="_blank"}

Simply configure Output Host as a logstreaming URL (`http://Datakit_IP:PORT/v1/write/logstreaming`）and add corresponding parameters.

## Metric {#metric}

{{ range $i, $m := .Measurements }}

### `{{$m.Name}}`

{{$m.Desc}}

{{$m.MarkdownTable}}

{{ end }}
