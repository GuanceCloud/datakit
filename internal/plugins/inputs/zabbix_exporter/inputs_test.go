// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package exporter

import (
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils"
	"github.com/robfig/cron/v3"
	"github.com/stretchr/testify/require"
)

func TestTerminateAfterStartupFailure(t *testing.T) {
	for _, tc := range []struct {
		name     string
		mysql    *Mysql
		postgres *Postgresql
	}{
		{name: "missing database"},
		{name: "both databases", mysql: &Mysql{}, postgres: &Postgresql{}},
		{name: "invalid postgres", postgres: &Postgresql{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ipt := &Input{Mysql: tc.mysql, Postgresql: tc.postgres, Ex: &ExporterV5{}, semStop: cliutils.NewSem()}
			ipt.Run()
			require.Nil(t, ipt.Ex.stopChan)
			require.NotPanics(t, func() {
				ipt.Terminate()
				ipt.Terminate()
			})
			select {
			case <-ipt.semStop.Wait():
			default:
				t.Fatal("stop signal was not sent")
			}
		})
	}
}

func TestTerminateDuringInitialization(t *testing.T) {
	ipt := &Input{Ex: &ExporterV5{}, semStop: cliutils.NewSem()}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 20; i++ {
			ipt.Terminate()
		}
	}()
	// Terminate must not access the exporter channel while Run initializes it.
	ipt.Ex.stopChan = make(chan struct{})
	<-done
	select {
	case <-ipt.semStop.Wait():
	default:
		t.Fatal("stop signal was not sent")
	}
	select {
	case <-ipt.Ex.stopChan:
		t.Fatal("Terminate closed the channel owned by Run")
	default:
	}
	ipt.exit() // Simulate Run's cleanup after receiving the stop signal.
	select {
	case <-ipt.Ex.stopChan:
	default:
		t.Fatal("exit did not close the exporter channel")
	}
	ipt.Terminate()
}

func TestTerminateWithoutInitialization(t *testing.T) {
	ipt := &Input{}
	require.NotPanics(t, func() {
		ipt.Terminate()
		ipt.Terminate()
	})
}

func TestExitStopsRefresh(t *testing.T) {
	c := cron.New()
	started := make(chan struct{}, 10)
	release := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
		<-c.Stop().Done()
	})
	_, err := c.AddFunc("@every 1s", func() {
		started <- struct{}{}
		<-release
	})
	require.NoError(t, err)
	c.Start()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("refresh did not start")
	}
	ipt := &Input{
		cacheData: &CacheData{cron: c},
		Ex:        &ExporterV5{stopChan: make(chan struct{})},
	}
	done := make(chan struct{})
	go func() {
		ipt.exit()
		close(done)
	}()
	select {
	case <-ipt.Ex.stopChan:
	case <-time.After(5 * time.Second):
		t.Fatal("exporter did not stop")
	}
	select {
	case <-done:
		t.Fatal("exit returned before the running refresh finished")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("exit did not return after refresh finished")
	}
	select {
	case <-started:
		t.Fatal("refresh was scheduled after exit")
	case <-time.After(1200 * time.Millisecond):
	}
}

func TestExitWithUnstartedCron(t *testing.T) {
	ipt := &Input{cacheData: &CacheData{cron: cron.New()}}
	done := make(chan struct{})
	go func() {
		ipt.exit()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("exit blocked on an unstarted cron")
	}
}
