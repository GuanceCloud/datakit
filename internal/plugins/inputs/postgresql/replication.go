// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

// Package postgresql collects PostgreSQL metrics.
package postgresql

import (
	"errors"
	"fmt"
	"slices"
)

// These queries follow Datadog's postgres replication queries. Aliases and
// numeric casts adapt its positional column mapping to DataKit's named fields.
// Read the role with each sample rather than reusing a role from an earlier
// query, which may precede a standby promotion.
const replicationStatsQuery = `
SELECT CASE WHEN pg_is_in_recovery() THEN 'standby' ELSE 'master' END AS replication_role,
    rep.application_name AS wal_app_name,
    rep.state AS wal_state, rep.sync_state AS wal_sync_state,
    host(rep.client_addr) AS wal_client_addr, slot.slot_name, slot.slot_type,
    GREATEST(0, age(rep.backend_xmin)) AS backend_xmin_age,
    pg_wal_lsn_diff(CASE WHEN pg_is_in_recovery() THEN pg_last_wal_receive_lsn()
        ELSE pg_current_wal_lsn() END, rep.sent_lsn)::double precision AS sent_lsn_delay,
    pg_wal_lsn_diff(CASE WHEN pg_is_in_recovery() THEN pg_last_wal_receive_lsn()
        ELSE pg_current_wal_lsn() END, rep.write_lsn)::double precision AS write_lsn_delay,
    pg_wal_lsn_diff(CASE WHEN pg_is_in_recovery() THEN pg_last_wal_receive_lsn()
        ELSE pg_current_wal_lsn() END, rep.flush_lsn)::double precision AS flush_lsn_delay,
    pg_wal_lsn_diff(CASE WHEN pg_is_in_recovery() THEN pg_last_wal_receive_lsn()
        ELSE pg_current_wal_lsn() END, rep.replay_lsn)::double precision AS replay_lsn_delay,
    GREATEST(0, EXTRACT(EPOCH FROM rep.write_lag))::double precision AS wal_write_lag,
    GREATEST(0, EXTRACT(EPOCH FROM rep.flush_lag))::double precision AS wal_flush_lag,
    GREATEST(0, EXTRACT(EPOCH FROM rep.replay_lag))::double precision AS wal_replay_lag
FROM pg_stat_replication AS rep
LEFT JOIN pg_replication_slots AS slot ON rep.pid = slot.active_pid`

const walReceiverQuery = `
WITH connected(c) AS (VALUES (1))
SELECT CASE WHEN pg_is_in_recovery() THEN 'standby' ELSE 'master' END AS replication_role,
    CASE WHEN status IS NULL THEN 'disconnected' ELSE status END AS status,
    c AS wal_receiver_connected,
    received_tli AS wal_receiver_received_timeline,
    EXTRACT(EPOCH FROM (clock_timestamp() - last_msg_send_time))::double precision
        AS wal_receiver_last_msg_send_age,
    EXTRACT(EPOCH FROM (clock_timestamp() - last_msg_receipt_time))::double precision
        AS wal_receiver_last_msg_receipt_age,
    EXTRACT(EPOCH FROM (clock_timestamp() - latest_end_time))::double precision
        AS wal_receiver_latest_end_age
FROM pg_stat_wal_receiver
RIGHT JOIN connected ON (true)`

// Keep the existing collector entry point and isolate failures between queries.
func (ipt *Input) getReplicationMetrics() error {
	var errs []error
	if err := ipt.getReplicationDelayMetrics(); err != nil {
		errs = append(errs, err)
	}
	if ipt.version.LessThan(*V100) {
		return errors.Join(errs...)
	}

	queries := []*queryCacheItem{
		{q: replicationStatsQuery, measurementInfo: replicationStatsMeasurement{}.Info()},
	}
	if !ipt.isAurora {
		queries = append(queries, &queryCacheItem{q: walReceiverQuery, measurementInfo: walReceiverMeasurement{}.Info()})
	}
	queries = slices.DeleteFunc(queries, func(q *queryCacheItem) bool {
		return slices.Contains(ipt.MetricExcludeList, q.measurementInfo.Name)
	})
	for _, query := range queries {
		if err := ipt.executeQuery(query); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", query.measurementInfo.Name, err))
		}
	}
	return errors.Join(errs...)
}

func (ipt *Input) getReplicationDelayMetrics() error {
	if ipt.isAurora || ipt.version.LessThan(*V91) {
		l.Debugf("skip unsupported replication delay query")
		return nil
	}

	cache, ok := ipt.metricQueryCache[ReplicationMetric]
	if !ok {
		query := ""
		if V100.LessThan(*ipt.version) || V100.Equal(*ipt.version) {
			query = `
SELECT CASE WHEN pg_last_wal_receive_lsn() IS NULL OR pg_last_wal_receive_lsn() = pg_last_wal_replay_lsn()
	THEN 0 ELSE GREATEST (0, EXTRACT (EPOCH FROM now() - pg_last_xact_replay_timestamp())) END::double precision AS replication_delay,
	abs(pg_wal_lsn_diff(pg_last_wal_receive_lsn(), pg_last_wal_replay_lsn()))::double precision AS replication_delay_bytes
         WHERE (SELECT pg_is_in_recovery())
`
		} else if V91.LessThan(*ipt.version) || V91.Equal(*ipt.version) {
			query = `
SELECT CASE WHEN pg_last_xlog_receive_location() IS NULL OR pg_last_xlog_receive_location() = pg_last_xlog_replay_location()
	THEN 0 ELSE GREATEST (0, EXTRACT (EPOCH FROM now() - pg_last_xact_replay_timestamp())) END::double precision AS replication_delay
`
			if V92.LessThan(*ipt.version) || V92.Equal(*ipt.version) {
				query += `,
	abs(pg_xlog_location_diff(pg_last_xlog_receive_location(), pg_last_xlog_replay_location()))::double precision AS replication_delay_bytes
`
			}

			query += " WHERE (SELECT pg_is_in_recovery())"
		}
		cache = &queryCacheItem{
			q:               query,
			measurementInfo: replicationMeasurement{}.Info(),
		}
		ipt.metricQueryCache[ReplicationMetric] = cache
		l.Infof("Query for metric [%s]: %s", cache.measurementInfo.Name, query)
	}

	return ipt.executeQuery(cache)
}
