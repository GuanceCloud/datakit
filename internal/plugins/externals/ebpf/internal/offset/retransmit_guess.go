//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package offset

import (
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

// Drop ACKs only on our private client socket. The entry snapshot separates
// RTO's already-updated lost counter from the unchanged total_retrans. Recovery
// separates retrans_out, and varied payload lengths exclude byte counters.
// The existing candidate intersection must agree across both sockets.
func (g *diagnosticGuesser) tcpRetransmits() error {
	for _, size := range []int{337, 911} {
		if err := g.tcpRetransmit(size); err != nil {
			return err
		}
	}
	return nil
}

func (g *diagnosticGuesser) tcpRetransmit(size int) error {
	listener, port, err := diagnosticListener(17, 8192)
	if err != nil {
		return err
	}
	defer unix.Close(listener) //nolint:errcheck
	if err := g.port(port); err != nil {
		return err
	}
	client, err := diagnosticConnect(port, g.deadline)
	if err != nil {
		return err
	}
	defer unix.Close(client) //nolint:errcheck
	// Abort pending private traffic even if a challenge fails with its ACK
	// filter still installed; a plain close could leave kernel retries alive.
	if err := unix.SetsockoptLinger(client, unix.SOL_SOCKET, unix.SO_LINGER, &unix.Linger{Onoff: 1}); err != nil {
		return err
	}
	if err := diagnosticPoll(listener, unix.POLLIN, g.deadline); err != nil {
		return err
	}
	server, _, err := unix.Accept4(listener, unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK)
	if err != nil {
		return err
	}
	defer unix.Close(server)                                             //nolint:errcheck
	defer g.control.Update(uint32(0), diagnosticControl{}, unix.BPF_ANY) //nolint:errcheck
	if err := g.retransmitSnapshot(client); err != nil {
		return err
	}
	filter := unix.SockFilter{Code: unix.BPF_RET | unix.BPF_K, K: 0}
	for round := 0; round < 2; round++ {
		before, err := unix.GetsockoptTCPInfo(client, unix.SOL_TCP, unix.TCP_INFO)
		if err != nil {
			return err
		}
		if err := unix.SetsockoptSockFprog(client, unix.SOL_SOCKET, unix.SO_ATTACH_FILTER, &unix.SockFprog{Len: 1, Filter: &filter}); err != nil {
			return err
		}
		if err := g.syn.Update(uint32(0), diagnosticSnapshot{}, unix.BPF_ANY); err != nil {
			return err
		}
		if err := diagnosticWrite(client, size); err != nil {
			return err
		}
		if err := g.waitRetransmit(client, before.Total_retrans); err != nil {
			return err
		}
		var entry diagnosticSnapshot
		if err := g.syn.Lookup(uint32(0), &entry); err != nil {
			return err
		}
		after, err := unix.GetsockoptTCPInfo(client, unix.SOL_TCP, unix.TCP_INFO)
		if err != nil {
			return err
		}
		// TLP bypasses this outer entry. Use its first snapshot only when one
		// segment was accounted; an intervening TLP plus RTO would advance twice.
		if entry.Calls == 1 && entry.Error == 0 && after.Total_retrans == before.Total_retrans+1 {
			g.observe(entry, map[string]uint32{"offset_tcp_total_retrans": before.Total_retrans})
		}
		if err := g.retransmitSnapshot(client); err != nil {
			return err
		}
		if err := unix.SetsockoptInt(client, unix.SOL_SOCKET, unix.SO_DETACH_FILTER, 0); err != nil {
			return err
		}
		// The server's data acknowledges the outstanding request immediately.
		if err := diagnosticRead(server, size, g.deadline); err != nil {
			return err
		}
		if err := diagnosticWrite(server, 1); err != nil {
			return err
		}
		if err := diagnosticRead(client, 1, g.deadline); err != nil {
			return err
		}
		if err := g.retransmitSnapshot(client); err != nil {
			return err
		}
	}
	return nil
}

func (g *diagnosticGuesser) waitRetransmit(fd int, previous uint32) error {
	for {
		info, err := unix.GetsockoptTCPInfo(fd, unix.SOL_TCP, unix.TCP_INFO)
		if err != nil {
			return err
		}
		if info.Total_retrans > previous {
			return nil
		}
		if time.Now().After(g.deadline) {
			return fmt.Errorf("private TCP retransmit self-test deadline exceeded")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (g *diagnosticGuesser) retransmitSnapshot(fd int) error {
	for attempt := 0; attempt < 3; attempt++ {
		before, err := unix.GetsockoptTCPInfo(fd, unix.SOL_TCP, unix.TCP_INFO)
		if err != nil {
			return err
		}
		snapshot, err := g.snapshot(fd)
		if err != nil {
			return err
		}
		after, err := unix.GetsockoptTCPInfo(fd, unix.SOL_TCP, unix.TCP_INFO)
		if err != nil {
			return err
		}
		if before.Total_retrans == after.Total_retrans {
			g.observe(snapshot, map[string]uint32{"offset_tcp_total_retrans": after.Total_retrans})
			return nil
		}
	}
	return fmt.Errorf("private TCP retransmit counter did not settle")
}
