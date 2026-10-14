// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/GuanceCloud/cliutils"
	"github.com/GuanceCloud/cliutils/logger"
	"github.com/kardianos/service"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/cmd/installer/installer"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/cmd/upgrader/upgrader"
	apminjUtils "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/apminject/dkrunc/utils"
	cp "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/colorprint"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/config"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	dl "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/downloader"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/git"
	dkservice "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/service"
)

var (
	DataKitVersion = "not-set"
	DataKitBaseURL = "not-set"
	BrandURL       = "not-set"
	BrandDomain    = "guance.com"

	oldInstallDir      = "/usr/local/cloudcare/dataflux/datakit"
	oldInstallDirWin   = `C:\Program Files\dataflux\datakit`
	oldInstallDirWin32 = `C:\Program Files (x86)\dataflux\datakit`

	l = logger.DefaultSLogger("installer")

	args = installer.DefaultInstallArgs()
)

//nolint:gochecknoinits,lll
func init() {
	flag.BoolVar(&args.FlagDKUpgrade, "upgrade", false, "")

	flag.IntVar(&args.FlagUpgraderEnabled, "upgrade-manager", 0, "whether we should upgrade the Datakit upgrade service")

	flag.StringVar(&args.FlagInstallLog, "install-log", "dk-install-upgrade.log", "log file during install or upgrade")
	flag.StringVar(&args.FlagSrc, "srcs", fmt.Sprintf("./datakit-%s-%s-%s.tar.gz,./data.tar.gz", runtime.GOOS, runtime.GOARCH, DataKitVersion), `local path of install files`)
	flag.IntVar(&args.FlagInstallOnly, "install-only", 0, "install only, not start")
	flag.BoolVar(&args.FlagInfo, "info", false, "show installer info")
	flag.BoolVar(&args.FlagOffline, "offline", false, "-offline option removed")
	flag.BoolVar(&args.FlagDownloadOnly, "download-only", false, "only download install packages")
	flag.StringVar(&args.DistBaseURL, "installer_base_url", "", "install datakit and data BaseUrl")
	flag.StringVar(&args.FlagUserName, "user-name", "", "set system username to running datakit, default are root") // user & group.
	flag.StringVar(&args.FlagLite, "lite", "", "install datakit lite")
	flag.StringVar(&args.FlagELinker, "elinker", "", "install datakit eBPF span linker")
	flag.StringVar(&args.InstrumentationEnabled, "apm-instrumentation-enabled", "", "enable APM instrumentation")
	flag.StringVar(&args.DatawayURLs, "dataway", "", "DataWay host(https://guance.openway.com?token=xxx)")
	flag.StringVar(&args.Proxy, "proxy", "", "http proxy http://ip:port for datakit")
	flag.StringVar(&args.EnableInputs, "enable-inputs", "", "default enable inputs(comma splited, example:cpu,mem,disk)")
	flag.StringVar(&args.MeasurementVersion, "measurement-version", "", "global measurement version")

	flag.IntVar(&args.InstallRUMSymbolTools, "install-rum-symbol-tools", 0, "whether to install RUM source map tools")
	flag.BoolVar(&args.OTA, "ota", false, "auto update")
	flag.StringVar(&args.InstallExternals, "install-externals", "", "install some external inputs")

	// DCA flags
	flag.StringVar(&args.DCAEnable, "dca-enable", "", "enable DCA")
	flag.StringVar(&args.DCAWebsocketServer, "dca-websocket-server", "", "DCA websocket server")

	// global-host-tags flags
	flag.StringVar(&args.GlobalHostTags, "global-tags", "", "Deprecated, use global-host-tag")
	flag.StringVar(&args.GlobalHostTags, "global-host-tags", "", "enable global host tags, example: host= __datakit_hostname,ip= __datakit_ip")

	// election flags
	flag.StringVar(&args.GlobalElectionTags, "global-election-tags", "", "enable global environment tags, example: project=my-project,cluster=my-cluster")
	flag.StringVar(&args.GlobalElectionTags, "global-env-tags", "", "Deprecated, use --global-election-tags")
	flag.StringVar(&args.EnableElection, "enable-election", "", "datakit election")
	flag.StringVar(&args.ElectionNamespace, "namespace", "", "datakit namespace")

	// datakit HTTP flags
	flag.IntVar(&args.HTTPPort, "port", 0, "datakit HTTP port")
	flag.StringVar(&args.HTTPListen, "listen", "", "datakit HTTP listen")
	flag.StringVar(&args.HTTPPublicAPIs, "http-public-apis", "", "set which apis can be access by remote, split by comma.")
	flag.StringVar(&args.HTTPDisabledAPIs, "http-disabled-apis", "", "(Deprecated) set which apis are disallowed access by remote, split by comma.")
	flag.StringVar(&args.HTTPSocket, "http-socket", "", "set socket file for HTTP APIs")

	flag.StringVar(&args.HostName, "env_hostname", "", "host name")
	flag.StringVar(&args.IPDBType, "ipdb-type", "", "ipdb type")
	flag.StringVar(&args.CloudProvider, "cloud-provider", "", "specify cloud provider(accept aliyun/tencent/aws)")

	flag.Float64Var(&args.WALCapacity, "wal-capacity", 0, "Set WAL cache capacity in GB(default 2.0)")
	flag.IntVar(&args.WALWorkers, "wal-workers", 0, "Set WAL flush workers(default limited-CPU-cores * 8)")

	// confd flags
	flag.StringVar(&args.ConfdBackend, "confd-backend", "", "backend kind")
	flag.StringVar(&args.ConfdBasicAuth, "confd-basic-auth", "", "if backend need auth")
	flag.StringVar(&args.ConfdClientCaKeys, "confd-client-ca-keys", "", "backend ca key")
	flag.StringVar(&args.ConfdClientCert, "confd-client-cert", "", "backend cert key")
	flag.StringVar(&args.ConfdClientKey, "confd-client-key", "", "backend cert key id")
	flag.StringVar(&args.ConfdBackendNodes, "confd-backend-nodes", "", "backend nodes ip")
	flag.StringVar(&args.ConfdPassword, "confd-password", "", "backend login password")
	flag.StringVar(&args.ConfdScheme, "confd-scheme", "", "backend scheme")
	flag.StringVar(&args.ConfdSeparator, "confd-separator", "", "backend separator")
	flag.StringVar(&args.ConfdUsername, "confd-username", "", "backend login username")
	flag.StringVar(&args.ConfdAccessKey, "confd-access-key", "", "backend access key id")
	flag.StringVar(&args.ConfdSecretKey, "confd-secret-key", "", "backend secret key")
	flag.StringVar(&args.ConfdConfdNamespace, "confd-confd-namespace", "", "confd config namespace id")
	flag.StringVar(&args.ConfdPipelineNamespace, "confd-pipeline-namespace", "", "pipeline config namespace id")
	flag.StringVar(&args.ConfdRegion, "confd-region", "", "aws region")
	flag.IntVar(&args.ConfdCircleInterval, "confd-circle-interval", 60, "backend loop search interval second")
	flag.StringVar(&args.InputConfigs, "input-configs", "", "Specify multiple inputs config items")

	// gitrepo flags
	flag.StringVar(&args.GitURL, "git-url", "", "git repository url")
	flag.StringVar(&args.GitKeyPath, "git-key-path", "", "git repository access private key path")
	flag.StringVar(&args.GitKeyPW, "git-key-pw", "", "git repository access private use password")
	flag.StringVar(&args.GitBranch, "git-branch", "", "git repository branch name")
	flag.StringVar(&args.GitPullInterval, "git-pull-interval", "", "git repository pull interval")

	// rum flags
	flag.StringVar(&args.RumOriginIPHeader, "rum-origin-ip-header", "", "rum only")
	flag.StringVar(&args.RumDisable404Page, "disable-404page", "", "datakit rum 404 page")

	// log flags
	flag.StringVar(&args.LogLevel, "log-level", "", "log level setting")
	flag.StringVar(&args.Log, "log", "", "log setting")
	flag.StringVar(&args.GinLog, "gin-log", "", "gin log setting")

	// pprof flags
	flag.StringVar(&args.PProfListen, "pprof-listen", "", "pprof listen")

	// sinker flags
	flag.StringVar(&args.EnableSinker, "enable-dataway-sinker", "", "enable dataway sinker")
	flag.StringVar(&args.SinkerGlobalCustomerKeys, "sinker-global-customer-keys", "", "sinker configures")

	// resource limit flags
	flag.IntVar(&args.LimitDisabled, "limit-disabled", 0, "enable disable resource limits for CPU and memory in linux and windows")

	flag.Float64Var(&args.LimitCPUMax, "limit-cpumax", 0.0, "CPU max usage(Deprecated: use --limit-cpucores)")
	flag.Float64Var(&args.LimitCPUCores, "limit-cpucores", 0.0, "limited CPU cores")

	flag.Float64Var(&args.LimitCPUMin, "limit-cpumin", 0.0, "CPU min usage, Deprecated")
	flag.Int64Var(&args.LimitMemMax, "limit-memmax", 0, "memory limit")

	flag.StringVar(&args.CryptoAESKey, "crypto-aes_key", "", "ENC crypto for AES key")
	flag.StringVar(&args.CryptoAESKeyFile, "crypto-aes_key_file", "", "ENC crypto for AES key filepath")
}

