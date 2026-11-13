// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package upgrader

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	uhttp "github.com/GuanceCloud/cliutils/network/http"
	"github.com/kardianos/service"
	hostutil "github.com/shirou/gopsutil/host"
	"go.uber.org/atomic"
	"golang.org/x/mod/semver"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/artifact"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/cmds"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/downloader"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/httpapi"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/httpcli"
	dkservice "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/service"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/version"
)

type pingInfo struct {
	Content httpapi.Ping `json:"content"`
}

var Docker = false

const (
	statusNoUpgrade = 0
	statusUpgrading = 1
)

type upgraderImpl struct {
	c             *MainConfig
	upgradeStatus *atomic.Int32
}

type upgradeOptions struct {
	version string
	force   bool
}

type upgradeOpt func(*upgradeOptions)

var checkOSCompatibility = isHostV2Compatible

func withVersion(v string) upgradeOpt {
	return func(uo *upgradeOptions) {
		uo.version = v
	}
}

func withForce(on bool) upgradeOpt {
	return func(uo *upgradeOptions) {
		uo.force = on
	}
}

// CI testing versions use <version>-testing_<branch>. Branch names identify
// builds, but do not order releases. Preserve the exact version for signatures.
func releaseSemver(v string) string {
	v = strings.TrimPrefix(v, "v")
	if base, branch, ok := strings.Cut(v, "-testing_"); ok && branch != "" {
		v = base + "-testing"
	}
	return "v" + v
}

func (u *upgraderImpl) upgrade(opts ...upgradeOpt) error {
	uo := &upgradeOptions{}

	for _, opt := range opts {
		opt(uo)
	}

	l.Debugf("upgrade options: %+#v", uo)

	if !u.upgradeStatus.CompareAndSwap(statusNoUpgrade, statusUpgrading) {
		return httpapi.ErrIsUpgrading
	}

	if u.c == nil {
		u.upgradeStatus.Store(statusNoUpgrade)
		return fmt.Errorf("upgrader config not initialized")
	}

	defer u.upgradeStatus.Store(statusNoUpgrade)

	var (
		dkv         *pingInfo
		err         error
		baseURL     = "https://" + cmds.StaticCDN
		upToDate    = false
		downloadURL = ""
		scriptBase  = ""
	)

	if u.c.InstallerBaseURL != "" {
		baseURL = u.c.InstallerBaseURL
	}

	if uo.force { // force upgrade/downgrade current DK version
		dkv = &pingInfo{
			Content: httpapi.Ping{}, // fake ping info
		}
	} else {
		dkv, err = u.fetchCurrentDKVersion()
		if err != nil {
			return uhttp.Errorf(httpapi.ErrUpgradeFailed, "get datakit version failed: %s", err.Error())
		}

		l.Infof("current DK version: %s, commit: %s", dkv.Content.Version, dkv.Content.Commit)
	}

	if uo.version == "" { // auto-upgrade to latest version from current OSS path.
		if v2OK, msg := checkOSCompatibility(); !v2OK {
			l.Warnf("OS may not meet v2 requirements: %s. Upgrade will proceed, but the installer may reject this host.", msg)
		}

		onlineVer, err := u.verifiedOnlineVersion(baseURL)
		if err != nil {
			return uhttp.Errorf(httpapi.ErrUpgradeFailed, "unable to get online version: %s", err)
		}

		if !uo.force {
			current := releaseSemver(dkv.Content.Version)
			target := releaseSemver(onlineVer.VersionString)
			if !semver.IsValid(current) || !semver.IsValid(target) {
				return fmt.Errorf("cannot compare current and signed release versions")
			}
			if semver.Compare(target, current) < 0 {
				return fmt.Errorf("refusing automatic downgrade from %s to %s", dkv.Content.Version, onlineVer.VersionString)
			}
		}
		uo.version = onlineVer.VersionString
		scriptBase = baseURL

		if uo.force {
			downloadURL = onlineVer.DownloadURL
		} else {
			if onlineVer.Commit != dkv.Content.Commit ||
				onlineVer.VersionString != dkv.Content.Version {
				l.Infof("current version is %q, target online version is %q", dkv.Content.Version, onlineVer.VersionString)
				downloadURL = onlineVer.DownloadURL
			} else {
				upToDate = true
			}
		}
	} else {
		l.Infof("upgrade strategy: specified version %q provided", uo.version)

		if uo.force {
			downloadURL = cmds.CanonicalInstallBaseURL(baseURL)
			scriptBase = downloadURL
		} else {
			// only check if version-string equal, user will not supply Git commit ID in API.
			if dkv.Content.Version != uo.version {
				l.Infof("current version is %q, specified version is %q", dkv.Content.Version, uo.version)
				downloadURL = cmds.CanonicalInstallBaseURL(baseURL)
				scriptBase = downloadURL
			} else {
				upToDate = true
			}
		}
	}

	if downloadURL == "" {
		if upToDate {
			l.Debugf("current version up-to-date according to base URL %s", baseURL)
			return httpapi.ErrDKVersionUptoDate
		} else {
			l.Errorf("new version not found")
			return uhttp.Errorf(httpapi.ErrUpgradeFailed, "can't get newer datakit version")
		}
	}

	scriptFile, err := u.saveUpgradeScript(downloadURL, uo.version)
	if err != nil {
		l.Errorf("unable to download upgrade script: %s", err.Error())
		return err
	}

	if scriptBase == "" {
		scriptBase = baseURL
	}

	if err := u.doUpgrade(scriptFile, scriptBase); err != nil {
		// keep the script on failure: it is the first thing to look at when a
		// customer reports a broken upgrade
		l.Errorf("doUpgrade: %s, setup script kept at %s", err.Error(), scriptFile)

		// doUpgrade stops datakit before running the installer: if the upgrade
		// failed, bring the (old) datakit back instead of leaving the host
		// offline until someone notices
		if startErr := u.tryStartService(); startErr != nil {
			l.Warnf("restart DataKit after failed upgrade: %s", startErr)
		}

		return uhttp.Errorf(httpapi.ErrUpgradeFailed, "doUpgrade: %s", err)
	}

	// the downloaded setup script is only needed for this upgrade: do not leave
	// tmp-dk-upgrader-<ts>.(sh|ps1) behind in the install directory
	removeUpgradeScript(scriptFile)

	// If the backened upgrading procedure failed to start the service,
	// we tried here to start it.
	if err := u.tryStartService(); err != nil {
		return uhttp.Errorf(httpapi.ErrUpgradeFailed, "start upgraded datakit: %s", err)
	}

	return nil
}

