// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package opentelemetry

import (
	"errors"
	"fmt"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	logs "github.com/GuanceCloud/tracing-protos/opentelemetry-gen-go/logs/v1"

	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
)

const (
	securityContextSource           = "beacon_security"
	securityContextSBOMSource       = "beacon_security_sbom"
	securityContextScope            = "io.beacon.security"
	securityContextSchemaVersion    = 2
	securityContextObjectClass      = "tracing_service"
	securityContextFindingEvent     = "beacon.security.finding"
	securityContextInventoryEvent   = "beacon.security.sbom.inventory"
	securityContextCacheTTL         = 10 * time.Minute
	securityContextObjectTTL        = time.Hour
	securityContextMaxAssemblies    = 128
	securityContextMaxObjects       = 1024
	securityContextMaxParts         = 512
	securityContextMaxInventorySize = 16 * 1024 * 1024
	securityContextMaxCacheSize     = 100 * 1024 * 1024
)

type securityContextBatch struct {
	ordinaryLogs []*logs.ResourceLogs
	events       []*point.Point
	rejected     int64
}

func (ipt *Input) feedLogBatch(resourceLogs []*logs.ResourceLogs, remoteIP string, started time.Time) (int64, string, error) {
	var securityContextFeedErr error
	batch := ipt.walkLogBatch(resourceLogs, remoteIP, func(pt *point.Point, _ securityContextInventoryKey) bool {
		err := ipt.feeder.Feed(point.CustomObject, []*point.Point{pt},
			dkio.WithSource(dkio.FeedSource(inputName, securityContextSBOMSource)),
			dkio.WithCollectCost(time.Since(started)))
		if err != nil {
			log.Errorf("feed Beacon security object failed: %v", err)
			securityContextPoints.WithLabelValues(point.CustomObject.String(), "feed_error").Inc()
			securityContextFeedErr = errors.Join(securityContextFeedErr, err)
			return false
		}
		securityContextPoints.WithLabelValues(point.CustomObject.String(), "sent").Inc()
		return true
	})

	if pts := ipt.parseLogRequest(batch.ordinaryLogs, remoteIP); len(pts) > 0 {
		if err := ipt.feeder.Feed(point.Logging, pts,
			dkio.WithSource(inputName),
			dkio.WithCollectCost(time.Since(started))); err != nil {
			log.Errorf("feed OpenTelemetry logging failed: %v", err)
		}
	}

	if len(batch.events) > 0 {
		if err := ipt.feeder.Feed(point.SecurityLogging, batch.events,
			dkio.WithSource(dkio.FeedSource(inputName, securityContextSource)),
			dkio.WithCollectCost(time.Since(started))); err != nil {
			log.Errorf("feed Beacon security logs failed: %v", err)
			securityContextPoints.WithLabelValues(point.SecurityLogging.String(), "feed_error").Add(float64(len(batch.events)))
			securityContextFeedErr = errors.Join(securityContextFeedErr, err)
		} else {
			securityContextPoints.WithLabelValues(point.SecurityLogging.String(), "sent").Add(float64(len(batch.events)))
		}
	}

	message := ""
	if batch.rejected > 0 {
		message = "rejected malformed Beacon security log records"
	}
	if securityContextFeedErr != nil {
		return batch.rejected, message, fmt.Errorf("feed Beacon security data: %w", securityContextFeedErr)
	}
	return batch.rejected, message, nil
}

func (ipt *Input) walkLogBatch(resourceLogs []*logs.ResourceLogs, remoteIP string, onInventory func(*point.Point, securityContextInventoryKey) bool) securityContextBatch {
	var batch securityContextBatch
	for _, resourceLogsItem := range resourceLogs {
		if resourceLogsItem == nil {
			continue
		}

		normalResource := &logs.ResourceLogs{
			Resource:  resourceLogsItem.GetResource(),
			SchemaUrl: resourceLogsItem.GetSchemaUrl(),
		}
		for _, scopeLogs := range resourceLogsItem.GetScopeLogs() {
			if scopeLogs == nil {
				continue
			}
			normalScope := &logs.ScopeLogs{
				Scope:     scopeLogs.GetScope(),
				SchemaUrl: scopeLogs.GetSchemaUrl(),
			}

			for _, record := range scopeLogs.GetLogRecords() {
				source, matched := securityContextSourceFromAttributes(record.GetAttributes())
				if !matched {
					normalScope.LogRecords = append(normalScope.LogRecords, record)
					continue
				}

				securityContextRecords.WithLabelValues(source, "received").Inc()
				parsed, err := parseSecurityContextRecord(resourceLogsItem.GetResource(), scopeLogs, record, source)
				if err != nil {
					batch.rejectRecord(source, err)
					continue
				}

				switch source {
				case securityContextSource:
					batch.events = append(batch.events, ipt.securityContextEventPoint(parsed, remoteIP))
					securityContextPoints.WithLabelValues(point.SecurityLogging.String(), "generated").Inc()
				case securityContextSBOMSource:
					if err := ipt.securityContextProcessor().handleInventory(parsed, ipt, remoteIP, onInventory); err != nil {
						batch.rejectRecord(source, err)
						continue
					}
				}
				securityContextRecords.WithLabelValues(source, "accepted").Inc()
			}

			if len(normalScope.GetLogRecords()) > 0 {
				normalResource.ScopeLogs = append(normalResource.ScopeLogs, normalScope)
			}
		}
		if len(normalResource.GetScopeLogs()) > 0 {
			batch.ordinaryLogs = append(batch.ordinaryLogs, normalResource)
		}
	}
	return batch
}

func (batch *securityContextBatch) rejectRecord(source string, err error) {
	batch.rejected++
	reason := securityContextErrorLabel(err)
	securityContextRecords.WithLabelValues(source, reason).Inc()
	securityContextRejectedRecords.WithLabelValues(source, reason).Inc()
	// Only log bounded labels controlled by this package. Beacon security bodies and
	// identifiers may contain source code, URLs, SQL, or other sensitive user data.
	log.Warnf("reject Beacon security record: source=%s reason=%s", source, reason)
}
