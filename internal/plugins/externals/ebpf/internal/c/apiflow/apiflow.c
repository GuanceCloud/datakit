#include "common.h"
#include "bpf_helpers.h"
#include "bpfmap_l7.h"
#include "../netflow/conn_stats.h"
#include "l7_stats.h"
#include "l7_utils.h"
#include "tp_arg.h"

FN_TP_SYSCALL(sys_enter_write, tp_syscall_rw_args_t *ctx)
{
    put_rw_args(ctx, &mp_syscall_rw_arg, MSG_WRITE);
    return 0;
}

FN_TP_SYSCALL(sys_exit_write, tp_syscall_exit_args_t *ctx)
{
    read_rw_data(ctx, &mp_syscall_rw_arg, P_SYSCALL_WRITE);
    return 0;
}

FN_TP_SYSCALL(sys_enter_read, tp_syscall_rw_args_t *ctx)
{
    put_rw_args(ctx, &mp_syscall_rw_arg, MSG_READ);
    return 0;
}

FN_TP_SYSCALL(sys_exit_read, tp_syscall_exit_args_t *ctx)
{
    read_rw_data(ctx, &mp_syscall_rw_arg, P_SYSCALL_READ);
    return 0;
}

FN_TP_SYSCALL(sys_enter_sendto, tp_syscall_rw_args_t *ctx)
{
    put_rw_args(ctx, &mp_syscall_rw_arg, MSG_WRITE);
    return 0;
}

FN_TP_SYSCALL(sys_exit_sendto, tp_syscall_exit_args_t *ctx)
{
    read_rw_data(ctx, &mp_syscall_rw_arg, P_SYSCALL_SENDTO);
    return 0;
}

FN_TP_SYSCALL(sys_enter_recvfrom, tp_syscall_rw_args_t *ctx)
{
    if (!(ctx->flags & (MSG_PEEK | MSG_ERRQUEUE)))
        put_rw_args(ctx, &mp_syscall_rw_arg, MSG_READ);
    return 0;
}

FN_TP_SYSCALL(sys_exit_recvfrom, tp_syscall_exit_args_t *ctx)
{
    read_rw_data(ctx, &mp_syscall_rw_arg, P_SYSCALL_RECVFROM);
    return 0;
}

FN_TP_SYSCALL(sys_enter_writev, tp_syscall_rw_v_args_t *ctx)
{
    put_rw_v_args(ctx, &mp_syscall_rw_v_arg, MSG_WRITE);
    return 0;
}

FN_TP_SYSCALL(sys_exit_writev, tp_syscall_exit_args_t *ctx)
{
    read_rw_v_data(ctx, &mp_syscall_rw_v_arg, P_SYSCALL_WRITEV);
    return 0;
}

FN_TP_SYSCALL(sys_enter_readv, tp_syscall_rw_v_args_t *ctx)
{
    put_rw_v_args(ctx, &mp_syscall_rw_v_arg, MSG_READ);
    return 0;
}

FN_TP_SYSCALL(sys_exit_readv, tp_syscall_exit_args_t *ctx)
{
    read_rw_v_data(ctx, &mp_syscall_rw_v_arg, P_SYSCALL_READV);
    return 0;
}

FN_TP_SYSCALL(sys_enter_sendfile64, tp_syscall_sendfile_args_t *ctx)
{
    tp_syscall_rw_args_t args = {.fd = ctx->out_fd};
    put_rw_args(&args, &bpfmap_syscall_sendfile_arg, MSG_WRITE);
    return 0;
}

FN_TP_SYSCALL(sys_exit_sendfile64, tp_syscall_exit_args_t *ctx)
{
    __u64 pid_tgid = bpf_get_current_pid_tgid();
    syscall_rw_arg_t *args = get_rw_args(&bpfmap_syscall_sendfile_arg, &pid_tgid);
    if (!args || ctx->ret <= 0)
        goto cleanup;
    net_data_t *dst = get_net_data_percpu();
    if (!dst)
        goto cleanup;
    tp_syscalls_fn_t fn = P_SYSCALL_SENDFILE;
    read_net_meta(args, pid_tgid, dst);
    apply_socket_order(dst, pid_tgid);
    try_upload_net_events(ctx, dst);
cleanup:
    del_rw_args(&bpfmap_syscall_sendfile_arg, &pid_tgid);
    clear_socket_order(pid_tgid);
    return 0;
}

