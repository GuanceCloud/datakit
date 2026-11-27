// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package dialtesting

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	dt "github.com/GuanceCloud/cliutils/dialtesting"
	_ "github.com/go-ping/ping"
	"github.com/robfig/cron/v3"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/httpapi"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/ntp"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
)

const (
	LabelDF       = "df_label"
	LabelOwnerTag = "owner"
)

const scheduleTypeCrontab = "crontab"
const (
	triggerTypeScheduled = "scheduled"
	triggerTypeManual    = "manual"
)

var (
	errTaskRunSkipped        = errors.New("task run skipped")
	errNetPathPlatformUpdate = errors.New("netpath platform validation failed")
)

type dialer struct {
	task                 dt.ITask
	externalID           string // Stable across task updates, used by the debug task list.
	ipt                  *Input
	ticker               *time.Ticker
	cronTicker           *cronTicker
	initTime             time.Time
	dialingTime          time.Time // time to run dialtesting test
	taskExecTimeInterval time.Duration
	testCnt              int64
	class                string
	workspaceLanguage    atomic.Value // stores string
	tags                 map[string]string
	dfTags               map[string]string // tags from df_label
	category             string
	taskGaugeMu          sync.Mutex
	taskGaugeRegion      string
	taskGaugeActive      bool
	measurementInfo      *inputs.MeasurementInfo
	seqNumber            int64 // the number of test has been executed
	failCnt              int
	variablePos          int64
	triggerType          string
	runBatchID           string
	dnsLifecycleMu       sync.Mutex // serializes DNS stop, task replacement, and result enqueueing
	dnsUpdatePending     bool       // guarded by dnsLifecycleMu; invalidates the current DNS instance

	updateCh chan dt.ITask      // buffered with size 1, keeps only the latest pending update
	done     <-chan interface{} // input exit signal
	stopCh   chan interface{}   // dialer stop signal
	stopOnce sync.Once
}

func (d *dialer) regionName() string {
	if d == nil || d.ipt == nil {
		return ""
	}

	return d.ipt.dialerRegionNameByLanguage(d.getWorkspaceLanguage())
}

func (d *dialer) regionID() string {
	if d == nil || d.ipt == nil {
		return ""
	}

	return d.ipt.RegionID
}

func (d *dialer) getWorkspaceLanguage() string {
	if d == nil {
		return ""
	}

	if v := d.workspaceLanguage.Load(); v != nil {
		if lang, ok := v.(string); ok {
			return lang
		}
	}

	if d.task == nil {
		return ""
	}

	return d.task.GetWorkspaceLanguage()
}

func (d *dialer) setWorkspaceLanguage(language string) {
	d.workspaceLanguage.Store(language)
}

func (d *dialer) activateTaskGauge() {
	regionName := d.regionName()

	d.taskGaugeMu.Lock()
	defer d.taskGaugeMu.Unlock()

	if d.taskGaugeActive {
		return
	}

	taskGauge.WithLabelValues(regionName, d.class).Inc()
	d.taskGaugeRegion = regionName
	d.taskGaugeActive = true
}

func (d *dialer) deactivateTaskGauge() {
	d.taskGaugeMu.Lock()
	defer d.taskGaugeMu.Unlock()

	if !d.taskGaugeActive {
		return
	}

	taskGauge.WithLabelValues(d.taskGaugeRegion, d.class).Dec()
	d.taskGaugeRegion = ""
	d.taskGaugeActive = false
}

func (d *dialer) refreshTaskGaugeRegion() {
	regionName := d.regionName()

	d.taskGaugeMu.Lock()
	defer d.taskGaugeMu.Unlock()

	if !d.taskGaugeActive || d.taskGaugeRegion == regionName {
		return
	}

	taskGauge.WithLabelValues(d.taskGaugeRegion, d.class).Dec()
	taskGauge.WithLabelValues(regionName, d.class).Inc()
	d.taskGaugeRegion = regionName
}

