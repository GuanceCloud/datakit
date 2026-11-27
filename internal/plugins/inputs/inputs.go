// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

// Package inputs manage all input's interfaces.
package inputs

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"net"
	"net/url"
	"os"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/GuanceCloud/cliutils/logger"

	"github.com/GuanceCloud/cliutils/system/rtpanic"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/goroutine"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/metrics"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/ntp"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/tailer"
)

type ConfigInfoItem struct {
	Inputs  map[string]*Config `json:"inputs"`
	DataKit *Config            `json:"datakit"`
}

var (
	AllInputs      = map[string]Creator{}
	AllInputsInfo  = map[string][]*InputInfo{}
	ConfigInfo     = ConfigInfoItem{Inputs: map[string]*Config{}}
	ConfigFileHash = map[string]struct{}{}
	panicInputs    = map[string]int{}
	mtx            = sync.RWMutex{}
	l              = logger.DefaultSLogger("inputs")
)

func PrepareElectionInputs() []ElectionInput {
	mtx.Lock()
	defer mtx.Unlock()
	envs := sync.OnceValue(getEnvs)
	var res []ElectionInput
	for k, arr := range AllInputsInfo {
		for _, x := range arr {
			if y, ok := x.Input.(ElectionInput); ok {
				x.applyEnv(envs)
				if !y.ElectionEnabled() {
					l.Infof("skip election disabled input: %s", k)
					continue
				}
				l.Infof("find election inputs %s", k)
				res = append(res, y)
			}
		}
	}

	return res
}

type ConfigPathStat struct {
	Loaded  int8   `json:"loaded"` // 0: 启动失败 1: 启动成功 2: 修改未加载
	Path    string `json:"path"`
	Missing bool   `json:"missing,omitempty"`
}

// GetConfigInfo separates missing disk files from the retained runtime state.
func GetConfigInfo() ConfigInfoItem {
	clone := func(source *Config) *Config {
		if source == nil {
			return nil
		}
		result := *source
		result.ConfigPaths = make([]*ConfigPathStat, 0, len(source.ConfigPaths))
		for _, path := range source.ConfigPaths {
			if path != nil {
				copyPath := *path
				result.ConfigPaths = append(result.ConfigPaths, &copyPath)
			}
		}
		return &result
	}
	mtx.RLock()
	result := ConfigInfoItem{Inputs: make(map[string]*Config, len(ConfigInfo.Inputs)), DataKit: clone(ConfigInfo.DataKit)}
	for name, config := range ConfigInfo.Inputs {
		result.Inputs[name] = clone(config)
	}
	mtx.RUnlock()
	check := func(config *Config) {
		if config == nil {
			return
		}
		for _, path := range config.ConfigPaths {
			_, err := os.Stat(path.Path)
			path.Missing = os.IsNotExist(err)
		}
	}
	check(result.DataKit)
	for _, config := range result.Inputs {
		check(config)
	}
	return result
}

type Config struct {
	ConfigPaths  []*ConfigPathStat `json:"config_paths"`
	SampleConfig string            `json:"sample_config"`
	Catalog      string            `json:"catalog"`
	ConfigDir    string            `json:"config_dir"`
}
type Input interface {
	Catalog() string
	Run()
	SampleConfig() string
}

type HTTPInput interface {
	RegHTTPHandler()
}

// HTTPInputKVRebuild marks an HTTP input whose route must be applied to a new
// Gin router when it is added by a KV reload. Most HTTP inputs retain the
// existing reload behavior; implementations opt in explicitly.
type HTTPInputKVRebuild interface {
	HTTPInput
	RebuildHTTPServerOnKVReload()
}

type DebugInput interface {
	DebugRun()
}

// Dashboard used to export inputs dashboard JSON.
type Dashboard interface {
	Dashboard(lang I18n) map[string]string
}

// Monitor used to export inputs monitor JSON.
type Monitor interface {
	Monitor(lang I18n) map[string]string
}

type Singleton interface {
	Singleton()
}

type PipelineInput interface {
	PipelineConfig() map[string]string
	RunPipeline()
	GetPipeline() []tailer.Option
}

type OptionalInput interface {
	SetTags(map[string]string)
}

type XLog struct {
	Files    []string `toml:"files"`
	Pipeline string   `toml:"pipeline"`
	Source   string   `toml:"source"`
	Service  string   `toml:"service"`
}

