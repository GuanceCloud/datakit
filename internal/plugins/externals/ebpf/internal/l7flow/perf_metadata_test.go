// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package l7flow

import (
	"context"
	"encoding/binary"
	"testing"
	"time"
	"unsafe"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/procwatch"
)

func TestPerfReaderDoesNotWaitForProcessMetadata(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	entered, release := make(chan uint64, 1), make(chan struct{})
	watcher := &ConnWatcher{trace: &NetTrace{}, stopCh: ctx.Done(), prepare: func(conn *comm.ConnectionInfo, birth uint64, _ *procwatch.GenerationLookup) bool {
		entered <- birth
		<-release
		return false
	}}
	watcher.startEventWorkers(ctx)
	defer func() { close(release); cancel(); watcher.workers.Wait() }()
	tracer := &Tracer{connWatcher: watcher, selfPid: 1}
	raw := make([]byte, eventsHdrSize+commHdrSize)
	binary.LittleEndian.PutUint32(raw, 1)
	hdr := (*CNetEventComm)(unsafe.Pointer(&raw[eventsHdrSize]))
	hdr.meta.sk_inf.uni_id.ktime = 12345
	hdr.meta.sk_inf.conn.pid = 2
	done := make(chan struct{})
	go func() { tracer.PerfEventHandle(0, raw, nil, nil); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("reader waited for metadata")
	}
	select {
	case birth := <-entered:
		if birth != 12345 {
			t.Fatal("connection generation lost", birth)
		}
	case <-time.After(time.Second):
		t.Fatal("worker did not resolve metadata")
	}
}

func TestEventWorkersOwnMetadataValidation(t *testing.T) {
	t.Setenv(connWatcherWorkersEnv, "2")
	ctx, cancel := context.WithCancel(context.Background())
	release := make(chan struct{})
	type prepared struct {
		pid    uint32
		lookup *procwatch.GenerationLookup
	}
	entered := make(chan prepared, 3)
	watcher := &ConnWatcher{
		trace: &NetTrace{}, stopCh: ctx.Done(),
		prepare: func(conn *comm.ConnectionInfo, _ uint64, lookup *procwatch.GenerationLookup) bool {
			entered <- prepared{conn.Pid, lookup}
			if conn.Pid == 1 {
				<-release
			}
			return false
		},
	}
	watcher.startEventWorkers(ctx)
	defer func() { close(release); cancel(); watcher.workers.Wait() }()
	send := func(worker int, pid uint32) {
		data := getNetwrkData(0)
		data.Conn.Pid = pid
		watcher.eventQueues[worker] <- connWatcherTask{netdata: data}
	}
	read := func() prepared {
		t.Helper()
		select {
		case result := <-entered:
			if result.lookup == nil {
				t.Fatal("worker omitted its generation validator")
			}
			return result
		case <-time.After(time.Second):
			t.Fatal("one blocked metadata preparation stalled another worker")
			return prepared{}
		}
	}
	send(0, 1)
	first := read()
	send(1, 2)
	second := read()
	if first.lookup == second.lookup {
		t.Fatal("workers shared mutable generation validation state")
	}
	send(1, 3)
	third := read()
	if second.lookup != third.lookup {
		t.Fatal("worker discarded its validation scope between events")
	}
}
