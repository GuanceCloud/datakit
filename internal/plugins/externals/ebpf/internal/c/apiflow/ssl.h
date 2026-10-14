#ifndef DK_API_SSL_H
#define DK_API_SSL_H

static __always_inline ssl_key_t ssl_key(__u64 ctx)
{
    ssl_key_t key = {.ctx = ctx, .pid = bpf_get_current_pid_tgid() >> 32};
    return key;
}

static __always_inline void ssl_failure(__u32 reason, ssl_key_t *key)
{
    ssl_binding_t *binding = bpf_map_lookup_elem(&bpfmap_ssl_ctx_sockfd, key);
    if (binding)
    {
        void *sk = (void *)binding->skptr[0];
        sk_inf_t *inf = bpf_map_lookup_elem(&mp_sk_inf, &sk);
        if (inf && inf->uni_id.ktime == binding->generation[0].ktime &&
            inf->uni_id.id == binding->generation[0].id)
        {
            api_failure_sk(reason, sk);
            return;
        }
        sk = (void *)binding->skptr[1];
        inf = bpf_map_lookup_elem(&mp_sk_inf, &sk);
        if (inf && inf->uni_id.ktime == binding->generation[1].ktime &&
            inf->uni_id.id == binding->generation[1].id)
        {
            api_failure_sk(reason, sk);
            return;
        }
    }
    api_count_failure(reason);
}

static __always_inline void ssl_bind(__u64 ctx, __s32 read_fd, __s32 write_fd)
{
    __u32 pid = bpf_get_current_pid_tgid() >> 32;
    if (need_filter_proc(&pid))
        return;
    ssl_key_t key = ssl_key(ctx);
    ssl_binding_t binding = {.read_fd = read_fd, .write_fd = write_fd};
    if (bpf_map_update_elem(&bpfmap_ssl_ctx_sockfd, &key, &binding, BPF_ANY) < 0)
        ssl_failure(API_ARGS_FULL, &key);
}

static __always_inline void ssl_enter(struct pt_regs *ctx, __u32 rw, __u32 extended)
{
    __u64 tid = bpf_get_current_pid_tgid();
    __u32 pid = tid >> 32;
    if (need_filter_proc(&pid))
        return;
    ssl_read_args_t *pending = bpf_map_lookup_elem(&bpfmap_ssl_read_args, &tid);
    if (pending)
    {
        pending->depth++;
        return;
    }
    ssl_read_args_t call = {.ctx = (void *)DK_USER_PARM1(ctx),
                            .buf = (void *)DK_USER_PARM2(ctx),
                            .num = DK_USER_PARM3(ctx),
                            .size_out = (void *)DK_USER_PARM4(ctx),
                            .ts = bpf_ktime_get_ns(),
                            .rw = rw,
                            .extended = extended,
                            .depth = 1};
    ssl_key_t key = ssl_key((__u64)call.ctx);
    ssl_binding_t *binding = bpf_map_lookup_elem(&bpfmap_ssl_ctx_sockfd, &key);
    if (binding)
    {
        int side = rw == MSG_READ ? 0 : 1;
        __s32 fd = side == 0 ? binding->read_fd : binding->write_fd;
        if (fd >= 0)
        {
            struct socket *skt = get_socket_from_fd(bpf_get_current_task(), fd);
            struct sock *sk = NULL;
            if (skt && get_sk_with_typ(skt, &sk, SOCK_STREAM))
            {
                sk_inf_t *inf = bpf_map_lookup_elem(&mp_sk_inf, &sk);
                if (!binding->generation[side].ktime ||
                    (inf && binding->skptr[side] == (__u64)sk &&
                     inf->uni_id.ktime == binding->generation[side].ktime &&
                     inf->uni_id.id == binding->generation[side].id))
                {
                    call.skt = skt;
                    call.tcp_seq = rw == MSG_READ ? read_copied_seq(sk) : read_write_seq(sk);
                }
            }
        }
    }
    if (bpf_map_update_elem(&bpfmap_ssl_read_args, &tid, &call, BPF_ANY) < 0)
        ssl_failure(API_ARGS_FULL, &key);
}

static __always_inline void ssl_exit(struct pt_regs *regs)
{
    __u64 pid_tgid = bpf_get_current_pid_tgid();
    ssl_read_args_t *pending = bpf_map_lookup_elem(&bpfmap_ssl_read_args, &pid_tgid);
    if (!pending)
        return;
    if (pending->depth > 1)
    {
        pending->depth--;
        return;
    }
    ssl_read_args_t call = *pending;
    __s64 result = DK_REGS_RC_INT32(regs);
    dk_kernel_ulong actual = 0;
    if (call.extended)
    {
        if (result != 1)
            goto cleanup;
        if (bpf_probe_read(&actual, sizeof(actual), call.size_out) < 0)
        {
            ssl_key_t failed = ssl_key((__u64)call.ctx);
            ssl_failure(API_USER_READ, &failed);
            goto cleanup;
        }
        result = actual;
    }
    if (result <= 0)
        goto cleanup;
    if (result > call.num || result > 0x7fffffff)
    {
        ssl_key_t failed = ssl_key((__u64)call.ctx);
        ssl_failure(API_TLS_BYTES, &failed);
        goto cleanup;
    }
    if (!call.skt)
    {
        api_count_failure(API_TLS_UNBOUND);
        goto cleanup;
    }
    net_data_t *dst = get_net_data_percpu();
    if (!dst)
        goto cleanup;
    tp_syscall_exit_args_t converted = {.ret = result};
    tp_syscall_exit_args_t *ctx = &converted;
    ssl_read_args_t *args = &call;
    tp_syscalls_fn_t fn = call.rw == MSG_READ ? P_USR_SSL_READ : P_USR_SSL_WRITE;
    read_net_meta(args, pid_tgid, dst);
    read_netwrk_data(dst, call.buf, result);
    ssl_key_t key = ssl_key((__u64)call.ctx);
    ssl_binding_t *binding = bpf_map_lookup_elem(&bpfmap_ssl_ctx_sockfd, &key);
    if (binding)
    {
        int side = call.rw == MSG_READ ? 0 : 1;
        binding->skptr[side] = dst->meta.sk_inf.skptr;
        __builtin_memcpy(&binding->generation[side], &dst->meta.sk_inf.uni_id,
                         sizeof(id_generator_t));
    }
    try_upload_net_events(regs, dst);
cleanup:
    bpf_map_delete_elem(&bpfmap_ssl_read_args, &pid_tgid);
}

