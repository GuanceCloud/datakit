// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package snmp

import (
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/snmp/pinger"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/snmp/snmpmeasurement"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/snmp/snmputil"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/testutils"
)

type mockPinger struct {
	result *pinger.Result
	err    error
	hosts  []string
}

func (m *mockPinger) Ping(host string) (*pinger.Result, error) {
	m.hosts = append(m.hosts, host)
	return m.result, m.err
}

func TestPingConfig(t *testing.T) {
	var cfg struct {
		Inputs struct {
			SNMP []*Input `toml:"snmp"`
		} `toml:"inputs"`
	}
	_, err := toml.Decode(sampleCfg, &cfg)
	require.NoError(t, err)
	require.Len(t, cfg.Inputs.SNMP, 1)
	ipt := cfg.Inputs.SNMP[0]
	require.NoError(t, ipt.configurePing())
	assert.Nil(t, ipt.devicePinger)
	assert.Equal(t, PingConfig{}, ipt.PingConfig)
	assert.Equal(t, uint16(9162), ipt.Traps.Port) // Nested TOML must not absorb other settings.

	ipt.PingConfig = PingConfig{Enabled: true}
	require.NoError(t, ipt.configurePing())
	assert.NotNil(t, ipt.devicePinger)
	assert.Equal(t, DefaultPingCount, ipt.PingConfig.Count)
	assert.Equal(t, DefaultPingInterval, ipt.PingConfig.Interval)
	assert.Equal(t, DefaultPingTimeout, ipt.PingConfig.Timeout)
	for _, conf := range []string{
		"[ping]\nenabled=true\ncount=-1",
		"[ping]\nenabled=true\ninterval='-1ms'",
		"[ping]\nenabled=true\ntimeout='-1s'",
	} {
		ipt := &Input{}
		_, err := toml.Decode(conf, ipt)
		require.NoError(t, err)
		assert.Error(t, ipt.ValidateConfig())
	}
}

func TestCollectPingResults(t *testing.T) {
	for _, tc := range []struct {
		name      string
		result    *pinger.Result
		err       error
		reachable float64
		loss      interface{}
		rtt       interface{}
	}{
		{"reachable", &pinger.Result{CanConnect: true, AvgRtt: 250 * time.Microsecond}, nil, 1, float64(0), 0.25},
		{"partial loss", &pinger.Result{CanConnect: true, PacketLoss: 50, AvgRtt: 12 * time.Millisecond}, nil, 1, float64(50), float64(12)},
		{"all lost", &pinger.Result{PacketLoss: 100}, nil, 0, float64(100), nil},
		{"execution error", nil, errors.New("permission denied"), 0, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			probe := &mockPinger{result: tc.result, err: tc.err}
			ipt := &Input{devicePinger: probe, DeviceNamespace: "prod", Tags: map[string]string{"team": "net", "ip": "wrong", deviceNamespaceTagKey: "wrong"}}
			device := &deviceInfo{Namespace: "prod", ProfileTags: []string{"device_vendor:vendor"}}
			now := time.Now()
			pt := ipt.collectPing("192.0.2.1", device, now)
			require.NotNil(t, pt)
			assert.Equal(t, snmpmeasurement.SNMPMetricName, pt.Name())
			assert.Equal(t, tc.reachable, pt.Get("ping_reachable"))
			assert.Nil(t, pt.Get("ping_unreachable"))
			assert.Equal(t, tc.loss, pt.Get("ping_packet_loss"))
			assert.Equal(t, tc.rtt, pt.Get("ping_avg_rtt"))
			assert.Equal(t, "192.0.2.1", pt.GetTag("ip"))
			assert.Equal(t, "prod", pt.GetTag(deviceNamespaceTagKey))
			assert.Equal(t, "net", pt.GetTag("team"))
			assert.Empty(t, pt.GetTag("device_vendor"))
			assert.Equal(t, now.UnixNano(), pt.Time().UnixNano())
			assert.Equal(t, []string{"192.0.2.1"}, probe.hosts)
		})
	}
}

