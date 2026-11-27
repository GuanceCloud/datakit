# DataKit pprof dependency patch

This directory carries a DataKit patch on top of
`github.com/google/pprof v0.0.0-20230705174524-200ffdc848b8` for issue #3365.

`MergeOwned` consumes independently parsed input profiles and reuses their sample
storage. Inputs must exclusively own their sample values, labels, and location
slices and must not be used after the call, including on failure. The standard
`Merge` entry point keeps its non-destructive contract. Both entry points retain
location canonicalization, sample aggregation, and zero-sample compaction.
Owned results repack surviving stack references into a compact array so that
a small delta cannot retain discarded slots from the parser's location pool.

Parsing and copying allocate label maps only when the corresponding labels or
units exist. Empty unit entries are not required by the serialized profile format.

After issue #3389, Kubernetes discovery uploads raw snapshots and no longer
uses either profile merge entry point. Static Go pull retains its parsed next
baseline and uses `Merge`. The owned merge patch and its dependency regression
tests remain available; do not use it with a retained parsed baseline.

Preserve these changes when updating this dependency or regenerating vendor.
The consuming merge entry point should be kept separate from upstream `Merge`;
replacing upstream `Merge` with a destructive implementation breaks its contract.
The package-level regression tests and benchmark are in
`internal/plugins/inputs/profile/pull_memory_test.go`:

```sh
go test ./internal/plugins/inputs/profile/... -count=1
go test ./internal/plugins/inputs/profile -run '^$' -bench BenchmarkProfileDeltaMemory -benchmem
```
