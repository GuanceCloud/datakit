// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package oracle

import (
	"database/sql"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/GuanceCloud/cliutils/point"

	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
)

var systemCols = map[string]string{
	"Average Active Sessions":              "active_sessions",
	"Background Time Per Sec":              "active_background",
	"Branch Node Splits Per Sec":           "branch_node_splits",
	"Consistent Read Changes Per Sec":      "consistent_read_changes",
	"Consistent Read Gets Per Sec":         "consistent_read_gets",
	"Current OS Load":                      "os_load",
	"Database Wait Time Ratio":             "database_wait_time_ratio",
	"DB Block Gets Per Sec":                "db_block_gets",
	"DBWR Checkpoints Per Sec":             "dbwr_checkpoints",
	"Disk Sort Per Sec":                    "disk_sorts",
	"Execute Without Parse Ratio":          "execute_without_parse",
	"GC CR Block Received Per Second":      "gc_cr_block_received",
	"GC Current Block Received Per Second": "gc_current_block_received",
	"Global Cache Blocks Corrupted":        "cache_blocks_corrupt",
	"Global Cache Blocks Lost":             "cache_blocks_lost",
	"Leaf Node Splits Per Sec":             "leaf_nodes_splits",
	"Logons Per Sec":                       "logons",
	"Long Table Scans Per Sec":             "long_table_scans",
	"Memory Sorts Ratio":                   "memory_sorts_ratio",
	"PGA Cache Hit %":                      "pga_cache_hit",
	"Process Limit %":                      "process_limit",
	"Redo Allocation Hit Ratio":            "redo_allocation_hit_ratio",
	"Redo Writes Per Sec":                  "redo_writes",
	"Row Cache Hit Ratio":                  "row_cache_hit_ratio",
	"Rows Per Sort":                        "rows_per_sort",
	"Session Limit %":                      "session_limit_usage",
	"Shared Pool Free %":                   "shared_pool_free",
	"Soft Parse Ratio":                     "soft_parse_ratio",
	"Temp Space Used":                      "temp_space_used",
	"Total Parse Count Per Sec":            "total_parse_count",
	"Total Sorts Per User Call":            "sorts_per_user_call",

	// CPU usage
	"CPU Usage Per Sec":            "active_sessions_on_cpu",
	"Database CPU Time Ratio":      "database_cpu_time_ratio",
	"Host CPU Utilization (%)":     "host_cpu_utilization",
	"Background CPU Usage Per Sec": "active_background_on_cpu",
	"CPU Usage Per Txn":            "per_txn_cpu_usage",

	// IO performance
	"Physical Read Bytes Per Sec":                   "physical_read_bytes",
	"Physical Write Bytes Per Sec":                  "physical_write_bytes",
	"Physical Read Total IO Requests Per Sec":       "physical_read_total_io_requests",
	"Physical Write Total Bytes Per Sec":            "physical_write_total_bytes",
	"Physical Read IO Requests Per Sec":             "physical_read_io_requests",
	"Physical Write IO Requests Per Sec":            "physical_write_io_requests",
	"Physical Reads Direct Lobs Per Sec":            "physical_reads_direct_lobs",
	"Physical Read Total Bytes Per Sec":             "physical_read_total_bytes",
	"Physical Reads Direct Per Sec":                 "physical_reads_direct",
	"Physical Reads Per Sec":                        "physical_reads",
	"Physical Write Total IO Requests Per Sec":      "physical_write_total_io_requests",
	"Physical Writes Direct Lobs Per Sec":           "physical_writes_direct_lobs",
	"Physical Writes Direct Per Sec":                "physical_writes_direct",
	"Physical Writes Per Sec":                       "physical_writes",
	"DB Block Changes Per Sec":                      "db_block_changes",
	"Redo Generated Per Sec":                        "redo_generated",
	"Average Synchronous Single-Block Read Latency": "avg_synchronous_single_block_read_latency",
	"I/O Megabytes per Second":                      "io_mb_per_seconds", // for newer oracle version

	// DB throughput and efficiency
	"Executions Per Sec":          "executions_per_sec", // 每秒 SQL 执行次数
	"Executions Per Txn":          "executions_per_txn", // 每个事务的 SQL 执行次数
	"Parse Failure Count Per Sec": "parse_failures",     // 每秒解析失败次数
	"Hard Parse Count Per Sec":    "hard_parses",        // 每秒硬解析次数
	"Logical Reads Per Sec":       "logical_reads",      // 每秒逻辑读次数
	// 缓冲区缓存命中率（通常通过 1 - (Physical Reads / (DB Block Gets + Consistent Gets)) 计算，
	// 但 V$SYSMETRIC 可能有直接的或间接相关的度量）
	"Buffer Cache Hit Ratio":    "buffer_cachehit_ratio",
	"Library Cache Hit Ratio":   "library_cachehit_ratio", // 库缓存命中率
	"SQL Service Response Time": "service_response_time",  // SQL 服务响应时间 (厘秒/调用)

	// session and txn activity
	"Current Logons Count":   "current_logins_count", // 当前登录用户数
	"Session Count":          "session_count",        // 当前会话总数
	"Active Sessions":        "active_sessions",      // （可能通过其他方式计算，但有些度量可能相关）当前活动会话数
	"User Commits Per Sec":   "user_commits",         // 每秒用户提交次数
	"User Rollbacks Per Sec": "user_rollbacks",       // 每秒用户回滚次数
	"Transactions Per Sec":   "txn_per_second",       // 每秒事务数

	// memory related metrics
	"Total PGA Allocated (Bytes)":         "", // 当前总共分配的 PGA 内存
	"Total PGA Used by Workareas (Bytes)": "", // 工作区使用的 PGA 内存

	// network related metrics
	"Network Traffic Volume Per Sec": "network_traffic_volume", // 网络流量

	// concurrent and lock
	"Enqueue Deadlocks Per Sec": "enqueue_deadlocks", // 每秒死锁次数
	"Enqueue Timeouts Per Sec":  "enqueue_timeouts",  // 每秒队列超时次数
	"Enqueue Waits Per Sec":     "eneneue_waits",     // 每秒队列等待次数

	// RAC (Real Application Clusters)
	"Global Cache Average CR Get Time":      "gc_average_cr_get_time",      // 全局缓存 CR 块平均获取时间
	"Global Cache Average Current Get Time": "gc_average_current_get_time", // 全局缓存 Current 块平均获取时间
}