func setupLogging() error {
	if args.FlagInstallLog == "stdout" {
		cp.Infof("Set log file to stdout\n")

		if err := logger.InitRoot(&logger.Option{
			Level: logger.DEBUG,
			Flags: logger.OPT_DEFAULT | logger.OPT_STDOUT,
		}); err != nil {
			return fmt.Errorf("set root log failed: %w", err)
		}
	} else {
		l.Infof("Set log file to %s\n", args.FlagInstallLog)
		if err := logger.InitRoot(&logger.Option{
			Path:  args.FlagInstallLog,
			Level: logger.DEBUG,
			Flags: logger.OPT_DEFAULT,
		}); err != nil {
			return fmt.Errorf("logger.InitRoot: %w", err)
		}
	}

	// setup module logger
	l = logger.SLogger("installer")

	l.Infof("install/upgrade id: %s", cliutils.XID("iu_"))

	// setup sub-module's logger.
	config.SetLog()
	installer.SetLog()

	return nil
}

// trimFileName removes the leading "./" or ".\" people may add when they use
// shell auto-completion. Only that exact prefix is removed: trimming a *cutset*
// of characters (the old implementation) also ate the leading "/" of an
// absolute path, so an offline install that passes absolute --srcs paths could
// not even open its packages ("Open(\"tmp/...\"): no such file or directory").
func trimFileName(fname, prefix string) string {
	return strings.TrimPrefix(strings.TrimSpace(fname), prefix)
}

