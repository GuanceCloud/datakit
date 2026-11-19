// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

// Package postgresql collects PostgreSQL metrics.
package postgresql

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"net"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/GuanceCloud/cliutils"
	"github.com/GuanceCloud/cliutils/logger"
	"github.com/GuanceCloud/cliutils/point"
	"github.com/coreos/go-semver/semver"
	"github.com/hashicorp/golang-lru/v2/expirable"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/spf13/cast"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/config"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/goroutine"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/metrics"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/ntp"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/tailer"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/util"
)

var (
	inputName            = "postgresql"
	customObjectFeedName = dkio.FeedSource(inputName, "CO")
	objectFeedName       = dkio.FeedSource(inputName, "O")
	loggingFeedName      = dkio.FeedSource(inputName, "L")
	dbmFeedName          = dkio.FeedSource(inputName, "DBM")
	customQueryFeedName  = dkio.FeedSource(inputName, "custom_query")

	catalogName                      = "db"
	l                                = logger.DefaultSLogger(inputName)
	_           inputs.ElectionInput = (*Input)(nil)
	kvMatcher                        = regexp.MustCompile(`(password|sslcert|sslkey|sslmode|sslrootcert)=\S+ ?`)
)

const (
	DBMetric          = "db"
	ReplicationMetric = "replication"
	BgwriterMetric    = "bgwriter"
	ConnectionMetric  = "connection"
	SlruMetric        = "slru"
	RelationMetric    = "relation"
	DynamicMetric     = "dynamic"
	FunctionMetric    = "function"
	ArchiverMetric    = "archiver"
	ReplicationSlot   = "replication_slot"
	IOMetric          = "io"
	DBMMetric         = "dbm_metric"

	defaultDbmMetricInterval   = 60 * time.Second
	defaultDbmActivityInterval = 10 * time.Second
)

const sampleConfig = `
[[inputs.postgresql]]
  ## Server address
  # URI format
  # postgres://[datakit[:PASSWORD]]@localhost[/dbname]?sslmode=[disable|verify-ca|verify-full]
  # or simple string
  # host=localhost user=pqgotest password=... sslmode=... dbname=app_production

  address = "postgres://datakit:PASSWORD@localhost/postgres?sslmode=disable"

  ## Ignore databases which are gathered. Do not use with 'databases' option.
  #
  # ignored_databases = ["db1"]

  ## Specify the list of the databases to be gathered. Do not use with the 'ignored_databases' option.
  #
  # databases = ["db1"]

  ## Specify the name used as the "server" tag.
  #
  # outputaddress = "db01"

  ## Collect interval
  # Time unit: "ns", "us", "ms", "s", "m", "h"
  #
  interval = "10s"

  ## @param connect_timeout - duration - optional - default: "10s"
  ## Timeout for connecting to PostgreSQL and executing collector queries.
  # connect_timeout = "10s"

  ## Set true to enable election
  #
  election = true

  ## v2+ overrides metric-category measurement names to "postgresql_metric". Default: v2
  ## Set to "v1" to keep legacy names: postgresql, postgresql_function, postgresql_lock, postgresql_stat,
  ## postgresql_index, postgresql_size, postgresql_statio, postgresql_replication, postgresql_replication_slot,
  ## postgresql_replication_stats, postgresql_wal_receiver,
  ## postgresql_slru, postgresql_io, postgresql_bgwriter, postgresql_connection, postgresql_conflict,
  ## postgresql_archiver, postgresql_dbm_metric, postgresql_dbm_session, postgresql_dbm_connection
  measurement_version = "v2"

  ## Set true to enable collecting function metrics from pg_stat_user_functions.
  #
  collect_function_metrics = false

  ## Metric name in metric_exclude_list will not be collected.
  #
  metric_exclude_list = [""]

  ## Master switch for the SQL statistics, execution plans, and session activity configured below
  dbm = false

  ## Collect SQL execution statistics from pg_stat_statements: calls, execution time, rows processed, etc.
  [inputs.postgresql.dbm_metric]
    enabled = true
    interval = "60s"
    ## Maximum number of normalized SQL bytes stored in the query_text tag (default: 512, maximum: 1024).
    query_text_max_bytes = 512
  
  ## Collect execution plans for sampled SQL to inspect scan, join, and other plan operations
  [inputs.postgresql.dbm_sample]
    enabled = true
    ## @param explain_cache_ttl - duration - optional - default: "10m"
    ## Do not fetch another execution plan for the same SQL within this window.
    explain_cache_ttl = "10m"
    ## @param plan_cache_ttl - duration - optional - default: "1h"
    ## Do not report the same execution plan for the same SQL again within this window.
    plan_cache_ttl = "1h"
    ## Optional explain-plan helper (schema.function).
    ## Unset or empty uses datakit.explain_statement.
    # explain_function = "datakit.explain_statement"

  ## Collect session activity snapshots from pg_stat_activity: SQL, session states, wait events, blocking, etc.
  [inputs.postgresql.dbm_activity]
    enabled = true
    ## Session sampling interval, also used for execution plan collection
    interval = "10s"

  ## Config database discovery. 
  # Discovered databases will be used to for database specific metric collection, 
  # such as object collection and function metrics collection.
  #
  [inputs.postgresql.auto_discovery_database]
    # Set true to enable database discovery
    enabled = false

    # Maximum number of databases to discover
    max_databases = 100

    # Regex pattern to include databases
    include = [".*"]

    # Regex pattern to exclude databases. The pattern in "exclude" takes precedence over "include". 
    exclude = ["model", "msdb", "cloudsqladmin", "rdsadmin"]

    #Discovery interval
    interval = "600s"

  ## collect object
  [inputs.postgresql.object]
    # Set true to enable collecting objects
    enabled = true

    # interval to collect postgresql object which will be greater than collection interval
    interval = "600s"

    [inputs.postgresql.object.collect_schemas]
      # Set true to enable collecting schemas
      enabled = true

      # Maximum number of tables to collect
      max_tables = 300

      # Maximum number of databases to collect
      max_database = 100

  ## Relations config
  #
  # The list of relations/tables can be specified to track per-relation metrics. 
  # To collect relation metrics, you need to specify the databases or database_regex field to indicate which databases to collect.
  # relation_name refer to the name of a relation, either relation_name or relation_regex must be set.
  # relation_regex is a regex rule, only takes effect when relation_name is not set.
  # schemas used for filtering, ignore this field when it is empty
  # relkind can be a list of the following options:
  #   r(ordinary table), i(index), S(sequence), t(TOAST table), p(partitioned table),
  #   m(materialized view), c(composite type), f(foreign table)
  # Size metrics are collected only for ordinary tables. Index metrics are collected only for user indexes.
  # Lock metrics are collected for all relation types. The rest of the metrics are collected only for user tables.
  #
  # [[inputs.postgresql.relations]]
  # databases = ["postgres"]
  # database_regex = "<DATABASE_PATTERN>"
  # relation_name = "<TABLE_NAME>"
  # relation_regex = "<TABLE_PATTERN>"
  # schemas = ["public"]
  # relkind = ["r", "p"]

  ## Run a custom SQL query and collect corresponding metrics.
  #
  # [[inputs.postgresql.custom_queries]]
  #   sql = '''
  #     select datname,numbackends,blks_read
  #     from pg_stat_database
  #     limit 10
  #   '''
  #   metric = "postgresql_custom_stat"
  #   tags = ["datname" ]
  #   fields = ["numbackends", "blks_read"]
  #   interval = "10s"

  ## Log collection
  #
  # [inputs.postgresql.log]
  # files = []
  # pipeline = "postgresql.p"

  ## Custom tags
  #
  [inputs.postgresql.tags]
  # some_tag = "some_value"
  # more_tag = "some_other_value"
  # ...
`

