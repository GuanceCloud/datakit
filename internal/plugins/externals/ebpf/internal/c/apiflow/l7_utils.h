#ifndef __L7_UTILS_
#define __L7_UTILS_

#define KEEPPACKET -1
#define DROPPACKET 0

#include <linux/errno.h>
#include <linux/fdtable.h>
#include <linux/socket.h>
#include <uapi/linux/if_ether.h>
#include <uapi/linux/in.h>
#include <uapi/linux/ip.h>
#include <uapi/linux/ipv6.h>
#include <uapi/linux/tcp.h>
#include <uapi/linux/udp.h>

#include "../netflow/netflow_utils.h"
#include "thread_identity.h"
#include "bpfmap_l7.h"

#include "bpf_helpers.h"
#include "l7_stats.h"
#include "offset_read.h"
#include "tp_arg.h"

enum MSG_RW
{
    MSG_READ = 0b01,
    MSG_WRITE = 0b10,
};

enum
{
    HTTP_METHOD_UNKNOWN = 0x00,
    HTTP_METHOD_GET,
    HTTP_METHOD_POST,
    HTTP_METHOD_PUT,
    HTTP_METHOD_DELETE,
    HTTP_METHOD_HEAD,
    HTTP_METHOD_OPTIONS,
    HTTP_METHOD_PATCH,

    HTTP_METHOD_CONNECT,
    HTTP_METHOD_TRACE
};

static __always_inline void get_uni_id(id_generator_t *dst)
{
    __u32 index = 0;
    id_generator_t *val = NULL;
    val = (id_generator_t *)bpf_map_lookup_elem(&mp_uni_id_per_cpu, &index);
    if (val == NULL)
    {
        return;
    }

    // initialize
    if (val->init == 0)
    {
        __u16 cpu_id = (__u16)bpf_get_smp_processor_id();
        val->cpu_id = cpu_id;
        val->init = 1;
    }

    __u64 ktime = bpf_ktime_get_ns();
    val->ktime = ktime;

    val->id++;

    __builtin_memcpy(dst, val, sizeof(id_generator_t));
}

static __always_inline __u8 get_sk_inf(void *sk, sk_inf_t *dst, __u8 force)
{
    sk_inf_t *inf = NULL;

    inf = (sk_inf_t *)bpf_map_lookup_elem(&mp_sk_inf, &sk);
    if (inf == NULL)
    {
        if (force != 0)
        {
            sk_inf_t i = {0};
            i.index = 0; // known connection gaps, not a fetched atomic ordinal
            get_uni_id(&i.uni_id);
            __u64 pid_tgid = bpf_get_current_pid_tgid();

            if (read_connection_info(sk, &i.conn, pid_tgid, CONN_L4_TCP) != 0)
            {
                return 0;
            }

            i.skptr = (u64)sk;
            i.read_base = read_copied_seq(sk);
            i.write_base = read_write_seq(sk);
            // May fail due to exceeding the upper limit of the number of elements
            bpf_map_update_elem(&mp_sk_inf, &sk, &i, BPF_NOEXIST);

            inf = (sk_inf_t *)bpf_map_lookup_elem(&mp_sk_inf, &sk);
            if (inf != NULL)
            {
                id_generator_t val = {};
                bpf_map_update_elem(&mp_protocol_filter, &sk, &val, BPF_NOEXIST);
            }
        }
    }

    if (inf != NULL)
    {
        __builtin_memcpy(dst, inf, sizeof(sk_inf_t));
        return 1;
    }

    if (force)
        api_count_failure(API_CONNECTIONS_FULL);
    else
        api_count_failure(API_CONNECTION_UNOBSERVED);
    return 0;
}

static __always_inline void del_sk_inf(void *sk)
{
    bpf_map_delete_elem(&mp_sk_inf, &sk);
}