func (d *dialer) updateTask(t dt.ITask) error {
	// Check if the task has been stopped.
	select {
	case <-d.stopCh:
		l.Warnf("task %s closed", taskLogID(d.task))
		return fmt.Errorf("task exited")
	default:
	}

	if (t.Class() == dt.ClassNetPath || t.Class() == dt.ClassDNS) && strings.EqualFold(t.Status(), dt.StatusStop) {
		d.stop()
		return nil
	}

	if d.class == dt.ClassDNS {
		d.dnsLifecycleMu.Lock()
		defer d.dnsLifecycleMu.Unlock()
		select {
		case <-d.stopCh:
			return fmt.Errorf("task exited")
		default:
		}
	}

	// Keep only the latest pending update.
	select {
	case <-d.updateCh:
	default:
	}

	select {
	case <-d.stopCh:
		l.Warnf("task %s closed", taskLogID(d.task))
		return fmt.Errorf("task exited")
	case d.updateCh <- t:
		if d.class == dt.ClassDNS {
			d.dnsUpdatePending = true
			d.task.Stop()
		}
		return nil
	default:
		return fmt.Errorf("update channel busy")
	}
}

func (d *dialer) stop() {
	d.stopOnce.Do(func() {
		if d.class == dt.ClassDNS {
			d.dnsLifecycleMu.Lock()
			defer d.dnsLifecycleMu.Unlock()
		}
		close(d.stopCh)
		d.task.Stop()
	})
}

// exit stop the dialer.
func (d *dialer) exit() {
	d.stop()
}

// populateDFLabelTags populate df_label tags.
//
// label format: ["v1","k1:v2","v2"].
//
// or old version format: "v1,v2", which is deprecated.
func populateDFLabelTags(label string, tags map[string]string) {
	if tags == nil {
		return
	}

	// treat empty label as []
	if label == "" {
		tags[LabelDF] = "[]"
		return
	}

	isOldLabel := true
	labels := []string{}

	if strings.HasPrefix(label, "[") && strings.HasSuffix(label, "]") {
		isOldLabel = false
	}

	if isOldLabel {
		labels = strings.Split(label, ",")
		if jsonLabel, err := json.Marshal(labels); err != nil {
			l.Warnf("failed to marshal label %s to json: %s", label, err.Error())
		} else {
			label = string(jsonLabel)
		}
	} else if err := json.Unmarshal([]byte(label), &labels); err != nil {
		l.Warnf("failed to unmarshal label %s to json: %s", label, err.Error())
	}

	tags[LabelDF] = label

	for _, l := range labels {
		ls := strings.SplitN(l, ":", 2)
		if len(ls) == 2 {
			k := strings.TrimSpace(ls[0])
			v := strings.TrimSpace(ls[1])
			if k == "" || k == LabelDF || v == "" {
				continue
			}

			tags[k] = v
		}
	}
}

func newDialer(t dt.ITask, ipt *Input) *dialer {
	var info *inputs.MeasurementInfo
	switch t.Class() {
	case dt.ClassHTTP:
		info = (&httpMeasurement{}).Info()
	case dt.ClassTCP:
		info = (&tcpMeasurement{}).Info()
	case dt.ClassICMP:
		info = (&icmpMeasurement{}).Info()
	case dt.ClassWebsocket:
		info = (&websocketMeasurement{}).Info()
	case dt.ClassGRPC:
		info = (&grpcMeasurement{}).Info()
	case dt.ClassSSL:
		info = (&sslMeasurement{}).Info()
	case dt.ClassHeadless:
		info = (&browserMeasurement{}).Info()
	case dt.ClassDNS:
		info = (&dnsMeasurement{}).Info()
	case dt.ClassNetPath:
		info = (&netPathMeasurement{}).Info()
	}

	tags := ipt.regionTagsSnapshot()

	dfTags := make(map[string]string)
	populateDFLabelTags(t.GetDFLabel(), dfTags)

	d := &dialer{
		task:                 t,
		externalID:           t.GetExternalID(),
		updateCh:             make(chan dt.ITask, 1),
		initTime:             time.Now(),
		tags:                 tags,
		dfTags:               dfTags,
		measurementInfo:      info,
		class:                t.Class(),
		taskExecTimeInterval: ipt.taskExecTimeInterval,
		ipt:                  ipt,
		done:                 ipt.stopWaitChan(),
		stopCh:               make(chan interface{}),
	}
	d.setWorkspaceLanguage(t.GetWorkspaceLanguage())
	d.bindNetPathExecutor(t)

	return d
}