func TestPingMeasurementMatchesProfile(t *testing.T) {
	for _, tc := range []struct {
		name    string
		profile *snmputil.UserProfileDefinition
		want    string
	}{
		{name: "builtin", want: snmpmeasurement.SNMPMetricName},
		{name: "printer", profile: &snmputil.UserProfileDefinition{Class: "printer"}, want: "snmp_printer"},
		{name: "switch", profile: &snmputil.UserProfileDefinition{Class: "switch"}, want: "snmp_switch"},
		{name: "empty class", profile: &snmputil.UserProfileDefinition{}, want: "snmp_unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ipt := &Input{devicePinger: &mockPinger{result: &pinger.Result{CanConnect: true}}}
			device := &deviceInfo{UserProfileDefinition: tc.profile}
			pt := ipt.collectPing("192.0.2.1", device, time.Now())
			require.NotNil(t, pt)
			assert.Equal(t, tc.want, pt.Name())
		})
	}
}

func TestCollectPingFinishesQueuedCollection(t *testing.T) {
	ipt := &Input{}
	device := &deviceInfo{Subnet: "192.0.2.0/24"}
	assert.Nil(t, ipt.collectPing("192.0.2.1", device, time.Now()))
	probe := &mockPinger{result: &pinger.Result{CanConnect: true}}
	ipt.devicePinger = probe
	ipt.mDynamicDevices.Store("192.0.2.1", device)
	require.NotNil(t, ipt.collectPing("192.0.2.1", device, time.Now()))
	ipt.mDynamicDevices.Delete("192.0.2.1")
	// A queued metric collection still finishes its Ping after device removal.
	require.NotNil(t, ipt.collectPing("192.0.2.1", device, time.Now()))
	assert.Equal(t, []string{"192.0.2.1", "192.0.2.1"}, probe.hosts)
}

func TestPingUsesBasicDeviceTags(t *testing.T) {
	for _, userProfile := range []bool{false, true} {
		t.Run(map[bool]string{false: "builtin", true: "user profile"}[userProfile], func(t *testing.T) {
			ipt := &Input{
				Tags: map[string]string{"team": "net", "host": "wrong", "ip": "wrong", deviceNamespaceTagKey: "wrong"},
			}
			device := &deviceInfo{
				Namespace: "prod", Subnet: "192.0.2.0/24",
				ProfileTags: []string{"device_vendor:vendor", "device_hostname:router"},
			}
			if userProfile {
				device.UserProfileDefinition = snmputil.NewUserProfileDefinition()
				device.UserProfileDefinition.Name = "router"
				device.UserProfileDefinition.SysName = "router"
				device.UserProfileDefinition.SysObjectID = "1.3.6.1.4.1.9"
				device.UserProfileDefinition.DeviceType = "router"
				device.UserProfileDefinition.InputTags = map[string]string{"profile_tag": "value"}
			}
			want := map[string]string{
				"host": "192.0.2.1", "ip": "192.0.2.1", deviceNamespaceTagKey: "prod",
				subnetTagKey: "192.0.2.0/24", "team": "net",
			}
			assert.Equal(t, want, ipt.deviceMetricTags("192.0.2.1", device))
			assert.Equal(t, "wrong", ipt.Tags["host"])
		})
	}
}

func TestPingAppliesTagFilters(t *testing.T) {
	ipt := &Input{
		Tags:       map[string]string{"site": "hidden", "secret_team": "hidden", "name": "hidden", "team": "net"},
		TagsIgnore: []string{"site", "name"}, TagsIgnoreRule: []*regexp.Regexp{regexp.MustCompile("^secret_")},
		devicePinger: &mockPinger{result: &pinger.Result{CanConnect: true}},
	}
	pt := ipt.collectPing("192.0.2.1", &deviceInfo{Namespace: "prod"}, time.Now())
	require.NotNil(t, pt)
	for _, key := range []string{"site", "name", "secret_team"} {
		assert.Empty(t, pt.GetTag(key), key)
	}
	assert.Equal(t, "net", pt.GetTag("team"))
	assert.Equal(t, "192.0.2.1", pt.GetTag("ip"))
	assert.Equal(t, "prod", pt.GetTag(deviceNamespaceTagKey))
}

type failedPingSNMPSession struct{ snmputil.Session }

func (*failedPingSNMPSession) Connect() error { return errors.New("SNMP unavailable") }