// args: syscall_rw_arg_t, syscall_rw_v_arg_t; dst: netwrk_data_t
#define read_net_meta(args, pid_tgid, dst)                                                         \
    do                                                                                             \
    {                                                                                              \
        __u64 ts = bpf_ktime_get_ns();                                                             \
        struct sock *sk = NULL;                                                                    \
        socket_io_order_t *ordered = bpf_map_lookup_elem(&mp_socket_io_order, &pid_tgid);          \
        if (fn != P_USR_SSL_READ && fn != P_USR_SSL_WRITE && ordered)                              \
            sk = (struct sock *)ordered->sk;                                                       \
        else if (!get_sk_with_typ(args->skt, &sk, SOCK_STREAM))                                    \
            goto cleanup;                                                                          \
        __u8 found = get_sk_inf(sk, &dst->meta.sk_inf, 0);                                         \
        if (ordered && (ordered->identity.ktime != dst->meta.sk_inf.uni_id.ktime ||                \
                        ordered->identity.id != dst->meta.sk_inf.uni_id.id))                       \
            goto cleanup;                                                                          \
        if (found == 0)                                                                            \
        {                                                                                          \
            goto cleanup;                                                                          \
        }                                                                                          \
        dst->meta.ts = args->ts;                                                                   \
        dst->meta.ts_tail = ts;                                                                    \
        fill_thread_identity(&dst->meta, pid_tgid);                                                       \
        dst->meta.tcp_seq = args->tcp_seq;                                                         \
        dst->meta.func_id = fn;                                                                    \
        dst->meta.original_size = ctx->ret;                                                        \
                                                                                                   \
    } while (0)

static __always_inline bool net_filtered(__u64 pid_tgid, void *sock_ptr)
{
    u32 pid = pid_tgid >> 32;
    if (need_filter_proc(&pid))
    {
        return false;
    }

    id_generator_t *blocked = bpf_map_lookup_elem(&mp_protocol_filter, &sock_ptr);
    sk_inf_t *inf = bpf_map_lookup_elem(&mp_sk_inf, &sock_ptr);
    // Delayed userspace decisions at a reused address apply only to their own lifetime.
    if (blocked && inf && blocked->ktime == inf->uni_id.ktime && blocked->id == inf->uni_id.id &&
        blocked->cpu_id == inf->uni_id.cpu_id)
        return false;

    return true;
}

static __always_inline void clean_protocol_filter(void *sock_ptr)
{
    bpf_map_delete_elem(&mp_protocol_filter, &sock_ptr);
}

// ret 0: r, 1: w
static __always_inline int vfs_r_or_w(tp_syscalls_fn_t f)
{
    switch (f)
    {
    // syscalls
    case P_SYSCALL_WRITE:
        return P_GROUP_WRITE;
        break;
    case P_SYSCALL_READ:
        return P_GROUP_READ;
        break;
    case P_SYSCALL_SENDTO:
        return P_GROUP_WRITE;
        break;
    case P_SYSCALL_RECVFROM:
        return P_GROUP_READ;
        break;
    case P_SYSCALL_WRITEV:
        return P_GROUP_WRITE;
        break;
    case P_SYSCALL_READV:
        return P_GROUP_READ;
        break;
    case P_SYSCALL_SENDFILE:
        return P_GROUP_WRITE;
        break;

    // user
    case P_USR_SSL_READ:
        return P_GROUP_READ;
        break;
    case P_USR_SSL_WRITE:
        return P_GROUP_WRITE;
        break;
    default:
        return P_GROUP_UNKNOWN;
        break;
    }
}

static __always_inline int p_group_eq(tp_syscalls_fn_t src, tp_syscalls_fn_t dst)
{
    int s = vfs_r_or_w(src);
    int d = vfs_r_or_w(dst);
    if (s == d)
    {
        return 1;
    }
    return 0;
}

static __always_inline bool is_syscall_net_event(__u16 fn)
{
    switch (fn)
    {
    case P_SYSCALL_WRITE:
    case P_SYSCALL_READ:
    case P_SYSCALL_SENDTO:
    case P_SYSCALL_RECVFROM:
    case P_SYSCALL_WRITEV:
    case P_SYSCALL_READV:
    case P_SYSCALL_SENDFILE:
        return true;
    default:
        return false;
    }
}

static __always_inline __u64 load_apiflow_min_capture_size()
{
    __u64 var = 0;
    LOAD_OFFSET(apiflow_min_capture_size, var);
    return var;
}

struct buf_iovec
{
    // we need to divide a large buffer into several small pieces
    __u8 data[BUF_IOVEC_LEN];
};

