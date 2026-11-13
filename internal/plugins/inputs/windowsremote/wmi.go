// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package windowsremote

import (
	"sync"
	"time"

	"github.com/GuanceCloud/cliutils/point"
)

type wmiServer interface {
	collectMetric(time.Time) []*point.Point
	collectObject() []*point.Point
	collectLog(func([]*point.Point) error)
	idle()
	close()
}

type Wmi struct {
	cfg     *WmiConfig
	mu      sync.Mutex
	servers map[string]wmiServer
	closed  bool
	create  func(string, *WmiConfig) wmiServer
}

func newWmi(cfg *WmiConfig) *Wmi {
	return &Wmi{cfg: cfg, servers: make(map[string]wmiServer), create: newWMIServer}
}

func (*Wmi) Name() string { return "wmi" }

func (w *Wmi) server(ip string) wmiServer {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	if server := w.servers[ip]; server != nil {
		return server
	}
	// Construction is local; network initialization happens under the per-server lock.
	server := w.create(ip, w.cfg)
	w.servers[ip] = server
	return server
}

func (w *Wmi) Close() {
	w.mu.Lock()
	w.closed = true
	servers := w.servers
	w.servers = nil
	w.mu.Unlock()
	for _, server := range servers {
		server.close()
	}
}

func (w *Wmi) CollectMetric(ip string, timestamp int64) []*point.Point {
	if server := w.server(ip); server != nil {
		return server.collectMetric(time.Unix(0, timestamp))
	}
	return nil
}

func (w *Wmi) CollectObject(ip string) []*point.Point {
	if server := w.server(ip); server != nil {
		return server.collectObject()
	}
	return nil
}

func (w *Wmi) CollectLogging(ip string, feed func([]*point.Point) error) {
	if !w.cfg.LogEnable {
		return
	}
	if server := w.server(ip); server != nil {
		server.collectLog(feed)
	}
}

// Keep cursors for configured hosts while releasing connections to unreachable targets.
func (w *Wmi) disconnectUnavailable(ips []string) {
	active := make(map[string]struct{}, len(ips))
	for _, ip := range ips {
		active[ip] = struct{}{}
	}
	w.mu.Lock()
	var idle []wmiServer
	for ip, server := range w.servers {
		if _, ok := active[ip]; !ok {
			idle = append(idle, server)
		}
	}
	w.mu.Unlock()
	for _, server := range idle {
		server.idle()
	}
}
