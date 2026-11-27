// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package export

import (
	"encoding/json"
	"testing"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/opentelemetry"
)

func Test_exportMetaInfo(t *testing.T) {
	type args struct {
		ipts map[string]inputs.Creator
	}
	tests := []struct {
		name    string
		args    args
		expect  outputMetaInfo
		wantErr bool
	}{
		{
			name:    "ok",
			args:    args{ipts: mockIpts01()},
			expect:  getWant01(),
			wantErr: false,
		},
		{
			name:    "error type='objectERROR'",
			args:    args{ipts: mockIpts02()},
			expect:  outputMetaInfo{},
			wantErr: true,
		},
		{
			name:    "error type=' '",
			args:    args{ipts: mockIpts03()},
			expect:  outputMetaInfo{},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := doExportMetaInfo(tt.args.ipts)

			if (err != nil) != tt.wantErr {
				t.Errorf("exportMetaInfo() error = %v, wantErr %v", err, tt.wantErr)
				return
			}

			if err != nil {
				l.Debugf("exportMetaInfo() got wanted error = %v, wantErr %v", err, tt.wantErr)
				return
			}

			var gotObj outputMetaInfo
			err = json.Unmarshal(got, &gotObj)
			if err != nil {
				t.Errorf("Unmarshal error = %v", err)
			}

			assertMetaInfoMeasurements(t, gotObj.MMetaInfo, tt.expect.MMetaInfo)
			assertMetaInfoMeasurements(t, gotObj.OMetaInfo, tt.expect.OMetaInfo)
		})
	}
}

func assertMetaInfoMeasurements(t *testing.T, got, expect map[string]metaInfoMeasurement) {
	t.Helper()

	assert.Equal(t, len(expect), len(got))
	for name, expectedMeasurement := range expect {
		gotMeasurement, ok := got[name]
		if assert.True(t, ok, "missing measurement %q", name) {
			assert.Equal(t, expectedMeasurement.From, gotMeasurement.From)
			assert.Equal(t, expectedMeasurement.Desc, gotMeasurement.Desc)
			assert.Equal(t, expectedMeasurement.DescZh, gotMeasurement.DescZh)
		}
	}
}

func Test_exportMetaInfoDescI18n(t *testing.T) {
	got, err := doExportMetaInfo(mockIpts01())
	assert.NoError(t, err)

	var raw map[string]interface{}
	assert.NoError(t, json.Unmarshal(got, &raw))

	metric := raw["metric"].(map[string]interface{})
	demoMetric := metric["demo-metric"].(map[string]interface{})
	assertDescI18n(t, demoMetric["desc_i18n"].(map[string]interface{}), "这是一个指标集的 demo(**务必加上每个指标集的描述**)", "这是一个指标集的 demo(**务必加上每个指标集的描述**)")

	fields := demoMetric["fields"].(map[string]interface{})
	usage := fields["usage"].(map[string]interface{})
	assertDescI18n(t, usage["desc_i18n"].(map[string]interface{}), "this is CPU usage", "this is CPU usage")

	tags := demoMetric["tags"].(map[string]interface{})
	tagA := tags["tag_a"].(map[string]interface{})
	assert.Equal(t, "示例 tag A", tagA["desc"])
	assert.Nil(t, tagA["Desc"])
	assertDescI18n(t, tagA["desc_i18n"].(map[string]interface{}), "示例 tag A", "示例 tag A")

	cpu := metric["mockCPU"].(map[string]interface{})
	assertDescI18n(t, cpu["desc_i18n"].(map[string]interface{}), "", "")

	cpuFields := cpu["fields"].(map[string]interface{})
	usageUser := cpuFields["usage_user"].(map[string]interface{})
	assertDescI18n(t, usageUser["desc_i18n"].(map[string]interface{}), "% CPU in user mode.", "% CPU in user mode.")
}

func Test_newMetaInfoDescI18nUsesTranslationTable(t *testing.T) {
	got := newMetaInfoDescI18n("System hostname.", "")

	assert.Equal(t, "系统主机名。", got.Zh)
	assert.Equal(t, "System hostname.", got.En)
	assert.Equal(t, "Nama host sistem.", got.ID)
	assert.Equal(t, "系統主機名稱。", got.ZhHant)
}

func assertDescI18n(t *testing.T, got map[string]interface{}, zh, en string) {
	t.Helper()

	assert.Equal(t, zh, got["zh"])
	assert.Equal(t, en, got["en"])
	assert.Equal(t, en, got["id"])
	assert.Equal(t, zh, got["zh-hant"])
}