FN_KPROBE(tcp_close)
{
    __u64 pid_tgid = bpf_get_current_pid_tgid();
    struct sock *sk = (struct sock *)PT_REGS_PARM1(ctx);

    if (sk == NULL)
    {
        return 0;
    }

    clean_protocol_filter(sk);
    socket_io_order_t *pending = bpf_map_lookup_elem(&mp_socket_io_order, &pid_tgid);
    if (pending && pending->sk == (__u64)sk)
        api_failure_sk(API_STREAM_ORDER, sk);

    net_data_t *dst = get_net_data_percpu();
    if (dst == NULL)
    {
        return 0;
    }

    __u8 found = 0;
    found = get_sk_inf(sk, &dst->meta.sk_inf, 0);
    if (found == 0)
    {
        return 0;
    }

    dst->meta.ts = bpf_ktime_get_ns();
    dst->meta.ts_tail = dst->meta.ts;
    dst->meta.func_id = P_SYSCALL_CLOSE;
    fill_thread_identity(&dst->meta, pid_tgid);

    try_upload_net_events(ctx, dst);
    del_sk_inf(sk);

    return 0;
}

#include "ssl.h"

char _license[] SEC("license") = "GPL";
// this number will be interpreted by eBPF(Cilium) elf-loader
// to set the current running kernel version
__u32 _version SEC("version") = 0xFFFFFFFE;

// Message syscalls use the native userspace msghdr layout, including i386.
static __always_inline void put_msg_args(tp_syscall_send_recv_msg_args_t *ctx, enum MSG_RW rw)
{
    if (rw == MSG_READ && (ctx->flags & (MSG_PEEK | MSG_ERRQUEUE)))
        return;
    struct dk_user_msghdr_prefix header = {};
    if (bpf_probe_read(&header, sizeof(header), (void *)(unsigned long)ctx->user_msghdr) < 0)
    {
        api_failure(API_USER_READ);
        return;
    }
    tp_syscall_rw_v_args_t vector = {.fd = ctx->fd, .vec = header.iov, .vlen = header.iovlen};
    put_rw_v_args(&vector, &mp_syscall_rw_v_arg, rw);
}

FN_TP_SYSCALL(sys_enter_sendmsg, tp_syscall_send_recv_msg_args_t *ctx)
{
    put_msg_args(ctx, MSG_WRITE);
    return 0;
}
FN_TP_SYSCALL(sys_exit_sendmsg, tp_syscall_exit_args_t *ctx)
{
    read_rw_v_data(ctx, &mp_syscall_rw_v_arg, P_SYSCALL_WRITEV);
    return 0;
}
FN_TP_SYSCALL(sys_enter_recvmsg, tp_syscall_send_recv_msg_args_t *ctx)
{
    put_msg_args(ctx, MSG_READ);
    return 0;
}
FN_TP_SYSCALL(sys_exit_recvmsg, tp_syscall_exit_args_t *ctx)
{
    read_rw_v_data(ctx, &mp_syscall_rw_v_arg, P_SYSCALL_READV);
    return 0;
}

FN_TP_SYSCALL(sys_enter_socketcall, tp_syscall_socketcall_args_t *ctx)
{
#ifdef DK_KERNEL_32BIT
    // Old i386 libc multiplexes send/recv through socketcall.
    dk_kernel_ulong args[4] = {};
    if (ctx->call != 9 && ctx->call != 10 && ctx->call != 11 && ctx->call != 12 &&
        ctx->call != 16 && ctx->call != 17)
        return 0;
    if (bpf_probe_read(
            args, (ctx->call == 16 || ctx->call == 17) ? 3 * sizeof(dk_kernel_ulong) : sizeof(args),
            (void *)(unsigned long)ctx->args) < 0)
    {
        api_failure(API_USER_READ);
        return 0;
    }
    if (ctx->call == 16 || ctx->call == 17)
    {
        tp_syscall_send_recv_msg_args_t msg = {
            .fd = args[0], .user_msghdr = args[1], .flags = args[2]};
        put_msg_args(&msg, ctx->call == 16 ? MSG_WRITE : MSG_READ);
    }
    else
    {
        enum MSG_RW rw = ctx->call == 9 || ctx->call == 11 ? MSG_WRITE : MSG_READ;
        if (rw == MSG_READ && (args[3] & (MSG_PEEK | MSG_ERRQUEUE)))
            return 0;
        tp_syscall_rw_args_t scalar = {.fd = args[0], .buf = args[1], .count = args[2]};
        put_rw_args(&scalar, &mp_syscall_rw_arg, rw);
    }
#endif
    return 0;
}
// Keep each return path separate: pre-5.3 verifiers explore every capture
// branch.
#define SOCKETCALL_RETURN(name, map, type, direction, decoder, fn)                                 \
    SEC("tracepoint/syscalls/sys_exit_socketcall")                                                 \
    int tracepoint__socketcall_##name(tp_syscall_exit_args_t *ctx)                                 \
    {                                                                                              \
        __u64 tid = bpf_get_current_pid_tgid();                                                    \
        type *args = bpf_map_lookup_elem(&map, &tid);                                              \
        if (args && args->_pad0 == direction)                                                      \
            decoder(ctx, &map, fn);                                                                \
        return 0;                                                                                  \
    }
