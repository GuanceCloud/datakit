// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

// Package service is datakit's service manager
package service

import (
	"fmt"
	"path/filepath"
	"runtime"

	"github.com/GuanceCloud/cliutils/logger"
	"github.com/kardianos/service"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
)

var (
	serviceName  = "datakit"
	displayName  = "datakit"
	serviceEntry func()
	stopCh       = make(chan any)
	waitStopCh   = make(chan any)
	sLogger      service.Logger

	l = logger.DefaultSLogger("service")
)

const (
	ServiceOptCPU = "CPUQuota"
	ServiceOptMem = "MemoryLimit"
)

type ServiceOption func(sconf *service.Config)

func Name() string {
	return serviceName
}

func SetLog() {
	l = logger.SLogger("service")
}

func DisplayName() string {
	return displayName
}

func WithUser(userName string) ServiceOption {
	return func(sconf *service.Config) {
		if userName != "" {
			sconf.UserName = userName
		}
	}
}

func WithMemLimit(mem string) ServiceOption {
	return func(sconf *service.Config) {
		if mem != "" {
			sconf.Option[ServiceOptMem] = mem
		}
	}
}

func WithCPULimit(cpuCores float64) ServiceOption {
	return func(sconf *service.Config) {
		if cpuCores > 0 {
			// see https://www.freedesktop.org/software/systemd/man/latest/systemd.resource-control.html#CPUQuota=
			// trim all decimal: 3.14 -> 3
			// on some old systemd platform, decimal values may cause CPU limit fail
			sconf.Option[ServiceOptCPU] = fmt.Sprintf("%.0f%%", cpuCores*100.0)
		}
	}
}

func WithName(name string) ServiceOption {
	return func(sconf *service.Config) {
		sconf.Name = name
		sconf.DisplayName = name
	}
}

func WithDescription(desc string) ServiceOption {
	return func(sconf *service.Config) {
		sconf.Description = desc
	}
}

func WithExecutable(exec string, args []string) ServiceOption {
	return func(sconf *service.Config) {
		sconf.Executable = exec
		sconf.Arguments = args
	}
}

type program struct{}

func DefaultServiceConfig() *service.Config {
	x := &service.Config{
		Option: map[string]any{
			"RestartSec":         10, // 重启间隔.
			"StartLimitInterval": 60, // 60秒内5次重启之后便不再启动.
			"StartLimitBurst":    5,
			"OnFailure":          "restart", // windows
		},
		Name:        serviceName,
		DisplayName: displayName,
		Description: "Collects data for observability",
		Executable:  datakit.DatakitBinaryPath(),
		UserName:    "",
	}

	if runtime.GOOS == "darwin" {
		x.Name = "com.datakit"
	}

	return x
}

func ApplyOptions(scfg *service.Config, opts ...ServiceOption) *service.Config {
	for _, opt := range opts {
		if opt != nil {
			opt(scfg)
		}
	}

	// Under admin user, we should not apply cpu/memeory limit within service, in this case,
	// cpu/mem limit should set via cgroup.
	// while under non-admin user, cgroup not working, we can set cpu/mem limit via service(only for linux)
	if datakit.IsAdminUser(scfg.UserName) || scfg.UserName == "" /* default to root */ {
		delete(scfg.Option, ServiceOptCPU)
		delete(scfg.Option, ServiceOptMem)
	}

	return scfg
}

func NewServiceOnConfigure(scfg *service.Config) (service.Service, error) {
	prog := &program{}
	svc, err := service.New(prog, scfg)
	if err != nil {
		return nil, fmt.Errorf("service.New: %w", err)
	}

	l.Infof("service platform: %s", svc.Platform())

	return WithPlatformLifecycle(svc, scfg.Name), nil
}

func NewService(opts ...ServiceOption) (service.Service, error) {
	return NewServiceOnConfigure(ApplyOptions(DefaultServiceConfig(), opts...))
}

func StartService(entry func()) error {
	serviceEntry = entry

	executable := filepath.Join(datakit.InstallDir, "datakit")
	if runtime.GOOS == datakit.OSWindows {
		executable += ".exe"
	}

	svc, err := NewService(WithExecutable(executable, nil))
	if err != nil {
		return err
	}

	errch := make(chan error, 32) //nolint:gomnd
	sLogger, err = svc.Logger(errch)
	if err != nil {
		l.Warnf("svc.Logger: %s, ignored", err)
	}

	l.Info("svc.Logger ok")

	if err := sLogger.Info("datakit set service logger ok, starting..."); err != nil {
		l.Warnf("sLogger.Info: %s, ignored", err)
	}

	l.Info("sLogger Info ok")

	if err := svc.Run(); err != nil {
		return fmt.Errorf("svc.Run: %w", err)
	}

	return nil
}

func (p *program) Start(s service.Service) error {
	if serviceEntry == nil {
		return fmt.Errorf("service entry not set")
	}

	serviceEntry()
	return nil
}

func (p *program) Stop(s service.Service) error {
	close(stopCh)

	// We must wait here:
	// On windows, we stop datakit in services.msc, if datakit process do not
	// echo to here, services.msc will complain the datakit process has been
	// exit unexpected
	<-waitStopCh
	return nil
}

func Wait() <-chan any {
	return stopCh
}

func Stop() {
	close(waitStopCh)
}