func mockIpts01() map[string]inputs.Creator {
	mockInputs = map[string]inputs.Creator{}

	// add all inputs ...
	mockInitCPU()
	mockInitHostObject()
	mockInitDemo()

	return mockInputs
}

func mockIpts02() map[string]inputs.Creator {
	mockInputs = map[string]inputs.Creator{}

	// add all inputs ...
	mockInitError01()
	mockInitCPU()
	mockInitHostObject()
	mockInitDemo()

	return mockInputs
}

func mockIpts03() map[string]inputs.Creator {
	mockInputs = map[string]inputs.Creator{}

	// add all inputs ...
	mockInitError02()
	mockInitCPU()
	mockInitHostObject()
	mockInitDemo()

	return mockInputs
}

func getWant01() outputMetaInfo {
	str := `{
  "version": "1.16.1-rc1_1953-fix-point-info",
  "release_date": "2023-11-02 06:03:11",
  "doc": [
    "本文档主要用来描述 DataKit 所采集到的各种指标集数据",
    "-----------------------------",
    "version 为当前 json 对应的 datakit 版本号",
    "release_date 为当前 json 的发布日期",
    "其中 metrics.xxx 为指标集名称",
    "metrics.xxx.desc 为指标集描述",
    "metrics.xxx.type 为指标集类型，目前只有指标(M::)和对象(O::)",
    "metrics.xxx.fields 为单个指标集中的指标列表",
    "metrics.xxx.fields.xxx.data_type 为具体指标的数据类型，目前只要有 int/float/int/string 四种类型",
    "metrics.xxx.fields.xxx.unit 为具体指标的单位，可执行 cat measurements-meta.json  | grep unit | sort  | uniq 查看当前的单位列表（注意，这个列表中的单位可以再调整）",
    "metrics.xxx.fields.xxx.desc 为具体指标描述",
    "metrics.xxx.fields.xxx.yyy 其余字段暂时应该没用",
    "metrics.xxx.tags 为单个指标集中的标签列表",
    "-----------------------------",
    "objects.xxx 下为对象指标集，其余字段类似"
  ],
  "metric": {
    "demo-metric": {
      "desc": "这是一个指标集的 demo(**务必加上每个指标集的描述**)",
      "type": "metric",
      "fields": {
        "disk_size": {
          "type": "gauge",
          "data_type": "int",
          "unit": "digital,B",
          "desc": "this is disk size",
          "disabled": false
        },
        "mem_size": {
          "type": "gauge",
          "data_type": "int",
          "unit": "digital,B",
          "desc": "this is memory size",
          "disabled": false
        },
        "ok": {
          "type": "gauge",
          "data_type": "bool",
          "unit": "-",
          "desc": "some boolean field",
          "disabled": false
        },
        "some_string": {
          "type": "gauge",
          "data_type": "string",
          "unit": "-",
          "desc": "some string field",
          "disabled": false
        },
        "usage": {
          "type": "gauge",
          "data_type": "float",
          "unit": "percent,percent",
          "desc": "this is CPU usage",
          "disabled": false
        }
      },
      "tags": {
        "tag_a": {
          "Desc": "示例 tag A"
        },
        "tag_b": {
          "Desc": "示例 tag B"
        }
      },
      "from": "mockDemo"
    },
    "demo-metric-0-tag": {
      "desc": "这是一个指标集的 demo(**务必加上每个指标集的描述**)",
      "type": "metric",
      "fields": {
        "usage": {
          "type": "gauge",
          "data_type": "float",
          "unit": "percent,percent",
          "desc": "this is CPU usage",
          "disabled": false
        }
      },
      "tags": {},
      "from": "mockDemo"
    },
    "demo-metric2": {
      "desc": "这是一个指标集的 demo(**务必加上每个指标集的描述**)",
      "type": "metric",
      "fields": {
        "disk_size": {
          "type": "gauge",
          "data_type": "int",
          "unit": "digital,B",
          "desc": "this is disk size",
          "disabled": false
        },
        "mem_size": {
          "type": "gauge",
          "data_type": "int",
          "unit": "digital,B",
          "desc": "this is memory size",
          "disabled": false
        },
        "ok": {
          "type": "gauge",
          "data_type": "bool",
          "unit": "-",
          "desc": "some boolean field",
          "disabled": false
        },
        "some_string": {
          "type": "gauge",
          "data_type": "string",
          "unit": "-",
          "desc": "some string field",
          "disabled": false
        },
        "usage": {
          "type": "gauge",
          "data_type": "float",
          "unit": "percent,percent",
          "desc": "this is CPU usage",
          "disabled": false
        }
      },
      "tags": {
        "tag_a": {
          "Desc": "示例 tag A"
        },
        "tag_b": {
          "Desc": "示例 tag B"
        }
      },
      "from": "mockDemo"
    },
    "mockCPU": {
      "desc": "",
      "type": "metric",
      "fields": {
        "core_temperature": {
          "type": "gauge",
          "data_type": "float",
          "unit": "temperature,C",
          "desc": "CPU core temperature. This is collected by default. Only collect the average temperature of all cores.",
          "disabled": false
        },
        "load5s": {
          "type": "gauge",
          "data_type": "int",
          "unit": "-",
          "desc": "CPU average load in 5 seconds.",
          "disabled": false
        },
        "usage_guest": {
          "type": "gauge",
          "data_type": "float",
          "unit": "percent,percent",
          "desc": "% CPU spent running a virtual CPU for guest operating systems.",
          "disabled": false
        },
        "usage_guest_nice": {
          "type": "gauge",
          "data_type": "float",
          "unit": "percent,percent",
          "desc": "% CPU spent running a nice guest(virtual CPU for guest operating systems).",
          "disabled": false
        },
        "usage_idle": {
          "type": "gauge",
          "data_type": "float",
          "unit": "percent,percent",
          "desc": "% CPU in the idle task.",
          "disabled": false
        },
        "usage_iowait": {
          "type": "gauge",
          "data_type": "float",
          "unit": "percent,percent",
          "desc": "% CPU waiting for I/O to complete.",
          "disabled": false
        },
        "usage_irq": {
          "type": "gauge",
          "data_type": "float",
          "unit": "percent,percent",
          "desc": "% CPU servicing hardware interrupts.",
          "disabled": false
        },
        "usage_nice": {
          "type": "gauge",
          "data_type": "float",
          "unit": "percent,percent",
          "desc": "% CPU in user mode with low priority (nice).",
          "disabled": false
        },
        "usage_softirq": {
          "type": "gauge",
          "data_type": "float",
          "unit": "percent,percent",
          "desc": "% CPU servicing soft interrupts.",
          "disabled": false
        },
        "usage_steal": {
          "type": "gauge",
          "data_type": "float",
          "unit": "percent,percent",
          "desc": "% CPU spent in other operating systems when running in a virtualized environment.",
          "disabled": false
        },
        "usage_system": {
          "type": "gauge",
          "data_type": "float",
          "unit": "percent,percent",
          "desc": "% CPU in system mode.",
          "disabled": false
        },
        "usage_total": {
          "type": "gauge",
          "data_type": "float",
          "unit": "percent,percent",
          "desc": "% CPU in total active usage, as well as (100 - usage_idle).",
          "disabled": false
        },
        "usage_user": {
          "type": "gauge",
          "data_type": "float",
          "unit": "percent,percent",
          "desc": "% CPU in user mode.",
          "disabled": false
        }
      },
      "tags": {
        "cpu": {
          "Desc": "CPU core ID. For ` + "`cpu-total`" + `, it means *all-CPUs-in-one-tag*. If you want every CPU's metric, please enable ` + "`percpu`" + ` option in *cpu.conf* or set ` + "`ENV_INPUT_CPU_PERCPU`" + ` under K8s"
        },
        "host": {
          "Desc": "System hostname."
        }
      },
      "from": "CPU"
    }
  },
  "object": {
    "HostObject": {
      "desc": "Host object metrics",
      "type": "object",
      "fields": {
        "cpu_usage": {
          "type": "gauge",
          "data_type": "float",
          "unit": "percent,percent",
          "desc": "CPU usage",
          "disabled": false
        },
        "datakit_ver": {
          "type": "",
          "data_type": "string",
          "unit": "-",
          "desc": "collector version",
          "disabled": false
        },
        "disk_used_percent": {
          "type": "gauge",
          "data_type": "float",
          "unit": "percent,percent",
          "desc": "disk usage",
          "disabled": false
        },
        "diskio_read_bytes_per_sec": {
          "type": "gauge",
          "data_type": "int",
          "unit": "traffic,B/S",
          "desc": "disk read rate",
          "disabled": false
        },
        "diskio_write_bytes_per_sec": {
          "type": "gauge",
          "data_type": "int",
          "unit": "traffic,B/S",
          "desc": "disk write rate",
          "disabled": false
        },
        "load": {
          "type": "gauge",
          "data_type": "float",
          "unit": "-",
          "desc": "system load",
          "disabled": false
        },
        "logging_level": {
          "type": "",
          "data_type": "string",
          "unit": "-",
          "desc": "log level",
          "disabled": false
        },
        "mem_used_percent": {
          "type": "gauge",
          "data_type": "float",
          "unit": "percent,percent",
          "desc": "memory usage",
          "disabled": false
        },
        "message": {
          "type": "",
          "data_type": "string",
          "unit": "-",
          "desc": "Summary of all host information",
          "disabled": false
        },
        "net_recv_bytes_per_sec": {
          "type": "gauge",
          "data_type": "int",
          "unit": "traffic,B/S",
          "desc": "network receive rate",
          "disabled": false
        },
        "net_send_bytes_per_sec": {
          "type": "gauge",
          "data_type": "int",
          "unit": "traffic,B/S",
          "desc": "network send rate",
          "disabled": false
        },
        "start_time": {
          "type": "",
          "data_type": "int",
          "unit": "time,ms",
          "desc": "Host startup time (Unix timestamp)",
          "disabled": false
        }
      },
      "tags": {
        "host": {
          "Desc": "Hostname. Required."
        },
        "name": {
          "Desc": "Hostname"
        },
        "os": {
          "Desc": "Host OS type"
        }
      },
      "from": "mockHostObject"
    },
    "demo-obj": {
      "desc": "这是一个对象的 demo(**务必加上每个指标集的描述**)",
      "type": "object",
      "fields": {
        "disk_size": {
          "type": "gauge",
          "data_type": "int",
          "unit": "digital,B",
          "desc": "this is disk size",
          "disabled": false
        },
        "mem_size": {
          "type": "gauge",
          "data_type": "int",
          "unit": "digital,B",
          "desc": "this is memory size",
          "disabled": false
        },
        "ok": {
          "type": "gauge",
          "data_type": "bool",
          "unit": "-",
          "desc": "some boolean field",
          "disabled": false
        },
        "some_string": {
          "type": "gauge",
          "data_type": "string",
          "unit": "-",
          "desc": "some string field",
          "disabled": false
        },
        "usage": {
          "type": "gauge",
          "data_type": "float",
          "unit": "percent,percent",
          "desc": "this is CPU usage",
          "disabled": false
        }
      },
      "tags": {
        "tag_a": {
          "Desc": "示例 tag A"
        },
        "tag_b": {
          "Desc": "示例 tag B"
        }
      },
      "from": "mockDemo"
    }
  }
}
`
	var wantObj outputMetaInfo
	err := json.Unmarshal([]byte(str), &wantObj)
	if err != nil {
		l.Errorf("Unmarshal error = %v", err)
	}

	return wantObj
}

