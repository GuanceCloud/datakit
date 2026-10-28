# L7 event recovery

This change is based on dev commit 561ba9e29704f350acfd26056627f7b619164560.
It fixes perf output gaps during CPU online/offline transitions without changing
netflow fields, L7 point schemas, or the current diagnostic log qualification.

## Transport ownership

A missing CPU perf entry (ENOENT), or a detached event (EOPNOTSUPP), puts the
original envelope into mp_apiflow_recovery. The storage array has 2,048 entries, each
2,296 bytes: 4,702,208 bytes of value capacity plus a small ownership hash and kernel map overhead. Capacity
is shared across CPUs and old entries are never evicted. Once a CPU has queued
an event, subsequent records use the same queue until userspace ACKs its tail.
An overflow increments explicit output_failed/recovery_admission counters and the
socket gap index. Admission uses at most eight bounded slot probes; collision
exhaustion is also explicit. Linux 4.15 permits only stack values for hash
updates, so the small ownership record is published after the array copy.
Successfully buffered events do not declare a capture loss.

The existing perf consumer checks the queue every 100 ms. Available perf events
are delivered first. Ready ownership keys are sorted by original CPU and source
sequence; only the next sequence is admitted, with a bounded two-second wait
for concurrent map insertions or older perf records. The consumer deletes the
record, hands its captured prefix to the usual handler, then publishes ACK.
On shutdown the consumer drains both channels after probes detach and before
unmapping their storage. BPF gates reopening on that ACK, so recovered bytes cannot be overtaken by new
perf events. This uses the existing event metadata on amd64, arm64 and i386.
A capacity hole eventually advances visibly; no missing event is manufactured.

A per-CPU source sequence hole alone no longer resets every connection. Known
kernel failures carry a socket-local gap index and TCP byte checks remain
active. Unknown pre-socket failures and unlocalized perf loss retain the global
safety boundary, including rejection of older events from other CPUs.

## Parser recovery

A verified TCP byte gap can advance an already decoded HTTP fixed-length body
or the body of a chunk whose length was already read. The missing range must
fit entirely inside that body. The incomplete request/response keeps its FIFO
position until both sides finish, then is discarded as an incomplete
transaction. Later complete transactions on the same connection are exported
normally. Completed transactions preceding the gap are preserved.

Header gaps, missing chunk-size lines/delimiters, unknown loss boundaries and
ranges crossing message boundaries cannot use this recovery. HTTP/2 HPACK and
other protocol gaps keep the existing conservative quarantine; the bounded
transport recovery applies to their events as well. This change does not claim
that arbitrary missing protocol bytes can always be resynchronized safely.

## Observability and validation

l7_event_recovery_total has fixed result labels: buffered, delivered, no_entry,
detached and http_body_boundary. Unrecoverable failures remain in the existing
drop counters. This adds no per-event billing fields or high-cardinality labels.

Regression coverage includes request/response body gaps, known chunk bodies,
exact body endpoints, pipelined FIFO pairing, unsafe headers/boundaries,
FlowPipe integration, source-loss isolation and recovery envelope/key ABI.
Rebuilt BPF objects are checked against the actual 16-byte ownership value, 2,296-byte storage value
and 2,048-entry array/hash specifications.

Native acceptance commands, candidate binary hashes, strict accounting and raw
failure samples are retained under
/home/vico/labs/dk-ebpf-acceptance-20261013/logs/l7-recovery-*
and guests/l7-recovery-*. Short native checks do not replace the final
long-duration run or the customer same-load resource comparison.

The smoke validator follows the current diagnostic log policy: single resets
are verified on port 40010 hard-error evidence; a below-threshold zero-window
probe is verified on its contemporaneous port 40016 socket snapshot. Strict
L7 continuity, transaction counts and byte accounting are unchanged.

## Socket NAT evidence

L7 carries netflow's socket-generation-bound NAT proof in private event
metadata. The active API identity, socket tuple, allocation time and stable
flow snapshot are checked before copying that proof. Userspace retains it on
the existing connection object; unavailable later lookups cannot erase proven
bindings, and conflicts remain unknown. Export fallback retains its existing
semantics without creating packet-cache aliases.

The supplemental AF_PACKET payload backend has been removed. Application
payload comes from syscall/socket events and supported TLS uprobes. The bounded
perf replay above remains, because it replays original events rather than
attempting to reconstruct application I/O from network packets.

The private perf envelope grows by 24 bytes. At 2,048 recovery slots this adds
49,152 bytes, plus 24 bytes per CPU scratch value. Production reuses the existing
netflow socket/flow maps through map replacements; the standalone object has
only one empty slot for each dependency. The legacy event remains below its
511-byte output bound. The C objects and generated Go layout must be rebuilt
together.