func (d *dialer) bindNetPathExecutor(t dt.ITask) {
	task, ok := t.(*dt.NetPathTask)
	if !ok || d.ipt == nil {
		return
	}
	task.SetExecutor(newNetPathExecutor(task, d.ipt.stopWaitChan(), d.stopCh).
		withResolvedIPValidator(d.ipt.netPathResolvedIPValidator()))
}

func (d *dialer) getSendFailCount() int {
	if d.category != "" {
		return dialWorker.getFailCount(d.category)
	}
	return 0
}

func taskLogID(task dt.ITask) string {
	if task == nil {
		return ""
	}
	if task.Class() == dt.ClassNetPath || task.Class() == dt.ClassDNS {
		return task.GetExternalID()
	}
	return task.ID()
}

// logSafeValue returns a representation of the dialer that is safe to write
// to logs. Dumping the full dialer struct would include DNS or NETPATH secrets,
// such as the access key, post_url token, and secure config vars.
func (d *dialer) logSafeValue() interface{} {
	if d.class == dt.ClassNetPath || d.class == dt.ClassDNS {
		return fmt.Sprintf("%s task %s", d.class, taskLogID(d.task))
	}
	return d
}

func (d *dialer) isCronTask() bool {
	if d.task == nil {
		return false
	}
	return d.task.GetScheduleType() == scheduleTypeCrontab
}

