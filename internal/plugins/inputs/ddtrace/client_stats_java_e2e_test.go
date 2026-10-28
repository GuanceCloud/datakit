// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package ddtrace

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/require"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	itrace "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/trace"
)

// Set DDTRACE_JAVA_AGENT_JAR to run the actual Java tracer through both receivers
// and the tracing Feed path. No DataWay or external backend is needed.
func TestClientStatsJavaAgentE2E(t *testing.T) {
	jar := os.Getenv("DDTRACE_JAVA_AGENT_JAR")
	if jar == "" {
		t.Skip("set DDTRACE_JAVA_AGENT_JAR to run the Java Agent integration test")
	}
	_, err := os.Stat(jar)
	require.NoError(t, err)
	java, javac := "java", "javac"
	if javaHome := os.Getenv("DDTRACE_JAVA_HOME"); javaHome != "" {
		java, javac = filepath.Join(javaHome, "bin", "java"), filepath.Join(javaHome, "bin", "javac")
	}
	dir := t.TempDir()
	compile := exec.Command(javac, "-cp", jar, "-d", dir, "testdata/ClientStatsProbe.java")
	out, err := compile.CombinedOutput()
	require.NoError(t, err, "compile Java probe: %s", out)
	for _, mode := range []string{"zero", "sampled", "forced", "single"} {
		t.Run(mode, func(t *testing.T) {
			feed := dkio.NewMockedFeeder()
			ipt := NewTestInput(feed)
			ipt.ClientStatsEnable = true
			restore := SetAfterGatherForTest(feed)
			defer restore()
			var requests, statsPosts, tracePosts, selectedSpans atomic.Int64
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				index, err := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/order/"))
				if err != nil {
					t.Errorf("bad probe path: %s", r.URL.Path)
				}
				if index%4 == 0 {
					time.Sleep(150 * time.Millisecond)
					w.WriteHeader(http.StatusInternalServerError)
				} else {
					time.Sleep(20 * time.Millisecond)
				}
				_, _ = w.Write([]byte("ok"))
			}))
			defer backend.Close()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case info:
					ipt.handleDDInfo(w, r)
				case stats:
					statsPosts.Add(1)
					ipt.handleDDStats(w, r)
				case v3, v4, v5:
					body, err := io.ReadAll(r.Body)
					if err != nil {
						t.Errorf("read Java trace: %v", err)
					}
					if len(body) > 0 {
						var traces DDTraces
						if r.URL.Path == v5 {
							err = traces.UnmarshalMsgDictionary(body)
						} else {
							err = decodeRequest(&itrace.TraceParameters{Media: itrace.GetContentType(r), Body: bytes.NewBuffer(body)}, &traces)
						}
						if err != nil {
							t.Errorf("decode Java trace: %v", err)
						}
						for _, trace := range traces {
							tracePosts.Add(int64(len(trace)))
							for _, span := range trace {
								if span != nil && span.Metrics[keySpanSamplingMechanism] == spanSamplingRuleMechanism {
									selectedSpans.Add(1)
								}
							}
						}
					}
					r.Body = io.NopCloser(bytes.NewReader(body))
					ipt.handleDDTraces(w, r)
				default:
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte("{}"))
				}
			}))
			defer server.Close()
			rate := "0"
			if mode == "sampled" {
				rate = "1"
			}
			args := []string{"-javaagent:" + jar, "-Ddd.service=datakit-stats-e2e",
				"-Ddd.trace.agent.url=" + server.URL, "-Ddd.trace.sample.rate=" + rate,
				"-Ddd.trace.http.client.error.statuses=500-599", "-Ddd.trace.telemetry.enabled=false"}
			if mode == "single" {
				args = append(args, `-Ddd.span.sampling.rules=[{"service":"datakit-stats-e2e","name":"probe.client","sample_rate":1}]`)
			}
			args = append(args, "-cp", jar+string(os.PathListSeparator)+dir, "ClientStatsProbe", backend.URL, mode)
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			run := exec.CommandContext(ctx, java, args...)
			run.Env = append(os.Environ(), "_DD_TRACE_STATS_INTERVAL=1000")
			out, err := run.CombinedOutput()
			require.NoError(t, err, "Java probe: %s", out)
			require.Equal(t, int64(20), requests.Load())
			require.Positive(t, statsPosts.Load(), "Java did not auto-report stats")
			var durations [2][]int64
			for _, line := range strings.Split(string(out), "\n") {
				var duration int64
				var isError bool
				if n, _ := fmt.Sscanf(line, "PROBE %d %t", &duration, &isError); n == 2 {
					index := 0
					if isError {
						index = 1
					}
					durations[index] = append(durations[index], duration)
				}
			}
			require.Len(t, durations[0], 15, "Java span observations: %s", out)
			require.Len(t, durations[1], 5, "Java span errors: %s", out)
			var points []*point.Point
			for {
				batch, err := feed.AnyPoints(20 * time.Millisecond)
				if err != nil {
					break
				}
				points = append(points, batch...)
			}
			assertJavaStats(t, points, durations)
			var clientSpans, parentSpans int
			for _, pt := range points {
				if pt.Name() != inputName {
					continue
				}
				if pt.GetTag(itrace.TagOperation) == "probe.client" {
					clientSpans++
					if mode == "single" {
						require.Contains(t, pt.Get(itrace.FieldMessage), `"_dd.span_sampling.mechanism":8`)
					}
				} else if pt.GetTag(itrace.TagOperation) == "probe.root" {
					parentSpans++
				}
			}
			if mode == "zero" {
				// Java's metrics aggregator forces error traces into its writer
				// without changing their rejected sampling priority.
				require.Equal(t, int64(2*len(durations[1])), tracePosts.Load())
				require.Zero(t, clientSpans+parentSpans)
			} else {
				require.Positive(t, tracePosts.Load())
				if mode == "single" {
					require.Equal(t, int64(len(durations[0])), selectedSpans.Load())
					require.Equal(t, selectedSpans.Load(), int64(clientSpans), "every selected span must reach tracing Feed")
					require.Zero(t, parentSpans, "single span sampling must not retain the parent")
				} else {
					require.Equal(t, 20, clientSpans, "client spans must reach tracing Feed")
					require.Equal(t, 20, parentSpans, "retained parents must reach tracing Feed")
				}
			}
			t.Logf("mode=%s requests=%d errors=5 stats_posts=%d received_spans=%d selected_spans=%d fed_client_spans=%d fed_parent_spans=%d",
				mode, requests.Load(), statsPosts.Load(), tracePosts.Load(), selectedSpans.Load(), clientSpans, parentSpans)
		})
	}
}

