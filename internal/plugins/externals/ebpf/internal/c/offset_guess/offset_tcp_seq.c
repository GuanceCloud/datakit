#include <uapi/linux/ptrace.h>
#include <linux/tcp.h>

#include "bpf_helpers.h"
#include "../netflow/conn_stats.h"
#include "../netflow/netflow_utils.h"
#include "offset.h"
#include "../apiflow/packet.h"
#include "filter.h"

BPF_HASH_MAP(bpfmap_packet_tuple, struct packet_tuple, struct packet_info, 65536);

BPF_HASH_MAP(bpfmap_offset_tcp_seq, __u64, struct offset_tcp_seq, 4096);

static __always_inline int read_offset_tcp_seq(struct offset_tcp_seq *dst)
{
    __u64 key = 0;
    struct offset_tcp_seq *ptr =
        (struct offset_tcp_seq *)bpf_map_lookup_elem(&bpfmap_offset_tcp_seq, &key);
    if (ptr == NULL)
    {
        return -1;
    }
    bpf_probe_read(dst, sizeof(struct offset_tcp_seq), ptr);
    return 0;
}

static __always_inline void write_offset_tcp_seq(struct offset_tcp_seq *offset)
{
    __u64 key = 0;
    bpf_map_update_elem(&bpfmap_offset_tcp_seq, &key, offset, BPF_ANY);
}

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
    snapshot->error = bpf_probe_read(snapshot->bytes, size, (void *)PT_REGS_PARM1(ctx));
    snapshot->calls++;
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

SEC("socket/packet_tcp_header")
int socket__packet_tcp_header(struct __sk_buff *skb)
{
    struct conn_skb_l4_info skbinfo = {0};
    struct connection_info conn_info = {0};

    if (read_guess_tcp_packet(skb, &skbinfo, &conn_info) != 0)
    {
        goto out;
    }

    // ipv4 only
    if ((conn_info.meta & CONN_L3_MASK) != CONN_L3_IPv4)
    {
        return 0;
    }

    // the ip address of the tcp server is 127.0.0.1
    if (conn_info.daddr[3] != 0x0200007F && conn_info.saddr[3] != 0x0200007F)
    {
        return 0;
    }
    struct packet_tuple key = {0};
    key.src_ip[3] = conn_info.saddr[3];
    key.dst_ip[3] = conn_info.daddr[3];
    key.src_port = conn_info.sport;
    key.dst_port = conn_info.dport;

    struct packet_info *pkt_inf = NULL;

    switch (skbinfo.tcp_flags)
    {
    case TCP_SYN:

        pkt_inf = bpf_map_lookup_elem(&bpfmap_packet_tuple, &key);

        if (pkt_inf != NULL)
        {
            return 0;
        }

        struct packet_info pkt = {0};

        // 3whs, client sends SYN
        pkt.ctrl_syn = 1;

        pkt.ack = skbinfo.seg_ack;
        pkt.seq = skbinfo.seg_seq;
        pkt.rcv_wnd = skbinfo.wnd;
        pkt.scale = skbinfo.scale;

        bpf_map_update_elem(&bpfmap_packet_tuple, &key, &pkt, BPF_ANY);
        break;
    case TCP_SYN | TCP_ACK:
        // reversal
        key.src_ip[3] = conn_info.daddr[3];
        key.dst_ip[3] = conn_info.saddr[3];
        key.src_port = conn_info.dport;
        key.dst_port = conn_info.sport;

        pkt_inf = bpf_map_lookup_elem(&bpfmap_packet_tuple, &key);

        if (pkt_inf == NULL || pkt_inf->ctrl_syn_ack == 1)
        {
            return 0;
        }

        pkt_inf->ctrl_syn_ack = 1;

        break;
    case TCP_ACK:
        pkt_inf = bpf_map_lookup_elem(&bpfmap_packet_tuple, &key);

        if (pkt_inf == NULL || pkt_inf->ctrl_ack == 1)
        {
            return 0;
        }

        pkt_inf->ctrl_ack = 1;

        // update
        pkt_inf->ack = skbinfo.seg_ack;
        pkt_inf->seq = skbinfo.seg_seq;
        pkt_inf->rcv_wnd = skbinfo.wnd;

        // bpf_printk("ack seq wnd %u %u %u", pkt_inf->ack, pkt_inf->seq, pkt_inf->rcv_wnd);
        break;
    case TCP_FIN:
    case TCP_FIN | TCP_ACK:
    case TCP_RST:
    case TCP_RST | TCP_ACK:
        bpf_map_delete_elem(&bpfmap_packet_tuple, &key);
        break;
    }

out:
    return 0;
}