var aliasMapping = map[string]string{
	"buffer_cache_hit_ratio":       "buffer_cachehit_ratio",
	"cursor_cache_hit_ratio":       "cursor_cachehit_ratio",
	"library_cache_hit_ratio":      "library_cachehit_ratio",
	"shared_pool_free_%":           "shared_pool_free",
	"physical_read_bytes_per_sec":  "physical_reads",
	"physical_write_bytes_per_sec": "physical_writes",
	"enqueue_timeouts_per_sec":     "enqueue_timeouts",

	"gc_cr_block_received_per_second": "gc_cr_block_received",
	"global_cache_blocks_corrupted":   "cache_blocks_corrupt",
	"global_cache_blocks_lost":        "cache_blocks_lost",
	"average_active_sessions":         "active_sessions",
	"sql_service_response_time":       "service_response_time",
	"user_rollbacks_per_sec":          "user_rollbacks",
	"total_sorts_per_user_call":       "sorts_per_user_call",
	"rows_per_sort":                   "rows_per_sort",
	"disk_sort_per_sec":               "disk_sorts",
	"memory_sorts_ratio":              "memory_sorts_ratio",
	"database_wait_time_ratio":        "database_wait_time_ratio",
	"session_limit_%":                 "session_limit_usage",
	"session_count":                   "session_count",
	"temp_space_used":                 "temp_space_used",
}