// common codes

var mockInputs map[string]inputs.Creator

func mockAdd(name string, creator inputs.Creator) {
	if _, ok := mockInputs[name]; ok {
		l.Fatalf("inputs %s exist(from datakit)", name)
	}

	mockInputs[name] = creator
}

// mock cpu input

func mockInitCPU() { //nolint:gochecknoinits
	mockAdd("CPU", func() inputs.Input {
		return &mockInputCPU{}
	})
}

type mockInputCPU struct{}

func (*mockInputCPU) Run()                     {}
func (*mockInputCPU) Terminate()               {}
func (*mockInputCPU) Catalog() string          { return "host" }
func (*mockInputCPU) SampleConfig() string     { return "" }
func (*mockInputCPU) AvailableArchs() []string { return []string{} }
func (*mockInputCPU) SampleMeasurement() []inputs.Measurement {
	return []inputs.Measurement{
		&mockCPUMeasurement{},
	}
}

type mockCPUMeasurement struct{}

//nolint:lll
func (mockCPUMeasurement) Info() *inputs.MeasurementInfo {
	// see https://man7.org/linux/man-pages/man5/proc.5.html
	return &inputs.MeasurementInfo{
		Name: "mockCPU",
		Cat:  point.Metric,
		Fields: map[string]interface{}{
			"usage_user": &inputs.FieldInfo{
				Type: inputs.Gauge, DataType: inputs.Float, Unit: inputs.Percent,
				Desc: "% CPU in user mode.",
			},

			"usage_nice": &inputs.FieldInfo{
				Type: inputs.Gauge, DataType: inputs.Float, Unit: inputs.Percent,
				Desc: "% CPU in user mode with low priority (nice).",
			},

			"usage_system": &inputs.FieldInfo{
				Type: inputs.Gauge, DataType: inputs.Float, Unit: inputs.Percent,
				Desc: "% CPU in system mode.",
			},

			"usage_idle": &inputs.FieldInfo{
				Type: inputs.Gauge, DataType: inputs.Float, Unit: inputs.Percent,
				Desc: "% CPU in the idle task.",
			},

			"usage_iowait": &inputs.FieldInfo{
				Type: inputs.Gauge, DataType: inputs.Float, Unit: inputs.Percent,
				Desc: "% CPU waiting for I/O to complete.",
			},

			"usage_irq": &inputs.FieldInfo{
				Type: inputs.Gauge, DataType: inputs.Float, Unit: inputs.Percent,
				Desc: "% CPU servicing hardware interrupts.",
			},

			"usage_softirq": &inputs.FieldInfo{
				Type: inputs.Gauge, DataType: inputs.Float, Unit: inputs.Percent,
				Desc: "% CPU servicing soft interrupts.",
			},

			"usage_steal": &inputs.FieldInfo{
				Type: inputs.Gauge, DataType: inputs.Float, Unit: inputs.Percent,
				Desc: "% CPU spent in other operating systems when running in a virtualized environment.",
			},

			"usage_guest": &inputs.FieldInfo{
				Type: inputs.Gauge, DataType: inputs.Float, Unit: inputs.Percent,
				Desc: "% CPU spent running a virtual CPU for guest operating systems.",
			},

			"usage_guest_nice": &inputs.FieldInfo{
				Type: inputs.Gauge, DataType: inputs.Float, Unit: inputs.Percent,
				Desc: "% CPU spent running a nice guest(virtual CPU for guest operating systems).",
			},

			"usage_total": &inputs.FieldInfo{
				Type: inputs.Gauge, DataType: inputs.Float, Unit: inputs.Percent,
				Desc: "% CPU in total active usage, as well as (100 - usage_idle).",
			},
			"core_temperature": &inputs.FieldInfo{
				Type: inputs.Gauge, DataType: inputs.Float, Unit: inputs.Celsius,
				Desc: "CPU core temperature. This is collected by default. Only collect the average temperature of all cores.",
			},
			"load5s": &inputs.FieldInfo{
				Type: inputs.Gauge, DataType: inputs.Int, Unit: inputs.UnknownUnit,
				Desc: "CPU average load in 5 seconds.",
			},
		},
		Tags: map[string]interface{}{
			"host": &inputs.TagInfo{Desc: "System hostname."},
			"cpu":  &inputs.TagInfo{Desc: "CPU core ID. For `cpu-total`, it means *all-CPUs-in-one-tag*. If you want every CPU's metric, please enable `percpu` option in *cpu.conf* or set `ENV_INPUT_CPU_PERCPU` under K8s"},
		},
	}
}

