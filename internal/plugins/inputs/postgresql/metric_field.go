// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package postgresql

import (
	"github.com/GuanceCloud/cliutils/point"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
)

type relationMetric struct {
	name            string
	query           string
	measurementInfo *inputs.MeasurementInfo
	schemaField     string
}

var relationMetrics = []relationMetric{
	// pg_class stores metadata for the entire database cluster,
	// but query results are restricted by the currently connected database.
	{
		name: "lock metrics",
		query: `
	SELECT mode,
				locktype,
				pn.nspname AS schema,
				pd.datname AS db,
				pc.relname AS table,
				count(*) AS lock_count
	FROM pg_locks l
	JOIN pg_database pd ON (l.database = pd.oid)
	JOIN pg_class pc ON (l.relation = pc.oid)
	LEFT JOIN pg_namespace pn ON (pn.oid = pc.relnamespace)
	WHERE %s
		AND l.mode IS NOT NULL
		AND pc.relname NOT LIKE 'pg^_%%%%' ESCAPE '^'
	GROUP BY pd.datname, pc.relname, pn.nspname, locktype, mode
		`,
		measurementInfo: lockMeasurement{}.Info(),
		schemaField:     "nspname",
	},
	// pg_stat_user_tables is a database-specific view that only shows statistics for user tables in the currently connected database.
	// Results will change when switching databases.
	{
		name: "stat metrics",
		query: `
SELECT relname AS table,schemaname AS schema, *
FROM pg_stat_user_tables
WHERE %s
		`,
		schemaField:     "schemaname",
		measurementInfo: statMeasurement{}.Info(),
	},
	// pg_stat_user_indexes is a database-specific view that only shows statistics for user indexes in the currently connected database.
	{
		name: "index metrics",
		query: `
SELECT relname AS table,
			schemaname AS schema,
			indexrelname AS pg_index,
			idx_scan, idx_tup_read, idx_tup_fetch
FROM pg_stat_user_indexes
WHERE %s
		`,
		schemaField:     "schemaname",
		measurementInfo: indexMeasurement{}.Info(),
	},
	{
		name: "size metrics",
		query: `
	SELECT current_database() as db,
       s.schemaname as schema, s.table, s.partition_of,
       s.relpages, s.reltuples, s.relallvisible,
       s.relation_size + s.toast_size as table_size,
       s.relation_size,
       s.index_size,
       s.toast_size,
       s.relation_size + s.index_size + s.toast_size as total_size
FROM
    (SELECT
      N.nspname as schemaname,
      relname as table,
      I.inhparent::regclass::text AS partition_of,
      C.relpages, C.reltuples, C.relallvisible,
      pg_relation_size(C.oid) as relation_size,
      CASE WHEN C.relhasindex THEN pg_indexes_size(C.oid) ELSE 0 END as index_size,
      CASE WHEN C.reltoastrelid > 0 THEN pg_relation_size(C.reltoastrelid) ELSE 0 END as toast_size
    FROM pg_class C
    LEFT JOIN pg_namespace N ON (N.oid = C.relnamespace)
    LEFT JOIN pg_inherits I ON (I.inhrelid = C.oid)
    WHERE NOT (nspname = ANY('{{pg_catalog,information_schema}}')) AND
      relkind = 'r' AND
	%s LIMIT 300) as s
		`,
		schemaField:     "nspname",
		measurementInfo: sizeMeasurement{}.Info(),
	},
	// pg_statio_user_tables is a system view in PostgreSQL focused on I/O statistics for user-defined tables (excluding system tables).
	{
		name: "statio metrics",
		query: `
SELECT relname AS table,
			schemaname AS schema,
			heap_blks_read, heap_blks_hit, idx_blks_read, idx_blks_hit, toast_blks_read, toast_blks_hit, tidx_blks_read, tidx_blks_hit
FROM pg_statio_user_tables
WHERE %s
		`,
		schemaField:     "schemaname",
		measurementInfo: statIOMeasurement{}.Info(),
	},
}

type inputMeasurement struct {
	name   string
	tags   map[string]string
	fields map[string]interface{}
	ipt    *Input
}

// Point implement MeasurementV2.
func (m *inputMeasurement) Point() *point.Point {
	opts := append(point.DefaultMetricOptions(), point.WithExtraTags(m.ipt.mergedTags))

	return point.NewPoint(m.name,
		append(point.NewTags(m.tags), point.NewKVs(m.fields)...),
		opts...)
}

