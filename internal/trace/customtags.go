// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package trace

import (
	"regexp"
	"strings"
	"sync"

	"github.com/GuanceCloud/cliutils/point"
)

type CustomTags struct {
	lock           sync.RWMutex
	commonTags     map[string]string
	configuredTags map[string]string
	regs           []*regexp.Regexp
}

func NewCustomTags(configTags []string, publicTags map[string]string) *CustomTags {
	commonTags := make(map[string]string, len(publicTags)+len(configTags))
	for key, alias := range publicTags {
		commonTags[key] = alias
	}
	c := &CustomTags{
		commonTags:     commonTags,
		configuredTags: make(map[string]string, len(configTags)),
		regs:           make([]*regexp.Regexp, 0),
	}

	for _, key := range configTags {
		if strings.HasPrefix(key, "reg:") {
			s := key[4:] // remove "reg:"
			log.Infof("add regexp common attribute: %s", s)
			re := regexp.MustCompile(s)
			if re != nil {
				c.regs = append(c.regs, re)
			}
		} else {
			replaceKey := strings.ReplaceAll(key, ".", "_")
			if _, ok := c.commonTags[key]; !ok {
				c.commonTags[key] = replaceKey
			}
			c.configuredTags[key] = replaceKey
		}
	}

	return c
}

func (c *CustomTags) AddTag(configTags map[string]string) {
	c.lock.Lock()
	defer c.lock.Unlock()
	for key := range configTags {
		if _, ok := c.commonTags[key]; !ok {
			c.commonTags[key] = strings.ReplaceAll(key, ".", "_")
		}
	}
}

func (c *CustomTags) OTELRegexKey(attrKey string, all bool) string {
	// otel 不需要加锁。
	// 固定 tags 匹配
	replaceKey, ok := c.commonTags[attrKey]
	if ok {
		return replaceKey
	}

	if all {
		return strings.ReplaceAll(attrKey, ".", "_")
	}

	// 正则匹配。
	for _, reg := range c.regs {
		if reg.MatchString(attrKey) {
			return strings.ReplaceAll(attrKey, ".", "_")
		}
	}
	return ""
}

// DDTraceMetricFields promotes DDTrace metrics matched by customer_tags to
// point fields. Built-in DDTrace tags are intentionally excluded: metrics are
// promoted only when the user explicitly selects them.
func (c *CustomTags) DDTraceMetricFields(
	metrics map[string]float64,
	kvs point.KVs,
	reservedKeys ...string,
) (map[string]float64, point.KVs) {
	if len(c.configuredTags) == 0 && len(c.regs) == 0 {
		return metrics, kvs
	}

	for metricKey, value := range metrics {
		fieldKey := c.ddTraceMetricKey(metricKey)
		if fieldKey == "" || kvs.Has(fieldKey) || stringInSlice(fieldKey, reservedKeys) {
			continue
		}

		kvs = kvs.Add(fieldKey, value)
		delete(metrics, metricKey)
	}

	return metrics, kvs
}

func stringInSlice(target string, values []string) bool {
	for _, value := range values {
		if target == value {
			return true
		}
	}

	return false
}

func (c *CustomTags) ddTraceMetricKey(metricKey string) string {
	if replaceKey, ok := c.configuredTags[metricKey]; ok {
		return replaceKey
	}

	for _, reg := range c.regs {
		if reg.MatchString(metricKey) {
			return strings.ReplaceAll(metricKey, ".", "_")
		}
	}

	return ""
}

func (c *CustomTags) DDTraceRegexKey(meta map[string]string) (map[string]string, point.KVs) {
	c.lock.RLock()
	defer c.lock.RUnlock()
	var kvs point.KVs
	for k, v := range meta {
		if k == "runtime-id" {
			kvs = kvs.AddTag("runtime_id", v).AddTag("runtime-id", v)
			delete(meta, k)
			continue
		}

		if k == "db.type" { // db 类型。
			kvs = kvs.AddTag("db_host", meta["peer.hostname"])
		}

		replace, ok := c.commonTags[k]
		if !ok {
			// 尝试从正则中匹配
			for _, tagsReg := range c.regs {
				if tagsReg.MatchString(k) {
					replace = strings.ReplaceAll(k, ".", "_")
					break
				}
			}
		}
		if replace != "" {
			if len(v) > 1024 {
				kvs = kvs.Set(replace, v)
			} else {
				kvs = kvs.SetTag(replace, v)
			}
			// 从 message 中删除 key.
			delete(meta, k)
		}
	}
	kvs = kvs.AddTag("sdk_name", "ddtrace")
	return meta, kvs
}