// removeUpgradeScript deletes the downloaded setup script. A failure to remove
// it must not change the outcome of the upgrade.
func removeUpgradeScript(scriptFile string) {
	if err := os.Remove(scriptFile); err != nil && !os.IsNotExist(err) {
		l.Warnf("unable to remove upgrade script %s: %s", scriptFile, err.Error())
	}
}

func (u *upgraderImpl) saveUpgradeScript(downloadURL, version string) (string, error) {
	downloadURL = strings.TrimRight(downloadURL, "/ ")
	scriptExt := ".sh"

	verSuffix := ""
	if version != "" {
		verSuffix = "-" + version
	}

	if runtime.GOOS == datakit.OSWindows {
		downloadURL = fmt.Sprintf("%s/install%s.ps1", downloadURL, verSuffix)
		scriptExt = ".ps1"
	} else {
		downloadURL = fmt.Sprintf("%s/install%s.sh", downloadURL, verSuffix)
	}

	cli, err := u.artifactClient()
	if err != nil {
		return "", err
	}
	verified, err := downloader.FetchVerified(cli, downloadURL, artifact.Identity{
		Kind: "script", Version: version, OS: artifact.AnyPlatform, Arch: artifact.AnyPlatform})
	if err != nil {
		return "", fmt.Errorf("verify upgrade script: %w", err)
	}
	defer verified.Close() //nolint:errcheck
	f, err := os.CreateTemp(u.c.InstallDir, "tmp-dk-upgrader-*"+scriptExt)
	if err != nil {
		return "", err
	}
	fileABSPath, err := filepath.Abs(f.Name())
	if err != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		return "", err
	}
	_, copyErr := io.Copy(f, verified)
	closeErr := f.Close()
	if err := errors.Join(copyErr, closeErr); err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return fileABSPath, nil
}

func (u *upgraderImpl) tryStartService() error {
	svc, err := dkservice.NewService()
	if err != nil {
		return err
	}
	status, err := svc.Status()
	if err != nil {
		return err
	}
	// The installer normally starts DataKit itself. launchctl load fails for
	// an already loaded service; only Windows needs to inspect pending states.
	if status == service.StatusRunning && runtime.GOOS != datakit.OSWindows {
		return nil
	}

	l.Infof("try starting Datakit...")
	if err := svc.Start(); err != nil {
		return err
	}
	l.Infof("Start datakit ok")
	return nil
}

