// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package dialtesting

import (
	"net"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils"
	dt "github.com/GuanceCloud/cliutils/dialtesting"
	"github.com/stretchr/testify/require"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
)

func newDNSShutdownFixture(t *testing.T, signal string) (*dnsLifecycleFixture, func()) {
	t.Helper()
	previousExit := datakit.Exit
	datakit.Exit = cliutils.NewSem()
	t.Cleanup(func() { datakit.Exit = previousExit })
	f := newDNSLifecycleFixture(t)
	shutdown := f.ipt.Terminate
	if signal == "global-exit" {
		shutdown = datakit.Exit.Close
	}
	return f, shutdown
}

func startDNSShutdownRun(t *testing.T, f *dnsLifecycleFixture, mode string) (<-chan error, dt.ITask) {
	t.Helper()
	task := f.task(t)
	d := newDialer(task, f.ipt)
	d.done = f.ipt.stopWaitChan()
	done := make(chan error, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		if mode == "manual" {
			done <- f.ipt.runOneShotTask("dns-shutdown-test", task)
		} else {
			done <- d.run()
		}
	}()
	t.Cleanup(func() { task.Stop(); f.ipt.Terminate(); <-finished })
	return done, task
}

func waitDNSShutdownRun(t *testing.T, done <-chan error, mode string) {
	t.Helper()
	select {
	case err := <-done:
		if mode == "manual" {
			require.ErrorIs(t, err, errTaskRunSkipped)
		} else {
			require.NoError(t, err)
		}
	case <-time.After(time.Second):
		t.Fatal("DNS execution did not stop promptly after shutdown")
	}
}

func TestDNSShutdownCancelsInFlight(t *testing.T) {
	for _, signal := range []string{"terminate", "global-exit"} {
		for _, mode := range []string{"scheduled", "manual"} {
			t.Run(signal+"/"+mode, func(t *testing.T) {
				f, shutdown := newDNSShutdownFixture(t, signal)
				done, task := startDNSShutdownRun(t, f, mode)
				_, _, err := f.conn.ReadFrom(make([]byte, 4096))
				require.NoError(t, err)
				// Keep the server silent: shutdown must cancel the pending read.
				shutdown()
				waitDNSShutdownRun(t, done, mode)
				_, fields := task.GetResults()
				require.Equal(t, "canceled", fields["error_code"])
				require.Empty(t, f.worker.jobChans)
			})
		}
	}
}

func TestDNSShutdownPreventsNewRuns(t *testing.T) {
	for _, signal := range []string{"terminate", "global-exit"} {
		for _, mode := range []string{"scheduled", "manual"} {
			t.Run(signal+"/"+mode, func(t *testing.T) {
				f, shutdown := newDNSShutdownFixture(t, signal)
				shutdown()
				done, _ := startDNSShutdownRun(t, f, mode)
				waitDNSShutdownRun(t, done, mode)
				require.NoError(t, f.conn.SetReadDeadline(time.Now().Add(50*time.Millisecond)))
				_, _, err := f.conn.ReadFrom(make([]byte, 4096))
				var netErr net.Error
				require.ErrorAs(t, err, &netErr)
				require.True(t, netErr.Timeout(), "shutdown DNS task must not send queries")
				require.Empty(t, f.worker.jobChans)
			})
		}
	}
}

func TestDNSShutdownDiscardsCompletedResult(t *testing.T) {
	for _, signal := range []string{"terminate", "global-exit"} {
		t.Run(signal, func(t *testing.T) {
			f, shutdown := newDNSShutdownFixture(t, signal)
			d := newDialer(f.task(t), f.ipt)
			require.NoError(t, d.task.RenderTemplateAndInit(nil))
			done := make(chan error, 1)
			go func() { done <- d.runTask() }()
			f.reply(t)
			require.NoError(t, <-done)
			// Shutdown can arrive after a successful query but before result enqueueing.
			shutdown()
			require.NoError(t, d.feedIO())
			require.Empty(t, f.worker.jobChans)
			require.Zero(t, d.seqNumber)
		})
	}
}

func TestDNSShutdownWatcherAllowsRepeatedNormalRuns(t *testing.T) {
	f, _ := newDNSShutdownFixture(t, "terminate")
	d := newDialer(f.task(t), f.ipt)
	require.NoError(t, d.task.RenderTemplateAndInit(nil))
	for i := 0; i < 2; i++ {
		done := make(chan error, 1)
		go func() { done <- d.runTask() }()
		f.reply(t)
		require.NoError(t, <-done)
		_, fields := d.task.GetResults()
		require.Equal(t, int64(1), fields["success"])
	}
	d.stop()
}