// Older verifiers have a 100k explored-instruction budget. Keep the prefix
// bounded there; completed byte counts and explicit framing gaps stay exact.
#ifdef DK_LEGACY_CONST_IMM
enum
{
    BOUNDED_L7_CAPTURE_SIZE = 256
};
#else
enum
{
    BOUNDED_L7_CAPTURE_SIZE = L7_BUFFER_SIZE
};
#endif
static __always_inline void zero_capture(__u8 *payload)
{
    volatile __u64 *words = (volatile __u64 *)payload;
#pragma unroll
    for (int i = 0; i < BOUNDED_L7_CAPTURE_SIZE / 8; i++)
        words[i] = 0;
}
// Fixed-size helper calls keep this valid on pre-5.3 verifiers. Read only bytes
// actually returned by the call, including non-power-of-two short messages.
static __always_inline int copy_user_prefix(__u8 *dst, __u32 at, void *src, __u32 length,
                                            __u32 limit)
{
    __u32 copied = 0;
    if (length > limit || at > limit - length)
        return -1;
#define API_COPY_BIT(size)                                                                         \
    if (limit >= (size) && (length & (size)))                                                      \
    {                                                                                              \
        __u64 offset = (at + copied) & (limit - 1);                                                \
        if (offset > limit - (size))                                                               \
            return -1;                                                                             \
        if (bpf_probe_read(dst + offset, (size), (__u8 *)src + copied) < 0)                        \
            return -1;                                                                             \
        copied += (size);                                                                          \
    }
    API_COPY_BIT(2048)
    API_COPY_BIT(1024)
    API_COPY_BIT(512)
    API_COPY_BIT(256)
    API_COPY_BIT(128)
    API_COPY_BIT(64)
    API_COPY_BIT(32)
    API_COPY_BIT(16)
    API_COPY_BIT(8)
    API_COPY_BIT(4)
    API_COPY_BIT(2)
    API_COPY_BIT(1)
#undef API_COPY_BIT
    return 0;
}

static __always_inline void read_netwrk_data(net_data_t *dst, __u8 *buf, __s64 size)
{
    __u32 length = size > BOUNDED_L7_CAPTURE_SIZE ? BOUNDED_L7_CAPTURE_SIZE : size;
    dst->meta.capture_size = 0;
    zero_capture(dst->payload);
    if (size <= 0)
        return;
    if (copy_user_prefix(dst->payload, 0, buf, length, BOUNDED_L7_CAPTURE_SIZE) < 0)
    {
        api_count_failure(API_USER_READ);
        dst->meta.flags |= 8; /* completed I/O; preserve byte count despite unreadable memory */
        return;
    }
    dst->meta.capture_size = length;
}

static __always_inline void read_network_data_from_vec(net_data_t *dst, struct dk_user_iovec *vec,
                                                       __u64 vlen, __s64 size)
{
    __u32 at = 0;
    zero_capture(dst->payload);
    dst->meta.capture_size = 0;
    if (size <= 0)
        return;
    __u32 wanted = size > 256 ? 256 : size;
#pragma unroll
    for (int i = 0; i < 8; i++)
    {
        if (i >= vlen || at >= wanted)
            break;
        struct dk_user_iovec part = {};
        if (bpf_probe_read(&part, sizeof(part), vec + i) < 0)
        {
            api_count_failure(API_USER_READ);
            dst->meta.flags |= 8; /* completed I/O; preserve byte count despite unreadable memory */
            return;
        }
        __u32 n = part.iov_len > wanted - at ? wanted - at : part.iov_len;
        if (n &&
            copy_user_prefix(dst->payload, at, (void *)(unsigned long)part.iov_base, n, 256) < 0)
        {
            api_count_failure(API_USER_READ);
            dst->meta.flags |= 8; /* completed I/O; preserve byte count despite unreadable memory */
            return;
        }
        at += n;
    }
    dst->meta.capture_size = at;
    if (at < wanted)
        api_count_failure(API_VECTOR_TRUNCATED);
}

static __always_inline struct socket *get_socket_from_fd(struct task_struct *task, int fd)
{
    if (task == NULL || fd < 0)
    {
        return NULL;
    }

    struct files_struct *files = NULL;
    __u64 offset = 0;
    offset = load_offset_task_struct_files();

    DK_READ_KERNEL_PTR(&files,
                       (__u8 *)task + offset); // DK_READ_KERNEL_PTR(&files, &task->files);

    if (files == NULL)
    {
        return NULL;
    }

    struct fdtable *fdt = NULL;
    offset = load_offset_files_struct_fdt();

    DK_READ_KERNEL_PTR(&fdt,
                       (__u8 *)files + offset); // DK_READ_KERNEL_PTR(&fdt, &files->fdt);

    if (fdt == NULL)
    {
        return NULL;
    }

    unsigned int max_fds = 0;
    bpf_probe_read(&max_fds, sizeof(max_fds), &fdt->max_fds);
    if ((__u32)fd >= max_fds)
    {
        return NULL;
    }

    struct file **farry = NULL;
    DK_READ_KERNEL_PTR(&farry, (__u8 *)fdt + DK_KPTR_SIZE);
    if (farry == NULL)
    {
        return NULL;
    }

    struct file *skfile = NULL;
    DK_READ_KERNEL_PTR(&skfile, (__u8 *)farry + (__u64)fd * DK_KPTR_SIZE);
    if (skfile == NULL)
    {
        return NULL;
    }

    struct socket *skt = NULL;
    offset = load_offset_file_private_data();

    DK_READ_KERNEL_PTR(&skt, dk_offset_ptr(skfile, offset)); // bpf_probe_read(&skt, sizeof(skt),
                                                             // &skfile->private_data);
    if (skt == NULL)
    {
        return NULL;
    }

    // check is socket
    struct file *file_addr = NULL;
    offset = load_offset_socket_file();
    DK_READ_KERNEL_PTR(&file_addr, dk_offset_ptr(skt, offset)); // bpf_probe_read(&file_addr,
                                                                // sizeof(file_addr), &skt->file);
    if (file_addr != skfile)
    {
        return NULL;
    }

    return skt;
}

