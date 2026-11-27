// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package dataway

import (
	"bytes"
	"net/url"
	"slices"
	"strings"
	sync "sync"

	"github.com/GuanceCloud/cliutils/point"
)

var grouperPool sync.Pool

type groupedPoints struct {
	points []*point.Point
}

type ptGrouper struct {
	pt  *point.Point
	cat point.Category

	fields   [][]byte
	fieldBuf []byte
	keyBuf   []byte
	safe     bool

	extKVs     [][2]string
	groupedPts map[string]*groupedPoints
}

func getGrouper() *ptGrouper {
	if x := grouperPool.Get(); x == nil {
		return &ptGrouper{
			groupedPts: map[string]*groupedPoints{},
		}
	} else {
		return x.(*ptGrouper)
	}
}

func (g *ptGrouper) reset() {
	g.pt = nil
	g.cat = point.UnknownCategory
	g.extKVs = g.extKVs[:0]

	// Pools should not retain a large batch's keys or scratch buffers indefinitely.
	clear(g.fields[:cap(g.fields)])
	g.fields = g.fields[:0]
	if cap(g.fields) > 128 {
		g.fields = nil
	}
	if cap(g.fieldBuf) > 64<<10 {
		g.fieldBuf = nil
	}
	if cap(g.keyBuf) > 64<<10 {
		g.keyBuf = nil
	}
	g.fieldBuf = g.fieldBuf[:0]
	g.keyBuf = g.keyBuf[:0]
	g.safe = false

	if len(g.groupedPts) > 1024 {
		g.groupedPts = make(map[string]*groupedPoints)
	} else {
		for k := range g.groupedPts {
			delete(g.groupedPts, k)
		}
	}
}

func putGrouper(g *ptGrouper) {
	g.reset()
	grouperPool.Put(g)
}

func (g *ptGrouper) setExtraKVs() {
	g.extKVs = append(g.extKVs, [2]string{"category", g.cat.String()})

	switch g.cat {
	case
		point.Logging,
		point.ObjectChange, // Deprecated.
		point.DialTesting,
		point.Network,
		point.KeyEvent,
		point.RUM:

		// set measurement name as tag `source'
		g.extKVs = append(g.extKVs, [2]string{"source", g.pt.Name()})

	case point.SecurityLogging:
		if _, ok := g.pt.Get("source").(string); !ok {
			g.extKVs = append(g.extKVs, [2]string{"source", g.pt.Name()})
		}

	case
		point.Tracing,
		point.Security,
		point.Profiling:
		// using measurement name as tag `service'.

	case point.Metric, point.MetricDeprecated:
		// set measurement name as tag `measurement'
		g.extKVs = append(g.extKVs, [2]string{"measurement", g.pt.Name()})

	case point.Object, point.CustomObject:
		// set measurement name as tag `class'
		g.extKVs = append(g.extKVs, [2]string{"class", g.pt.Name()})

	case point.ExecutionLog, point.LLM, point.AgentLLM, point.DynamicDWCategory, point.UnknownCategory, point.CloudBilling:
		// pass
	}
}

// SinkHeaderValueFromTags generate HTTP header value of key X-Global-Tags from tags.
func SinkHeaderValueFromTags(tags, globalTags map[string]string, customerKeys []string) string {
	return sinkHeaderValueFromTags(tags, globalTags, customerKeys, false)
}

func sinkHeaderValueFromTags(tags, globalTags map[string]string, customerKeys []string, safe bool) string {
	if len(globalTags) == 0 && len(customerKeys) == 0 {
		return ""
	}

	if len(tags) == 0 {
		return ""
	}

	g := getGrouper()
	defer putGrouper(g)

	g.safe = safe

	var arr []string

	for k, v := range tags {
		if x := g.getGroupValue(k, v, globalTags, customerKeys); x != "" {
			arr = append(arr, x)
		}
	}

	if len(arr) == 0 {
		return ""
	}

	return strings.Join(arr, ",")
}

func (g *ptGrouper) getGroupValue(k, v string,
	globalTags map[string]string,
	customerKeys []string,
) string {
	if !groupKeySelected(k, globalTags, customerKeys) {
		return ""
	}
	if g.safe {
		return url.QueryEscape(k) + "=" + url.QueryEscape(v)
	}
	return k + "=" + v
}

func groupKeySelected(k string, globalTags map[string]string, customerKeys []string) bool {
	if _, ok := globalTags[k]; ok {
		return true
	}
	for _, key := range customerKeys {
		if k == key {
			return true
		}
	}
	return false
}

func (g *ptGrouper) appendGroupValue(dst []byte, k, v string) []byte {
	if g.safe {
		k, v = url.QueryEscape(k), url.QueryEscape(v)
	}
	dst = append(dst, k...)
	dst = append(dst, '=')
	return append(dst, v...)
}

// sinkHeaderBytes returns scratch storage valid until the next point is grouped.
func (g *ptGrouper) sinkHeaderBytes(globalTags map[string]string, customerKeys []string) []byte {
	g.fields = g.fields[:0]
	g.fieldBuf = g.fieldBuf[:0]
	g.keyBuf = g.keyBuf[:0]
	if len(globalTags) == 0 && len(customerKeys) == 0 {
		return nil
	}

	g.setExtraKVs()

	for _, kv := range g.pt.KVs() {
		switch kv.Val.(type) {
		case *point.Field_S: // only accept key-value from string-type KVs
			if groupKeySelected(kv.Key, globalTags, customerKeys) {
				start := len(g.fieldBuf)
				g.fieldBuf = g.appendGroupValue(g.fieldBuf, kv.Key, kv.GetS())
				g.fields = append(g.fields, g.fieldBuf[start:])
			}
		default: // ignored
		}
	}

	// Point KV order must not split identical routes. Keep built-in KVs after
	// point KVs to preserve precedence when their keys conflict.
	slices.SortFunc(g.fields, bytes.Compare)
	for i, field := range g.fields {
		if i > 0 {
			g.keyBuf = append(g.keyBuf, ',')
		}
		g.keyBuf = append(g.keyBuf, field...)
	}

	for _, ekv := range g.extKVs {
		if groupKeySelected(ekv[0], globalTags, customerKeys) {
			if len(g.keyBuf) > 0 {
				g.keyBuf = append(g.keyBuf, ',')
			}
			g.keyBuf = g.appendGroupValue(g.keyBuf, ekv[0], ekv[1])
		}
	}

	return g.keyBuf
}