// InputV2 new input interface got extra interfaces, for better documentation.
type InputV2 interface {
	Input
	SampleMeasurement() []Measurement
	AvailableArchs() []string
	Terminate()
}

type ElectionInput interface {
	Pause() error
	Resume() error
	ElectionEnabled() bool
}

type ReadEnv interface {
	ReadEnv(map[string]string)
}

type GetENVDoc interface {
	GetENVDoc() []*ENVInfo
}

type LogExampler interface {
	LogExamples() map[string]map[string]string
}

type Creator func() Input

func Add(name string, creator Creator) {
	if _, ok := AllInputs[name]; ok {
		l.Fatalf("inputs %s exist(from datakit)", name)
	}

	AllInputs[name] = creator

	AddConfigInfoPath(name, "", 0)
}

type InputInfo struct {
	Name         string
	Input        Input
	ParsedConfig string
	ConfKey      string // refer to kv config key
	envOnce      sync.Once
}

// Election registration and startup must use the same configuration. Some
// collectors append settings in ReadEnv, so apply it only once per instance.
func (ii *InputInfo) applyEnv(envs func() map[string]string) {
	if inp, ok := ii.Input.(ReadEnv); ok && datakit.Docker {
		ii.envOnce.Do(func() { inp.ReadEnv(envs()) })
	}
}

func (ii *InputInfo) Run() {
	if ii.Input == nil {
		return
	}

	switch ii.Input.(type) {
	case Input:
		ii.Input.Run()
	default:
		l.Errorf("invalid input type")
	}
}

func GetInput() ([]byte, error) {
	inputs := make(map[string][]Input)

	mtx.Lock()
	defer mtx.Unlock()

	for name, info := range AllInputsInfo {
		for _, ii := range info {
			inputs[name] = append(inputs[name], ii.Input)
		}
	}

	b, err := json.Marshal(inputs)
	if err != nil {
		l.Errorf("marshal error:%s", err)
		return nil, err
	}
	return b, nil
}

// AddConfigInfoPath add or update input info.
//
//	if fp is empty, add new config when inputName not exist, or set ConfigPaths empty when exist.
func AddConfigInfoPath(inputName string, fp string, loaded int8) {
	mtx.Lock()
	defer mtx.Unlock()
	inputsConfig := ConfigInfo.Inputs
	if c, ok := inputsConfig[inputName]; ok {
		if len(fp) == 0 {
			c.ConfigPaths = []*ConfigPathStat{} // set empty for reload datakit
			return
		}
		for _, p := range c.ConfigPaths {
			if p.Path == fp {
				p.Loaded = loaded
				return
			}
		}
		c.ConfigPaths = append(c.ConfigPaths, &ConfigPathStat{Loaded: loaded, Path: fp})
	} else {
		creator, ok := AllInputs[inputName]
		if ok {
			config := &Config{
				ConfigPaths:  []*ConfigPathStat{},
				SampleConfig: creator().SampleConfig(),
				Catalog:      creator().Catalog(),
				ConfigDir:    datakit.ConfdDir,
			}
			if len(fp) > 0 {
				config.ConfigPaths = append(config.ConfigPaths, &ConfigPathStat{Loaded: loaded, Path: fp})
			}
			inputsConfig[inputName] = config
		}
	}
}

func UpdateDatakitConfigInfo(loaded int8) {
	mtx.Lock()
	defer mtx.Unlock()
	if ConfigInfo.DataKit != nil && len(ConfigInfo.DataKit.ConfigPaths) == 1 {
		ConfigInfo.DataKit.ConfigPaths[0].Loaded = loaded
	}
}

func SetDatakitConfig() {
	mtx.Lock()
	defer mtx.Unlock()
	if ConfigInfo.DataKit == nil {
		ConfigInfo.DataKit = &Config{
			ConfigPaths:  []*ConfigPathStat{{Loaded: 1, Path: datakit.MainConfPath}},
			ConfigDir:    datakit.ConfdDir,
			SampleConfig: datakit.MainConfSample(datakit.BrandDomain),
		}
	}
}

// DeleteConfigInfoPath remove fp from config paths of selected input.
func DeleteConfigInfoPath(inputName, fp string) {
	mtx.Lock()
	defer mtx.Unlock()
	if i, ok := ConfigInfo.Inputs[inputName]; ok {
		for j, f := range i.ConfigPaths {
			if f.Path == fp {
				i.ConfigPaths = append(i.ConfigPaths[:j], i.ConfigPaths[j+1:]...)
			}
		}
	}
}

