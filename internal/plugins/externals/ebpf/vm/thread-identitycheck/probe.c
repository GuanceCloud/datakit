#include "common.h"
#include "bpf_helpers.h"
#include "../../internal/c/apiflow/thread_identity.h"

SEC("classifier/thread_identity")
int thread_identity(struct __sk_buff *skb)
{
    netdata_meta_t meta = {};
    fill_thread_identity(&meta, ((__u64)1234 << 32) | 5678);
    if (bpf_skb_store_bytes(skb, 0, &meta, sizeof(meta), 0) < 0)
        return 0;
    return skb->len;
}
SEC("classifier/epoch_identity")
int epoch_identity(struct __sk_buff *skb)
{
    __u64 identity = 0;
    netdata_meta_t meta = {};
    if (bpf_skb_load_bytes(skb, 0, &identity, sizeof(identity)) < 0)
        return 0;
    fill_thread_identity(&meta, identity);
    if (bpf_skb_store_bytes(skb, 0, &meta, sizeof(meta), 0) < 0)
        return 0;
    return skb->len;
}
char _license[] SEC("license") = "GPL";