SOCKETCALL_RETURN(read, mp_syscall_rw_arg, syscall_rw_arg_t, MSG_READ, read_rw_data,
                  P_SYSCALL_RECVFROM)
SOCKETCALL_RETURN(write, mp_syscall_rw_arg, syscall_rw_arg_t, MSG_WRITE, read_rw_data,
                  P_SYSCALL_SENDTO)
SOCKETCALL_RETURN(readv, mp_syscall_rw_v_arg, syscall_rw_v_arg_t, MSG_READ, read_rw_v_data,
                  P_SYSCALL_READV)
SOCKETCALL_RETURN(writev, mp_syscall_rw_v_arg, syscall_rw_v_arg_t, MSG_WRITE, read_rw_v_data,
                  P_SYSCALL_WRITEV)
#undef SOCKETCALL_RETURN

FN_TP_SYSCALL(sys_enter_splice, tp_syscall_splice_args_t *ctx)
{
    tp_syscall_rw_args_t args = {.fd = ctx->out_fd};
    if (!put_rw_args(&args, &bpfmap_syscall_sendfile_arg, MSG_WRITE))
    {
        args.fd = ctx->in_fd;
        put_rw_args(&args, &bpfmap_syscall_sendfile_arg, MSG_READ);
    }
    return 0;
}
FN_TP_SYSCALL(sys_exit_splice, tp_syscall_exit_args_t *ctx)
{
    __u64 pid_tgid = bpf_get_current_pid_tgid();
    syscall_rw_arg_t *args = get_rw_args(&bpfmap_syscall_sendfile_arg, &pid_tgid);
    if (!args || ctx->ret <= 0)
        goto cleanup;
    net_data_t *dst = get_net_data_percpu();
    if (!dst)
        goto cleanup;
    tp_syscalls_fn_t fn = args->_pad0 == MSG_WRITE ? P_SYSCALL_SENDFILE : P_SYSCALL_READ;
    read_net_meta(args, pid_tgid, dst);
    apply_socket_order(dst, pid_tgid);
    try_upload_net_events(ctx, dst);
cleanup:
    del_rw_args(&bpfmap_syscall_sendfile_arg, &pid_tgid);
    clear_socket_order(pid_tgid);
    return 0;
}

SEC("tracepoint/sched/sched_process_exit")
int tracepoint__sched_process_exit(void *ctx)
{
    __u64 tid = bpf_get_current_pid_tgid();
    clear_socket_order(tid);
    bpf_map_delete_elem(&mp_connect_sk, &tid);
    bpf_map_delete_elem(&mp_syscall_rw_arg, &tid);
    bpf_map_delete_elem(&mp_syscall_rw_v_arg, &tid);
    bpf_map_delete_elem(&bpfmap_syscall_sendfile_arg, &tid);
    bpf_map_delete_elem(&bpfmap_ssl_read_args, &tid);
    bpf_map_delete_elem(&bpfmap_ssl_set_fd_args, &tid);
    bpf_map_delete_elem(&bpfmap_bio_new_socket_args, &tid);
    return 0;
}

