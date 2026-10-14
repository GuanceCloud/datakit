// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2026-present Guance, Inc.

//go:build pipeline_jit && linux && (amd64 || arm64)

package jit

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestNativeOutputScratchSurvivesGrowthAndReuse(t *testing.T) {
	path := os.Getenv("PLATYPUS_JIT_RUNTIME")
	if path == "" {
		t.Skip("set native runtime path")
	}
	for _, indexed := range []bool{false, true} {
		for _, controlled := range []bool{false, true} {
			name := "static"
			if indexed {
				name = "indexed"
			}
			if controlled {
				name += "/controlled"
			}
			t.Run(name, func(t *testing.T) {
				runner, err := NewRunner(path, "pipeline-go-1.4.3-datakit", 1)
				if err != nil {
					t.Fatal(err)
				}
				defer runner.Close()
				const source = "add_key(out,message)"
				lease, err := runner.acquireProgram(source)
				if err != nil {
					t.Fatal(err)
				}
				defer lease.Release()
				program := lease.program.(*nativeProgram)
				if indexed {
					program.static = nil
				} else if program.static == nil {
					t.Fatal("expected static program")
				}
				var borrowed []bool
				n := program.runtime
				if indexed {
					original := n.indexedInto
					n.indexedInto = func(h uintptr, c uint32, in *byte, size uintptr, opt *processOptions, out *nativeBuffer, token uintptr, scratch *byte, capacity uintptr) int32 {
						status := original(h, c, in, size, opt, out, token, scratch, capacity)
						borrowed = append(borrowed, out.Pointer == scratch)
						return status
					}
				} else if controlled {
					original := n.staticCancellableInto
					n.staticCancellableInto = func(h uintptr, in *byte, size uintptr, opt *processOptions, out *nativeBuffer, token uintptr, scratch *byte, capacity uintptr) int32 {
						status := original(h, in, size, opt, out, token, scratch, capacity)
						borrowed = append(borrowed, out.Pointer == scratch)
						return status
					}
				} else {
					original := n.staticInto
					n.staticInto = func(h uintptr, in *byte, size uintptr, opt *processOptions, out *nativeBuffer, scratch *byte, capacity uintptr) int32 {
						status := original(h, in, size, opt, out, scratch, capacity)
						borrowed = append(borrowed, out.Pointer == scratch)
						return status
					}
				}
				var scratch Batch
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				run := func(text string) Batch {
					in, err := EncodeFlatPoints([]Point{{Version: 1, Category: "logging", Measurement: "test", Fields: map[string]any{"message": text}}})
					if err != nil {
						t.Fatal(err)
					}
					var b Batch
					if controlled {
						b, err = program.ProcessIndexedContextInto(ctx, in, &scratch)
					} else {
						b, err = program.ProcessIndexedInto(in, &scratch)
					}
					if err != nil {
						t.Fatal(err)
					}
					if len(b.Records) != 1 || b.Records[0].Status != TerminalOK {
						t.Fatalf("record: %#v", b.Records)
					}
					return b
				}
				textOf := func(b Batch) string {
					if b.Static != nil {
						for _, v := range b.Static.Values {
							if text, ok := v.(string); ok && len(text) > 8000 {
								return text
							}
						}
					}
					for _, record := range b.Records {
						deltas, err := record.MutationDeltas()
						if err != nil {
							t.Fatal(err)
						}
						for _, delta := range deltas {
							for _, op := range delta.Operations {
								if text, ok := op.Value.(string); ok && len(text) > 8000 {
									return text
								}
							}
						}
					}
					t.Fatal("missing long output")
					return ""
				}
				firstText := strings.Repeat("a", 9000)
				first := run(firstText)
				retained := textOf(first)
				if cap(scratch.inline) < first.EncodedBytes || cap(scratch.inline) > maxNativeOutputScratch {
					t.Fatalf("capacity %d output %d", cap(scratch.inline), first.EncodedBytes)
				}
				secondText := strings.Repeat("b", 9000)
				second := run(secondText)
				if retained != firstText || textOf(second) != secondText {
					t.Fatal("retained value changed after buffer reuse")
				}
				if len(borrowed) != 2 || borrowed[0] || !borrowed[1] {
					t.Fatalf("borrowed outputs %v", borrowed)
				}
				// Results above the native caller-buffer ceiling must remain
				// heap-owned on every call, rather than poisoning the next ABI call.
				huge := strings.Repeat("c", maxNativeOutputScratch+1024)
				for i := 0; i < 2; i++ {
					result := run(huge)
					if textOf(result) != huge || cap(scratch.inline) > maxNativeOutputScratch {
						t.Fatal("oversized output reuse failed")
					}
				}
				if borrowed[2] || borrowed[3] {
					t.Fatalf("oversized results borrowed %v", borrowed)
				}
			})
		}
	}
}

func TestNativeOutputScratchDoesNotRetainOversizedResults(t *testing.T) {
	batch := Batch{inline: make([]byte, minNativeOutputScratch)}
	retainNativeOutputCapacity(&batch, maxNativeOutputScratch+1)
	if cap(batch.inline) != minNativeOutputScratch {
		t.Fatal("oversized result retained")
	}
	batch.inline = make([]byte, maxNativeOutputScratch+1)
	batch.ResetForReuse()
	if cap(batch.inline) != 0 {
		t.Fatal("oversized scratch survived release")
	}
}
