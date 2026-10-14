//go:build linux

package offset

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/cilium/ebpf/btf"
)

func testLayoutSpec(t *testing.T) *btf.Spec {
	t.Helper()
	integer := &btf.Int{Name: "u32", Size: 4}
	tcp := &btf.Struct{Name: "tcp_sock", Size: 32, Members: []btf.Member{{Name: "copied_seq", Type: integer, Offset: 64}, {Name: "write_seq", Type: integer, Offset: 96}}}
	builder, err := btf.NewBuilder([]btf.Type{tcp})
	if err != nil {
		t.Fatal(err)
	}
	data, err := builder.Marshal(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	spec, err := btf.LoadSpecFromReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return spec
}
func TestBTFLayoutCacheResolvesOnceAndReleasesGraph(t *testing.T) {
	spec := testLayoutSpec(t)
	loads := 0
	cache := kernelLayoutCache{load: func() (*btf.Spec, *BTFSource, error) {
		loads++
		return spec, &BTFSource{Path: "fixture", Method: "test"}, nil
	}}
	var wait sync.WaitGroup
	for n := 0; n < 16; n++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			result := cache.get("same", time.Unix(1, 0))
			if result.seqErr != nil || result.seq.offset_copied_seq != 8 {
				t.Error("wrong seq offset", result.seqErr)
			}
		}()
	}
	wait.Wait()
	if loads != 1 {
		t.Fatal("repeated BTF decode", loads)
	}
	result := cache.get("same", time.Unix(1, 0))
	source := cloneBTFSource(result.source)
	source.Path = "mutated"
	offsets := cloneOffsets(result.diagnostics)
	offsets["offset_copied_seq"] = 999
	if result.source.Path != "fixture" || result.diagnostics["offset_copied_seq"] != 8 {
		t.Fatal("caller mutated cached result")
	}
	cache.get("different-file", time.Unix(2, 0))
	if loads != 2 {
		t.Fatal("file fingerprint change was ignored")
	}
}
func TestBTFLayoutCacheFailureBackoff(t *testing.T) {
	loads := 0
	cache := kernelLayoutCache{load: func() (*btf.Spec, *BTFSource, error) { loads++; return nil, nil, errors.New("unavailable") }}
	for n := 0; n < 10; n++ {
		cache.get("same", time.Unix(100+int64(n), 0))
	}
	if loads != 1 {
		t.Fatal("failure caused repeated file decode", loads)
	}
	cache.get("same", time.Unix(110, 0))
	if loads != 2 {
		t.Fatal("failure could not recover")
	}
}
func TestBTFLayoutKeyDetectsReplacementAndSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kernel.btf")
	t.Setenv(KernelBTFPathEnv, path)
	if err := os.WriteFile(path, []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	first := kernelLayoutKey()
	replacement := path + ".new"
	if err := os.WriteFile(replacement, []byte("second"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	second := kernelLayoutKey()
	if first == second {
		t.Fatal("replaced file reused offsets")
	}
	t.Setenv(DisableKernelBTFEnv, "1")
	if second == kernelLayoutKey() {
		t.Fatal("disable option reused enabled result")
	}
}
