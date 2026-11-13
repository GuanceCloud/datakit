// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package windowsremote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/require"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
)

type testServer struct {
	closed       atomic.Int32
	disconnected atomic.Int32
}

func (*testServer) collectMetric(time.Time) []*point.Point { return nil }
func (*testServer) collectObject() []*point.Point          { return nil }
func (*testServer) collectLog(func([]*point.Point) error)  {}
func (s *testServer) idle()                                { s.disconnected.Add(1) }
func (s *testServer) close()                               { s.closed.Add(1) }

func TestWMICacheConcurrentCollectionAndClose(t *testing.T) {
	var servers []*testServer
	w := newWmi(&WmiConfig{LogEnable: true})
	w.create = func(string, *WmiConfig) wmiServer { s := &testServer{}; servers = append(servers, s); return s }
	var wg sync.WaitGroup
	for i := range 128 {
		wg.Go(func() {
			ip := fmt.Sprintf("192.0.2.%d", i%16)
			w.CollectObject(ip)
			w.CollectMetric(ip, time.Now().UnixNano())
			w.CollectLogging(ip, nil)
		})
	}
	wg.Wait()
	require.Len(t, servers, 16)
	for range 8 {
		wg.Go(w.Close)
	}
	wg.Wait()
	require.Nil(t, w.CollectObject("192.0.2.200"))
	for _, server := range servers {
		require.EqualValues(t, 1, server.closed.Load())
	}
}

func TestCIDRBoundaries(t *testing.T) {
	ips, err := getIPsFromCIDRs([]string{"192.0.2.0/31", "255.255.255.255/32"})
	require.NoError(t, err)
	require.Equal(t, []string{"192.0.2.0", "192.0.2.1", "255.255.255.255"}, ips)
	for _, cidr := range []string{"0.0.0.0/0", "192.0.2.0/15", "::/64", "bad"} {
		_, err := getIPsFromCIDRs([]string{cidr})
		require.Error(t, err, cidr)
	}
}

func TestProbeClosesConnectionAndHonorsCancellation(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()
	closed := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			closed <- err
			return
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(time.Second))
		_, err = conn.Read(make([]byte, 1))
		closed <- err
	}()
	host, portText, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)
	require.True(t, isPortOpen(context.Background(), "tcp", host, port, time.Second))
	require.ErrorIs(t, <-closed, io.EOF)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.False(t, isPortOpen(ctx, "tcp", host, port, time.Second))
}

func TestCollectionStopsSchedulingAfterCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	ipt := &Input{WorkerNum: 2}
	var calls atomic.Int32
	ips := make([]string, 100)
	ipt.doCollect(ctx, ips, 0, func(string, int64) { calls.Add(1); cancel() })
	require.LessOrEqual(t, calls.Load(), int32(2))
}

func TestSetupRejectsInvalidConfiguration(t *testing.T) {
	for _, ipt := range []*Input{
		{Mode: "bad", IPList: []string{"192.0.2.1"}},
		{Mode: "snmp", IPList: []string{"192.0.2.1"}},
		{Mode: "snmp", CIDRs: []string{"0.0.0.0/0"}, Snmp: &SnmpConfig{}},
		{Mode: "snmp", IPList: []string{"192.0.2.1"}, Snmp: &SnmpConfig{Ports: []int{65536}}},
	} {
		require.Error(t, ipt.setup())
	}
	ipt := &Input{Mode: "snmp", IPList: []string{"192.0.2.1"}, Snmp: &SnmpConfig{}}
	require.NoError(t, ipt.setup())
	require.Equal(t, []int{161}, ipt.Snmp.Ports)
}

func TestFeedPropagatesFailure(t *testing.T) {
	want := errors.New("queue full")
	feeder := &testFeeder{err: want}
	ipt := &Input{ctx: context.Background(), feeder: feeder}
	for _, category := range []point.Category{point.Metric, point.Object, point.Logging} {
		pts := []*point.Point{point.NewPoint("test", nil)}
		require.ErrorIs(t, ipt.feed(category, "wmi", pts, 0), want)
	}
}

type testFeeder struct {
	dkio.Feeder
	err error
}

func (f *testFeeder) Feed(point.Category, []*point.Point, ...dkio.FeedOption) error { return f.err }

func TestDiscoveryReleasesUnavailableConnectionsButKeepsServerState(t *testing.T) {
	w := newWmi(&WmiConfig{})
	w.create = func(string, *WmiConfig) wmiServer { return &testServer{} }
	first := w.server("192.0.2.1").(*testServer)
	second := w.server("192.0.2.2").(*testServer)
	w.disconnectUnavailable([]string{"192.0.2.1"})
	require.Zero(t, first.disconnected.Load())
	require.EqualValues(t, 1, second.disconnected.Load())
	require.Same(t, second, w.server("192.0.2.2"))
	w.Close()
}

type schedulingRemote struct {
	metrics, objects, logs atomic.Int32
	stopAfterMetric        bool
	cancel                 context.CancelFunc
}

func (*schedulingRemote) Name() string { return "test" }
func (r *schedulingRemote) CollectMetric(string, int64) []*point.Point {
	r.metrics.Add(1)
	if r.stopAfterMetric {
		r.cancel()
	}
	return nil
}
func (r *schedulingRemote) CollectObject(string) []*point.Point {
	r.objects.Add(1)
	r.stopWhenCollected()
	return nil
}
func (r *schedulingRemote) CollectLogging(string, func([]*point.Point) error) {
	r.logs.Add(1)
	r.stopWhenCollected()
}
func (*schedulingRemote) Close() {}
func (r *schedulingRemote) stopWhenCollected() {
	if r.objects.Load() >= 2 && r.logs.Load() >= 2 {
		r.cancel()
	}
}

func TestObjectAndLogTicksDoNotRepeatMetrics(t *testing.T) {
	previousMetric, previousObject, previousLog := metricInterval, objectInterval, loggingInterval
	t.Cleanup(func() { metricInterval, objectInterval, loggingInterval = previousMetric, previousObject, previousLog })
	metricInterval, objectInterval, loggingInterval = time.Hour, time.Millisecond, 2*time.Millisecond
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()
	host, portText, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	remote := &schedulingRemote{cancel: cancel}
	ipt := &Input{ctx: ctx, targets: []string{host}, protocol: "tcp", targetPorts: []int{port}, WorkerNum: 1, ScanInterval: time.Hour, instance: remote}
	ipt.startCollect()
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	require.EqualValues(t, 1, remote.metrics.Load())
	require.GreaterOrEqual(t, remote.objects.Load(), int32(2))
	require.GreaterOrEqual(t, remote.logs.Load(), int32(2))
}

func TestInitiallyPausedCollectorDiscoversAfterResume(t *testing.T) {
	previous := metricInterval
	metricInterval = 5 * time.Millisecond
	t.Cleanup(func() { metricInterval = previous })
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()
	host, portText, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	remote := &schedulingRemote{cancel: cancel, stopAfterMetric: true}
	ipt := &Input{ctx: ctx, targets: []string{host}, protocol: "tcp", targetPorts: []int{port}, WorkerNum: 1, ScanInterval: time.Hour, instance: remote}
	require.NoError(t, ipt.Pause())
	done := make(chan struct{})
	go func() { ipt.startCollect(); close(done) }()
	time.Sleep(30 * time.Millisecond)
	require.Zero(t, remote.metrics.Load())
	require.NoError(t, ipt.Resume())
	<-done
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	require.EqualValues(t, 1, remote.metrics.Load())
	require.EqualValues(t, 1, remote.objects.Load())
}
