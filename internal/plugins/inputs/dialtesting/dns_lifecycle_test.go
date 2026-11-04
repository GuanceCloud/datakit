// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package dialtesting

import (
	"encoding/json"
	"net"
	"sync"
	"testing"
	"time"

	dt "github.com/GuanceCloud/cliutils/dialtesting"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/dns/dnsmessage"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/goroutine"
)

type dnsLifecycleFixture struct {
	conn   net.PacketConn
	ipt    *Input
	worker *worker
	config map[string]any
}

func newDNSLifecycleFixture(t *testing.T) *dnsLifecycleFixture {
	t.Helper()
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(3*time.Second)))
	_, port, err := net.SplitHostPort(conn.LocalAddr().String())
	require.NoError(t, err)
	ipt := defaultInput()
	ipt.DisableInternalNetworkTask = false
	w := &worker{sender: &emptySender{}, jobChans: make(chan *jobData, 128),
		pointCache: map[string]*DataCache{}, failInfo: map[string]int{}}
	previous := dialWorker
	dialWorker = w
	t.Cleanup(func() { dialWorker = previous })
	return &dnsLifecycleFixture{conn: conn, ipt: ipt, worker: w, config: map[string]any{
		"external_id": "dns-lifecycle", "status": "OK", "frequency": "1m",
		"domain": "example.com", "dns_server": "127.0.0.1", "port": port,
		"protocol": "udp", "timeout": "2s", "post_url": "http://example.invalid?token=test",
		"success_when": []any{map[string]any{"response_time": "2s"}},
	}}
}

func (f *dnsLifecycleFixture) taskJSON(t *testing.T, status string) string {
	t.Helper()
	f.config["status"] = status
	data, err := json.Marshal(f.config)
	require.NoError(t, err)
	return string(data)
}

func (f *dnsLifecycleFixture) task(t *testing.T) dt.ITask {
	t.Helper()
	task, err := f.ipt.newTaskFromClassJSON(dt.ClassDNS, f.taskJSON(t, "OK"))
	require.NoError(t, err)
	require.NoError(t, task.Check())
	return task
}

func (f *dnsLifecycleFixture) dispatch(t *testing.T, status string) {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"content": map[string]any{
		dt.ClassDNS: []string{f.taskJSON(t, status)},
	}})
	require.NoError(t, err)
	require.NoError(t, f.ipt.dispatchTasks(payload))
}

func startDNSScheduledDialer(t *testing.T, d *dialer) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	finished := make(chan struct{})
	go func() { defer close(finished); done <- d.run() }()
	t.Cleanup(func() { d.stop(); <-finished })
	return done
}

func waitDNSScheduledDialer(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("DNS dialer did not exit promptly after stop")
	}
}

func (f *dnsLifecycleFixture) reply(t *testing.T) {
	t.Helper()
	buf := make([]byte, 4096)
	n, peer, err := f.conn.ReadFrom(buf)
	require.NoError(t, err)
	var msg dnsmessage.Message
	require.NoError(t, msg.Unpack(buf[:n]))
	msg.Response = true
	msg.Additionals = nil
	msg.Answers = []dnsmessage.Resource{{
		Header: dnsmessage.ResourceHeader{Name: msg.Questions[0].Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 60},
		Body:   &dnsmessage.AResource{A: [4]byte{203, 0, 113, 10}},
	}}
	data, err := msg.Pack()
	require.NoError(t, err)
	_, err = f.conn.WriteTo(data, peer)
	require.NoError(t, err)
}

func TestDNSScheduledStopCancelsAndDiscardsResult(t *testing.T) {
	f := newDNSLifecycleFixture(t)
	task := f.task(t)
	d := newDialer(task, f.ipt)
	f.ipt.curTasks.Store(task.ID(), d)
	done := startDNSScheduledDialer(t, d)
	_, _, err := f.conn.ReadFrom(make([]byte, 4096))
	require.NoError(t, err)
	// Do not respond: only the stop update can finish this query before its timeout.
	f.dispatch(t, "stop")
	_, exists := f.ipt.curTasks.Load(task.ID())
	require.False(t, exists)
	waitDNSScheduledDialer(t, done)
	_, fields := task.GetResults()
	require.Equal(t, "canceled", fields["error_code"])
	require.Empty(t, f.worker.jobChans)
	require.Zero(t, d.seqNumber)
	require.ErrorIs(t, d.runTask(), errTaskRunSkipped)
}