var (
	sqlSystemMetric = map[string]string{
		// for oracle 11g
		"11": `SELECT metric_name, value, metric_unit
FROM v$sysmetric
ORDER BY begin_time DESC, metric_name ASC`,

		"default": `SELECT metric_name, value, metric_unit, name pdb_name 
FROM v$sysmetric s, v$containers c 
WHERE s.con_id = c.con_id(+)
ORDER BY begin_time DESC, metric_name ASC`,
	}

	sqlConSystemMetric = map[string]string{
		"default": `SELECT metric_name, value, metric_unit, name pdb_name
FROM v$con_sysmetric s, v$containers c 
WHERE s.con_id = c.con_id(+)`,
	}

	sqlDatabaseOpenMode = `SELECT
CASE open_mode
  WHEN 'MOUNTED' THEN 1
  WHEN 'READ WRITE' THEN 2
  WHEN 'READ ONLY' THEN 3
  WHEN 'READ ONLY WITH APPLY' THEN 4
  ELSE 0
END AS database_open_mode
FROM v$database`

	sqlResourceLimit = `SELECT resource_name, current_utilization, limit_value
FROM v$resource_limit
WHERE resource_name IN ('sessions', 'processes')`

	sqlDatafileLimit = `SELECT
  (SELECT COUNT(*) FROM v$datafile) AS datafile_count,
  TO_NUMBER((SELECT value FROM v$parameter WHERE name = 'db_files')) AS datafile_limit
FROM dual`

	sqlPGAParameters = map[string]string{
		"11": `SELECT name, TO_NUMBER(value) value
FROM v$parameter
WHERE name IN ('pga_aggregate_target', 'pga_aggregate_limit')`,
		"default": `SELECT name, TO_NUMBER(value) value, SYS_CONTEXT('USERENV', 'CON_NAME') pdb_name
FROM v$parameter
WHERE name IN ('pga_aggregate_target', 'pga_aggregate_limit')`,
	}
)

type sysmetricsRowDB struct {
	MetricName sql.NullString  `db:"METRIC_NAME"`
	Value      sql.NullFloat64 `db:"VALUE"`
	MetricUnit sql.NullString  `db:"METRIC_UNIT,omitempty"`
	PdbName    sql.NullString  `db:"PDB_NAME,omitempty"`
}

type databaseOpenModeRowDB struct {
	DatabaseOpenMode sql.NullInt64 `db:"DATABASE_OPEN_MODE"`
}

type resourceLimitRowDB struct {
	ResourceName       sql.NullString `db:"RESOURCE_NAME"`
	CurrentUtilization sql.NullInt64  `db:"CURRENT_UTILIZATION"`
	LimitValue         sql.NullString `db:"LIMIT_VALUE"`
}

type datafileLimitRowDB struct {
	DatafileCount sql.NullInt64 `db:"DATAFILE_COUNT"`
	DatafileLimit sql.NullInt64 `db:"DATAFILE_LIMIT"`
}

type pgaParameterRowDB struct {
	Name    string         `db:"NAME"`
	Value   sql.NullInt64  `db:"VALUE"`
	PdbName sql.NullString `db:"PDB_NAME"`
}

func getSystemMetricFieldAndValue(row sysmetricsRowDB) (string, float64, bool) {
	metric, ok := systemCols[row.MetricName.String]
	if !ok {
		return "", 0, false
	}

	value := row.Value.Float64
	switch row.MetricUnit.String {
	case "CentiSeconds Per Second":
		value /= 100
	case "SQL Service Response Time":
		value *= 10.0 // ds -> ms
	}

	if alias, ok := aliasMapping[metric]; ok {
		return alias, value, true
	}

	return metric, value, true
}

