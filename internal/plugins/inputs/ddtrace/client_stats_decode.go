// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package ddtrace

import (
	"errors"
	"strings"

	"github.com/tinylib/msgp/msgp"
)

type statsDecodeBudget struct {
	buckets uint64
	entries uint64
}

// Preflight the wire structure without materializing typed slices. MaxInitLen
// only limits the codec's initial allocation; it does not cap subsequent growth.
func validateClientStats(body []byte) error {
	if len(body) > maxStatsBody {
		return errStatsLimit
	}
	if err := validateMsgpackStructure(body); err != nil {
		if errors.Is(err, errMsgpackStructureLimit) {
			return errStatsLimit
		}
		return err
	}
	var budget statsDecodeBudget
	rest, err := budget.object(body, 0)
	if err != nil {
		return err
	}
	if len(rest) != 0 {
		return errors.New("trailing stats data")
	}
	return nil
}

// level is the fixed payload -> bucket -> entry schema, not arbitrary wire depth.
func (budget *statsDecodeBudget) object(body []byte, level int) ([]byte, error) {
	if msgp.IsNil(body) {
		return msgp.ReadNilBytes(body)
	}
	count, body, err := msgp.ReadMapHeaderBytes(body)
	if err != nil {
		return body, err
	}
	var tags uint64
	for ; count > 0; count-- {
		var key []byte
		key, body, err = msgp.ReadMapKeyZC(body)
		if err != nil {
			return body, err
		}
		if len(key) > maxStatsString {
			return body, errStatsLimit
		}
		name := string(key)
		if level < 2 && strings.EqualFold(name, "Stats") {
			body, err = budget.array(body, level)
		} else if level == 2 && (strings.EqualFold(name, "PeerTags") || strings.EqualFold(name, "AdditionalMetricTags")) {
			body, err = statsTagArray(body, &tags)
		} else if statsStringField(name) {
			body, err = statsString(body)
		} else {
			// The generic structural pass already bounded depth and container sizes.
			body, err = msgp.Skip(body)
		}
		if err != nil {
			return body, err
		}
	}
	return body, nil
}

func (budget *statsDecodeBudget) array(body []byte, level int) ([]byte, error) {
	if msgp.IsNil(body) {
		return msgp.ReadNilBytes(body)
	}
	count, body, err := msgp.ReadArrayHeaderBytes(body)
	if err != nil {
		return body, err
	}
	if level == 0 {
		budget.buckets += uint64(count)
		if budget.buckets > maxStatsBuckets {
			return body, errStatsLimit
		}
	} else {
		budget.entries += uint64(count)
		if budget.entries > maxStatsEntries {
			return body, errStatsLimit
		}
	}
	for ; count > 0; count-- {
		body, err = budget.object(body, level+1)
		if err != nil {
			return body, err
		}
	}
	return body, nil
}

func statsTagArray(body []byte, tags *uint64) ([]byte, error) {
	if msgp.IsNil(body) {
		return msgp.ReadNilBytes(body)
	}
	count, body, err := msgp.ReadArrayHeaderBytes(body)
	if err != nil {
		return body, err
	}
	*tags += uint64(count)
	if *tags > maxStatsTags {
		return body, errStatsLimit
	}
	for ; count > 0; count-- {
		body, err = statsString(body)
		if err != nil {
			return body, err
		}
	}
	return body, nil
}

func statsString(body []byte) ([]byte, error) {
	if msgp.IsNil(body) {
		return msgp.ReadNilBytes(body)
	}
	var value []byte
	var err error
	if msgp.NextType(body) == msgp.BinType {
		value, body, err = msgp.ReadBytesZC(body)
	} else {
		value, body, err = msgp.ReadStringZC(body)
	}
	if err == nil && len(value) > maxStatsString {
		return body, errStatsLimit
	}
	return body, err
}

func statsStringField(name string) bool {
	for _, field := range []string{
		"RuntimeID", "Hostname", "Service", "Env", "Version", "Name", "Resource",
		"Type", "SpanKind", "HTTPMethod", "HTTPEndpoint", "GRPCStatusCode",
	} {
		if strings.EqualFold(name, field) {
			return true
		}
	}
	return false
}