//nolint:lll
const pipelineCfg = `
add_pattern("log_date", "%{YEAR}-%{MONTHNUM}-%{MONTHDAY}%{SPACE}%{HOUR}:%{MINUTE}:%{SECOND}%{SPACE}(?:CST|UTC)")
add_pattern("status", "(LOG|ERROR|FATAL|PANIC|WARNING|NOTICE|INFO)")
add_pattern("session_id", "([.0-9a-z]*)")
add_pattern("application_name", "(\\[%{GREEDYDATA:application_name}?\\])")
add_pattern("remote_host", "(\\[\\[?%{HOST:remote_host}?\\]?\\])")
grok(_, "%{log_date:time}%{SPACE}\\[%{INT:process_id}\\]%{SPACE}(%{WORD:db_name}?%{SPACE}%{application_name}%{SPACE}%{USER:user}?%{SPACE}%{remote_host}%{SPACE})?%{session_id:session_id}%{SPACE}(%{status:status}:)?")

# default
grok(_, "%{log_date:time}%{SPACE}\\[%{INT:process_id}\\]%{SPACE}%{status:status}")

nullif(remote_host, "")
nullif(session_id, "")
nullif(application_name, "")
nullif(user, "")
nullif(db_name, "")

group_in(status, [""], "INFO")

default_time(time)
`

type Rows interface {
	Close()
	Columns() ([]string, error)
	Next() bool
	Scan(...interface{}) error
	Err() error
}

type Conn interface {
	Close()
	Query(context.Context, string, ...any) (Rows, error)
	Exec(context.Context, string, ...any) error
	ExecExtended(context.Context, string) error
}

type Service interface {
	Start() error
	Stop()
	Ping() error
	Query(context.Context, string, ...any) (Rows, error)
	QueryByDatabase(context.Context, string, string) (Rows, error)
	SetAddress(string)
	SetTimeout(datakit.Duration)
	GetColumnMap(scanner, []string) (map[string]*interface{}, error)
	GetConn(dbname string) (Conn, error)
}

type scanner interface {
	Scan(dest ...interface{}) error
}

type Relation struct {
	Databases     []string `toml:"databases"`
	DatabaseRegex string   `toml:"database_regex"`
	RelationName  string   `toml:"relation_name"`
	RelationRegex string   `toml:"relation_regex"`
	Schemas       []string `toml:"schemas"`
	RelKind       []string `toml:"relkind"`
}

type queryCacheItem struct {
	db              string
	ptsTime         time.Time
	q               string
	measurementInfo *inputs.MeasurementInfo
}

// customQuery represents configuration for executing a custom query.
type customQuery struct {
	SQL      string           `toml:"sql"`
	Metric   string           `toml:"metric"`
	Tags     []string         `toml:"tags"`
	Fields   []string         `toml:"fields"`
	Interval datakit.Duration `toml:"interval"`
}

type pgObject struct {
	Enable         bool                 `toml:"enabled"`
	Interval       datakit.Duration     `toml:"interval"`
	CollectSchemas configCollectSchemas `toml:"collect_schemas"`

	name               string
	lastCollectionTime time.Time
}

type configCollectSchemas struct {
	Enabled               bool `toml:"enabled"`
	MaxTables             int  `toml:"max_tables"`
	MaxDatabases          int  `toml:"max_databases"`
	AutoDiscoveryDatabase bool `toml:"auto_discovery_database"`
}

type dbQueryCache struct {
	PGStatActivityColumns  []string
	ActivityLastQueryStart time.Time
}

type Input struct {
	Address                string           `toml:"address"`
	Outputaddress          string           `toml:"outputaddress"`
	IgnoredDatabases       []string         `toml:"ignored_databases"`
	Databases              []string         `toml:"databases"`
	Timeout                datakit.Duration `toml:"connect_timeout"`
	Interval               datakit.Duration `toml:"interval"`
	MeasurementVersion     string           `toml:"measurement_version"`
	overrideMeasurement    string
	MetricExcludeList      []string          `toml:"metric_exclude_list"`
	Tags                   map[string]string `toml:"tags"`
	mergedTags             map[string]string
	Relations              []Relation        `toml:"relations"`
	CustomQuery            []*customQuery    `toml:"custom_queries"`
	Log                    *postgresqllog    `toml:"log"`
	Object                 pgObject          `toml:"object"`
	CollectFunctionMetrics bool              `toml:"collect_function_metrics"`
	DatabaseAutoDiscovery  DatabaseDiscovery `toml:"auto_discovery_database"`

	Uptime             int
	CollectCoStatus    string
	CollectCoErrMsg    string
	LastCustomerObject *customerObjectMeasurement

	Dbm         bool        `toml:"dbm"`
	DbmMetric   dbmMetric   `toml:"dbm_metric"`
	DbmSample   dbmSample   `toml:"dbm_sample"`
	DbmActivity dbmActivity `toml:"dbm_activity"`

	MaxLifetimeDeprecated string `toml:"max_lifetime,omitempty"`

	service          Service
	tail             *tailer.Tailer
	collectCache     map[point.Category][]*point.Point
	host             string
	port             uint16
	dbName           string
	databaseInstance string

	Election bool `toml:"election"`
	pause    atomic.Bool

	feeder dkio.Feeder
	tagger datakit.GlobalTagger

	versionMu sync.Mutex
	version   *semver.Version // Immutable after publication; concurrent readers use getVersion.
	isAurora  bool
	semStop   *cliutils.Sem // start stop signal
	ptsTime   time.Time

	collectFuncs        map[string]func() error
	relationMetrics     map[string]relationMetric
	metricQueryCache    map[string]*queryCacheItem
	databaseRateCache   map[string]map[string]databaseRateSample
	dbmMetricCache      *queryCacheItem
	dbmMetricValueCache map[string]*dbmMetricValueCache
	dbmMetricTotalCalls int64
	dbmMetricTotalTime  time.Time
	dbmQueryObjectCache *expirable.LRU[string, struct{}]

	statColumnCache map[string]bool
	dbSetting       map[string]string

	UpState int

	objectMetric *objectMertric
	dbQueryCache dbQueryCache
	dbmGroup     *goroutine.Group
}

type postgresqllog struct {
	Files             []string `toml:"files"`
	Pipeline          string   `toml:"pipeline"`
	IgnoreStatus      []string `toml:"ignore"`
	CharacterEncoding string   `toml:"character_encoding"`
	MultilineMatch    string   `toml:"multiline_match"`
}

func (*Input) Catalog() string {
	return catalogName
}

func (*Input) SampleConfig() string {
	return sampleConfig
}

func (*Input) AvailableArchs() []string {
	return datakit.AllOSWithElection
}

func (*Input) SampleMeasurement() []inputs.Measurement {
	return []inputs.Measurement{
		&postgresqlMeasurement{},
		&inputs.UpMeasurement{},
		&dbmQueryObjectMeasurement{},
		&dbmPlanObjectMeasurement{},
		&dbmActivityMeasurement{},
		&postgresqlObjectMeasurement{},
	}
}

func (*Input) PipelineConfig() map[string]string {
	return map[string]string{
		"postgresql": pipelineCfg,
	}
}