// mock host object input

func mockInitHostObject() { //nolint:gochecknoinits
	mockAdd("mockHostObject", func() inputs.Input {
		return &mockInputHostObject{}
	})
}

type mockInputHostObject struct{}

func (*mockInputHostObject) Run()                     {}
func (*mockInputHostObject) Terminate()               {}
func (*mockInputHostObject) Catalog() string          { return "host" }
func (*mockInputHostObject) SampleConfig() string     { return "" }
func (*mockInputHostObject) AvailableArchs() []string { return []string{} }
func (*mockInputHostObject) SampleMeasurement() []inputs.Measurement {
	return []inputs.Measurement{
		&mockHostObjectMeasurement{},
	}
}

type mockHostObjectMeasurement struct{}

//nolint:lll
func (*mockHostObjectMeasurement) Info() *inputs.MeasurementInfo {
	return &inputs.MeasurementInfo{
		Name: "HostObject",
		Cat:  point.Object,
		Desc: "Host object metrics",
		Tags: map[string]interface{}{
			"host": &inputs.TagInfo{Desc: "Hostname. Required."},
			"name": &inputs.TagInfo{Desc: "Hostname"},
			"os":   &inputs.TagInfo{Desc: "Host OS type"},
		},
		Fields: map[string]interface{}{
			"message":                    &inputs.FieldInfo{DataType: inputs.String, Unit: inputs.UnknownUnit, Desc: "Summary of all host information"},
			"start_time":                 &inputs.FieldInfo{DataType: inputs.Int, Unit: inputs.DurationMS, Desc: "Host startup time (Unix timestamp)"},
			"datakit_ver":                &inputs.FieldInfo{DataType: inputs.String, Unit: inputs.UnknownUnit, Desc: "collector version"},
			"cpu_usage":                  &inputs.FieldInfo{Type: inputs.Gauge, DataType: inputs.Float, Unit: inputs.Percent, Desc: "CPU usage"},
			"mem_used_percent":           &inputs.FieldInfo{Type: inputs.Gauge, DataType: inputs.Float, Unit: inputs.Percent, Desc: "memory usage"},
			"load":                       &inputs.FieldInfo{Type: inputs.Gauge, DataType: inputs.Float, Unit: inputs.UnknownUnit, Desc: "system load"},
			"disk_used_percent":          &inputs.FieldInfo{Type: inputs.Gauge, DataType: inputs.Float, Unit: inputs.Percent, Desc: "disk usage"},
			"diskio_read_bytes_per_sec":  &inputs.FieldInfo{Type: inputs.Gauge, DataType: inputs.Int, Unit: inputs.BytesPerSec, Desc: "disk read rate"},
			"diskio_write_bytes_per_sec": &inputs.FieldInfo{Type: inputs.Gauge, DataType: inputs.Int, Unit: inputs.BytesPerSec, Desc: "disk write rate"},
			"net_recv_bytes_per_sec":     &inputs.FieldInfo{Type: inputs.Gauge, DataType: inputs.Int, Unit: inputs.BytesPerSec, Desc: "network receive rate"},
			"net_send_bytes_per_sec":     &inputs.FieldInfo{Type: inputs.Gauge, DataType: inputs.Int, Unit: inputs.BytesPerSec, Desc: "network send rate"},
			"logging_level":              &inputs.FieldInfo{DataType: inputs.String, Unit: inputs.UnknownUnit, Desc: "log level"},
		},
	}
}