#define IO_ORDER_ACTIVE 2
static __always_inline int enter_socket_order(struct sock *sk, __u32 direction)
{
    __u64 tid = bpf_get_current_pid_tgid();
    if (bpf_map_lookup_elem(&bpfmap_ssl_read_args, &tid))
        return 0;
    if (!bpf_map_lookup_elem(&mp_syscall_rw_arg, &tid) &&
        !bpf_map_lookup_elem(&mp_syscall_rw_v_arg, &tid) &&
        !bpf_map_lookup_elem(&bpfmap_syscall_sendfile_arg, &tid))
        return 0;
    sk_inf_t *inf = bpf_map_lookup_elem(&mp_sk_inf, &sk);
    if (!inf)
        return 0;
    socket_io_order_t *nested = bpf_map_lookup_elem(&mp_socket_io_order, &tid);
    if (nested && (nested->flags & IO_ORDER_ACTIVE) && nested->sk == (__u64)sk &&
        nested->identity.ktime == inf->uni_id.ktime && nested->identity.id == inf->uni_id.id)
    {
        nested->depth++;
        return 0;
    }
    socket_io_order_t initial = {
        .sk = (__u64)sk, .gap = inf->index, .direction = direction, .flags = IO_ORDER_ACTIVE};
    __builtin_memcpy(&initial.identity, &inf->uni_id, sizeof(initial.identity));
    initial.depth = 1;
    initial.start = direction == MSG_READ ? read_copied_seq(sk) : read_write_seq(sk);
    socket_io_order_t *prior = bpf_map_lookup_elem(&mp_socket_io_order, &tid);
    if (prior && !(prior->flags & IO_ORDER_ACTIVE) && prior->sk == (__u64)sk &&
        prior->identity.ktime == initial.identity.ktime &&
        prior->identity.id == initial.identity.id && prior->direction == direction)
    {
        initial.start = prior->start;
        initial.gap = prior->gap;
        initial.end = prior->end;
        initial.tail = prior->tail;
        initial.flags |= prior->flags & 1;
    }
    if (bpf_map_update_elem(&mp_socket_io_order, &tid, &initial, BPF_ANY) < 0)
    {
        api_failure_sk(API_ARGS_FULL, sk);
        return 0;
    }
    if (direction == MSG_READ)
    {
        __sync_fetch_and_add(&inf->readers, 1);
        if (inf->readers > 1)
            api_failure_sk(API_STREAM_ORDER, sk);
    }
    else
    {
        __sync_fetch_and_add(&inf->writers, 1);
        if (inf->writers > 1)
            api_failure_sk(API_STREAM_ORDER, sk);
    }
    return 0;
}
static __always_inline int finish_socket_order(__u32 direction)
{
    __u64 tid = bpf_get_current_pid_tgid();
    socket_io_order_t *order = bpf_map_lookup_elem(&mp_socket_io_order, &tid);
    if (!order || order->direction != direction || !(order->flags & IO_ORDER_ACTIVE))
        return 0;
    if (order->depth > 1)
    {
        order->depth--;
        return 0;
    }
    void *sk = (void *)order->sk;
    sk_inf_t *inf = bpf_map_lookup_elem(&mp_sk_inf, &sk);
    if (inf && inf->uni_id.ktime == order->identity.ktime && inf->uni_id.id == order->identity.id)
    {
        if (direction == MSG_READ)
            __sync_fetch_and_add(&inf->readers, (__u64)-1);
        else
        {
            order->end = read_write_seq(sk);
            order->tail = bpf_ktime_get_ns();
            order->flags |= 1;
            __sync_fetch_and_add(&inf->writers, (__u64)-1);
        }
    }
    order->flags &= ~IO_ORDER_ACTIVE;
    return 0;
}
FN_KPROBE(tcp_sendmsg_locked)
{
    return enter_socket_order((struct sock *)PT_REGS_PARM1(ctx), MSG_WRITE);
}
SEC("kretprobe/tcp_sendmsg_locked")
int kretprobe__tcp_sendmsg_locked(struct pt_regs *ctx)
{
    return finish_socket_order(MSG_WRITE);
}
FN_KPROBE(tcp_recvmsg)
{
    return enter_socket_order((struct sock *)PT_REGS_PARM1(ctx), MSG_READ);
}
SEC("kretprobe/tcp_recvmsg")
int kretprobe__tcp_recvmsg(struct pt_regs *ctx)
{
    return finish_socket_order(MSG_READ);
}
FN_KPROBE(tcp_cleanup_rbuf)
{
    __u64 tid = bpf_get_current_pid_tgid();
    socket_io_order_t *order = bpf_map_lookup_elem(&mp_socket_io_order, &tid);
    if (!order || order->direction != MSG_READ || order->sk != PT_REGS_PARM1(ctx))
        return 0;
    __s32 copied = PT_REGS_PARM2(ctx);
    if (copied > 0)
    {
        order->end = read_copied_seq((void *)order->sk);
        order->tail = bpf_ktime_get_ns();
        order->flags |= 1;
    }
    return 0;
}

FN_KPROBE(tcp_sendpage_locked)
{
    return enter_socket_order((struct sock *)PT_REGS_PARM1(ctx), MSG_WRITE);
}
SEC("kretprobe/tcp_sendpage_locked")
int kretprobe__tcp_sendpage_locked(struct pt_regs *ctx)
{
    return finish_socket_order(MSG_WRITE);
}

FN_KPROBE(tcp_sendpage)
{
    return enter_socket_order((struct sock *)PT_REGS_PARM1(ctx), MSG_WRITE);
}
SEC("kretprobe/tcp_sendpage")
int kretprobe__tcp_sendpage(struct pt_regs *ctx)
{
    return finish_socket_order(MSG_WRITE);
}