//nolint:lll
func (ipt *Input) LogExamples() map[string]map[string]string {
	return map[string]map[string]string{
		"postgresql": {
			"PostgreSQL log": `2021-05-31 15:23:45.110 CST [74305] test [pgAdmin 4 - DB:postgres] postgres [127.0.0.1] 60b48f01.12241 LOG: statement: 		SELECT psd.*, 2^31 - age(datfrozenxid) as wraparound, pg_database_size(psd.datname) as pg_database_size 		FROM pg_stat_database psd 		JOIN pg_database pd ON psd.datname = pd.datname 		WHERE psd.datname not ilike 'template%' AND psd.datname not ilike 'rdsadmin' 		AND psd.datname not ilike 'azure_maintenance' AND psd.datname not ilike 'postgres'`,
		},
	}
}

func (ipt *Input) ElectionEnabled() bool {
	return ipt.Election
}

func (ipt *Input) GetPipeline() []tailer.Option {
	opts := []tailer.Option{
		tailer.WithSource(inputName),
		tailer.WithService(inputName),
	}
	if ipt.Log != nil {
		opts = append(opts, tailer.WithPipeline(ipt.Log.Pipeline))
	}
	return opts
}

func (ipt *Input) SanitizedAddress() (sanitizedAddress string, err error) {
	var canonicalizedAddress string

	if ipt.Outputaddress != "" {
		return ipt.Outputaddress, nil
	}

	if strings.HasPrefix(ipt.Address, "postgres://") || strings.HasPrefix(ipt.Address, "postgresql://") {
		if canonicalizedAddress, err = parseURL(ipt.Address); err != nil {
			return sanitizedAddress, err
		}
	} else {
		canonicalizedAddress = ipt.Address
	}

	sanitizedAddress = kvMatcher.ReplaceAllString(canonicalizedAddress, "")

	return sanitizedAddress, err
}