// mock demo input

func mockInitDemo() { //nolint:gochecknoinits
	mockAdd("mockDemo", func() inputs.Input {
		return &mockInputDemo{}
	})
}

type mockInputDemo struct{}

func (*mockInputDemo) Run()                     {}
func (*mockInputDemo) Terminate()               {}
func (*mockInputDemo) Catalog() string          { return "host" }
func (*mockInputDemo) SampleConfig() string     { return "" }
func (*mockInputDemo) AvailableArchs() []string { return []string{} }
func (*mockInputDemo) SampleMeasurement() []inputs.Measurement {
	return []inputs.Measurement{
		&mockDemoMetric{},
		&mockDemoMetric2{},
		&mockDemoObj{},
		&mockDemoLog{category: point.Logging},
		&mockDemoLog{category: point.SecurityLogging},
		&mockDemoMetric0Field{},
		&mockDemoMetric0Tag{},
	}
}

type (
	mockDemoMetric       struct{}
	mockDemoMetric2      struct{}
	mockDemoObj          struct{}
	mockDemoLog          struct{ category point.Category }
	mockDemoMetric0Field struct{}
	mockDemoMetric0Tag   struct{}
)

func (m *mockDemoMetric) Info() *inputs.MeasurementInfo {
	return &inputs.MeasurementInfo{
		Name: "demo-metric",
		Cat:  point.Metric,
		Desc: "这是一个指标集的 demo(**务必加上每个指标集的描述**)",
		Tags: map[string]interface{}{
			"tag_a": &inputs.TagInfo{Desc: "示例 tag A"},
			"tag_b": &inputs.TagInfo{Desc: "示例 tag B"},
		},
		Fields: map[string]interface{}{
			"usage": &inputs.FieldInfo{
				DataType: inputs.Float,
				Type:     inputs.Gauge,
				Unit:     inputs.Percent,
				Desc:     "this is CPU usage",
			},
			"disk_size": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.SizeByte,
				Desc:     "this is disk size",
			},
			"mem_size": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.SizeByte,
				Desc:     "this is memory size",
			},
			"some_string": &inputs.FieldInfo{
				DataType: inputs.String,
				Type:     inputs.Gauge,
				Unit:     inputs.UnknownUnit,
				Desc:     "some string field",
			},
			"ok": &inputs.FieldInfo{
				DataType: inputs.Bool,
				Type:     inputs.Gauge,
				Unit:     inputs.UnknownUnit,
				Desc:     "some boolean field",
			},
		},
	}
}

