// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

// Package external wraps all external command to collect various metrics
package external

import (
	"bytes"
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/GuanceCloud/cliutils"
	"github.com/GuanceCloud/cliutils/logger"
	"github.com/GuanceCloud/cliutils/metrics"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/config"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/ebpflifecycle"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/goroutine"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
)

const (
	configSample = `
[[inputs.external]]

    # Collector's name.
    name = 'some-external-inputs'  # required

    # Whether or not to run the external program in the background.
    daemon = false

    # If the external program running in a Non-daemon mode,
    #     runs it in every this interval time.
    #interval = '10s'

    # The environment variables running the external program.
    #envs = ['LD_LIBRARY_PATH=/path/to/lib:$LD_LIBRARY_PATH',]

    # The external program' full path. Filling in absolute path whenever possible.
    cmd = "python" # required

    # Filling "true" if this collecor is involved in the election.
    # Note: The external program must running in a daemon mode if involving the election.
    election = false
    args = []

    [[inputs.external.tags]]
        # tag1 = "val1"
        # tag2 = "val2"
`
)

var (
	inputName                = "external"
	log                      = logger.DefaultSLogger(inputName)
	_         inputs.InputV2 = (*Input)(nil)
)

type Input struct {
	Name     string            `toml:"name"`
	Daemon   bool              `toml:"daemon"`
	Election bool              `toml:"election"`
	Interval string            `toml:"interval"`
	Envs     []string          `toml:"envs"`
	Cmd      string            `toml:"cmd"`
	Args     []string          `toml:"args"`
	Tags     map[string]string `toml:"tags"`
	// Internal opt-in for collectors which must detach probes and drain output.
	ShutdownGrace     time.Duration          `toml:"-" json:"-"`
	ParentLifeline    bool                   `toml:"-" json:"-"`
	FailedExitCleanup func(int) func() error `toml:"-" json:"-"`
	parentPipe        *os.File

	cmd      *exec.Cmd      `toml:"-"`
	duration time.Duration  `toml:"-"`
	Query    []*customQuery `toml:"custom_queries"`

	semStop        *cliutils.Sem // start stop signal
	semStopProcess *cliutils.Sem
	Tagger         datakit.GlobalTagger
	procExitReply  chan struct{}

	daemonStarted   bool
	daemonNextStart time.Time
	daemonStartTime time.Time
	daemonBackoff   time.Duration

	pauseCh chan bool
	pause   bool
}

// customQuery contains custom sql query info.
type customQuery struct {
	SQL    string   `toml:"sql"`
	Metric string   `toml:"metric"`
	Tags   []string `toml:"tags"`
	Fields []string `toml:"fields"`

	MD5Hash string
}

func NewInput() *Input {
	return &Input{
		semStop:        cliutils.NewSem(),
		semStopProcess: cliutils.NewSem(),
		Tagger:         datakit.DefaultGlobalTagger(),
		Election:       true,
		pauseCh:        make(chan bool, 8),
	}
}

func (ipt *Input) ElectionEnabled() bool {
	return ipt.Election
}

func (*Input) Catalog() string {
	return "external"
}

func (*Input) SampleConfig() string {
	return configSample
}

func (*Input) SampleMeasurement() []inputs.Measurement {
	return []inputs.Measurement{}
}

func (*Input) AvailableArchs() []string { return datakit.AllOSWithElection }

func (ipt *Input) precheck() error {
	ipt.duration = time.Second * 10
	if ipt.Interval != "" {
		du, err := time.ParseDuration(ipt.Interval)
		if err != nil {
			log.Errorf("parse external input %s interval failed: %s", ipt.Name, err.Error())
			return err
		}

		if du <= 0 {
			return fmt.Errorf("external interval must be positive")
		}
		ipt.duration = du
	}

	// TODO: check ex.Cmd is ok

	return nil
}

func (ipt *Input) start() error {
	log.Infof("starting %s cmd %s %s, envs: %+#v",
		ipt.Name, ipt.Cmd, strings.Join(redactArgs(ipt.Args), " "), redactEnvs(ipt.Envs))
	ipt.cmd = exec.Command(ipt.Cmd, ipt.Args...) //nolint:gosec
	if ipt.Envs != nil {
		ipt.cmd.Env = ipt.Envs
	}

	if !ipt.Daemon {
		res, err := ipt.cmd.CombinedOutput()
		if err == nil {
			log.Debugf("command output: %s", string(res))
		} else {
			return fmt.Errorf("command failed: %w, %s", err, res)
		}
	} else {
		if ipt.ParentLifeline {
			parent, child, err := ebpflifecycle.ParentPipe(ipt.cmd)
			if err != nil {
				return fmt.Errorf("create external parent pipe: %w", err)
			}
			defer child.Close() //nolint:errcheck
			ipt.parentPipe = parent
		}
		if err := ipt.cmd.Start(); err != nil {
			if ipt.parentPipe != nil {
				ipt.parentPipe.Close()
				ipt.parentPipe = nil
			} //nolint:errcheck
			log.Errorf("start external input %s failed: %s", ipt.Name, err.Error())
			return err
		}
	}

	return nil
}

