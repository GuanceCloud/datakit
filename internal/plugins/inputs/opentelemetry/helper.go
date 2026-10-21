// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package opentelemetry

import (
	"github.com/GuanceCloud/cliutils/point"
	common "github.com/GuanceCloud/tracing-protos/opentelemetry-gen-go/common/v1"
)

// selectAttrs extract common attrs as kvs, non-common attrs are merged.
func (ipt *Input) selectAttrs(atts []*common.KeyValue) (kvs point.KVs, merged []*common.KeyValue) {
	for _, v := range atts {
		if v == nil { // the attribute may have been dropped by ipt.CleanMessage
			continue
		}
		replaceKey := ipt.customTagsX.OTELRegexKey(v.Key, ipt.CustomerTagsAll)
		if replaceKey == "" {
			merged = append(merged, v)
			continue
		}

		if kv, ok := traceAttrKV(v, replaceKey); ok {
			kvs = kvs.SetKV(kv)
		} else {
			merged = append(merged, v)
		}
	}

	return kvs, merged
}

func getDBHost(atts []*common.KeyValue) string {
	var isDB bool
	host := ""
	for _, v := range atts {
		if v == nil {
			continue
		}
		if v.Key == "db.system" || v.Key == "db.system.name" {
			isDB = true
		}
		if v.Key == "net.peer.name" || v.Key == "server.address" {
			host = v.Value.GetStringValue()
		}
	}
	if !isDB {
		return ""
	}

	return host
}