func (m *mockDemoMetric2) Info() *inputs.MeasurementInfo {
	return &inputs.MeasurementInfo{
		Name: "demo-metric2",
		Cat:  point.Metric,
		Desc: "这是一个指标集的 demo(**务必加上每个指标集的描述**)",
		Tags: map[string]interface{}{
			"tag_a": &inputs.TagInfo{Desc: "示例 tag A"},
			"tag_b": &inputs.TagInfo{Desc: "示例 tag B"},
		},
		Fields: map[string]interface{}{
			"usage": &inputs.FieldInfo{
				DataType: inputs.Float,
				Type:     inputs.Gauge,
				Unit:     inputs.Percent,
				Desc:     "this is CPU usage",
			},
			"disk_size": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.SizeByte,
				Desc:     "this is disk size",
			},
			"mem_size": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.SizeByte,
				Desc:     "this is memory size",
			},
			"some_string": &inputs.FieldInfo{
				DataType: inputs.String,
				Type:     inputs.Gauge,
				Unit:     inputs.UnknownUnit,
				Desc:     "some string field",
			},
			"ok": &inputs.FieldInfo{
				DataType: inputs.Bool,
				Type:     inputs.Gauge,
				Unit:     inputs.UnknownUnit,
				Desc:     "some boolean field",
			},
		},
	}
}