//nolint:lll
func (m inputMeasurement) Info() *inputs.MeasurementInfo {
	return &inputs.MeasurementInfo{
		Name:   inputName,
		Desc:   "PostgreSQL database metrics collected from pg_stat_database and related catalog views.",
		DescZh: "从 pg_stat_database 及相关系统目录视图采集的 PostgreSQL 数据库指标。",
		Cat:    point.Metric,
		Fields: map[string]interface{}{
			"numbackends":              &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The number of active connections to this database."},
			"xact_commit":              &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The number of transactions that have been committed in this database."},
			"xact_rollback":            &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The number of transactions that have been rolled back in this database."},
			"blks_read":                &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The number of disk blocks read in this database."},
			"blks_hit":                 &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The number of times disk blocks were found in the buffer cache, preventing the need to read from the database."},
			"tup_returned":             &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The number of rows returned by queries in this database."},
			"tup_fetched":              &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The number of rows fetched by queries in this database."},
			"tup_inserted":             &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The number of rows inserted by queries in this database."},
			"tup_updated":              &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The number of rows updated by queries in this database."},
			"tup_deleted":              &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The number of rows deleted by queries in this database."},
			"deadlocks":                &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The number of deadlocks detected in this database."},
			"temp_bytes":               &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The amount of data written to temporary files by queries in this database."},
			"temp_files":               &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The number of temporary files created by queries in this database."},
			"xact_commit_rate":         &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Transactions committed per second in this database."},
			"xact_rollback_rate":       &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Transactions rolled back per second in this database."},
			"blks_read_rate":           &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Disk blocks read per second in this database."},
			"blks_hit_rate":            &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Buffer cache hits per second in this database."},
			"tup_returned_rate":        &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Rows returned per second in this database."},
			"tup_fetched_rate":         &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Rows fetched per second in this database."},
			"tup_inserted_rate":        &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Rows inserted per second in this database."},
			"tup_updated_rate":         &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Rows updated per second in this database."},
			"tup_deleted_rate":         &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Rows deleted per second in this database."},
			"deadlocks_rate":           &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Deadlocks detected per second in this database."},
			"temp_bytes_rate":          &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.BytesPerSec, Desc: "Bytes written to temporary files per second in this database."},
			"temp_files_rate":          &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Temporary files created per second in this database."},
			"database_size":            &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The disk space used by this database."},
			"wraparound":               &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The number of transactions that can occur until a transaction wraparound."},
			"session_time":             &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Count, Unit: inputs.NCount, Desc: "Time spent by database sessions in this database, in milliseconds."},
			"active_time":              &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Count, Unit: inputs.NCount, Desc: "Time spent executing SQL statements in this database, in milliseconds."},
			"idle_in_transaction_time": &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Count, Unit: inputs.NCount, Desc: "Time spent idling while in a transaction in this database, in milliseconds."},
			"sessions":                 &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Total number of sessions established to this database."},
			"sessions_abandoned":       &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Number of database sessions to this database that were terminated because connection to the client was lost."},
			"sessions_fatal":           &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Number of database sessions to this database that were terminated by fatal errors."},
			"sessions_killed":          &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Number of database sessions to this database that were terminated by operator intervention."},
		},
		Tags: map[string]interface{}{
			"server": inputs.NewTagInfo("The address of the server. The value is `host:port`"),
			"db":     inputs.NewTagInfo("The database name"),
		},
	}
}

type functionMeasurement struct {
	inputMeasurement
}

//nolint:lll
var functionMeasurementInfo = &inputs.MeasurementInfo{
	Name:   "postgresql_function",
	Desc:   "Enabled with `collect_function_metrics`. The metrics related to PostgreSQL functions are derived from the `pg_stat_user_functions` system view([:octicons-tag-24: Version-1.85.0](../datakit/changelog-2025.md#cl-1.85.0)).",
	DescZh: "启用 collect_function_metrics 后采集的 PostgreSQL 函数相关指标，来源于 pg_stat_user_functions 系统视图。",
	Cat:    point.Metric,
	Fields: map[string]interface{}{
		"function_calls":      &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "The number of times this function has been called."},
		"function_total_time": &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Total time spent in this function, in milliseconds."},
		"function_self_time":  &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Time spent in this function, not including time spent in called functions, in milliseconds."},
	},
	Tags: map[string]interface{}{
		"server":   inputs.NewTagInfo("The address of the server. The value is `host:port`"),
		"db":       inputs.NewTagInfo("The database name"),
		"schema":   inputs.NewTagInfo("The schema name"),
		"function": inputs.NewTagInfo("The function name"),
	},
}

func (m functionMeasurement) Info() *inputs.MeasurementInfo {
	return functionMeasurementInfo
}

type lockMeasurement struct {
	inputMeasurement
}

func (m lockMeasurement) Info() *inputs.MeasurementInfo {
	return &inputs.MeasurementInfo{
		Name:   "postgresql_lock",
		Desc:   "PostgreSQL relation lock metrics collected from pg_locks joined with database and relation catalogs.",
		DescZh: "从 pg_locks 关联数据库与关系系统目录采集的 PostgreSQL 关系锁指标。",
		Cat:    point.Metric,
		Fields: map[string]interface{}{
			"lock_count": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.NCount,
				Desc:     "The number of locks active for this database.",
			},
		},
		Tags: map[string]interface{}{
			"db":       inputs.NewTagInfo("The database name"),
			"server":   inputs.NewTagInfo("The address of the server. The value is `host:port`"),
			"table":    inputs.NewTagInfo("The table name"),
			"schema":   inputs.NewTagInfo("The schema name"),
			"locktype": inputs.NewTagInfo("The lock type"),
			"mode":     inputs.NewTagInfo("The lock mode"),
		},
	}
}

type statMeasurement struct {
	inputMeasurement
}

func (m statMeasurement) Info() *inputs.MeasurementInfo {
	return &inputs.MeasurementInfo{
		Name:   "postgresql_stat",
		Desc:   "PostgreSQL user table statistics collected from pg_stat_user_tables.",
		DescZh: "从 pg_stat_user_tables 采集的 PostgreSQL 用户表统计指标。",
		Cat:    point.Metric,
		Fields: map[string]interface{}{
			"seq_scan": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.NCount,
				Desc:     "The number of sequential scans initiated on this table.",
			},
			"seq_tup_read": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.NCount,
				Desc:     "The number of live rows fetched by sequential scans.",
			},
			"idx_scan": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.NCount,
				Desc:     "The number of index scans initiated on this table, tagged by index.",
			},
			"idx_tup_fetch": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.NCount,
				Desc:     "The number of live rows fetched by index scans.",
			},
			"n_tup_ins": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.NCount,
				Desc:     "The number of rows inserted by queries in this database.",
			},
			"n_tup_upd": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.NCount,
				Desc:     "The number of rows updated by queries in this database.",
			},
			"n_tup_del": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.NCount,
				Desc:     "The number of rows deleted by queries in this database.",
			},
			"n_tup_hot_upd": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.NCount,
				Desc:     "The number of rows HOT updated, meaning no separate index update was needed.",
			},
			"n_live_tup": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.NCount,
				Desc:     "The estimated number of live rows.",
			},
			"n_dead_tup": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.NCount,
				Desc:     "The estimated number of dead rows.",
			},
			"vacuum_count": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.NCount,
				Desc:     "The number of times this table has been manually vacuumed.",
			},
			"autovacuum_count": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.NCount,
				Desc:     "The number of times this table has been vacuumed by the `autovacuum` daemon.",
			},
			"analyze_count": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.NCount,
				Desc:     "The number of times this table has been manually analyzed.",
			},
			"autoanalyze_count": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.NCount,
				Desc:     "The number of times this table has been analyzed by the `autovacuum` daemon.",
			},
		},
		Tags: map[string]interface{}{
			"server": inputs.NewTagInfo("The address of the server. The value is `host:port`"),
			"db":     inputs.NewTagInfo("The database name"),
			"table":  inputs.NewTagInfo("The table name"),
			"schema": inputs.NewTagInfo("The schema name"),
		},
	}
}