func (ipt *Input) getQueryPoints(cache *queryCacheItem, dealColumnFn ...func(map[string]*interface{})) ([]*point.Point, error) {
	var (
		columns []string
		err     error
		points  []*point.Point
	)

	if cache == nil || cache.q == "" {
		return nil, fmt.Errorf("query cache is empty")
	}

	measurementInfo := cache.measurementInfo
	if measurementInfo == nil {
		measurementInfo = inputMeasurement{}.Info()
	}

	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), ipt.Timeout.Duration)
	defer cancel()

	rows, err := ipt.service.QueryByDatabase(ctx, cache.q, cache.db)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck

	sqlQueryCostSummary.WithLabelValues(measurementInfo.Name,
		measurementInfo.Name).Observe(time.Since(start).Seconds())
	if columns, err = rows.Columns(); err != nil {
		return nil, err
	}

	for rows.Next() {
		columnMap, err := ipt.service.GetColumnMap(rows, columns)
		if err != nil {
			return nil, err
		}
		if len(dealColumnFn) > 0 {
			for _, fn := range dealColumnFn {
				fn(columnMap)
			}
		}
		if point := ipt.makePoints(columnMap, measurementInfo); point != nil {
			if cache.db != "" {
				point.SetTag("db", cache.db)
			}
			point.SetTime(cache.ptsTime)
			points = append(points, point)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return points, nil
}

func (ipt *Input) executeQuery(cache *queryCacheItem, dealColumnFn ...func(map[string]*interface{})) error {
	// set point's time on non-custome query
	cache.ptsTime = ipt.ptsTime

	if points, err := ipt.getQueryPoints(cache, dealColumnFn...); err != nil {
		return fmt.Errorf("getQueryPoints error: %w", err)
	} else {
		ipt.collectCache[point.Metric] = append(ipt.collectCache[point.Metric], points...)
	}

	return nil
}

func (ipt *Input) getDBMetrics() error {
	cache, ok := ipt.metricQueryCache[DBMetric]
	if !ok {
		query := `
		SELECT psd.*,
			2^31 - age(datfrozenxid) as wraparound,
			psd.datname as db,
			pg_database_size(psd.datname) as database_size
		FROM pg_stat_database psd
		JOIN pg_database pd ON psd.datname = pd.datname
		WHERE psd.datname not ilike 'template%' AND psd.datname not ilike 'rdsadmin'
		AND psd.datname not ilike 'azure_maintenance'
		`
		if len(ipt.IgnoredDatabases) != 0 {
			query += fmt.Sprintf(` AND psd.datname NOT IN ('%s')`, strings.Join(ipt.IgnoredDatabases, "','"))
		} else if len(ipt.Databases) != 0 {
			query += fmt.Sprintf(` AND psd.datname IN ('%s')`, strings.Join(ipt.Databases, "','"))
		}

		cache = &queryCacheItem{
			q:               query,
			measurementInfo: inputMeasurement{}.Info(),
		}
		ipt.metricQueryCache[DBMetric] = cache
		l.Infof("Query for metric [%s]: %s", cache.measurementInfo.Name, query)
	}

	// Use actual sample times, not the aligned point timestamps.
	now := time.Now()
	next := make(map[string]map[string]databaseRateSample, len(ipt.databaseRateCache))
	err := ipt.executeQuery(cache, func(columns map[string]*interface{}) {
		dbColumn := columns["db"]
		if dbColumn == nil {
			return
		}
		db, ok := (*dbColumn).(string)
		if !ok || db == "" {
			return
		}
		next[db] = addDatabaseRates(columns, ipt.databaseRateCache[db], now)
	})
	if err != nil {
		return err
	}

	// Update the baseline after a successful query and prune missing databases.
	ipt.databaseRateCache = next
	return nil
}

func (ipt *Input) getAvailableDatabases() []string {
	if ipt.DatabaseAutoDiscovery.Enabled {
		return ipt.DatabaseAutoDiscovery.GetDatabases()
	} else {
		return []string{ipt.dbName}
	}
}

func (ipt *Input) getFunctionMetrics() error {
	if !ipt.CollectFunctionMetrics {
		return nil
	}

	cache, ok := ipt.metricQueryCache[FunctionMetric]
	if !ok {
		query := `
		WITH overloaded_funcs AS (
			SELECT funcname
				FROM pg_stat_user_functions s
				GROUP BY s.funcname
			HAVING COUNT(*) > 1
			)
		SELECT s.schemaname as schema,
					CASE WHEN o.funcname IS NULL OR p.proargnames IS NULL THEN p.proname
								ELSE p.proname || '_' || array_to_string(p.proargnames, '_')
						END function,
					s.calls as function_calls, s.total_time as function_total_time, s.self_time as function_self_time	
			FROM pg_proc p
			JOIN pg_stat_user_functions s
				ON p.oid = s.funcid
			LEFT JOIN overloaded_funcs o
				ON o.funcname = s.funcname;
		`
		cache = &queryCacheItem{
			q:               query,
			measurementInfo: functionMeasurementInfo,
		}
		ipt.metricQueryCache[FunctionMetric] = cache
		l.Infof("Query for metric [%s]: %s", cache.measurementInfo.Name, query)
	}

	for _, db := range ipt.getAvailableDatabases() {
		cache.db = db
		if err := ipt.executeQuery(cache); err != nil {
			l.Warnf("collect function metrics from database %s error: %s", db, err.Error())
		}
	}

	return nil
}

func (ipt *Input) getDynamicQueryMetrics() error {
	cache, ok := ipt.metricQueryCache[DynamicMetric]
	if !ok {
		query := `
		SELECT
		datname AS db,
		confl_tablespace,
		confl_lock,
		confl_snapshot,
		confl_bufferpin,
		confl_deadlock
	FROM pg_stat_database_conflicts
	`
		if len(ipt.IgnoredDatabases) != 0 {
			query += fmt.Sprintf(` WHERE datname NOT IN ('%s')`, strings.Join(ipt.IgnoredDatabases, "','"))
		} else if len(ipt.Databases) != 0 {
			query += fmt.Sprintf(` WHERE datname IN ('%s')`, strings.Join(ipt.Databases, "','"))
		}

		cache = &queryCacheItem{
			q:               query,
			measurementInfo: conflictMeasurement{}.Info(),
		}
		ipt.metricQueryCache[DynamicMetric] = cache
		l.Infof("Query for metric [%s], %s", cache.measurementInfo.Name, query)
	}

	return ipt.executeQuery(cache)
}

func (ipt *Input) getBgwMetrics() error {
	cache, ok := ipt.metricQueryCache[BgwriterMetric]

	// instance level metric
	if !ok {
		query := `
		select * FROM pg_stat_bgwriter
	`
		if !ipt.version.LessThan(*V170) {
			query = `
		SELECT
			cp.num_timed       AS checkpoints_timed,
			cp.num_requested   AS checkpoints_req,
			cp.buffers_written AS buffers_checkpoint,
			bg.buffers_clean,
			bg.maxwritten_clean,
			bg.buffers_alloc,
			cp.write_time      AS checkpoint_write_time,
			cp.sync_time       AS checkpoint_sync_time
		FROM pg_stat_bgwriter AS bg
		CROSS JOIN pg_stat_checkpointer AS cp
	`
		}
		cache = &queryCacheItem{
			q:               query,
			measurementInfo: bgwriterMeasurement{}.Info(),
		}
		ipt.metricQueryCache[BgwriterMetric] = cache
		l.Infof("Query for metric [%s]: %s", cache.measurementInfo.Name, query)
	}
	err := ipt.executeQuery(cache)
	return err
}

func (ipt *Input) getRelationMetrics() error {
	if len(ipt.Relations) == 0 {
		return fmt.Errorf("no relations set")
	}

	for idx, relation := range ipt.Relations {
		dbRegex := relation.DatabaseRegex
		dbs := []string{ipt.dbName}
		if len(relation.Databases) > 0 {
			dbs = relation.Databases
		} else if len(dbRegex) > 0 {
			if dbsTmp, err := ipt.getDBNames(dbRegex); err != nil {
				l.Warnf("getDBNames failed: %s, ignore this relation config: %+#v", err.Error(), relation)
				continue
			} else {
				dbs = dbsTmp
			}
		}

		for _, db := range dbs {
			for _, relationInfo := range ipt.relationMetrics {
				cacheName := fmt.Sprintf("%s_%s_%d", RelationMetric, relationInfo.name, idx)
				cache, ok := ipt.metricQueryCache[cacheName]

				if !ok {
					query := ipt.getRelationQuery(relation, relationInfo.query, relationInfo.schemaField)
					if len(query) == 0 {
						l.Warnf("relation query is empty, ignore %s", relationInfo.name)
						continue
					}

					cache = &queryCacheItem{
						q:               query,
						measurementInfo: relationInfo.measurementInfo,
					}
					ipt.metricQueryCache[cacheName] = cache
					l.Infof("Query for metric [%s], %s", cache.measurementInfo.Name, query)
				}

				cache.db = db
				if err := ipt.executeQuery(cache); err != nil {
					l.Warnf("collect %s error: %s", relationInfo.name, err.Error())
				}
			}
		}
	}

	return nil
}

func (ipt *Input) getArchiverMetrics() error {
	cache, ok := ipt.metricQueryCache[ArchiverMetric]
	if !ok {
		query := "select archived_count, failed_count as archived_failed_count FROM pg_stat_archiver"
		cache = &queryCacheItem{
			q:               query,
			measurementInfo: archiverMeasurement{}.Info(),
		}
		ipt.metricQueryCache[ArchiverMetric] = cache
		l.Infof("Query for metric [%s]: %s", cache.measurementInfo.Name, query)
	}

	return ipt.executeQuery(cache)
}

func (ipt *Input) getReplicationSlotMetrics() error {
	cache, ok := ipt.metricQueryCache[ReplicationSlot]
	if !ok {
		query := `
SELECT
    stat.slot_name,
    slot_type,
    CASE WHEN active THEN 'active' ELSE 'inactive' END,
    spill_txns, spill_count, spill_bytes,
    stream_txns, stream_count, stream_bytes,
    total_txns, total_bytes
FROM pg_stat_replication_slots AS stat
JOIN pg_replication_slots ON pg_replication_slots.slot_name = stat.slot_name
`
		cache = &queryCacheItem{
			q:               query,
			measurementInfo: replicationSlotMeasurement{}.Info(),
		}
		ipt.metricQueryCache[ReplicationSlot] = cache
		l.Infof("Query for metric [%s]: %s", cache.measurementInfo.Name, query)
	}

	return ipt.executeQuery(cache)
}

func (ipt *Input) getIOMetrics() error {
	cache, ok := ipt.metricQueryCache[IOMetric]
	if !ok {
		// PG16+
		query := `
SELECT backend_type,
       object,
       context,
       evictions,
       extend_time,
       extends,
       fsync_time,
       fsyncs,
       hits,
       read_time,
       reads,
       write_time,
       writes
FROM pg_stat_io
LIMIT 200
		`

		cache = &queryCacheItem{
			q:               query,
			measurementInfo: ioMeasurement{}.Info(),
		}
		ipt.metricQueryCache[IOMetric] = cache
		l.Infof("Query for metric [%s]: %s", cache.measurementInfo.Name, query)
	}

	return ipt.executeQuery(cache)
}

func (ipt *Input) getSlruMetrics() error {
	cache, ok := ipt.metricQueryCache[SlruMetric]
	if !ok {
		query := `
SELECT name, blks_zeroed, blks_hit, blks_read,
	blks_written , blks_exists, flushes, truncates
FROM pg_stat_slru
`
		cache = &queryCacheItem{
			q:               query,
			measurementInfo: slruMeasurement{}.Info(),
		}
		ipt.metricQueryCache[SlruMetric] = cache
		l.Infof("Query for metric [%s]: %s", cache.measurementInfo.Name, query)
	}
	return ipt.executeQuery(cache)
}

func (ipt *Input) getConnectionMetrics() error {
	cache, ok := ipt.metricQueryCache[ConnectionMetric]
	if !ok {
		query := `
		WITH max_con AS (SELECT setting::float FROM pg_settings WHERE name = 'max_connections')
		SELECT MAX(setting) AS max_connections, SUM(numbackends)/MAX(setting) AS percent_usage_connections
		FROM pg_stat_database, max_con
	`
		cache = &queryCacheItem{
			q:               query,
			measurementInfo: connectionMeasurement{}.Info(),
		}
		ipt.metricQueryCache[ConnectionMetric] = cache
		l.Infof("Query for metric [%s]: %s", cache.measurementInfo.Name, query)
	}

	err := ipt.executeQuery(cache)
	return err
}

const sqlGetDBNames = `
SELECT datname 
FROM pg_database 
WHERE datname not ilike 'template%' AND datname not ilike 'rdsadmin'
AND datname not ilike 'azure_maintenance' AND datname not ilike 'postgres'
`

func (ipt *Input) getDBNames(dbRegex string) ([]string, error) {
	if len(dbRegex) == 0 {
		return []string{}, nil
	}

	query := fmt.Sprintf("%s AND datname ~ '%s'", sqlGetDBNames, dbRegex)
	ctx, cancel := context.WithTimeout(context.Background(), ipt.Timeout.Duration)
	defer cancel()

	rows, err := ipt.service.QueryByDatabase(ctx, query, "")
	if err != nil {
		return nil, fmt.Errorf("query databases failed: %w", err)
	}

	defer rows.Close() //nolint:errcheck

	dbs := make([]string, 0)
	for rows.Next() {
		var dbName sql.NullString

		if err := rows.Scan(&dbName); err != nil {
			return nil, fmt.Errorf("scan database name failed: %w", err)
		}

		if dbName.Valid {
			dbs = append(dbs, dbName.String)
		}
	}

	return dbs, nil
}

func (ipt *Input) getRelationQuery(relation Relation, query, schemaField string) string {
	relationFilter := []string{}
	switch {
	case len(relation.RelationName) > 0:
		relationFilter = append(relationFilter, fmt.Sprintf("( relname = '%s'", relation.RelationName))
	case len(relation.RelationRegex) > 0:
		relationFilter = append(relationFilter, fmt.Sprintf("( relname ~ '%s'", relation.RelationRegex))
	default:
		l.Warnf("relation_name and relation_regex are both empty, ignore this relation config: %+#v", relation)
		return ""
	}

	if len(relation.Schemas) > 0 {
		schemaFilter := ""
		comma := ""
		for _, schema := range relation.Schemas {
			schemaFilter += fmt.Sprintf("%s'%s'", comma, schema)
			comma = ","
		}
		relationFilter = append(relationFilter, fmt.Sprintf("AND %s = ANY(array[%s]::text[])", schemaField, schemaFilter))
	}

	if strings.Contains(query, "FROM pg_locks") && len(relation.RelKind) > 0 {
		relKindFilter := ""
		comma := ""
		for _, k := range relation.RelKind {
			relKindFilter += fmt.Sprintf("%s'%s'", comma, k)
			comma = ","
		}
		relationFilter = append(relationFilter, fmt.Sprintf("AND relkind = ANY(array[%s])", relKindFilter))
	}

	relationFilter = append(relationFilter, ")")
	relationFilterString := strings.Join(relationFilter, " ")

	if len(relationFilterString) == 0 {
		return ""
	}

	return fmt.Sprintf(query, relationFilterString)
}

func (ipt *Input) setAurora() {
	ctx, cancel := context.WithTimeout(context.Background(), ipt.Timeout.Duration)
	defer cancel()

	rows, err := ipt.service.Query(ctx, "select AURORA_VERSION();")
	if err != nil {
		l.Debugf("The db is not aurora")
		return
	}

	defer rows.Close() //nolint:errcheck

	ipt.isAurora = true
}

// getVersion returns an immutable snapshot for the independent DBM collectors.
func (ipt *Input) getVersion() *semver.Version {
	ipt.versionMu.Lock()
	defer ipt.versionMu.Unlock()
	return ipt.version
}

func (ipt *Input) setVersion() error {
	ctx, cancel := context.WithTimeout(context.Background(), ipt.Timeout.Duration)
	defer cancel()

	rows, err := ipt.service.Query(ctx, "SHOW SERVER_VERSION;")
	if err != nil {
		return fmt.Errorf("query version failed: %w", err)
	}

	defer rows.Close() //nolint:errcheck

	var rawVersion string

	for rows.Next() {
		err := rows.Scan(&rawVersion)
		if err != nil {
			return err
		}
	}

	if err := rows.Err(); err != nil {
		return fmt.Errorf("read version failed: %w", err)
	}

	var parsedVersion *semver.Version
	if len(rawVersion) > 0 {
		if parsedVersion, err = semver.NewVersion(rawVersion); err != nil {
			parts := strings.Split(rawVersion, " ")
			if len(parts) == 0 {
				return fmt.Errorf("invalid postgresql raw version: %s", rawVersion)
			} else {
				verParts := strings.Split(parts[0], ".")
				verPartsInt := []int64{}
				for len(verParts) < 3 {
					verParts = append(verParts, "0")
				}

				isValid := true

				for _, v := range verParts {
					if vInt, err := strconv.ParseInt(v, 10, 64); err != nil {
						isValid = false
						break
					} else {
						verPartsInt = append(verPartsInt, vInt)
					}
				}
				if isValid {
					parsedVersion = &semver.Version{
						Major: verPartsInt[0],
						Minor: verPartsInt[1],
						Patch: verPartsInt[2],
					}
				} else { // eg 11beta3
					re := regexp.MustCompile(`(\d+)([a-zA-Z]+)(\d+)`)
					result := re.FindAllStringSubmatch(parts[0], -1)

					if len(result) == 0 {
						return fmt.Errorf("invalid postgresql version: %s", rawVersion)
					}

					version := result[0]

					if len(version) != 4 {
						return fmt.Errorf("parse postgresql version error: %+#v, raw version: %s", version, rawVersion)
					}

					major, err := strconv.ParseInt(version[1], 10, 64)
					if err != nil {
						return fmt.Errorf("invalid postgresql version: %s", rawVersion)
					}

					parsedVersion = &semver.Version{
						Major:      major,
						PreRelease: semver.PreRelease(fmt.Sprintf("%s.%s", version[2], version[3])),
					}
				}
			}
		}
	} else {
		return fmt.Errorf("empty postgresql version")
	}

	// Preserve the last valid snapshot until parsing has completed successfully.
	ipt.versionMu.Lock()
	ipt.version = parsedVersion
	ipt.versionMu.Unlock()
	return nil
}

func (ipt *Input) startService() error {
	if err := ipt.service.Ping(); err != nil {
		if err := ipt.service.Start(); err != nil {
			return fmt.Errorf("start service failed: %w", err)
		}
	}

	return nil
}

func (ipt *Input) Collect() error {
	var err error

	if err := ipt.startService(); err != nil {
		return fmt.Errorf("start service failed: %w", err)
	}

	if err := ipt.setVersion(); err != nil {
		return fmt.Errorf("set version failed: %w", err)
	}

	g := goroutine.NewGroup(goroutine.Option{Name: goroutine.GetInputName(inputName)})

	err = ipt.getUptime()
	if err != nil {
		l.Errorf("Failed to get uptime: %v", err)
	}

	// collect metrics
	g.Go(func(ctx context.Context) error {
		for name, collector := range ipt.collectFuncs {
			if err := collector(); err != nil {
				l.Warnf("collect %s metrics error: %s", name, err.Error())
			}
		}
		return nil
	})

	return g.Wait()
}

func (ipt *Input) makePoints(columnMap map[string]*interface{}, measurementInfo *inputs.MeasurementInfo) *point.Point {
	kvs := ipt.getKVs()
	if measurementInfo == nil {
		measurementInfo = inputMeasurement{}.Info()
	}

	for col, val := range columnMap {
		isMeasurementTag := false
		if _, ok := measurementInfo.Tags[col]; !ok {
			if _, ok := measurementInfo.Fields[col]; !ok {
				continue
			}
		} else {
			isMeasurementTag = true
		}

		// pgx numeric fields need explicit conversion; cast cannot handle the struct.
		if numeric, ok := (*val).(pgtype.Numeric); ok && !isMeasurementTag {
			value, err := numeric.Float64Value()
			if err == nil && value.Valid && (math.IsNaN(value.Float64) || math.IsInf(value.Float64, 0)) {
				err = fmt.Errorf("non-finite numeric value")
			}
			if err != nil {
				l.Warnf("skip metric %q field %q (pgtype.Numeric): cannot convert to finite float64: %s",
					measurementInfo.Name, col, err)
			} else if value.Valid {
				kvs = kvs.Set(col, value.Float64)
			}
			continue
		}

		stringVal := "" // unit8 to string
		if *val != nil {
			switch trueVal := (*val).(type) {
			case []uint8:
				stringVal = string(trueVal)
			case string:
				stringVal = trueVal
			default:
				stringVal = cast.ToString(trueVal)
			}

			if isMeasurementTag {
				kvs = kvs.SetTag(col, stringVal)
			} else {
				if len(stringVal) > 0 {
					kvs = kvs.Set(col, cast.ToFloat64(stringVal))
				} else {
					kvs = kvs.Set(col, *val)
				}
			}
		}
	}

	if kvs.FieldCount() > 0 {
		cat := point.Metric
		metricName := inputName
		if measurementInfo != nil {
			metricName = measurementInfo.Name
			cat = measurementInfo.Cat
		}

		opts := ipt.getKVsOpts(cat)
		return point.NewPoint(metricName, kvs, opts...)
	}

	return nil
}

func (ipt *Input) getKVs() point.KVs {
	var kvs point.KVs

	// add extended tags
	for k, v := range ipt.mergedTags {
		kvs = kvs.AddTag(k, v)
	}

	return kvs
}

func (ipt *Input) getSQLColumns(sql string) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), ipt.Timeout.Duration)
	defer cancel()

	rows, err := ipt.service.Query(ctx, sql)
	if err != nil {
		return nil, fmt.Errorf("query sql failed: %w", err)
	}
	defer rows.Close()

	columns, err := rows.Columns()
	if err != nil {
		return nil, fmt.Errorf("get columns failed: %w", err)
	}

	return columns, nil
}

