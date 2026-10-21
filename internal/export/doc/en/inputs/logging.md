---
title     : 'Log Collector'
summary   : 'Collect log data on the host'
tagsGroup: 'Observability Tools'
tags:
  - 'LOG'
__int_icon      : 'icon/logging'
dashboard :
  - desc  : 'Log'
    path  : '-'
monitor   :
  - desc  : 'N/A'
    path  : '-'
---

{{.AvailableArchs}}

---

This document focuses on local disk log collection and Socket log collection:

- Disk log collection: Collect data at the end of the file (similar to command line `tail -f`）
- Socket port collection: Send log to DataKit via TCP/UDP

## Configuration {#config}

### Collector Configuration {#input-config}

<!-- markdownlint-disable MD046 -->
=== "Host deployment"

    Go to the `conf.d/samples` directory under the DataKit installation directory, copy `logging.conf.sample` and name it `logging.conf`. Examples are as follows:
    
    ```toml
    {{ CodeBlock .InputSample 4 }}
    ```

    ???+ info "About `ignore_dead_log`"

       If a file is already being collected and there is no new log written within 1 hour, DataKit will stop collecting that file. During this period (1 hour), the file cannot be physically deleted. (For example, after using the `rm` command, the file is only marked for deletion and will be truly deleted after DataKit stops collecting it.)

=== "Kubernetes/Docker/Containerd"

    In Kubernetes, once the container collector (container.md) is started, the stdout/stderr logs of each container (including the container under Pod) will be crawled by default. The container logs are mainly configured in the following ways:
    
    - [Adjust container log collection via Annotation/Label](container.md#logging-with-annotation-or-label)
    - [Configure log collection based on container image](container.md#logging-with-image-config)
    - [Collect Pod internal logs in Sidecar form](logfwd.md)

=== "Windows Event"

    See [Windows Event collector](windows_event.md).

=== "TCP/UDP"

    Add configure `sockets` in *logging.conf*:

    ```toml
      sockets = [
       "tcp://0.0.0.0:9540",
       "udp://0.0.0.0:9541", # or via UDP
      ]
    ```

    Then configure your app's logging output, take log4j2 as an example:
    
    ``` xml
     <!-- The socket configuration log is transmitted to the local port 9540, the protocol defaults to TCP -->
     <Socket name="name1" host="localHost" port="9540" charset="utf8">
         <!-- Output format Sequence layout-->
         <PatternLayout pattern="%d{yyyy.MM.dd 'at' HH:mm:ss z} %-5level %class{36} %L %M - %msg%xEx%n"/>
    
         <!--Note: Do not enable serialization for transmission to the socket collector. Currently, DataKit cannot deserialize. Please use plain text for transmission-->
         <!-- <SerializedLayout/>-->
     </Socket>
    ```
    
    More: For configuration and code examples of Java Go Python mainstream logging components, see: [socket client configuration](logging_socket.md)
<!-- markdownlint-enable MD046 -->

### JSON Fields Mode {#json-as-fields}

When each log entry is a JSON object, set `json_as_fields` to `true` to convert its top-level properties directly into log fields. The option defaults to `false`.

```toml
[[inputs.logging]]
  json_as_fields = true
```

In addition to local files and TCP/UDP logs, [container log collection](container-log.md#logging-stdout), [Log Streaming](logstreaming.md#json-as-fields) for the default text type, and [logfwd](logfwd.md) support this option. `json_as_fields` is not currently supported when log collection is configured through a `ClusterLoggingConfig` CRD.

For example, given this raw log:

```json
{"message":"request completed","status":200,"success":true,"client":{"ip":"192.0.2.1"},"roles":["reader","writer"],"empty":null}
```

The converted log fields are equivalent to:

```json
{
  "message": "request completed",
  "status": 200,
  "success": true,
  "client": "{\"ip\":\"192.0.2.1\"}",
  "roles": "[\"reader\",\"writer\"]"
}
```

Strings, booleans, and numbers keep their types; objects and arrays become compact JSON strings, and `null` is ignored. Also note:

- Conversion runs after character decoding, ANSI removal, and multiline aggregation, but before Pipeline.
- Only a valid JSON root object is converted. Invalid JSON, a non-object root such as an array, or an object without usable fields remains in the original `message`. After a successful conversion, the complete raw JSON is not retained separately.
- Field names are normalized to Point rules, and each Point retains at most 1024 fields. JSON fields replace collector tags or fields with the same name and are not filtered by `field_white_list`.
- Reserved names such as `time`, `source`, `date`, and `storage_index` become `json_time`, `json_source`, `json_date`, and `json_storage_index`, respectively. A numeric suffix is appended when the target field already exists.

---

## Advanced Topics {#deepin-topics}

The following is a more in-depth introduction to log collection. If you are interested, you can take a look.

### Multiline Log Collection {#multiline}

It can be judged whether a line of logs is a new log by identifying the characteristics of the first line of multi-line logs. If this characteristic is not met, we consider that the current row log is only an append to the previous multi-row log.

For example, logs are written in the top grid in general, but some log texts are not written in the top grid, such as the call stack log when the program crashes. Then, it is a multi-line log for this log text.

In DataKit, we identify multi-line log characteristics through regular expressions. The log line on regular matching is the beginning of a new log, and all subsequent unmatched log lines are considered as appends to this new log until another new log matching regular is encountered.

In `logging.conf`, modify the following configuration:

```toml
enable_multiline = true
multiline_match = '''Fill in the specific regular expression here''' # Note that it is recommended to add three "English single quotation marks" to the regular sides here
```

Regular expression style used in log collector, see [here](https://golang.org/pkg/regexp/syntax/#hdr-Syntax){:target="_blank"}.

Assume that the original data is:

```not-set
2020-10-23 06:41:56,688 INFO demo.py 1.0
2020-10-23 06:54:20,164 ERROR /usr/local/lib/python3.6/dist-packages/flask/app.py Exception on /0 [GET]
Traceback (most recent call last):
  File "/usr/local/lib/python3.6/dist-packages/flask/app.py", line 2447, in wsgi_app
    response = self.full_dispatch_request()
ZeroDivisionError: division by zero
2020-10-23 06:41:56,688 INFO demo.py 5.0
```

`multiline_match` is configured to `^\\d{4}-\\d{2}-\\d{2}.*` (meaning to match a line header of the form `2020-10-23`)

The cut out three line protocol points are as follows (line numbers are 1/2/8 respectively). You can see that the `Traceback ...` paragraph (lines 3-6) does not form a single log, but is appended to the `message` field of the previous log (line 2).

```not-set
testing,filename=/tmp/094318188 message="2020-10-23 06:41:56,688 INFO demo.py 1.0" 1611746438938808642
testing,filename=/tmp/094318188 message="2020-10-23 06:54:20,164 ERROR /usr/local/lib/python3.6/dist-packages/flask/app.py Exception on /0 [GET]
Traceback (most recent call last):
  File \"/usr/local/lib/python3.6/dist-packages/flask/app.py\", line 2447, in wsgi_app
    response = self.full_dispatch_request()
ZeroDivisionError: division by zero
" 1611746441941718584
testing,filename=/tmp/094318188 message="2020-10-23 06:41:56,688 INFO demo.py 5.0" 1611746443938917265
```

???+ tip "Regular Expression Performance Optimization"
    - Explicitly prefix with `^` — Strictly limit matching scope and prevent unnecessary backtracking
    - Avoid appending `.*` at the end — Terminate scanning immediately after successful match to skip redundant checks
    - Keep patterns concise — Short regex demonstrates significantly better compilation speed and runtime efficiency than complex long patterns


#### Automatic Multiline Mode {#auto-multiline}

When `enable_multiline` is turned on and `multiline_match` is not configured, DataKit first uses the built-in default patterns to identify the first line of a log entry. If the built-in patterns do not match, DataKit then checks the supplementary rules configured in `auto_multiline_extra_patterns`. The old `auto_multiline_detection` option is deprecated but still compatible: setting it to `true` also enables multiline processing.

In automatic multiline mode, built-in patterns are grouped by the first character class of each line: digit, letter, and symbol. Only the matching group is checked first. Whitespace prefixes such as spaces and tabs are usually stack-trace or exception continuations, so they skip the built-in groups. If a deployment really needs to recognize whitespace-prefixed first lines, configure `auto_multiline_extra_patterns` explicitly. `auto_multiline_extra_patterns` is a separate customer-provided supplementary rule group, not mixed with the built-in rules at the same priority. It is checked only after the built-in groups do not match, or when the line starts with a space or tab. If the whole matching flow has no match, the match is considered to have failed.

Matching success and failure, subsequent operation and normal multi-line log collection are the same: if matching is successful, the existing multi-line data will be sent out and this data will be filled in; If the match fails, it will be appended to the end of the existing data.

Because there are multiple multi-row configurations for the log, their priorities are as follows:

1. If neither `enable_multiline` nor the deprecated `auto_multiline_detection = true` is configured, multiline processing is disabled.
2. If multiline processing is enabled and `multiline_match` is not empty, only this explicit rule is used.
3. If multiline processing is enabled and `multiline_match` is empty, DataKit first uses the built-in default automatic multiline patterns. If they do not match, DataKit then checks `auto_multiline_extra_patterns`.
4. For container logs, source-to-`multiline_match` mapping (`logging_source_multiline_map`) has its own source-specific rule when a matching source is found.

The built-in automatic multiline patterns mainly cover common first-line formats, including:

- RFC3339/ISO8601, `yyyy-mm-dd HH:MM:SS`, slash dates, dot dates, and compact timestamp prefixes;
- timestamps or log levels wrapped by `[]` or `()`;
- Syslog, Apache/Nginx access/error logs, Kubernetes glog/klog, Android logcat, and kernel ring buffer formats;
- logfmt/key-value formats such as `time=...`, `ts=...`, and `level=...`;
- level-first formats such as `INFO`, `ERROR`, and `WARN`;
- common component formats such as Redis, MongoDB, RabbitMQ/Erlang, Ruby logger, Gin, and MySQL/TiDB slow logs;
- JSON object/array starts, and explicit Go stack starts such as `panic:` and `fatal error:`.

The default rules are used to identify the first line of a log entry, not to parse all fields. Python/Java lines such as `Traceback`, `Exception`, and `Caused by` are usually continuations of a previous timestamped error log, so they are intentionally not treated as default first-line rules.

<!-- markdownlint-disable MD013 -->
#### Restrictions on Processing Very Long Multi-line Logs {#too-long-logs}
<!-- markdownlint-enable MD013 -->

An individual multiline log should not exceed the size of `MaxRawBodySize * 0.8` (default 819KiB) as configured in DataKit. If it exceeds this value, DataKit will concatenate the remaining logs, even if they are not valid multiline data. An example is as follows, assuming the following multiline logs:

```log
2020-10-23 06:54:20,164 ERROR /usr/local/lib/python3.6/dist-packages/flask/app.py Exception on /0 [GET]
Traceback (most recent call last):
  File "/usr/local/lib/python3.6/dist-packages/flask/app.py", line 2447, in wsgi_app
    response = self.full_dispatch_request()
      ...                                 <---- Omitting 819KiB
        File "/usr/local/lib/python3.6/dist-packages/flask/app.py", line 2447, in wsgi_app
          response = self.full_dispatch_request()
             ZeroDivisionError: division by zero
2020-10-23 06:41:56,688 INFO demo.py 5.0  <---- A new multi-line log
Traceback (most recent call last):
 ...
```

Here, because of the super-long multi-line log, the first log exceeds 819KiB DataKit ends this multi-line early, and finally gets three logs:

Number 1: 819KiB of the head

```log
2020-10-23 06:54:20,164 ERROR /usr/local/lib/python3.6/dist-packages/flask/app.py Exception on /0 [GET]
Traceback (most recent call last):
  File "/usr/local/lib/python3.6/dist-packages/flask/app.py", line 2447, in wsgi_app
    response = self.full_dispatch_request()
      ...                                 <---- Omitting 819KiB
```

Number 2: Remove the 819KiB in the header, and the rest will become a log independently

```log
        File "/usr/local/lib/python3.6/dist-packages/flask/app.py", line 2447, in wsgi_app
          response = self.full_dispatch_request()
             ZeroDivisionError: division by zero
```

Number 3: The following is a brand-new log:

```log
2020-10-23 06:41:56,688 INFO demo.py 5.0  <---- A new multi-line log
Traceback (most recent call last):
 ...
```

#### Maximum Log Single Line Length {#max-log}

Whether logs are read from files or TCP/UDP, DataKit uses approximately 819 KiB by default as the split threshold for a log entry assembled through multiline processing. When this threshold is exceeded, the entry is split into multiple log records, and each record is ingested separately instead of truncating and discarding the remaining content.

### Pipeline Configuring and Using {#pipeline}

[Pipeline](../pipeline/index.md) is used primarily to cut unstructured text data, or to extract parts of information from structured text, such as JSON.

For log data, there are two main fields to extract:

- `time`: When the log is generated, if the `time` field is not extracted or parsing this field fails, the current system time is used by default
- `status`: The level of the log, with `stauts` set to `info` by default if the `status` field is not extracted

#### Available Log Levels {#status}

Valid `status` field values are as follows (case-insensitive):

| Log Availability Level          | Abbreviation    | Studio Display value |
| ------------          | :----   | ----          |
| `alert`               | `a`     | `alert`       |
| `critical`            | `c`     | `critical`    |
| `error`               | `e`     | `error`       |
| `warning`             | `w`     | `warning`     |
| `notice`              | `n`     | `notice`      |
| `info`                | `i`     | `info`        |
| `debug/trace/verbose` | `d`     | `debug`       |
| `OK`                  | `o`/`s` | `OK`          |

Example: Assume the text data is as follows:

```not-set
12115:M 08 Jan 17:45:41.572 # Server started, Redis version 3.0.6
```

Pipeline script:

```python
add_pattern("date2", "%{MONTHDAY} %{MONTH} %{YEAR}?%{TIME}")
grok(_, "%{INT:pid}:%{WORD:role} %{date2:time} %{NOTSPACE:serverity} %{GREEDYDATA:msg}")
group_in(serverity, ["#"], "warning", status)
cast(pid, "int")
default_time(time)
```

Final result:

```python
{
    "message": "12115:M 08 Jan 17:45:41.572 # Server started, Redis version 3.0.6",
    "msg": "Server started, Redis version 3.0.6",
    "pid": 12115,
    "role": "M",
    "serverity": "#",
    "status": "warning",
    "time": 1610127941572000000
}
```

A few considerations for Pipeline:

- Default to `<source-name>.p` if `pipeline` is empty in the logging.conf configuration file (default to `nginx` assuming `source` is `nginx.p`)
- If `<source-name.p>` does not exist, the Pipeline feature will not be enabled
- All Pipeline script files are stored in the Pipeline directory under the DataKit installation path
- If the log file is configured with a wildcard directory, the logging collector will automatically discover new log files to ensure that new log files that meet the rules can be collected as soon as possible

### Introduction of Glob Rules {#grok-rules}

Use glob rules to specify log files more conveniently, as well as automatic discovery and file filtering.

| Wildcard character | Description                                                         | Regular Example | Matching Sample           | Mismatch                    |
| :--                | ---                                                                 | ---             | ---                       |-----------------------------|
| `*`                | Match any number of any characters, including none                  | `Law*`          | Law, Laws, Lawyer         | GrokLaw, La, aw             |
| `?`                | Match any single character                                          | `?at`           | Cat, cat, Bat, bat        | at                          |
| `[abc]`            | Match a character given in parentheses                              | `[CB]at`        | Cat, Bat                  | cat, bat                    |
| `[a-z]`            | Match a character in the range given in parentheses                 | `Letter[0-9]`   | Letter0, Letter1, Letter9 | Letters, Letter, Letter10   |
| `[!abc]`           | Match a character not given in parentheses                          | `[!C]at`        | Bat, bat, cat             | Cat                         |
| `[!a-z]`           | Match a character that is not within the given range in parentheses | `Letter[!3-5]`  | Letter1…                  | Letter3 … Letter5, Letter x |

Also, in addition to the glob standard rules described above, the collector also supports `**` recursive file traversal, as shown in the sample configuration. For more information on Grok, see [here](https://rgb-24bit.github.io/blog/2018/glob.html){:target="_blank"}。

### File Read Offset Position {#read-position}

*Supported in DataKit [:octicons-tag-24: Version-1.5.5](../datakit/changelog.md#cl-1.5.5) and above.*

File read offset refers to the position from which to start reading after opening a file. Generally, it is either "head" or "tail".

In DataKit, there are mainly 3 scenarios, prioritized as follows:

- First, use the file's position cache. If a position value can be obtained and it is less than or equal to the file size (indicating the file has not been truncated), use this position as the read offset
- Second, configure `from_beginning` to `true`, which will read from the beginning of the file
- Then, configure `from_beginning_threshold_size`. When a file is discovered, if the file size is less than this value, start reading from the beginning of the file, in bytes, default 20MB
- Finally, the default `tail` mode, which reads from the end

<!-- markdownlint-disable MD046 -->
???+ info "About `position cache`"

    `position cache` is a built-in feature of log collection. It consists of multiple K/V key-value pairs stored in the `cache/logtail.history` file:

    - key is a unique value generated based on log file path, inode, and other information
    - value is the read offset position (position) of this file, which is updated in real-time

    When log collection starts, it retrieves the position based on the key as the read offset to avoid missing or duplicate collection.
<!-- markdownlint-enable MD046 -->

### Special Bytecode Filtering for Logs {#ansi-decode}

The log may contain some unreadable bytecode (such as the color of terminal output, etc.), which can be deleted and filtered by setting `remove_ansi_escape_codes` to true.

<!-- markdownlint-disable MD046 -->
???+ warning

    For such color characters, it is usually recommended that they be turned off in the log output frame rather than filtered by DataKit. Filtering and filtering of special characters is handled by regular expressions, which may not provide comprehensive coverage and have some performance overhead.

    The benchmark results are for reference only:
    
    ```text
    goos: linux
    goarch: arm64
    pkg: ansi
    BenchmarkStrip
    BenchmarkStrip-2          653751              1775 ns/op             272 B/op          3 allocs/op
    BenchmarkStrip-4          673238              1801 ns/op             272 B/op          3 allocs/op
    PASS
    ```

    The processing time of each text increases by 1700 ns. If this function is not turned on, there will be no extra loss.
<!-- markdownlint-enable MD046 -->


### Retain Specific Fields Based on Whitelist {#field-whitelist}

Container logs collection includes the following basic fields:

| Field Name           |
| -------------------- |
| `service`            |
| `status`             |
| `filepath`           |
| `log_read_lines`     |

In specific scenarios, many of the basic fields are not necessary. A whitelist feature is provided to retain only the specified fields.

The field whitelist configuration such as `'["service", "filepath"]'`. The details are as follows:

- If the whitelist is empty, all basic fields will be included.
- If the whitelist is not empty and the value is valid, such as `["service", "filepath"]`, only these two fields will be retained.
- If the whitelist is not empty and all fields are invalid, such as `["no-exist"]` or `["no-exist-key1", "no-exist-key2"]`, the data will be discarded.

For tags from other sources, the following situations apply:

- The whitelist does not work on DataKit's `global tags`.
- Debug fields enabled via `ENV_ENABLE_DEBUG_FIELDS = "true"` are not affected, including the `log_read_offset` and `log_file_inode` fields for log collection, as well as the debug fields in the `pipeline`.


## Metric {#metric}

For all of the following data collections, a global tag named `host` is appended by default (the tag value is the host name of the DataKit), or other tags can be specified in the configuration by `[inputs.logging.tags]`:

``` toml
 [inputs.logging.tags]
  # some_tag = "some_value"
  # more_tag = "some_other_value"
  # ...
```

{{ range $i, $m := .Measurements }}

### `{{$m.Name}}`

{{$m.Desc}}

{{$m.MarkdownTable}}

{{ end }}

## FAQ {#faq}

### Why can't you see log data on the page? {#why-no-data}

After DataKit is started, the log file configured in `logfiles` ==will be collected only when new logs are generated, and the old log data will not be collected==.

In addition, once a log file is collected, a log will be automatically triggered, which reads as follows:

```not-set
First Message. filename: /some/path/to/new/log ...
```

If you see such information, prove that the specified file ==has started to be collected, but no new log data has been generated at present==. In addition, there is a certain delay in uploading, processing and warehousing log data, and even if new data is generated, it needs to wait for a certain time (< 1min).

<!-- markdownlint-disable MD013 -->
### Mutex of Disk Log Collection and Socket Log Collection {#exclusion}
<!-- markdownlint-enable MD013 -->

The two collection methods are mutually exclusive at present. When collecting logs in Socket mode, the `logfiles` field in the configuration should be left blank: `logfiles=[]`

### Remote File Collection Scheme {#remote-ntfs}

On Linux, you can mount the file path of the host where the log is located to the DataKit host by [NFS mode](https://linuxize.com/post/how-to-mount-an-nfs-share-in-linux/){:target="_blank"}, and the logging collector can configure the corresponding log path.

<!-- markdownlint-disable MD013 -->
### MacOS Log Collector Error `operation not permitted` {#mac-no-permission}
<!-- markdownlint-enable MD013 -->

In MacOS, because of system security policy, the DataKit log collector may fail to open files, error `operation not permitted`, refer to [apple developer doc](https://developer.apple.com/documentation/security/disabling_and_enabling_system_integrity_protection){:target="_blank"}.

### How to Estimate the Total Amount of Logs {#log-size}

The charge of the log is according to the number of charges, but most of the logs are written to the disk by the program in general, and only the size of the disk occupied (such as 100GB logs per day) can be seen.

A feasible way can be judged by the following simple shell:

```shell
# Count the number of rows in 1GB log
head -c 1g path/to/your/log.txt | wc -l
```

Sometimes, it is necessary to estimate the possible traffic consumption caused by log collection:

```shell
# Count the compressed size of 1GB log (bytes)
head -c 1g path/to/your/log.txt | gzip | wc -c
```

What we get here is the compressed bytes. According to the calculation method of network bits (x8), the calculation method is as follows, so that we can get the approximate bandwidth consumption:

```not-set
bytes * 2 * 8 /1024/1024 = xxx MBit
```

But in fact, the compression ratio of DataKit will not be so high, because DataKit will not send 1GB of data at one time, and it will be sent several times, and this compression ratio is about 85% (that is, 100MB is compressed to 15MB), so a general calculation method is:

```not-set
1GB * 2 * 8 * 0.15/1024/1024 = xxx MBit
```

<!-- markdownlint-disable MD046 -->
??? info

    Here `*2` takes into account the actual data inflation caused by [Pipeline cutting](../pipeline/index.md) and the original data should be brought after cutting in general, so according to the worst case, the calculation here is doubled.
<!-- markdownlint-enable MD046 -->

## Extended reading {#more-reading}

- [DataKit Log Collection Overview](datakit-logging.md)
- [Pipeline: Text Data Processing](../pipeline/index.md)
- [Pipeline debugging](../pipeline/use-pipeline/pipeline-quick-start.md#debug)
- [Pipeline Performance Test and Comparison](logging-pipeline-bench.md)
- [Collect container internal logs via Sidecar (logfwd)](logfwd.md)
- [Configure correctly with regular expressions](../datakit/datakit-input-conf.md#debug-regex)
