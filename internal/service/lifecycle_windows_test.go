// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package service

import (
	"errors"
	T "testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows/svc"
)

type nativeServiceFixture struct {
	states       []svc.State
	queryErr     error
	controlErr   error
	controlCalls int
	startErr     error
	startCalls   int
}

func (s *nativeServiceFixture) Start(args ...string) error {
	s.startCalls++
	return s.startErr
}

func TestWindowsStartStates(t *T.T) {
	for _, tc := range []struct {
		name   string
		states []svc.State
		calls  int
	}{
		{"running", []svc.State{svc.Running}, 0},
		{"stopped", []svc.State{svc.Stopped, svc.StartPending, svc.Running}, 1},
		{"starting", []svc.State{svc.StartPending, svc.Running}, 0},
		{"stopping", []svc.State{svc.StopPending, svc.Stopped, svc.StartPending, svc.Running}, 1},
	} {
		t.Run(tc.name, func(t *T.T) {
			s := &nativeServiceFixture{states: tc.states}
			require.NoError(t, startWindowsService(s, time.Second, time.Millisecond))
			assert.Equal(t, tc.calls, s.startCalls)
		})
	}
	failure := errors.New("access denied")
	require.ErrorIs(t, startWindowsService(&nativeServiceFixture{
		states: []svc.State{svc.Stopped}, startErr: failure,
	}, time.Second, time.Millisecond), failure)
	require.ErrorContains(t, startWindowsService(&nativeServiceFixture{
		states: []svc.State{svc.Stopped, svc.StartPending, svc.Stopped},
	}, time.Second, time.Millisecond), "stopped during startup")
	require.ErrorContains(t, startWindowsService(&nativeServiceFixture{
		states: []svc.State{svc.StartPending},
	}, 5*time.Millisecond, time.Millisecond), "timed out")
}

func (s *nativeServiceFixture) Query() (svc.Status, error) {
	state := s.states[0]
	if len(s.states) > 1 {
		s.states = s.states[1:]
	}
	return svc.Status{State: state}, s.queryErr
}

func (s *nativeServiceFixture) Control(cmd svc.Cmd) (svc.Status, error) {
	s.controlCalls++
	return svc.Status{State: svc.StopPending}, s.controlErr
}

func TestWindowsStopPendingStates(t *T.T) {
	for _, tc := range []struct {
		name   string
		states []svc.State
		calls  int
	}{
		{"stopped", []svc.State{svc.Stopped}, 0},
		{"running", []svc.State{svc.Running, svc.StopPending, svc.Stopped}, 1},
		{"paused", []svc.State{svc.Paused, svc.StopPending, svc.Stopped}, 1},
		{"already-stopping", []svc.State{svc.StopPending, svc.StopPending, svc.Stopped}, 0},
		{"starting", []svc.State{svc.StartPending, svc.Running, svc.StopPending, svc.Stopped}, 1},
	} {
		t.Run(tc.name, func(t *T.T) {
			s := &nativeServiceFixture{states: tc.states}
			require.NoError(t, stopWindowsService(s, time.Second, time.Millisecond))
			assert.Equal(t, tc.calls, s.controlCalls)
		})
	}
}

func TestWindowsStopTimeoutAndErrors(t *T.T) {
	failure := errors.New("access denied")
	for _, s := range []*nativeServiceFixture{
		{states: []svc.State{svc.Running}, queryErr: failure},
		{states: []svc.State{svc.Running}, controlErr: failure},
	} {
		require.ErrorIs(t, stopWindowsService(s, time.Second, time.Millisecond), failure)
	}
	s := &nativeServiceFixture{states: []svc.State{svc.StopPending}}
	started := time.Now()
	require.ErrorContains(t, stopWindowsService(s, 5*time.Millisecond, time.Millisecond), "timed out")
	assert.Less(t, time.Since(started), time.Second, "timeout must exit the polling loop")
}