func (u *upgraderImpl) forceStopService() error {
	svc, err := dkservice.NewService()
	if err != nil {
		return err
	}
	return dkservice.DefaultLifecycle().Stop(svc)
}

func (u *upgraderImpl) restartService() error {
	if err := cmds.RestartDatakit(); err != nil {
		return err
	}

	return nil
}

func (u *upgraderImpl) doUpgrade(scriptFile, installBaseURL string) error {
	// Release the running executable before the installer replaces it.
	if err := u.forceStopService(); err != nil {
		return err
	}

	shell := "bash"
	args := []string{scriptFile}
	if runtime.GOOS == datakit.OSWindows {
		shell = "powershell"
		args = []string{
			"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", scriptFile,
		}
	}

	shellBin, err := exec.LookPath(shell)
	if err != nil {
		return fmt.Errorf("%s command not found: %w", shell, err)
	}

	stderr := &bytes.Buffer{}
	stdout := &bytes.Buffer{}

	cmd := exec.Command(shellBin, args...) // nolint:gosec
	cmd.Dir = filepath.Dir(scriptFile)
	cmd.Stderr = stderr
	cmd.Stdout = stdout

	envs := os.Environ()
	envs = append(envs, "DK_UPGRADE=1")
	envs = append(envs, fmt.Sprintf("TMPDIR=%s", cmd.Dir))

	if u.c.Proxy != "" {
		envs = append(envs, "HTTPS_PROXY="+u.c.Proxy)
	}

	if installBaseURL != "" {
		envs = append(envs, fmt.Sprintf("DK_INSTALLER_BASE_URL=%s",
			strings.TrimRight(cmds.CanonicalInstallBaseURL(installBaseURL), "/")))
	}

	cmd.Env = envs

	l.Infof("run upgrade script envs: %s", formatUpgradeEnvsForLog(cmd.Env))

	l.Infof("datakit manager will start execute upgrade cmd: %s", cmd.String())
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("unable to execute upgrade cmd[%s]: %w", cmd.String(), err)
	}

	err = cmd.Wait()
	if x := stdout.String(); x != "" {
		l.Infof("upgrade process stdout:\n%s\n", x)
	}

	if x := stderr.String(); x != "" {
		l.Errorf("upgrade process stderr:\n%s\n", x)
	}

	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return fmt.Errorf("upgrade process exit abnormal: %s, err: %w, stdout:%s, stderr: %s",
				ee.ProcessState.String(), ee, stdout.String(), stderr.String())
		}
		return fmt.Errorf("upgrade process execute fail: %w, stdout:%s, stderr: %s", err, stdout.String(), stderr.String())
	}

	return nil
}

func formatUpgradeEnvsForLog(envs []string) string {
	formatted := make([]string, 0, len(envs))
	for _, env := range envs {
		key, _, ok := strings.Cut(env, "=")
		if !ok {
			formatted = append(formatted, env)
			continue
		}

		if isSensitiveEnvKey(key) {
			formatted = append(formatted, key+"=******")
			continue
		}

		formatted = append(formatted, env)
	}

	return strings.Join(formatted, "\n\t")
}

func isSensitiveEnvKey(key string) bool {
	key = strings.ToUpper(key)
	for _, pattern := range []string{"TOKEN", "KEY", "SECRET", "PASSWORD", "PASSWD", "PROXY", "AUTH", "CREDENTIAL"} {
		if strings.Contains(key, pattern) {
			return true
		}
	}

	return false
}

func parseMajorMinor(v string) (int, int, error) {
	x := strings.TrimSpace(v)
	if x == "" {
		return 0, 0, fmt.Errorf("empty version")
	}

	parts := strings.Split(x, ".")
	if len(parts) < 2 {
		return 0, 0, fmt.Errorf("invalid version %q", v)
	}

	major, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, 0, fmt.Errorf("parse major from %q failed: %w", v, err)
	}

	minorPart := strings.Builder{}
	for _, ch := range parts[1] {
		if ch >= '0' && ch <= '9' {
			minorPart.WriteRune(ch)
		} else {
			break
		}
	}

	if minorPart.Len() == 0 {
		return 0, 0, fmt.Errorf("parse minor from %q failed", v)
	}

	minor, err := strconv.Atoi(minorPart.String())
	if err != nil {
		return 0, 0, fmt.Errorf("parse minor from %q failed: %w", v, err)
	}

	return major, minor, nil
}

