//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l4log

import (
	"context"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netflow"
)

func TestGatherShutdownFlushesBothAggregates(t *testing.T) {
	old := enabledNetMetric
	enabledNetMetric = true
	defer func() { enabledNetMetric = old }()
	for _, stopByContext := range []bool{false, true} {
		conns := NewTCPConns(map[string]string{"host": "test"}, "", "42", [2]string{}, nil, nil, nil)
		conns.agg.data = map[aggKey]*aggValue{{BaseKey: netflow.BaseKey{SAddr: "10.0.0.1", DAddr: "10.0.0.2", SPort: 53000, DPort: 80, Transport: "tcp", NetNS: "42"}, family: "IPv4", direction: "outgoing"}: {bytesWritten: 101, count: 1}}
		conns.aggHTTP.data = map[aggHTTPKey]*aggHTTPValue{{BaseKey: netflow.BaseKey{SAddr: "10.0.0.1", DAddr: "10.0.0.2", SPort: 53000, DPort: 80, Transport: "tcp", NetNS: "42"}, method: "GET", path: "/test", statusCode: 200, family: "IPv4", direction: "outgoing"}: {sendBytes: 102, count: 1}}
		submitted := map[string]int64{}
		conns.feed = func(name string, cat point.Category, pts []*point.Point) error {
			if cat != point.Network || len(pts) != 1 {
				t.Fatalf("output changed: %s %s %d", name, cat, len(pts))
			}
			submitted[name] = pts[0].Get("bytes_written").(int64)
			return nil
		}
		ctx, cancel := context.WithCancel(context.Background())
		if stopByContext {
			cancel()
		} else {
			conns.signalStop()
		}
		conns.Gather(ctx, nil, time.Minute)
		cancel()
		if submitted["bpf-netlog/netflow"] != 101 || submitted["bpf-netlog/httpflow"] != 102 {
			t.Fatalf("incomplete final submission: %v", submitted)
		}
		if conns.agg.Len() != 0 || conns.aggHTTP.Len() != 0 {
			t.Fatal("submitted aggregation remained owned by capture")
		}
	}
}

func TestNamespaceStopJoinsGather(t *testing.T) {
	conns := NewTCPConns(nil, "", "42", [2]string{}, nil, nil, nil)
	captureDone := make(chan struct{})
	gatherDone := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-ctx.Done(); close(captureDone) }()
	go func() { defer close(gatherDone); conns.Gather(context.Background(), nil, time.Minute) }()
	rt := newNamespaceCaptureRuntime()
	key := [2]string{"test", "00"}
	rt.attachCapture(key, &ifaceInfomation{conns: conns, cacel: cancel, captureDone: captureDone, gatherDone: gatherDone})
	rt.stopCapture(key)
	select {
	case <-gatherDone:
	default:
		t.Fatal("capture stopped before final gather completed")
	}
	if !conns.packetsStopped {
		t.Fatal("late shared packets can reopen stopped capture")
	}
}

func TestGatherUsesOneConfiguredReportingWindow(t *testing.T) {
	old := enabledNetMetric
	enabledNetMetric = true
	defer func() { enabledNetMetric = old }()
	conns := NewTCPConns(nil, "", "42", [2]string{}, nil, nil, nil)
	conns.agg.data = map[aggKey]*aggValue{{BaseKey: netflow.BaseKey{SAddr: "10.0.0.1", DAddr: "10.0.0.2", DPort: 80, Transport: "tcp"}, family: "IPv4", direction: "outgoing"}: {bytesWritten: 101, count: 1}}
	conns.aggHTTP.data = map[aggHTTPKey]*aggHTTPValue{{BaseKey: netflow.BaseKey{SAddr: "10.0.0.1", DAddr: "10.0.0.2", DPort: 80, Transport: "tcp"}, method: "GET", path: "/test", statusCode: 200, family: "IPv4", direction: "outgoing"}: {sendBytes: 102, count: 1}}
	submitted := make(chan string, 4)
	conns.feed = func(name string, _ point.Category, _ []*point.Point) error { submitted <- name; return nil }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	const interval = 100 * time.Millisecond
	started := time.Now()
	go func() { defer close(done); conns.Gather(ctx, nil, interval) }()
	defer func() { cancel(); <-done }()
	want := []string{"bpf-netlog/netflow", "bpf-netlog/httpflow"}
	for _, name := range want {
		select {
		case got := <-submitted:
			if got != name || time.Since(started) < interval {
				t.Fatal("incorrect reporting boundary", got)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("reporting ignored configured interval", name)
		}
	}
	cancel()
	<-done
	select {
	case name := <-submitted:
		t.Fatal("exported window replayed on shutdown", name)
	default:
	}
}