func TestDNSStopBeforeRunDiscardsPendingUpdate(t *testing.T) {
	f := newDNSLifecycleFixture(t)
	d := newDialer(f.task(t), f.ipt)
	updated := f.task(t)
	require.NoError(t, d.updateTask(updated))
	stopped, err := f.ipt.newTaskFromClassJSON(dt.ClassDNS, f.taskJSON(t, "STOP"))
	require.NoError(t, err)
	require.NoError(t, d.updateTask(stopped))
	require.ErrorIs(t, d.doUpdateTask(updated), errTaskRunSkipped)
	require.ErrorIs(t, d.runTask(), errTaskRunSkipped)
	require.NoError(t, d.feedIO())
	require.Empty(t, f.worker.jobChans)
	require.NoError(t, f.conn.SetReadDeadline(time.Now().Add(50*time.Millisecond)))
	_, _, err = f.conn.ReadFrom(make([]byte, 4096))
	var netErr net.Error
	require.ErrorAs(t, err, &netErr)
	require.True(t, netErr.Timeout(), "stopped DNS task must not send queries")
}

func TestDNSStopDiscardsCompletedResultAndReenableSucceeds(t *testing.T) {
	f := newDNSLifecycleFixture(t)
	d := newDialer(f.task(t), f.ipt)
	require.NoError(t, d.task.RenderTemplateAndInit(nil))
	done := make(chan error, 1)
	go func() { done <- d.runTask() }()
	f.reply(t)
	require.NoError(t, <-done)
	// Stop after execution but before enqueueing: even a successful old result is stale.
	d.stop()
	require.NoError(t, d.feedIO())
	require.Empty(t, f.worker.jobChans)
	require.Zero(t, d.seqNumber)

	// Re-enabling the same ID creates a fresh dialer, not a permanently stopped DNS task.
	reenabled := newDialer(f.task(t), f.ipt)
	require.Equal(t, d.task.ID(), reenabled.task.ID())
	f.ipt.curTasks.Store(reenabled.task.ID(), reenabled)
	scheduled := startDNSScheduledDialer(t, reenabled)
	f.reply(t)
	select {
	case result := <-f.worker.jobChans:
		require.Equal(t, dt.ClassDNS, result.class)
		require.Equal(t, int64(1), result.pt.Get("success"))
	case <-time.After(time.Second):
		t.Fatal("re-enabled DNS task did not report a successful result")
	}
	f.dispatch(t, "stop")
	waitDNSScheduledDialer(t, scheduled)
}

func TestDNSConcurrentStopAndTaskReplacement(t *testing.T) {
	f := newDNSLifecycleFixture(t)
	for i := 0; i < 32; i++ {
		d := newDialer(f.task(t), f.ipt)
		updated := f.task(t)
		start := make(chan struct{})
		done := make(chan error, 1)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); <-start; done <- d.doUpdateTask(updated) }()
		go func() { defer wg.Done(); <-start; d.stop() }()
		close(start)
		wg.Wait()
		if err := <-done; err != nil {
			require.ErrorIs(t, err, errTaskRunSkipped)
		}
		require.ErrorIs(t, d.runTask(), errTaskRunSkipped)
		require.NoError(t, d.feedIO())
		require.Empty(t, f.worker.jobChans)
	}
}

type dnsDelayedReturnTask struct {
	dt.ITask
	completed chan struct{}
	release   <-chan struct{}
}

func (task *dnsDelayedReturnTask) Run() error {
	err := task.ITask.Run()
	close(task.completed)
	<-task.release
	return err
}

func TestDNSOldDialerExitKeepsReenabledTask(t *testing.T) {
	f := newDNSLifecycleFixture(t)
	previousGroup := g
	g = goroutine.NewGroup(goroutine.Option{Name: "dns-lifecycle-test"})
	t.Cleanup(func() { require.NoError(t, g.Wait()); g = previousGroup })
	release := make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	task := &dnsDelayedReturnTask{ITask: f.task(t), completed: make(chan struct{}), release: release}
	old, err := f.ipt.newTaskRun(task)
	require.NoError(t, err)
	t.Cleanup(old.stop)
	f.ipt.curTasks.Store(task.ID(), old)
	_, _, err = f.conn.ReadFrom(make([]byte, 4096))
	require.NoError(t, err)
	f.dispatch(t, "stop")
	select {
	case <-task.completed:
	case <-time.After(time.Second):
		t.Fatal("DNS query did not stop")
	}
	// A new instance may be registered before the old scheduler finishes exiting.
	reenabled := newDialer(f.task(t), f.ipt)
	f.ipt.curTasks.Store(task.ID(), reenabled)
	releaseOnce.Do(func() { close(release) })
	require.NoError(t, g.Wait())
	registered, exists := f.ipt.curTasks.Load(task.ID())
	require.True(t, exists, "old scheduler cleanup removed the re-enabled task")
	require.Same(t, reenabled, registered)
	require.Empty(t, f.worker.jobChans)
}