type indexMeasurement struct {
	inputMeasurement
}

func (m indexMeasurement) Info() *inputs.MeasurementInfo {
	return &inputs.MeasurementInfo{
		Name:   "postgresql_index",
		Desc:   "PostgreSQL user index statistics collected from pg_stat_user_indexes.",
		DescZh: "从 pg_stat_user_indexes 采集的 PostgreSQL 用户索引统计指标。",
		Cat:    point.Metric,
		Fields: map[string]interface{}{
			"idx_scan": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.NCount,
				Desc:     "The number of index scans initiated on this table, tagged by index.",
			},
			"idx_tup_read": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.NCount,
				Desc:     "The number of index entries returned by scans on this index.",
			},
			"idx_tup_fetch": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.NCount,
				Desc:     "The number of live rows fetched by index scans.",
			},
		},
		Tags: map[string]interface{}{
			"table":    inputs.NewTagInfo("The table name"),
			"db":       inputs.NewTagInfo("The database name"),
			"server":   inputs.NewTagInfo("The address of the server. The value is `host:port`"),
			"schema":   inputs.NewTagInfo("The schema name"),
			"pg_index": inputs.NewTagInfo("The index name"),
		},
	}
}

type sizeMeasurement struct {
	inputMeasurement
}

func (m sizeMeasurement) Info() *inputs.MeasurementInfo {
	return &inputs.MeasurementInfo{
		Name:   "postgresql_size",
		Desc:   "PostgreSQL relation size metrics collected from pg_class and size helper functions.",
		DescZh: "从 pg_class 和大小统计函数采集的 PostgreSQL 关系大小指标。",
		Cat:    point.Metric,
		Fields: map[string]interface{}{
			"table_size": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.SizeByte,
				Desc:     "The total disk space used by the specified table with TOAST data. Free space map and visibility map are not included.",
			},
			"index_size": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.SizeByte,
				Desc:     "The total disk space used by indexes attached to the specified table.",
			},
			"total_size": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.SizeByte,
				Desc:     "The total disk space used by the table, including indexes and TOAST data.",
			},
		},
		Tags: map[string]interface{}{
			"db":     inputs.NewTagInfo("The database name"),
			"server": inputs.NewTagInfo("The address of the server. The value is `host:port`"),
			"table":  inputs.NewTagInfo("The table name"),
			"schema": inputs.NewTagInfo("The schema name"),
		},
	}
}

type statIOMeasurement struct {
	inputMeasurement
}

func (m statIOMeasurement) Info() *inputs.MeasurementInfo {
	return &inputs.MeasurementInfo{
		Name:   "postgresql_statio",
		Desc:   "PostgreSQL user table I/O statistics collected from pg_statio_user_tables.",
		DescZh: "从 pg_statio_user_tables 采集的 PostgreSQL 用户表 I/O 统计指标。",
		Cat:    point.Metric,
		Fields: map[string]interface{}{
			"heap_blks_read": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.NCount,
				Desc:     "The number of disk blocks read from this table.",
			},
			"heap_blks_hit": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.NCount,
				Desc:     "The number of buffer hits in this table.",
			},
			"idx_blks_read": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.NCount,
				Desc:     "The number of disk blocks read from all indexes on this table.",
			},
			"idx_blks_hit": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.NCount,
				Desc:     "The number of buffer hits in all indexes on this table.",
			},
			"toast_blks_read": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.NCount,
				Desc:     "The number of disk blocks read from this table's TOAST table.",
			},
			"toast_blks_hit": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.NCount,
				Desc:     "The number of buffer hits in this table's TOAST table.",
			},
			"tidx_blks_read": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.NCount,
				Desc:     "The number of disk blocks read from this table's TOAST table index.",
			},
			"tidx_blks_hit": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.NCount,
				Desc:     "The number of buffer hits in this table's TOAST table index.",
			},
		},
		Tags: map[string]interface{}{
			"db":     inputs.NewTagInfo("The database name"),
			"server": inputs.NewTagInfo("The address of the server. The value is `host:port`"),
			"table":  inputs.NewTagInfo("The table name"),
			"schema": inputs.NewTagInfo("The schema name"),
		},
	}
}

type replicationMeasurement struct {
	inputMeasurement
}

func (m replicationMeasurement) Info() *inputs.MeasurementInfo {
	return &inputs.MeasurementInfo{
		Name:   "postgresql_replication",
		Desc:   "PostgreSQL replication delay metrics collected from replication catalog views.",
		DescZh: "从复制相关系统视图采集的 PostgreSQL 复制延迟指标。",
		Cat:    point.Metric,
		Fields: map[string]interface{}{
			"replication_delay": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.DurationSecond,
				Desc:     "The current replication delay in seconds. Only available with `postgresql` 9.1 and newer.",
			},
			"replication_delay_bytes": &inputs.FieldInfo{
				DataType: inputs.Int,
				Type:     inputs.Gauge,
				Unit:     inputs.SizeByte,
				Desc:     "The current replication delay in bytes. Only available with `postgresql` 9.2 and newer.",
			},
		},
		Tags: map[string]interface{}{
			"db":     inputs.NewTagInfo("The database name"),
			"server": inputs.NewTagInfo("The address of the server. The value is `host:port`"),
		},
	}
}

type replicationSlotMeasurement struct {
	inputMeasurement
}

