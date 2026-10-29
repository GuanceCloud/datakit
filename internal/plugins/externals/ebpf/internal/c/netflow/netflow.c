#include <linux/kconfig.h>
#include <linux/tcp.h>
#include <net/flow.h>
#include <net/inet_sock.h>
#include <net/sock.h>
#include <net/net_namespace.h>
#include <uapi/linux/udp.h>
#include "bpf_helpers.h"
#include "conn_stats.h"
#include "netflow_utils.h"
#include "bpfmap.h"
#include "../apiflow/tp_arg.h"
#include <linux/ip.h>
#include <linux/ipv6.h>

/* A successful connect or accept begins a new allocation at this address.
 * Native lifecycle records may still be queued for its previous allocation. */
static __always_inline void new_tcp_identity(struct pt_regs *ctx, struct sock *sk)
{
    struct flow_key key = {};
    struct flow_snapshot *old = existing_tcp(sk, &key);
    if (old)
    {
        flow_begin(old);
        old->lifecycle |= 3;
        old->destroy = bpf_ktime_get_ns();
        flow_end(old);
        notify(ctx, &key);
    }
    __u64 ptr = (__u64)sk;
    bpf_map_delete_elem(&bpfmap_sockets, &ptr);
}
SEC("kprobe/tcp_connect")
int kprobe__tcp_connect(struct pt_regs *ctx)
{
    struct sock *sk = (struct sock *)PT_REGS_PARM1(ctx);
    new_tcp_identity(ctx, sk);
    struct connection_info conn = {};
    if (read_connection_info(sk, &conn, bpf_get_current_pid_tgid(), CONN_L4_TCP))
        return 0;
    struct flow_key key = {};
    struct flow_snapshot *flow = flow_for(sk, &conn, CONN_DIRECTION_OUTGOING, &key);
    if (!flow)
        return 0;
    flow_begin(flow);
    flow->diagnostics.state = TCP_SYN_SENT;
    flow->diagnostics.state_changed = bpf_ktime_get_ns();
    flow->tcp.state_transitions |= 1 << TCP_SYN_SENT;
    __sync_fetch_and_add(&flow->tcp.connect_attempts, 1);
    flow_end(flow);
    return 0;
}
SEC("kretprobe/inet_csk_accept")
int kretprobe__inet_csk_accept(struct pt_regs *ctx)
{
    struct sock *sk = (struct sock *)PT_REGS_RC(ctx);
    if (!sk)
        return 0;
    new_tcp_identity(ctx, sk);
    struct connection_info conn = {};
    if (read_connection_info(sk, &conn, bpf_get_current_pid_tgid(), CONN_L4_TCP))
        return 0;
    struct flow_key key = {};
    struct flow_snapshot *flow = flow_for(sk, &conn, CONN_DIRECTION_INCOMING, &key);
    if (!flow)
        return 0;
    flow_begin(flow);
    __u32 state = read_tcp_state(sk);
    flow->tcp.state_transitions |= 1 << TCP_SYN_RECV;
    if (state >= TCP_ESTABLISHED && state < TCP_MAX_STATES)
        flow->tcp.state_transitions |= 1 << state;
    /* Fast Open accepts a child before the final handshake ACK. */
    flow->diagnostics.state = state;
    flow->diagnostics.state_changed = bpf_ktime_get_ns();
    flow->tcp.connect_attempts = 1;
    sample_tcp(sk, flow);
    flow_end(flow);
    return 0;
}
static __always_inline int observe_tcp_state(struct sock *sk, __u32 oldstate, __u32 state)
{
    if (state < TCP_ESTABLISHED || state >= TCP_MAX_STATES)
        return 0;
    struct flow_key key = {};
    struct flow_snapshot *flow = existing_tcp(sk, &key);
    if (!flow)
        return 0;
    flow_begin(flow); /* never assign a softirq task as socket owner */
    __u64 now = bpf_ktime_get_ns();
    if (flow->diagnostics.state != state)
    {
        if (flow->diagnostics.state == TCP_CLOSE_WAIT)
            flow->diagnostics.close_wait_end = now;
        if (state == TCP_CLOSE_WAIT)
            flow->diagnostics.close_wait_start = now;
        flow->diagnostics.state = state;
        flow->diagnostics.state_changed = now;
    }
    if (state == TCP_ESTABLISHED && flow->stats.direction == CONN_DIRECTION_OUTGOING &&
        !flow->diagnostics.established)
        flow->diagnostics.established = now;
    __u16 prev = flow->tcp.state_transitions;
    flow->tcp.state_transitions |= 1 << state;
    if (!(prev & (1 << state)))
    {
        if (state == TCP_CLOSE_WAIT)
            __sync_fetch_and_add(&flow->tcp.close_wait, 1);
        if (state == TCP_LAST_ACK)
            __sync_fetch_and_add(&flow->tcp.last_ack, 1);
        if (state == TCP_TIME_WAIT)
            __sync_fetch_and_add(&flow->tcp.time_wait, 1);
        if (state == TCP_CLOSE && !flow->tcp.connect_failures &&
            (oldstate == TCP_SYN_SENT || oldstate == TCP_SYN_RECV))
            __sync_fetch_and_add(&flow->tcp.connect_failures, 1);
    }
    sample_tcp(sk, flow);
    flow_end(flow);
    return 0;
}
SEC("kprobe/tcp_set_state")
int kprobe__tcp_set_state(struct pt_regs *ctx)
{
    struct sock *sk = (struct sock *)PT_REGS_PARM1(ctx);
    return observe_tcp_state(sk, read_tcp_state(sk), PT_REGS_PARM2(ctx));
}
SEC("tracepoint/tcp/tcp_set_state")
int tracepoint__tcp_set_state(struct dk_trace_sock_state *ctx)
{
    return observe_tcp_state((struct sock *)(__u64)ctx->skaddr, ctx->oldstate, ctx->newstate);
}
SEC("tracepoint/sock/inet_sock_set_state")
int tracepoint__inet_sock_set_state(struct dk_trace_sock_state *ctx)
{
    return observe_tcp_state((struct sock *)(__u64)ctx->skaddr, ctx->oldstate, ctx->newstate);
}
/* Read the kernel counter, never the requested segment budget. This includes
 * TLP and cannot count calls which return before kernel retransmit accounting. */
