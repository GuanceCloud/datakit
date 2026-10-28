//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l4log

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/vishvananda/netns"
	"golang.org/x/sys/unix"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netrole"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/procwatch"
)

const listenerRefreshInterval = 10 * time.Second

type listenerRefresh struct {
	namespace            procwatch.NetworkNamespace
	diagUnavailableUntil time.Time
}

// StartListenerMonitor shares one refresh across ebpf-net and bpf-netlog, also
// when packet capture is disabled. Namespace discovery reuses procwatch's cached
// inventory. No process FD walk or per-connection refresh goroutine is needed.
func StartListenerMonitor(parent context.Context) func() {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer netrole.TCP.Retain(nil)
		runListenerMonitor(ctx, &netrole.TCP, listenerRefreshInterval,
			func() ([]procwatch.NetworkNamespace, error) {
				return procwatch.SharedNamespaceCatalog().NamespacesWithRefresh(listenerRefreshInterval)
			},
			(*listenerRefresh).read)
	}()
	return func() { cancel(); <-done }
}

type scheduledListener struct {
	listenerRefresh
	next     time.Time
	ready    bool
	inFlight bool
}

type listenerJob struct {
	owner   *scheduledListener
	refresh listenerRefresh
	rows    []*tcpPortInf
	err     error
}

// A fixed worker pool consumes one job at a time, with no prefilled namespace
// backlog. Due successful namespaces take priority over unconfirmed ones, so a
// long initial/failing scan cannot expire healthy listener evidence.
func runListenerMonitor(ctx context.Context, listeners *netrole.Listeners, interval time.Duration,
	discover func() ([]procwatch.NetworkNamespace, error), read func(*listenerRefresh) ([]*tcpPortInf, error),
) {
	jobs := make(chan listenerJob)
	results := make(chan listenerJob, 4)
	inventory := make(chan []procwatch.NetworkNamespace)
	var workers sync.WaitGroup
	workers.Add(5)
	defer workers.Wait()
	for i := 0; i < 4; i++ {
		go func() {
			defer workers.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case job := <-jobs:
					if ctx.Err() != nil {
						return
					}
					job.rows, job.err = read(&job.refresh)
					select {
					case results <- job:
					case <-ctx.Done():
						return
					}
				}
			}
		}()
	}
	// Discovery has its own lane: a proc inventory refresh must not prevent the
	// scheduler from consuming completed listener reads or renewing healthy entries.
	go func() {
		defer workers.Done()
		timer := time.NewTimer(0)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			if ctx.Err() != nil {
				return
			}
			namespaces, err := discover()
			if err != nil {
				log.Debugf("refresh listener namespaces: %v", err)
			} else {
				select {
				case inventory <- namespaces:
				case <-ctx.Done():
					return
				}
			}
			timer.Reset(interval)
		}
	}()
	states := make(map[uint32]*scheduledListener)
	timer := time.NewTimer(interval)
	defer timer.Stop()
	for {
		now := time.Now()
		next, wake := nextListenerRefresh(states, now)
		var dispatch chan listenerJob
		var job listenerJob
		if next != nil {
			dispatch, job = jobs, listenerJob{owner: next, refresh: next.listenerRefresh}
		}
		var tick <-chan time.Time
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		if !wake.IsZero() {
			timer.Reset(max(time.Nanosecond, time.Until(wake)))
			tick = timer.C
		}
		select {
		case <-ctx.Done():
			return
		case namespaces := <-inventory:
			active := make(map[uint32]struct{}, len(namespaces))
			for _, ns := range namespaces {
				active[ns.ID] = struct{}{}
				state := states[ns.ID]
				if state == nil {
					state = &scheduledListener{}
					states[ns.ID] = state
				}
				state.namespace = ns
			}
			for id := range states {
				if _, ok := active[id]; !ok {
					delete(states, id)
				}
			}
			listeners.Retain(active)
		case dispatch <- job:
			next.inFlight = true
		case result := <-results:
			id := result.refresh.namespace.ID
			state := states[id]
			if state != result.owner {
				continue
			}
			state.inFlight = false
			state.diagUnavailableUntil = result.refresh.diagUnavailableUntil
			state.next = time.Now().Add(interval)
			state.ready = result.err == nil
			if result.err != nil {
				log.Debugf("refresh listeners in namespace %d: %v", id, result.err)
			} else {
				listeners.Update(id, result.rows, time.Now())
			}
		case <-tick:
		}
	}
}

func nextListenerRefresh(states map[uint32]*scheduledListener, now time.Time) (*scheduledListener, time.Time) {
	var chosen *scheduledListener
	var wake time.Time
	for _, state := range states {
		if state.inFlight {
			continue
		}
		if state.next.After(now) {
			if wake.IsZero() || state.next.Before(wake) {
				wake = state.next
			}
			continue
		}
		if chosen == nil || state.ready && !chosen.ready || state.ready == chosen.ready && (state.next.Before(chosen.next) || state.next.Equal(chosen.next) && state.namespace.ID < chosen.namespace.ID) {
			chosen = state
		}
	}
	return chosen, wake
}

func (state *listenerRefresh) read() ([]*tcpPortInf, error) {
	ns := state.namespace
	handle, err := netns.GetFromPath(ns.Path)
	if err != nil {
		return nil, err
	}
	defer handle.Close() //nolint:errcheck
	var stat unix.Stat_t
	if err := unix.Fstat(int(handle), &stat); err != nil {
		return nil, err
	}
	if uint32(stat.Ino) != ns.ID {
		return nil, fmt.Errorf("listener namespace changed")
	}
	nns := netnsHandle{nsStr: strconv.FormatUint(uint64(ns.ID), 10), netns: handle}
	if !time.Now().Before(state.diagUnavailableUntil) {
		rows, err := nns.listenDiag()
		if err == nil {
			return rows, nil
		}
		state.diagUnavailableUntil = time.Now().Add(time.Minute)
	}
	// The proc portal is verified again after reading: PID reuse/setns must not
	// publish another namespace's listeners. Only a complete family pair is used.
	if filepath.Base(ns.Path) != "net" || filepath.Base(filepath.Dir(ns.Path)) != "ns" {
		return nil, fmt.Errorf("listener namespace has no verified proc portal")
	}
	info := newNsInf(nns.nsStr)
	if !info.portListenAt(filepath.Join(filepath.Dir(filepath.Dir(ns.Path)), "net")) {
		return nil, fmt.Errorf("read listener proc snapshot: %v", info.err)
	}
	if err := unix.Stat(ns.Path, &stat); err != nil {
		return nil, err
	}
	if uint32(stat.Ino) != ns.ID {
		return nil, fmt.Errorf("listener proc namespace changed")
	}
	return info.portInf, nil
}
