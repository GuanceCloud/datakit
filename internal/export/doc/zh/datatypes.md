# DataKit 支持的数据类型

本文介绍 DataKit 的指标、日志和对象数据：

- Metric
- Object
- Logging

## 指标类型 {#M}

指标记录随时间变化的数值，例如 CPU 使用率和内存用量。每个数据点包含指标集名称（measurement）、标签（tag）、字段（field）和时间戳。

字段名称、类型和单位以对应采集器的指标说明为准，例如 [CPU 采集器](inputs/cpu.md)。

## 日志类型 {#L}

### measurement {#l-measurement}

使用采集器配置文件中的 `source` 字段，如果此字段为空，则使用默认值 `default`。

### 标签（tag） {#l-tag}

| 名称       | 描述                                                                          |
| :--        | ---                                                                           |
| `filename` | 日志文件名（不带绝对路径文件名）                                              |
| `service`  | 使用采集器配置文件中的 `service` 字段，如果此字段为空，则默认跟 `source` 相同 |

### 指标列表（field） {#l-field}

| 指标名称 | 描述                                       | 数据类型 |
| :--      | ---                                        | ---      |
| status   | 日志状态，分 9 级，默认为 `info`，详情见下 | String   |
| message  | 基础日志数据，存放有效的单行或多行数据     | String   |

`status` 按下表统一取值，无法识别的值使用 `info`。

| status 有效字段值       | 结果值     |
| ---                     | ----       |
| `f/emerg`               | `emerg`    |
| `a/alert`               | `alert`    |
| `c/critical`            | `critical` |
| `e/error`               | `error`    |
| `w/warning`             | `warning`  |
| `n/notice`              | `notice`   |
| `i/info`                | `info`     |
| `d/debug/trace/verbose` | `debug`    |
| `o/s/OK`                | `OK`       |

### time {#time}

默认使用 DataKit 采集日志的时间。如果 Pipeline 提取出有效的 `time` 字段，则将其转换为时间戳使用。

## 对象类型（object） {#O}

对象数据描述主机等资源的属性和状态。例如，[主机对象采集器](inputs/hostobject.md)上报主机名、操作系统及硬件信息。具体字段和标签参见对应采集器文档。
