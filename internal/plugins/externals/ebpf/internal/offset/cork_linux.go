//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package offset

import (
	"context"
	"fmt"
	"net"
	"runtime"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
)

func kernelGuessNeedsIPv6Cork(offset *OffsetGuessC, ipv6Disabled bool) bool {
	return (offset == nil || offset.offset_inet_cork_fl == 0) && ipv6CorkValidationRequired(ipv6Disabled)
}
func ipv6CorkValidationRequired(ipv6Disabled bool) bool {
	if ipv6Disabled {
		return false
	}
	version, err := bpfutil.CurrentKernelVersion()
	return err != nil || version >= 0x0005001200000000
}

func guessIPv6Cork(rt *bpfutil.Runtime, guessed *OffsetGuessC) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	port, err := runUDPServer(ctx, "udp6", "::1")
	if err != nil {
		return fmt.Errorf("IPv6 cork discovery listener: %w", err)
	}
	m, err := rt.LookupMap("bpfmap_offset_guess")
	if err != nil {
		return err
	}
	peer := &net.UDPAddr{IP: net.IPv6loopback, Port: int(port)}
	loopback := [4]uint32{0, 0, 0, 1 << 24}
	status := newGuessStatus()
	copyOffset(guessed, &status)
	status.conn_type = ConnL3IPv6 | ConnL4UDP
	// Confirm using independent sockets so an accidental port match cannot
	// become a persistent offset in the cache.
	for candidate, matches := uint64(0), 0; candidate <= 256; {
		conn, err := net.ListenUDP("udp6", &net.UDPAddr{IP: net.IPv6loopback})
		if err != nil {
			return err
		}
		sport, err := portFromAddr(conn.LocalAddr())
		if err == nil {
			status.offset_inet_cork_fl = candidate
			status.state = 0
			err = updateMapGuessStatus(m, &status)
		}
		if err == nil {
			_, err = conn.WriteToUDP([]byte("offset"), peer)
		}
		closeErr := conn.Close()
		if err != nil {
			return fmt.Errorf("IPv6 cork discovery send: %w", err)
		}
		if closeErr != nil {
			return closeErr
		}
		actual, err := readMapGuessStatus(m)
		if err != nil {
			return err
		}
		if actual.state == 0 {
			return fmt.Errorf("IPv6 cork discovery probe missed event")
		}
		if actual.saddr == loopback && actual.daddr == loopback && actual.sport == sport && actual.dport == port {
			matches++
			if matches > MINSUCCESS {
				guessed.offset_inet_cork_fl = candidate
				return nil
			}
		} else {
			candidate += 4
			matches = 0
		}
	}
	return fmt.Errorf("IPv6 cork discovery exceeded 256 bytes")
}
