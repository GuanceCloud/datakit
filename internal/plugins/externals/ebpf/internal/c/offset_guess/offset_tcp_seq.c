#include <uapi/linux/ptrace.h>
#include <linux/tcp.h>

#include "bpf_helpers.h"
#include "../netflow/conn_stats.h"
#include "../netflow/netflow_utils.h"
#include "offset.h"
#include "../apiflow/packet.h"
#include "filter.h"

static __always_inline int read_guess_option(struct __sk_buff *skb, __u32 tcp_at, __u32 opt_len,
                                             __u32 *at, __u8 *scale)
{
    if (*at >= opt_len)
        return 1;
    __u8 option[3] = {};
    if (bpf_skb_load_bytes(skb, tcp_at + *at, option, 1) < 0)
        return -1;
    if (option[0] == 0)
        return 1;
    if (option[0] == 1)
    {
        (*at)++;
        return 0;
    }
    if (*at + 2 > opt_len || bpf_skb_load_bytes(skb, tcp_at + *at, option, 2) < 0)
        return -1;
    if (option[1] < 2 || *at + option[1] > opt_len)
        return -1;
    if (option[0] == 3 && option[1] == 3)
    {
        if (bpf_skb_load_bytes(skb, tcp_at + *at, option, 3) < 0 || option[2] > 14)
            return -1;
        *scale = option[2];
        return 1;
    }
    *at += option[1];
    return 0;
}

// This socket filter observes only the private IPv4 inference workload. A
// fixed helper read keeps its instruction memory below socket optmem limits.
static __always_inline int read_guess_tcp_packet(struct __sk_buff *skb,
                                                 struct conn_skb_l4_info *info, conn_inf_t *conn)
{
    __u8 ethernet[14] = {};
    __u8 ip[20] = {};
    __u8 tcp[20] = {};
    if (bpf_skb_load_bytes(skb, 0, ethernet, sizeof(ethernet)) < 0 || ethernet[12] != 8 ||
        ethernet[13] != 0 || bpf_skb_load_bytes(skb, 14, ip, sizeof(ip)) < 0 || ip[9] != 6)
        return -1;
    __u32 tcp_at = 14 + (ip[0] & 15) * 4;
    if (tcp_at < 34 || bpf_skb_load_bytes(skb, tcp_at, tcp, sizeof(tcp)) < 0)
        return -1;
    __builtin_memcpy(&conn->saddr[3], ip + 12, 4);
    __builtin_memcpy(&conn->daddr[3], ip + 16, 4);
    conn->sport = (__u16)tcp[0] << 8 | tcp[1];
    conn->dport = (__u16)tcp[2] << 8 | tcp[3];
    info->seg_seq = (__u32)tcp[4] << 24 | (__u32)tcp[5] << 16 | (__u32)tcp[6] << 8 | tcp[7];
    info->seg_ack = (__u32)tcp[8] << 24 | (__u32)tcp[9] << 16 | (__u32)tcp[10] << 8 | tcp[11];
    info->tcp_flags = tcp[13] & 63;
    info->wnd = (__u16)tcp[14] << 8 | tcp[15];
    __u32 opt_len = (tcp[12] >> 4) * 4;
    if (opt_len < 20 || opt_len > 60)
        return -1;
    // Read one option per iteration; the helper's constant size avoids the
    // expansion of forty legacy absolute packet loads during program attach.
    __u32 at = 20;
    // The controlled Linux SYN has at most ten option records. Explicit
    // expansion is required by verifiers without bounded loop support.
#define GUESS_OPTION_STEP()                                                                        \
    do                                                                                             \
    {                                                                                              \
        int result = read_guess_option(skb, tcp_at, opt_len, &at, &info->scale);                   \
        if (result < 0)                                                                            \
            return -1;                                                                             \
        if (result > 0)                                                                            \
            goto options_done;                                                                     \
    } while (0)
    GUESS_OPTION_STEP();
    GUESS_OPTION_STEP();
    GUESS_OPTION_STEP();
    GUESS_OPTION_STEP();
    GUESS_OPTION_STEP();
    GUESS_OPTION_STEP();
    GUESS_OPTION_STEP();
    GUESS_OPTION_STEP();
    GUESS_OPTION_STEP();
    GUESS_OPTION_STEP();
#undef GUESS_OPTION_STEP
    if (at < opt_len)
        return -1;
options_done:;
    return 0;
}


/* Private startup sockets only. No compiler-derived sock/tcp_sock layout is
 * read here: userspace verifies each aligned candidate against changed UAPI
 * queue values, handshake sequences, advertised windows and socket errors. */
#define DIAGNOSTIC_SCAN_BYTES 4096
struct diagnostic_control
{
    __u64 pid_tgid;
    __u32 server_port;
    __u32 scan_bytes;
    __u64 socket;
};
struct diagnostic_snapshot
{
    __u64 calls;
    __s64 error;
    __u8 bytes[DIAGNOSTIC_SCAN_BYTES];
};
struct diagnostic_packet
{
    __u32 seq;
    __u32 ack;
    __u32 window;
    __u32 scale;
    __u32 seen;
};
BPF_ARRAY_MAP(bpfmap_diagnostic_control, __u32, struct diagnostic_control, 1);
BPF_ARRAY_MAP(bpfmap_diagnostic_snapshot, __u32, struct diagnostic_snapshot, 1);
BPF_ARRAY_MAP(bpfmap_diagnostic_syn, __u32, struct diagnostic_snapshot, 1);
BPF_ARRAY_MAP(bpfmap_diagnostic_packets, __u32, struct diagnostic_packet, 2);
_Static_assert(sizeof(struct diagnostic_snapshot) == 4112, "diagnostic snapshot ABI");
_Static_assert(sizeof(struct diagnostic_packet) == 20, "diagnostic packet ABI");

