#ifndef DK_NETFLOW_FAULTS_H
#define DK_NETFLOW_FAULTS_H
// tcp_v[46]_connect can fail before tcp_connect allocates a local tuple.
// Preserve destination and errno locally; do not fabricate platform flow keys.
static __always_inline int connect_enter(struct pt_regs *ctx)
{
    __u64 tid = bpf_get_current_pid_tgid();
    struct sock *sk = (struct sock *)PT_REGS_PARM1(ctx);
    // Even an unrouted or excluded connect can reuse a previously tracked address.
    new_tcp_identity(ctx, sk);
    void *address = (void *)PT_REGS_PARM2(ctx);
    struct connect_call call = {.sk = (__u64)sk, .start = bpf_ktime_get_ns()};
    read_connection_info(sk, &call.conn, tid, CONN_L4_TCP);
    __u16 family = 0;
    bpf_probe_read(&family, 2, address);
    if (family == AF_INET)
    {
        struct sockaddr_in peer = {};
        bpf_probe_read(&peer, sizeof(peer), address);
        call.conn.meta = CONN_L3_IPv4 | CONN_L4_TCP;
        call.conn.daddr[3] = peer.sin_addr.s_addr;
        call.conn.dport = __builtin_bswap16(peer.sin_port);
    }
    else if (family == AF_INET6)
    {
        struct sockaddr_in6 peer = {};
        bpf_probe_read(&peer, sizeof(peer), address);
        call.conn.meta = CONN_L3_IPv6 | CONN_L4_TCP;
        __builtin_memcpy(call.conn.daddr, &peer.sin6_addr, 16);
        call.conn.dport = __builtin_bswap16(peer.sin6_port);
    }
    else
        return 0;
    if (bpf_map_update_elem(&bpfmap_connect_call, &tid, &call, BPF_ANY) < 0)
        record_failure(FAIL_CALL);
    return 0;
}
static __always_inline int connect_exit(struct pt_regs *ctx)
{
    __u64 tid = bpf_get_current_pid_tgid();
    struct connect_call *saved = bpf_map_lookup_elem(&bpfmap_connect_call, &tid);
    if (!saved)
        return 0;
    struct connect_call call = *saved;
    bpf_map_delete_elem(&bpfmap_connect_call, &tid);
    __s32 error = DK_REGS_RC_INT32(ctx);
    if (error >= 0 || hard_error_bucket(error) < 0)
        return 0;
    net_observation(OBS_CONNECT_FAILURE);
    struct connect_failure failure = {.start = call.start,
                                      .end = bpf_ktime_get_ns(),
                                      .sk = call.sk,
                                      .conn = call.conn,
                                      .error = error,
                                      .actor = tid >> 32};
    struct flow_key key = {};
    struct flow_snapshot *flow = existing_tcp((struct sock *)call.sk, &key);
    failure.birth = flow ? key.birth : 0;
    bpf_get_current_comm(failure.cmd, sizeof(failure.cmd));
    struct socket_error_key event_key = {.at = failure.end, .task = tid};
    long error_code =
        bpf_map_update_elem(&bpfmap_connect_failures, &event_key, &failure, BPF_NOEXIST);
    if (error_code < 0)
        diagnostic_failure(DIAG_CONNECT_FAILURES, error_code);
    if (flow)
    {
        flow_begin(flow);
        flow->last_error = error;
        struct flow_faults *faults = socket_faults((struct sock *)call.sk);
        if (faults)
        {
            faults->socket_error = error;
            faults->socket_error_at = failure.end;
            faults->flags |= 2;
        }
        flow->stats.timestamp = failure.end;
        if (!flow->tcp.connect_failures)
            flow->tcp.connect_failures = 1;
        flow_end(flow);
    }
    return 0;
}
#define CONNECT_PROBES(v)                                                                          \
    SEC("kprobe/tcp_" #v "_connect") int kprobe__tcp_##v##_connect(struct pt_regs *ctx)            \
    {                                                                                              \
        return connect_enter(ctx);                                                                 \
    }                                                                                              \
    SEC("kretprobe/tcp_" #v "_connect") int kretprobe__tcp_##v##_connect(struct pt_regs *ctx)      \
    {                                                                                              \
        return connect_exit(ctx);                                                                  \
    }
CONNECT_PROBES(v4)
CONNECT_PROBES(v6)
/* Queue snapshots localize pressure to a bound endpoint, never the current
 * softirq PID. Capacity does not prove that this SYN was dropped. */
static __always_inline void observe_listener(struct sock *sk)
{
    __u16 family = 0;
    if (bpf_probe_read(&family, 2, (__u8 *)sk + load_offset_sk_family()) ||
        (family != AF_INET && family != AF_INET6))
        return;
    struct connection_info conn = {};
    read_connection_info(sk, &conn, 0, CONN_L4_TCP);
    conn.pid = 0;
    conn.dport = 0;
    __builtin_memset(conn.daddr, 0, sizeof(conn.daddr));
    if (!conn.sport || !conn.netns)
        return;
    struct listener_stats *stats = bpf_map_lookup_elem(&bpfmap_listener_stats, &conn);
    if (!stats)
    {
        struct listener_stats initial = {};
        long error = bpf_map_update_elem(&bpfmap_listener_stats, &conn, &initial, BPF_NOEXIST);
        stats = bpf_map_lookup_elem(&bpfmap_listener_stats, &conn);
        if (!stats)
        {
            diagnostic_failure(DIAG_LISTENERS, error);
            return;
        }
    }
    __sync_fetch_and_add(&stats->writers, 1);
    __sync_fetch_and_add(&stats->version, 1);
    __sync_fetch_and_add(&stats->syn_requests, 1);
    stats->last_seen = bpf_ktime_get_ns();
    stats->queue_available = 0;
    __u64 queue_offset = 0, limit_offset = 0;
    LOAD_OFFSET(offset_sk_ack_backlog, queue_offset);
    LOAD_OFFSET(offset_sk_max_ack_backlog, limit_offset);
    __u32 queue = 0, limit = 0;
    if (queue_offset && limit_offset && !bpf_probe_read(&queue, 4, (__u8 *)sk + queue_offset) &&
        !bpf_probe_read(&limit, 4, (__u8 *)sk + limit_offset))
    {
        stats->queue_available = 1;
        stats->accept_queue = queue;
        stats->accept_queue_limit = limit;
        if (queue > limit)
            __sync_fetch_and_add(&stats->queue_full_samples, 1);
    }
    __sync_fetch_and_add(&stats->version, 1);
    __sync_fetch_and_add(&stats->writers, (__u64)-1);
}
#define LISTENER_PROBES(v)                                                                         \
    SEC("kprobe/tcp_" #v "_conn_request") int kprobe__tcp_##v##_conn_request(struct pt_regs *ctx)  \
    {                                                                                              \
        net_observation(OBS_LISTENER_SYN);                                                         \
        observe_listener((struct sock *)PT_REGS_PARM1(ctx));                                       \
        return 0;                                                                                  \
    }                                                                                              \
    SEC("kretprobe/tcp_" #v "_syn_recv_sock")                                                      \
    int kretprobe__tcp_##v##_syn_recv_sock(struct pt_regs *ctx)                                    \
    {                                                                                              \
        if (!PT_REGS_RC(ctx))                                                                      \
            net_observation(OBS_LISTENER_CHILD_FAILED);                                            \
        return 0;                                                                                  \
    }
LISTENER_PROBES(v4)
LISTENER_PROBES(v6)
#endif
