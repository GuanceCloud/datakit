# Data Types Supported by DataKit

This document describes DataKit metric, logging, and object data:

- Metric
- Object
- Logging

## Metrics {#M}

Metrics record numerical values over time, such as CPU usage and memory usage. Each data point contains a measurement name, tags, fields, and a timestamp.

See the relevant collector documentation for field names, types, and units, such as the [CPU collector](inputs/cpu.md).

## Logging {#L}

### Measurement {#l-measurement}

The measurement name uses the collector's `source` setting. If it is empty, the default is `default`.

### Tags {#l-tag}

| Name | Description |
| --- | --- |
| `filename` | File name without the absolute path |
| `service` | Value of the collector's `service` setting; defaults to `source` when empty |

### Fields {#l-field}

| Name | Description | Type |
| --- | --- | --- |
| `status` | Log status; defaults to `info`. See the mapping below. | String |
| `message` | Original log content, including single-line or multiline entries | String |

Log status values are normalized as follows. Unrecognized values use `info`.

| Input status | Result |
| --- | --- |
| `f/emerg` | `emerg` |
| `a/alert` | `alert` |
| `c/critical` | `critical` |
| `e/error` | `error` |
| `w/warning` | `warning` |
| `n/notice` | `notice` |
| `i/info` | `info` |
| `d/debug/trace/verbose` | `debug` |
| `o/s/OK` | `OK` |

### Time {#time}

By default, the timestamp is the time DataKit collects the log. If a Pipeline extracts a valid `time` field, that value is converted to a timestamp and used instead.

## Objects {#O}

Object data describes the properties and state of resources such as hosts. For example, the [host object collector](inputs/hostobject.md) reports host names, operating systems, and hardware information. See the relevant collector documentation for its fields and tags.