func AddInput(name string, input *InputInfo) {
	mtx.Lock()
	defer mtx.Unlock()

	if input != nil {
		// 单例采集器只添加一次
		if _, ok := input.Input.(Singleton); ok {
			if len(AllInputsInfo[name]) > 0 {
				return
			}
		}
	}

	AllInputsInfo[name] = append(AllInputsInfo[name], input)

	l.Infof("add input %q, total %d", name, len(AllInputsInfo[name]))
}

func RemoveInput(name string, input Input) {
	mtx.Lock()
	defer mtx.Unlock()

	oldList, ok := AllInputsInfo[name]
	if !ok {
		return
	}

	newList := []*InputInfo{}

	for _, ii := range oldList {
		if !reflect.DeepEqual(input, ii.Input) {
			newList = append(newList, ii)
		}
	}

	AllInputsInfo[name] = newList

	l.Debugf("remove input %s, current total %d", name, len(AllInputsInfo[name]))
}

func ResetInputs() {
	mtx.Lock()
	defer mtx.Unlock()
	AllInputsInfo = map[string][]*InputInfo{}

	// only reset input config path
	for _, v := range ConfigInfo.Inputs {
		v.ConfigPaths = v.ConfigPaths[0:0]
		v.ConfigDir = datakit.ConfdDir
	}

	ConfigFileHash = map[string]struct{}{}
}

func getEnvs() map[string]string {
	envs := map[string]string{}
	for _, v := range os.Environ() {
		arr := strings.SplitN(v, "=", 2)
		if len(arr) != 2 {
			continue
		}

		if strings.HasPrefix(arr[0], "ENV_") || strings.HasPrefix(arr[0], "DK_") {
			envs[arr[0]] = arr[1]
		}
	}

	return envs
}

func RunInputExtra() error {
	mtx.RLock()
	defer mtx.RUnlock()

	for name, arr := range AllInputsInfo {
		for _, ii := range arr {
			if ii.Input == nil {
				l.Debugf("skip non-datakit-input %s", name)
				continue
			}

			if inp, ok := ii.Input.(HTTPInput); ok {
				inp.RegHTTPHandler()
			}
		}
	}
	return nil
}

func StopInputs() error {
	mtx.RLock()
	defer mtx.RUnlock()

	for name, arr := range AllInputsInfo {
		for _, ii := range arr {
			if ii.Input == nil {
				l.Debugf("skip non-datakit-input %s", name)
				continue
			}

			if inp, ok := ii.Input.(InputV2); ok {
				inp.Terminate()
			}
		}
	}
	return nil
}

// IterateInputs iterate all inputs and call f(name, input).
func IterateInputs(f func(name string, i *InputInfo)) {
	mtx.Lock()
	defer mtx.Unlock()
	for name, arr := range AllInputsInfo {
		if len(arr) > 1 {
			if _, ok := arr[0].Input.(Singleton); ok {
				arr = arr[:1]
			}
		}
		for _, ii := range arr {
			if ii.Input == nil {
				l.Debugf("skip non-datakit-input %s", name)
				continue
			}
			if ii.Name == "" {
				ii.Name = name
			}
			f(name, ii)
		}
	}
}

func GetInputsByConfKey(confKey string) []*InputInfo {
	mtx.RLock()
	defer mtx.RUnlock()
	arr := []*InputInfo{}
	for _, v := range AllInputsInfo {
		for _, vv := range v {
			if vv.ConfKey == confKey {
				arr = append(arr, vv)
			}
		}
	}

	return arr
}

var MaxCrash = 6

func protectRunningInput(name string, ii *InputInfo) {
	var f rtpanic.RecoverCallback
	crashTime := []string{}

	f = func(trace []byte, err error) {
		defer rtpanic.Recover(f, nil)

		if trace != nil {
			l.Warnf("input %s panic err: %v", name, err)
			l.Warnf("input %s panic trace:\n%s", name, string(trace))

			inputsPanicVec.WithLabelValues(name).Inc()

			crashTime = append(crashTime, fmt.Sprintf("%v", time.Now()))
			addPanic(name)

			metrics.FeedLastError("crach_"+name, string(trace))

			if len(crashTime) >= MaxCrash {
				l.Warnf("input %s crash %d times(at %+#v), exit now.",
					name, len(crashTime), strings.Join(crashTime, "\n"))

				metrics.FeedLastError("crash_"+name,
					fmt.Sprintf("input '%s' has exceeded the max crash times %v and it will be stopped.", name, MaxCrash))

				return
			}
		}

		select {
		case <-datakit.Exit.Wait(): // check if datakit exited now
			return
		default:
			ii.Input.Run()
		}
	}

	f(nil, nil)
}