static __always_inline void observe_tcp_retransmit(struct sock *sk)
{
    struct flow_key key = {};
    struct flow_snapshot *flow = existing_tcp(sk, &key);
    if (flow)
    {
        flow_begin(flow);
        sample_tcp(sk, flow);
        sample_faults(sk, flow, 1);
        flow_end(flow);
    }
}
SEC("tracepoint/tcp/tcp_retransmit_skb")
int tracepoint__tcp_retransmit_skb(struct dk_trace_tcp_retransmit *ctx)
{
    observe_tcp_retransmit((struct sock *)(__u64)ctx->skaddr);
    /* Do not suppress independent native perf listeners on this tracepoint. */
    return 1;
}
/* Kernels without the success tracepoint catch up at the next attempt, I/O or
 * final sample. This inner entry also covers the direct TLP call path. */
SEC("kprobe/__tcp_retransmit_skb")
int kprobe____tcp_retransmit_skb(struct pt_regs *ctx)
{
    observe_tcp_retransmit((struct sock *)PT_REGS_PARM1(ctx));
    return 0;
}
/* These optional hooks keep diagnostic evidence on the same socket generation.
 * Only parm1 is used: the remaining reset arguments changed across kernels. */
SEC("kprobe/tcp_retransmit_timer")
int kprobe__tcp_retransmit_timer(struct pt_regs *ctx)
{
    struct flow_key key = {};
    struct flow_snapshot *flow = existing_tcp((struct sock *)PT_REGS_PARM1(ctx), &key);
    if (flow)
    {
        flow_begin(flow);
        sample_tcp((struct sock *)PT_REGS_PARM1(ctx), flow);
        sample_faults((struct sock *)PT_REGS_PARM1(ctx), flow, 1);
        __sync_fetch_and_add(&flow->diagnostics.rto_fires, 1);
        flow->diagnostics.last_rto = bpf_ktime_get_ns();
        flow->stats.timestamp = flow->diagnostics.last_rto;
        flow_end(flow);
    }
    return 0;
}
SEC("kprobe/tcp_send_probe0")
int kprobe__tcp_send_probe0(struct pt_regs *ctx)
{
    struct flow_key key = {};
    struct flow_snapshot *flow = existing_tcp((struct sock *)PT_REGS_PARM1(ctx), &key);
    if (flow)
    {
        flow_begin(flow);
        sample_tcp((struct sock *)PT_REGS_PARM1(ctx), flow);
        sample_faults((struct sock *)PT_REGS_PARM1(ctx), flow, 1);
        __sync_fetch_and_add(&flow->diagnostics.probe0_calls, 1);
        flow->diagnostics.last_probe0 = bpf_ktime_get_ns();
        flow->stats.timestamp = flow->diagnostics.last_probe0;
        flow_end(flow);
    }
    return 0;
}
SEC("kprobe/tcp_send_active_reset")
int kprobe__tcp_send_active_reset(struct pt_regs *ctx)
{
    struct flow_key key = {};
    struct flow_snapshot *flow = existing_tcp((struct sock *)PT_REGS_PARM1(ctx), &key);
    if (flow)
    {
        flow_begin(flow);
        __sync_fetch_and_add(&flow->diagnostics.active_reset_calls, 1);
        flow->diagnostics.last_reset = bpf_ktime_get_ns();
        flow->stats.timestamp = flow->diagnostics.last_reset;
        flow_end(flow);
    }
    return 0;
}
SEC("kprobe/tcp_reset")
int kprobe__tcp_reset(struct pt_regs *ctx)
{
    struct flow_key key = {};
    struct flow_snapshot *flow = existing_tcp((struct sock *)PT_REGS_PARM1(ctx), &key);
    if (flow)
    {
        flow_begin(flow);
        __sync_fetch_and_add(&flow->diagnostics.received_resets, 1);
        flow->diagnostics.last_reset = bpf_ktime_get_ns();
        flow->stats.timestamp = flow->diagnostics.last_reset;
        flow_end(flow);
    }
    return 0;
}
/* tcp_done sees sk_err set by reset/timeout paths before socket destruction. */
SEC("kprobe/tcp_done")
int kprobe__tcp_done(struct pt_regs *ctx)
{
    struct sock *sk = (struct sock *)PT_REGS_PARM1(ctx);
    struct flow_key key = {};
    struct flow_snapshot *flow = existing_tcp(sk, &key);
    if (flow)
    {
        flow_begin(flow);
        sample_tcp(sk, flow);
        sample_faults(sk, flow, 1);
        flow_end(flow);
    }
    return 0;
}
SEC("kprobe/tcp_close")
int kprobe__tcp_close(struct pt_regs *ctx)
{
    struct sock *sk = (struct sock *)PT_REGS_PARM1(ctx);
    struct flow_key key = {};
    struct flow_snapshot *flow = existing_tcp(sk, &key);
    if (!flow)
        return 0;
    flow_begin(flow);
    sample_faults(sk, flow, 1);
    flow->app_close = bpf_ktime_get_ns();
    flow->lifecycle |= 1;
    sample_tcp(sk, flow);
    flow_end(flow);
    notify(ctx, &key);
    return 0;
}
static __always_inline int observe_tcp_destroy(void *ctx, struct sock *sk)
{
    struct flow_key key = {};
    struct flow_snapshot *flow = existing_tcp(sk, &key);
    if (flow)
    {
        flow_begin(flow);
        sample_tcp(sk, flow);
        sample_faults(sk, flow, 1);
        flow->destroy = bpf_ktime_get_ns();
        flow->lifecycle |= 3;
        flow_end(flow);
        notify(ctx, &key);
    }
    __u64 ptr = (__u64)sk;
    bpf_map_delete_elem(&bpfmap_sockets, &ptr);
    /* Retain the final flow until userspace owns its deltas in memory. */
    return 0;
}