//nolint:lll
func (m replicationSlotMeasurement) Info() *inputs.MeasurementInfo {
	return &inputs.MeasurementInfo{
		Name:   "postgresql_replication_slot",
		Desc:   "PostgreSQL replication slot metrics collected from pg_stat_replication_slots.",
		DescZh: "从 pg_stat_replication_slots 采集的 PostgreSQL 复制槽指标。",
		Cat:    point.Metric,
		Fields: map[string]interface{}{
			"spill_bytes":  &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.SizeByte, Desc: "Amount of decoded transaction data spilled to disk while performing decoding of changes from WAL for this slot. This and other spill counters can be used to gauge the I/O which occurred during logical decoding and allow tuning `logical_decoding_work_mem`. Only available with PostgreSQL 14 and newer."},
			"spill_count":  &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Number of times transactions were spilled to disk while decoding changes from WAL for this slot. This counter is incremented each time a transaction is spilled, and the same transaction may be spilled multiple times. Only available with PostgreSQL 14 and newer."},
			"spill_txns":   &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Number of transactions spilled to disk once the memory used by logical decoding to decode changes from WAL has exceeded `logical_decoding_work_mem`. The counter gets incremented for both top-level transactions and subtransactions. Only available with PostgreSQL 14 and newer."},
			"stream_bytes": &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.SizeByte, Desc: "Amount of transaction data decoded for streaming in-progress transactions to the decoding output plugin while decoding changes from WAL for this slot. This and other streaming counters for this slot can be used to tune `logical_decoding_work_mem`. Only available with PostgreSQL 14 and newer."},
			"stream_count": &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Number of times in-progress transactions were streamed to the decoding output plugin while decoding changes from WAL for this slot. This counter is incremented each time a transaction is streamed, and the same transaction may be streamed multiple times. Only available with PostgreSQL 14 and newer."},
			"stream_txns":  &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Number of in-progress transactions streamed to the decoding output plugin after the memory used by logical decoding to decode changes from WAL for this slot has exceeded `logical_decoding_work_mem`. Streaming only works with top-level transactions (subtransactions can't be streamed independently), so the counter is not incremented for subtransactions. Only available with PostgreSQL 14 and newer."},
			"total_bytes":  &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.SizeByte, Desc: "Amount of transaction data decoded for sending transactions to the decoding output plugin while decoding changes from WAL for this slot. Note that this includes data that is streamed and/or spilled. Only available with PostgreSQL 14 and newer."},
			"total_txns":   &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Number of decoded transactions sent to the decoding output plugin for this slot. This counts top-level transactions only, and is not incremented for subtransactions. Note that this includes the transactions that are streamed and/or spilled. Only available with PostgreSQL 14 and newer."},
		},
		Tags: map[string]interface{}{
			"db":        inputs.NewTagInfo("The database name"),
			"server":    inputs.NewTagInfo("The address of the server. The value is `host:port`"),
			"slot_name": inputs.NewTagInfo("The replication slot name"),
			"slot_type": inputs.NewTagInfo("The replication slot type"),
		},
	}
}

type slruMeasurement struct {
	inputMeasurement
}

//nolint:lll
func (m slruMeasurement) Info() *inputs.MeasurementInfo {
	return &inputs.MeasurementInfo{
		Name:   "postgresql_slru",
		Desc:   "PostgreSQL SLRU cache metrics collected from pg_stat_slru.",
		DescZh: "从 pg_stat_slru 采集的 PostgreSQL SLRU 缓存指标。",
		Cat:    point.Metric,
		Fields: map[string]interface{}{
			"blks_zeroed":  &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Number of blocks zeroed during initializations of `SLRU` (simple least-recently-used) cache."},
			"blks_hit":     &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Number of times disk blocks were found already in the `SLRU` (simple least-recently-used.)"},
			"blks_read":    &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Number of disk blocks read for this `SLRU` (simple least-recently-used) cache. `SLRU` caches are created with a fixed number of pages."},
			"blks_written": &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Number of disk blocks written for this `SLRU` (simple least-recently-used) cache."},
			"blks_exists":  &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Number of blocks checked for existence for this `SLRU` (simple least-recently-used) cache."},
			"flushes":      &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Number of flush of dirty data for this `SLRU` (simple least-recently-used) cache."},
			"truncates":    &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Number of truncates for this `SLRU` (simple least-recently-used) cache."},
		},
		Tags: map[string]interface{}{
			"server": inputs.NewTagInfo("The address of the server. The value is `host:port`"),
			"name":   inputs.NewTagInfo("The name of the `SLRU`"),
		},
	}
}

type ioMeasurement struct {
	inputMeasurement
}

//nolint:lll
func (m ioMeasurement) Info() *inputs.MeasurementInfo {
	return &inputs.MeasurementInfo{
		Name:   "postgresql_io",
		Desc:   "The metrics are obtained from the view pg_stat_io, only available with PostgreSQL 16 and newer. (DBM only)",
		DescZh: "从 pg_stat_io 视图采集的 PostgreSQL I/O 指标，仅 PostgreSQL 16 及以上版本可用（仅 DBM）。",
		Cat:    point.Metric,
		Fields: map[string]interface{}{
			"evictions":   &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Number of times a block has been written out from a shared or local buffer in order to make it available for another use."},
			"extend_time": &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.DurationMS, Desc: "Time spent in extend operations in milliseconds (if track_io_timing is enabled, otherwise zero)."},
			"extends":     &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Number of relation extend operations, each of the size specified in op_bytes."},
			"fsync_time":  &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.DurationMS, Desc: "Time spent in fsync operations in milliseconds (if track_io_timing is enabled, otherwise zero)."},
			"fsyncs":      &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Number of fsync calls. These are only tracked in context normal."},
			"hits":        &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The number of times a desired block was found in a shared buffer."},
			"read_time":   &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.DurationMS, Desc: "Time spent in read operations in milliseconds (if track_io_timing is enabled, otherwise zero)."},
			"reads":       &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Number of read operations, each of the size specified in op_bytes."},
			"write_time":  &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.DurationMS, Desc: "Time spent in write operations in milliseconds (if track_io_timing is enabled, otherwise zero)."},
			"writes":      &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Number of write operations, each of the size specified in op_bytes."},
		},
		Tags: map[string]interface{}{
			"server":       inputs.NewTagInfo("The address of the server. The value is `host:port`"),
			"backend_type": inputs.NewTagInfo("Type of backend (e.g. background worker, `autovacuum` worker)"),
			"object":       inputs.NewTagInfo("Target object of an I/O operation"),
			"context":      inputs.NewTagInfo("The context of an I/O operation"),
		},
	}
}