FN_UPROBE(SSL_read)
{
    ssl_enter(ctx, MSG_READ, 0);
    return 0;
}
FN_URETPROBE(SSL_read)
{
    ssl_exit(ctx);
    return 0;
}
FN_UPROBE(SSL_write)
{
    ssl_enter(ctx, MSG_WRITE, 0);
    return 0;
}
FN_URETPROBE(SSL_write)
{
    ssl_exit(ctx);
    return 0;
}
FN_UPROBE(SSL_read_ex)
{
    ssl_enter(ctx, MSG_READ, 1);
    return 0;
}
FN_URETPROBE(SSL_read_ex)
{
    ssl_exit(ctx);
    return 0;
}
FN_UPROBE(SSL_write_ex)
{
    ssl_enter(ctx, MSG_WRITE, 1);
    return 0;
}
FN_URETPROBE(SSL_write_ex)
{
    ssl_exit(ctx);
    return 0;
}

FN_UPROBE(SSL_set_fd)
{
    __u64 tid = bpf_get_current_pid_tgid();
    ssl_set_fd_args_t args = {.ctx = DK_USER_PARM1(ctx), .fd = DK_USER_PARM2(ctx)};
    if (bpf_map_update_elem(&bpfmap_ssl_set_fd_args, &tid, &args, BPF_ANY) < 0)
    {
        ssl_key_t key = ssl_key(args.ctx);
        ssl_failure(API_ARGS_FULL, &key);
    }
    return 0;
}
FN_URETPROBE(SSL_set_fd)
{
    __u64 tid = bpf_get_current_pid_tgid();
    ssl_set_fd_args_t *args = bpf_map_lookup_elem(&bpfmap_ssl_set_fd_args, &tid);
    if (args && DK_REGS_RC_INT32(ctx) == 1)
        ssl_bind(args->ctx, args->fd, args->fd);
    bpf_map_delete_elem(&bpfmap_ssl_set_fd_args, &tid);
    return 0;
}
FN_UPROBE(SSL_set_bio)
{
    ssl_key_t rkey = ssl_key(DK_USER_PARM2(ctx)), wkey = ssl_key(DK_USER_PARM3(ctx));
    __s32 *r = bpf_map_lookup_elem(&bpfmap_ssl_bio_fd, &rkey);
    __s32 *w = bpf_map_lookup_elem(&bpfmap_ssl_bio_fd, &wkey);
    ssl_bind(DK_USER_PARM1(ctx), r ? *r : -1, w ? *w : -1);
    return 0;
}
FN_UPROBE(SSL_free)
{
    ssl_key_t key = ssl_key(DK_USER_PARM1(ctx));
    bpf_map_delete_elem(&bpfmap_ssl_ctx_sockfd, &key);
    return 0;
}
FN_URETPROBE(SSL_new)
{
    ssl_key_t key = ssl_key(PT_REGS_RC(ctx));
    bpf_map_delete_elem(&bpfmap_ssl_ctx_sockfd, &key);
    return 0;
}
FN_UPROBE(BIO_new_socket)
{
    __u64 tid = bpf_get_current_pid_tgid();
    __u32 pid = tid >> 32;
    if (need_filter_proc(&pid))
        return 0;
    __s32 fd = DK_USER_PARM1(ctx);
    if (bpf_map_update_elem(&bpfmap_bio_new_socket_args, &tid, &fd, BPF_ANY) < 0)
        api_count_failure(API_ARGS_FULL);
    return 0;
}
FN_URETPROBE(BIO_new_socket)
{
    __u64 tid = bpf_get_current_pid_tgid();
    __s32 *fd = bpf_map_lookup_elem(&bpfmap_bio_new_socket_args, &tid);
    ssl_key_t key = ssl_key(PT_REGS_RC(ctx));
    if (fd && key.ctx)
    {
        __s32 value = *fd;
        if (bpf_map_update_elem(&bpfmap_ssl_bio_fd, &key, &value, BPF_ANY) < 0)
            api_count_failure(API_ARGS_FULL);
    }
    bpf_map_delete_elem(&bpfmap_bio_new_socket_args, &tid);
    return 0;
}
FN_UPROBE(BIO_free)
{
    ssl_key_t key = ssl_key(DK_USER_PARM1(ctx));
    bpf_map_delete_elem(&bpfmap_ssl_bio_fd, &key);
    return 0;
}
#endif