SEC("kprobe/tcp_getsockopt")
int kprobe__tcp_getsockopt_diagnostics(struct pt_regs *ctx)
{
    __u32 key = 0;
    struct diagnostic_control *control = bpf_map_lookup_elem(&bpfmap_diagnostic_control, &key);
    if (!control || !control->pid_tgid || control->pid_tgid != bpf_get_current_pid_tgid() ||
        PT_REGS_PARM2(ctx) != SOL_TCP || PT_REGS_PARM3(ctx) != TCP_INFO)
        return 0;
    struct diagnostic_snapshot *snapshot = bpf_map_lookup_elem(&bpfmap_diagnostic_snapshot, &key);
    if (!snapshot)
        return 0;
    /* A mask keeps the helper length bounded on pre-ALU32 verifiers even
     * when clang rewrites a range check as size - 1. */
    __u32 size = control->scan_bytes & (DIAGNOSTIC_SCAN_BYTES - 1);
    if (!size)
        return 0;
    control->socket = PT_REGS_PARM1(ctx);
    snapshot->error = bpf_probe_read(snapshot->bytes, size, (void *)PT_REGS_PARM1(ctx));
    snapshot->calls++;
    return 0;
}

/* RTO marks packets lost before entering this function, while total_retrans
 * is still unchanged. Snapshot only the private socket last verified through
 * TCP_INFO, including when its timer runs in a different task or softirq. */
SEC("kprobe/tcp_retransmit_skb")
int kprobe__diagnostic_retransmit(struct pt_regs *ctx)
{
    __u32 key = 0;
    struct diagnostic_control *control = bpf_map_lookup_elem(&bpfmap_diagnostic_control, &key);
    if (!control || !control->socket || control->socket != PT_REGS_PARM1(ctx))
        return 0;
    struct diagnostic_snapshot *snapshot = bpf_map_lookup_elem(&bpfmap_diagnostic_syn, &key);
    if (!snapshot || snapshot->calls)
        return 0;
    __u32 size = control->scan_bytes & (DIAGNOSTIC_SCAN_BYTES - 1);
    if (!size)
        return 0;
    snapshot->error = bpf_probe_read(snapshot->bytes, size, (void *)PT_REGS_PARM1(ctx));
    snapshot->calls = 1;
    return 0;
}

/* Sample before the private SYN is transmitted. snd_una is then the SYN
 * sequence, while ACK-derived RTT/RACK sequence markers are still distinct. */
SEC("kprobe/tcp_transmit_skb")
int kprobe__diagnostic_syn(struct pt_regs *ctx)
{
    __u32 key = 0;
    struct diagnostic_control *control = bpf_map_lookup_elem(&bpfmap_diagnostic_control, &key);
    if (!control || !control->server_port || !control->pid_tgid ||
        control->pid_tgid != bpf_get_current_pid_tgid())
        return 0;
    struct sock *sk = (struct sock *)PT_REGS_PARM1(ctx);
    if (!sk || read_tcp_state(sk) != TCP_SYN_SENT)
        return 0;
    __u16 family = 0, dport = 0;
    __u32 daddr = 0;
    if (bpf_probe_read(&family, sizeof(family), (__u8 *)sk + load_offset_sk_family()) ||
        family != AF_INET ||
        bpf_probe_read(&dport, sizeof(dport), (__u8 *)sk + load_offset_sk_dport()) ||
        __builtin_bswap16(dport) != control->server_port ||
        bpf_probe_read(&daddr, sizeof(daddr), (__u8 *)sk + load_offset_sk_daddr()) ||
        daddr != 0x0200007F)
        return 0;
    struct diagnostic_snapshot *snapshot = bpf_map_lookup_elem(&bpfmap_diagnostic_syn, &key);
    if (!snapshot)
        return 0;
    /* A mask keeps the helper length bounded on pre-ALU32 verifiers even
     * when clang rewrites a range check as size - 1. */
    __u32 size = control->scan_bytes & (DIAGNOSTIC_SCAN_BYTES - 1);
    if (!size)
        return 0;
    snapshot->error = bpf_probe_read(snapshot->bytes, size, sk);
    snapshot->calls++;
    return 0;
}

SEC("socket/diagnostic_header")
int socket__diagnostic_header(struct __sk_buff *skb)
{
    __u32 key = 0;
    struct diagnostic_control *control = bpf_map_lookup_elem(&bpfmap_diagnostic_control, &key);
    if (!control || !control->server_port)
        return 0;
    struct conn_skb_l4_info info = {};
    conn_inf_t conn = {};
    if (read_guess_tcp_packet(skb, &info, &conn))
        return 0;
    if (conn.dport == control->server_port && conn.daddr[3] == 0x0200007F)
        key = 0;
    else if (conn.sport == control->server_port && conn.saddr[3] == 0x0200007F)
        key = 1;
    else
        return 0;
    struct diagnostic_packet *packet = bpf_map_lookup_elem(&bpfmap_diagnostic_packets, &key);
    if (!packet)
        return 0;
    if (info.tcp_flags & TCP_SYN)
    {
        packet->scale = info.scale;
        packet->seen |= 1;
    }
    if (info.tcp_flags & TCP_ACK)
    {
        packet->seq = info.seg_seq;
        packet->ack = info.seg_ack;
        packet->window = info.wnd << ((info.tcp_flags & TCP_SYN) ? 0 : packet->scale);
        packet->seen |= 2;
    }
    return 0;
}

char _license[] SEC("license") = "GPL";
// this number will be interpreted by eBPF(Cilium) elf-loader
// to set the current running kernel version
__u32 _version SEC("version") = 0xFFFFFFFE;