type bgwriterMeasurement struct {
	inputMeasurement
}

//nolint:lll
func (m bgwriterMeasurement) Info() *inputs.MeasurementInfo {
	return &inputs.MeasurementInfo{
		Name:   "postgresql_bgwriter",
		Desc:   "PostgreSQL background writer and checkpoint metrics collected from pg_stat_bgwriter and, on PostgreSQL 17+, pg_stat_checkpointer.",
		DescZh: "从 pg_stat_bgwriter 以及 PostgreSQL 17 及以上版本的 pg_stat_checkpointer 采集的后台写入器与检查点指标。",
		Cat:    point.Metric,
		Fields: map[string]interface{}{
			"checkpoints_timed":     &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "The number of scheduled checkpoints. On PostgreSQL 17+, this includes completed and skipped scheduled checkpoints."},
			"checkpoints_req":       &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "The number of requested checkpoints that were performed."},
			"buffers_checkpoint":    &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "The number of buffers written during checkpoints and, on PostgreSQL 17+, restartpoints."},
			"buffers_clean":         &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "The number of buffers written by the background writer."},
			"maxwritten_clean":      &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "The number of times the background writer stopped a cleaning scan due to writing too many buffers."},
			"buffers_backend":       &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "The number of buffers written directly by a backend. Available on PostgreSQL versions earlier than 17."},
			"buffers_alloc":         &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "The number of buffers allocated"},
			"buffers_backend_fsync": &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "The number of times a backend had to execute its own fsync call instead of the background writer. Available on PostgreSQL versions earlier than 17."},
			"checkpoint_write_time": &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Count, Unit: inputs.DurationMS, Desc: "The total time spent writing files during checkpoints and, on PostgreSQL 17+, restartpoints."},
			"checkpoint_sync_time":  &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Count, Unit: inputs.DurationMS, Desc: "The total time spent synchronizing files during checkpoints and, on PostgreSQL 17+, restartpoints."},
		},
		Tags: map[string]interface{}{
			"server": inputs.NewTagInfo("The address of the server. The value is `host:port`"),
		},
	}
}

type connectionMeasurement struct {
	inputMeasurement
}

//nolint:lll
func (m connectionMeasurement) Info() *inputs.MeasurementInfo {
	return &inputs.MeasurementInfo{
		Name:   "postgresql_connection",
		Desc:   "PostgreSQL connection capacity metrics collected from server settings and current sessions.",
		DescZh: "从服务器设置和当前会话采集的 PostgreSQL 连接容量指标。",
		Cat:    point.Metric,
		Fields: map[string]interface{}{
			"max_connections":           &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The maximum number of client connections allowed to this database."},
			"percent_usage_connections": &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The number of connections to this database as a fraction of the maximum number of allowed connections."},
		},
		Tags: map[string]interface{}{
			"server": inputs.NewTagInfo("The address of the server. The value is `host:port`"),
		},
	}
}

type conflictMeasurement struct {
	inputMeasurement
}

//nolint:lll
func (m conflictMeasurement) Info() *inputs.MeasurementInfo {
	return &inputs.MeasurementInfo{
		Name:   "postgresql_conflict",
		Desc:   "PostgreSQL standby conflict metrics collected from pg_stat_database_conflicts.",
		DescZh: "从 pg_stat_database_conflicts 采集的 PostgreSQL 备库冲突指标。",
		Cat:    point.Metric,
		Fields: map[string]interface{}{
			"confl_tablespace": &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Number of queries in this database that have been canceled due to dropped tablespaces. This will occur when a `temp_tablespace` is dropped while being used on a standby."},
			"confl_lock":       &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Number of queries in this database that have been canceled due to dropped tablespaces. This will occur when a `temp_tablespace` is dropped while being used on a standby."},
			"confl_snapshot":   &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Number of queries in this database that have been canceled due to old snapshots."},
			"confl_bufferpin":  &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Number of queries in this database that have been canceled due to pinned buffers."},
			"confl_deadlock":   &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Number of queries in this database that have been canceled due to deadlocks."},
		},
		Tags: map[string]interface{}{
			"server": inputs.NewTagInfo("The address of the server. The value is `host:port`"),
			"db":     inputs.NewTagInfo("The database name"),
		},
	}
}

type archiverMeasurement struct {
	inputMeasurement
}

//nolint:lll
func (m archiverMeasurement) Info() *inputs.MeasurementInfo {
	return &inputs.MeasurementInfo{
		Name:   "postgresql_archiver",
		Desc:   "PostgreSQL WAL archiver metrics collected from pg_stat_archiver.",
		DescZh: "从 pg_stat_archiver 采集的 PostgreSQL WAL 归档指标。",
		Cat:    point.Metric,
		Fields: map[string]interface{}{
			// archiver metric
			"archived_count":        &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Number of WAL files that have been successfully archived."},
			"archived_failed_count": &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Number of failed attempts for archiving WAL files."},
		},
		Tags: map[string]interface{}{
			"server": inputs.NewTagInfo("The address of the server. The value is `host:port`"),
		},
	}
}

type dbmMetricMeasurement struct {
	inputMeasurement
}

