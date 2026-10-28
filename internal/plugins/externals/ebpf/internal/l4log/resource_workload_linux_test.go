//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l4log

import (
	"net"
	"os"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/vishvananda/netns"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/testuitls/resourceprobe"
)

func resourceNamespace(t *testing.T) netns.NsHandle {
	t.Helper()
	type result struct {
		ns  netns.NsHandle
		err error
	}
	done := make(chan result, 1)
	go func() {
		runtime.LockOSThread()
		unlock := true
		defer func() {
			if unlock {
				runtime.UnlockOSThread()
			}
		}()
		previous, err := netns.Get()
		if err != nil {
			done <- result{err: err}
			return
		}
		defer previous.Close() //nolint:errcheck
		next, err := netns.New()
		if err != nil {
			done <- result{err: err}
			return
		}
		if err := netns.Set(previous); err != nil {
			unlock = false
			_ = next.Close()
			done <- result{err: err}
			return
		}
		done <- result{ns: next}
	}()
	value := <-done
	if value.err != nil {
		t.Fatal(value.err)
	}
	t.Cleanup(func() {
		if err := value.ns.Close(); err != nil {
			t.Error(err)
		}
	})
	return value.ns
}

func TestSocketResourceWorkload(t *testing.T) {
	resourceprobe.Require(t)
	if os.Geteuid() != 0 {
		t.Fatal("requires an isolated privileged network namespace")
	}
	kind := os.Getenv("DK_EBPF_RESOURCE_CASE")
	if kind == "namespace-diag" || kind == "namespace-switch" {
		count, err := strconv.Atoi(os.Getenv("DK_EBPF_RESOURCE_NS"))
		if err != nil || count < 1 || count > 128 {
			t.Fatal("namespace count must be in 1..128")
		}
		handles := make([]*netnsHandle, 0, count)
		for i := 0; i < count; i++ {
			ns := resourceNamespace(t)
			var listener net.Listener
			var listenErr error
			if err := CallWithNetNS(ns, func() {
				listener, listenErr = net.Listen("tcp4", "0.0.0.0:18080")
			}); err != nil {
				t.Fatal(err)
			}
			if listenErr != nil {
				t.Fatal(listenErr)
			}
			t.Cleanup(func() {
				if err := listener.Close(); err != nil {
					t.Error(err)
				}
			})
			handle := newNetNsHandle(false, false, ns)
			if records, err := handle.listenDiag(); err != nil || len(records) != 1 || records[0].Port != 18080 {
				t.Fatalf("warm namespace diagnostic: %v %v", records, err)
			}
			handles = append(handles, handle)
		}
		resourceprobe.Run(t, func() any {
			const rounds = 10
			for i := 0; i < rounds; i++ {
				for _, handle := range handles {
					if kind == "namespace-switch" {
						if err := CallWithNetNS(handle.netns, func() {}); err != nil {
							t.Fatal(err)
						}
					} else if records, err := handle.listenDiag(); err != nil || len(records) != 1 || records[0].Port != 18080 {
						t.Fatalf("namespace diagnostic: %v %v", records, err)
					}
				}
			}
			return map[string]any{"kind": kind, "namespaces": count, "rounds": rounds, "queries": count * rounds}
		})
		return
	}
	if kind != "listen-diag" && kind != "listen-proc" {
		t.Fatal("unknown socket workload", kind)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := listener.Close(); err != nil {
			t.Error(err)
		}
	})
	count, err := strconv.Atoi(os.Getenv("DK_EBPF_RESOURCE_CONNECTIONS"))
	if err != nil || count < 0 || count > 2048 {
		t.Fatal("connection count must be in 0..2048")
	}
	connections := make([]net.Conn, 0, 2*count)
	t.Cleanup(func() {
		for _, c := range connections {
			if err := c.Close(); err != nil {
				t.Error(err)
			}
		}
	})
	for i := 0; i < count; i++ {
		client, err := net.DialTimeout("tcp4", listener.Addr().String(), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		server, err := listener.Accept()
		if err != nil {
			_ = client.Close()
			t.Fatal(err)
		}
		connections = append(connections, client, server)
	}
	state := currentListenerRefresh(t)
	if kind == "listen-proc" {
		state.diagUnavailableUntil = time.Now().Add(time.Hour)
	}
	query := func() {
		t.Helper()
		records, err := state.read()
		if err != nil {
			t.Fatal(err)
		}
		found := 0
		for _, record := range records {
			if record.Port == listener.Addr().(*net.TCPAddr).Port && record.IP == "127.0.0.1" {
				found++
			}
		}
		if found != 1 {
			t.Fatalf("listener found %d times", found)
		}
	}
	query()
	resourceprobe.Run(t, func() any {
		const rounds = 20
		for i := 0; i < rounds; i++ {
			query()
		}
		return map[string]any{"kind": kind, "established_sockets": len(connections), "queries": rounds}
	})
}