func (d *dialer) run() error {
	_, vars := d.ipt.variables.getVariables(d.task.GetGlobalVars())
	if err := d.task.RenderTemplateAndInit(vars); err != nil {
		return fmt.Errorf("task render template error: %w", err)
	}

	// Determine schedule type and initialize accordingly
	scheduleType := d.task.GetScheduleType()

	var (
		taskInterval time.Duration
		err          error
		failCount    int
		tickerChan   <-chan time.Time
		variablePos  int64
		taskVars     map[string]dt.Variable
		now          time.Time
	)

	if scheduleType == scheduleTypeCrontab {
		crontab := d.task.GetCrontab()
		if crontab == "" {
			return fmt.Errorf("crontab expression is required when schedule_type is crontab")
		}

		if err := d.resetCron(crontab); err != nil {
			return fmt.Errorf("setup crontab error: %w", err)
		}
		defer func() {
			if d.cronTicker != nil {
				d.cronTicker.Stop()
			}
		}()

		l.Debugf("dialer: %+#v, using crontab schedule: %s", d.logSafeValue(), crontab)
	} else {
		taskInterval, err = time.ParseDuration(d.task.GetFrequency())
		if err != nil {
			return fmt.Errorf("invalid task frequency(%s): %w", d.task.GetFrequency(), err)
		}

		if err = d.resetTicker(d.task.GetFrequency()); err != nil {
			return fmt.Errorf("get ticker error: %w", err)
		}
		defer d.ticker.Stop()

		l.Debugf("dialer: %+#v, using frequency schedule: %s", d.logSafeValue(), d.task.GetFrequency())
	}

	d.activateTaskGauge()
	defer d.deactivateTaskGauge()

	if err := d.checkPostURLToken(); err != nil {
		return err
	}

	if err := d.checkInternalNetwork(); err != nil {
		return err
	}

	isSleep := false
	// init sleep timer
	sleepTimer := time.NewTimer(0)
	sleepTimer.Stop()
	defer sleepTimer.Stop()

	isFirstRun := true
	for {
		// get ticker channel
		tickerChan = d.getTickerChan()
		if tickerChan == nil {
			return fmt.Errorf("dial testing %s get ticker chan error", taskLogID(d.task))
		}

		// cron task, wait until the time is up
		if d.isCronTask() && isFirstRun {
			goto wait
		}

		failCount = d.getSendFailCount()
		taskDatawaySendFailedGauge.WithLabelValues(d.regionName(), d.class).Set(float64(failCount))

		// exceed max send fail count, sleep for MaxSendFailSleepTime
		if failCount > MaxSendFailCount {
			if isSleep {
				goto wait
			}
			isSleep = true
			sleepTimer.Reset(d.ipt.MaxSendFailSleepTime.Duration)
			taskInvalidCounter.WithLabelValues(d.regionName(), d.class, "exceed_max_failure_count").Inc()
			l.Warnf("dial testing %s send data failed %d times", taskLogID(d.task), failCount)
		}

		l.Debugf(`dialer run %+#v, fail count: %d`, d.logSafeValue(), failCount)
		d.testCnt++

		now = ntp.Now()
		if !d.isCronTask() && !d.dialingTime.IsZero() {
			lastDialingDuration := now.Sub(d.dialingTime)
			interval := lastDialingDuration - taskInterval
			if interval > d.taskExecTimeInterval {
				taskExecTimeIntervalSummary.WithLabelValues(d.regionName(), d.class).Observe(float64(interval) / float64(time.Second))
			}
		}
		d.dialingTime = now

		// run task
		// variable task and variable pos changed
		variablePos, taskVars = d.ipt.variables.getVariables(d.task.GetGlobalVars())
		if variablePos > d.variablePos {
			if err := d.task.RenderTemplateAndInit(taskVars); err != nil {
				l.Warnf("task reset and run error: %s", taskErrorForLog(d.task, err))
			} else {
				d.variablePos = variablePos
			}
		}

		if err := d.runTask(); errors.Is(err, errTaskRunSkipped) {
			goto wait
		} else if err != nil {
			l.Warnf("task run error: %s", taskErrorForLog(d.task, err))
			goto wait
		}

		// update global variables
		if d.ipt.isServerMode {
			vars := d.ipt.variables.getVariablesByTask(d.task)

			for _, v := range vars {
				if value, err := d.task.GetVariableValue(v); err != nil {
					l.Warnf("get variable value failed: %s", err.Error())
					d.ipt.variables.updateVariableValue(v, value, 1)
				} else {
					l.Debugf("set variable %s value: %s", v.Name, value)
					d.ipt.variables.updateVariableValue(v, value, 0)
				}
			}
		}

		taskRunCostSummary.WithLabelValues(d.regionName(), d.class).Observe(float64(time.Since(d.dialingTime)) / float64(time.Second))
		// dialtesting start
		if err := d.feedIO(); err != nil {
			l.Warnf("io feed failed, %s", taskErrorForLog(d.task, err))
		}

	wait:
		select {
		case <-datakit.Exit.Wait():
			l.Infof("dial testing %s exit", taskLogID(d.task))
			return nil

		case <-d.done:
			l.Infof("dial testing %s exit", taskLogID(d.task))
			return nil

		case <-tickerChan:

		case <-d.stopCh:
			l.Infof("stop dial testing %s, exit", taskLogID(d.task))
			return nil
		case <-sleepTimer.C:
			isSleep = false
			sleepTimer.Stop()
			goto wait
		case t := <-d.updateCh:
			if err := d.doUpdateTask(t); err != nil {
				if errors.Is(err, errNetPathPlatformUpdate) {
					l.Errorf("update task %s failed: %s, keeping current task",
						taskLogID(d.task), taskErrorForLog(t, err))
					goto wait
				}
				d.stop()
				l.Errorf("update task %s failed: %s, stopped",
					taskLogID(d.task), taskErrorForLog(t, err))
				return nil
			}

			if strings.ToLower(d.task.Status()) == dt.StatusStop {
				d.stop()
				l.Infof("task %s stopped", taskLogID(d.task))
				return nil
			}
			d.refreshTaskGaugeRegion()

			d.dfTags = make(map[string]string)
			// update df_label
			populateDFLabelTags(t.GetDFLabel(), d.dfTags)

			if err := d.checkInternalNetwork(); err != nil {
				return err
			}
		}
		isFirstRun = false
	}
}