func (ipt *Input) getKVsOpts(categorys ...point.Category) []point.Option {
	var opts []point.Option

	category := point.Metric
	if len(categorys) > 0 {
		category = categorys[0]
	}

	switch category { //nolint:exhaustive
	case point.Logging:
		opts = point.DefaultLoggingOptions()
	case point.Metric:
		opts = point.DefaultMetricOptions()
	case point.Object:
		opts = point.DefaultObjectOptions()
	default:
		opts = point.DefaultMetricOptions()
	}

	return opts
}

func (ipt *Input) RunPipeline() {
	if ipt.Log == nil || len(ipt.Log.Files) == 0 {
		return
	}

	opts := []tailer.Option{
		tailer.WithSource(inputName),
		tailer.WithService(inputName),
		tailer.WithPipeline(ipt.Log.Pipeline),
		tailer.WithIgnoredStatuses(ipt.Log.IgnoreStatus),
		tailer.WithCharacterEncoding(ipt.Log.CharacterEncoding),
		tailer.EnableMultiline(true),
		tailer.WithMaxMultilineLength(int64(float64(config.Cfg.Dataway.MaxRawBodySize) * 0.8)),
		tailer.WithMultilinePattern(ipt.Log.MultilineMatch),
		tailer.WithExtraTags(inputs.MergeTags(ipt.tagger.HostTags(), ipt.Tags, "")),
		tailer.EnableDebugFields(config.Cfg.EnableDebugFields),
	}

	var err error
	ipt.tail, err = tailer.NewTailer(ipt.Log.Files, opts...)
	if err != nil {
		l.Error(err)
		ipt.feeder.FeedLastError(err.Error(),
			metrics.WithLastErrorInput(inputName),
		)
		return
	}

	g := goroutine.NewGroup(goroutine.Option{Name: "inputs_postgresql"})
	g.Go(func(ctx context.Context) error {
		ipt.tail.Start()
		return nil
	})
}