func RunInput(name string, ii *InputInfo) {
	if ii == nil {
		l.Warnf("run input failed: nil input")
		return
	}
	g := goroutine.G("inputs")

	if ii.Input == nil {
		l.Debugf("skip non-datakit-input %s", name)
		return
	}

	ii.applyEnv(getEnvs)

	if inp, ok := ii.Input.(HTTPInput); ok {
		inp.RegHTTPHandler()
	}

	if inp, ok := ii.Input.(PipelineInput); ok {
		inp.RunPipeline()
	}

	func(name string, ii *InputInfo) {
		g.Go(func(ctx context.Context) error {
			// NOTE: 让每个采集器间歇运行，防止每个采集器扎堆启动，导致主机资源消耗出现规律性的峰值
			tick := time.NewTicker(time.Duration(rand.Int63n(int64(10 * time.Second)))) //nolint:gosec
			defer tick.Stop()
			select {
			case <-tick.C:
				l.Infof("starting input %s ...", name)

				protectRunningInput(name, ii)

				l.Infof("input %s exited, this maybe a input that only register a HTTP handle", name)
				return nil
			case <-datakit.Exit.Wait():
				l.Infof("start input %s interrupted", name)
			}
			return nil
		})
	}(name, ii)
}

func GetPanicCnt(name string) int {
	mtx.RLock()
	defer mtx.RUnlock()

	return panicInputs[name]
}

func addPanic(name string) {
	mtx.Lock()
	defer mtx.Unlock()

	panicInputs[name]++
}

func InputEnabled(name string) (n int) {
	mtx.RLock()
	defer mtx.RUnlock()
	arr, ok := AllInputsInfo[name]
	if !ok {
		return
	}

	n = len(arr)
	return
}

// MergeTags merge all optional tags from global tags/inputs config tags and host tags
// from remote URL.
func MergeTags(global, origin map[string]string, remote string) map[string]string {
	out := map[string]string{}

	for k, v := range origin {
		out[k] = v
	}

	host := remote
	if remote == "" {
		goto end
	}

	// if 'host' exist in origin tags, ignore 'host' tag within remote
	if _, ok := origin["host"]; ok {
		goto end
	}

	// try get 'host' tag from remote URL.
	if u, err := url.Parse(remote); err == nil && u.Host != "" { // like scheme://host:[port]/...
		host = u.Host
		if ip, _, err := net.SplitHostPort(u.Host); err == nil {
			host = ip
		}
	} else { // not URL, only IP:Port
		if ip, _, err := net.SplitHostPort(remote); err == nil {
			host = ip
		}
	}

	if host != "localhost" && !net.ParseIP(host).IsLoopback() {
		out["host"] = host
	}

end: // global tags(host/election tags) got the lowest priority.
	for k, v := range global {
		if _, ok := out[k]; !ok {
			out[k] = v
		}
	}

	return out
}

// MergeTagsWrapper wraps MergeTags function above with input's Tags.
func MergeTagsWrapper(origin, global, inputTags map[string]string, remote string) map[string]string {
	for k, v := range inputTags {
		if _, ok := origin[k]; !ok {
			origin[k] = v
		}
	}
	return MergeTags(global, origin, remote)
}

// AlignTime more simple version of align time.
func AlignTime(now, last time.Time, interval time.Duration) (next time.Time) {
	// now 是 ticker.C 返回的时间（time），但该时间是跟机器时间对齐的，此处跟 ntp 时间校准一下。
	ms := ntp.CalibrateTime(now).UnixMilli()
	next = last.Add(interval)
	if d := math.Abs(float64(ms - next.UnixMilli())); d > 0 && d/float64(interval.Milliseconds()) > 0.1 {
		next = time.Unix(0, ms*1e6)
	}
	return next
}

func Init() {
	l = logger.SLogger("inputs")
}
