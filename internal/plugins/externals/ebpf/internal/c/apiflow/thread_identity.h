#ifndef DK_THREAD_IDENTITY_H
#define DK_THREAD_IDENTITY_H

#include "../process_sched/goidtid.h"
#include "l7_stats.h"

static __always_inline void fill_thread_identity(netdata_meta_t *meta, __u64 pid_tgid)
{
    meta->tid = (__u32)pid_tgid;
    meta->goid = tracked_goid(pid_tgid);
}
#endif
