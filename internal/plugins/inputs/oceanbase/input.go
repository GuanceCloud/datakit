// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

// Package oceanbase collect OceanBase metrics
package oceanbase

import (
	"context"
	"fmt"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/GuanceCloud/cliutils"
	"github.com/GuanceCloud/cliutils/logger"
	"github.com/GuanceCloud/cliutils/point"
	"github.com/go-sql-driver/mysql"
	goVersion "github.com/hashicorp/go-version"
	"github.com/jmoiron/sqlx"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/config"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/metrics"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/ntp"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
)

var _ inputs.ElectionInput = (*Input)(nil)

const (
	maxInterval = 15 * time.Minute
	minInterval = 10 * time.Second
	inputName   = "oceanbase"
	catalogName = "db"
)

var l = logger.DefaultSLogger(inputName)

type customQuery struct {
	SQL    string   `toml:"sql"`
	Metric string   `toml:"metric"`
	Tags   []string `toml:"tags"`
	Fields []string `toml:"fields"`
}

type Input struct {
	Host            string           `toml:"host"`
	Port            int              `toml:"port"`
	User            string           `toml:"user"`
	Password        string           `toml:"password"`
	Tenant          string           `toml:"tenant"`
	Cluster         string           `toml:"cluster"`
	Database        string           `toml:"database"`
	Mode            string           `toml:"mode"`
	Interval        datakit.Duration `toml:"interval"`
	Timeout         string           `toml:"connect_timeout"`
	timeoutDuration time.Duration
	Query           []*customQuery    `toml:"custom_queries"`
	SlowQueryTime   string            `toml:"slow_query_time"`
	Election        bool              `toml:"election"`
	Tags            map[string]string `toml:"tags"`

	semStop *cliutils.Sem // start stop signal

	pause atomic.Bool

	feeder             dkio.Feeder
	tagger             datakit.GlobalTagger
	mergedTags         map[string]string
	db                 *sqlx.DB
	start              time.Time
	slowQueryStartTime time.Time
	slowQueryTime      time.Duration
	collectors         map[string]func() (point.Category, []*point.Point, error)
	tenantNames        map[string]string
	obVersion          string
	ptsTime            time.Time
}

func (ipt *Input) initCfg() error {
	var err error
	// select slow query from last hour
	ipt.slowQueryStartTime = time.Now().Add(-1 * time.Hour)
	ipt.timeoutDuration, err = time.ParseDuration(ipt.Timeout)
	if err != nil {
		ipt.timeoutDuration = 10 * time.Second
	}

	dsnStr, err := ipt.getDsnString()
	if err != nil {
		return err
	}

	db, err := sqlx.Open("mysql", dsnStr)
	if err != nil {
		l.Errorf("sql.Open(): %s", err.Error())
		return err
	} else {
		ipt.db = db
	}

	ctx, cancel := context.WithTimeout(context.Background(), ipt.timeoutDuration)
	defer cancel()

	if err := ipt.db.PingContext(ctx); err != nil {
		l.Errorf("init config connect error %v", err)
		ipt.db.Close() //nolint:errcheck,gosec
		return err
	}

	if err := ipt.initOBVersion(); err != nil {
		l.Warnf("get oceanbase version failed: %s", err.Error())
	}

	return nil
}

func (ipt *Input) initOBVersion() error {
	var version string
	if err := ipt.db.Get(&version, "SELECT OB_VERSION()"); err != nil {
		return err
	}

	ipt.obVersion = strings.TrimSpace(version)
	return nil
}

func (ipt *Input) isOBVersionGreaterOrEqualThan(v string) bool {
	if ipt.obVersion == "" {
		return false
	}

	current, err := goVersion.NewVersion(ipt.obVersion)
	if err != nil {
		l.Warnf("parse oceanbase version %q failed: %s", ipt.obVersion, err.Error())
		return false
	}

	target, err := goVersion.NewVersion(v)
	if err != nil {
		l.Warnf("parse target oceanbase version %q failed: %s", v, err.Error())
		return false
	}

	return current.GreaterThanOrEqual(target)
}

func (ipt *Input) getDsnString() (string, error) {
	user := ipt.User

	if len(ipt.Tenant) > 0 {
		user += "@" + ipt.Tenant
	}

	if len(ipt.Cluster) > 0 {
		user += "#" + ipt.Cluster
	}

	if ipt.Port == 0 {
		ipt.Port = 2883
	}

	cfg := mysql.Config{
		AllowNativePasswords: true,
		CheckConnLiveness:    true,
		Net:                  "tcp",
		User:                 user,
		Passwd:               ipt.Password,
		Params:               map[string]string{},
		Addr:                 net.JoinHostPort(ipt.Host, fmt.Sprintf("%d", ipt.Port)),
		DBName:               ipt.Database,
	}

	// set timeout
	if ipt.timeoutDuration != 0 {
		cfg.Timeout = ipt.timeoutDuration
	}

	return cfg.FormatDSN(), nil
}

// init db connect.
func (ipt *Input) initDBConnect() error {
	isNeedConnect := false

	if ipt.db == nil {
		isNeedConnect = true
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer func() {
			cancel()
		}()

		if err := ipt.db.PingContext(ctx); err != nil {
			isNeedConnect = true
		}
	}

	if isNeedConnect {
		if err := ipt.initCfg(); err != nil {
			return err
		}
	}

	return nil
}

func (ipt *Input) Collect() (map[point.Category][]*point.Point, error) {
	var err error
	allPts := make(map[point.Category][]*point.Point)

	ipt.start = time.Now()

	if err := ipt.initDBConnect(); err != nil {
		return nil, err
	}

	if err := ipt.initTenantNames(); err != nil {
		return nil, err
	}

	for name, collector := range ipt.collectors {
		category, pts, err := collector()
		if err != nil {
			l.Warnf("collect %s failed: %s", name, err.Error())
			continue
		}

		allPts[category] = append(allPts[category], pts...)
	}

	return allPts, err
}