const (
	maxInterval = 10 * time.Minute
	minInterval = 10 * time.Second
)

func (ipt *Input) initDB() error {
	if ipt.Timeout.Duration <= 0 {
		ipt.Timeout.Duration = 10 * time.Second
	}

	config, err := pgxpool.ParseConfig(ipt.Address)
	if err != nil {
		// The parser error may contain credentials or password fragments.
		return fmt.Errorf("invalid PostgreSQL connection configuration; check address syntax and connection options")
	}
	ipt.port = config.ConnConfig.Port
	ipt.host = config.ConnConfig.Host

	ipt.service.SetTimeout(ipt.Timeout)
	ipt.service.SetAddress(ipt.Address)
	err = ipt.service.Start()
	if err != nil {
		return err
	}

	if err := ipt.setVersion(); err != nil {
		return err
	}

	ipt.setAurora()

	// set default Tags
	dbName, err := getDBName(ipt.Address)
	if err != nil {
		l.Warnf("get db name error (host=%q port=%d): invalid PostgreSQL connection URL, use postgres instead", ipt.host, ipt.port)
		dbName = "postgres"
	}
	ipt.dbName = dbName

	if ipt.Tags == nil {
		ipt.Tags = map[string]string{}
	}

	return nil
}

func (ipt *Input) initCfg() {
	ipt.collectCache = map[point.Category][]*point.Point{}

	if ipt.Election {
		ipt.mergedTags = inputs.MergeTags(ipt.tagger.ElectionTags(), ipt.Tags, ipt.host)
	} else {
		ipt.mergedTags = inputs.MergeTags(ipt.tagger.HostTags(), ipt.Tags, ipt.host)
	}

	if _, ok := ipt.mergedTags["server"]; !ok {
		ipt.mergedTags["server"] = fmt.Sprintf("%s:%d", ipt.host, ipt.port)
	}

	if instanceTag, ok := ipt.Tags["database_instance"]; ok && instanceTag != "" {
		ipt.databaseInstance = instanceTag
	} else if instanceID := ipt.getDatabaseInstance(); instanceID != "" {
		ipt.databaseInstance = instanceID
	}
	if ipt.databaseInstance != "" {
		ipt.mergedTags["database_instance"] = ipt.databaseInstance
	} else {
		ipt.mergedTags["database_instance"] = fmt.Sprintf("%s:%d", ipt.host, ipt.port)
	}

	l.Infof("merged tags: %+#v", ipt.mergedTags)

	// init query cache
	ipt.metricQueryCache = map[string]*queryCacheItem{}
	ipt.databaseRateCache = nil

	// setup collectors
	ipt.collectFuncs = map[string]func() error{
		"postgresql":             ipt.getDBMetrics,
		"postgresql_function":    ipt.getFunctionMetrics,
		"postgresql_replication": ipt.getReplicationMetrics,
		"postgresql_bgwriter":    ipt.getBgwMetrics,
		"postgresql_connection":  ipt.getConnectionMetrics,
	}

	if V140.LessThan(*ipt.version) || V140.Equal(*ipt.version) {
		ipt.collectFuncs["postgresql_replication_slot"] = ipt.getReplicationSlotMetrics
	}

	if V130.LessThan(*ipt.version) || V130.Equal(*ipt.version) {
		ipt.collectFuncs["postgresql_slru"] = ipt.getSlruMetrics
	}

	if V92.LessThan(*ipt.version) || V92.Equal(*ipt.version) {
		ipt.collectFuncs["postgresql_conflict"] = ipt.getDynamicQueryMetrics
	}

	if V94.LessThan(*ipt.version) || V94.Equal(*ipt.version) {
		ipt.collectFuncs["postgresql_archiver"] = ipt.getArchiverMetrics
	}

	if V160.LessThan(*ipt.version) || V160.Equal(*ipt.version) {
		ipt.collectFuncs["postgresql_io"] = ipt.getIOMetrics
	}

	ipt.relationMetrics = map[string]relationMetric{}
	for _, m := range relationMetrics {
		ipt.relationMetrics[m.measurementInfo.Name] = m
	}

	for _, metric := range ipt.MetricExcludeList {
		delete(ipt.collectFuncs, metric)
		delete(ipt.relationMetrics, metric)
	}

	if len(ipt.Relations) > 0 {
		ipt.collectFuncs["relation"] = ipt.getRelationMetrics
	}

	ipt.Object.name = fmt.Sprintf("%s:%d", ipt.host, ipt.port)

	if ipt.Object.Enable {
		ipt.objectMetric = &objectMertric{}
		ipt.collectFuncs["database"] = ipt.collectDatabaseObject
	}

	if ipt.Dbm {
		if ipt.DbmMetric.Interval.Duration <= 0 {
			ipt.DbmMetric.Interval.Duration = defaultDbmMetricInterval
		}
		ipt.DbmMetric.Interval.Duration = config.ProtectedInterval(minInterval, maxInterval, ipt.DbmMetric.Interval.Duration)

		if ipt.DbmActivity.Interval.Duration <= 0 {
			ipt.DbmActivity.Interval.Duration = defaultDbmActivityInterval
		}
		ipt.DbmActivity.Interval.Duration = config.ProtectedInterval(minInterval, maxInterval, ipt.DbmActivity.Interval.Duration)

		if ipt.DbmSample.Enabled {
			explainCacheTTL := ipt.DbmSample.ExplainCacheTTL.Duration
			if explainCacheTTL <= 0 {
				explainCacheTTL = 10 * time.Minute
			}
			ipt.DbmSample.explainCache = &util.CacheLimit{
				Size: 1000,
				TTL:  int64(explainCacheTTL.Seconds()),
			}
			ipt.DbmSample.explainErrorCache = expirable.NewLRU[string, struct{}](5000, nil, 24*time.Hour)

			ipt.DbmSample.ExplainFunction = strings.TrimSpace(ipt.DbmSample.ExplainFunction)
			if ipt.DbmSample.ExplainFunction == "" {
				ipt.DbmSample.ExplainFunction = defaultExplainFunction
			}
			if i, err := NewExplainParameterizedQueries(ipt, ipt.DbmSample.ExplainFunction); err != nil {
				l.Warnf("failed to init explain parameterized queries: %s", err.Error())
			} else {
				ipt.DbmSample.explainParameterizedInstance = i
			}
		}
	}
}