/* sk_free may retain transmit references. sk_destruct is reached only after
 * all references are gone, before the allocation can be reused. */
SEC("kprobe/sk_destruct")
int kprobe__sk_destruct(struct pt_regs *ctx)
{
    return observe_tcp_destroy(ctx, (struct sock *)PT_REGS_PARM1(ctx));
}
SEC("kprobe/tcp_v4_destroy_sock")
int kprobe__tcp_v4_destroy_sock(struct pt_regs *ctx)
{
    return observe_tcp_destroy(ctx, (struct sock *)PT_REGS_PARM1(ctx));
}
SEC("tracepoint/tcp/tcp_destroy_sock")
int tracepoint__tcp_destroy_sock(struct dk_trace_sock_state *ctx)
{
    return observe_tcp_destroy(ctx, (struct sock *)(__u64)ctx->skaddr);
}

static __always_inline struct sock *io_socket(struct pt_regs *ctx)
{
    /* Force fixed context loads before selecting an ABI. LLVM otherwise
     * selects a context pointer offset, rejected by native i386 verifiers. */
    volatile __u64 first = PT_REGS_PARM1(ctx);
    volatile __u64 second = PT_REGS_PARM2(ctx);
    return (struct sock *)(pre_kernel_4_1_0() ? second : first);
}
static __always_inline int recv_flags(struct pt_regs *ctx)
{
    volatile __u64 fourth = PT_REGS_PARM4(ctx);
    volatile __u64 fifth = PT_REGS_PARM5(ctx);
    volatile __u64 sixth = PT_REGS_PARM6(ctx);
    if (pre_kernel_4_1_0())
        return sixth;
    if (load_kernel_version() >= 0x0005001300000000)
        return fourth;
    return fifth;
}
static __always_inline int tcp_io_return(struct pt_regs *ctx, void *map, int receive,
                                         int long_result)
{
    __u64 tid = bpf_get_current_pid_tgid();
    struct io_call *saved = bpf_map_lookup_elem(map, &tid);
    if (!saved)
        return 0;
    struct io_call call = *saved;
    bpf_map_delete_elem(map, &tid);
    __s64 result = long_result ? DK_REGS_RC_SIGNED(ctx) : DK_REGS_RC_INT32(ctx);
    if (result == 0 || (call.flags & (MSG_PEEK | MSG_ERRQUEUE)))
        return 0;
    struct sock *sk = (struct sock *)call.sk;
    struct connection_info conn = {};
    struct flow_key key = {};
    struct flow_snapshot *flow = NULL;
    if (read_connection_info(sk, &conn, tid, CONN_L4_TCP))
    {
        flow = existing_tcp(sk, &key);
    }
    else
    {
        flow = flow_for(sk, &conn, CONN_DIRECTION_UNKNOWN, &key);
    }
    if (!flow)
        return 0;
    flow_begin(flow);
    flow->last_actor = tid >> 32;
    if (result < 0)
    {
        flow->stats.timestamp = bpf_ktime_get_ns();
        flow->last_error = result;
        observe_hard_error(sk, result, receive);
        if (receive)
            __sync_fetch_and_add(&flow->recv_errors, 1);
        else
            __sync_fetch_and_add(&flow->send_errors, 1);
        flow_end(flow);
        return 0;
    }
    if (receive)
        __sync_fetch_and_add(&flow->stats.recv_bytes, result);
    else
        __sync_fetch_and_add(&flow->stats.sent_bytes, result);
    sample_tcp(sk, flow);
    flow_end(flow);
    return 0;
}
SEC("kprobe/tcp_sendmsg")
int kprobe__tcp_sendmsg(struct pt_regs *ctx)
{
    struct sock *sk = io_socket(ctx);
    __u64 tid = bpf_get_current_pid_tgid();
    if (bpf_map_lookup_elem(&bpfmap_tcp_page, &tid))
        return 0;
    save_tcp_call(&bpfmap_tcp_send, sk, 0);
    return 0;
}
SEC("kretprobe/tcp_sendmsg")
int kretprobe__tcp_sendmsg(struct pt_regs *ctx)
{
    return tcp_io_return(ctx, &bpfmap_tcp_send, 0, 0);
}
SEC("kprobe/tcp_recvmsg")
int kprobe__tcp_recvmsg(struct pt_regs *ctx)
{
    struct sock *sk = io_socket(ctx);
    save_tcp_call(&bpfmap_tcp_recv, sk, recv_flags(ctx));
    return 0;
}
SEC("kretprobe/tcp_recvmsg")
int kretprobe__tcp_recvmsg(struct pt_regs *ctx)
{
    return tcp_io_return(ctx, &bpfmap_tcp_recv, 1, 0);
}
/* sendfile uses tcp_sendpage on older kernels and tcp_sendmsg on newer ones.
 * Count the protocol completion once, without a second sendfile counter. */