// offlineExtractDestDir tells where an offline package must be extracted.
//
// The file name is matched on its base name, with leading dots stripped:
// the offline one-liner passes the packages from a temp dir as absolute paths
// (e.g. C:\Users\Li\AppData\Local\Temp\Temp_dk_installer_files_xxx\.dk_upgrader-windows-amd64-1.93.0.tar.gz),
// and the older "./"-prefix matching missed those, so the upgrader package was
// unpacked into the datakit dir and its service could not be installed
// (windows: "upgrader service install/start failed: The system cannot find the
// file specified.").
func offlineExtractDestDir(fname string) string {
	// strip the directory part with both separators: the same package name may
	// be handed over with windows-style paths (and the code is also unit tested
	// on other platforms)
	if i := strings.LastIndexAny(fname, `/\`); i >= 0 {
		fname = fname[i+1:]
	}
	base := strings.TrimLeft(strings.TrimSpace(fname), ".")

	switch {
	case strings.HasPrefix(base, "dk_upgrader"):
		// dk_upgrader must go to its own install dir
		return upgrader.InstallDir

	case strings.HasPrefix(base, "datakit-apm-inject-linux-"):
		return filepath.Join(datakit.InstallDir,
			apminjUtils.DirInject, apminjUtils.DirInjectSubInject)

	default: // datakit.tar.gz and data.tar.gz go to the datakit dir
		return datakit.InstallDir
	}
}

// offlineExtract extrac all downloaded files to installer dirs.
func offlineExtract() error {
	for _, f := range strings.Split(args.FlagSrc, ",") {
		// people may auto-complete filename with ./ or .\
		prefix := "./"
		if runtime.GOOS == datakit.OSWindows {
			prefix = `.\`
		}

		f = trimFileName(f, prefix)
		if args.FlagDKUpgrade && args.FlagUpgraderEnabled == 0 && offlineExtractDestDir(f) == upgrader.InstallDir {
			l.Infof("skip upgrader package %q during DataKit-only upgrade", f)
			continue
		}

		if err := extractOfflineFile(f); err != nil {
			return err
		}
	}

	return nil
}

func extractOfflineFile(f string) error {
	if strings.HasSuffix(f, "dd-java-agent.jar") {
		dstFile := filepath.Join(datakit.InstallDir,
			apminjUtils.DirInject, apminjUtils.DirInjectSubLib, "java", "dd-java-agent.jar")
		if err := copyFileAtomic(f, dstFile, os.ModePerm); err != nil {
			return fmt.Errorf("Copy(%q, %q): %w", f, dstFile, err)
		}
		return nil
	}

	fd, err := os.Open(filepath.Clean(f))
	if err != nil {
		return fmt.Errorf("Open(%q): %w", f, err)
	}
	defer func() {
		if err := fd.Close(); err != nil {
			l.Warnf("Close: %s, ignored", err)
		}
	}()

	destDir := offlineExtractDestDir(f)
	l.Infof("extract %q to %q...", f, destDir)
	if err := dl.Extract(fd, destDir); err != nil {
		return fmt.Errorf("download Extract(%q, %q): %w", f, destDir, err)
	}
	return nil
}

func applyFlags(mc *config.Config) (err error) {
	args.DataKitVersion = DataKitVersion
	args.DataKitBaseURL = DataKitBaseURL
	args.BrandURL = BrandURL

	// NOTE: we should update base-urls before other settings
	if err = args.UpdateDownloadURLs(); err != nil {
		return fmt.Errorf("options.UpdateDownloadURLs(): %w", err)
	}

	// show installer info
	if args.FlagInfo {
		cp.Printf(`
Version        : %s
Build At       : %s
Golang Version : %s
BaseUrl        : %s
Data           : %s
`, DataKitVersion, git.BuildAt, git.Golang,
			DataKitBaseURL, args.DistDataURL)
		os.Exit(0)
	}

	if err = setupLogging(); err != nil {
		return err
	}

	args.SetDatakitLiteAndELinker()

	if args.FlagDownloadOnly {
		if err = args.DownloadFiles(""); err != nil { // download 过程直接覆盖已有安装
			return fmt.Errorf("download failed: %w", err)
		}
		os.Exit(0)
	}

	// try add 'http://' prefix to proxy.
	if args.Proxy != "" {
		if !strings.HasPrefix(args.Proxy, "http") {
			args.Proxy = "http://" + args.Proxy
		}

		if _, err := url.Parse(args.Proxy); err != nil {
			l.Warnf("bad proxy config expect http://ip:port given %s", args.Proxy)
		} else {
			l.Infof("set proxy to %s", args.Proxy)
		}
	}

	// setup working dirs
	datakit.InitDirs()

	// load args and apply them into datakit.conf(mc)
	mc, err = args.LoadInstallerArgs(mc)
	if err != nil {
		return err
	}

	if !args.FlagOffline {
		if err = args.SetupUserGroup(mc); err != nil {
			l.Errorf("SetupUserGroup: %s, ignored", err)
		}
	}

	return nil
}

func retryingDownloadFiles(dlRetry int) error {
	l.Infof("Download installer and data files(with %d retry)...", dlRetry)

	for i := 0; i < dlRetry; i++ {
		if err := args.DownloadFiles(datakit.InstallDir); err != nil { // download 过程直接覆盖已有安装
			cp.Warnf("download failed: %s, %dth retry...\n", err.Error(), i)
			continue
		}
		return nil
	}

	return fmt.Errorf("download failed")
}

func ensureDatakitCLIExecutable() error {
	if runtime.GOOS == datakit.OSWindows {
		return nil
	}

	if err := os.Chmod(datakit.InstallDir, 0o755); err != nil { //nolint:gosec
		return fmt.Errorf("chmod install dir: %w", err)
	}

	if err := os.Chmod(datakit.DatakitBinaryPath(), 0o755); err != nil { //nolint:gosec
		return fmt.Errorf("chmod datakit binary: %w", err)
	}

	return nil
}

func prepareInstall(svc service.Service) error {
	if err := validateOfflineFiles(); err != nil {
		return err
	}
	if !args.FlagDKUpgrade || args.FlagUpgraderEnabled != 0 {
		if err := upgrader.StopUpgradeService(config.Cfg.DatakitUser); err != nil {
			return fmt.Errorf("stop upgrader service: %w", err)
		}
	}
	return prepareValidatedDatakitFiles(svc)
}

func prepareValidatedDatakitFiles(svc service.Service) error {
	if err := args.StopService(svc); err != nil {
		return fmt.Errorf("stop DataKit service: %w", err)
	}

	if err := moveOldDatakit(svc); err != nil {
		return err
	}

	if args.FlagOffline {
		if args.FlagSrc == "" {
			return fmt.Errorf("--srcs is required for offline installation")
		}
		// Windows cannot overwrite an executable until its service has stopped.
		if err := offlineExtract(); err != nil {
			return fmt.Errorf("offlineExtract: %w", err)
		}
		// Apply ownership to the extracted files, as in the original offline flow.
		if err := args.SetupUserGroup(config.Cfg); err != nil {
			l.Errorf("SetupUserGroup: %s, ignored", err)
		}
		return nil
	}

	return retryingDownloadFiles(5)
}

func main() {
	flag.Parse()
	if err := applyFlags(config.Cfg); err != nil {
		cp.Errorf("applyFlags: %s", err.Error())
		os.Exit(-1)
	}

	// create datakit system service
	svc, err := args.SetupService()
	if err != nil {
		cp.Errorf("SetupService: %s", err.Error())
		os.Exit(-1)
	}

	if err := prepareInstall(svc); err != nil {
		cp.Errorf("Prepare install failed: %s. Check installer log at %s.\n", err, args.FlagInstallLog)
		os.Exit(1)
	}

	if err := configureDatakitService(svc); err != nil {
		cp.Errorf("Install/upgrade service failed: %s\n", err)
		os.Exit(1)
	}

	if err := ensureDatakitCLIExecutable(); err != nil {
		l.Warnf("Ensure DataKit CLI executable failed: %s, ignored", err.Error())
	}

	if err := config.CreateSymlinks(); err != nil {
		l.Errorf("CreateSymlinks failed: %s", err.Error())
		l.Infof("Your may need to run datakit command under install path %q", datakit.InstallDir)
	} else {
		l.Infof("Create symlinks ok")
	}

	// Checking running datakit version to make sure the new version is installed and running ok.
	if args.FlagInstallOnly == 0 {
		if err := checkIsNewVersion("http://"+config.Cfg.HTTPAPI.Listen, DataKitVersion); err != nil {
			l.Warnf("Check current datakit version failed(expect version %q), we can ignore the message and go on", DataKitVersion)
			l.Infof("Please visit https://docs.guance.com/datakit/datakit-update/#version-check-failed to see more info about the version checking.")
		} else {
			l.Infof("Current datakit version is %q", DataKitVersion)
		}
	} else {
		l.Infof("Current datakit version is %q(NOT running)", DataKitVersion)
	}

	// After datakit setup/upgrade ok, it's time for dk-upgrader service.
	if err := args.SetupUpgraderService(); err != nil {
		cp.Errorf("upgrader service install/start failed: %s\n", err)
		os.Exit(1)
	}

	if args.FlagDKUpgrade {
		l.Infof("Upgrade OK.")
	} else {
		l.Infof("Install OK.")
	}

	promptReferences()
}

func configureDatakitService(svc service.Service) error {
	if args.FlagDKUpgrade {
		l.Infof("Upgrading to version %s...", DataKitVersion)
		if err := args.Upgrade(config.Cfg, svc); err != nil {
			return err
		}
	} else {
		l.Infof("Installing version %s...", DataKitVersion)
		if err := args.Install(config.Cfg, svc); err != nil {
			return err
		}
	}
	if args.FlagInstallOnly != 0 {
		l.Infof("Only install service %q, NOT started", dkservice.Name())
		return nil
	}
	if err := svc.Start(); err != nil {
		return fmt.Errorf("start service %q: %w", dkservice.Name(), err)
	}
	l.Infof("Starting service %q ok", dkservice.Name())
	return nil
}

// test if installed/upgraded to expected version.
func checkIsNewVersion(host, version string) error {
	client := &http.Client{Timeout: 5 * time.Second}
	x := struct {
		Content map[string]string `json:"content"`
	}{}

	for i := 0; i < 10; i++ {
		time.Sleep(time.Second * time.Duration(i+1))

		resp, err := client.Get(host + "/v1/ping")
		if err != nil {
			l.Warnf("get datakit current version failed: %s, %dth retrying...", err, i)
			continue
		}

		body, err := io.ReadAll(resp.Body)
		if err != nil {
			l.Errorf("io.ReadAll: %s", err)
		}

		resp.Body.Close() //nolint:errcheck,gosec

		if err := json.Unmarshal(body, &x); err != nil {
			l.Errorf("json.Unmarshal: %s", err)
		}

		if x.Content["version"] != version {
			l.Warnf("current version: %s, expect %s", x.Content["version"], version)
		} else {
			return nil
		}
	}

	return fmt.Errorf("check version failed")
}

func copyFileAtomic(src, dst string, mode os.FileMode) error {
	srcFile, err := os.Open(src) //nolint:gosec
	if err != nil {
		return fmt.Errorf("open: %w", err)
	}
	defer func() {
		if err := srcFile.Close(); err != nil {
			l.Warnf("close source file: %s", err)
		}
	}()
	return dl.WriteFileAtomic(srcFile, dst, mode)
}

func promptReferences() {
	cp.Infof("\nVisit https://docs.%s/datakit/changelog-%d/ to see DataKit change logs.\n", BrandDomain, time.Now().Year())
	cp.Infof("Use `datakit monitor` to see DataKit running status.\n")
}

func moveOldDatakit(svc service.Service) error {
	olddir := oldInstallDir
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case datakit.OSArchWinAmd64:
		olddir = oldInstallDirWin
	case datakit.OSArchWin386:
		olddir = oldInstallDirWin32
	}

	if _, err := os.Stat(olddir); err != nil {
		l.Infof("deprecated install path %s not found\n", olddir)
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("check deprecated install path: %w", err)
	}
	// InitDirs creates the new directory layout before this migration. Remove
	// only empty directories; refuse to overwrite any existing installation.
	if err := removeEmptyInstallTree(datakit.InstallDir); err != nil {
		return fmt.Errorf("prepare legacy install migration: %w", err)
	}

	if err := dkservice.DefaultLifecycle().Uninstall(svc); err != nil {
		return fmt.Errorf("uninstall legacy service: %w", err)
	}

	if err := os.Rename(olddir, datakit.InstallDir); err != nil {
		return fmt.Errorf("move %s -> %s: %w", olddir, datakit.InstallDir, err)
	}
	args.LegacyInstallDir = olddir
	return nil
}

func removeEmptyInstallTree(root string) error {
	var dirs []string
	if err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if os.IsNotExist(err) && path == root {
			return nil
		}
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			return fmt.Errorf("new install directory already contains %q", path)
		}
		dirs = append(dirs, path)
		return nil
	}); err != nil {
		return err
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := os.Remove(dirs[i]); err != nil {
			return err
		}
	}
	return nil
}
