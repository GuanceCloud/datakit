//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package dnsflow

import (
	"errors"
	"net"
	"os"
	"testing"
	"time"

	"github.com/google/gopacket/afpacket"
	"golang.org/x/net/bpf"
	"golang.org/x/sys/unix"
)

// Run as root in a disposable network namespace with loopback up. Two sockets
// see the exact same traffic while their readers are paused; only retirement
// timing differs, and both retain eight default 512 KiB blocks.
func TestNativeDNSRingReaderStall(t *testing.T) {
	if os.Getenv("DK_EBPF_DNS_STALL_TEST") != "1" {
		t.Skip("requires isolated privileged network namespace")
	}
	current, err := NewTPacketDNS()
	if err != nil {
		t.Fatal(err)
	}
	defer current.Close()
	previous, err := afpacket.NewTPacket(afpacket.OptNumBlocks(dnsCaptureSocketBlocks), afpacket.OptPollTimeout(20*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	defer previous.Close()
	filter, err := dnsSocketFilter()
	if err != nil {
		t.Fatal(err)
	}
	if err := previous.SetBPF(filter); err != nil {
		t.Fatal(err)
	}
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 53})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	client, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	payload := make([]byte, 12)
	payload[2] = 0x80
	const messages = 100
	for i := 0; i < messages; i++ {
		payload[0] = byte(i)
		if _, err := server.WriteToUDP(payload, client.LocalAddr().(*net.UDPAddr)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Do not change the filter until both sockets have retired their tail.
	time.Sleep(dnsCaptureBlockTimeout + 30*time.Millisecond)
	drain := func(socket *afpacket.TPacket) (int, afpacket.SocketStatsV3) {
		t.Helper()
		if err := socket.SetBPF([]bpf.RawInstruction{{Op: unix.BPF_RET | unix.BPF_K}}); err != nil {
			t.Fatal(err)
		}
		seen := 0
		for {
			_, _, err := socket.ZeroCopyReadPacketData()
			if errors.Is(err, afpacket.ErrTimeout) {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			seen++
		}
		_, stats, err := socket.SocketStats()
		if err != nil {
			t.Fatal(err)
		}
		return seen, stats
	}
	oldSeen, oldStats := drain(previous)
	newSeen, newStats := drain(current)
	t.Logf("same_traffic=%d ring_bytes=%d old_seen=%d old_drops=%d old_freezes=%d new_seen=%d new_drops=%d new_freezes=%d", messages, dnsCaptureSocketBlocks*afpacket.DefaultBlockSize, oldSeen, oldStats.Drops(), oldStats.QueueFreezes(), newSeen, newStats.Drops(), newStats.QueueFreezes())
	if oldStats.Drops() == 0 {
		t.Fatal("control did not reproduce retired-block exhaustion")
	}
	if newStats.Drops() != 0 || newStats.QueueFreezes() != 0 {
		t.Fatal("same-size candidate did not tolerate the scheduling stall")
	}
	if newSeen < int(newStats.Packets()) || newSeen < messages {
		t.Fatal("candidate did not drain every admitted packet")
	}
}
