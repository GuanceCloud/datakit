// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package installer

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"github.com/kardianos/service"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/cmd/upgrader/upgrader"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/config"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/resourcelimit"
	dkservice "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/service"
)

// DefaultInstallArgs get empty installer instance.
func DefaultInstallArgs() *InstallerArgs {
	return &InstallerArgs{}
}

type InstallerArgs struct {
	DataKitBaseURL,
	DataKitVersion string

	BrandURL string

	OTA bool

	InstallExternals string

	EnableInputs,
	MeasurementVersion,
	CloudProvider,
	Proxy,
	DatawayURLs string

	HTTPPublicAPIs string

	// Deprecated.
	HTTPDisabledAPIs string

	InstallRUMSymbolTools int

	DCAEnable,
	DCAWebsocketServer string

	HTTPPort int
	HTTPSocket,
	HTTPListen,
	GlobalHostTags,
	HostName,
	IPDBType string

	InstrumentationEnabled string

	// WAL options.
	WALWorkers  int
	WALCapacity float64

	ConfdBackend,
	ConfdBasicAuth,
	ConfdClientCaKeys,
	ConfdClientCert,
	ConfdClientKey,
	ConfdBackendNodes,
	ConfdPassword,
	ConfdScheme,
	ConfdSeparator,
	ConfdUsername,
	ConfdAccessKey,
	ConfdSecretKey,
	ConfdConfdNamespace,
	ConfdPipelineNamespace,
	ConfdRegion string
	ConfdCircleInterval int
	InputConfigs        string

	GitURL,
	GitKeyPath,
	GitKeyPW,
	GitBranch,
	GitPullInterval string

	EnableElection,
	GlobalElectionTags string
	ElectionNamespace string // = "default"

	RumOriginIPHeader, RumDisable404Page string

	LogLevel, Log, GinLog string

	PProfListen string

	EnableSinker,
	SinkerGlobalCustomerKeys string

	LimitDisabled int

	LimitCPUMax, LimitCPUCores float64
	LimitCPUMin                float64 // deprecated
	shouldReinstallService     bool

	LimitMemMax      int64
	CryptoAESKey     string
	CryptoAESKeyFile string

	FlagDKUpgrade,
	FlagOffline,
	FlagDownloadOnly,
	FlagInfo bool

	FlagUserName,
	FlagInstallLog,
	FlagLite,
	FlagELinker,
	FlagSrc string

	// LegacyInstallDir is set when the installer moves an older installation.
	LegacyInstallDir string

	IsELinker,
	IsLite bool

	FlagUpgraderEnabled,
	FlagInstallOnly int

	DistBaseURL,
	DistDataURL,
	DistDatakitLiteURL,
	DistDkUpgraderURL,
	DistDkUpgraderFallbackURL,
	DistDatakitELinkerURL,
	DistDatakitAPMInjectURL,
	DistDatakitAPMInjJavaLibURL,
	DistDatakitAPMInjPHPLibURL,
	DistDatakitURL string
}

func (args *InstallerArgs) artifactBaseURL() (*url.URL, error) {
	raw := args.DistBaseURL
	if raw == "" {
		raw = args.DataKitBaseURL
	}
	if !strings.HasPrefix(raw, "http://") && !strings.HasPrefix(raw, "https://") {
		raw = "https://" + raw
	}
	base, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("invalid installer base URL")
	}
	return base, nil
}

