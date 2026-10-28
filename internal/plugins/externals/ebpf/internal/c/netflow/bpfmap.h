#ifndef __NETFLOW_BPFMAP_H
#define __NETFLOW_BPFMAP_H
#include "bpf_helpers.h"
#include "conn_stats.h"
#include "netflow_utils.h"

#define FLOW_WINDOW_NS 60000000000ULL
#define HASH_MAP(name, key, value, capacity)                                                       \
    struct bpf_map_def SEC("maps/" #name) name = {.type = BPF_MAP_TYPE_HASH,                       \
                                                  .key_size = sizeof(key),                         \
                                                  .value_size = sizeof(value),                     \
                                                  .max_entries = capacity}

/* Authoritative state must never silently evict a live connection. */
HASH_MAP(bpfmap_flows, struct flow_key, struct flow_snapshot, 65536);
/* This dependent payload shares the flow generation and lifetime. Preallocate
 * storage: tracing probes must not enter the allocator on connection updates. */
HASH_MAP(bpfmap_flow_faults, struct fault_key, struct flow_faults, 65536);
HASH_MAP(bpfmap_sockets, __u64, struct socket_identity, 65536);
struct io_call
{
    __u64 sk;
    __u64 length;
    struct connection_info conn;
    __u32 flags;
    __u32 tuple_valid;
};
HASH_MAP(bpfmap_tcp_send, __u64, struct io_call, 4096);
HASH_MAP(bpfmap_tcp_recv, __u64, struct io_call, 4096);
HASH_MAP(bpfmap_udp_cork, __u64, struct connection_info, 65536);
HASH_MAP(bpfmap_udp_send, __u64, struct io_call, 4096);
HASH_MAP(bpfmap_udp_recv, __u64, struct io_call, 4096);
HASH_MAP(bpfmap_tcp_page, __u64, struct io_call, 4096);
HASH_MAP(bpfmap_tcp_splice, __u64, struct io_call, 4096);

struct bpf_map_def SEC("maps/bpfmap_closed_event") bpfmap_closed_event = {
    .type = BPF_MAP_TYPE_PERF_EVENT_ARRAY,
    .key_size = sizeof(__u32),
    .value_size = sizeof(__u32),
    .max_entries = 0,
};
enum
{
    FAIL_FLOW,
    FAIL_SOCKET,
    FAIL_CALL,
    FAIL_NOTIFY,
    FAIL_TUPLE,
    FAIL_DIAGNOSTIC,
    FAIL_MAX
};
struct bpf_map_def SEC("maps/bpfmap_netflow_update_fail") bpfmap_netflow_update_fail = {
    .type = BPF_MAP_TYPE_ARRAY,
    .key_size = sizeof(__u32),
    .value_size = sizeof(__u64),
    .max_entries = FAIL_MAX,
};
/* slot 0: packed head/transport/network offsets; slot 1: discovery cursor. */
struct bpf_map_def SEC("maps/bpfmap_skb_layout") bpfmap_skb_layout = {
    .type = BPF_MAP_TYPE_ARRAY,
    .key_size = sizeof(__u32),
    .value_size = sizeof(__u64),
    .max_entries = 2,
};