func (ipt *Input) getDatabaseInstance() string {
	ctx, cancel := context.WithTimeout(context.Background(), ipt.Timeout.Duration)
	defer cancel()

	rows, err := ipt.service.Query(ctx, "SELECT system_identifier FROM pg_control_system()")
	if err != nil {
		l.Warnf("get postgresql system_identifier failed: %s", err.Error())
		return ""
	}
	defer rows.Close()

	var systemIdentifier string
	if rows.Next() {
		if err := rows.Scan(&systemIdentifier); err != nil {
			l.Warnf("scan postgresql system_identifier failed: %s", err.Error())
			return ""
		}
	}

	return systemIdentifier
}

func (ipt *Input) Run() {
	l = logger.SLogger(inputName)

	if config.IsOverrideMeasurement(ipt.MeasurementVersion) {
		ipt.overrideMeasurement = measurementPostgreSQL
	}

	ipt.Interval.Duration = config.ProtectedInterval(minInterval, maxInterval, ipt.Interval.Duration)

	tick := time.NewTicker(ipt.Interval.Duration)

	defer tick.Stop()

	// try init
	for {
		if ipt.pause.Load() {
			l.Debug("not leader, database initialization skipped")
		} else if err := ipt.initDB(); err != nil {
			ipt.FeedCoByErr(err)
			l.Errorf("failed to init postgresql (host=%q port=%d): %s", ipt.host, ipt.port, err.Error())
			ipt.feeder.FeedLastError(err.Error(),
				metrics.WithLastErrorInput(inputName),
				metrics.WithLastErrorCategory(point.Metric),
			)

			ipt.FeedUpMetric()
		} else {
			break
		}
		select {
		case <-datakit.Exit.Wait():
			ipt.exit()
			l.Infof(fmt.Sprintf("%s exit", inputName))
			return

		case <-ipt.semStop.Wait():
			ipt.exit()
			return

		case <-tick.C:
		}
	}

	ipt.initCfg()

	defer ipt.service.Stop() //nolint:errcheck

	// discovery databases
	if ipt.DatabaseAutoDiscovery.Enabled {
		if err := ipt.DatabaseAutoDiscovery.init(ipt); err != nil {
			l.Errorf("failed to init database auto discovery: %s", err.Error())
			return
		}
		ipt.DatabaseAutoDiscovery.Start()
	}

	// run custom queries
	ipt.runCustomQueries()

	// run dbm collectors
	ipt.runDbmCollectors()

	ipt.ptsTime = ntp.Now()

	for {
		if ipt.pause.Load() {
			l.Debugf("not leader, skipped")
		} else {
			ipt.setUpState()
			start := time.Now()
			if err := ipt.Collect(); err != nil {
				ipt.feeder.FeedLastError(err.Error(),
					metrics.WithLastErrorInput(inputName),
				)
				l.Error(err)
				ipt.setErrUpState()
			}

			for category, points := range ipt.collectCache {
				if len(points) > 0 {
					feedName := inputName

					switch category { // nolint: exhaustive
					case point.CustomObject:
						feedName = customObjectFeedName
					case point.Logging:
						feedName = loggingFeedName
					case point.Object:
						feedName = objectFeedName
					}

					opts := []dkio.FeedOption{
						dkio.WithCollectCost(time.Since(start)),
						dkio.WithElection(ipt.Election),
						dkio.WithSource(feedName),
						dkio.WithInput(inputName),
					}
					if category == point.Metric {
						opts = append(opts, dkio.WithMeasurement(ipt.overrideMeasurement))
					}

					if err := ipt.feeder.Feed(category, points, opts...); err != nil {
						ipt.feeder.FeedLastError(err.Error(),
							metrics.WithLastErrorInput(inputName),
						)
						l.Errorf("feed : %s", err)
					}

					ipt.collectCache[category] = ipt.collectCache[category][:0]
				}
			}

			ipt.FeedUpMetric()

			ipt.FeedCoPts()
		}

		select {
		case <-datakit.Exit.Wait():
			ipt.exit()
			l.Info("postgresql exit")
			return

		case <-ipt.semStop.Wait():
			ipt.exit()
			l.Info("postgresql return")
			return

		case tt := <-tick.C:
			ipt.ptsTime = inputs.AlignTime(tt, ipt.ptsTime, ipt.Interval.Duration)
		}
	}
}

func (ipt *Input) runDbmCollectors() {
	if !ipt.Dbm {
		return
	}

	dbmMetricEnabled := ipt.DbmMetric.Enabled
	dbmSampleEnabled := ipt.DbmSample.Enabled
	dbmActivityEnabled := ipt.DbmActivity.Enabled
	if !dbmMetricEnabled && !dbmSampleEnabled && !dbmActivityEnabled {
		return
	}

	if err := ipt.loadDbmPgSettings(); err != nil {
		l.Warnf("load dbm pg_settings failed: %s", err.Error())
	}

	ipt.dbmGroup = goroutine.NewGroup(goroutine.Option{Name: "postgresql_dbm"})

	if dbmMetricEnabled {
		ipt.dbmGroup.Go(func(ctx context.Context) error {
			ipt.runDbmMetricCollector()
			return nil
		})
	}

	if dbmSampleEnabled || dbmActivityEnabled {
		ipt.dbmGroup.Go(func(ctx context.Context) error {
			ipt.runDbmSampleActivityCollector()
			return nil
		})
	}
}

