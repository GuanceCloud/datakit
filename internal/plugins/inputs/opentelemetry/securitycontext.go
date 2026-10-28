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
	securityContextEventName        = "event"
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
	ordinaryLogs         []*logs.ResourceLogs
	events               []*point.Point
	objects              []*point.Point
	completedInventories []securityContextInventoryKey
	rejected             int64
}

func (ipt *Input) parseLogBatch(resourceLogs []*logs.ResourceLogs, remoteIP string) securityContextBatch {
	processor := ipt.securityContextProcessor()
	return processor.parse(resourceLogs, ipt, remoteIP)
}

func (ipt *Input) feedLogBatch(resourceLogs []*logs.ResourceLogs, remoteIP string, started time.Time) (int64, string, error) {
	batch := ipt.parseLogBatch(resourceLogs, remoteIP)
	var securityContextFeedErr error

	if pts := ipt.parseLogRequest(batch.ordinaryLogs, remoteIP); len(pts) > 0 {
		if err := ipt.feeder.Feed(point.Logging, pts,
			dkio.WithSource(inputName),
			dkio.WithCollectCost(time.Since(started))); err != nil {
			log.Errorf("feed OpenTelemetry logging failed: %v", err)
		}
	}

	if len(batch.events) > 0 {
		if err := ipt.feeder.Feed(point.KeyEvent, batch.events,
			dkio.WithSource(dkio.FeedSource(inputName, securityContextSource)),
			dkio.WithCollectCost(time.Since(started))); err != nil {
			log.Errorf("feed Beacon security events failed: %v", err)
			securityContextPoints.WithLabelValues(point.KeyEvent.String(), "feed_error").Add(float64(len(batch.events)))
			securityContextFeedErr = errors.Join(securityContextFeedErr, err)
		} else {
			securityContextPoints.WithLabelValues(point.KeyEvent.String(), "sent").Add(float64(len(batch.events)))
		}
	}

	if len(batch.objects) > 0 {
		if err := ipt.feeder.Feed(point.CustomObject, batch.objects,
			dkio.WithSource(dkio.FeedSource(inputName, securityContextSBOMSource)),
			dkio.WithCollectCost(time.Since(started))); err != nil {
			log.Errorf("feed Beacon security objects failed: %v", err)
			securityContextPoints.WithLabelValues(point.CustomObject.String(), "feed_error").Add(float64(len(batch.objects)))
			ipt.securityContextProcessor().releaseInventories(batch.completedInventories)
			securityContextFeedErr = errors.Join(securityContextFeedErr, err)
		} else {
			securityContextPoints.WithLabelValues(point.CustomObject.String(), "sent").Add(float64(len(batch.objects)))
			ipt.securityContextProcessor().ackInventories(batch.completedInventories)
		}
	}

	message := ""
	if batch.rejected == 0 {
		if securityContextFeedErr == nil {
			return 0, "", nil
		}
	} else {
		message = "rejected malformed Beacon security log records"
	}
	if securityContextFeedErr != nil {
		return batch.rejected, message, fmt.Errorf("feed Beacon security data: %w", securityContextFeedErr)
	}
	return batch.rejected, message, nil
}

func (ipt *Input) retrySecurityContextInventories() {
	processor := ipt.securityContextProcessor()
	keys, points := processor.claimPendingInventories()
	if len(points) == 0 {
		return
	}
	started := time.Now()
	if err := ipt.feeder.Feed(point.CustomObject, points,
		dkio.WithSource(dkio.FeedSource(inputName, securityContextSBOMSource)),
		dkio.WithCollectCost(time.Since(started))); err != nil {
		securityContextPoints.WithLabelValues(point.CustomObject.String(), "feed_error").Add(float64(len(points)))
		processor.releaseInventories(keys)
		log.Errorf("retry Beacon security objects failed: count=%d: %v", len(points), err)
		return
	}
	securityContextPoints.WithLabelValues(point.CustomObject.String(), "sent").Add(float64(len(points)))
	processor.ackInventories(keys)
}

func (p *securityContextProcessor) parse(resourceLogs []*logs.ResourceLogs, ipt *Input, remoteIP string) securityContextBatch {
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
				parsed, err := parseSecurityContextRecord(resourceLogsItem.GetResource(), scopeLogs, record, source, p.now())
				if err != nil {
					batch.rejectRecord(source, err)
					continue
				}

				switch source {
				case securityContextSource:
					batch.events = append(batch.events, ipt.securityContextEventPoint(parsed, remoteIP))
					securityContextPoints.WithLabelValues(point.KeyEvent.String(), "generated").Inc()
					securityContextRecords.WithLabelValues(source, "accepted").Inc()
				case securityContextSBOMSource:
					pt, completedKey, err := p.securityContextObjectPoint(parsed, ipt, remoteIP)
					if err != nil {
						batch.rejectRecord(source, err)
						continue
					}
					if pt != nil {
						batch.objects = append(batch.objects, pt)
					}
					if completedKey != nil {
						batch.completedInventories = append(batch.completedInventories, *completedKey)
					}
					securityContextRecords.WithLabelValues(source, "accepted").Inc()
				}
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