//nolint:lll
var dbmMetricMeasurementInfo = &inputs.MeasurementInfo{
	Name:   "postgresql_dbm_metric",
	Desc:   "PostgreSQL database statement execution performance metrics, collected from the `pg_stat_statements` extension. Provides detailed statistics on query performance and resource usage.([:octicons-tag-24: Version-1.84.0](../datakit/changelog-2025.md#cl-1.84.0))",
	DescZh: "从 pg_stat_statements 扩展采集的 PostgreSQL 数据库语句执行性能指标，用于展示查询性能和资源使用统计。",
	Cat:    point.Metric,
	Fields: map[string]interface{}{
		"shared_blk_read_time":        &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.DurationMS, Desc: "Total time the statement spent reading shared blocks, in milliseconds (if track_io_timing is enabled, otherwise zero). Postgres >= 17"},
		"shared_blk_write_time":       &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.DurationMS, Desc: "Total time the statement spent writing shared blocks, in milliseconds (if track_io_timing is enabled, otherwise zero). Postgres >= 17"},
		"blk_read_time":               &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.DurationMS, Desc: "Total time the statement spent reading data file blocks, in milliseconds (if track_io_timing is enabled, otherwise zero). Postgres < 17"},
		"blk_write_time":              &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.DurationMS, Desc: "Total time the statement spent writing data file blocks, in milliseconds (if track_io_timing is enabled, otherwise zero). Postgres < 17"},
		"total_exec_time":             &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.DurationMS, Desc: "Total time spent executing the statement, in milliseconds."},
		"total_plan_time":             &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.DurationMS, Desc: "Total time spent planning the statement, in milliseconds (if pg_stat_statements.track_planning is enabled, otherwise zero)."},
		"min_plan_time":               &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.DurationMS, Desc: "Minimum time spent planning the statement, in milliseconds (if pg_stat_statements.track_planning is enabled, otherwise zero)."},
		"max_plan_time":               &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.DurationMS, Desc: "Maximum time spent planning the statement, in milliseconds (if pg_stat_statements.track_planning is enabled, otherwise zero)."},
		"local_blks_dirtied":          &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Total number of local blocks dirtied by the statement."},
		"local_blks_hit":              &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Total number of local block cache hits by the statement."},
		"local_blks_read":             &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Total number of local blocks read by the statement."},
		"local_blks_written":          &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Total number of local blocks written by the statement."},
		"rows":                        &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Total number of rows retrieved or affected by the statement."},
		"shared_blks_dirtied":         &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Total number of shared blocks dirtied by the statement."},
		"shared_blks_hit":             &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Total number of shared block cache hits by the statement."},
		"shared_blks_read":            &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Total number of shared blocks read by the statement."},
		"shared_blks_written":         &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Total number of shared blocks written by the statement."},
		"temp_blks_read":              &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Total number of temp blocks read by the statement."},
		"temp_blks_written":           &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Total number of temp blocks written by the statement."},
		"calls":                       &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Number of times the statement was executed."},
		"total_calls":                 &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Total number of statement calls aggregated across all pg_stat_statements rows."},
		"wal_records":                 &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Total number of WAL records generated by the statement."},
		"wal_fpi":                     &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Total number of WAL full page images generated by the statement."},
		"wal_bytes":                   &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.SizeByte, Desc: "Total amount of WAL generated by the statement in bytes."},
		"delta_calls":                 &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Delta value of calls between collection intervals."},
		"delta_total_calls":           &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Delta value of total_calls between collection intervals."},
		"delta_rows":                  &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Delta value of rows between collection intervals."},
		"delta_total_exec_time":       &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.DurationMS, Desc: "Delta value of execution time between collection intervals. For older PostgreSQL versions this is derived from total_time."},
		"delta_total_plan_time":       &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.DurationMS, Desc: "Delta value of total_plan_time between collection intervals."},
		"delta_shared_blks_hit":       &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Delta value of shared_blks_hit between collection intervals."},
		"delta_shared_blks_read":      &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Delta value of shared_blks_read between collection intervals."},
		"delta_shared_blks_dirtied":   &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Delta value of shared_blks_dirtied between collection intervals."},
		"delta_shared_blks_written":   &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Delta value of shared_blks_written between collection intervals."},
		"delta_local_blks_hit":        &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Delta value of local_blks_hit between collection intervals."},
		"delta_local_blks_read":       &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Delta value of local_blks_read between collection intervals."},
		"delta_local_blks_dirtied":    &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Delta value of local_blks_dirtied between collection intervals."},
		"delta_local_blks_written":    &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Delta value of local_blks_written between collection intervals."},
		"delta_temp_blks_read":        &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Delta value of temp_blks_read between collection intervals."},
		"delta_temp_blks_written":     &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Delta value of temp_blks_written between collection intervals."},
		"delta_wal_records":           &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Delta value of wal_records between collection intervals."},
		"delta_wal_fpi":               &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Delta value of wal_fpi between collection intervals."},
		"delta_wal_bytes":             &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.SizeByte, Desc: "Delta value of wal_bytes between collection intervals."},
		"delta_shared_blk_read_time":  &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.DurationMS, Desc: "Delta value of shared_blk_read_time between collection intervals."},
		"delta_shared_blk_write_time": &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.DurationMS, Desc: "Delta value of shared_blk_write_time between collection intervals."},
		"delta_blk_read_time":         &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.DurationMS, Desc: "Delta value of blk_read_time between collection intervals."},
		"delta_blk_write_time":        &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.DurationMS, Desc: "Delta value of blk_write_time between collection intervals."},
		"avg_total_exec_time":         &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.DurationMS, Desc: "Average execution time per call in current interval."},
		"avg_total_plan_time":         &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.DurationMS, Desc: "Average plan time per call in current interval."},
		"dbm_qps":                     &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "DBM query throughput derived from delta_total_calls divided by the elapsed time between DBM metric collection points."},
	},
	Tags: map[string]interface{}{
		"server":          inputs.NewTagInfo("The server address"),
		"db":              inputs.NewTagInfo("The database name"),
		"rolname":         inputs.NewTagInfo("The role name"),
		"queryid":         inputs.NewTagInfo("The query ID reported by pg_stat_statements."),
		"query_signature": inputs.NewTagInfo("The hash signature computed from db, rolname, and normalized query text."),
		"normalized_query_hash": inputs.NewTagInfo(
			"Hash computed from the complete normalized SQL text for cross-database and cross-user grouping.",
		),
		"query_text":      inputs.NewTagInfo("A configurable UTF-8-safe prefix of the normalized SQL text for query search."),
		"query_truncated": inputs.NewTagInfo("Whether query_text was truncated to the configured byte limit."),
	},
}