func (ipt *Input) runDbmMetricCollector() {
	duration := ipt.DbmMetric.Interval.Duration
	if duration <= 0 {
		duration = defaultDbmMetricInterval
	}

	tick := time.NewTicker(duration)
	defer tick.Stop()

	ptsTime := ntp.Now()
	for {
		if ipt.pause.Load() {
			l.Debugf("not leader, DBM metric collection skipped")
		} else {
			collectStart := time.Now()
			points, rows, err := ipt.collectDbmMetricWithRows(ptsTime)
			if err != nil {
				l.Errorf("collectDbmMetric failed: %s", err.Error())
			} else {
				ipt.collectDbmQueries(rows, ptsTime)
			}

			if len(points) > 0 {
				if err := ipt.feeder.Feed(point.Metric, points,
					dkio.WithCollectCost(time.Since(collectStart)),
					dkio.WithElection(ipt.Election),
					dkio.WithSource(dbmFeedName),
					dkio.WithMeasurement(ipt.overrideMeasurement),
					dkio.WithInput(inputName),
				); err != nil {
					ipt.feeder.FeedLastError(err.Error(),
						metrics.WithLastErrorInput(inputName),
						metrics.WithLastErrorCategory(point.Metric),
					)
					l.Errorf("feed dbm metric failed: %s", err.Error())
				}
			}
		}

		select {
		case <-datakit.Exit.Wait():
			l.Info("DBM metric collection exit")
			return
		case <-ipt.semStop.Wait():
			l.Info("DBM metric collection return")
			return
		case tt := <-tick.C:
			ptsTime = inputs.AlignTime(tt, ptsTime, duration)
		}
	}
}

func (ipt *Input) runDbmSampleActivityCollector() {
	duration := ipt.DbmActivity.Interval.Duration
	if duration <= 0 {
		duration = defaultDbmActivityInterval
	}

	tick := time.NewTicker(duration)
	defer tick.Stop()

	ptsTime := ntp.Now()
	for {
		if ipt.pause.Load() {
			l.Debugf("not leader, DBM sample/activity collection skipped")
		} else {
			rows, err := ipt.collectDbmActivityRows()
			if err != nil {
				l.Errorf("collectDbmActivityRows failed: %s", err.Error())
			} else {
				activityStart := time.Now()
				if ipt.DbmActivity.Enabled {
					activityPts := ipt.collectSampleActivity(rows, ptsTime)
					if len(activityPts) > 0 {
						if err := ipt.feeder.Feed(point.Logging, activityPts,
							dkio.WithCollectCost(time.Since(activityStart)),
							dkio.WithElection(ipt.Election),
							dkio.WithSource(loggingFeedName),
						); err != nil {
							ipt.feeder.FeedLastError(err.Error(),
								metrics.WithLastErrorInput(inputName),
								metrics.WithLastErrorCategory(point.Logging),
							)
							l.Errorf("feed dbm activity failed: %s", err.Error())
						}
					}
				}

				ipt.collectDbmSessionMetrics(rows, ptsTime)

				if ipt.DbmSample.Enabled {
					planStart := time.Now()
					samplePts := ipt.collectSamplePlans(rows, ptsTime, duration)
					if len(samplePts) > 0 {
						if err := ipt.feeder.Feed(point.Object, samplePts,
							dkio.WithCollectCost(time.Since(planStart)),
							dkio.WithElection(ipt.Election),
							dkio.WithSource(dbmFeedName),
						); err != nil {
							ipt.feeder.FeedLastError(err.Error(),
								metrics.WithLastErrorInput(inputName),
								metrics.WithLastErrorCategory(point.Object),
							)
							l.Errorf("feed dbm sample(plan object) failed: %s", err.Error())
						}
					}
				}
			}

			if err := ipt.collectDbmConnections(ptsTime); err != nil {
				l.Errorf("collectDbmConnections failed: %s", err.Error())
			}
		}

		select {
		case <-datakit.Exit.Wait():
			l.Info("DBM sample/activity collection exit")
			return
		case <-ipt.semStop.Wait():
			l.Info("DBM sample/activity collection return")
			return
		case tt := <-tick.C:
			ptsTime = inputs.AlignTime(tt, ptsTime, duration)
		}
	}
}

func (ipt *Input) exit() {
	if ipt.tail != nil {
		ipt.tail.Close()
		l.Info("postgresql log exit")
	}
}

func (ipt *Input) Terminate() {
	if ipt.semStop != nil {
		ipt.semStop.Close()
	}
}

func (ipt *Input) Pause() error {
	ipt.pause.Store(true)
	return nil
}

func (ipt *Input) Resume() error {
	ipt.pause.Store(false)
	return nil
}

// getDBName parses out the DB name from an input URI.
// It returns the name of the DB or "postgres" if none is specified.
func getDBName(uri string) (string, error) {
	u, err := url.Parse(uri)
	if err != nil {
		return "", err
	}

	if u.Path != "" {
		return u.Path[1:], nil
	}

	return "postgres", nil
}

func parseURL(uri string) (string, error) {
	u, err := url.Parse(uri)
	if err != nil {
		return "", err
	}

	if u.Scheme != "postgres" && u.Scheme != "postgresql" {
		return "", fmt.Errorf("invalid connection protocol: %s", u.Scheme)
	}

	var kvs []string
	escaper := strings.NewReplacer(` `, `\ `, `'`, `\'`, `\`, `\\`)
	accrue := func(k, v string) {
		if v != "" {
			kvs = append(kvs, k+"="+escaper.Replace(v))
		}
	}

	if u.User != nil {
		v := u.User.Username()
		accrue("user", v)

		v, _ = u.User.Password()
		accrue("password", v)
	}

	if host, port, err := net.SplitHostPort(u.Host); err != nil {
		accrue("host", u.Host)
	} else {
		accrue("host", host)
		accrue("port", port)
	}

	if u.Path != "" {
		accrue("dbname", u.Path[1:])
	}

	q := u.Query()
	for k := range q {
		accrue(k, q.Get(k))
	}

	sort.Strings(kvs)
	return strings.Join(kvs, " "), nil
}

func NewInput(service Service) *Input {
	input := &Input{
		Election:               true,
		MeasurementVersion:     "v2",
		Timeout:                datakit.Duration{Duration: 10 * time.Second},
		feeder:                 dkio.DefaultFeeder(),
		tagger:                 datakit.DefaultGlobalTagger(),
		semStop:                cliutils.NewSem(),
		pause:                  atomic.Bool{},
		CollectFunctionMetrics: false,
		Object: pgObject{
			Enable:   true,
			Interval: datakit.Duration{Duration: 600 * time.Second},
			CollectSchemas: configCollectSchemas{
				Enabled:               true,
				MaxTables:             300,
				MaxDatabases:          100,
				AutoDiscoveryDatabase: false,
			},
		},
		DatabaseAutoDiscovery: DatabaseDiscovery{
			Enabled: false,
		},
		Dbm: false,
		DbmMetric: dbmMetric{
			Enabled:           true,
			Interval:          datakit.Duration{Duration: defaultDbmMetricInterval},
			QueryTextMaxBytes: defaultQueryTextMaxBytes,
		},
		DbmActivity: dbmActivity{
			Enabled:  true,
			Interval: datakit.Duration{Duration: defaultDbmActivityInterval},
		},
		DbmSample: dbmSample{
			Enabled:         true,
			ExplainFunction: defaultExplainFunction,
			ExplainCacheTTL: datakit.Duration{Duration: 10 * time.Minute},
			PlanCacheTTL:    datakit.Duration{Duration: time.Hour},
		},
	}
	input.service = service
	return input
}

func defaultInput() *Input {
	return NewInput(&SQLService{})
}

func init() { //nolint:gochecknoinits
	inputs.Add(inputName, func() inputs.Input {
		return defaultInput()
	})
}
