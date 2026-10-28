# Client stats Java fixture

`client_stats_java.msgpack` was produced by a standalone Java program using
`msgpack-core` 0.9.3 and `sketches-java` 0.8.2. It writes the same MessagePack
field layout as `SerializingMetricWriter` in the local dd-trace-java source.
The sketches use its `DDSketchHistograms` settings:
`BitwiseLinearlyInterpolatedMapping(1.0 / 128.0)` and
`CollapsingLowestDenseStore(1024)`.

The fixture contains one bucket, one aggregate entry, two hits, one error,
a 100 ms OK latency and a 200 ms error latency. Its fixed `Start` makes the
wire bytes reproducible. The Go test updates `Start` after decoding before
building points, so the fixture remains usable after the timestamp validation
window.

This fixture verifies Java-to-Go wire compatibility. It does not exercise
runtime Agent capability discovery or automatic reporting.

The optional `TestClientStatsJavaAgentE2E` compiles `ClientStatsProbe.java` with
the Agent JAR and runs real HTTP calls through the Java tracer and DataKit's
Stats and Trace receivers:

```shell
DDTRACE_JAVA_HOME=/path/to/jdk \
DDTRACE_JAVA_AGENT_JAR=/path/to/dd-java-agent.jar \
go test ./internal/plugins/inputs/ddtrace -run '^TestClientStatsJavaAgentE2E$' -count=1 -v
```

Each mode makes 20 HTTP calls, including five HTTP 500 responses. Stats hits,
errors and total duration are checked against actual completed Java spans.
All latency buckets are checked with a 2% allowance around boundaries for
DDSketch approximation. The four modes cover zero sampling, full sampling,
manual keep and single-span sampling. Trace requests go through the actual
decoder, priority filtering and tracing Feed, with exact retained span counts.
Java's Stats aggregator can force error traces into its writer without changing
their P0 priority; this does not imply that DataKit retains those rejected traces.
The test checks DataKit's Feed boundary, not persistence in a remote backend.