func (m dbmMetricMeasurement) Info() *inputs.MeasurementInfo {
	return dbmMetricMeasurementInfo
}

//nolint:lll
var dbmSampleMeasurementInfo = &inputs.MeasurementInfo{
	Name:   dbmPlanObjectName,
	Desc:   "PostgreSQL database statement sample information, including statement text, execution plans, used for detailed analysis of SQL execution and performance issues.([:octicons-tag-24: Version-1.84.0](../datakit/changelog-2025.md#cl-1.84.0))",
	DescZh: "PostgreSQL 数据库语句样本信息，包括语句文本与执行计划，用于分析 SQL 执行和性能问题。",
	Cat:    point.Object,
	Fields: map[string]interface{}{
		"message":   &inputs.FieldInfo{DataType: inputs.String, Type: inputs.Gauge, Unit: inputs.UnknownUnit, Desc: "The obfuscated/normalized JSON execution plan definition."},
		"statement": &inputs.FieldInfo{DataType: inputs.String, Type: inputs.Gauge, Unit: inputs.UnknownUnit, Desc: "The obfuscated/normalized SQL text corresponding to this execution plan."},
	},
	Tags: map[string]interface{}{
		"name":              inputs.NewTagInfo("Object identity built from server, optional database_instance, and query_signature:plan_signature."),
		"server":            inputs.NewTagInfo("The server address"),
		"database_instance": inputs.NewTagInfo("PostgreSQL instance identifier from configured tag `database_instance` or system_identifier."),
		"database_type":     inputs.NewTagInfo("The database type. The value is `PostgreSQL`"),
		"plan_type":         inputs.NewTagInfo("The format of the plan content. The value is `JSON`."),
		"service":           inputs.NewTagInfo("The service name `postgresql`"),
		"plan_signature":    inputs.NewTagInfo("The hash signature computed from the normalized execution plan."),
		"query_signature":   inputs.NewTagInfo("The hash value computed from query"),
		"normalized_query_hash": inputs.NewTagInfo(
			"Hash computed from the available normalized SQL text for linking plans to query metrics.",
		),
		"client_hostname":  inputs.NewTagInfo("Host name of the connected client, as reported by a reverse DNS lookup of client_addr. This field will only be non-null for IP connections, and only when log_hostname is enabled."),
		"client_port":      inputs.NewTagInfo("TCP port number that the client is using for communication, or -1 if a Unix socket is used."),
		"client_addr":      inputs.NewTagInfo("IP address of the client that is connected to this backend."),
		"application_name": inputs.NewTagInfo("Name of the application that is connected to this backend."),
		"usename":          inputs.NewTagInfo("Name of the user logged into this backend."),
		"db":               inputs.NewTagInfo("Name of the database this backend is connected to."),
	},
}

type dbmActivityMeasurement struct {
	inputMeasurement
}

//nolint:lll
var dbmActivityMeasurementInfo = &inputs.MeasurementInfo{
	Name:   "postgresql_dbm_activity",
	Desc:   "PostgreSQL database activity information collected from the `pg_stat_activity` view. Provides detailed information about the current activity of each backend, including query status, execution time, and resource usage.([:octicons-tag-24: Version-1.84.0](../datakit/changelog-2025.md#cl-1.84.0))",
	DescZh: "从 pg_stat_activity 视图采集的 PostgreSQL 数据库活动日志，包含后端当前活动、查询状态、执行时间和资源使用信息。",
	Cat:    point.Logging,
	Fields: map[string]interface{}{
		"backend_start": &inputs.FieldInfo{
			DataType: inputs.Int,
			Type:     inputs.Count,
			Unit:     inputs.TimestampUS,
			Desc:     "Time when this process was started. For client backends, this is the time the client connected to the server.",
		},
		"query_start": &inputs.FieldInfo{
			DataType: inputs.Int,
			Type:     inputs.Count,
			Unit:     inputs.TimestampUS,
			Desc:     "Time when the currently active query was started, or if state is not active, when the last query was started.",
		},
		"xact_start": &inputs.FieldInfo{
			DataType: inputs.Int,
			Type:     inputs.Count,
			Unit:     inputs.TimestampUS,
			Desc:     "Time when this process' current transaction was started, or null if no transaction is active. If the current query is the first of its transaction, this column is equal to the query_start column.",
		},
		"state_change": &inputs.FieldInfo{
			DataType: inputs.Int,
			Type:     inputs.Count,
			Unit:     inputs.TimestampUS,
			Desc:     "Time when the state was last changed.",
		},
		"duration": &inputs.FieldInfo{
			DataType: inputs.Int,
			Type:     inputs.Gauge,
			Unit:     inputs.DurationUS,
			Desc:     "Elapsed time from query start to sampling, in microseconds.",
		},
		"tx_duration": &inputs.FieldInfo{
			DataType: inputs.Int,
			Type:     inputs.Gauge,
			Unit:     inputs.DurationUS,
			Desc:     "The transaction duration derived from sample time - xact_start.",
		},
		"wait_duration": &inputs.FieldInfo{
			DataType: inputs.Int,
			Type:     inputs.Gauge,
			Unit:     inputs.DurationUS,
			Desc:     "The wait duration derived from sample time - state_change.",
		},
		"blocking_pids": &inputs.FieldInfo{
			DataType: inputs.String,
			Type:     inputs.String,
			Unit:     inputs.UnknownUnit,
			Desc:     "The raw pg_blocking_pids(pid) result for this backend.",
		},
		"is_blocking": &inputs.FieldInfo{
			DataType: inputs.Bool,
			Type:     inputs.Bool,
			Unit:     inputs.NoUnit,
			Desc:     "Whether this session directly blocks other sampled sessions.",
		},
		"is_waiting": &inputs.FieldInfo{
			DataType: inputs.Bool,
			Type:     inputs.Bool,
			Unit:     inputs.NoUnit,
			Desc:     "Whether pg_blocking_pids reports a blocker for this session.",
		},
		"blockers_count": &inputs.FieldInfo{
			DataType: inputs.Int,
			Type:     inputs.Gauge,
			Unit:     inputs.NCount,
			Desc:     "Number of distinct sampled sessions directly blocked by this session.",
		},
		"exec_id": &inputs.FieldInfo{
			DataType: inputs.String,
			Type:     inputs.String,
			Unit:     inputs.NoUnit,
			Desc:     "Execution identifier derived from database, PID, backend start, and query start.",
		},
	},
	Tags: map[string]interface{}{
		"server":          inputs.NewTagInfo("The server address"),
		"service":         inputs.NewTagInfo("The service name `postgresql`"),
		"status":          inputs.NewTagInfo("The status of the statement. The value is only `info` for now."),
		"query_signature": inputs.NewTagInfo("The hash value computed from query"),
		"normalized_query_hash": inputs.NewTagInfo(
			"Hash computed from the available normalized SQL text for linking activity to query metrics.",
		),
		"query_truncated": inputs.NewTagInfo(
			"PostgreSQL activity SQL truncation state: truncated, not_truncated, or unknown.",
		),
		"message":          inputs.NewTagInfo("Text of a normalized statement."),
		"client_hostname":  inputs.NewTagInfo("Host name of the connected client, as reported by a reverse DNS lookup of client_addr. This field will only be non-null for IP connections, and only when log_hostname is enabled."),
		"client_port":      inputs.NewTagInfo("TCP port number that the client is using for communication, or -1 if a Unix socket is used."),
		"client_addr":      inputs.NewTagInfo("IP address of the client that is connected to this backend. If this field is null, it indicates either that the client is connected via a Unix socket or that this is an internal process (such as `autovacuum` worker)."),
		"application_name": inputs.NewTagInfo("Name of the application that is connected to this backend."),
		"usename":          inputs.NewTagInfo("Name of the user logged into this backend."),
		"db":               inputs.NewTagInfo("The database name."),
		"state":            inputs.NewTagInfo("Current overall state of this backend."),
		"pid":              inputs.NewTagInfo("Process ID of this backend."),
		"wait_event_type":  inputs.NewTagInfo("Type of event for which the backend is waiting."),
		"wait_event":       inputs.NewTagInfo("Wait event name if backend is currently waiting."),
		"wait_group":       inputs.NewTagInfo("Datakit unified wait group: Lock, I/O, Concurrency, Network, CPU, Commit/Log, Other."),
		"backend_type":     inputs.NewTagInfo("Type of current backend."),
	},
}