func TestPingContinuesAfterSNMPFailure(t *testing.T) {
	for _, userProfile := range []bool{false, true} {
		t.Run(map[bool]string{false: "builtin", true: "user profile"}[userProfile], func(t *testing.T) {
			feeder := dkio.NewMockedFeeder()
			probe := &mockPinger{result: &pinger.Result{CanConnect: true, AvgRtt: time.Millisecond}}
			ipt := &Input{
				feeder: feeder, devicePinger: probe, ptsTime: time.Now(),
				Tagger: testutils.NewTaggerHost(), DeviceNamespace: "prod",
			}
			device := NewDeviceInfo(ipt, "192.0.2.1", "prod", "", &failedPingSNMPSession{})
			wantMeasurement := snmpmeasurement.SNMPMetricName
			if userProfile {
				ipt.UserProfileStore = snmputil.NewUserProfileStore()
				device.UserProfileDefinition = snmputil.NewUserProfileDefinition()
				device.UserProfileDefinition.Name = "router"
				device.UserProfileDefinition.Class = "router"
				wantMeasurement = "snmp_router"
				ipt.doCollectUserMetrics(device.IP, device)
			} else {
				ipt.doCollectMetrics(device.IP, device)
			}
			pts, err := feeder.AnyPoints(time.Second)
			require.NoError(t, err)
			require.Len(t, pts, 2)
			assert.Equal(t, float64(0), pts[0].Get("device_reachable"))
			assert.Equal(t, wantMeasurement, pts[0].Name())
			assert.Equal(t, float64(1), pts[1].Get("ping_reachable"))
			assert.Equal(t, "prod", pts[0].GetTag(deviceNamespaceTagKey))
			assert.Equal(t, device.IP, pts[0].GetTag("host"))
			assert.Equal(t, device.IP, pts[0].GetTag("ip"))
			assert.Empty(t, pts[0].GetTag("name"))
			assert.Len(t, probe.hosts, 1)
			// Object collection must not schedule an extra Ping round.
			if userProfile {
				ipt.doCollectUserObject(device.IP, device)
			} else {
				ipt.doCollectObject(device.IP, device)
			}
			assert.Len(t, probe.hosts, 1)
		})
	}
}

func TestObjectReusesLatestPing(t *testing.T) {
	for _, userProfile := range []bool{false, true} {
		t.Run(map[bool]string{false: "builtin", true: "user profile"}[userProfile], func(t *testing.T) {
			probe := &mockPinger{}
			session := snmputil.CreateFakeSession()
			session.SetTime("1.3.6.1.2.1.1.3.0", 100)
			ipt := &Input{
				devicePinger: probe, Tagger: testutils.NewTaggerHost(),
				OIDBatchSize: 5, BulkMaxRepetitions: 10,
				Metrics: []snmputil.MetricsConfig{snmputil.UptimeMetricConfig},
			}
			ipt.Metadata = snmputil.UpdateMetadataDefinitionWithLegacyFallback(nil)
			ipt.OidConfig.AddScalarOids(snmputil.ParseScalarOids(ipt.Metrics, nil, ipt.Metadata, true))
			ipt.OidConfig.AddColumnOids(snmputil.ParseColumnOids(ipt.Metrics, ipt.Metadata, true))
			device := NewDeviceInfo(ipt, "192.0.2.1", "prod", "", session)
			device.UserProfileDefinition = snmputil.NewUserProfileDefinition()
			device.UserProfileDefinition.Name = "router"
			objectPoint := func() *point.Point {
				var pts []*point.Point
				if userProfile {
					pts = device.getUserObjectPoint(nil, nil, device.IP, time.Now())
				} else {
					pts = ipt.CollectingMeasurements(device.IP, device, true)
				}
				require.Len(t, pts, 1)
				return pts[0]
			}

			assert.Nil(t, objectPoint().Get(pingReachableMetric))
			for _, tc := range []struct {
				name   string
				result *pinger.Result
				err    error
				want   float64
			}{
				{name: "reachable", result: &pinger.Result{CanConnect: true}, want: 1},
				{name: "no replies", result: &pinger.Result{PacketLoss: 100}},
				{name: "recovered", result: &pinger.Result{CanConnect: true}, want: 1},
				{name: "execution error", err: errors.New("permission denied")},
			} {
				t.Run(tc.name, func(t *testing.T) {
					probe.result, probe.err = tc.result, tc.err
					metric := ipt.collectPing(device.IP, device, time.Now())
					calls := len(probe.hosts)
					for range 2 {
						pt := objectPoint()
						assert.Equal(t, tc.want, pt.Get(pingReachableMetric))
						assert.Equal(t, metric.Get(pingReachableMetric), pt.Get(pingReachableMetric))
					}
					assert.Len(t, probe.hosts, calls)
				})
			}
			ipt.devicePinger = nil
			assert.Nil(t, objectPoint().Get(pingReachableMetric))
		})
	}
}