static __always_inline int get_sk(struct socket *skt, struct sock **sk, enum sock_type *sktype)
{
    __u64 offset_socket_sk = load_offset_socket_sk();
    if (offset_socket_sk == 0)
    {
        return -1;
    }

    struct proto_ops *ops = NULL;
    DK_READ_KERNEL_PTR(&ops, dk_offset_ptr(skt, offset_socket_sk + DK_KPTR_SIZE));
    if (ops == NULL)
    {
        return -1;
    }

    bpf_probe_read(sktype, sizeof(short), &skt->type);

    DK_READ_KERNEL_PTR(sk, dk_offset_ptr(skt, offset_socket_sk));

    return 0;
}

static __always_inline bool get_sk_with_typ(struct socket *skt, struct sock **sk_ptr,
                                            enum sock_type sk_type)
{
    enum sock_type typ = 0;
    bool need_fallback = false;

    if (get_sk(skt, sk_ptr, &typ) != 0 || typ != sk_type)
    {
#ifdef DK_LEGACY_APIFLOW_MINIMAL
        need_fallback = true;
#endif
        if (!need_fallback)
        {
            return false;
        }
    }
    else if (*sk_ptr != NULL)
    {
        return true;
    }

#ifdef DK_LEGACY_APIFLOW_MINIMAL
    conn_inf_t conn = {};
    __u64 pid_tgid = bpf_get_current_pid_tgid();

    bpf_probe_read(&typ, sizeof(short), &skt->type);
    if (typ != sk_type)
    {
        return false;
    }

#pragma unroll
    for (__u32 i = 0; i < 8; i++)
    {
        __u32 socket_sk_offset = i * DK_KPTR_SIZE;
        struct sock *candidate = NULL;

        DK_READ_KERNEL_PTR(&candidate, (__u8 *)skt + socket_sk_offset);
        if (candidate == NULL)
        {
            continue;
        }

        if (read_connection_info(candidate, &conn, pid_tgid, CONN_L4_TCP) != 0)
        {
            continue;
        }

        *sk_ptr = candidate;
        return true;
    }
#endif
    return false;
}

static __always_inline net_data_t *get_net_data_percpu()
{
    __s32 index = 0;
    net_upload_t *upload = bpf_map_lookup_elem(&mp_network_data_per_cpu, &index);
    if (upload == NULL)
    {
        return NULL;
    }
    net_data_t *data = &upload->data;
    __builtin_memset(&data->meta, 0, sizeof(data->meta));
    // Successful reads initialize their captured prefix. Zero-payload close,
    // sendfile and splice events export metadata only.
    bpf_get_current_comm(&data->meta.comm, KERNEL_TASK_COMM_LEN);

    return data;
}

static __always_inline bool buffer_api_event(net_upload_t *upload, __u32 cpu, __u64 *tail)
{
    api_recovery_key_t owner = {.sequence = upload->data.meta.source_seq, .cpu = cpu};
    __u32 first = ((__u32)owner.sequence * 2654435761U) ^ (cpu * 2246822519U);
#pragma unroll
    for (__u32 attempt = 0; attempt < 8; attempt++)
    {
        __u32 slot = (first + attempt) & 2047U;
        if (bpf_map_update_elem(&mp_apiflow_recovery_claims, &slot, &owner, BPF_NOEXIST) != 0)
            continue;
        net_upload_t *stored = bpf_map_lookup_elem(&mp_apiflow_recovery, &slot);
        if (tail && stored && bpf_probe_read(stored, sizeof(*stored), upload) == 0)
        {
            owner.pad = 1; // publish only after the complete envelope is copied
            if (bpf_map_update_elem(&mp_apiflow_recovery_claims, &slot, &owner, BPF_EXIST) == 0)
            {
                *tail = owner.sequence;
                api_count_failure(API_RECOVERY_BUFFERED);
                return true;
            }
        }
        bpf_map_delete_elem(&mp_apiflow_recovery_claims, &slot);
        break;
    }
    api_count_failure(API_RECOVERY_ADMISSION);
    api_failure_data(API_OUTPUT_FAILED, &upload->data);
    return false;
}