func (m dbmActivityMeasurement) Info() *inputs.MeasurementInfo {
	return dbmActivityMeasurementInfo
}

type replicationStatsMeasurement struct{ inputMeasurement }

func (m replicationStatsMeasurement) Info() *inputs.MeasurementInfo {
	return &inputs.MeasurementInfo{Name: "postgresql_replication_stats", Desc: "PostgreSQL sender-side replication statistics (PostgreSQL 10+).", Cat: point.Metric,
		Tags: map[string]interface{}{
			"server":           inputs.NewTagInfo("The address of the server."),
			"replication_role": inputs.NewTagInfo("Role of the sending node: master or standby."),
			"wal_app_name":     inputs.NewTagInfo("Replication application name."),
			"wal_state":        inputs.NewTagInfo("WAL sender state."),
			"wal_sync_state":   inputs.NewTagInfo("Synchronization state: async, potential, sync or quorum."),
			"wal_client_addr":  inputs.NewTagInfo("Address of the replication client."),
			"slot_name":        inputs.NewTagInfo("Replication slot name, when present."),
			"slot_type":        inputs.NewTagInfo("Replication slot type, when present."),
		}, Fields: map[string]interface{}{
			"backend_xmin_age": &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Age of the oldest transaction needed by this standby."},
			"sent_lsn_delay":   &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.SizeByte, Desc: "Bytes between the local WAL reference position and the downstream sent position."},
			"write_lsn_delay":  &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.SizeByte, Desc: "Bytes between the local WAL reference position and the downstream write position."},
			"flush_lsn_delay":  &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.SizeByte, Desc: "Bytes between the local WAL reference position and the downstream flush position."},
			"replay_lsn_delay": &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.SizeByte, Desc: "Bytes between the local WAL reference position and the downstream replay position."},
			"wal_write_lag":    &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.DurationSecond, Desc: "Time for recent WAL to be written and acknowledged by the standby. NULL is reported as zero, following Datadog."},
			"wal_flush_lag":    &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.DurationSecond, Desc: "Time for recent WAL to be flushed and acknowledged by the standby. NULL is reported as zero, following Datadog."},
			"wal_replay_lag":   &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.DurationSecond, Desc: "Time for recent WAL to be replayed and acknowledged by the standby. NULL is reported as zero, following Datadog."},
		}}
}

type walReceiverMeasurement struct{ inputMeasurement }

func (m walReceiverMeasurement) Info() *inputs.MeasurementInfo {
	return &inputs.MeasurementInfo{Name: "postgresql_wal_receiver", Desc: "PostgreSQL WAL receiver statistics (PostgreSQL 10+, excluding Aurora).", Cat: point.Metric,
		Tags: map[string]interface{}{
			"server":           inputs.NewTagInfo("The address of the server."),
			"replication_role": inputs.NewTagInfo("Node role: master or standby."),
			"status":           inputs.NewTagInfo("Receiver status, or disconnected if no receiver exists."),
		}, Fields: map[string]interface{}{
			"wal_receiver_connected":            &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Always 1. Connection state is represented by the status tag; disconnected is also emitted on primaries."},
			"wal_receiver_received_timeline":    &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "Timeline number of the received WAL."},
			"wal_receiver_last_msg_send_age":    &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.DurationSecond, Desc: "Seconds since the last message was sent by the upstream."},
			"wal_receiver_last_msg_receipt_age": &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.DurationSecond, Desc: "Seconds since the last message was received locally."},
			"wal_receiver_latest_end_age":       &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.DurationSecond, Desc: "Seconds since the latest WAL end position was reported by the upstream."},
		}}
}
