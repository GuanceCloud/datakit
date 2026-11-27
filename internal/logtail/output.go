// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2026-present Guance, Inc.

package logtail

import (
	"encoding/json"
	"errors"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/gogo/protobuf/proto"
)

// Outputs is the normalized set of destinations for a log rule. Its zero value is logging.
type Outputs uint8

const (
	LoggingOnly Outputs = iota
	SecurityOnly
	Both
)

func ParseOutputs(names []string) (Outputs, error) {
	if names == nil {
		return LoggingOnly, nil
	}
	var logging, security bool
	for _, name := range names {
		switch name {
		case point.SLogging:
			logging = true
		case point.SSecurityLogging:
			security = true
		default:
			return LoggingOnly, errors.New("output_categories accepts only logging and security_logging")
		}
	}
	switch {
	case logging && security:
		return Both, nil
	case security:
		return SecurityOnly, nil
	case logging:
		return LoggingOnly, nil
	default:
		return LoggingOnly, errors.New("output_categories cannot be empty")
	}
}

func (o *Outputs) UnmarshalJSON(data []byte) error {
	var names []string
	if err := json.Unmarshal(data, &names); err != nil {
		return err
	}
	if names == nil {
		return errors.New("output_categories must be an array")
	}
	parsed, err := ParseOutputs(names)
	if err == nil {
		*o = parsed
	}
	return err
}

func (o Outputs) MarshalJSON() ([]byte, error) {
	switch o {
	case Both:
		return json.Marshal([]string{point.SLogging, point.SSecurityLogging})
	case SecurityOnly:
		return json.Marshal([]string{point.SSecurityLogging})
	case LoggingOnly:
		return json.Marshal([]string{point.SLogging})
	default:
		return nil, errors.New("invalid log outputs")
	}
}

// Feed transfers an independent batch to each configured destination.
func (o Outputs) Feed(pts []*point.Point, send func(point.Category, []*point.Point) error) error {
	if o == LoggingOnly {
		return send(point.Logging, pts)
	}
	if o == SecurityOnly {
		return send(point.SecurityLogging, pts)
	}
	// Feed owns the points even on error. Clone before either pipeline can mutate them.
	security := make([]*point.Point, len(pts))
	for i, pt := range pts {
		pb := new(point.PBPoint)
		proto.Merge(pb, pt.PBPoint())
		security[i] = point.WrapPB(nil, pb)
		if pt.HasFlag(point.Ppb) {
			security[i].SetFlag(point.Ppb)
		}
	}
	loggingErr := send(point.Logging, pts)
	return errors.Join(loggingErr, send(point.SecurityLogging, security))
}
