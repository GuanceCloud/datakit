---
title     : 'Redis'
summary   : 'Collect Redis metrics and logs'
tagsGroup: 'Data Layer'
tags:
  - 'CACHING'
  - 'MIDDLEWARE'
  - 'METRICS'
  - 'LOG'
__int_icon      : 'icon/redis'
dashboard :
  - desc  : 'Redis'
    path  : 'dashboard/en/redis'
  - desc  : 'Redis-v2'
    path  : 'dashboard/en/redis-v2'
monitor:
  - desc: 'Redis'
    path: 'monitor/en/redis'
  - desc: 'Redis-v2'
    path: 'monitor/en/redis-v2'
---


{{.AvailableArchs}}

---

Redis indicator collector, which collects the following data:

- Turn on AOF data persistence and collect relevant metrics
- RDB data persistence metrics
- Slow Log monitoring metrics
- Big Key scan monitoring
- Master-slave replication
- Cluster

## Configuration {#config}

Already tested version:

- [x] 7.0.11
- [x] 6.2.12
- [x] 6.0.8
- [x] 5.0.14
- [x] 4.0.14

### Precondition {#reqirement}

- Redis version v5.0+

When collecting data under the master-slave architecture, please configure the host information of the slave node or master node for data collection, and you can get the different metric information related to the master-slave.

Create Monitor User (**optional**)

redis6.0+ goes to the `redis-cli` command line, create the user and authorize. For cluster or master-slave architecture, you need to create the user and authorize on each node.

```sql
ACL SETUSER username >password
ACL SETUSER username on +info +config|get +slowlog +latency +cluster +@connection
```

<!-- markdownlint-disable MD046 -->
???+ note "Permission Notes"

    ACL permission categories may vary slightly across different Redis versions. The above permissions are explained as follows:

    - `+info`: Get server information (`INFO` command)
    - `+config|get`: Get configuration parameters (`CONFIG GET` command)
    - `+slowlog`: Get slow log (`SLOWLOG GET` command)
    - `+latency`: Get latency statistics (`LATENCY LATEST` command)
    - `+cluster`: Get cluster information (`CLUSTER INFO`, `CLUSTER NODES`, `CLUSTER REPLICAS`/`SLAVES` commands, required for cluster mode)
    - `+@connection`: Connection management commands (`PING`, `CLIENT LIST`, `CLIENT SETNAME`, `SELECT`, etc.)
<!-- markdownlint-enable MD046 -->

- If you need to collect `hotkey/bigkey` statistics, add the following permissions on top of the base permissions above:

```sql
CONFIG SET maxmemory-policy allkeys-lfu
ACL SETUSER username +@read +@keyspace ~*
```

<!-- markdownlint-disable MD046 -->
???+ note "Permission Notes"

    ACL permission categories may vary slightly across different Redis versions. The above permissions are explained as follows:

    - `+@read`: Data read commands (`SCAN`, `TYPE`, `OBJECT`, `MEMORY`, etc.)
    - `+@keyspace`: Keyspace permissions
    - `~*`: Allow access to all keys
<!-- markdownlint-enable MD046 -->

> **Note**: For some cloud providers (such as Huawei Cloud), when Redis does not support or provide ACL functionality, read-only permissions are insufficient for DataKit collection. You need to use an account with read-write permissions.

### Collector Configuration {#input-config}