func (ipt *Input) Init() {
	var err error

	l = logger.SLogger(inputName)
	ipt.Interval.Duration = config.ProtectedInterval(minInterval, maxInterval, ipt.Interval.Duration)
	tick := time.NewTicker(ipt.Interval.Duration)
	defer tick.Stop()

	setHost := false
	host := strings.ToLower(ipt.Host)
	switch host {
	case "", "localhost":
		setHost = true
	default:
		if net.ParseIP(host).IsLoopback() {
			setHost = true
		}
	}
	if setHost {
		host, err = os.Hostname()
		if err != nil {
			l.Errorf("os.Hostname failed: %v", err)
		}
	}

	ipt.mergedTags = inputs.MergeTags(ipt.tagger.HostTags(), ipt.Tags, host)

	ipt.collectors = map[string]func() (point.Category, []*point.Point, error){
		"oceanbase_stat":    ipt.collectStat,
		"oceanbase_event":   ipt.collectEvent,
		"oceanbase_cache":   ipt.collectCache,
		"oceanbase_session": ipt.collectSession,
		"oceanbase_clog":    ipt.collectClog,
	}

	if len(ipt.SlowQueryTime) > 0 {
		du, err := time.ParseDuration(ipt.SlowQueryTime)
		if err != nil {
			l.Warnf("bad slow query %s: %s, disable slow query", ipt.SlowQueryTime, err.Error())
		} else {
			if du >= time.Millisecond {
				ipt.slowQueryTime = du
				ipt.collectors["slow_query"] = ipt.collectSlowQuery
			} else {
				l.Warnf("slow query time %v less than 1 millisecond, skip", du)
			}
		}
	}

	if len(ipt.Query) > 0 {
		ipt.collectors["custom_query"] = ipt.collectCustomQuery
	}

	// Try until init OK.
	for {
		if ipt.pause.Load() {
			l.Debug("not leader, database initialization skipped")
		} else if err := ipt.initCfg(); err != nil {
			l.Warnf("init config error: %s", err.Error())
			ipt.feeder.FeedLastError(err.Error(),
				metrics.WithLastErrorInput(inputName),
				metrics.WithLastErrorCategory(point.Metric),
			)
		} else {
			break
		}

		select {
		case <-datakit.Exit.Wait():
			return

		case <-ipt.semStop.Wait():
			return

		case <-tick.C:
		}
	}
}

func (ipt *Input) Run() {
	tick := time.NewTicker(ipt.Interval.Duration)
	defer tick.Stop()
	defer func() {
		l.Info("oceanbase exit")
	}()

	ipt.Init()

	l.Infof("collecting each %v", ipt.Interval.Duration)

	ipt.ptsTime = ntp.Now()
	for {
		if ipt.pause.Load() {
			l.Debugf("not leader, skipped")
		} else {
			l.Debugf("oceanbase input gathering...")

			mpts, err := ipt.Collect()
			if err != nil {
				l.Warnf("i.Collect failed: %v", err)
				ipt.feeder.FeedLastError(err.Error(),
					metrics.WithLastErrorInput(inputName),
					metrics.WithLastErrorCategory(point.Metric),
				)
			}

			for category, pts := range mpts {
				if len(pts) > 0 {
					if err := ipt.feeder.Feed(category, pts,
						dkio.WithCollectCost(time.Since(ipt.start)),
						dkio.WithElection(ipt.Election),
						dkio.WithSource(inputName), dkio.WithInput(inputName),
					); err != nil {
						ipt.feeder.FeedLastError(err.Error(),
							metrics.WithLastErrorInput(inputName),
							metrics.WithLastErrorCategory(point.Metric),
						)
						l.Errorf("feed : %s", err)
					}
				}
			}
		}

		select {
		case <-datakit.Exit.Wait():
			return

		case <-ipt.semStop.Wait():
			return

		case tt := <-tick.C:
			ipt.ptsTime = inputs.AlignTime(tt, ipt.ptsTime, ipt.Interval.Duration)
		}
	}
}

func (ipt *Input) Catalog() string { return catalogName }

func (ipt *Input) SampleConfig() string { return configSample }

func (ipt *Input) SampleMeasurement() []inputs.Measurement {
	return []inputs.Measurement{
		&statMeasurement{},
		&loggingMeasurement{},
		&cacheBlockMeasurement{},
		&cachePlanMeasurement{},
		&eventMeasurement{},
		&sessionMeasurement{},
		&clogMeasurement{},
	}
}

func (ipt *Input) AvailableArchs() []string {
	return datakit.AllOSWithElection
}

func (ipt *Input) Pause() error {
	ipt.pause.Store(true)
	return nil
}

func (ipt *Input) Resume() error {
	ipt.pause.Store(false)
	return nil
}

func (ipt *Input) ElectionEnabled() bool {
	return ipt.Election
}

func (ipt *Input) Terminate() {
	if ipt.semStop != nil {
		ipt.semStop.Close()
	}
}

func defaultInput() *Input {
	return &Input{
		Tags:     make(map[string]string),
		Timeout:  "10s",
		pause:    atomic.Bool{},
		Election: true,
		feeder:   dkio.DefaultFeeder(),
		tagger:   datakit.DefaultGlobalTagger(),
		semStop:  cliutils.NewSem(),
	}
}

func init() { //nolint:gochecknoinits
	inputs.Add(inputName, func() inputs.Input {
		return defaultInput()
	})
}