func isHostV2Compatible() (bool, string) {
	info, err := hostutil.Info()
	if err != nil {
		return false, fmt.Sprintf("host detection failed(%s)", err)
	}

	switch runtime.GOOS {
	case datakit.OSLinux:
		major, minor, err := parseMajorMinor(info.KernelVersion)
		if err != nil {
			return false, fmt.Sprintf("linux kernel %q parse failed(%s)", info.KernelVersion, err)
		}

		if major > 3 || (major == 3 && minor >= 2) {
			return true, fmt.Sprintf("linux kernel=%s >= 3.2, meets v2 requirement", info.KernelVersion)
		}
		return false, fmt.Sprintf("linux kernel=%s < 3.2, below v2 requirement", info.KernelVersion)

	case datakit.OSWindows:
		major, _, err := parseMajorMinor(info.PlatformVersion)
		if err != nil {
			return false, fmt.Sprintf("windows platform_version %q parse failed(%s)", info.PlatformVersion, err)
		}

		if major >= 10 {
			return true, fmt.Sprintf("windows platform_version=%s (Win10/Server2016+), meets v2 requirement", info.PlatformVersion)
		}
		return false, fmt.Sprintf("windows platform_version=%s (<10), below v2 requirement", info.PlatformVersion)

	case datakit.OSDarwin:
		major, _, err := parseMajorMinor(info.PlatformVersion)
		if err != nil {
			return false, fmt.Sprintf("macOS platform_version %q parse failed(%s)", info.PlatformVersion, err)
		}

		if major >= 12 {
			return true, fmt.Sprintf("macOS platform_version=%s >= 12, meets v2 requirement", info.PlatformVersion)
		}
		return false, fmt.Sprintf("macOS platform_version=%s < 12, below v2 requirement", info.PlatformVersion)

	default:
		return false, fmt.Sprintf("unsupported OS %q, unable to check v2 compatibility", runtime.GOOS)
	}
}

func dkPing(dklisten string, https bool) ([]byte, error) {
	var (
		cli    = cmds.GetHTTPClient("")
		getURL = fmt.Sprintf("http://%s/v1/ping", dklisten)
	)

	if https {
		getURL = fmt.Sprintf("https://%s/v1/ping", dklisten)
	}

	req, err := http.NewRequest("GET", getURL, nil)
	if err != nil {
		return nil, err
	}

	resp, err := cli.Do(req)
	if err != nil {
		return nil, fmt.Errorf("unable to query current Datakit version: %w", err)
	}
	defer resp.Body.Close() //nolint: errcheck

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("unable to read Datakit ping result: %w", err)
	}

	l.Debugf("ping body from %s: %q", getURL, body)

	return body, err
}

func (u *upgraderImpl) fetchCurrentDKVersion() (*pingInfo, error) {
	body, err := dkPing(u.c.DatakitAPIListen, u.c.DatakitAPIHTTPS)
	if err != nil {
		return nil, err
	}

	var pi pingInfo
	if err := json.Unmarshal(body, &pi); err != nil {
		return nil, fmt.Errorf("unmarshal datakit ping response: %w", err)
	}

	return &pi, nil
}

func (u *upgraderImpl) artifactClient() (*http.Client, error) {
	opt := &httpcli.Options{}
	if u.c.Proxy != "" {
		proxyURL, err := url.Parse(u.c.Proxy)
		if err != nil {
			return nil, err
		}
		opt.ProxyURL = proxyURL
	}
	client := httpcli.Cli(opt)
	client.Timeout = 30 * time.Second
	return client, nil
}

func (u *upgraderImpl) verifiedOnlineVersion(baseURL string) (*version.VerInfo, error) {
	baseURL = strings.TrimRight(cmds.CanonicalInstallBaseURL(baseURL), "/")
	cli, err := u.artifactClient()
	if err != nil {
		return nil, err
	}
	file, err := downloader.FetchVerified(cli, baseURL+"/version", artifact.Identity{
		Kind: "version", OS: artifact.AnyPlatform, Arch: artifact.AnyPlatform})
	if err != nil {
		return nil, err
	}
	defer file.Close() //nolint:errcheck
	var info version.VerInfo
	if err := json.NewDecoder(file).Decode(&info); err != nil {
		return nil, err
	}
	if info.VersionString != file.Identity.Version {
		return nil, fmt.Errorf("release version differs from signed metadata")
	}
	if err := info.Parse(); err != nil {
		return nil, err
	}
	info.DownloadURL = baseURL
	return &info, nil
}
