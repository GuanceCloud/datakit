// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package container

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/GuanceCloud/cliutils/point"
)

const (
	defaultCloudLogMetadataItemBytes  = 4 * 1024
	defaultCloudLogMetadataTotalBytes = 16 * 1024
	maxCloudLogMetadataItemBytes      = 64 * 1024
	maxCloudLogMetadataTotalBytes     = 256 * 1024
	// Five fixed groups and four fixed reasons fit in this reservation, even
	// after the marker JSON string is escaped in the outer field map.
	cloudLogMetadataMarkerBytes = 1024
	cloudLogMetadataOmitted     = "gcp_metadata_omitted"
)

func (ipt *Input) normalizeCloudLogMetadataLimits() {
	if ipt.GCPCloudLoggingMetadataMaxItemBytes <= 0 {
		ipt.GCPCloudLoggingMetadataMaxItemBytes = defaultCloudLogMetadataItemBytes
	}
	ipt.GCPCloudLoggingMetadataMaxItemBytes = min(ipt.GCPCloudLoggingMetadataMaxItemBytes, maxCloudLogMetadataItemBytes)
	if ipt.GCPCloudLoggingMetadataMaxTotalBytes <= 0 {
		ipt.GCPCloudLoggingMetadataMaxTotalBytes = defaultCloudLogMetadataTotalBytes
	}
	ipt.GCPCloudLoggingMetadataMaxTotalBytes = max(2*cloudLogMetadataMarkerBytes,
		min(ipt.GCPCloudLoggingMetadataMaxTotalBytes, maxCloudLogMetadataTotalBytes))
}

type cloudLogMetadataBuilder struct {
	kvs                             point.KVs
	itemLimit, budget, used, fields int
	omitted                         map[string][]string
}

func buildCloudLogMetadata(entry *cloudLogEntry, ipt *Input, kvs point.KVs) point.KVs {
	b := cloudLogMetadataBuilder{
		kvs: kvs, itemLimit: ipt.GCPCloudLoggingMetadataMaxItemBytes,
		budget: ipt.GCPCloudLoggingMetadataMaxTotalBytes - cloudLogMetadataMarkerBytes,
		used:   2, omitted: map[string][]string{},
	}
	b.scalar("gcp_trace", "trace", entry.Trace, "string")
	b.scalar("gcp_span_id", "span_id", entry.SpanID, "string")
	b.scalar("gcp_trace_sampled", "trace_sampled", entry.TraceSampled, "bool")
	b.object("gcp_log_labels", "labels", entry.Labels, ipt.GCPCloudLoggingLabelKeys)
	b.object("gcp_http_request", "http_request", entry.HTTPRequest, ipt.GCPCloudLoggingHTTPFields)
	if len(b.omitted) != 0 && b.kvs.Get(cloudLogMetadataOmitted) == nil {
		b.kvs = b.kvs.Add(cloudLogMetadataOmitted, string(metadataJSON(b.omitted)))
	}
	return b.kvs
}

func (b *cloudLogMetadataBuilder) omit(group, reason string) {
	for _, existing := range b.omitted[group] {
		if existing == reason {
			return
		}
	}
	b.omitted[group] = append(b.omitted[group], reason)
}

func metadataPresent(raw json.RawMessage) bool {
	return len(raw) != 0 && !bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

// Only strings, booleans, validated JSON numbers and maps of those values reach
// this encoder. Disabling HTML escaping preserves searchable URLs and labels.
func metadataJSON(value any) []byte {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil
	}
	return bytes.TrimSuffix(buffer.Bytes(), []byte{'\n'})
}

func (b *cloudLogMetadataBuilder) fieldCost(name string, valueBytes int) int {
	cost := len(metadataJSON(name)) + 1 + valueBytes
	if b.fields != 0 {
		cost++
	}
	return cost
}