func (args *InstallerArgs) UpdateDownloadURLs() error {
	base, err := args.artifactBaseURL()
	if err != nil {
		return err
	}
	platform := runtime.GOOS + "-" + runtime.GOARCH
	archive := "-" + platform + "-" + args.DataKitVersion + ".tar.gz"
	args.DistDataURL = base.JoinPath("data.tar.gz").String()
	args.DistDatakitURL = base.JoinPath("datakit" + archive).String()
	args.DistDatakitLiteURL = base.JoinPath("datakit_lite" + archive).String()
	args.DistDatakitELinkerURL = base.JoinPath("datakit_elinker" + archive).String()
	args.DistDatakitAPMInjectURL = base.JoinPath("datakit-apm-inject" + archive).String()
	args.DistDatakitAPMInjPHPLibURL = base.JoinPath("ddtrace-lib/dd-trace-php/").String()

	upgraderName := upgrader.BuildBinName + "-" + platform
	args.DistDkUpgraderFallbackURL = ""
	if args.DataKitVersion != "" {
		args.DistDkUpgraderFallbackURL = base.JoinPath(upgraderName + ".tar.gz").String()
		upgraderName += "-" + args.DataKitVersion
	}
	args.DistDkUpgraderURL = base.JoinPath(upgraderName + ".tar.gz").String()

	if args.DistBaseURL != "" {
		args.DistDatakitAPMInjJavaLibURL = base.JoinPath("apm_lib/dd-java-agent.jar").String()
	} else {
		args.DistDatakitAPMInjJavaLibURL, err = url.JoinPath("https://"+args.BrandURL, "dd-image/dd-java-agent.jar")
		if err != nil {
			return errors.New("invalid Java agent base URL")
		}
	}
	return nil
}

var (
	liteReg    = regexp.MustCompile(`Build Tag:\s*lite`)
	eLinkerReg = regexp.MustCompile(`Build Tag:\s*elinker`)
)

func (args *InstallerArgs) SetDatakitLiteAndELinker() {
	switch {
	case len(args.FlagLite) > 0:
		v, err := strconv.ParseBool(args.FlagLite)
		if err != nil {
			l.Warnf("parse flag 'lite' error: %s", err.Error())
		} else {
			args.IsLite = v
		}
	case len(args.FlagELinker) > 0:
		if v, err := strconv.ParseBool(args.FlagELinker); err != nil {
			l.Warnf("parse flag 'elinker' error: %s", err.Error())
		} else {
			args.IsELinker = v
		}
	case args.FlagDKUpgrade: // only for upgrading datakit
		cmd := exec.Command(datakit.DatakitBinaryPath(), "version") //nolint:gosec
		res, err := cmd.CombinedOutput()
		if err != nil {
			l.Warnf("check version failed: %s", err.Error())
		} else {
			args.IsLite = liteReg.Match(res)
			args.IsELinker = eLinkerReg.Match(res)
		}
	}
}

func (args *InstallerArgs) setupServiceOptions() *service.Config {
	var (
		def           = config.DefaultConfig()
		rl            = def.ResourceLimitOptions // use cpu/mem limit from default configure
		cgroupUpdated = false
	)

	// setup CPU limit
	if args.LimitCPUMax > 0.0 {
		rl.CPUCores = resourcelimit.CPUMaxToCores(args.LimitCPUMax)
		cgroupUpdated = true
	}

	if args.LimitCPUCores > 0.0 { // cpu-cores override above cpu-max
		rl.CPUCores = args.LimitCPUCores
		cgroupUpdated = true
	}

	// setup mem limit
	if args.LimitMemMax > 0 {
		rl.MemMax = args.LimitMemMax
		cgroupUpdated = true
	}

	rl.Setup() // apply

	svcopts := []dkservice.ServiceOption{
		dkservice.WithMemLimit(fmt.Sprintf("%dM", rl.MemMax)),
		// see https://www.freedesktop.org/software/systemd/man/latest/systemd.resource-control.html#CPUQuota=
		dkservice.WithCPULimit(rl.CPUCores),
	}

	if runtime.GOOS == datakit.OSLinux && args.FlagUserName != "" {
		svcopts = append(svcopts, dkservice.WithUser(args.FlagUserName))

		if !datakit.IsAdminUser(args.FlagUserName) && cgroupUpdated && args.FlagDKUpgrade {
			// for non-admin user, during upgrade, if user specified new cpu/mem limit, we should
			// apply them to datakit.service.
			l.Infof("cgroup configure updated, we should re-install datakit service")
			args.shouldReinstallService = true
		}
	}

	return dkservice.ApplyOptions(dkservice.DefaultServiceConfig(), svcopts...)
}

// SetupService creates the service with the requested installer options.
func (args *InstallerArgs) SetupService() (service.Service, error) {
	svc, err := dkservice.NewServiceOnConfigure(args.setupServiceOptions())
	if err != nil {
		l.Errorf("new %s service failed: %s", runtime.GOOS, err.Error())
		return nil, err
	}

	return svc, nil
}

