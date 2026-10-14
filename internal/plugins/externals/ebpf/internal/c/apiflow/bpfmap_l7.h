#ifndef __BPFMAP_L7_H
#define __BPFMAP_L7_H

#include "../netflow/conn_stats.h"
#include "bpf_helpers.h"
#include "l7_stats.h"

#define MAPCANSAVEREQNUM 4
#define DEFAULTCPUNUM 256

// ------------------------------------------------------
// ---------------------- BPF MAP -----------------------

BPF_HASH_MAP(mp_connect_sk, __u64, __u64, 16384)

BPF_HASH_MAP(mp_socket_io_order, __u64, socket_io_order_t, 16384)

BPF_HASH_MAP(mp_syscall_rw_arg, __u64, syscall_rw_arg_t, 16384)
BPF_HASH_MAP(mp_syscall_rw_v_arg, __u64, syscall_rw_v_arg_t, 16384)

// Authoritative connection identities are never silently evicted.
BPF_HASH_MAP(mp_sk_inf, void *, sk_inf_t, 65536)

BPF_PERCPU_ARRAY(mp_uni_id_per_cpu, id_generator_t)
BPF_PERCPU_ARRAY(mp_event_sequence, __u64)

BPF_PERCPU_ARRAY(mp_network_data_per_cpu, net_upload_t)

BPF_PERF_EVENT_MAP(mp_upload_netwrk_events)

BPF_HASH_MAP(bpfmap_ssl_read_args, __u64, ssl_read_args_t, 16384)

BPF_HASH_MAP(bpfmap_bio_new_socket_args, __u64, __u32,
             2048) // k: pid_tgid v: sockfd

BPF_HASH_MAP(bpfmap_ssl_ctx_sockfd, ssl_key_t, ssl_binding_t, 65536)

BPF_HASH_MAP(bpfmap_ssl_bio_fd, ssl_key_t, __s32, 65536)

BPF_HASH_MAP(bpfmap_ssl_set_fd_args, __u64, ssl_set_fd_args_t, 16384)

BPF_HASH_MAP(bpfmap_syscall_sendfile_arg, __u64, syscall_rw_arg_t, 16384)

BPF_HASH_MAP(mp_protocol_filter, void *, id_generator_t, 65536)

enum apiflow_failure
{
    API_ARGS_FULL,
    API_CONNECTIONS_FULL,
    API_USER_READ,
    API_OUTPUT_FAILED,
    API_TLS_UNBOUND,
    API_TLS_BYTES,
    API_VECTOR_TRUNCATED,
    API_STREAM_ORDER,
    API_CONNECTION_UNOBSERVED,
    API_FAILURE_COUNT
};
BPF_ARRAY_MAP(mp_apiflow_failures, __u32, __u64, API_FAILURE_COUNT)
BPF_ARRAY_MAP(mp_apiflow_loss_epoch, __u32, __u64, 1)
static __always_inline void api_count_failure(__u32 reason)
{
    __u64 *count = bpf_map_lookup_elem(&mp_apiflow_failures, &reason);
    if (count)
        __sync_fetch_and_add(count, 1);
}
static __always_inline void api_failure(__u32 reason)
{
    api_count_failure(reason);
    // Whole I/O losses can happen before a source sequence is allocated. Carry
    // a shared generation so another CPU cannot pair across that missing data.
    // Bounded vector prefixes remain a per-stream framing decision.
    if (reason != API_VECTOR_TRUNCATED)
    {
        __u32 zero = 0;
        __u64 *epoch = bpf_map_lookup_elem(&mp_apiflow_loss_epoch, &zero);
        if (epoch)
            __sync_fetch_and_add(epoch, 1);
    }
}
// Known socket failures must not invalidate unrelated protocol streams.
static __always_inline void api_failure_sk(__u32 reason, void *sk)
{
    api_count_failure(reason);
    sk_inf_t *inf = bpf_map_lookup_elem(&mp_sk_inf, &sk);
    if (inf)
        __sync_fetch_and_add(&inf->index, 1);
}
static __always_inline void api_failure_data(__u32 reason, net_data_t *data)
{
    api_failure_sk(reason, (void *)data->meta.sk_inf.skptr);
    data->meta.flags |= 2;
}
#endif // !__BPFMAP_L7_H