/* The active I/O and its API identity pin this socket allocation. Copy its
 * existing packet-proven NAT binding before conntrack/flow cleanup can retire
 * it; userspace must not re-identify this allocation by a reused tuple. */
static __always_inline void read_socket_nat(net_data_t *data)
{
    __u64 socket = data->meta.sk_inf.skptr;
    struct socket_identity *id = bpf_map_lookup_elem(&bpfmap_sockets, &socket);
    conn_inf_t *conn = &data->meta.sk_inf.conn;
    if (!id || !id->birth || id->birth > data->meta.ts ||
        id->conn.netns != conn->netns || id->conn.meta != conn->meta ||
        id->conn.sport != conn->sport || id->conn.dport != conn->dport)
        return;
#pragma unroll
    for (int i = 0; i < 4; i++)
        if (id->conn.saddr[i] != conn->saddr[i] || id->conn.daddr[i] != conn->daddr[i])
            return;
    /* A delayed return must never take proof from a newer allocation at sk. */
    struct flow_key key = {.socket = socket, .birth = id->birth, .conn = id->conn};
    struct flow_snapshot *flow = bpf_map_lookup_elem(&bpfmap_flows, &key);
    if (!flow || flow->writers)
        return;
    __u64 version = flow->version;
    __u32 flags = flow->stats.flags;
    __builtin_memcpy(data->meta.nat_daddr, flow->stats.nat_daddr, sizeof(data->meta.nat_daddr));
    data->meta.nat_dport = flow->stats.nat_dport;
    __asm__ __volatile__("" ::: "memory");
    if (flow->writers || flow->version != version)
        return;
    if ((flags & NAT_SOCKET_COUNT_MASK) > NAT_SOCKET_CLAIM)
        data->meta.nat_state = 2;
    else if ((flags & (NAT_SOCKET_COUNT_MASK | NAT_SOCKET_READY)) ==
             (NAT_SOCKET_CLAIM | NAT_SOCKET_READY) && data->meta.nat_dport)
        data->meta.nat_state = 1;
}