// StopService stops DataKit before replacing its files.
func (args *InstallerArgs) StopService(svc service.Service) error {
	return dkservice.DefaultLifecycle().Stop(svc)
}

func (args *InstallerArgs) SetupUpgraderService() error {
	if args.FlagDKUpgrade && args.FlagUpgraderEnabled == 0 {
		return nil
	}
	// Apply options from exist datakit.conf.
	// During upgrade, we still able to re-install dk-upgrader service, at the
	// time, we should reuse datakit's exist configures(such as datakit HTTP API host),
	// not read these configures from installer args.
	mc := config.Cfg

	opts := []upgrader.UpgraderOpt{
		upgrader.WithDKUpgrade(args.FlagDKUpgrade),
		upgrader.WithUpgradeService(args.FlagUpgraderEnabled != 0),
		upgrader.WithInstallOnly(args.FlagInstallOnly != 0),
		upgrader.WithInstallBaseURL(args.DistBaseURL),
		upgrader.WithDatakitAPIListen(mc.HTTPAPI.Listen),
		upgrader.WithProxy(mc.Dataway.HTTPProxy),
		upgrader.WithDatakitAPIHTTPS(mc.HTTPAPI.HTTPSEnabled()),
	}

	if runtime.GOOS == datakit.OSLinux {
		opts = append(opts, upgrader.WithInstallUserName(mc.DatakitUser))
	}

	return upgrader.InstallUpgradeService(opts...)
}

func (args *InstallerArgs) SetupUserGroup(mc *config.Config) (err error) {
	// NOTE: make group name same as user name
	username, groupname := args.FlagUserName, args.FlagUserName

	if len(username) == 0 || username == "root" || runtime.GOOS != datakit.OSLinux {
		l.Infof("skip user/group settings")
		return nil
	}

	// check if group and username exist.
	if _, err = user.LookupGroup(groupname); err != nil {
		l.Errorf("Group %s not existed! Please create it first.", groupname)
		return fmt.Errorf("user.LookupGroup(%q): %w", groupname, err)
	}

	if _, err = user.Lookup(args.FlagUserName); err != nil {
		l.Errorf("User %s not existed! Please create it first.", args.FlagUserName)
		return fmt.Errorf("user.Lookup(%q): %w", args.FlagUserName, err)
	}

	l.Infof("datakit service run as user: %q", args.FlagUserName)

	// NOTE: following works only running under linux...
	logDir := filepath.Dir(mc.Logging.Log)
	l.Infof("logDir = %s", logDir)

	// make dirs.
	if err = mkdir(datakit.InstallDir, os.ModePerm); err != nil {
		l.Errorf("make installDir failed: %v", err)
		return err
	}

	if err = mkdir(logDir, os.ModePerm); err != nil {
		l.Errorf("make defaultLogDir failed: %v", err)
		return err
	}

	// chown.
	if err = executeCmd("chown", "-R",
		fmt.Sprintf("%s:%s", username, groupname),
		datakit.InstallDir, logDir); err != nil {
		l.Errorf("chown failed: %v", err)
		return err
	}

	// chmod.
	if err = executeCmd("chmod", "-R", "755", datakit.InstallDir, logDir); err != nil {
		l.Errorf("chmod failed: %v", err)
		return err
	}

	// chown.
	if err = executeCmd("chown", "-R",
		fmt.Sprintf("%s:%s", username, groupname),
		upgrader.InstallDir, upgrader.DefaultLogDir); err != nil {
		l.Errorf("chown failed: %v", err)
		return err
	}

	// chmod.
	if err = executeCmd("chmod", "-R", "755", upgrader.InstallDir, upgrader.DefaultLogDir); err != nil {
		l.Errorf("chmod failed: %v", err)
		return err
	}

	return nil
}

func mkdir(path string, perm os.FileMode) error {
	l.Infof("MkdirAll %s => %s", path, perm.String())
	return os.MkdirAll(path, perm)
}

func executeCmd(name string, arg ...string) error {
	l.Infof("executing %s %v", name, arg)
	cmd := exec.Command(name, arg...)
	return cmd.Run()
}
