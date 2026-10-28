/* Disposable VM test entry point; production contains no test hook. */
#ifndef NAT_BINDING_SOURCE
#define NAT_BINDING_SOURCE "../../../internal/c/conntrack/conntrack.c"
#endif
#include NAT_BINDING_SOURCE

struct binding_command {
  struct nat_rx rx;
  struct nat_record nat;
};
SEC("socket/nat_binding_check")
int socket__nat_binding_check(struct __sk_buff *skb) {
  struct binding_command command = {};
  if (bpf_skb_load_bytes(skb, 0, &command, sizeof(command)))
    return 0;
  bind_socket_nat(&command.rx, &command.nat);
  return skb->len;
}