func (ipt *Input) updateObjectMetricFromSystemRow(row sysmetricsRowDB) {
	if ipt.objectMetric == nil {
		return
	}

	metric, ok := systemCols[row.MetricName.String]
	if !ok {
		return
	}

	switch metric {
	case "executions_per_sec":
		ipt.objectMetric.QPS = row.Value.Float64
	case "executions_per_txn":
		ipt.objectMetric.TPS = row.Value.Float64
	case "user_commits":
		ipt.objectMetric.TranCommits = row.Value.Float64
	case "user_rollbacks":
		ipt.objectMetric.TranRolls = row.Value.Float64
	}
}

func (ipt *Input) collectDatabaseOpenModeField(metricName string) (int64, bool) {
	rows := []databaseOpenModeRowDB{}
	if err := selectWrapper(ipt, &rows, sqlDatabaseOpenMode, getMetricName(metricName, "database_open_mode")); err != nil {
		l.Warnf("failed to collect database open mode(%q): %s", sqlDatabaseOpenMode, err)
		return 0, false
	}

	if len(rows) == 0 || !rows[0].DatabaseOpenMode.Valid {
		return 0, false
	}

	return rows[0].DatabaseOpenMode.Int64, true
}

func parseResourceLimitValue(value sql.NullString) (int64, bool) {
	if !value.Valid {
		return 0, false
	}

	limit, err := strconv.ParseInt(strings.TrimSpace(value.String), 10, 64)
	if err != nil {
		return 0, false
	}

	return limit, true
}

func (ipt *Input) collectResourceLimitFields(metricName string) map[string]int64 {
	rows := []resourceLimitRowDB{}
	if err := selectWrapper(ipt, &rows, sqlResourceLimit, getMetricName(metricName, "resource_limit")); err != nil {
		l.Warnf("failed to collect resource limit(%q): %s", sqlResourceLimit, err)
		return nil
	}

	fields := map[string]int64{}
	for _, row := range rows {
		if !row.ResourceName.Valid {
			continue
		}

		var countField, limitField string
		switch row.ResourceName.String {
		case "sessions":
			countField = "resource_session_count"
			limitField = "resource_session_limit"
		case "processes":
			countField = "resource_process_count"
			limitField = "resource_process_limit"
		default:
			continue
		}

		if row.CurrentUtilization.Valid {
			fields[countField] = row.CurrentUtilization.Int64
		}

		if limit, ok := parseResourceLimitValue(row.LimitValue); ok {
			fields[limitField] = limit
		}
	}

	return fields
}

func (ipt *Input) collectDatafileLimitFields(metricName string) map[string]int64 {
	rows := []datafileLimitRowDB{}
	if err := selectWrapper(ipt, &rows, sqlDatafileLimit, getMetricName(metricName, "datafile_limit")); err != nil {
		l.Warnf("failed to collect datafile limit(%q): %s", sqlDatafileLimit, err)
		return nil
	}

	if len(rows) == 0 {
		return nil
	}

	fields := map[string]int64{}
	if rows[0].DatafileCount.Valid {
		fields["datafile_count"] = rows[0].DatafileCount.Int64
	}
	if rows[0].DatafileLimit.Valid {
		fields["datafile_limit"] = rows[0].DatafileLimit.Int64
	}

	return fields
}

func (ipt *Input) collectPGAParameters(metricName string) point.KVs {
	query := sqlPGAParameters["11"]
	if isDBVersionGreaterOrEqualThan(ipt.dbVersion, "12") {
		query = sqlPGAParameters["default"]
	}
	rows := []pgaParameterRowDB{}
	if err := selectWrapper(ipt, &rows, query, getMetricName(metricName, "pga_parameters")); err != nil {
		l.Warnf("failed to collect PGA parameters: %s", err)
		return nil
	}

	kvs := ipt.getKVs()
	kvs = kvs.AddTag("version", ipt.fullVersion)
	for _, row := range rows {
		if !row.Value.Valid {
			continue
		}
		// Missing parameters are omitted; a zero limit means unlimited.
		kvs = kvs.Set(row.Name, row.Value.Int64)
		if row.PdbName.Valid && row.PdbName.String != "" {
			kvs = kvs.AddTag("pdb_name", row.PdbName.String)
		}
	}
	if kvs.FieldCount() == 0 {
		return nil
	}
	return kvs
}