func (b *cloudLogMetadataBuilder) scalar(name, group string, raw json.RawMessage, kind string) {
	if !metadataPresent(raw) {
		return
	}
	if b.kvs.Get(name) != nil {
		b.omit(group, "field_conflict")
		return
	}
	value, ok := metadataValue(raw, kind)
	if !ok {
		b.omit(group, "invalid_type")
		return
	}
	encoded := metadataJSON(value)
	cost := b.fieldCost(name, len(encoded))
	if len(metadataJSON(name))+1+len(encoded) > b.itemLimit {
		b.omit(group, "item_too_large")
		return
	}
	if b.used+cost > b.budget {
		b.omit(group, "total_too_large")
		return
	}
	b.used += cost
	b.fields++
	b.kvs = b.kvs.Add(name, value)
}

func (b *cloudLogMetadataBuilder) object(name, group string, raw json.RawMessage, allowed []string) {
	if len(allowed) == 0 || !metadataPresent(raw) {
		return
	}
	if b.kvs.Get(name) != nil {
		b.omit(group, "field_conflict")
		return
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(raw, &members); err != nil {
		b.omit(group, "invalid_type")
		return
	}
	var object strings.Builder
	object.WriteByte('{')
	seen := make(map[string]bool, len(allowed))
	count := 0
	for _, key := range allowed {
		if seen[key] {
			continue
		}
		seen[key] = true
		rawValue, exists := members[key]
		if !exists {
			continue
		}
		kind := "string"
		if group == "http_request" {
			kind = cloudHTTPMetadataKind(key)
		}
		if kind == "" {
			continue
		}
		value, ok := metadataValue(rawValue, kind)
		if !ok {
			b.omit(group, "invalid_type")
			continue
		}
		member := append(metadataJSON(key), ':')
		member = append(member, metadataJSON(value)...)
		if len(member) > b.itemLimit {
			b.omit(group, "item_too_large")
			continue
		}
		// The object is itself a string field. Count its outer JSON escaping
		// incrementally, rather than re-encoding the entire object per member.
		cost := len(metadataJSON(string(member))) - 2
		if count == 0 {
			cost += b.fieldCost(name, len(`"{}"`))
		} else {
			cost++
		}
		if b.used+cost > b.budget {
			b.omit(group, "total_too_large")
			continue
		}
		b.used += cost
		if count == 0 {
			b.fields++
		} else {
			object.WriteByte(',')
		}
		object.Write(member)
		count++
	}
	object.WriteByte('}')
	if count != 0 {
		b.kvs = b.kvs.Add(name, object.String())
	}
}

func metadataValue(raw json.RawMessage, kind string) (any, bool) {
	if !metadataPresent(raw) {
		return nil, false
	}
	switch kind {
	case "string":
		var value string
		if err := json.Unmarshal(raw, &value); err == nil {
			return value, true
		}
	case "bool":
		var value bool
		if err := json.Unmarshal(raw, &value); err == nil {
			return value, true
		}
	case "int32", "int64":
		text := strings.TrimSpace(string(raw))
		quoted := len(text) > 0 && text[0] == '"'
		if quoted {
			if kind != "int64" {
				return nil, false
			}
			if err := json.Unmarshal(raw, &text); err != nil {
				return nil, false
			}
		}
		bits := 64
		if kind == "int32" {
			bits = 32
		}
		if _, err := strconv.ParseInt(text, 10, bits); err == nil {
			if quoted {
				return text, true
			}
			return json.Number(text), true
		}
	}
	return nil, false
}

func cloudHTTPMetadataKind(key string) string {
	switch key {
	case "requestMethod", "requestUrl", "userAgent", "remoteIp", "serverIp", "referer", "latency", "protocol":
		return "string"
	case "cacheLookup", "cacheHit", "cacheValidatedWithOriginServer":
		return "bool"
	case "requestSize", "responseSize", "cacheFillBytes":
		return "int64"
	case "status":
		return "int32"
	default:
		return ""
	}
}
