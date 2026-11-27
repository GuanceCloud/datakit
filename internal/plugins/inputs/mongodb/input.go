// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

// Package mongodb collects MongoDB metrics.
package mongodb

import (
	"context"
	"fmt"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/GuanceCloud/cliutils"
	"github.com/GuanceCloud/cliutils/logger"
	"github.com/GuanceCloud/cliutils/point"
	lru "github.com/hashicorp/golang-lru/v2"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/config"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/goroutine"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/metrics"
	dknet "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/net"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/ntp"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/tailer"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"go.mongodb.org/mongo-driver/mongo/readpref"
)

var _ inputs.ElectionInput = &Input{}

var (
	catalogName          = "db"
	inputName            = "mongodb"
	dbmFeedName          = dkio.FeedSource(inputName, "DBM")
	customObjectFeedName = dkio.FeedSource(inputName, "CO")
	objectFeedName       = dkio.FeedSource(inputName, "O")
	sampleConfig         = `
[[inputs.mongodb]]
  ## Gathering interval
  interval = "10s"

  ## Specify one single Mongodb server. These server related fields will be ignored when the 'servers' field is not empty.
  ## connection_format is a string in the standard connection format (mongodb://) or SRV connection format (mongodb+srv://).
  connection_format = "mongodb://"

  ## The host and port. 
  host_port = "127.0.0.1:27017"

  ## Username
  username = "datakit"

  ## Password
  password = "<PASS>"

  ## The authentication database to use.
  # default_db = "admin"

  ## A query string that specifies connection specific options as <name>=<value> pairs.
  # query_string = "authSource=admin&authMechanism=SCRAM-SHA-256"

  ## When true, collect replica set stats
  gather_replica_set_stats = false

  ## When true, collect cluster stats
  ## Note that the query that counts jumbo chunks triggers a COLLSCAN, which may have an impact on performance.
  gather_cluster_stats = false

  ## When true, collect per database stats
  gather_per_db_stats = true

  ## When true, collect per collection stats
  gather_per_col_stats = true

  ## List of db where collections stats are collected, If empty, all dbs are concerned.
  col_stats_dbs = []

  ## When true, collect top command stats.
  gather_top_stat = true

  ## Set true to enable election
  election = true

  ## TLS connection config
  # ca_certs = ["/etc/ssl/certs/mongod.cert.pem"]
  # cert = "/etc/ssl/certs/mongo.cert.pem"
  # cert_key = "/etc/ssl/certs/mongo.key.pem"
  # insecure_skip_verify = true
  # server_name = ""

  ## Database Monitoring configuration.
  [inputs.mongodb.dbm]
    enabled = false
    ## Databases whose Database Monitoring data are collected.
    ## Empty means all databases except admin for Query Metrics and Activity.
    ## Slow Operations auto-discovers at most 100 databases and refreshes the list every 10 minutes.
    databases = []

  ## Query metrics require MongoDB 8.0 or later.
  [inputs.mongodb.dbm.query_metrics]
    enabled = true
    interval = "60s"
    ## Maximum number of query statistic entries collected per interval.
    limit = 10000
    ## Maximum number of obfuscated query bytes stored in the query_text tag (default: 512, maximum: 1024).
    query_text_max_bytes = 512

  ## Activity captures currently running operations from the $currentOp aggregation stage.
  [inputs.mongodb.dbm.activity]
    enabled = true
    interval = "10s"

  ## Slow Operations collects completed operations recorded in each database's system.profile collection.
  [inputs.mongodb.dbm.slow_operations]
    enabled = false
    interval = "10s"
    max_operations = 1000

  ## Sample execution plans from enabled Activity and Slow Operations collectors using queryPlanner.
  [inputs.mongodb.dbm.execution_plans]
    enabled = false
    explain_timeout = "1s"
    ## Maximum samples per collection interval, separately for each source.
    max_plans = 20
    explain_cache_ttl = "5m"
    plan_cache_ttl = "1h"

  ## collect mongodb object
  [inputs.mongodb.object]
    ## Set true to enable mongodb object collection
    enabled = true

    ## interval to collect mongodb object which will be greater than collection interval
    interval = "600s"

  ## Mongodb log files and Grok Pipeline files configuration
  # [inputs.mongodb.log]
    # files = ["/var/log/mongodb/mongod.log"]
    # pipeline = "mongod.p"

  ## Customer tags, if set will be seen with every metric.
  # [inputs.mongodb.tags]
    # "key1" = "value1"
    # "key2" = "value2"
    # ...
`
	pipelineConfig = `
  json(_, t, "tmp")
  json(tmp, ` + "`" + "$date" + "`" + `, "time")
  json(_, s, "status")
  json(_, c, "component")
  json(_, msg, "msg")
  json(_, ctx, "context")
  drop_key(tmp)
  default_time(time)
`
)

