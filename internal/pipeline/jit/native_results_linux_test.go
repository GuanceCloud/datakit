// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2026-present Guance, Inc.

//go:build pipeline_jit && linux && (amd64 || arm64)

package jit

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"unsafe"
)

func TestNativeResultTransportMatchesIndexedAndOwnsOutput(t *testing.T) {
	path := os.Getenv("PLATYPUS_JIT_RUNTIME")
	if path == "" {
		t.Skip("set native runtime path")
	}
	t.Setenv("PLATYPUS_JIT_NATIVE_RESULTS", "1")
	for _, source := range []string{
		"add_key(out,message); add_key(number,3); add_key(flag,true)",
		"doc=load_json(message); add_key(out,doc); add_key(items,[1,2,3])",
		"pt_name(\"changed\"); set_tag(tag,\"t\"); drop_key(message)",
		"add_key(out,\"prefix\"); drop(); cast(missing,\"int\")",
		"add_key(out,\"prefix\"); drop()",
		"pt_kvs_set(key,message)",
		"add_key(out,\"prefix\"); value=1/0",
	} {
		t.Run(source, func(t *testing.T) {
			runner, err := NewRunner(path, "pipeline-go-1.4.3-datakit", 1)
			if err != nil {
				t.Fatal(err)
			}
			defer runner.Close()
			lease, err := runner.acquireProgram(source)
			if err != nil {
				t.Fatal(err)
			}
			defer lease.Release()
			p := lease.program.(*nativeProgram)
			if p.runtime.nativeInto == nil {
				t.Skip("runtime does not expose experimental transport")
			}
			for _, text := range []string{"{\"x\":[1,{\"a\":2}],\"s\":\"<&>\"}", strings.Repeat("x", 9000), strings.Repeat("y", 70000), "{bad"} {
				point := Point{Version: 1, Category: "logging", Measurement: "native", Fields: map[string]any{"message": text, "key": "dynamic"}}
				input, err := EncodeFlatPoints([]Point{point})
				if err != nil {
					t.Fatal(err)
				}
				native, err := p.ProcessIndexedInto(input, nil)
				if err != nil {
					t.Fatal(err)
				}
				if native.Protocol != "native-v1" {
					t.Fatal(native.Protocol)
				}
				fn, schema := p.runtime.nativeInto, p.static
				p.runtime.nativeInto = nil
				p.static = nil
				legacy, err := p.ProcessIndexedInto(input, nil)
				p.runtime.nativeInto = fn
				p.static = schema
				if err != nil {
					t.Fatal(err)
				}
				result := func(b Batch) any {
					record := b.Records[0]
					copyPoint := Point{Version: point.Version, Category: point.Category, Measurement: point.Measurement, Fields: map[string]any{}}
					for k, v := range point.Fields {
						copyPoint.Fields[k] = v
					}
					if record.HasMutations() {
						deltas, err := record.MutationDeltas()
						if err != nil {
							t.Fatal(err)
						}
						for _, d := range deltas {
							if err := d.Apply(&copyPoint); err != nil {
								t.Fatal(err)
							}
						}
					}
					var detail map[string]any
					if len(record.Error) > 0 {
						if err := json.Unmarshal(record.Error, &detail); err != nil {
							t.Fatal(err)
						}
						delete(detail, "record_index")
					}
					return []any{record.Status, record.CommitPrefixError, copyPoint, detail, record.Emitted, b.Diagnostics}
				}
				if !reflect.DeepEqual(result(native), result(legacy)) {
					t.Fatalf("transport mismatch\nnative=%#v\nlegacy=%#v", result(native), result(legacy))
				}
				var scratch Batch
				for i := 0; i < 3; i++ {
					ctx, cancel := context.WithCancel(context.Background())
					b, err := p.ProcessIndexedContextInto(ctx, input, &scratch)
					cancel()
					if err != nil {
						t.Fatal(err)
					}
					if !reflect.DeepEqual(result(b), result(native)) {
						t.Fatal("controlled/reused output differs")
					}
				}
			}
		})
	}
}

func TestNativeResultFuelAndCancellationKeepExactPrefix(t *testing.T) {
	path := os.Getenv("PLATYPUS_JIT_RUNTIME")
	if path == "" {
		t.Skip("set native runtime path")
	}
	t.Setenv("PLATYPUS_JIT_NATIVE_RESULTS", "1")
	runner, err := NewRunner(path, "pipeline-go-1.4.3-datakit", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer runner.Close()
	lease, err := runner.acquireProgram("add_key(first,1); add_key(second,2); drop(); add_key(third,3)")
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	p := lease.program.(*nativeProgram)
	n := p.runtime
	if n.nativeInto == nil {
		t.Skip("runtime does not expose experimental transport")
	}
	input, err := EncodeFlatPoints([]Point{{Version: 1, Category: "logging", Measurement: "prefix"}})
	if err != nil {
		t.Fatal(err)
	}
	normalize := func(b Batch) any {
		r := b.Records[0]
		var operations []MutationOp
		if r.HasMutations() {
			d, err := r.MutationDeltas()
			if err != nil {
				t.Fatal(err)
			}
			operations = d[0].Operations
		}
		var detail map[string]any
		if len(r.Error) != 0 {
			if err := json.Unmarshal(r.Error, &detail); err != nil {
				t.Fatal(err)
			}
			delete(detail, "record_index")
		}
		return []any{r.Status, r.CommitPrefixError, operations, detail}
	}
	var canceled uintptr
	if n.cancelCreate(&canceled) != 0 {
		t.Fatal("create token")
	}
	defer n.cancelDestroy(canceled)
	if n.cancelRequest(canceled) != 0 {
		t.Fatal("cancel token")
	}
	for _, token := range []uintptr{0, canceled} {
		for fuel := uint64(0); fuel < 20; fuel++ {
			options := &processOptions{StructSize: uint32(unsafe.Sizeof(processOptions{})), Flags: 1, Fuel: fuel}
			output := new(nativeBuffer)
			status := n.nativeInto(p.handle, bytesPointer(input), uintptr(len(input)), options, output, token, nil, 0)
			data, err := n.copyAndFree(*output)
			if err != nil {
				t.Fatal(err)
			}
			if status != 0 {
				t.Fatal(nativeError("native", status, data))
			}
			actual, err := decodeNativeBatchInto(data, nil)
			if err != nil {
				t.Fatal(err)
			}
			options.Flags |= 4
			options.OutputCodec = PayloadMutationDelta
			if n.aggregatePollV2 != nil {
				options.Flags |= 8
			}
			status = n.indexedInto(p.handle, CodecFlatPoint, bytesPointer(input), uintptr(len(input)), options, output, token, nil, 0)
			data, err = n.copyAndFree(*output)
			if err != nil {
				t.Fatal(err)
			}
			if status != 0 {
				t.Fatal(nativeError("indexed", status, data))
			}
			expected, err := decodeIndexed(data)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(normalize(actual), normalize(expected)) {
				t.Fatalf("fuel=%d canceled=%v\nactual=%#v\nexpected=%#v", fuel, token != 0, normalize(actual), normalize(expected))
			}
		}
	}
}
