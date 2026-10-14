#ifndef __GOID_TID_H__
#define __GOID_TID_H__

#include <linux/types.h>
#include "bpf_helpers.h"

#include "process_sched.h"

// pid_tgid -> goid
BPF_HASH_MAP(bmap_tid2goid, u64, u64, 12800);
BPF_HASH_MAP(bmap_procinject, u32, proc_inject_t, 12800);
BPF_HASH_MAP(bmap_exec_epoch, u32, u64, 12800);

static __always_inline bool current_go_binding(__u32 pid, proc_inject_t *binding)
{
    if (!binding)
        return false;
    __u64 *epoch = bpf_map_lookup_elem(&bmap_exec_epoch, &pid);
    return epoch && binding->exec_epoch == *epoch;
}

static __always_inline __u64 tracked_goid(__u64 pid_tgid)
{
    __u32 pid = pid_tgid >> 32;
    /* A reused/executed PID without a current Go binding must not inherit
     * stale goroutine state from the previous executable. */
    if (!current_go_binding(pid, bpf_map_lookup_elem(&bmap_procinject, &pid)))
        return 0;
    __u64 *goid = bpf_map_lookup_elem(&bmap_tid2goid, &pid_tgid);
    return goid ? *goid : 0;
}

BPF_HASH_MAP(bmap_proc_filter, u32, proc_filter_info_t, 12800);

static __always_inline bool need_filter_proc(u32 *pid)
{
    proc_filter_info_t *inf = NULL;
    inf = bpf_map_lookup_elem(&bmap_proc_filter, pid);
    if (inf == NULL)
    {
        return false;
    }

    if (inf->disable)
    {
        return true;
    }
    return false;
}

#endif