var (
	log     = logger.DefaultSLogger(inputName)
	defTags map[string]string
)

type mongodblog struct {
	Files             []string `toml:"files"`
	Pipeline          string   `toml:"pipeline"`
	IgnoreStatus      []string `toml:"ignore"`
	CharacterEncoding string   `toml:"character_encoding"`
	MultilineMatch    string   `toml:"multiline_match"`
}

type mongodbObject struct {
	Enable   bool             `toml:"enabled"`
	Interval datakit.Duration `toml:"interval"`
}

type Input struct {
	TLSConf               *dknet.TLSClientConfig `toml:"tlsconf"` // deprecated
	Interval              datakit.Duration       `toml:"interval"`
	HostPort              string                 `toml:"host_port"`
	ConnectionFormat      string                 `toml:"connection_format"`
	Username              string                 `toml:"username"`
	Password              string                 `toml:"password"`
	DefaultDB             string                 `toml:"default_db"`
	QueryString           string                 `toml:"query_string"`
	Servers               []string               `toml:"servers"`
	GatherReplicaSetStats bool                   `toml:"gather_replica_set_stats"`
	GatherClusterStats    bool                   `toml:"gather_cluster_stats"`
	GatherPerDBStats      bool                   `toml:"gather_per_db_stats"`
	GatherPerColStats     bool                   `toml:"gather_per_col_stats"`
	ColStatsDBs           []string               `toml:"col_stats_dbs"`
	GatherTopStat         bool                   `toml:"gather_top_stat"`
	Dbm                   *dbmConfig             `toml:"dbm"`
	Object                mongodbObject          `toml:"object"`
	Election              bool                   `toml:"election"`

	Version            string
	Uptime             int
	CollectCoStatus    string
	CollectCoErrMsg    string
	LastCustomerObject *customerObjectMeasurement

	*dknet.TLSClientConfig
	MgoDBLog *mongodblog       `toml:"log"`
	Tags     map[string]string `toml:"tags"`
	mgoSvrs  []*MongodbServer
	tail     *tailer.Tailer
	pause    atomic.Bool
	semStop  *cliutils.Sem // start stop signal
	feeder   dkio.Feeder
	Tagger   datakit.GlobalTagger

	queryMetricsState   *queryMetricsState
	slowOperationsState *slowOperationsState
	dbmExplainMu        sync.Mutex
	dbmExplainCache     *lru.Cache[string, time.Time]
	dbmPlanCache        *lru.Cache[string, time.Time]

	UpState int
}

func (*Input) Catalog() string { return catalogName }

func (*Input) AvailableArchs() []string { return datakit.AllOSWithElection }

func (*Input) SampleMeasurement() []inputs.Measurement {
	return []inputs.Measurement{
		&mongodbMeasurement{},
		&mongodbDBMeasurement{},
		&mongodbColMeasurement{},
		&mongodbShardMeasurement{},
		&mongodbTopMeasurement{},
		&mongodbDBMMetricMeasurement{},
		&mongodbDBMOperationMeasurement{},
		&mongodbDBMActivityMeasurement{},
		&mongodbDBMSlowQueryMeasurement{},
		&customerObjectMeasurement{},
		&mongodbObjectMeasurement{},
		&mongodbDBMQueryObjectMeasurement{},
		&mongodbDBMPlanMeasurement{},
		&inputs.UpMeasurement{},
	}
}

func (*Input) SampleConfig() string { return sampleConfig }

//nolint:lll
func (*Input) LogExamples() map[string]map[string]string {
	return map[string]map[string]string{
		inputName: {
			"MongoDB log": `{"t":{"$date":"2021-06-03T09:12:19.977+00:00"},"s":"I", "c":"STORAGE", "id":22430, "ctx":"WTCheckpointThread","msg":"WiredTiger message","attr":{"message":"[1622711539:977142][1:0x7f1b9f159700], WT_SESSION.checkpoint: [WT_VERB_CHECKPOINT_PROGRESS] saving checkpoint snapshot min: 653, snapshot max: 653 snapshot count: 0, oldest timestamp: (0, 0) , meta checkpoint timestamp: (0, 0)"}}`,
		},
	}
}

func (ipt *Input) ElectionEnabled() bool {
	return ipt.Election
}

func (*Input) PipelineConfig() map[string]string {
	return map[string]string{inputName: pipelineConfig}
}

func (ipt *Input) GetPipeline() []tailer.Option {
	opts := []tailer.Option{
		tailer.WithSource(inputName),
		tailer.WithService(inputName),
	}
	if ipt.MgoDBLog != nil {
		opts = append(opts, tailer.WithPipeline(ipt.MgoDBLog.Pipeline))
	}
	return opts
}

