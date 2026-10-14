// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package snmp

import (
	"fmt"
	"runtime"
	"time"

	"github.com/GuanceCloud/cliutils/point"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/snmp/pinger"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/snmp/snmpmeasurement"
)

// Defaults match Datadog's SNMP check configuration. Interval is between packets,
// while DataKit's metric_interval controls how often a round is run.
const (
	DefaultPingCount    = 2
	DefaultPingInterval = 10 * time.Millisecond
	DefaultPingTimeout  = 3 * time.Second

	pingReachableMetric = "ping_reachable"
	pingPacketLoss      = "ping_packet_loss"
	pingAvgRttMetric    = "ping_avg_rtt"
)

type PingConfig struct {
	Enabled  bool            `toml:"enabled"`
	Count    int             `toml:"count"`
	Interval time.Duration   `toml:"interval"`
	Timeout  time.Duration   `toml:"timeout"`
	Linux    PingLinuxConfig `toml:"linux"`
}

type PingLinuxConfig struct {
	UseRawSocket bool `toml:"use_raw_socket"`
}

func (ipt *Input) configurePing() error {
	ipt.devicePinger = nil
	if !ipt.PingConfig.Enabled {
		return nil
	}
	cfg := &ipt.PingConfig
	if cfg.Count == 0 {
		cfg.Count = DefaultPingCount
	}
	if cfg.Interval == 0 {
		cfg.Interval = DefaultPingInterval
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = DefaultPingTimeout
	}
	var err error
	ipt.devicePinger, err = createPinger(pinger.Config{
		Count: cfg.Count, Interval: cfg.Interval, Timeout: cfg.Timeout,
		UseRawSocket: cfg.Linux.UseRawSocket,
	})
	if err != nil {
		return fmt.Errorf("failed to create pinger: %w", err)
	}
	return nil
}

func createPinger(cfg pinger.Config) (pinger.Pinger, error) {
	// Match Datadog's platform selection. DataKit sends raw ICMP directly on Linux
	// rather than delegating it to a separate system-probe process.
	switch runtime.GOOS {
	case "windows":
		cfg.UseRawSocket = true
	case "darwin":
		cfg.UseRawSocket = false
	case "linux":
	default:
		return nil, fmt.Errorf("ping is not supported on %s", runtime.GOOS)
	}
	return pinger.New(cfg)
}

func (ipt *Input) collectPing(deviceIP string, device *deviceInfo, tn time.Time) *point.Point {
	if ipt.devicePinger == nil {
		return nil
	}
	result, err := ipt.devicePinger.Ping(deviceIP)
	if err != nil {
		l.Warnf("failed to ping device %s: %v", deviceIP, err)
	}
	reachable := float64(0)
	if result != nil && result.CanConnect {
		reachable = 1
	}
	device.pingReachable = &reachable
	measurement := snmpmeasurement.SNMPMetricName
	if device.UserProfileDefinition != nil {
		measurement = device.ClassName()
	}
	return ipt.submitPingMetrics(measurement, result, ipt.deviceMetricTags(deviceIP, device), tn)
}

func (ipt *Input) submitPingMetrics(measurement string, result *pinger.Result, tags map[string]string, tn time.Time) *point.Point {
	fields := map[string]interface{}{
		pingReachableMetric: float64(0),
	}
	if result != nil {
		fields[pingPacketLoss] = result.PacketLoss
		if result.CanConnect {
			fields[pingReachableMetric] = float64(1)
			// Preserve sub-millisecond precision; no RTT exists when every packet is lost.
			fields[pingAvgRttMetric] = float64(result.AvgRtt) / float64(time.Millisecond)
		}
	}
	return (&snmpmeasurement.SNMPMetric{
		Name: measurement, Tags: tags, Fields: fields, TS: tn,
	}).Point()
}