static __always_inline void try_upload_net_events(void *ctx, net_data_t *data)
{
    __u32 zero = 0;
    __u64 *sequence = bpf_map_lookup_elem(&mp_event_sequence, &zero);
    if (!sequence)
    {
        api_failure_data(API_OUTPUT_FAILED, data);
        return;
    }
    // Per-CPU probe execution is serialized. Ordinary increments work on 4.15,
    // whereas fetched atomic increments require newer BPF instruction sets.
    *sequence += 1;
    data->meta.source_seq = *sequence;
    __u64 *epoch = bpf_map_lookup_elem(&mp_apiflow_loss_epoch, &zero);
    if (!epoch)
    {
        api_failure_data(API_OUTPUT_FAILED, data);
        return;
    }
    data->meta.loss_epoch = *epoch;
    data->meta.flags |= 1;
    void *sk = (void *)data->meta.sk_inf.skptr;
    sk_inf_t *inf = bpf_map_lookup_elem(&mp_sk_inf, &sk);
    if (inf && inf->uni_id.ktime == data->meta.sk_inf.uni_id.ktime &&
        inf->uni_id.id == data->meta.sk_inf.uni_id.id)
    {
        data->meta.sk_inf.index = inf->index;
        read_socket_nat(data);
    }
    // data is the embedded scratch value returned by get_net_data_percpu.
    // Preserve that owned map-value pointer instead of looking it up again.
    net_upload_t *upload = (net_upload_t *)((char *)data - __builtin_offsetof(net_upload_t, data));
    __u32 size = data->meta.capture_size;
    if (size > BOUNDED_L7_CAPTURE_SIZE)
    {
        api_failure_data(API_OUTPUT_FAILED, data);
        return;
    }
    // Zero-payload records still carry byte counts, close and loss metadata.
    upload->batch.num = 1;
    upload->batch.bytes = sizeof(net_event_comm_t) + size;
    upload->event.num = 1;
    upload->event.bytes = size;
    // Query CPU before computing the length: older verifiers do not preserve
    // scalar bounds through a stack spill across this helper call.
    __u64 cpu = bpf_get_smp_processor_id();
    __u64 output_size = sizeof(event_rec_t) + sizeof(net_event_comm_t) + size;

    __u64 *tail = bpf_map_lookup_elem(&mp_apiflow_recovery_tail, &zero);
    if (tail && *tail != 0)
    {
        __u32 cpu_key = cpu;
        __u64 *ack = bpf_map_lookup_elem(&mp_apiflow_recovery_ack, &cpu_key);
        // ACK is published only after userspace delivered the recovered event.
        // Keep new events in this channel until all earlier events are consumed.
        if (!ack || *ack < *tail)
        {
            buffer_api_event(upload, cpu, tail);
            return;
        }
    }
#ifdef DK_LEGACY_CONST_IMM
    // The legacy prefix is at most 256 bytes (464 including the headers).
    // __volatile__ bypasses the kernel-header volatile(...) workaround, and
    // memory clobber keeps the emitted mask after the CPU helper.
    __asm__ __volatile__("%0 &= 511" : "+r"(output_size) : : "memory");
#endif
    long result = bpf_perf_event_output(ctx, &mp_upload_netwrk_events, cpu, upload, output_size);
    if (result == -ENOENT || result == -EOPNOTSUPP || result == -ENOSPC)
    {
        if (result == -ENOENT)
            api_count_failure(API_PERF_NO_ENTRY);
        else if (result == -EOPNOTSUPP)
            api_count_failure(API_PERF_DETACHED);
        // Overflow uses the same ordered, bounded channel as an offline CPU.
        // Its ACK gate prevents newer perf records overtaking the saved event.
        buffer_api_event(upload, cpu, tail);
    }
    else if (result < 0)
        api_failure_data(API_OUTPUT_FAILED, data);
}

static __always_inline void mark_api_gap(struct sock *sk)
{
    sk_inf_t *inf = bpf_map_lookup_elem(&mp_sk_inf, &sk);
    if (inf)
        __sync_fetch_and_add(&inf->index, 1);
}

// Nested socket I/O discovers the fd for SSL objects created before attachment.
// The plaintext return probe emits the record; ciphertext syscalls are
// suppressed.
static __always_inline bool tls_socket_io(__u64 tid, struct socket *skt, __s32 fd, struct sock *sk)
{
    ssl_read_args_t *args = bpf_map_lookup_elem(&bpfmap_ssl_read_args, &tid);
    if (!args)
        return false;
    args->skt = skt;
    args->tcp_seq = args->rw == MSG_READ ? read_copied_seq(sk) : read_write_seq(sk);
    ssl_key_t key = {.ctx = (__u64)args->ctx, .pid = tid >> 32};
    ssl_binding_t empty = {.read_fd = -1, .write_fd = -1};
    ssl_binding_t *binding = bpf_map_lookup_elem(&bpfmap_ssl_ctx_sockfd, &key);
    if (!binding)
    {
        bpf_map_update_elem(&bpfmap_ssl_ctx_sockfd, &key, &empty, BPF_NOEXIST);
        binding = bpf_map_lookup_elem(&bpfmap_ssl_ctx_sockfd, &key);
    }
    if (!binding)
    {
        api_failure_sk(API_ARGS_FULL, sk);
        return true;
    }
    int side = args->rw == MSG_READ ? 0 : 1;
    if (side == 0)
        binding->read_fd = fd;
    else
        binding->write_fd = fd;
    binding->skptr[side] = (__u64)sk;
    sk_inf_t *inf = bpf_map_lookup_elem(&mp_sk_inf, &sk);
    if (inf)
        __builtin_memcpy(&binding->generation[side], &inf->uni_id, sizeof(id_generator_t));

    return true;
}