struct connect_call
{
    __u64 sk;
    __u64 start;
    struct connection_info conn;
};
HASH_MAP(bpfmap_connect_call, __u64, struct connect_call, 4096);
HASH_MAP(bpfmap_connect_failures, struct socket_error_key, struct connect_failure, 8192);
HASH_MAP(bpfmap_udp_errors, struct socket_error_key, struct connect_failure, 4096);
HASH_MAP(bpfmap_listener_stats, struct connection_info, struct listener_stats, 2048);
enum
{
    OBS_UDP_ERRQUEUE,
    OBS_UDP_UNBOUND_ERROR,
    OBS_LISTENER_SYN,
    OBS_LISTENER_CHILD_FAILED,
    OBS_CONNECT_FAILURE,
    OBS_UDP_HARD_ERROR_BASE,
    OBS_MAX = OBS_UDP_HARD_ERROR_BASE + 8
};
struct bpf_map_def SEC("maps/bpfmap_net_observations") bpfmap_net_observations = {
    .type = BPF_MAP_TYPE_ARRAY,
    .key_size = 4,
    .value_size = 8,
    .max_entries = OBS_MAX,
};
static __always_inline void net_observation(__u32 reason)
{
    __u64 *n = bpf_map_lookup_elem(&bpfmap_net_observations, &reason);
    if (n)
        __sync_fetch_and_add(n, 1);
}
static __always_inline void record_failure(__u32 reason)
{
    __u64 *n = bpf_map_lookup_elem(&bpfmap_netflow_update_fail, &reason);
    if (n)
        __sync_fetch_and_add(n, 1);
}
enum diagnostic_map
{
    DIAG_FLOW_FAULTS,
    DIAG_CONNECT_FAILURES,
    DIAG_UDP_ERRORS,
    DIAG_LISTENERS,
    DIAG_MAP_MAX
};
enum diagnostic_reason
{
    DIAG_CAPACITY,
    DIAG_MEMORY,
    DIAG_EXISTS,
    DIAG_MISSING,
    DIAG_OTHER,
    DIAG_REASON_MAX
};
struct bpf_map_def SEC("maps/bpfmap_diagnostic_failures") bpfmap_diagnostic_failures = {
    .type = BPF_MAP_TYPE_ARRAY,
    .key_size = sizeof(__u32),
    .value_size = sizeof(__u64),
    .max_entries = DIAG_MAP_MAX * DIAG_REASON_MAX,
};
static __always_inline void diagnostic_failure(__u32 map, long error)
{
    __u32 reason = DIAG_OTHER;
    if (error == -7) /* E2BIG: hash map capacity */
        reason = DIAG_CAPACITY;
    else if (error == -12) /* ENOMEM */
        reason = DIAG_MEMORY;
    else if (error == -17) /* EEXIST */
        reason = DIAG_EXISTS;
    else if (error == -2) /* ENOENT */
        reason = DIAG_MISSING;
    __u32 index = map * DIAG_REASON_MAX + reason;
    __u64 *n = bpf_map_lookup_elem(&bpfmap_diagnostic_failures, &index);
    if (n)
        __sync_fetch_and_add(n, 1);
    record_failure(FAIL_DIAGNOSTIC);
}
// Concurrent writers increment a count and generation around every mutable
// snapshot. Userspace accepts two copies only when both are idle and unchanged.
// No BPF spin lock or fetched atomic instruction is required on 4.15.
static __always_inline void flow_begin(struct flow_snapshot *flow)
{
    __sync_fetch_and_add(&flow->writers, 1);
    __sync_fetch_and_add(&flow->version, 1);
}
static __always_inline void flow_end(struct flow_snapshot *flow)
{
    __sync_fetch_and_add(&flow->version, 1);
    __sync_fetch_and_add(&flow->writers, (__u64)-1);
}
/* TCP endpoints are immutable within an allocation. A missed allocation or
 * destroy hook must not attach a reused pointer to its previous cached tuple. */
static __always_inline int same_socket_tuple(struct connection_info *a, struct connection_info *b)
{
    return a->netns == b->netns && a->meta == b->meta && a->sport == b->sport &&
           a->dport == b->dport && a->saddr[0] == b->saddr[0] && a->saddr[1] == b->saddr[1] &&
           a->saddr[2] == b->saddr[2] && a->saddr[3] == b->saddr[3] && a->daddr[0] == b->daddr[0] &&
           a->daddr[1] == b->daddr[1] && a->daddr[2] == b->daddr[2] && a->daddr[3] == b->daddr[3];
}

static __always_inline struct socket_identity *socket_identity_seed(struct sock *sk,
                                                                    struct connection_info *conn,
                                                                    __u32 direction,
                                                                    struct socket_identity *initial,
                                                                    struct flow_key *scratch)
{
    __u64 ptr = (__u64)sk;
    struct socket_identity *id = bpf_map_lookup_elem(&bpfmap_sockets, &ptr);
    if (id && (conn->meta & CONN_L4_MASK) == CONN_L4_TCP && !same_socket_tuple(&id->conn, conn))
    {
        __builtin_memset(scratch, 0, sizeof(*scratch));
        scratch->socket = ptr;
        scratch->birth = id->birth;
        scratch->conn = id->conn;
        struct flow_snapshot *old = bpf_map_lookup_elem(&bpfmap_flows, scratch);
        if (old)
        {
            flow_begin(old);
            old->lifecycle |= 3;
            old->destroy = bpf_ktime_get_ns();
            flow_end(old);
        }
        bpf_map_delete_elem(&bpfmap_sockets, &ptr);
        id = NULL;
    }

