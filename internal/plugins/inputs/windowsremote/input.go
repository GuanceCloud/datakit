// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

// Package windowsremote collect Windows WMI and SNMP metrics
package windowsremote

import (
	"context"
	"fmt"
	"runtime"
	"sync/atomic"
	"time"

	"github.com/GuanceCloud/cliutils"
	"github.com/GuanceCloud/cliutils/logger"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
)

type Input struct {
	Election  bool   `toml:"election"`
	WorkerNum int    `toml:"worker_num"`
	Mode      string `toml:"mode"`

	IPList       []string      `toml:"ip_list"`
	CIDRs        []string      `toml:"cidrs"`
	ScanInterval time.Duration `toml:"scan_interval"`

	Wmi  *WmiConfig        `toml:"wmi"`
	Snmp *SnmpConfig       `toml:"snmp"`
	Tags map[string]string `toml:"tags"`

	ctx         context.Context
	targets     []string
	instance    RemoteInstance
	targetPorts []int
	protocol    string

	feeder dkio.Feeder
	pause  atomic.Bool

	semStop *cliutils.Sem
}

type WmiConfig struct {
	Port      int      `toml:"port"`
	LogEnable bool     `toml:"log_enable"`
	Auth      *WmiAuth `toml:"auth"`
	ctx       context.Context
	extraTags map[string]string
}

type WmiAuth struct {
	Username string `toml:"username"`
	Password string `toml:"password"`
}

type SnmpConfig struct {
	Ports     []int  `toml:"ports"`
	Community string `toml:"community"`
	ctx       context.Context
	extraTags map[string]string
	// Version   string `toml:"version"` // only supported v2c
}

var _ inputs.InputV2 = (*Input)(nil)

func (*Input) SampleConfig() string                    { return sampleCfg }
func (*Input) Catalog() string                         { return inputName }
func (*Input) AvailableArchs() []string                { return []string{datakit.OSLabelWindows} }
func (*Input) Singleton()                              { /*nil*/ }
func (*Input) SampleMeasurement() []inputs.Measurement { return nil /* no measurement docs exported */ }

func (ipt *Input) Terminate() {
	if ipt.semStop != nil {
		ipt.semStop.Close()
	}
}

func (ipt *Input) Run() {
	l = logger.SLogger("windows_remote")

	l.Info("windows_remote input start")
	if err := ipt.setup(); err != nil {
		l.Warnf("setup err: %s", err)
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	ipt.ctx = ctx
	if ipt.Wmi != nil {
		ipt.Wmi.ctx = ctx
	}
	if ipt.Snmp != nil {
		ipt.Snmp.ctx = ctx
	}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		select {
		case <-datakit.Exit.Wait():
			cancel()
		case <-ipt.semStop.Wait():
			cancel()
		case <-ctx.Done():
		}
	}()
	defer func() { cancel(); <-stopped; ipt.instance.Close() }()
	ipt.startCollect()
	l.Info("windows_remote input exit")
}

func (ipt *Input) setup() error {
	if ipt.WorkerNum <= 0 {
		ipt.WorkerNum = datakit.AvailableCPUs*2 + 1
	}
	if ipt.ScanInterval <= 0 {
		ipt.ScanInterval = time.Minute * 10
	}

	cidrIPs, err := getIPsFromCIDRs(ipt.CIDRs)
	if err != nil {
		return err
	}
	ipt.targets = unique(append(cidrIPs, ipt.IPList...))
	if len(ipt.targets) == 0 || len(ipt.targets) > maxTargets {
		return fmt.Errorf("configure between 1 and %d target addresses", maxTargets)
	}
	if ipt.semStop == nil {
		ipt.semStop = cliutils.NewSem()
	}
	switch ipt.Mode {
	case "wmi":
		if ipt.Wmi == nil {
			return fmt.Errorf("invalid WMI config: %#v", ipt.Wmi)
		}
		if runtime.GOOS != "windows" {
			return fmt.Errorf("WMI requires Windows")
		}
		if ipt.Wmi.Auth == nil {
			return fmt.Errorf("missing WMI auth configuration")
		}
		if (ipt.Wmi.Auth.Username == "") != (ipt.Wmi.Auth.Password == "") {
			return fmt.Errorf("WMI username and password must both be set or both be empty")
		}
		if ipt.Wmi.Port == 0 {
			ipt.Wmi.Port = 135
		}
		if ipt.Wmi.Port != 135 {
			return fmt.Errorf("WMI uses RPC endpoint mapper port 135; custom ports are not supported")
		}
		ipt.Wmi.extraTags = ipt.Tags
		ipt.targetPorts = []int{ipt.Wmi.Port}
		ipt.protocol = "tcp"
		ipt.instance = newWmi(ipt.Wmi)
	case "snmp":
		if ipt.Snmp == nil {
			return fmt.Errorf("invalid SNMP config: %#v", ipt.Snmp)
		}
		if len(ipt.Snmp.Ports) == 0 {
			ipt.Snmp.Ports = []int{161}
		}
		for _, port := range ipt.Snmp.Ports {
			if port < 1 || port > 65535 {
				return fmt.Errorf("invalid SNMP port %d", port)
			}
		}
		ipt.Snmp.extraTags = ipt.Tags
		ipt.targetPorts = ipt.Snmp.Ports
		ipt.protocol = "udp"
		ipt.instance = newSnmp(ipt.Snmp)

	default:
		return fmt.Errorf("unexpected mode %s, only supported wmi and snmp", ipt.Mode)
	}
	return nil
}

func (ipt *Input) Pause() error {
	ipt.pause.Store(true)
	return nil
}

func (ipt *Input) Resume() error {
	ipt.pause.Store(false)
	return nil
}

func init() { //nolint:gochecknoinits
	setupMetrics()
	inputs.Add(inputName, func() inputs.Input {
		return &Input{
			Tags:     map[string]string{},
			instance: nil,
			feeder:   dkio.DefaultFeeder(),
			pause:    atomic.Bool{},
			Election: true,
			semStop:  cliutils.NewSem(),
		}
	})
}