SEC("kprobe/tcp_sendpage")
int kprobe__tcp_sendpage(struct pt_regs *ctx)
{
    __u64 tid = bpf_get_current_pid_tgid();
    if (bpf_map_lookup_elem(&bpfmap_tcp_send, &tid))
        return 0;
    save_tcp_call(&bpfmap_tcp_page, (struct sock *)PT_REGS_PARM1(ctx), 0);
    return 0;
}
SEC("kretprobe/tcp_sendpage")
int kretprobe__tcp_sendpage(struct pt_regs *ctx)
{
    return tcp_io_return(ctx, &bpfmap_tcp_page, 0, 0);
}
SEC("kprobe/tcp_splice_read")
int kprobe__tcp_splice_read(struct pt_regs *ctx)
{
    struct socket *sock = (struct socket *)PT_REGS_PARM1(ctx);
    struct sock *sk = NULL;
    DK_READ_KERNEL_PTR(&sk, (__u8 *)sock + load_offset_socket_sk());
    if (sk)
        save_tcp_call(&bpfmap_tcp_splice, sk, 0);
    return 0;
}
SEC("kretprobe/tcp_splice_read")
int kretprobe__tcp_splice_read(struct pt_regs *ctx)
{
    return tcp_io_return(ctx, &bpfmap_tcp_splice, 1, 1);
}

static __always_inline void save_udp_tuple(struct sock *sk, struct connection_info *conn)
{
    __u64 tid = bpf_get_current_pid_tgid();
    struct io_call *call = bpf_map_lookup_elem(&bpfmap_udp_send, &tid);
    if (!call || call->sk != (__u64)sk)
        return;
    call->conn = *conn;
    call->tuple_valid = 1;
    /* Observe birth before this datagram enters NAT. Creating identity at
     * send completion would reject the first packet as older than its socket. */
    socket_identity(sk, conn, CONN_DIRECTION_UNKNOWN);
}
static __always_inline int capture_udp_flow4(struct pt_regs *ctx)
{
    struct sock *sk = (struct sock *)PT_REGS_PARM1(ctx);
    __u64 pid_tgid = bpf_get_current_pid_tgid();
    struct connection_info conninf = {};
    if (read_connection_info(sk, &conninf, pid_tgid, CONN_L4_UDP) != 0)
    {
        __u64 offset_flowi4_daddr = load_offset_flowi4_daddr();
        __u64 offset_flowi4_saddr = load_offset_flowi4_saddr();

        struct flowi4 *fl4 = (struct flowi4 *)PT_REGS_PARM2(ctx);
        // saddr: fl4->saddr, daddr: fl4->daddr
        bpf_probe_read(conninf.saddr + 3, sizeof(__be32), (__u8 *)fl4 + offset_flowi4_saddr);
        bpf_probe_read(conninf.daddr + 3, sizeof(__be32), (__u8 *)fl4 + offset_flowi4_daddr);
        if ((conninf.saddr[3] | conninf.daddr[3]) == 0)
        {
            return 0;
        }

        __u64 offset_flowi4_dport = load_offset_flowi4_dport();
        __u64 offset_flowi4_sport = load_offset_flowi4_sport();
        // sport: fl4->fl4_sport, dport: fl4->fl4_dport
        bpf_probe_read(&conninf.sport, sizeof(__be16), (__u8 *)fl4 + offset_flowi4_sport);
        bpf_probe_read(&conninf.dport, sizeof(__be16), (__u8 *)fl4 + offset_flowi4_dport);
        if ((conninf.sport | conninf.dport) == 0)
        {
            return 0;
        }
        swap_u16(&conninf.sport);
        swap_u16(&conninf.dport);
    }
    save_udp_tuple(sk, &conninf);
    return 0;
}

