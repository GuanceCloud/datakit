// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2026-present Guance, Inc.

//go:build pipeline_jit && linux && (amd64 || arm64)

package pipeline

import (
	"os"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	pljit "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/pipeline/jit"
)

func TestJITDefaultRegexMatchesGoStringBytes(t *testing.T) {
	runtimePath := os.Getenv("PLATYPUS_JIT_RUNTIME")
	if runtimePath == "" {
		t.Skip("set PLATYPUS_JIT_RUNTIME to test native execution")
	}
	runner, err := pljit.NewRunner(runtimePath, "pipeline-go-1.4.3-datakit", 32)
	if err != nil {
		t.Fatal(err)
	}
	defer runner.Close()
	sources := []string{
		"replace(message,\"\\\\b\\\\w+\\\\b\",\"hit\")",
		"grok(message,\"[[](?P<out>root)[]]\")",
		"add_key(out,match(\".\",message))",
		"replace(message,\"Z\",\"T\"); add_key(out,message)",
		"replace(message,\".\",\"T\"); add_key(out,message)",
		"replace(message,\".\",\"$0\"); add_key(out,message)",
		"replace(message,\"(?P<x>.)(?P<x>.)?\",\"${x}:$01:$$\"); add_key(out,message)",
		"replace(message,\"a*\",\"X\"); add_key(out,message)",
	}
	inputs := []string{"中文 abc", "[root]", "A\xffZ", "\xff\xfe", "a\xffb\n", "\xf0\x9f", "", "中a文"}
	for _, source := range sources {
		t.Run(source, func(t *testing.T) {
			script, err := NewPlScriptSimple(point.Logging, "default-regex.p", source)
			if err != nil {
				t.Fatal(err)
			}
			if check := runner.Check(source); check.Reason != pljit.CheckReasonJITReady {
				t.Fatal(check)
			}
			projection, err := runner.Projection(source)
			if err != nil {
				t.Fatal(err)
			}
			for repeat := 0; repeat < 2; repeat++ {
				var targets []*point.Point
				for _, input := range inputs {
					targets = append(targets, point.NewPoint("regex", point.NewKVs(map[string]any{"message": input}), point.WithTime(time.Unix(1700000000, 123))))
				}
				encoded, err := encodeProjectedJITPoints(point.Logging, targets, projection)
				if err != nil {
					t.Fatal(err)
				}
				batch, err := runner.Process(source, encoded)
				if err != nil {
					t.Fatal(err)
				}
				if len(batch.Records) != len(targets) {
					t.Fatal("native record count")
				}
				for i, input := range inputs {
					ref := pointRun{point: point.NewPoint("regex", point.NewKVs(map[string]any{"message": input}), point.WithTime(time.Unix(1700000000, 123))), script: script}
					runPipelineGo(point.Logging, &ref, nil)
					if batch.Records[i].Status != pljit.TerminalOK {
						t.Fatalf("native terminal %d: %s", batch.Records[i].Status, batch.Records[i].Error)
					}
					if err := applyBenchmarkJITRecord(point.Logging, targets[i], batch, i); err != nil {
						t.Fatal(err)
					}
					if ref.output == nil {
						t.Fatal("Go produced no output")
					}
					if equal, why := targets[i].EqualWithReason(ref.output, point.EqualWithoutKeys(plFieldCost)); !equal {
						t.Fatalf("input=%q repeat=%d: %s\nGo=%v\nJIT=%v", input, repeat, why, ref.output.KVMap(), targets[i].KVMap())
					}
				}
			}
		})
	}
}