func redactArgs(args []string) []string {
	result := append([]string(nil), args...)
	redactNext := false
	for i, arg := range result {
		if redactNext {
			result[i] = "<redacted>"
			redactNext = false
			continue
		}

		flag, _, hasValue := strings.Cut(arg, "=")
		switch strings.ToLower(flag) {
		case "--password", "--dsn":
			if hasValue {
				result[i] = flag + "=<redacted>"
			} else {
				redactNext = true
			}
		}
	}
	return result
}

func redactEnvs(envs []string) []string {
	result := append([]string(nil), envs...)
	for i, env := range result {
		key, _, ok := strings.Cut(env, "=")
		if ok && sensitiveEnvKey(key) {
			result[i] = key + "=<redacted>"
		}
	}
	return result
}

func sensitiveEnvKey(key string) bool {
	key = strings.ToLower(key)
	return strings.Contains(key, "password") ||
		strings.Contains(key, "passwd") ||
		strings.Contains(key, "secret") ||
		strings.Contains(key, "token") ||
		key == "pwd" ||
		strings.HasSuffix(key, "_pwd")
}

// NeedElectionFlag decides if an external input start-up needs flag 'election = T/F'.
func NeedElectionFlag(name string) bool {
	list := []string{"oracle", "db2", "oceanbase", "ibm_i"}
	for _, v := range list {
		if name == v {
			return true
		}
	}
	return false
}

var once sync.Once

func (ipt *Input) Run() {
	once.Do(func() {
		log = logger.SLogger(inputName)
		// Start the global process monitor
	})

	log.Infof("starting external input %s...", ipt.Name)
	ipt.getCustomQuery()

	tagsStr := ""
	arr := []string{}
	for tagKey, tagVal := range ipt.Tags {
		arr = append(arr, fmt.Sprintf("%s=%s", tagKey, tagVal))
	}
	if len(arr) > 0 {
		tagsStr = strings.Join(arr, ";")
	}

	if tagsStr != "" {
		ipt.Args = append(ipt.Args, []string{"--tags", tagsStr}...)
	}

	if NeedElectionFlag(ipt.Name) && config.Cfg.Election.Enable && ipt.Election {
		ipt.Args = append(ipt.Args, "--election")
	}

	if err := ipt.precheck(); err != nil {
		log.Errorf("external input %s precheck failed: %v", ipt.Name, err)
		return
	}
	period := ipt.duration
	if ipt.Daemon {
		period = time.Second
	}
	tick := time.NewTicker(period)
	defer tick.Stop()
	defer ipt.stopDaemon()

	for {
		// Apply pending election changes before starting any child, including
		// the initial Pause sent before Run and queued Resume/Pause pairs.
		select {
		case paused := <-ipt.pauseCh:
			ipt.setPaused(paused)
			continue
		default:
		}

		if ipt.pause {
			log.Debugf("%s not leader, skipped", ipt.Name)
		} else {
			if ipt.Daemon {
				if !time.Now().Before(ipt.daemonNextStart) {
					ipt.daemonRun()
				}
			} else {
				// run as new process
				log.Debug("non-daemon starting")
				if err := ipt.start(); err != nil {
					log.Warnf("exec cmd[%s] failed: %s\n", ipt.Cmd, err.Error())
				}
			}
		}

		select {
		case <-datakit.Exit.Wait():
			log.Infof("external input %s exiting", ipt.Name)
			return

		case <-ipt.semStop.Wait():
			log.Infof("external input %s stopped", ipt.Name)
			return

		case paused := <-ipt.pauseCh:
			ipt.setPaused(paused)

		case <-ipt.procExitReply:
			ipt.procExitReply = nil
			ipt.daemonStarted = false
			ipt.semStopProcess = cliutils.NewSem()
			if time.Since(ipt.daemonStartTime) >= 30*time.Second {
				ipt.daemonBackoff = 0
			}
			ipt.scheduleDaemonRetry()
		case <-tick.C:
		}
	}
}

func (ipt *Input) queryToBytes() []byte {
	var buffer bytes.Buffer
	enc := gob.NewEncoder(&buffer)
	if err := enc.Encode(ipt.Query); err != nil {
		log.Errorf("Encode() error: %v", err)
		return nil
	}
	return buffer.Bytes()
}