SEC("kprobe/ip_make_skb")
int kprobe__ip_make_skb(struct pt_regs *ctx)
{
    return capture_udp_flow4(ctx);
}

SEC("kprobe/ip6_make_skb")
int kprobe__ip6_make_skb(struct pt_regs *ctx)
{
    // https://elixir.bootlin.com/linux/v4.6.7/source/net/ipv6/ip6_output.c#L1743
    int pre_4_7_0 = pre_kernel_4_7_0();
    if (pre_4_7_0 == 0)
    {
        struct sock *sk = (struct sock *)PT_REGS_PARM1(ctx);
        size_t size = (size_t)PT_REGS_PARM4(ctx);
        __u64 pid_tgid = bpf_get_current_pid_tgid();
        if (size < sizeof(struct udphdr))
        {
            return 0;
        }
        struct connection_info conn = {};
        if (read_connection_info(sk, &conn, pid_tgid, CONN_L4_UDP) != 0)
        {
            __u64 offset_flowi6_daddr = load_offset_flowi6_daddr();
            __u64 offset_flowi6_saddr = load_offset_flowi6_saddr();
            struct flowi6 *fl6 = (struct flowi6 *)PT_REGS_PARM7(ctx);
            if (load_kernel_version() >= 0x0005001200000000)
            {
                __u64 offset_cork = 0;
                LOAD_OFFSET(offset_inet_cork_fl, offset_cork);
                if (offset_cork == 0)
                {
#if defined(DK_KERNEL_32BIT)
                    return 0;
#else
                    offset_cork = offsetof(struct inet_cork_full, fl);
#endif
                }
                fl6 = (struct flowi6 *)(PT_REGS_PARM9(ctx) + offset_cork);
            }
            bpf_probe_read(&conn.daddr, sizeof(__u32) * 4, (__u8 *)fl6 + offset_flowi6_daddr);
            bpf_probe_read(&conn.saddr, sizeof(__u32) * 4, (__u8 *)fl6 + offset_flowi6_saddr);
            if (((conn.saddr[0] | conn.saddr[1] | conn.saddr[2] | conn.saddr[3]) |
                 (conn.daddr[0] | conn.daddr[1] | conn.daddr[2] | conn.daddr[3])) == 0)
            {
                return 0;
            }
            __u64 offset_flowi6_dport = load_offset_flowi6_dport();
            __u64 offset_flowi6_sport = load_offset_flowi6_sport();
            bpf_probe_read(&conn.dport, sizeof(__u16), (__u8 *)fl6 + offset_flowi6_dport);
            bpf_probe_read(&conn.sport, sizeof(__u16), (__u8 *)fl6 + offset_flowi6_sport);
            swap_u16(&conn.sport);
            swap_u16(&conn.dport);
        }
        save_udp_tuple(sk, &conn);
    }
    else
    {
        struct sock *sk = (struct sock *)PT_REGS_PARM1(ctx);
        size_t size = (size_t)PT_REGS_PARM4(ctx);
        __u64 pid_tgid = bpf_get_current_pid_tgid();
        if (size < sizeof(struct udphdr))
        {
            return 0;
        }
        struct connection_info conn = {};
        if (read_connection_info(sk, &conn, pid_tgid, CONN_L4_UDP) != 0)
        {
            __u64 offset_flowi6_daddr = load_offset_flowi6_daddr();
            __u64 offset_flowi6_saddr = load_offset_flowi6_saddr();
            struct flowi6 *fl6 = (struct flowi6 *)PT_REGS_PARM9(ctx);
            bpf_probe_read(&conn.daddr, sizeof(__u32) * 4, (__u8 *)fl6 + offset_flowi6_daddr);
            bpf_probe_read(&conn.saddr, sizeof(__u32) * 4, (__u8 *)fl6 + offset_flowi6_saddr);
            if (((conn.saddr[0] | conn.saddr[1] | conn.saddr[2] | conn.saddr[3]) |
                 (conn.daddr[0] | conn.daddr[1] | conn.daddr[2] | conn.daddr[3])) == 0)
            {
                return 0;
            }
            __u64 offset_flowi6_dport = load_offset_flowi6_dport();
            __u64 offset_flowi6_sport = load_offset_flowi6_sport();
            bpf_probe_read(&conn.dport, sizeof(__u16), (__u8 *)fl6 + offset_flowi6_dport);
            bpf_probe_read(&conn.sport, sizeof(__u16), (__u8 *)fl6 + offset_flowi6_sport);
            swap_u16(&conn.sport);
            swap_u16(&conn.dport);
        }
        save_udp_tuple(sk, &conn);
    }

    return 0;
}