func (ipt *Input) collectOracleSystem(ptsTime time.Time) {
	var (
		metricName = "oracle_system"
		start      = time.Now()
		pts        []*point.Point
	)

	if ipt.isMetricExclude(metricName) {
		l.Debugf("metric [%s] is excluded, ignored", metricName)
		return
	}

	rows := []sysmetricsRowDB{}
	if isDBVersionGreaterOrEqualThan(ipt.dbVersion, "12.2") {
		sql := sqlConSystemMetric["default"]
		if err := selectWrapper(ipt, &rows, sql, getMetricName(metricName, "oracle_con_system")); err != nil {
			l.Warnf("failed to collect system metrics(%q): %s, oracle version %s", sql, err, ipt.mainVersion)
		}
	}

	var (
		opts = ipt.getKVsOptsWithTime(ptsTime)
		kvs  = ipt.getKVs()
	)

	isExistedContainerMetric := map[string]bool{}
	for _, row := range rows {
		fieldName, value, ok := getSystemMetricFieldAndValue(row)
		if !ok {
			l.Debugf("skip metric %q", row.MetricName.String)
			continue
		}

		containerKVs := ipt.getKVs().
			AddTag("version", ipt.fullVersion)

		if row.PdbName.Valid {
			containerKVs = containerKVs.AddTag("pdb_name", row.PdbName.String)
		}

		containerKVs = containerKVs.Set(fieldName, value)
		pts = append(pts, point.NewPoint(metricName, containerKVs, opts...))
		isExistedContainerMetric[row.MetricName.String] = true
	}

	rows = rows[:0] // reset rows
	kvs = ipt.getKVs().
		AddTag("version", ipt.fullVersion).
		Set("uptime", ipt.Uptime)

	sql := sqlSystemMetric["default"]
	if isDBVersionLessThan(ipt.dbVersion, "12") {
		sql = sqlSystemMetric["11"]
	}

	if err := selectWrapper(ipt, &rows, sql, getMetricName(metricName, "oracle_system")); err != nil {
		l.Warnf("failed to collect system metrics(%q): %s, oracle version %s", sql, err, ipt.mainVersion)
	}

	isExistedGlobalMetric := map[string]bool{}
	hasGlobalMetric := false
	for _, row := range rows {
		if _, ok := isExistedGlobalMetric[row.MetricName.String]; ok {
			continue
		}
		isExistedGlobalMetric[row.MetricName.String] = true

		ipt.updateObjectMetricFromSystemRow(row)

		if _, ok := isExistedContainerMetric[row.MetricName.String]; ok {
			continue
		}

		fieldName, value, ok := getSystemMetricFieldAndValue(row)
		if !ok {
			l.Debugf("skip metric %q", row.MetricName.String)
			continue
		}

		kvs = kvs.Set(fieldName, value)
		hasGlobalMetric = true
	}

	if openMode, ok := ipt.collectDatabaseOpenModeField(metricName); ok {
		kvs = kvs.Set("database_open_mode", openMode)
		hasGlobalMetric = true
	}

	if fields := ipt.collectResourceLimitFields(metricName); len(fields) > 0 {
		for name, value := range fields {
			kvs = kvs.Set(name, value)
		}
		hasGlobalMetric = true
	}

	if fields := ipt.collectDatafileLimitFields(metricName); len(fields) > 0 {
		for name, value := range fields {
			kvs = kvs.Set(name, value)
		}
		hasGlobalMetric = true
	}

	if hasGlobalMetric {
		pts = append(pts, point.NewPoint(metricName, kvs, opts...))
	}

	// Keep the connected container's PGA parameters separate from global fields.
	if pgaKVs := ipt.collectPGAParameters(metricName); pgaKVs != nil {
		pts = append(pts, point.NewPoint(metricName, pgaKVs, opts...))
	}

	l.Debugf("collect %d points from system(oracle version %s)", len(pts), ipt.mainVersion)

	if len(pts) > 0 {
		if err := ipt.feeder.Feed(point.Metric,
			pts,
			dkio.WithCollectCost(time.Since(start)),
			dkio.WithElection(ipt.Election),
			dkio.WithSource(inputName), dkio.WithInput(inputName),
			dkio.WithMeasurement(ipt.overrideMeasurement)); err != nil {
			l.Warnf("feeder.Feed: %s, ignored", err)
		}
	}
}