func (d *dialer) checkPostURLToken() error {
	parts, err := url.Parse(d.task.PostURLStr())
	if err != nil {
		taskInvalidCounter.WithLabelValues(d.regionName(), d.class, "invalid_post_url").Inc()
		return fmt.Errorf("invalid post url")
	}

	params := parts.Query()
	tokens, ok := params["token"]
	if !ok || len(tokens) == 0 {
		taskInvalidCounter.WithLabelValues(d.regionName(), d.class, "token_empty").Inc()
		return fmt.Errorf("token is required")
	}

	if isValid, err := dialWorker.sender.checkToken(tokens[0], parts.Scheme, parts.Host); err != nil {
		l.Warnf("check token error: %s", taskErrorForLog(d.task, err))
	} else if !isValid {
		taskInvalidCounter.WithLabelValues(d.regionName(), d.class, "invalid_token").Inc()
		return fmt.Errorf("invalid token")
	}

	return nil
}

func (d *dialer) runTask() error {
	if d.class == dt.ClassDNS {
		d.dnsLifecycleMu.Lock()
		if d.dnsRunInvalidated() {
			d.dnsLifecycleMu.Unlock()
			return errTaskRunSkipped
		}
		task := d.task
		d.dnsLifecycleMu.Unlock()

		// Manual runs are not in curTasks, so cancellation must follow the
		// collector and process signals directly for the duration of every run.
		runDone, watcherDone := make(chan struct{}), make(chan struct{})
		exit := datakit.Exit.Wait()
		go func() {
			defer close(watcherDone)
			select {
			case <-d.done:
				task.Stop()
			case <-exit:
				task.Stop()
			case <-runDone:
			}
		}()
		defer func() { close(runDone); <-watcherDone }()

		err := task.Run()
		d.dnsLifecycleMu.Lock()
		defer d.dnsLifecycleMu.Unlock()
		if d.dnsRunInvalidated() {
			return errTaskRunSkipped
		}
		return err
	}

	sem := d.taskConcurrencySem()
	if sem == nil && d.task.Class() != dt.ClassHeadless {
		return d.task.Run()
	}
	if sem != nil {
		select {
		case sem <- struct{}{}:
			defer func() {
				<-sem
			}()
		case <-datakit.Exit.Wait():
			return errTaskRunSkipped
		case <-d.done:
			return errTaskRunSkipped
		case <-d.stopCh:
			return errTaskRunSkipped
		}
	}

	// A free slot and a stop signal can both be ready. Recheck before Run,
	// including when browser concurrency limiting is disabled.
	select {
	case <-datakit.Exit.Wait():
		return errTaskRunSkipped
	case <-d.done:
		return errTaskRunSkipped
	case <-d.stopCh:
		return errTaskRunSkipped
	default:
	}
	if sem != nil && d.task.Class() == dt.ClassNetPath {
		netPathProbesInFlight.Add(1)
		defer netPathProbesInFlight.Add(-1)
	}
	return d.task.Run()
}

// dnsRunInvalidated must be called while holding dnsLifecycleMu.
func (d *dialer) dnsRunInvalidated() bool {
	if d.dnsUpdatePending {
		return true
	}
	select {
	case <-d.stopCh:
		return true
	case <-d.done:
		return true
	case <-datakit.Exit.Wait():
		return true
	default:
		return false
	}
}