static __always_inline bool put_rw_args(tp_syscall_rw_args_t *ctx, void *bpf_map, enum MSG_RW rw)
{
    if ((ctx == NULL) || ctx->fd < 0)
    {
        return false;
    }

    __u64 pid_tgid = bpf_get_current_pid_tgid();
    struct task_struct *task = bpf_get_current_task();
    struct socket *skt = get_socket_from_fd(task, ctx->fd);
    if (skt == NULL)
    {
        return false;
    }

    syscall_rw_arg_t arg = {
        .buf = (void *)(unsigned long)ctx->buf,
        .fd = ctx->fd,
        .skt = skt,
        .ts = bpf_ktime_get_ns(),
        ._pad0 = rw,
    };

    struct sock *sk = NULL;

    if (!get_sk_with_typ(skt, &sk, SOCK_STREAM))
    {
        return false;
    }

    if (tls_socket_io(pid_tgid, skt, ctx->fd, sk))
        return false;
    if (!net_filtered(pid_tgid, sk))
    {
        return false;
    }
    sk_inf_t initial = {};
    if (!get_sk_inf(sk, &initial, 0))
        return false;

    switch (rw)
    {
    case MSG_READ:
        arg.tcp_seq = read_copied_seq(sk);
        break;
    case MSG_WRITE:
        arg.tcp_seq = read_write_seq(sk);
        break;
    }

    if (bpf_map_update_elem(bpf_map, &pid_tgid, &arg, BPF_ANY) < 0)
    {
        api_failure_sk(API_ARGS_FULL, sk);
        return false;
    }
    return true;
}

static __always_inline syscall_rw_arg_t *get_rw_args(void *bpf_map, __u64 *key)
{
    syscall_rw_arg_t *arg = (syscall_rw_arg_t *)bpf_map_lookup_elem(bpf_map, key);

    if (arg == NULL || arg->fd > 0x7fffffff) // fd 0-2: stdin, stdout, stderr
    {
        return NULL;
    }

    return arg;
}

static __always_inline void del_rw_args(void *bpf_map, __u64 *key)
{
    bpf_map_delete_elem(bpf_map, key);
}

static __always_inline bool put_rw_v_args(tp_syscall_rw_v_args_t *ctx, void *bpf_map,
                                          enum MSG_RW rw)
{
    if ((ctx == NULL) || ctx->fd < 0)
    {
        return false;
    }
    __u64 pid_tgid = bpf_get_current_pid_tgid();
    struct task_struct *task = bpf_get_current_task();

    struct socket *skt = get_socket_from_fd(task, ctx->fd);
    if (skt == NULL)
    {
        return false;
    }

    syscall_rw_v_arg_t arg = {
        .fd = ctx->fd,
        .vec = (struct dk_user_iovec *)(unsigned long)ctx->vec,
        .vlen = ctx->vlen,
        .skt = skt,
        .ts = bpf_ktime_get_ns(),
        ._pad0 = rw,
    };

    struct sock *sk = NULL;

    if (!get_sk_with_typ(skt, &sk, SOCK_STREAM))
    {
        return false;
    }

    if (tls_socket_io(pid_tgid, skt, ctx->fd, sk))
        return false;
    if (!net_filtered(pid_tgid, sk))
    {
        return false;
    }
    sk_inf_t initial = {};
    if (!get_sk_inf(sk, &initial, 0))
        return false;

    switch (rw)
    {
    case MSG_READ:
        arg.tcp_seq = read_copied_seq(sk);
        break;
    case MSG_WRITE:
        arg.tcp_seq = read_write_seq(sk);
        break;
    }

    if (bpf_map_update_elem(bpf_map, &pid_tgid, &arg, BPF_ANY) < 0)
    {
        api_failure_sk(API_ARGS_FULL, sk);
        return false;
    }
    return true;
}

static __always_inline syscall_rw_v_arg_t *get_rw_v_args(void *bpf_map, __u64 *key)
{
    syscall_rw_v_arg_t *arg = (syscall_rw_v_arg_t *)bpf_map_lookup_elem(bpf_map, key);

    if (arg == NULL || arg->fd > 0x7fffffff) // fd 0-2: stdin, stdout, stderr
    {
        return NULL;
    }

    return arg;
}

static __always_inline void del_rw_v_args(void *bpf_map, __u64 *key)
{
    bpf_map_delete_elem(bpf_map, key);
}

// A missed return probe must not leave a permanent concurrency count.
static __always_inline void clear_socket_order(__u64 tid)
{
    socket_io_order_t *order = bpf_map_lookup_elem(&mp_socket_io_order, &tid);
    if (order && (order->flags & 2))
    {
        void *sk = (void *)order->sk;
        sk_inf_t *inf = bpf_map_lookup_elem(&mp_sk_inf, &sk);
        if (inf && inf->uni_id.ktime == order->identity.ktime &&
            inf->uni_id.id == order->identity.id)
        {
            if (order->direction == MSG_READ && inf->readers)
                __sync_fetch_and_add(&inf->readers, (__u64)-1);
            else if (order->direction == MSG_WRITE && inf->writers)
                __sync_fetch_and_add(&inf->writers, (__u64)-1);
            api_failure_sk(API_STREAM_ORDER, sk);
        }
    }
    bpf_map_delete_elem(&mp_socket_io_order, &tid);
}