func (ipt *Input) RunPipeline() {
	if ipt.MgoDBLog == nil || len(ipt.MgoDBLog.Files) == 0 {
		return
	}

	opts := []tailer.Option{
		tailer.WithSource(inputName),
		tailer.WithService(inputName),
		tailer.WithPipeline(ipt.MgoDBLog.Pipeline),
		tailer.WithIgnoredStatuses(ipt.MgoDBLog.IgnoreStatus),
		tailer.WithCharacterEncoding(ipt.MgoDBLog.CharacterEncoding),
		tailer.EnableMultiline(true),
		tailer.WithMaxMultilineLength(int64(float64(config.Cfg.Dataway.MaxRawBodySize) * 0.8)),
		tailer.WithMultilinePattern(ipt.MgoDBLog.MultilineMatch),
		tailer.WithExtraTags(inputs.MergeTags(ipt.Tagger.HostTags(), ipt.Tags, "")),
		tailer.EnableDebugFields(config.Cfg.EnableDebugFields),
	}

	var err error
	ipt.tail, err = tailer.NewTailer(ipt.MgoDBLog.Files, opts...)
	if err != nil {
		log.Errorf("NewTailer: %s", err)

		ipt.feeder.FeedLastError(err.Error(),
			metrics.WithLastErrorInput(inputName),
		)
		return
	}

	g := goroutine.NewGroup(goroutine.Option{Name: "inputs_mongodb"})
	g.Go(func(ctx context.Context) error {
		ipt.tail.Start()
		return nil
	})
}

func (ipt *Input) tryInitServers() {
	if len(ipt.mgoSvrs) > 0 {
		return
	}

	if len(ipt.Servers) == 0 && len(ipt.HostPort) != 0 {
		server := ""
		if len(ipt.ConnectionFormat) == 0 {
			server += "mongodb://"
		} else {
			server += ipt.ConnectionFormat
		}

		if len(ipt.Username) != 0 {
			server += fmt.Sprintf("%s:%s@", url.QueryEscape(ipt.Username), url.QueryEscape(ipt.Password))
		}

		server += ipt.HostPort

		slash := ""
		if len(ipt.DefaultDB) != 0 {
			server += fmt.Sprintf("/%s", ipt.DefaultDB)
		} else {
			slash = "/"
		}

		if len(ipt.QueryString) != 0 {
			server += fmt.Sprintf("%s?%s", slash, ipt.QueryString)
		}

		ipt.Servers = append(ipt.Servers, server)
	}

	for _, v := range ipt.Servers {
		host, err := parseMongoServerHost(v)
		if err != nil {
			ipt.FeedCoErr(err)
			log.Error(err.Error())
			ipt.feeder.FeedLastError(err.Error(),
				metrics.WithLastErrorInput(inputName),
				metrics.WithLastErrorCategory(point.Metric),
			)
			continue
		}

		mgocli, err := ipt.createMgoClient(v)
		if err != nil {
			ipt.FeedCoErr(err)
			log.Error(err.Error())
			ipt.feeder.FeedLastError(err.Error(),
				metrics.WithLastErrorInput(inputName),
				metrics.WithLastErrorCategory(point.Metric),
			)
			continue
		}

		svr := &MongodbServer{
			host: host,
			cli:  mgocli,
			ipt:  ipt,
		}
		ctx, cancel := context.WithTimeout(context.Background(), ipt.Interval.Duration)
		svr.initDatabaseInstance(ctx)
		cancel()
		ipt.mgoSvrs = append(ipt.mgoSvrs, svr)
	}
}

func parseMongoServerHost(server string) (string, error) {
	u, err := url.Parse(server)
	if err != nil {
		return "", fmt.Errorf("parse mongodb server %q failed: %w", server, err)
	}

	if u.Host == "" {
		return "", fmt.Errorf("parse mongodb server %q failed: empty host", server)
	}

	return u.Host, nil
}

func (ipt *Input) Run() {
	ipt.setup()

	tick := time.NewTicker(ipt.Interval.Duration)
	defer tick.Stop()
	start := ntp.Now()
	dbmStarted := false

	log.Infof("%s input started", inputName)

	for {
		if !ipt.pause.Load() {
			ipt.tryInitServers()
			if !dbmStarted && len(ipt.mgoSvrs) > 0 {
				ipt.runDBMCollectors()
				dbmStarted = true
			}

			ipt.setUpState()

			ipt.FeedCoByPts()
			log.Debugf("mongodb input gathering...")
			if err := ipt.gather(start.UnixNano()); err != nil {
				log.Error(err.Error())
				ipt.feeder.FeedLastError(err.Error(), metrics.WithLastErrorInput(inputName))
				ipt.setErrUpState()
			}
			ipt.FeedUpMetric()
		} else {
			log.Debugf("not leader, skipped")
		}

		select {
		case <-datakit.Exit.Wait():
			ipt.exit()
			log.Info("mongodb input exit")

			return

		case <-ipt.semStop.Wait():
			ipt.exit()
			log.Info("mongodb input return")

			return

		case tt := <-tick.C:
			start = inputs.AlignTime(tt, start, ipt.Interval.Duration)
		}
	}
}