func (ipt *Input) getCustomQuery() {
	if len(ipt.Query) == 0 {
		log.Debug("ipt.Query empty")
		return
	}

	tmpFile, err := os.CreateTemp(os.TempDir(), "custom_query")
	if err != nil {
		log.Errorf("os.CreateTemp() failed: %v", err)
		return
	}

	defer func() {
		if err := tmpFile.Close(); err != nil {
			log.Warnf("close custom query file: %v", err)
		}
	}()

	bys := ipt.queryToBytes()
	if len(bys) == 0 {
		log.Debug("bytes empty")
		return
	}

	cnt, err := tmpFile.Write(bys)
	if err != nil {
		log.Errorf("Write() failed: %v", err)
		return
	}
	log.Infof("Wrote file %s, wrote %d bytes.", tmpFile.Name(), cnt)

	ipt.Args = append(ipt.Args, "--custom-query", tmpFile.Name())
}

func (ipt *Input) scheduleDaemonRetry() {
	if ipt.daemonBackoff == 0 {
		ipt.daemonBackoff = time.Second
	} else {
		ipt.daemonBackoff = min(2*ipt.daemonBackoff, 30*time.Second)
	}
	ipt.daemonNextStart = time.Now().Add(ipt.daemonBackoff)
}

func (ipt *Input) stopDaemon() {
	if !ipt.daemonStarted {
		return
	}
	ipt.semStopProcess.Close()
	<-ipt.procExitReply
	ipt.procExitReply = nil
	ipt.daemonStarted = false
	ipt.semStopProcess = cliutils.NewSem()
}

func (ipt *Input) daemonRun() {
	if ipt.daemonStarted {
		return
	}
	if err := ipt.start(); err != nil {
		ipt.scheduleDaemonRetry()
		return
	}
	ipt.daemonStarted = true
	ipt.daemonStartTime = time.Now()
	ipt.procExitReply = make(chan struct{})
	cmd, stop, reply := ipt.cmd, ipt.semStopProcess, ipt.procExitReply
	var recoverExit func() error
	if ipt.FailedExitCleanup != nil {
		recoverExit = ipt.FailedExitCleanup(cmd.Process.Pid)
	}
	parentPipe := ipt.parentPipe
	monitor := GetProcessMonitor()
	monitor.RegisterProcess(ipt.Name, cmd.Process)
	g := goroutine.NewGroup(goroutine.Option{Name: "inputs_external"})
	g.Go(func(context.Context) error {
		defer close(reply)
		if parentPipe != nil {
			defer parentPipe.Close()
		} //nolint:errcheck
		defer monitor.UnregisterProcess(ipt.Name)
		// Cmd.Wait reaps natural exits, SIGKILL and OOM exits, and also releases
		// any exec-owned pipes. Signal(0) cannot distinguish a zombie.
		waited := make(chan error, 1)
		go func() { waited <- cmd.Wait() }()
		var err error
		select {
		case err = <-waited:
		case <-stop.Wait():
			err = ipt.stopProcess(cmd.Process, waited)
		case <-datakit.Exit.Wait():
			err = ipt.stopProcess(cmd.Process, waited)
		}
		if err != nil {
			log.Warnf("external process %s exited: %v", ipt.Name, err)
			// Wait has reaped the process and closed its FDs. Finish recovery
			// before publishing exit and allowing a retry to attach.
			if recoverExit != nil {
				if err := recoverExit(); err != nil {
					log.Warnf("recover external process %s resources: %v", ipt.Name, err)
				}
			}
		}
		return nil
	})
}

func (ipt *Input) stopProcess(process *os.Process, waited <-chan error) error {
	if ipt.ShutdownGrace > 0 {
		if err := process.Signal(os.Interrupt); err == nil {
			timer := time.NewTimer(ipt.ShutdownGrace)
			defer timer.Stop()
			select {
			case err := <-waited:
				return err
			case <-timer.C:
			}
		} else if errors.Is(err, os.ErrProcessDone) {
			return <-waited
		} else {
			log.Warnf("signal external process %s: %v", ipt.Name, err)
		}
	}
	if err := process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		log.Warnf("kill external process %s: %v", ipt.Name, err)
	}
	return <-waited
}

func (ipt *Input) setPaused(paused bool) {
	ipt.pause = paused
	if paused {
		log.Infof("%s paused", ipt.Name)
		ipt.stopDaemon()
	}
}

func (ipt *Input) Pause() error {
	tick := time.NewTicker(time.Second * 3)
	defer tick.Stop()
	select {
	case ipt.pauseCh <- true:
		return nil
	case <-tick.C:
		return fmt.Errorf("pause %s failed", ipt.Name)
	}
}

func (ipt *Input) Resume() error {
	tick := time.NewTicker(time.Second * 3)
	defer tick.Stop()
	select {
	case ipt.pauseCh <- false:
		return nil
	case <-tick.C:
		return fmt.Errorf("resume %s failed", ipt.Name)
	}
}

func (ipt *Input) Terminate() {
	if ipt.semStop != nil {
		ipt.semStop.Close()
	}
}

func init() { //nolint:gochecknoinits
	metrics.MustRegister(metricCollector{})

	inputs.Add(inputName, func() inputs.Input {
		return NewInput()
	})
}