//nolint:lll
func (m *mockDemoObj) Info() *inputs.MeasurementInfo {
	return &inputs.MeasurementInfo{
		Name: "demo-obj",
		Cat:  point.Object,
		Desc: "这是一个对象的 demo(**务必加上每个指标集的描述**)",
		Tags: map[string]interface{}{
			"tag_a": &inputs.TagInfo{Desc: "示例 tag A"},
			"tag_b": &inputs.TagInfo{Desc: "示例 tag B"},
		},
		Fields: map[string]interface{}{
			"usage": &inputs.FieldInfo{
				DataType: inputs.Float,
				Type:     inputs.Gauge,
				Unit:     inputs.Percent,
				Desc:     "this is CPU usage",
			},
			"disk_size": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.SizeByte,
				Desc:     "this is disk size",
			},
			"mem_size": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.SizeByte,
				Desc:     "this is memory size",
			},
			"some_string": &inputs.FieldInfo{
				DataType: inputs.String,
				Type:     inputs.Gauge,
				Unit:     inputs.UnknownUnit,
				Desc:     "some string field",
			},
			"ok": &inputs.FieldInfo{
				DataType: inputs.Bool,
				Type:     inputs.Gauge,
				Unit:     inputs.UnknownUnit,
				Desc:     "some boolean field",
			},
		},
	}
}

//nolint:lll
func (m *mockDemoLog) Info() *inputs.MeasurementInfo {
	return &inputs.MeasurementInfo{
		Name: "demo-log",
		Cat:  m.category,
		Desc: "这是一个日志的 demo(**务必加上每个指标集的描述**)",
		Tags: map[string]interface{}{
			"tag_a": &inputs.TagInfo{Desc: "示例 tag A"},
			"tag_b": &inputs.TagInfo{Desc: "示例 tag B"},
		},
		Fields: map[string]interface{}{
			"usage": &inputs.FieldInfo{
				DataType: inputs.Float,
				Type:     inputs.Gauge,
				Unit:     inputs.Percent,
				Desc:     "this is CPU usage",
			},
			"disk_size": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.SizeByte,
				Desc:     "this is disk size",
			},
			"mem_size": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.SizeByte,
				Desc:     "this is memory size",
			},
			"some_string": &inputs.FieldInfo{
				DataType: inputs.String,
				Type:     inputs.Gauge,
				Unit:     inputs.UnknownUnit,
				Desc:     "some string field",
			},
			"ok": &inputs.FieldInfo{
				DataType: inputs.Bool,
				Type:     inputs.Gauge,
				Unit:     inputs.UnknownUnit,
				Desc:     "some boolean field",
			},
		},
	}
}

func (m *mockDemoMetric0Field) Info() *inputs.MeasurementInfo {
	return &inputs.MeasurementInfo{
		Name: "demo-metric-0-field",
		Cat:  point.Metric,
		Desc: "这是一个指标集的 demo(**务必加上每个指标集的描述**)",
		Tags: map[string]interface{}{
			"tag_a": &inputs.TagInfo{Desc: "示例 tag A"},
			"tag_b": &inputs.TagInfo{Desc: "示例 tag B"},
		},
		Fields: map[string]interface{}{},
	}
}

func (m *mockDemoMetric0Tag) Info() *inputs.MeasurementInfo {
	return &inputs.MeasurementInfo{
		Name: "demo-metric-0-tag",
		Cat:  point.Metric,
		Desc: "这是一个指标集的 demo(**务必加上每个指标集的描述**)",
		Tags: map[string]interface{}{},
		Fields: map[string]interface{}{
			"usage": &inputs.FieldInfo{
				DataType: inputs.Float,
				Type:     inputs.Gauge,
				Unit:     inputs.Percent,
				Desc:     "this is CPU usage",
			},
		},
	}
}

