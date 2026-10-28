/* Private syscall probe for exercising the exact production learner. */
#include "../../../internal/c/conntrack/conntrack.c"
struct layout_fixture_bytes {
  __u64 slots[32];
};
struct layout_fixture_command {
  __u64 owner;
  __u32 offset, duplicate, pid, pad;
};
BPF_PERCPU_ARRAY(ipvs_fixture_bytes, struct layout_fixture_bytes);
BPF_ARRAY_MAP(ipvs_fixture_command, __u32, struct layout_fixture_command, 1);
SEC("kprobe/ipvs_layout_check")
int kprobe__ipvs_layout_check(struct pt_regs *ctx) {
  __u32 zero = 0;
  struct layout_fixture_command *command =
      bpf_map_lookup_elem(&ipvs_fixture_command, &zero);
  if (!command || command->pid != bpf_get_current_pid_tgid() >> 32)
    return 0;
  struct ipvs_nat_context *call =
      bpf_map_lookup_elem(&bpfmap_ipvs_nat_context, &zero);
  struct layout_fixture_bytes *data =
      bpf_map_lookup_elem(&ipvs_fixture_bytes, &zero);
  if (!call || !data || command->offset >= 256 || command->offset % 8)
    return 0;
  if (!command->owner) {
    call->samples = 0;
    call->last_owner = 0;
    call->candidate_offset = 0;
    return 0;
  }
  __builtin_memset(data, 0, sizeof(*data));
  __u32 slot = (command->offset >> 3) & 31;
  data->slots[slot] = command->owner | 2;
  if (command->duplicate)
    data->slots[(slot + 1) & 31] = command->owner | 2;
  call->skb = (__u64)data;
  ipvs_learn_nfct(call, command->owner);
  __builtin_memset(data, 0, sizeof(*data));
  return 0;
}