func (ipt *Input) setup() {
	log = logger.SLogger(inputName)

	if ipt.semStop == nil {
		ipt.semStop = cliutils.NewSem()
	}
	defTags = ipt.Tags
}

func (ipt *Input) createMgoClient(url string) (*mongo.Client, error) {
	cliOpts := options.Client()
	cliOpts.ApplyURI(url)

	var tlsConfig *dknet.TLSClientConfig
	if ipt.TLSConf != nil {
		tlsConfig = ipt.TLSConf
	} else if ipt.TLSClientConfig != nil {
		tlsConfig = ipt.TLSClientConfig
	}
	if tlsConfig != nil {
		if tlscfg, err := tlsConfig.TLSConfig(); err != nil {
			log.Errorf("connect to mongodb with TLS failed: %s backe to INSECURE connection", err.Error())
			return nil, err
		} else {
			cliOpts.SetTLSConfig(tlscfg)
		}
	}
	cliOpts.SetConnectTimeout(time.Second * 10)
	mgocli, err := mongo.Connect(context.TODO(), cliOpts)
	if err != nil {
		_ = mgocli.Disconnect(context.TODO())
		return nil, err
	}
	if err = mgocli.Ping(context.TODO(), readpref.Primary()); err != nil {
		_ = mgocli.Disconnect(context.TODO())
		return nil, err
	}

	return mgocli, nil
}

// Reads stats from all configured servers.
// Returns one of the errors encountered while gather stats (if any).
func (ipt *Input) gather(ptTS int64) error {
	if len(ipt.mgoSvrs) == 0 {
		return fmt.Errorf("no mongodb server")
	}

	g := goroutine.NewGroup(goroutine.Option{Name: "inputs_mongodb"})
	for _, svr := range ipt.mgoSvrs {
		func(svr *MongodbServer) {
			g.Go(func(ctx context.Context) error {
				return svr.gatherData(ipt.GatherReplicaSetStats, ipt.GatherClusterStats, ipt.GatherPerDBStats,
					ipt.GatherPerColStats, ipt.ColStatsDBs, ipt.GatherTopStat, ptTS)
			})
		}(svr)
	}

	return g.Wait()
}

func (ipt *Input) Pause() error {
	ipt.pause.Store(true)
	return nil
}

func (ipt *Input) Resume() error {
	ipt.pause.Store(false)
	return nil
}

func (ipt *Input) exit() {
	if ipt.tail != nil {
		ipt.tail.Close()
		log.Info("mongodb log exits")
	}
}

func (ipt *Input) Terminate() {
	if ipt.semStop != nil {
		ipt.semStop.Close()
	}
}

func defaultInput() *Input {
	return &Input{
		feeder:  dkio.DefaultFeeder(),
		semStop: cliutils.NewSem(),
		Tagger:  datakit.DefaultGlobalTagger(),
		Dbm: &dbmConfig{
			Enabled: false,
			QueryMetrics: &queryMetricsConfig{
				Enabled:           true,
				Interval:          datakit.Duration{Duration: defaultQueryMetricsInterval},
				Limit:             defaultQueryMetricsLimit,
				QueryTextMaxBytes: defaultQueryTextMaxBytes,
			},
			Activity: &activityConfig{
				Enabled:  true,
				Interval: datakit.Duration{Duration: defaultActivityInterval},
			},
			SlowOperations: &slowOperationsConfig{
				Enabled:       false,
				Interval:      datakit.Duration{Duration: defaultSlowOperationsInterval},
				MaxOperations: defaultSlowOperationsLimit,
			},
			ExecutionPlans: &executionPlansConfig{
				ExplainTimeout:  datakit.Duration{Duration: time.Second},
				MaxPlans:        20,
				ExplainCacheTTL: datakit.Duration{Duration: 5 * time.Minute},
				PlanCacheTTL:    datakit.Duration{Duration: time.Hour},
			},
		},
		Object: mongodbObject{
			Enable:   true,
			Interval: datakit.Duration{Duration: 600 * time.Second},
		},
	}
}

func init() { //nolint:gochecknoinits
	inputs.Add(inputName, func() inputs.Input {
		return defaultInput()
	})
}