SEC("kprobe/ip_append_data")
int kprobe__ip_append_data(struct pt_regs *ctx)
{
    return capture_udp_flow4(ctx);
}
// ip6_append_data receives an uninitialized flowi6 argument on subsequent
// cork appends. Keep the validated first tuple only until the kernel flushes
// it.
SEC("kprobe/ip6_append_data")
int kprobe__ip6_append_data(struct pt_regs *ctx)
{
    struct sock *sk = (struct sock *)PT_REGS_PARM1(ctx);
    __u64 ptr = (__u64)sk;
    struct connection_info *cork = bpf_map_lookup_elem(&bpfmap_udp_cork, &ptr);
    if (cork)
    {
        save_udp_tuple(sk, cork);
        return 0;
    }
    struct flowi6 *fl = (struct flowi6 *)PT_REGS_PARM7(ctx);
    struct connection_info conn = {};
    read_connection_info(sk, &conn, bpf_get_current_pid_tgid(), CONN_L4_UDP);
    conn.meta = CONN_L3_IPv6 | CONN_L4_UDP;
    bpf_probe_read(conn.saddr, sizeof(conn.saddr), (__u8 *)fl + load_offset_flowi6_saddr());
    bpf_probe_read(conn.daddr, sizeof(conn.daddr), (__u8 *)fl + load_offset_flowi6_daddr());
    bpf_probe_read(&conn.sport, 2, (__u8 *)fl + load_offset_flowi6_sport());
    bpf_probe_read(&conn.dport, 2, (__u8 *)fl + load_offset_flowi6_dport());
    swap_u16(&conn.sport);
    swap_u16(&conn.dport);
    if (conn.sport && conn.dport)
    {
        save_udp_tuple(sk, &conn);
        if (bpf_map_update_elem(&bpfmap_udp_cork, &ptr, &conn, BPF_ANY) < 0)
            record_failure(FAIL_SOCKET);
    }
    return 0;
}
SEC("kprobe/udp_v6_push_pending_frames")
int kprobe__udp_v6_push_pending_frames(struct pt_regs *ctx)
{
    __u64 ptr = PT_REGS_PARM1(ctx);
    bpf_map_delete_elem(&bpfmap_udp_cork, &ptr);
    return 0;
}
SEC("kprobe/ip6_flush_pending_frames")
int kprobe__ip6_flush_pending_frames(struct pt_regs *ctx)
{
    __u64 ptr = PT_REGS_PARM1(ctx);
    bpf_map_delete_elem(&bpfmap_udp_cork, &ptr);
    return 0;
}
static __always_inline int udp_enter(struct pt_regs *ctx, void *map, int receive)
{
    struct sock *sk = io_socket(ctx);
    volatile __u64 third = PT_REGS_PARM3(ctx);
    volatile __u64 fourth = PT_REGS_PARM4(ctx);
    __u64 len = pre_kernel_4_1_0() ? fourth : third;
    save_call(map, sk, receive ? recv_flags(ctx) : 0, len);
    if (!receive)
    {
        __u64 tid = bpf_get_current_pid_tgid();
        struct io_call *call = bpf_map_lookup_elem(map, &tid);
        struct connection_info conn = {};
        if (call && !read_connection_info(sk, &conn, tid, CONN_L4_UDP))
        {
            call->conn = conn;
            call->tuple_valid = 1;
            socket_identity(sk, &conn, CONN_DIRECTION_UNKNOWN);
        }
    }
    return 0;
}
static __always_inline int udp_return(struct pt_regs *ctx, void *map, int receive)
{
    __u64 tid = bpf_get_current_pid_tgid();
    struct io_call *saved = bpf_map_lookup_elem(map, &tid);
    if (!saved)
        return 0;
    struct io_call call = *saved;
    bpf_map_delete_elem(map, &tid);
    __s64 result = DK_REGS_RC_INT32(ctx);
    if (call.flags & MSG_ERRQUEUE)
    {
        net_observation(OBS_UDP_ERRQUEUE);
        return 0;
    }
    if (call.flags & MSG_PEEK)
        return 0;
    if (result < 0)
    {
        int bucket = hard_error_bucket(result);
        if (bucket >= 0)
        {
            net_observation(OBS_UDP_HARD_ERROR_BASE + bucket);
            struct connect_failure error = {.start = bpf_ktime_get_ns(),
                                            .sk = call.sk,
                                            .actor = bpf_get_current_pid_tgid() >> 32,
                                            .error = result,
                                            .pad = receive};
            error.end = error.start;
            error.conn.meta = call.conn.meta;
            error.conn.netns = read_netns((void *)call.sk);
            __u64 ptr = call.sk;
            struct socket_identity *id = bpf_map_lookup_elem(&bpfmap_sockets, &ptr);
            error.conn.pid = id ? id->conn.pid : tid >> 32;
            if (error.conn.pid == error.actor)
                bpf_get_current_comm(error.cmd, sizeof(error.cmd));
            /* An asynchronous UDP error may belong to an earlier datagram.
             * Do not claim that the current I/O peer caused it. */
            struct socket_error_key event_key = {.at = error.end, .task = tid};
            long error_code =
                bpf_map_update_elem(&bpfmap_udp_errors, &event_key, &error, BPF_NOEXIST);
            if (error_code < 0)
                diagnostic_failure(DIAG_UDP_ERRORS, error_code);
        }
    }
    if (!call.tuple_valid)
    {
        if (result < 0)
        {
            net_observation(OBS_UDP_UNBOUND_ERROR);
            return 0;
        }
        __u32 slot = 0;
        __u64 *layout = bpf_map_lookup_elem(&bpfmap_skb_layout, &slot);
        if (!receive || (layout && *layout))
            record_failure(FAIL_TUPLE);
        return 0;
    }
    struct flow_key key = {};
    struct flow_snapshot *flow =
        flow_for((struct sock *)call.sk, &call.conn, CONN_DIRECTION_UNKNOWN, &key);
    if (!flow)
        return 0;
    flow_begin(flow);
    flow->last_actor = tid >> 32;
    if (result < 0)
    {
        flow->last_error = result;
        if (receive)
            __sync_fetch_and_add(&flow->recv_errors, 1);
        else
            __sync_fetch_and_add(&flow->send_errors, 1);
        flow_end(flow);
        return 0;
    }
    /* MSG_TRUNC returns original length. Preserve application-byte semantics. */
    __u64 bytes = result;
    if (receive && bytes > call.length)
        bytes = call.length;
    if (receive)
    {
        __sync_fetch_and_add(&flow->stats.recv_bytes, bytes);
        __sync_fetch_and_add(&flow->stats.recv_packets, 1);
    }
    else
    {
        __sync_fetch_and_add(&flow->stats.sent_bytes, bytes);
        __sync_fetch_and_add(&flow->stats.sent_packets, 1);
    }
    flow->stats.timestamp = bpf_ktime_get_ns();
    flow_end(flow);
    return 0;
}
#define UDP_IO(proto)                                                                              \
    SEC("kprobe/" #proto "_sendmsg")                                                               \
    int kprobe__##proto##_sendmsg(struct pt_regs *ctx)                                             \
    {                                                                                              \
        return udp_enter(ctx, &bpfmap_udp_send, 0);                                                \
    }                                                                                              \
    SEC("kretprobe/" #proto "_sendmsg")                                                            \
    int kretprobe__##proto##_sendmsg(struct pt_regs *ctx)                                          \
    {                                                                                              \
        return udp_return(ctx, &bpfmap_udp_send, 0);                                               \
    }                                                                                              \
    SEC("kprobe/" #proto "_recvmsg")                                                               \
    int kprobe__##proto##_recvmsg(struct pt_regs *ctx)                                             \
    {                                                                                              \
        return udp_enter(ctx, &bpfmap_udp_recv, 1);                                                \
    }                                                                                              \
    SEC("kretprobe/" #proto "_recvmsg")                                                            \
    int kretprobe__##proto##_recvmsg(struct pt_regs *ctx)                                          \
    {                                                                                              \
        return udp_return(ctx, &bpfmap_udp_recv, 1);                                               \
    }
UDP_IO(udp)
UDP_IO(udpv6)

/* The head offset is discovered with synthetic localhost datagrams before
 * normal collection, then validated on every packet. No compile-time skb
 * pointer layout is used on i386 or on kernels without BTF. */
static __always_inline int skb_tuple(void *skb, __u64 layout, struct connection_info *conn)
{
    __u64 head_offset = layout & 0xffff;
    __u64 transport_offset = (layout >> 16) & 0xffff;
    __u64 network_offset = (layout >> 32) & 0xffff;
    if (head_offset < 16 || head_offset > 512 || transport_offset >= head_offset ||
        network_offset != transport_offset + 2)
        return -1;
    void *head = NULL;
    DK_READ_KERNEL_PTR(&head, (__u8 *)skb + head_offset);
    if (!head)
        return -1;
    __u16 transport = 0, network = 0;
    bpf_probe_read(&transport, sizeof(transport), (__u8 *)skb + transport_offset);
    bpf_probe_read(&network, sizeof(network), (__u8 *)skb + network_offset);
    if (network > 512 || transport < network + 20 || transport > network + 256)
        return -1;
    struct udphdr udp = {};
    bpf_probe_read(&udp, sizeof(udp), (__u8 *)head + transport);
    if (!udp.source || !udp.dest || conn->sport != __builtin_bswap16(udp.dest))
        return -1;
    __u8 version = 0;
    bpf_probe_read(&version, 1, (__u8 *)head + network);
    __builtin_memset(conn->saddr, 0, sizeof(conn->saddr));
    __builtin_memset(conn->daddr, 0, sizeof(conn->daddr));
    if ((version >> 4) == 4)
    {
        struct iphdr ip = {};
        bpf_probe_read(&ip, sizeof(ip), (__u8 *)head + network);
        if (ip.protocol != IPPROTO_UDP || transport != network + (version & 15) * 4)
            return -1;
        conn->saddr[3] = ip.daddr;
        conn->daddr[3] = ip.saddr;
        conn->meta = CONN_L3_IPv4 | CONN_L4_UDP;
    }
    else if ((version >> 4) == 6)
    {
        struct ipv6hdr ip = {};
        bpf_probe_read(&ip, sizeof(ip), (__u8 *)head + network);
        __builtin_memcpy(conn->saddr, &ip.daddr, sizeof(conn->saddr));
        __builtin_memcpy(conn->daddr, &ip.saddr, sizeof(conn->daddr));
        conn->meta = CONN_L3_IPv6 | CONN_L4_UDP;
    }
    else
        return -1;
    conn->dport = __builtin_bswap16(udp.source);
    return 0;
}
SEC("kretprobe/__skb_recv_udp")
int kretprobe____skb_recv_udp(struct pt_regs *ctx)
{
    void *skb = (void *)PT_REGS_RC(ctx);
    if (!skb)
        return 0;
    __u64 tid = bpf_get_current_pid_tgid();
    struct io_call *call = bpf_map_lookup_elem(&bpfmap_udp_recv, &tid);
    if (!call || (call->flags & (MSG_PEEK | MSG_ERRQUEUE)))
        return 0;
    struct connection_info conn = {};
    read_connection_info((struct sock *)call->sk, &conn, tid, CONN_L4_UDP);
    __u32 zero = 0, one = 1;
    __u64 *offset = bpf_map_lookup_elem(&bpfmap_skb_layout, &zero);
    __u64 *cursor = bpf_map_lookup_elem(&bpfmap_skb_layout, &one);
    if (!offset || !cursor)
        return 0;
    __u64 candidate = *offset;
    if (!candidate)
    {
        __u64 scan = *cursor;
        __u64 head = 64 + (scan % 112) * 4;
        /* Alignment and CONFIG_KCOV change the gap before the head pointer.
         * Discover the adjacent header pair independently on each native ABI. */
        __u64 gap = 14 + ((scan / 112) % 8) * 2;
        candidate = head | ((head - gap) << 16) | ((head - gap + 2) << 32);
        __sync_fetch_and_add(cursor, 1);
    }
    if (skb_tuple(skb, candidate, &conn))
        return 0;
    if (!*offset)
        *offset = candidate;
    call->conn = conn;
    call->tuple_valid = 1;
    return 0;
}
SEC("kprobe/udp_destroy_sock")
int kprobe__udp_destroy_sock(struct pt_regs *ctx)
{
    __u64 ptr = PT_REGS_PARM1(ctx);
    bpf_map_delete_elem(&bpfmap_sockets, &ptr);
    bpf_map_delete_elem(&bpfmap_udp_cork, &ptr);
    /* UDP window keys are immutable after expiry, including all peers. */
    return 0;
}
SEC("kprobe/udpv6_destroy_sock")
int kprobe__udpv6_destroy_sock(struct pt_regs *ctx)
{
    __u64 ptr = PT_REGS_PARM1(ctx);
    bpf_map_delete_elem(&bpfmap_sockets, &ptr);
    bpf_map_delete_elem(&bpfmap_udp_cork, &ptr);
    return 0;
}
SEC("tracepoint/sched/sched_process_exit")
int tracepoint__sched_process_exit(void *ctx)
{
    __u64 tid = bpf_get_current_pid_tgid();
    bpf_map_delete_elem(&bpfmap_tcp_send, &tid);
    bpf_map_delete_elem(&bpfmap_tcp_recv, &tid);
    bpf_map_delete_elem(&bpfmap_tcp_page, &tid);
    bpf_map_delete_elem(&bpfmap_tcp_splice, &tid);
    bpf_map_delete_elem(&bpfmap_udp_send, &tid);
    bpf_map_delete_elem(&bpfmap_udp_recv, &tid);
    bpf_map_delete_elem(&bpfmap_connect_call, &tid);
    return 0;
}
#include "faults.h"

char _license[] SEC("license") = "GPL";
__u32 _version SEC("version") = 0xFFFFFFFE;
