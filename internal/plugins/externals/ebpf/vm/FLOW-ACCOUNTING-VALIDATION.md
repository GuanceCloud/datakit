# TCP byte accounting and netflow process identity

Report date: 2026-10-28.

This is the targeted follow-up to !4236 tracked in #3313. The focused tests
below are separate from final-candidate release acceptance.

## Root causes and changes

The bpf-netlog packet path capped the declared TCP payload length to the captured
content length, then counted that content in the byte-range tracker. With the
existing 2 KiB capture filter, a large TCP segment was therefore undercounted.
Accounting now receives the complete payload length from the IP/TCP headers and
deduplicates the observed sequence ranges. Protocol decoders continue to receive
only captured content. Short truncated IPv4 frames also use the declared IP
length rather than an Ethernet frame-size threshold. Snaplen and retained range
capacity are unchanged.

These byte fields describe unique observed TCP payload bytes, excluding TCP/IP
headers and duplicate retransmitted payload. They do not reconstruct packets
missed by capture or promise complete L7 content from a truncated body.

The netflow aggregation key already includes PID, while its exported tag had
been removed by 2b497dc694 (!3773, 2025-12-17). That MR deliberately removed PID
from external metric tags, but its linked issue does not explain the motivation.
Per the user's explicit decision for #3313, ebpf-net/netflow restores the string
PID tag to distinguish the existing process buckets. It does not merge processes, increase netflow aggregation point count, or change collector settings.
Backend series cardinality can increase because existing points regain their
process identity.

## Targeted validation

- Both affected packages pass their full test suites with the race detector;
  go vet and git diff --check pass.
- Before the fix, independently constructed truncated frames reproduce 192
  counted bytes versus 64,766 declared bytes on IPv4/IPv6 and TX/RX. The PID
  output regression also fails. The repaired path passes sequence-wrap,
  retransmission, partial-overlap, zero captured-body and short-frame cases.
- Real TCP sockets in an isolated WSL network namespace send 1,048,699 request
  bytes and 262,215 response bytes. With the existing 2 KiB capture filter,
  exported netflow Points contain 1,310,914 bytes read and written in total
  across the two observed endpoints, exactly matching the application oracle.
- Existing native HTTP (2,048 transactions) and HTTP/2 (2,048 streams, half
  canceled) regressions pass with zero reported capture drops and no pending
  transactions.
- The byte-range tracker microbenchmark reports 17.43 ns/op, 0 B/op and
  0 allocs/op. This is not a collector resource-comparison result.

[The machine-readable receipt](flow-accounting-validation-20261028.json) records
the base commit, tested source hashes, Go test executable hash, commands, kernel
and raw log hashes. The binary is a test executable, not a release collector;
no BPF source/object was changed or rebuilt for this userspace fix.

## Release acceptance status

For the 2.17.0 release review at dev `aa0965c4a2642223ed44e4a9e7d78e2a8e6deb46`,
the amd64 600-second NAT/L7/concurrency/CPU-hotplug accounting result is recorded
in [final-accounting-validation-20261028.json](final-accounting-validation-20261028.json).
On 2026-10-28, the user confirmed that developers had also passed the final
same-load resource comparison and representative ARM/kernel/CNI validation.
These two checks are recorded as developer validation confirmed by the user,
not as native tests independently rerun during this release review.

The i386 L7 accounting and kernel vmalloc investigations remain deferred at
the user's request, including the outstanding repeated shutdown/hotplug checks.
Historical results remain scoped to their recorded commits and environments;
failed or deferred checks are not relabeled as passes.

## Subsequent HTTP process identity decision

The user also requested restoring PID on ebpf-net/httpflow. Its aggregation key
and string PID tag now both include the observed process ID; PID is also passed
to the existing Kubernetes ownership lookup. Same-process ephemeral ports
continue to roll up. Unlike netflow, HTTP had previously merged processes, so
separating their aggregates can increase both HTTP points and backend series.
Packet-only bpf-netlog/httpflow has no reliable process ID and does not invent
one or add process scans. Diagnostic event logs already retain PID as a field.

The updated regression checks two processes with otherwise identical HTTP
dimensions in both directions, preserving per-process counts, bytes, latency,
service ports and ephemeral-port aggregation. The initial 353cbe445c long-run
attempt is not final-version acceptance; a new candidate must be tested after
this HTTP aggregation change.

## Malformed packet review follow-up

The decoder now bounds declared IP length by CaptureInfo.Length minus link
headers. VXLAN additionally bounds UDP by the outer IP payload, then bounds inner
IP by the UDP/VXLAN/inner-Ethernet envelope. Captured prefix length is not used
as a substitute for original length. Impossible claims are rejected before
connection state is created or TCP ranges are recorded; invalid-length counters
remain bounded by one fixed reason.

The old source fails the IPv4/IPv6 and VXLAN poisoning regression. The repaired
source passes malformed-input tests, legitimate truncated VXLAN byte oracles,
the full l4log race suite, go vet and the real TCP/HTTP/HTTP2 regressions. The JSON
receipt has separate before/after source and log identities for this follow-up.

The native 600-second outcomes for 8a4bc8b9bc are recorded in
[final-accounting-validation-20261028.json](final-accounting-validation-20261028.json).
amd64 passed; i386 completed its traffic but failed strict client L7 accounting by
25 transactions. The separate i386 map-allocation control establishes a kernel
vmalloc address-space constraint. Both i386 investigations are deferred at the
user's request; neither is relabeled as a pass. The malformed-packet fix affects
bpf-netlog; the ebpf-net/conntrack/L7 syscall sources used by the 600-second run
are unchanged.

## IPv6 Hop-by-Hop review follow-up

Review note 150461 correctly reproduced a remaining VXLAN inner-IPv6 error:
gopacket removes Hop-by-Hop bytes from its payload but leaves Contents at the
40-byte fixed IPv6 header. IPv6.Length still includes those extension bytes.
Accounting now also subtracts the already-decoded HopByHop.ActualLength. Original
frame and enclosing datagram checks remain in force; no vendor change or new
extension-header parser is introduced.

The old source fails the new regression. The repaired source passes outer
IPv4/IPv6, 8/16-byte Hop-by-Hop headers, complete/truncated bodies, pure ACKs and
subsequent TCP range accounting. Full l4log race tests, go vet and native
TCP/HTTP/HTTP2 checks pass. The JSON receipt records separate source, binary and
before/after log hashes. Other extensions that the existing decoder does not
handle are not newly claimed as supported.

## Post-fix boundary review

The same decoder is now exercised across alternating Hop-by-Hop/plain IPv6,
IPv4, IPv4/TCP options, VXLAN, capture truncation and Ethernet padding. Every
frame contributes exactly its 16-byte TCP body. The full l4log race suite,
go vet and diff checks pass without further production changes. Neither this
follow-up nor MR !4258 changes vendor. Unsupported extension chains and
encapsulations remain collection limits rather than newly supported features.