static __always_inline bool apply_socket_order(net_data_t *data, __u64 tid)
{
    socket_io_order_t *order = bpf_map_lookup_elem(&mp_socket_io_order, &tid);
    void *sk = (void *)data->meta.sk_inf.skptr;
    sk_inf_t *inf = bpf_map_lookup_elem(&mp_sk_inf, &sk);
    // FIN consumes a sequence number but is not an application byte. Check the
    // whole syscall span, including repeated tcp_read_sock segments.
    if (order && order->direction == MSG_READ &&
        (__u32)(order->end - order->start) == (__u32)data->meta.original_size + 1 &&
        read_tcp_state(sk) == TCP_CLOSE_WAIT)
        order->end--;
    if (!order || !inf || order->sk != (__u64)sk || (!(order->flags & 1) || (order->flags & 2)) ||
        order->gap != inf->index || (__u32)(order->end - order->start) != data->meta.original_size)
    {
        api_failure_data(API_STREAM_ORDER, data);
        return false;
    }
    // Addition is commutative across delayed syscall returns and works with
    // pre-5.1 XADD instructions. CLOSE carries the final application byte ends.
    if (order->direction == MSG_READ)
        __sync_fetch_and_add(&inf->read_bytes, data->meta.original_size);
    else
        __sync_fetch_and_add(&inf->write_bytes, data->meta.original_size);
    data->meta.tcp_seq = order->start;
    data->meta.ts_tail = order->tail;
    data->meta.flags |= 4;
    return true;
}

static __always_inline void read_rw_data(tp_syscall_exit_args_t *ctx, void *bpf_map,
                                         tp_syscalls_fn_t fn)
{
    __u64 pid_tgid = bpf_get_current_pid_tgid();

    if (ctx->ret <= 0)
    {
        goto cleanup;
    }

    syscall_rw_arg_t *rw_args = get_rw_args(bpf_map, &pid_tgid);
    if (rw_args == NULL)
    {
        goto cleanup;
    }

    net_data_t *dst = get_net_data_percpu();
    if (dst == NULL)
    {
        goto cleanup;
    }

    read_net_meta(rw_args, pid_tgid, dst);

    if (apply_socket_order(dst, pid_tgid))
        read_netwrk_data(dst, rw_args->buf, ctx->ret);

    try_upload_net_events(ctx, dst);

#ifdef __DKE_DEBUG_RW__
    bpf_printk("cap len: %d %d\n", dst->meta.capture_size, ctx->ret);
    bpf_printk("fn: %d, len %d, data: %s\n", fn, dst->meta.original_size, dst->payload);
#endif

cleanup:
    del_rw_args(bpf_map, &pid_tgid);
    clear_socket_order(pid_tgid);
}

static __always_inline void read_rw_v_data(tp_syscall_exit_args_t *ctx, void *bpf_map,
                                           tp_syscalls_fn_t fn)
{
    __u64 pid_tgid = bpf_get_current_pid_tgid();

    if (ctx->ret <= 0)
    {
        goto cleanup;
    }

    syscall_rw_v_arg_t *rwv_args = get_rw_v_args(bpf_map, &pid_tgid);
    if (rwv_args == NULL)
    {
        goto cleanup;
    }

    __u64 vlen = rwv_args->vlen;
    if (vlen == 0)
    {
        goto cleanup;
    }

    net_data_t *dst = get_net_data_percpu();
    if (dst == NULL)
    {
        goto cleanup;
    }

    read_net_meta(rwv_args, pid_tgid, dst);

    if (apply_socket_order(dst, pid_tgid))
        read_network_data_from_vec(dst, rwv_args->vec, vlen, ctx->ret);

    try_upload_net_events(ctx, dst);

#ifdef __DKE_DEBUG_RW_V__
    bpf_printk("cap len: %d %d\n", dst->meta.capture_size, ctx->ret);
    bpf_printk("fn: %d, len %d, data: %s\n", fn, dst->meta.original_size, dst->payload);
#endif

cleanup:
    del_rw_v_args(bpf_map, &pid_tgid);
    clear_socket_order(pid_tgid);
}

#endif // !__L7_UTILS_