// mock error01 input

func mockInitError01() { //nolint:gochecknoinits
	mockAdd("mockError01", func() inputs.Input {
		return &mockInputError01{}
	})
}

type mockInputError01 struct{}

func (*mockInputError01) Run()                     {}
func (*mockInputError01) Terminate()               {}
func (*mockInputError01) Catalog() string          { return "host" }
func (*mockInputError01) SampleConfig() string     { return "" }
func (*mockInputError01) AvailableArchs() []string { return []string{} }
func (*mockInputError01) SampleMeasurement() []inputs.Measurement {
	return []inputs.Measurement{
		&mockError01Measurement{},
	}
}

type mockError01Measurement struct{}

//nolint:lll
func (*mockError01Measurement) Info() *inputs.MeasurementInfo {
	return &inputs.MeasurementInfo{
		Name: "Error01",
		Cat:  point.UnknownCategory,
		Tags: map[string]interface{}{
			"host": &inputs.TagInfo{Desc: "Hostname. Required."},
		},
		Fields: map[string]interface{}{
			"message": &inputs.FieldInfo{DataType: inputs.String, Unit: inputs.UnknownUnit, Desc: "Summary of all host information"},
		},
	}
}

// mock error02 input

func mockInitError02() { //nolint:gochecknoinits
	mockAdd("mockError02", func() inputs.Input {
		return &mockInputError02{}
	})
}

type mockInputError02 struct{}

func (*mockInputError02) Run()                     {}
func (*mockInputError02) Terminate()               {}
func (*mockInputError02) Catalog() string          { return "host" }
func (*mockInputError02) SampleConfig() string     { return "" }
func (*mockInputError02) AvailableArchs() []string { return []string{} }
func (*mockInputError02) SampleMeasurement() []inputs.Measurement {
	return []inputs.Measurement{
		&mockError02Measurement{},
	}
}

type mockError02Measurement struct{}

//nolint:lll
func (*mockError02Measurement) Info() *inputs.MeasurementInfo {
	return &inputs.MeasurementInfo{
		Name: "Error02",
		Cat:  point.UnknownCategory,
		Tags: map[string]interface{}{
			"host": &inputs.TagInfo{Desc: "Hostname. Required."},
		},
		Fields: map[string]interface{}{
			"message": &inputs.FieldInfo{DataType: inputs.String, Unit: inputs.UnknownUnit, Desc: "Summary of all host information"},
		},
	}
}

func TestSecurityLoggingExportMetadata(t *testing.T) {
	data, err := doExportMetaInfo(map[string]inputs.Creator{
		"mockDemo": func() inputs.Input { return &mockInputDemo{} },
	})
	require.NoError(t, err)
	var out outputMetaInfo
	require.NoError(t, json.Unmarshal(data, &out))
	require.Equal(t, "mockDemo", out.SLMetaInfo["demo-log"].From)
	require.Equal(t, "mockDemo", out.LMetaInfo["demo-log"].From)
}

func TestBeaconSecurityExportMetadata(t *testing.T) {
	data, err := doExportMetaInfo(map[string]inputs.Creator{
		"opentelemetry": func() inputs.Input { return &opentelemetry.Input{} },
	})
	require.NoError(t, err)
	var out map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(data, &out))
	var sl map[string]metaInfoMeasurementJSON
	require.NoError(t, json.Unmarshal(out["security_logging"], &sl))
	m := sl["beacon_security"]
	require.Equal(t, "opentelemetry", m.From)
	for _, tag := range []string{"source", "service", "service_namespace", "env", "service_version", "runtime_id", "runtime_language", "runtime_implementation", "rule", "event_name", "attack_evidence_status", "event_class", "tenant_id", "action", "target_type", "outcome", "status", "severity"} {
		require.Contains(t, m.Tags, tag)
		require.NotContains(t, m.Fields, tag)
	}
	require.NotContains(t, m.Tags, "message")
	require.Equal(t, "int", m.Fields["fingerprint_version"].(map[string]any)["data_type"])
	for _, field := range []string{"message", "event_id", "actor", "ip", "target", "span_id", "attack_evidence", "request", "sink", "instance_id", "observed_at", "precision", "finding_id", "occurrence_id", "trace_id", "attack_evidence_reason"} {
		require.Equal(t, "string", m.Fields[field].(map[string]any)["data_type"], field)
	}
	for _, field := range []string{"evidence_sampled", "collection_complete"} {
		require.Equal(t, "bool", m.Fields[field].(map[string]any)["data_type"], field)
	}
}
