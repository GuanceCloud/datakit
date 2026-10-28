// Exercise the production upload helper without attaching to business sockets.
#include "../../internal/c/apiflow/l7_utils.h"

SEC("kprobe/recovery")
int recovery_fixture(struct pt_regs *ctx)
{
    __u32 zero = 0;
    net_upload_t *upload = bpf_map_lookup_elem(&mp_network_data_per_cpu, &zero);
    if (!upload)
        return 0;
    upload->data.meta.capture_size = 1;
    upload->data.meta.original_size = 1;
    upload->data.meta.flags = 0;
    upload->data.meta.sk_inf.skptr = 0;
    upload->data.payload[0] = 42;
    try_upload_net_events(ctx, &upload->data);
    return 0;
}
char _license[] SEC("license") = "GPL";