SEC("kprobe/tcp_getsockopt")
int kprobe__tcp_getsockopt(struct pt_regs *ctx)
{
    void *sk = (void *)PT_REGS_PARM1(ctx);
    int level = (int)PT_REGS_PARM2(ctx);
    int optname = (int)PT_REGS_PARM3(ctx);
    if (level != SOL_TCP || optname != TCP_INFO)
    {
        return 0;
    }

    __u64 pid_tgid = bpf_get_current_pid_tgid();

    if (sk == NULL)
    {
        return 0;
    }

    struct tcp_sock *tp = tcp_sk(sk);

    struct offset_tcp_seq offset = {0};

    // not ready
    if (read_offset_tcp_seq(&offset) != 0)
    {
        return 0;
    }

    // skip
    if (skipConn(offset.process_name, offset.pid_tgid) != 0)
    {
        return 0;
    }

    struct connection_info conn_info = {0};

    read_connection_info(sk, &conn_info, pid_tgid, CONN_L4_TCP);

    struct packet_tuple key = {0};
    key.src_ip[3] = conn_info.saddr[3];
    key.dst_ip[3] = conn_info.daddr[3];
    key.src_port = conn_info.sport;
    key.dst_port = conn_info.dport;

    struct packet_info *pkt = bpf_map_lookup_elem(&bpfmap_packet_tuple, &key);
    if (pkt == NULL)
    {
        return 0;
    }

    __u64 offset_rtt = load_offset_rtt();

    if (offset.offset_copied_seq == 0)
    {
        offset.offset_copied_seq = offset_rtt;
    }

    if (offset.offset_write_seq == 0)
    {
        offset.offset_write_seq = offset_rtt;
    }

    __u64 half_half = 0;
    // low
    // guess copied seq and rcv next
#pragma unroll
    for (int i = 0; i < 10; i++)
    {
        half_half = 0;
        if ((offset.state & 0b1) == 0b1)
        {
            break;
        }
        offset.offset_copied_seq -= 1;
        bpf_probe_read(&half_half, sizeof(half_half), (__u8 *)sk + offset.offset_copied_seq);
        if (half_half >> 32 == pkt->seq && (half_half << 32) >> 32 == pkt->ack)
        {
            __u32 copied_seq = 0;

            __s32 cp = offset.offset_copied_seq - 4;
            bpf_probe_read(&copied_seq, sizeof(copied_seq), (__u8 *)sk + cp);
            if (copied_seq == pkt->ack)
            {
                offset.offset_copied_seq = cp;
                offset.state |= 0b1;
                break;
            }
        }
    }

    __u32 win = pkt->rcv_wnd << pkt->scale;

    // high
    // guess write_seq (and snd_wnd/pushed_seq)
#pragma unroll
    for (int i = 0; i < 10; i++)
    {
        half_half = 0;
        if ((offset.state & 0b10) == 0b10)
        {
            break;
        }
        offset.offset_write_seq += 1;
        bpf_probe_read(&half_half, sizeof(half_half), (__u8 *)sk + offset.offset_write_seq);
        // we need to infer from the context
        if (half_half << 32 >> 32 == win && half_half >> 32 == pkt->seq)
        {
            if (win == 0)
            { // probably not
                half_half = 0;
                bpf_probe_read(&half_half, sizeof(half_half),
                               (__u8 *)sk + (offset.offset_write_seq + 8));
                if (half_half << 32 >> 32 == pkt->seq || half_half >> 32 == pkt->seq)
                {
                    offset.offset_write_seq = offset.offset_write_seq + 4;
                    offset.state |= 0b10;
                    break;
                }
            }
            else
            {
                offset.offset_write_seq = offset.offset_write_seq + 4;
                offset.state |= 0b10;
                break;
            }
        }
    }

    write_offset_tcp_seq(&offset);
    return 0;
}

char _license[] SEC("license") = "GPL";
// this number will be interpreted by eBPF(Cilium) elf-loader
// to set the current running kernel version
__u32 _version SEC("version") = 0xFFFFFFFE;
