//go:build linux
// +build linux

package netflow

import (
	"testing"
)

func TestDisabledNetflowProgramsDisableUDPWhenNotEnabled(t *testing.T) {
	SetEnableUDP(false)
	t.Cleanup(func() { SetEnableUDP(false) })

	disabled := disabledNetflowPrograms(0x0005000000000000, false, false)
	want := map[string]struct{}{
		"kprobe__ip_make_skb":      {},
		"kprobe__ip6_make_skb":     {},
		"kprobe__udp_recvmsg":      {},
		"kretprobe__udp_recvmsg":   {},
		"kprobe__udp_sendmsg":      {},
		"kretprobe__udp_sendmsg":   {},
		"kprobe__udpv6_sendmsg":    {},
		"kretprobe__udpv6_sendmsg": {},
		"kprobe__udp_destroy_sock": {},
	}
	got := make(map[string]struct{}, len(disabled))
	for _, program := range disabled {
		got[program] = struct{}{}
	}
	for program := range want {
		if _, ok := got[program]; !ok {
			t.Fatalf("expected %s to be disabled, got %v", program, disabled)
		}
	}
}

func TestDisabledNetflowProgramsKeepsUDPWhenEnabled(t *testing.T) {
	SetEnableUDP(true)
	t.Cleanup(func() { SetEnableUDP(false) })

	disabled := disabledNetflowPrograms(0x0005000000000000, false, false)
	for _, program := range disabled {
		if program == "kprobe__udp_recvmsg" || program == "kprobe__ip_make_skb" {
			t.Fatalf("unexpected UDP program disabled when UDP is enabled: %v", disabled)
		}
	}
}

func TestCoreTCPProbesAreRequired(t *testing.T) {
	for _, name := range []string{"tracepoint__tcp_set_state", "tracepoint__inet_sock_set_state", "tracepoint__tcp_destroy_sock", "kretprobe__inet_csk_accept", "kprobe__tcp_set_state", "kprobe__tcp_sendmsg", "kretprobe__tcp_sendmsg", "kprobe__tcp_recvmsg", "kretprobe__tcp_recvmsg", "kprobe__tcp_v4_destroy_sock"} {
		if !isCriticalNetflowProgram(name) {
			t.Fatalf("required probe %s is optional", name)
		}
	}
}

func TestNetflowMapMaxEntriesEnv(t *testing.T) {
	t.Setenv(netflowMapMaxEntriesEnv, "")
	if got := netflowMapMaxEntries(); got != defaultNetflowMapMaxEntries {
		t.Fatalf("unexpected default map entries %d", got)
	}

	t.Setenv(netflowMapMaxEntriesEnv, "2048")
	if got := netflowMapMaxEntries(); got != 2048 {
		t.Fatalf("unexpected map entries %d", got)
	}

	t.Setenv(netflowMapMaxEntriesEnv, "1")
	if got := netflowMapMaxEntries(); got != minNetflowMapMaxEntries {
		t.Fatalf("unexpected clamped min map entries %d", got)
	}

	t.Setenv(netflowMapMaxEntriesEnv, "99999999")
	if got := netflowMapMaxEntries(); got != maxNetflowMapMaxEntries {
		t.Fatalf("unexpected clamped max map entries %d", got)
	}
}

func TestNetflowMapMaxEntriesOverrideIncludesConnectionMaps(t *testing.T) {
	const maxEntries = uint32(2048)
	got := netflowMapMaxEntriesOverride(maxEntries)

	for _, name := range []string{"bpfmap_flows", "bpfmap_flow_faults", "bpfmap_sockets"} {
		if got[name] != maxEntries {
			t.Fatalf("map %s max entries = %d, want %d", name, got[name], maxEntries)
		}
	}
}

func TestKernelFunctionSymbolForProgram(t *testing.T) {
	if got := kernelFunctionSymbolForProgram("kprobe__tcp_close"); got != "tcp_close" {
		t.Fatalf("tcp_close symbol = %q, want tcp_close", got)
	}
	if got := kernelFunctionSymbolForProgram("kretprobe____skb_recv_udp"); got == "" {
		t.Fatal("expected UDP skb symbol to be resolved")
	}
}

func TestIPv6DisableIndependentOfUDP(t *testing.T) {
	old := enableUDP
	defer func() { enableUDP = old }()
	for _, udp := range []bool{false, true} {
		enableUDP = udp
		disabled := disabledNetflowPrograms(0x0006000100000000, false, true)
		for _, name := range []string{"kprobe__tcp_v6_connect", "kprobe__udpv6_sendmsg", "kprobe__udpv6_destroy_sock", "kprobe__udp_v6_push_pending_frames"} {
			found := false
			for _, v := range disabled {
				if v == name {
					found = true
				}
			}
			if !found {
				t.Fatalf("UDP=%v leaves disabled IPv6 hook %s active", udp, name)
			}
		}
	}
}
