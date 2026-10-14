// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package snmp

import (
	"errors"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/snmp/snmputil"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/testutils"
)

type reachabilitySession struct {
	snmputil.Session
	connectErr, probeErr, fetchErr error
	probes, fetches                int
}

func (s *reachabilitySession) Connect() error { return s.connectErr }

func (s *reachabilitySession) GetNext(oids []string) (*gosnmp.SnmpPacket, error) {
	s.probes++
	if s.probeErr != nil {
		return nil, s.probeErr
	}
	return s.Session.GetNext(oids)
}

func (s *reachabilitySession) Get(oids []string) (*gosnmp.SnmpPacket, error) {
	s.fetches++
	if s.fetchErr != nil {
		return nil, s.fetchErr
	}
	return s.Session.Get(oids)
}

func TestDeviceReachableCollection(t *testing.T) {
	for _, mode := range []string{"builtin", "user", "user without class"} {
		t.Run(mode, func(t *testing.T) {
			fake := snmputil.CreateFakeSession()
			fake.SetTime("1.3.6.1.2.1.1.3.0", 100)
			session := &reachabilitySession{Session: fake}
			feeder := dkio.NewMockedFeeder()
			ipt := &Input{
				feeder: feeder, Tagger: testutils.NewTaggerHost(), ptsTime: time.Now(),
				OIDBatchSize: 5, BulkMaxRepetitions: 10,
				Metrics:    []snmputil.MetricsConfig{snmputil.UptimeMetricConfig},
				Tags:       map[string]string{"team": "network", "secret": "hidden", "ip": "wrong", deviceNamespaceTagKey: "wrong"},
				TagsIgnore: []string{"secret"},
			}
			ipt.OidConfig.AddScalarOids([]string{"1.3.6.1.2.1.1.3.0"})
			device := NewDeviceInfo(ipt, "192.0.2.1", "prod", "192.0.2.0/24", session)
			wantName := "snmp_metric"
			if mode != "builtin" {
				ipt.UserProfileStore = snmputil.NewUserProfileStore()
				device.UserProfileDefinition = snmputil.NewUserProfileDefinition()
				device.UserProfileDefinition.Items = []*snmputil.Item{{SnmpOID: "1.3.6.1.2.1.1.3.0", Key: "uptime"}}
				wantName = "snmp_unknown"
				if mode == "user" {
					device.UserProfileDefinition.Class = "router"
					wantName = "snmp_router"
				}
			}
			for _, state := range []string{"reachable", "connect failure", "probe failure", "fetch failure", "profile failure", "recovered"} {
				if state == "profile failure" && mode != "builtin" {
					continue
				}
				t.Run(state, func(t *testing.T) {
					session.connectErr, session.probeErr, session.fetchErr = nil, nil, nil
					session.probes, session.fetches = 0, 0
					device.AutodetectProfile = state == "profile failure"
					want, wantProbes := float64(1), 1
					switch state {
					case "connect failure":
						session.connectErr = errors.New("connect failed")
						want = 0
						wantProbes = 0
					case "probe failure":
						session.probeErr = errors.New("timeout")
						want = 0
					case "fetch failure":
						session.fetchErr = errors.New("OID collection failed")
					}
					if mode == "builtin" {
						ipt.doCollectMetrics(device.IP, device)
					} else {
						ipt.doCollectUserMetrics(device.IP, device)
					}
					pts, err := feeder.AnyPoints(time.Second)
					require.NoError(t, err)
					found := 0
					for _, pt := range pts {
						assert.Nil(t, pt.Get("ping_reachable"), "Ping is disabled")
						assert.Nil(t, pt.Get("device_unreachable"))
						if pt.Get("device_reachable") == nil {
							continue
						}
						found++
						assert.Equal(t, want, pt.Get("device_reachable"))
						assert.Equal(t, wantName, pt.Name())
						assert.Equal(t, device.IP, pt.GetTag("host"))
						assert.Equal(t, device.IP, pt.GetTag("ip"))
						assert.Equal(t, "prod", pt.GetTag(deviceNamespaceTagKey))
						assert.Equal(t, device.Subnet, pt.GetTag(subnetTagKey))
						assert.Equal(t, "network", pt.GetTag("team"))
						assert.Empty(t, pt.GetTag("secret"))
						if mode == "builtin" {
							assert.Equal(t, ipt.ptsTime.UnixNano(), pt.Time().UnixNano())
						}
					}
					assert.Equal(t, 1, found)
					assert.Equal(t, wantProbes, session.probes, "must reuse the existing probe")
					if state == "fetch failure" {
						assert.Positive(t, session.fetches)
					}
				})
			}
		})
	}
}