// taskConcurrencySem returns the per-class concurrency limiter channel, if
// any. Browser tasks are capped by browser.max_concurrency; NETPATH probes
// are capped by defaultNetPathMaxConcurrency to bound traceroute/E2E
// overhead on the host. Waiting on the semaphore is cancellable via the
// exit/stop signals.
func (d *dialer) taskConcurrencySem() chan struct{} {
	if d.ipt == nil {
		return nil
	}
	switch d.task.Class() {
	case dt.ClassHeadless:
		return d.ipt.browserConcurrency
	case dt.ClassNetPath:
		return d.ipt.netPathConcurrency
	default:
		return nil
	}
}

// checkInternalNetwork check whether the host is allowed to be tested.
func (d *dialer) checkInternalNetwork() error {
	if task, ok := d.task.(*dt.DNSTask); ok {
		task.SetResolvedIPValidator(d.ipt.dnsResolvedIPValidator())
		return nil
	}
	d.task.SetBeforeRun(func(t *dt.Task) error {
		if t == nil {
			return nil
		}

		hostNames, err := t.GetHostName()
		if err != nil {
			l.Warnf("get host name error: %s", err.Error())
			return fmt.Errorf("get host name error: %w", err)
		}

		if len(hostNames) > 0 && d.ipt.DisableInternalNetworkTask {
			hostName := hostNames[0]
			if isInternal, err := httpapi.IsInternalHost(hostName, d.ipt.DisabledInternalNetworkCIDRList); err != nil {
				l.Errorf("dest host is not valid: %s", err.Error())
				return fmt.Errorf("dest host is not valid: %w", err)
			} else if isInternal {
				return fmt.Errorf("dest host [%s] is not allowed to be tested", hostName)
			}
		}

		return nil
	})

	return nil
}

func (d *dialer) feedIO() error {
	if d.class == dt.ClassDNS {
		d.dnsLifecycleMu.Lock()
		defer d.dnsLifecycleMu.Unlock()
		if d.dnsRunInvalidated() {
			return nil
		}
	}

	u, err := url.Parse(d.task.PostURLStr())
	if err != nil {
		l.Warn("get invalid url, ignored")
		return err
	}
	u.Path = path.Join(u.Path, datakit.Logging) // `/v1/write/logging`
	urlStr := u.String()

	switch d.task.Class() {
	case dt.ClassHTTP, dt.ClassTCP, dt.ClassICMP, dt.ClassWebsocket, dt.ClassMulti, dt.ClassGRPC, dt.ClassSSL, dt.ClassHeadless,
		dt.ClassNetPath, dt.ClassDNS:
		d.category = urlStr
		d.pointsFeed(urlStr)
	default:
		// TODO other class
	}

	return nil
}

func (d *dialer) doUpdateTask(t dt.ITask) error {
	if d.class == dt.ClassDNS {
		d.dnsLifecycleMu.Lock()
		defer d.dnsLifecycleMu.Unlock()
		select {
		case <-d.stopCh:
			return errTaskRunSkipped
		default:
		}
	}

	_, vars := d.ipt.variables.getVariables(d.task.GetGlobalVars())
	if err := t.RenderTemplateAndInit(vars); err != nil {
		return fmt.Errorf("render template and init error: %w", err)
	}
	if task, ok := t.(*dt.NetPathTask); ok && !strings.EqualFold(t.Status(), dt.StatusStop) {
		if err := netPathPlatformCheck(task.Protocol); err != nil {
			return fmt.Errorf("%w: %v", errNetPathPlatformUpdate, err)
		}
	}

	scheduleType := t.GetScheduleType()

	if scheduleType == scheduleTypeCrontab {
		// Update crontab schedule
		newCrontab := t.GetCrontab()
		if newCrontab == "" {
			return fmt.Errorf("crontab expression is required when schedule_type is crontab")
		}

		// Stop existing ticker if switching from frequency
		if d.ticker != nil {
			d.ticker.Stop()
			d.ticker = nil
		}

		if d.task.GetCrontab() != newCrontab || d.task.GetScheduleType() != t.GetScheduleType() {
			if err := d.resetCron(newCrontab); err != nil {
				return fmt.Errorf("reset crontab error: %w", err)
			}
		}
	} else {
		// Update frequency schedule
		// Stop existing cron ticker if switching from crontab
		if d.cronTicker != nil {
			d.cronTicker.Stop()
			d.cronTicker = nil
		}

		if d.task.GetFrequency() != t.GetFrequency() || d.task.GetScheduleType() != t.GetScheduleType() {
			if err := d.resetTicker(t.GetFrequency()); err != nil {
				return fmt.Errorf("reset ticker error: %w", err)
			}
		}
	}

	d.bindNetPathExecutor(t)
	d.task = t
	if d.class == dt.ClassDNS {
		// Another update may have arrived after the scheduler dequeued t.
		d.dnsUpdatePending = len(d.updateCh) > 0
	}
	d.setWorkspaceLanguage(t.GetWorkspaceLanguage())
	return nil
}