// Splice reads bypass tcp_recvmsg. The caller holds the socket lock; the
// existing cleanup_rbuf probe samples copied_seq before it is released.
FN_KPROBE(tcp_read_sock)
{
    return enter_socket_order((struct sock *)PT_REGS_PARM1(ctx), MSG_READ);
}
SEC("kretprobe/tcp_read_sock")
int kretprobe__tcp_read_sock(struct pt_regs *ctx)
{
    return finish_socket_order(MSG_READ);
}

// tcp_read_sock can be inlined into this path. Keep the outer operation active
// until return; concurrent readers invalidate it even across lock releases.
FN_KPROBE(tcp_splice_read)
{
    struct sock *sk = NULL;
    if (get_sk_with_typ((struct socket *)PT_REGS_PARM1(ctx), &sk, SOCK_STREAM))
        return enter_socket_order(sk, MSG_READ);
    return 0;
}
SEC("kretprobe/tcp_splice_read")
int kretprobe__tcp_splice_read(struct pt_regs *ctx)
{
    __u64 tid = bpf_get_current_pid_tgid();
    socket_io_order_t *order = bpf_map_lookup_elem(&mp_socket_io_order, &tid);
    if (order && order->direction == MSG_READ && (__s32)PT_REGS_RC(ctx) > 0)
    {
        order->end = read_copied_seq((void *)order->sk);
        order->tail = bpf_ktime_get_ns();
        order->flags |= 1;
    }
    return finish_socket_order(MSG_READ);
}

// Compilers can inline tcp_sendpage_locked into tcp_sendpage. Hook the shared
// send implementation as well; nested calls share one range and active count.
FN_KPROBE(do_tcp_sendpages)
{
    return enter_socket_order((struct sock *)PT_REGS_PARM1(ctx), MSG_WRITE);
}
SEC("kretprobe/do_tcp_sendpages")
int kretprobe__do_tcp_sendpages(struct pt_regs *ctx)
{
    return finish_socket_order(MSG_WRITE);
}

// Admit identities at observed connection boundaries. Creating them at a later
// I/O would make an old unobserved socket appear fresh after a capture loss.
static __always_inline int enter_api_connect(struct pt_regs *ctx)
{
    __u64 tid = bpf_get_current_pid_tgid();
    __u64 sk = PT_REGS_PARM1(ctx);
    if (bpf_map_update_elem(&mp_connect_sk, &tid, &sk, BPF_ANY) < 0)
        api_count_failure(API_ARGS_FULL);
    return 0;
}
static __always_inline int finish_api_connect(struct pt_regs *ctx)
{
    __u64 tid = bpf_get_current_pid_tgid();
    __u64 *saved = bpf_map_lookup_elem(&mp_connect_sk, &tid);
    if (saved && (__s32)PT_REGS_RC(ctx) == 0)
    {
        void *sk = (void *)*saved;
        del_sk_inf(sk);
        clean_protocol_filter(sk);
        sk_inf_t initial = {};
        get_sk_inf(sk, &initial, 1);
    }
    bpf_map_delete_elem(&mp_connect_sk, &tid);
    return 0;
}
FN_KPROBE(tcp_v4_connect)
{
    return enter_api_connect(ctx);
}
SEC("kretprobe/tcp_v4_connect")
int kretprobe__tcp_v4_connect(struct pt_regs *ctx)
{
    return finish_api_connect(ctx);
}
FN_KPROBE(tcp_v6_connect)
{
    return enter_api_connect(ctx);
}
SEC("kretprobe/tcp_v6_connect")
int kretprobe__tcp_v6_connect(struct pt_regs *ctx)
{
    return finish_api_connect(ctx);
}
SEC("kretprobe/inet_csk_accept")
int kretprobe__inet_csk_accept(struct pt_regs *ctx)
{
    void *sk = (void *)PT_REGS_RC(ctx);
    if (sk)
    {
        del_sk_inf(sk);
        clean_protocol_filter(sk);
        sk_inf_t initial = {};
        get_sk_inf(sk, &initial, 1);
    }
    return 0;
}
FN_KPROBE(tcp_finish_connect)
{
    void *sk = (void *)PT_REGS_PARM1(ctx);
    sk_inf_t *inf = bpf_map_lookup_elem(&mp_sk_inf, &sk);
    if (inf)
        inf->read_base = read_copied_seq(sk);
    return 0;
}
FN_KPROBE(sk_destruct)
{
    void *sk = (void *)PT_REGS_PARM1(ctx);
    del_sk_inf(sk);
    clean_protocol_filter(sk);
    return 0;
}
