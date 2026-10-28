//go:build linux

package procwatch

import (
	"debug/elf"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/asm"
	"github.com/cilium/ebpf/link"
)

// A global uprobe on a single inode must fire once even when discovery sees
// multiple aliases. This runs only against an explicitly supplied test binary.
func TestNativeLibraryAliasProbeLifetime(t *testing.T) {
	path := os.Getenv("DK_EBPF_TEST_GO_BIN")
	if path == "" {
		t.Skip("set explicit isolated Go fixture path")
	}
	if os.Geteuid() != 0 {
		t.Skip("BPF privilege required")
	}
	dir := t.TempDir()
	one := filepath.Join(dir, "libssl-one.so")
	two := filepath.Join(dir, "libssl-two.so")
	if err := os.Link(path, one); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(path, two); err != nil {
		t.Fatal(err)
	}
	f, err := elf.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	symbol, err := findGoRuntimeExecute(f, "main.main")
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	counts, err := ebpf.NewMap(&ebpf.MapSpec{Name: "alias_counts", Type: ebpf.Array, KeySize: 4, ValueSize: 8, MaxEntries: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer counts.Close()
	instructions := asm.Instructions{
		asm.StoreImm(asm.R10, -4, 0, asm.Word), asm.LoadMapPtr(asm.R1, counts.FD()), asm.Mov.Reg(asm.R2, asm.R10), asm.Add.Imm(asm.R2, -4), asm.FnMapLookupElem.Call(),
		asm.JEq.Imm(asm.R0, 0, "done"), asm.Mov.Imm(asm.R1, 1), asm.StoreXAdd(asm.R0, asm.R1, asm.DWord),
		asm.Mov.Imm(asm.R0, 0).WithSymbol("done"), asm.Return(),
	}
	program, err := ebpf.NewProgram(&ebpf.ProgramSpec{Name: "alias_probe", Type: ebpf.Kprobe, License: "GPL", Instructions: instructions})
	if err != nil {
		t.Fatal(err)
	}
	defer program.Close()
	hooks := map[string]link.Link{}
	attaches, detaches := 0, 0
	tracker, err := NewLibraryTracker([]HookRule{{Re: regexp.MustCompile(`libssl`), Attach: func(target LibraryTarget) error {
		executable, err := link.OpenExecutable(target.Path)
		if err != nil {
			return err
		}
		hook, err := executable.Uprobe("fixture_main", program, &link.UprobeOptions{Address: symbol.Start})
		if err != nil {
			return err
		}
		hooks[target.UID] = hook
		attaches++
		return nil
	}, Detach: func(target LibraryTarget) error {
		if hook := hooks[target.UID]; hook != nil {
			if err := hook.Close(); err != nil {
				return err
			}
			delete(hooks, target.UID)
			detaches++
		}
		return nil
	}}})
	if err != nil {
		t.Fatal(err)
	}
	defer tracker.Clean()
	now := time.Unix(1000, 0)
	tracker.now = func() time.Time { return now }
	tracker.targetFn = resolveLibraryTarget
	current := map[string]struct{}{one: {}, two: {}}
	tracker.scanFn = func(*regexp.Regexp) map[string]struct{} { return current }
	run := func(want uint64) {
		cmd := exec.Command(path, "-mode=bench", "-loops=1", "-workers=1")
		cmd.Stdin = strings.NewReader("run\n")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(string(output), err)
		}
		var value uint64
		if err := counts.Lookup(uint32(0), &value); err != nil {
			t.Fatal(err)
		}
		if value != want {
			t.Fatalf("probe calls=%d want=%d", value, want)
		}
	}
	tracker.Scan()
	run(1)
	if err := os.Remove(one); err != nil {
		t.Fatal(err)
	}
	delete(current, one)
	tracker.Scan()
	run(2)
	if attaches != 1 || detaches != 0 {
		t.Fatal("live alias churn", attaches, detaches)
	}
	clear(current)
	tracker.Scan()
	run(3) // The inode-scoped hook remains through a short restart gap.
	now = now.Add(procwatchDetachGracePeriod)
	tracker.Scan()
	run(3)
	if detaches != 1 || len(hooks) != 0 {
		t.Fatal("last alias retained kernel attachment", detaches)
	}
	t.Logf("native alias dedup: attaches=%d detaches=%d exact probe calls=3", attaches, detaches)
}
