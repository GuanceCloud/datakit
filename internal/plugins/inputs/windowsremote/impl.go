// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package windowsremote

import (
	"context"
	"sync"
	"time"

	"github.com/GuanceCloud/cliutils/point"

	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/ntp"
)

type RemoteInstance interface {
	Name() string
	CollectMetric(ip string, timestamp int64) []*point.Point
	CollectObject(ip string) []*point.Point
	CollectLogging(ip string, feed func([]*point.Point) error)
	Close()
}

func (ipt *Input) startCollect() {
	metric := time.NewTicker(metricInterval)
	object := time.NewTicker(objectInterval)
	logging := time.NewTicker(loggingInterval)
	scan := time.NewTicker(ipt.ScanInterval)
	defer metric.Stop()
	defer object.Stop()
	defer logging.Stop()
	defer scan.Stop()
	var ips []string
	discovered := false
	discover := func() {
		ips = getIPsInRange(ipt.ctx, ipt.targets, ipt.protocol, ipt.targetPorts, ipt.WorkerNum)
		if wmi, ok := ipt.instance.(*Wmi); ok {
			wmi.disconnectUnavailable(ips)
		}
		// Refresh inventory before collecting metrics from newly discovered hosts.
		ipt.collectObjectFromIPs(ips)
		discovered = true
	}
	if !ipt.pause.Load() {
		discover()
		ipt.collectMetricFromIPs(ips, ntp.Now().UnixNano())
		ipt.collectLoggingFromIPs(ips)
	}
	for {
		select {
		case <-ipt.ctx.Done():
			return
		case <-metric.C:
			if !ipt.pause.Load() {
				// Election can start the collector paused. Discover on its first active metric tick.
				if !discovered {
					discover()
				}
				ipt.collectMetricFromIPs(ips, ntp.Now().UnixNano())
			}
		case <-object.C:
			if !ipt.pause.Load() {
				ipt.collectObjectFromIPs(ips)
			}
		case <-logging.C:
			if !ipt.pause.Load() {
				ipt.collectLoggingFromIPs(ips)
			}
		case <-scan.C:
			if !ipt.pause.Load() {
				discover()
			}
		}
	}
}

func (ipt *Input) collectMetricFromIPs(ips []string, timestamp int64) {
	name := "windowsremote-" + ipt.instance.Name() + "-metric"
	start := time.Now()

	fn := func(ip string, timestamp int64) {
		pts := ipt.instance.CollectMetric(ip, timestamp)
		if err := ipt.feed(point.Metric, name, pts, time.Since(start)); err != nil {
			l.Warnf("%s feed failed: %s", name, err)
		}
	}

	ipt.doCollect(ipt.ctx, ips, timestamp, fn)
}

func (ipt *Input) collectObjectFromIPs(ips []string) {
	name := "windowsremote-" + ipt.instance.Name() + "-object"
	start := time.Now()

	fn := func(ip string, _ int64) {
		pts := ipt.instance.CollectObject(ip)
		if err := ipt.feed(point.Object, name, pts, time.Since(start)); err != nil {
			l.Warnf("%s feed failed: %s", name, err)
		}
	}

	ipt.doCollect(ipt.ctx, ips, 0, fn)
}

func (ipt *Input) collectLoggingFromIPs(ips []string) {
	name := "windowsremote-" + ipt.instance.Name() + "-logging"
	start := time.Now()

	fn := func(ip string, _ int64) {
		ipt.instance.CollectLogging(ip, func(pts []*point.Point) error {
			return ipt.feed(point.Logging, name, pts, time.Since(start))
		})
	}

	ipt.doCollect(ipt.ctx, ips, 0, fn)
}

func (ipt *Input) doCollect(ctx context.Context, ips []string, timestamp int64, collectFunc func(string, int64)) {
	jobs := make(chan string)
	var wg sync.WaitGroup
	for range min(ipt.WorkerNum, len(ips)) {
		wg.Go(func() {
			for ip := range jobs {
				if ctx.Err() != nil {
					return
				}
				collectFunc(ip, timestamp)
			}
		})
	}
collect:
	for _, ip := range ips {
		select {
		case <-ctx.Done():
			break collect
		case jobs <- ip:
		}
	}
	close(jobs)
	wg.Wait()
}

func (ipt *Input) feed(category point.Category, source string, pts []*point.Point, cost time.Duration) error {
	if ipt.feeder == nil || len(pts) == 0 {
		return nil
	}
	return ipt.feeder.Feed(category, pts,
		dkio.WithQueueContext(ipt.ctx),
		dkio.WithPipelineContext(ipt.ctx),
		dkio.WithElection(ipt.Election),
		dkio.WithCollectCost(cost),
		dkio.WithSource(source),
		dkio.WithInput(inputName),
	)
}
