// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package ebpflifecycle

import (
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/sys/unix"
)

const (
	DefaultLegacyProbeThreshold = 200
	MaxLegacyProbeThreshold     = maxInventoryRecords
)

type definitionKey struct{ control, kind, target string }

func probeDefinition(event Event) (definitionKey, bool) {
	line := strings.TrimSpace(event.Definition)
	end := strings.IndexAny(line, " \t")
	if end < 0 {
		return definitionKey{}, false
	}
	kind, _, _ := strings.Cut(line[:end], ":")
	return definitionKey{filepath.Base(event.Control), kind, strings.TrimSpace(line[end:])}, true
}

// These are historical DK attachment candidates, not proof of ownership.
// Keep the allowlist narrower than the general SDK-name inventory parser.
func legacyKernelSymbol(symbol string) bool {
	switch symbol {
	case "__nf_conntrack_hash_insert", "__skb_recv_udp", "__tcp_retransmit_skb",
		"_ip6_local_out", "_ip_local_out", "__kfree_skb", "_kfree_skb", "__nf_conntrack_confirm",
		"do_sendfile", "do_tcp_sendpages", "inet6_bind", "inet_bind", "inet_csk_accept", "inet_csk_listen_stop",
		"ip6_append_data", "ip6_flush_pending_frames", "ip6_make_skb", "ip6_xmit", "ip_append_data", "ip_make_skb",
		"ip_vs_update_conntrack", "nf_conntrack_alter_reply", "nf_conntrack_free", "nf_conntrack_hash_check_insert",
		"nf_ct_delete", "nf_ct_delete_from_lists", "sched_getaffinity", "sk_destruct", "sock_common_getsockopt", "sockfd_lookup_light",
		"tcp_cleanup_rbuf", "tcp_close", "tcp_connect", "tcp_done", "tcp_finish_connect", "tcp_getsockopt", "tcp_read_sock",
		"tcp_recvmsg", "tcp_reset", "tcp_retransmit_skb", "tcp_retransmit_timer", "tcp_send_active_reset", "tcp_send_probe0",
		"tcp_sendmsg", "tcp_sendmsg_locked", "tcp_sendpage", "tcp_sendpage_locked", "tcp_set_state", "tcp_splice_read",
		"tcp_v4_conn_request", "tcp_v4_connect", "tcp_v4_destroy_sock", "tcp_v4_syn_recv_sock", "tcp_v6_conn_request",
		"tcp_v6_connect", "tcp_v6_syn_recv_sock", "udp_destroy_sock", "udp_recvmsg", "udp_sendmsg", "udp_v6_push_pending_frames",
		"udpv6_destroy_sock", "udpv6_recvmsg", "udpv6_sendmsg":
		return true
	}
	return false
}

func legacySymbolName(event Event, symbol, kind string) bool {
	if len(kind) == 0 {
		return false
	}
	if strings.HasPrefix(event.Group, "ebpf_") {
		return event.Name == symbol
	}
	for _, name := range []string{symbol, symbol[:min(10, len(symbol))]} {
		if strings.HasPrefix(event.Name, kind[:1]+"_"+name+"_") {
			return true
		}
	}
	return false
}

func bulkLegacyCandidate(event Event, key definitionKey) bool {
	if event.Class != LegacyGeneric || len(strings.Fields(event.Definition)) != 2 {
		return false
	}
	if key.control == "kprobe_events" {
		symbol, offset, hasOffset := strings.Cut(key.target, "+")
		return (!hasOffset || offset == "0" || offset == "0x0") && legacyKernelSymbol(symbol) && legacySymbolName(event, symbol, key.kind)
	}
	if key.control != "uprobe_events" || !strings.HasPrefix(key.target, "/") {
		return false
	}
	i := strings.LastIndexByte(key.target, ':')
	if i < 1 {
		return false
	}
	if _, err := strconv.ParseUint(strings.TrimPrefix(key.target[i+1:], "0x"), 16, 64); err != nil {
		return false
	}
	for _, symbol := range []string{"BIO_free", "BIO_new_socket", "SSL_free", "SSL_new", "SSL_read", "SSL_read_ex", "SSL_set_bio",
		"SSL_set_fd", "SSL_shutdown", "SSL_write", "SSL_write_ex", "runtime_execute", "go_runtime_execute", "readline"} {
		if legacySymbolName(event, symbol, key.kind) {
			return true
		}
	}
	return false
}

// bulkLegacyDefinitions responds to total historical-candidate pressure, even
// when definitions differ. Multi-definition/shared events remain excluded.
func bulkLegacyDefinitions(events []Event, threshold int) (map[string]bool, int) {
	if threshold <= 0 {
		return nil, 0
	}
	ids := make(map[string]int)
	for _, event := range events {
		if event.Class == LegacyGeneric {
			ids[event.Control+":"+event.ID()]++
		}
	}
	if len(ids) < threshold {
		return nil, 0
	}
	selected := make(map[string]bool)
	for _, event := range events {
		key, ok := probeDefinition(event)
		if ok && ids[event.Control+":"+event.ID()] == 1 && bulkLegacyCandidate(event, key) {
			selected[event.Control+":"+event.ID()] = true
		}
	}
	if len(selected) < threshold {
		return nil, 0
	}
	return selected, len(selected)
}

var ErrUnverifiedKernel = errors.New("tracefs removal protection unverified")

var checkRemovalKernel = sync.OnceValue(func() error {
	var info unix.Utsname
	if err := unix.Uname(&info); err != nil {
		return err
	}
	release := unix.ByteSliceToString(info.Release[:])
	if !bulkLegacyKernelSupported(release) {
		return fmt.Errorf("%w on %q: requires fixed upstream Linux 3.10.10+ or standard EL7 3.10.0-123+ x86_64", ErrUnverifiedKernel, release)
	}
	return nil
})