func TestDNSUpdateCancelsOldQueryAndReportsNewConfiguration(t *testing.T) {
	f := newDNSLifecycleFixture(t)
	task := f.task(t)
	d := newDialer(task, f.ipt)
	f.ipt.curTasks.Store(task.ID(), d)
	done := startDNSScheduledDialer(t, d)
	buf := make([]byte, 4096)
	n, _, err := f.conn.ReadFrom(buf)
	require.NoError(t, err)
	var msg dnsmessage.Message
	require.NoError(t, msg.Unpack(buf[:n]))
	require.Equal(t, "example.com.", msg.Questions[0].Name.String())
	f.config["domain"] = "new.example.com"
	f.dispatch(t, "OK")
	// Leave the old query unanswered: the update must cancel it rather than wait for its timeout.
	require.NoError(t, f.conn.SetReadDeadline(time.Now().Add(time.Second)))
	n, peer, err := f.conn.ReadFrom(buf)
	require.NoError(t, err)
	require.NoError(t, msg.Unpack(buf[:n]))
	require.Equal(t, "new.example.com.", msg.Questions[0].Name.String())
	require.Empty(t, f.worker.jobChans, "old query result must not be reported after update")
	msg.Response, msg.Additionals = true, nil
	response, err := msg.Pack()
	require.NoError(t, err)
	_, err = f.conn.WriteTo(response, peer)
	require.NoError(t, err)
	select {
	case result := <-f.worker.jobChans:
		require.Equal(t, "new.example.com", result.pt.GetTag("domain"))
		require.Equal(t, int64(1), result.pt.Get("success"))
	case <-time.After(time.Second):
		t.Fatal("updated DNS task did not report its successful result")
	}
	f.dispatch(t, "stop")
	waitDNSScheduledDialer(t, done)
	require.EqualValues(t, 1, d.seqNumber)
	require.Empty(t, f.worker.jobChans)
}

func TestDNSUpdateDiscardsCompletedOldResult(t *testing.T) {
	f := newDNSLifecycleFixture(t)
	d := newDialer(f.task(t), f.ipt)
	require.NoError(t, d.task.RenderTemplateAndInit(nil))
	done := make(chan error, 1)
	go func() { done <- d.runTask() }()
	f.reply(t)
	require.NoError(t, <-done)
	// A completed result must also be suppressed if an update is accepted before enqueueing.
	f.config["domain"] = "new.example.com"
	require.NoError(t, d.updateTask(f.task(t)))
	require.NoError(t, d.feedIO())
	require.ErrorIs(t, d.runTask(), errTaskRunSkipped)
	require.Empty(t, f.worker.jobChans)
	require.Zero(t, d.seqNumber)
}

func TestDNSNewerQueuedUpdateKeepsOlderInstanceInvalid(t *testing.T) {
	f := newDNSLifecycleFixture(t)
	d := newDialer(f.task(t), f.ipt)
	f.config["domain"] = "first.example.com"
	require.NoError(t, d.updateTask(f.task(t)))
	first := <-d.updateCh
	// The scheduler has dequeued an update, but a newer one arrives before it is applied.
	f.config["domain"] = "latest.example.com"
	require.NoError(t, d.updateTask(f.task(t)))
	require.NoError(t, d.doUpdateTask(first))
	require.ErrorIs(t, d.runTask(), errTaskRunSkipped)
	require.NoError(t, d.feedIO())
	require.Empty(t, f.worker.jobChans)
	require.NoError(t, d.doUpdateTask(<-d.updateCh))
	require.NoError(t, d.checkInternalNetwork())
	done := make(chan error, 1)
	go func() { done <- d.runTask() }()
	f.reply(t)
	require.NoError(t, <-done)
	require.NoError(t, d.feedIO())
	select {
	case result := <-f.worker.jobChans:
		require.Equal(t, "latest.example.com", result.pt.GetTag("domain"))
		require.Equal(t, int64(1), result.pt.Get("success"))
	default:
		t.Fatal("latest DNS update did not produce a successful result")
	}
	d.stop()
}