<!-- markdownlint-disable MD046 -->
=== "Host Installation"

    Go to the `conf.d/samples` directory under the DataKit installation directory, copy `{{.InputName}}.conf.sample` and name it `{{.InputName}}.conf`. Examples are as follows:
    
    ```toml
    {{ CodeBlock .InputSample 4 }}
    ```
    
    After configuration, [restart DataKit](../datakit/datakit-service-how-to.md#manage-service).

=== "Kubernetes"

    Can be turned on by [ConfigMap Injection Collector Configuration](../datakit/datakit-daemonset-deploy.md#configmap-setting) or [Config ENV_DATAKIT_INPUTS](../datakit/datakit-daemonset-deploy.md#env-setting) .

---

???+ note

    If it is Alibaba Cloud Redis and the corresponding username and PASSWORD are set, the `<PASSWORD>` should be set to `your-user:your-password`, such as `datakit:Pa55W0rd`.
<!-- markdownlint-enable MD046 -->

#### Cluster/Master-Slave Node Collection {#cluster}

The collection of Redis cluster nodes and master-slave nodes is different from standalone node configuration. Specifically, we need to configure the following two parts separately:

```toml
# cluster
[inputs.redis.cluster]
  hosts = [ "localhost:6379" ]

# master/slave
[inputs.redis.master_slave]
  hosts       = [ "localhost:26380" ] # master or/and slave ip/host
  [inputs.redis.master_slave.sentinel]
    hosts       = [ "localhost:26380" ] # sentinel ip/host
    master_name = "your-master-name"
    password    = "sentinel-requirepassword"
```

For cluster/master-slave node collection, the following principles are followed by default:

- For regular metric collection, such as `INFO/CLIENT LIST`, each collection will be performed on all master and slave nodes
- For low-frequency deep collection (such as hot/big key collection), due to its high consumption (aka performance overhead on the collection target), it can be configured to randomly select a slave node for collection (not available for cluster)

### Log Collection Configuration {#logging-config}

To collect Redis logs, you need to open the log file `redis.config` output configuration in Redis:

```toml
[inputs.redis.log]
    # Log path needs to be filled with absolute path
    files = ["/var/log/redis/*.log"]
```

<!-- markdownlint-disable MD046 -->
???+ note

    When configuring log collection, you need to install the DataKit on the same host as the Redis service, or otherwise mount the log on the DataKit machine.
    
    In K8s, Redis logs can be exposed to stdout, and DataKit can automatically find its corresponding log.
<!-- markdownlint-enable MD046 -->

## Metrics {#metric}
<!-- markdownlint-disable MD009 -->
For all of the following data collections, the global election tags will added automatically, we can add extra tags in `[inputs.{{.InputName}}.tags]` if needed:

``` toml
 [inputs.{{.InputName}}.tags]
  # some_tag = "some_value"
  # more_tag = "some_other_value"
  # ...
```

{{ range $i, $m := .Measurements }}

{{if eq $m.Type "metric"}}

### `{{$m.Name}}`

{{$m.Desc}}

{{$m.MarkdownTable}} {{end}}

{{ end }}

## Object {#object}

{{ range $i, $m := .Measurements }}

{{if eq $m.Type "object"}}

### `{{$m.Name}}`

{{$m.Desc}}

{{$m.MarkdownTable}}
{{end}}

{{ end }}

### Structure of the `message` Field {#message-struct}

The basic structure of the `message` field is as follows:

```json
{
  "setting": {
    "maxmemory": "0",
    "maxmemory-policy": "noeviction",
    "requirepass": "******"
  }
}
```

#### `setting` {#setting}

The `setting` field is sourced from `CONFIG GET *` on the current Redis node. Credential settings such as `requirepass`, `masterauth`, `tls-key-file-pass`, and `tls-client-key-file-pass` are masked as `******`.

## Logging {#logging}

<!-- markdownlint-disable MD024 -->
{{ range $i, $m := .Measurements }}

{{if eq $m.Type "logging"}}

### `{{$m.Name}}`

{{$m.Desc}}

{{$m.MarkdownTable}} {{end}}

{{ end }}
<!-- markdownlint-enable MD024 -->
### Logging Pipeline {#pipeline}

The original log is:

```log
122:M 14 May 2019 19:11:40.164 * Background saving terminated with success
```

The list of cut fields is as follows:

| Field Name  | Field Value                                 | Description                                  |
| ---         | ---                                         | ---                                          |
| `pid`       | `122`                                       | process id                                   |
| `role`      | `M`                                         | role                                         |
| `serverity` | `*`                                         | service                                      |
| `statu`     | `notice`                                    | log level                                    |
| `msg`       | `Background saving terminated with success` | log content                                  |
| `time`      | `1557861100164000000`                       | Nanosecond timestamp (as line protocol time) |
