// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

// Package exporter collect RealTime data.
package exporter

import (
	"context"

	"github.com/GuanceCloud/cliutils"
	"github.com/GuanceCloud/cliutils/logger"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/goroutine"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
)

var _ inputs.InputV2 = &Input{}

const (
	inputName    = "zabbix_exporter"
	sampleConfig = `
[[inputs.zabbix_exporter]]
  ## zabbix server web.
  localhostAddr = "http://localhost/zabbix/api_jsonrpc.php"
  user_name = "Admin"
  user_pw = "zabbix"

  ## Set true for Zabbix 7.x: username + Bearer. Default false: user + JSON auth.
  use_modern_api_auth = false
  
  ## measurement yaml Dir
  measurement_config_dir = "/data/zbx/yaml"

  ## exporting object.default is item. all is <trigger,item,trends>. 
  objects = "item"

  ## update items and interface data.
  ## like this: All data is updated at 2 o'clock every day.
  crontab = "0 2 * * *"

  # [inputs.zabbix_exporter.tags]
    # key1 = "value1"
    # key2 = "value2"
    # ...

  ## Configure exactly one of mysql or postgresql.
  ## mysql database:zabbix , tables: items,interface.
  #[inputs.zabbix_exporter.mysql]
  #  db_host = "192.168.10.12"
  #  db_port = "3306"
  #  user = "root"
  #  pw = "123456"

  ## PostgreSQL metadata database (defaults shown for port, database and SSL mode).
  #[inputs.zabbix_exporter.postgresql]
  #  db_host = "192.168.10.12"
  #  db_port = "5432"
  #  database = "zabbix"
  #  user = "zabbix_reader"
  #  pw = "your-password"
  #  sslmode = "disable"

  # Zabbix server version 4.x - 7.x
  [inputs.zabbix_exporter.export_v5]
    # zabbix realTime exportDir path
    export_dir = "/data/zbx/datakit/"
    # 4.0~4.9 is v4
    # 5.0~7.x is v5
    module_version = "v5"
`
)

var log = logger.DefaultSLogger(inputName)

type Input struct {
	LocalhostAddr        string            `toml:"localhostAddr"`
	UserName             string            `toml:"user_name"`
	UserPW               string            `toml:"user_pw"`
	UseModernAPIAuth     bool              `toml:"use_modern_api_auth"`
	MeasurementConfigDir string            `toml:"measurement_config_dir"`
	Tags                 map[string]string `toml:"tags"`
	Ex                   *ExporterV5       `toml:"export_v5"`
	Mysql                *Mysql            `toml:"mysql"`
	Postgresql           *Postgresql       `toml:"postgresql"`
	Objects              string            `toml:"objects"`
	Crontab              string            `toml:"crontab"`

	feeder    dkio.Feeder
	semStop   *cliutils.Sem
	cacheData *CacheData
}

func (ipt *Input) Catalog() string {
	return inputName
}

func (ipt *Input) Run() {
	log = logger.SLogger(inputName)
	defer ipt.exit()
	if ipt.feeder == nil {
		ipt.feeder = dkio.DefaultFeeder()
	}
	// 先初始化缓存对象。在初始化 exporterV5.
	ipt.cacheData = &CacheData{
		api: &ZabbixAPI{
			server:        ipt.LocalhostAddr,
			user:          ipt.UserName,
			pw:            ipt.UserPW,
			useModernAuth: ipt.UseModernAPIAuth,
		},
		Items:        make(map[int64]*ItemC),
		Interfaces:   make(map[int64]*InterfaceC),
		Measurements: make(map[string]*Measurement),
	}

	err := ipt.cacheData.start(ipt.Mysql, ipt.Postgresql, ipt.MeasurementConfigDir, ipt.Crontab)
	if err != nil {
		log.Errorf("start zabbix_exporter err =%v", err)
		return
	}

	if ipt.Ex != nil {
		err := ipt.Ex.InitExporter(ipt.feeder, ipt.Tags, ipt.cacheData, ipt.Objects)
		if err != nil {
			log.Errorf("init exporter err = %v", err)
		} else {
			g := goroutine.NewGroup(goroutine.Option{Name: inputName})
			g.Go(func(ctx context.Context) error {
				ipt.Ex.collect()
				return nil
			})
		}
	}

	select {
	case <-datakit.Exit.Wait():
		log.Infof("%s exit", inputName)
		return
	case <-ipt.semStop.Wait():
		log.Infof("%s exit", inputName)
		return
	}
}

func (ipt *Input) SampleConfig() string {
	return sampleConfig
}

func (ipt *Input) SampleMeasurement() []inputs.Measurement {
	return []inputs.Measurement{}
}

func (ipt *Input) AvailableArchs() []string {
	return []string{datakit.OSLabelLinux}
}

// exit is called only by Run, which owns the exporter and refresh task lifetimes.
func (ipt *Input) exit() {
	if ipt.Ex != nil && ipt.Ex.stopChan != nil {
		close(ipt.Ex.stopChan)
	}
	if ipt.cacheData != nil && ipt.cacheData.cron != nil {
		// Stop scheduling new refreshes and wait for any running refresh to finish.
		<-ipt.cacheData.cron.Stop().Done()
	}
}

func (ipt *Input) Terminate() {
	if ipt.semStop != nil {
		ipt.semStop.Close()
	}
}

func init() { //nolint:gochecknoinits
	inputs.Add(inputName, func() inputs.Input {
		return &Input{
			semStop: cliutils.NewSem(),
			feeder:  dkio.DefaultFeeder(),
			Tags:    make(map[string]string),
		}
	})
}