func (d *dialer) resetTicker(frequency string) error {
	du, err := time.ParseDuration(frequency)
	if err != nil {
		return err
	}

	if d.ticker != nil {
		d.ticker.Stop()
	}

	d.ticker = time.NewTicker(du)

	return nil
}

func (d *dialer) getTickerChan() <-chan time.Time {
	if d.isCronTask() {
		if d.cronTicker != nil {
			return d.cronTicker.C
		}
	} else {
		if d.ticker != nil {
			return d.ticker.C
		}
	}
	return nil
}

// resetCron resets the cron scheduler with new crontab expression.
func (d *dialer) resetCron(crontab string) error {
	// Stop existing cron ticker
	if d.cronTicker != nil {
		d.cronTicker.Stop()
		d.cronTicker = nil
	}

	if crontab == "" {
		return fmt.Errorf("crontab expression is empty")
	}

	// Create new cron ticker
	ct, err := newCronTicker(crontab)
	if err != nil {
		return fmt.Errorf("invalid crontab expression %s: %w", crontab, err)
	}

	d.cronTicker = ct
	return nil
}

// cronTicker wraps cron.Cron to provide Ticker-like interface.
type cronTicker struct {
	cron    *cron.Cron
	entryID cron.EntryID
	C       <-chan time.Time
	stop    chan struct{}
	channel chan time.Time
	mu      sync.Mutex
	stopped bool
}

// newCronTicker creates a new cron ticker.
func newCronTicker(crontab string) (*cronTicker, error) {
	ct := &cronTicker{
		stop:    make(chan struct{}),
		channel: make(chan time.Time, 1),
	}
	ct.C = ct.channel

	c := cron.New()

	entryID, err := c.AddFunc(crontab, func() {
		select {
		case ct.channel <- time.Now():
		case <-ct.stop:
			return
		default:
			// channel is full, skip this tick
		}
	})
	if err != nil {
		return nil, err
	}

	ct.cron = c
	ct.entryID = entryID
	c.Start()

	return ct, nil
}

// Stop stops the cron ticker.
func (ct *cronTicker) Stop() {
	ct.mu.Lock()
	defer ct.mu.Unlock()

	if ct.stopped {
		return
	}
	ct.stopped = true
	close(ct.stop)

	if ct.cron != nil {
		ct.cron.Remove(ct.entryID)
		ct.cron.Stop()
	}
}

// Reset resets the cron ticker with new crontab expression.
func (ct *cronTicker) Reset(crontab string) error {
	// Stop current cron
	if ct.cron != nil {
		ct.cron.Remove(ct.entryID)
		ct.cron.Stop()
	}

	// Create new cron instance
	ct.cron = cron.New()

	// Add new cron job
	entryID, err := ct.cron.AddFunc(crontab, func() {
		select {
		case ct.channel <- time.Now():
		case <-ct.stop:
			return
		default:
			// channel is full, skip this tick
		}
	})
	if err != nil {
		return err
	}

	ct.entryID = entryID
	ct.cron.Start()

	return nil
}