func assertJavaStats(t *testing.T, points []*point.Point, durations [2][]int64) {
	t.Helper()
	var hits, errors, duration int64
	buckets := map[string]map[string]float64{"ok": {}, "error": {}}
	for _, pt := range points {
		require.NotEqual(t, "tracing_metrics", pt.Name(), "stats must not also produce span-derived metrics")
		if pt.GetTag("name") != "probe.client" || pt.GetTag("span_kind") != "client" {
			continue
		}
		if pt.Name() == statsMeasurement {
			hits += pt.Get("hits").(int64)
			errors += pt.Get("errors").(int64)
			duration += pt.Get("duration_ns").(int64)
		} else if pt.Name() == statsLatencyMeasurement {
			buckets[pt.GetTag("status")][pt.GetTag("le")] += pt.Get("latency_bucket").(float64)
		}
	}
	require.Equal(t, int64(20), hits)
	require.Equal(t, int64(5), errors)
	var expectedDuration int64
	for status, values := range durations {
		name := "ok"
		if status == 1 {
			name = "error"
		}
		for _, value := range values {
			expectedDuration += value
		}
		require.Equal(t, float64(len(values)), buckets[name]["+Inf"])
		for _, boundary := range statsLatencyBounds {
			var lower, upper float64
			for _, value := range values {
				// Java's DDSketch mapping approximates a bin's value. Only values
				// within 2% of a boundary may move across that boundary.
				us := float64(value) / float64(time.Microsecond)
				if us*1.02 <= float64(boundary) {
					lower++
				}
				if us*0.98 <= float64(boundary) {
					upper++
				}
			}
			got := buckets[name][strconv.FormatInt(boundary, 10)]
			require.GreaterOrEqual(t, got, lower)
			require.LessOrEqual(t, got, upper)
		}
	}
	require.Equal(t, expectedDuration, duration, "sum of exact Java span durations")
}