    if (!id)
    {
        __builtin_memset(initial, 0, sizeof(*initial));
        initial->birth = bpf_ktime_get_ns();
        initial->conn = *conn;
        initial->direction = direction;
        if (direction == CONN_DIRECTION_UNKNOWN && (conn->meta & CONN_L4_MASK) == CONN_L4_TCP)
        {
            read_tcp_segment_counts(sk, &initial->packets_in_base, &initial->packets_out_base);
            read_tcp_retransmits(sk, &initial->retransmits_base);
        }
        bpf_map_update_elem(&bpfmap_sockets, &ptr, initial, BPF_NOEXIST);
        id = bpf_map_lookup_elem(&bpfmap_sockets, &ptr);
    }
    if (!id)
    {
        record_failure(FAIL_SOCKET);
        return NULL;
    }
    if (direction == CONN_DIRECTION_INCOMING || direction == CONN_DIRECTION_OUTGOING)
        id->direction = direction;
    return id;
}
static __always_inline struct socket_identity *socket_identity(struct sock *sk,
                                                               struct connection_info *conn,
                                                               __u32 direction)
{
    struct socket_identity initial;
    struct flow_key scratch;
    return socket_identity_seed(sk, conn, direction, &initial, &scratch);
}
static __always_inline struct flow_snapshot *flow_for(struct sock *sk, struct connection_info *conn,
                                                      __u32 direction, struct flow_key *key)
{
    /* Explicitly share the stack seeds. Old verifiers require stack values,
     * while separate inlined initializers would exceed the 512-byte limit. */
    union {
        struct socket_identity socket;
        struct flow_snapshot flow;
        struct flow_faults faults;
    } seed;
    struct socket_identity *id = socket_identity_seed(sk, conn, direction, &seed.socket, key);
    if (!id)
        return NULL;
    key->socket = (__u64)sk;
    key->birth = id->birth;
    key->conn = *conn;
    key->conn.pid = id->conn.pid; /* owner, independent of the I/O actor */
    if ((conn->meta & CONN_L4_MASK) == CONN_L4_TCP)
    {
        key->conn = id->conn;
    }
    else
    {
        key->epoch = bpf_ktime_get_ns() / FLOW_WINDOW_NS;
    }
    struct flow_snapshot *flow = bpf_map_lookup_elem(&bpfmap_flows, key);
    int created = 0;
    if (!flow)
    {
        /* Linux 4.15 requires a stack value for bpf_map_update_elem. Enrich
         * after insertion to keep temporary metadata out of this live range. */
        __builtin_memset(&seed.flow, 0, sizeof(seed.flow));
        // Publish initialization as an active writer. A userspace scan must
        // not accept an empty role/counter snapshot before enrichment ends.
        seed.flow.writers = 1;
        seed.flow.version = 1;
        created = bpf_map_update_elem(&bpfmap_flows, key, &seed.flow, BPF_NOEXIST) == 0;
        flow = bpf_map_lookup_elem(&bpfmap_flows, key);
    }
    if (!flow)
    {
        record_failure(FAIL_FLOW);
        return NULL;
    }
    if ((key->conn.meta & CONN_L4_MASK) == CONN_L4_TCP)
    {
        struct fault_key fault_key = {key->socket, key->birth};
        if (!bpf_map_lookup_elem(&bpfmap_flow_faults, &fault_key))
        {
            __builtin_memset(&seed.faults, 0, sizeof(seed.faults));
            long error =
                bpf_map_update_elem(&bpfmap_flow_faults, &fault_key, &seed.faults, BPF_NOEXIST);
            if (error < 0 && !bpf_map_lookup_elem(&bpfmap_flow_faults, &fault_key))
                diagnostic_failure(DIAG_FLOW_FAULTS, error);
        }
    }
    if (!created)
        flow_begin(flow);
    if (created)
    {
        flow->last_actor = bpf_get_current_pid_tgid() >> 32;
        flow->stats.timestamp = bpf_ktime_get_ns();
        if (key->conn.pid == (bpf_get_current_pid_tgid() >> 32))
            bpf_get_current_comm(flow->stats.cmd, sizeof(flow->stats.cmd));
    }
    flow->stats.direction = id->direction;
    flow_end(flow);
    return flow;
}
static __always_inline struct flow_snapshot *existing_tcp(struct sock *sk, struct flow_key *key)
{
    __u64 ptr = (__u64)sk;
    struct socket_identity *id = bpf_map_lookup_elem(&bpfmap_sockets, &ptr);
    if (!id || (id->conn.meta & CONN_L4_MASK) != CONN_L4_TCP)
        return NULL;
    key->socket = ptr;
    key->birth = id->birth;
    key->conn = id->conn;
    return bpf_map_lookup_elem(&bpfmap_flows, key);
}
static __always_inline int hard_error_bucket(__s32 error)
{
    switch (-error)
    {
    case EAGAIN:
    case EINTR:
    case EINPROGRESS:
    case EALREADY:
    case ERESTARTSYS:
    case ERESTARTNOINTR:
    case ERESTARTNOHAND:
    case ERESTART_RESTARTBLOCK:
        return -1;
    case ECONNREFUSED:
        return 0;
    case ETIMEDOUT:
        return 1;
    case ENETUNREACH:
    case EHOSTUNREACH:
    case ENETDOWN:
    case EHOSTDOWN:
        return 2;
    case ENOBUFS:
    case ENOMEM:
    case EADDRNOTAVAIL:
    case EADDRINUSE:
        return 3;
    case EACCES:
    case EPERM:
        return 4;
    case EMSGSIZE:
        return 5;
    case ECONNRESET:
    case EPIPE:
    case ENOTCONN:
    case ECONNABORTED:
        return 6;
    default:
        return 7;
    }
}
static __always_inline struct flow_faults *socket_faults(struct sock *sk)
{
    __u64 ptr = (__u64)sk;
    struct socket_identity *id = bpf_map_lookup_elem(&bpfmap_sockets, &ptr);
    if (!id)
        return NULL;
    struct fault_key key = {ptr, id->birth};
    return bpf_map_lookup_elem(&bpfmap_flow_faults, &key);
}
static __always_inline void observe_hard_error(struct sock *sk, __s32 error, int receive)
{
    int bucket = hard_error_bucket(error);
    if (bucket < 0 || error >= 0)
        return;
    struct flow_faults *faults = socket_faults(sk);
    if (!faults)
        return;
    __sync_fetch_and_add(&faults->errors[bucket], 1);
    if (receive)
        __sync_fetch_and_add(&faults->recv_errors, 1);
    else
        __sync_fetch_and_add(&faults->send_errors, 1);
    faults->last_error = error;
    faults->last_error_at = bpf_ktime_get_ns();
}
static __always_inline void sample_faults(struct sock *sk, struct flow_snapshot *flow, int force)
{
    struct flow_faults *faults = socket_faults(sk);
    if (!faults)
        return;
    __u64 now = bpf_ktime_get_ns();
    if (!force && now - faults->sampled_at < 1000000000ULL)
        return;
    faults->sampled_at = now;
    __u64 err_offset = 0;
    LOAD_OFFSET(offset_sk_err, err_offset);
    if (err_offset)
    {
        __s32 error = 0;
        if (!bpf_probe_read(&error, sizeof(error), (__u8 *)sk + err_offset) && error > 0)
        {
            if (!(faults->flags & 2) || faults->socket_error != -error)
                faults->socket_error_at = now;
            faults->socket_error = -error;
            faults->flags |= 2;
        }
    }
    faults->flags &= ~4U;
    __u64 rtt_offset = load_offset_rtt(), var_offset = load_offset_rtt_var();
    __u32 rtt = 0, var = 0;
    if (rtt_offset && var_offset && !bpf_probe_read(&rtt, 4, (__u8 *)sk + rtt_offset) &&
        !bpf_probe_read(&var, 4, (__u8 *)sk + var_offset))
    {
        flow->tcp.rtt = rtt >> 3;
        flow->tcp.rtt_var = var >> 2;
        faults->flags |= 4;
    }
    int was_valid = faults->flags & 1;
    __u32 previous_unacked = faults->unacked_bytes;
    faults->flags &= ~1U;
    faults->unacked_bytes = 0;
    faults->unsent_bytes = 0;
    faults->unread_bytes = 0;
    faults->send_window = 0;
    /* tcp_disconnect can advance write_seq for socket reuse. After CLOSE,
     * sequence differences no longer represent queued data. */
    __u32 state = read_tcp_state(sk);
    if (state == TCP_CLOSE || state == TCP_LISTEN || state == TCP_TIME_WAIT ||
        state == TCP_NEW_SYN_RECV)
        return;
    __u64 una_offset = 0, nxt_offset = 0, rcv_offset = 0, wnd_offset = 0;
    LOAD_OFFSET(offset_tcp_snd_una, una_offset);
    LOAD_OFFSET(offset_tcp_snd_nxt, nxt_offset);
    LOAD_OFFSET(offset_tcp_rcv_nxt, rcv_offset);
    LOAD_OFFSET(offset_tcp_snd_wnd, wnd_offset);
    if (!una_offset || !nxt_offset || !rcv_offset || !wnd_offset || !load_offset_write_seq() ||
        !load_offset_copied_seq())
        return;
    __u32 una = 0, nxt = 0, rcv = 0, wnd = 0;
    if (bpf_probe_read(&una, 4, (__u8 *)sk + una_offset) ||
        bpf_probe_read(&nxt, 4, (__u8 *)sk + nxt_offset) ||
        bpf_probe_read(&rcv, 4, (__u8 *)sk + rcv_offset) ||
        bpf_probe_read(&wnd, 4, (__u8 *)sk + wnd_offset))
        return;
    __u32 write = 0, copied = 0;
    if (bpf_probe_read(&write, 4, (__u8 *)sk + load_offset_write_seq()) ||
        bpf_probe_read(&copied, 4, (__u8 *)sk + load_offset_copied_seq()))
        return;
    __u32 unacked = nxt - una, unsent = write - nxt;
    __u32 unread = rcv - copied;
    /* A racing or pre-establishment sequence snapshot is unavailable, not huge. */
    if (unacked > 0x7fffffffU || unsent > 0x7fffffffU || unread > 0x7fffffffU)
        return;
    /* Idle time is not a blocked send. Start the no-progress reference when
     * outstanding data is first observed, and reset it when the queue drains.
     * This needs no additional socket state or periodic sampling. */
    if (!was_valid || !previous_unacked || !unacked || una != faults->snd_una)
        faults->ack_progress_at = now;
    faults->snd_una = una;
    faults->unacked_bytes = unacked;
    faults->unsent_bytes = unsent;
    faults->unread_bytes = unread;
    faults->send_window = wnd;
    faults->flags |= 1;
}
static __always_inline void sample_tcp(struct sock *sk, struct flow_snapshot *flow)
{
    sample_faults(sk, flow, 0);
    __u32 state = read_tcp_state(sk);
    // A completed I/O is not handshake evidence under TCP Fast Open.
    if (state == TCP_ESTABLISHED)
        flow->tcp.state_transitions |= 1 << TCP_ESTABLISHED;
    __u32 in = 0, out = 0;
    read_tcp_segment_counts(sk, &in, &out);
    /* No shared read/subtract/write delta in BPF. Userspace maintains independent
     * high watermarks, tolerating concurrent and out-of-order samples. */
    __u64 ptr = (__u64)sk;
    struct socket_identity *id = bpf_map_lookup_elem(&bpfmap_sockets, &ptr);
    /* A socket first seen through I/O can predate this attachment. Count
     * segments since its first instrumented entry, not its previous lifetime. */
    __u32 in_base = id ? id->packets_in_base : 0;
    __u32 out_base = id ? id->packets_out_base : 0;
    /* tcp_disconnect clears counters after abortive close. Those terminal
     * zeros are neither modulo wraps nor pre-attachment subtraction. */
    if (state != TCP_CLOSE || in >= (__u32)(in_base + flow->stats.recv_packets))
        flow->stats.recv_packets = (__u32)(in - in_base);
    if (state != TCP_CLOSE || out >= (__u32)(out_base + flow->stats.sent_packets))
        flow->stats.sent_packets = (__u32)(out - out_base);
    __u32 retransmits = 0, retransmits_base = id ? id->retransmits_base : 0;
    if (!read_tcp_retransmits(sk, &retransmits) &&
        (state != TCP_CLOSE || retransmits >= (__u32)(retransmits_base + flow->tcp.retransmits)))
        flow->tcp.retransmits = retransmits - retransmits_base;
    struct connection_tcp_stats rtt = {};
    read_tcp_rtt(sk, &rtt);
    if (rtt.rtt)
    {
        flow->tcp.rtt = rtt.rtt;
        flow->tcp.rtt_var = rtt.rtt_var;
    }
    flow->stats.timestamp = bpf_ktime_get_ns();
}
static __always_inline void notify(struct pt_regs *ctx, struct flow_key *key)
{
    if (bpf_perf_event_output(ctx, &bpfmap_closed_event, BPF_F_CURRENT_CPU, key, sizeof(*key)) < 0)
        record_failure(FAIL_NOTIFY);
}
static __always_inline void save_call(void *map, struct sock *sk, __u32 flags, __u64 length)
{
    __u64 tid = bpf_get_current_pid_tgid();
    struct io_call call = {};
    call.sk = (__u64)sk;
    call.flags = flags;
    call.length = length;
    if (bpf_map_update_elem(map, &tid, &call, BPF_ANY))
        record_failure(FAIL_CALL);
}
static __always_inline void save_tcp_call(void *map, struct sock *sk, __u32 flags)
{
    __u64 ptr = (__u64)sk;
    if (!bpf_map_lookup_elem(&bpfmap_sockets, &ptr))
    {
        struct connection_info conn = {};
        if (!read_connection_info(sk, &conn, bpf_get_current_pid_tgid(), CONN_L4_TCP))
            socket_identity(sk, &conn, CONN_DIRECTION_UNKNOWN);
    }
    save_call(map, sk, flags, 0);
}
#endif
