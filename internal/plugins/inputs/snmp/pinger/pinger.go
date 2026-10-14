// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

// Package pinger implements ICMP probes for SNMP devices.
package pinger

import (
	"fmt"
	"net"
	"time"

	probing "github.com/prometheus-community/pro-bing"
)

// Config uses the same probe parameters as Datadog's networkdevice/pinger.
type Config struct {
	UseRawSocket bool
	Interval     time.Duration
	Timeout      time.Duration
	Count        int
}

// Pinger can be shared by collection workers; each Ping creates its own probe.
type Pinger interface {
	// Ping returns a nil result on error.
	Ping(host string) (*Result, error)
}

// Result describes one round of ICMP probes. PacketLoss is a percentage (0-100).
type Result struct {
	CanConnect bool
	PacketLoss float64
	AvgRtt     time.Duration
}

type devicePinger struct {
	cfg Config
}

// New requires finite, positive probe settings, avoiding unbounded library defaults.
func New(cfg Config) (Pinger, error) {
	if cfg.Count <= 0 || cfg.Interval <= 0 || cfg.Timeout <= 0 {
		return nil, fmt.Errorf("ping count, interval and timeout must be positive")
	}
	return &devicePinger{cfg: cfg}, nil
}

func (p *devicePinger) Ping(host string) (*Result, error) {
	return RunPing(&p.cfg, host)
}

// RunPing probes an IP address without invoking a shell or performing DNS lookups.
// cfg must contain positive probe settings validated by New.
func RunPing(cfg *Config, host string) (*Result, error) {
	ip := net.ParseIP(host)
	if ip == nil {
		return nil, fmt.Errorf("invalid ping IP address %q", host)
	}
	p := probing.New(host)
	p.SetIPAddr(&net.IPAddr{IP: ip})
	p.SetPrivileged(cfg.UseRawSocket)
	p.Count = cfg.Count
	p.Interval = cfg.Interval
	p.Timeout = cfg.Timeout
	if err := p.Run(); err != nil {
		return nil, err
	}
	stats := p.Statistics()
	return &Result{
		CanConnect: stats.PacketsRecv > 0,
		PacketLoss: stats.PacketLoss,
		AvgRtt:     stats.AvgRtt,
	}, nil
}