func (ipt *Input) q(s string, names ...string) rows {
	now := time.Now()
	db := ipt.getDB()
	if db == nil {
		l.Errorf("database connection is nil")
		return nil
	}
	rows, err := db.Query(s)
	if err != nil {
		l.Errorf(`query failed, sql (%q), error: %s, ignored`, s, err.Error())
		return nil
	}

	var name string
	if len(names) == 1 {
		name = names[0]
	}

	if err := rows.Err(); err != nil {
		closeRows(rows)
		l.Errorf(`query row failed, sql (%q), error: %s, ignored`, s, err.Error())
		return nil
	} else {
		metricName, sqlName := getMetricNames(name)
		if len(sqlName) > 0 {
			sqlQueryCostSummary.WithLabelValues(metricName, sqlName).Observe(float64(time.Since(now)) / float64(time.Second))
		}
	}

	return rows
}

type rows interface {
	Next() bool
	Scan(...interface{}) error
	Close() error
	Err() error
	Columns() ([]string, error)
}

func closeRows(r rows) {
	if err := r.Close(); err != nil {
		l.Warnf("Close: %s, ignored", err)
	}
}

func getCleanCustomQueries(r rows) []map[string]interface{} {
	l.Debugf("getCleanCustomQueries entry")

	if r == nil {
		l.Debug("r == nil")
		return nil
	}

	defer closeRows(r)

	var list []map[string]interface{}

	columns, err := r.Columns()
	if err != nil {
		l.Errorf("Columns() failed: %v", err)
	}
	l.Debugf("columns = %v", columns)
	columnLength := len(columns)
	l.Debugf("columnLength = %d", columnLength)

	cache := make([]interface{}, columnLength)
	for idx := range cache {
		var a interface{}
		cache[idx] = &a
	}

	for r.Next() {
		l.Debug("Next() entry")

		if err := r.Scan(cache...); err != nil {
			l.Errorf("Scan failed: %v", err)
		}

		l.Debugf("len(cache) = %d", len(cache))

		item := make(map[string]interface{})
		for i, data := range cache {
			key := columns[i]
			val := *data.(*interface{})

			if val != nil {
				vType := reflect.TypeOf(val)

				l.Debugf("key = %s, vType = %s, %s", key, vType.String(), vType.Name())

				switch vType.String() {
				case "int64":
					if v, ok := val.(int64); ok {
						item[key] = v
					} else {
						l.Warn("expect int64, ignored")
					}
				case "string":
					var data interface{}
					data, err := strconv.ParseFloat(val.(string), 64)
					if err != nil {
						data = val
					}
					item[key] = data
				case "time.Time":
					if v, ok := val.(time.Time); ok {
						item[key] = v
					} else {
						l.Warn("expect time.Time, ignored")
					}
				case "[]uint8":
					item[key] = string(val.([]uint8))
				default:
					l.Warn("unsupport data type '%s', ignored", vType)
				}
			}
		}

		list = append(list, item)
	}

	if err := r.Err(); err != nil {
		l.Errorf("Err() failed: %v", err)
	}

	l.Debugf("len(list) = %d", len(list))

	return list
}
