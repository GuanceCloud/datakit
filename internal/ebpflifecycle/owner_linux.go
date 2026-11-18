// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

// Package ebpflifecycle owns DataKit's persistent tracefs events. It deliberately
// has no BPF dependency so the supervising DataKit process can recover a child.
package ebpflifecycle

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
)

// Owner identifies a process incarnation in one procfs PID-numbering scope.
// Namespace is that procfs mount's PID namespace, not necessarily the process's
// innermost namespace. Recording the scope makes an absent PID meaningful even
// across container replacement, without assuming that /proc is the host view.
type Owner struct {
	Namespace uint64
	PID       uint32
	StartTime uint64
}

var currentOwner = sync.OnceValues(func() (Owner, error) {
	root, err := hostProc("")
	if err != nil {
		return Owner{}, err
	}
	if root == "" {
		root = "/proc"
	}
	return readScopedOwner(root, "self")
})

func CurrentOwner() (Owner, error) { return currentOwner() }

// ChildOwner captures the identity used by an exec child in the same PID view.
// A child's next startup handles recovery when its host procfs uses other PIDs.
func ChildOwner(pid int, explicit string) (Owner, error) {
	owner, err := readScopedOwner("/proc", strconv.Itoa(pid))
	if err != nil {
		return Owner{}, err
	}
	root, err := hostProc(explicit)
	if err != nil || root == "" {
		return owner, err
	}
	scope, err := procScope(root)
	if err != nil {
		return Owner{}, err
	}
	if scope != owner.Namespace {
		return Owner{}, errors.New("child host procfs uses a different PID view")
	}
	return owner, nil
}

// Prefix leaves room for cilium/ebpf's underscore and sixteen hexadecimal
// characters. Base 36 keeps even maximum-width identities below 63 bytes.
func (o Owner) Prefix(component string) (string, error) {
	if o.Namespace == 0 || o.PID == 0 || o.StartTime == 0 || !validComponent(component) {
		return "", errors.New("invalid tracefs owner or component")
	}
	return "dk1_" + strconv.FormatUint(o.Namespace, 36) + "_" +
		strconv.FormatUint(uint64(o.PID), 36) + "_" + strconv.FormatUint(o.StartTime, 36) + "_" + component, nil
}

func validComponent(s string) bool {
	if len(s) == 0 || len(s) > 5 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z') {
			return false
		}
	}
	return true
}

func parseOwner(group string) (Owner, bool) {
	p := strings.Split(group, "_")
	if (len(p) != 6 && len(p) != 7) || p[0] != "dk1" || !validComponent(p[4]) || !randomSuffix(p[len(p)-1]) {
		return Owner{}, false
	}
	ns, e1 := strconv.ParseUint(p[1], 36, 64)
	pid, e2 := strconv.ParseUint(p[2], 36, 32)
	start, e3 := strconv.ParseUint(p[3], 36, 64)
	o := Owner{ns, uint32(pid), start}
	if e1 != nil || e2 != nil || e3 != nil || ns == 0 || pid == 0 || start == 0 {
		return Owner{}, false
	}
	prefix, _ := o.Prefix(p[4])
	if len(p) == 7 {
		sequence, err := strconv.ParseUint(p[5], 36, 64)
		if err != nil || sequence == 0 {
			return Owner{}, false
		}
		prefix += "_" + strconv.FormatUint(sequence, 36)
	}
	return o, group == prefix+"_"+p[len(p)-1]
}

func randomSuffix(s string) bool {
	if len(s) != 16 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9') && !(c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// Read proc files with a budget and O_NONBLOCK: a mistaken host-proc mount must
// not turn collector startup into an unbounded read or a FIFO wait.
func readText(path string, limit int64) ([]byte, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	defer unix.Close(fd) //nolint:errcheck
	b, err := io.ReadAll(io.LimitReader(rawReader{fd}, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = fmt.Errorf("read budget exceeded: %s", path)
	}
	return b, err
}

func namespace(path string) (uint64, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, errors.New("missing namespace inode")
	}
	return stat.Ino, nil
}

func procScope(root string) (uint64, error) {
	scope, err := namespace(filepath.Join(root, "1/ns/pid"))
	if err == nil {
		return scope, nil
	}
	// Unprivileged host-side unit tests may not inspect PID 1. One NSpid
	// value proves that this procfs numbers our active namespace directly.
	status, readErr := readText(filepath.Join(root, "self/status"), 65536)
	if readErr == nil {
		for _, line := range strings.Split(string(status), "\n") {
			if strings.HasPrefix(line, "NSpid:") && len(strings.Fields(line)) == 2 {
				return namespace(filepath.Join(root, "self/ns/pid"))
			}
		}
	}
	return 0, err
}

func parseStat(b []byte) (uint64, error) {
	// comm can contain spaces and closing parentheses. The last ')' ends it.
	end := strings.LastIndexByte(string(b), ')')
	if end < 0 {
		return 0, errors.New("invalid process stat")
	}
	fields := strings.Fields(string(b[end+1:]))
	if len(fields) <= 19 {
		return 0, errors.New("short process stat")
	}
	return strconv.ParseUint(fields[19], 10, 64) // field 22, fields[0] is state.
}

func readOwner(root, pid string) (Owner, error) {
	base := filepath.Join(root, pid)
	before, err := readText(filepath.Join(base, "stat"), 8192)
	if err != nil {
		return Owner{}, err
	}
	start, err := parseStat(before)
	if err != nil {
		return Owner{}, err
	}
	ns, err := namespace(filepath.Join(base, "ns/pid"))
	if err != nil {
		return Owner{}, err
	}
	status, err := readText(filepath.Join(base, "status"), 65536)
	if err != nil {
		return Owner{}, err
	}
	localPID, err := processNamespacePID(root, ns, before, status)
	if err != nil {
		return Owner{}, err
	}
	after, err := readText(filepath.Join(base, "stat"), 8192)
	if err != nil {
		return Owner{}, err
	}
	endStart, err := parseStat(after)
	if err != nil || endStart != start {
		return Owner{}, errors.New("process changed during owner lookup")
	}
	return Owner{ns, localPID, start}, nil
}

var errNestedPIDUnavailable = errors.New("nested process PID unavailable without NSpid")

func processNamespacePID(root string, ns uint64, stat, status []byte) (uint32, error) {
	for _, line := range strings.Split(string(status), "\n") {
		if strings.HasPrefix(line, "NSpid:") {
			fields := strings.Fields(line)
			if len(fields) > 1 {
				pid, err := strconv.ParseUint(fields[len(fields)-1], 10, 32)
				if err == nil && pid > 0 {
					return uint32(pid), nil
				}
			}
			return 0, errors.New("process namespace PID unavailable")
		}
	}
	// Old kernels lack NSpid. Only use the procfs-visible PID when its
	// numbering scope is the process's active namespace; never guess across
	// a nested container namespace.
	scope, err := procScope(root)
	if err != nil {
		return 0, err
	}
	if scope != ns {
		return 0, errNestedPIDUnavailable
	}
	first, _, _ := strings.Cut(string(stat), " ")
	pid, err := strconv.ParseUint(first, 10, 32)
	if err != nil || pid == 0 {
		return 0, errors.New("procfs PID unavailable")
	}
	return uint32(pid), nil
}

func readScopedOwner(root, pid string) (Owner, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := validateBootTimeView(); err != nil {
		return Owner{}, err
	}
	scope, err := procScope(root)
	if err != nil {
		return Owner{}, err
	}
	before, err := readText(filepath.Join(root, pid, "stat"), 8192)
	if err != nil {
		return Owner{}, err
	}
	start, err := parseStat(before)
	if err != nil {
		return Owner{}, err
	}
	first, _, ok := strings.Cut(string(before), " ")
	visiblePID, err := strconv.ParseUint(first, 10, 32)
	if err != nil || !ok || visiblePID == 0 {
		return Owner{}, errors.New("procfs PID unavailable")
	}
	after, err := readText(filepath.Join(root, pid, "stat"), 8192)
	if err != nil {
		return Owner{}, err
	}
	endStart, err := parseStat(after)
	if err != nil || endStart != start {
		return Owner{}, errors.New("process changed during scoped lookup")
	}
	return Owner{scope, uint32(visiblePID), start}, nil
}

// /proc/PID/stat applies the reader's time-namespace boottime offset. A host
// procfs mount fixes PID numbering, but does not fix this clock view. Keep the
// existing identity format in the zero-offset clock domain; other views are
// unsupported rather than evidence that a live PID has been reused.
func validateBootTimeView() error {
	return validateBootTimeViewAt("/proc")
}

func validateBootTimeViewAt(root string) error {
	thread, err := os.Readlink(filepath.Join(root, "thread-self"))
	if err != nil {
		// thread-self predates time namespaces, but is absent on Linux 3.10.
		// Accept that older procfs layout only with a valid self namespace and
		// no time namespace; missing/unreadable procfs is still an error.
		if errors.Is(err, os.ErrNotExist) {
			_, timeErr := namespace(filepath.Join(root, "self/ns/time"))
			_, pidErr := namespace(filepath.Join(root, "self/ns/pid"))
			if errors.Is(timeErr, os.ErrNotExist) && pidErr == nil {
				return nil
			}
		}
		return fmt.Errorf("identify ownership reader thread: %w", err)
	}
	// timens_offsets is exposed at /proc/TID, but not under task/TID.
	// Resolve the TID using this procfs numbering scope, not gettid().
	base := filepath.Join(root, filepath.Base(thread))
	b, err := readText(filepath.Join(base, "timens_offsets"), 4096)
	if errors.Is(err, os.ErrNotExist) {
		if _, nsErr := namespace(filepath.Join(base, "ns/time")); errors.Is(nsErr, os.ErrNotExist) {
			return nil // Kernels without time namespaces, including upstream 5.4.
		} else {
			return fmt.Errorf("ownership clock offsets unavailable: %w", errors.Join(err, nsErr))
		}
	}
	if err != nil {
		return fmt.Errorf("read ownership clock view: %w", err)
	}
	// timens_offsets describes time_for_children, which may differ from the
	// current reader after unshare(CLONE_NEWTIME), before fork or setns.
	current, err := namespace(filepath.Join(base, "ns/time"))
	if err != nil {
		return fmt.Errorf("identify ownership time namespace: %w", err)
	}
	children, err := namespace(filepath.Join(base, "ns/time_for_children"))
	if err != nil {
		return fmt.Errorf("identify ownership child time namespace: %w", err)
	}
	if current != children {
		return errors.New("ownership time namespace differs from its offset view")
	}
	return validateBootTimeOffset(b)
}

func validateBootTimeOffset(b []byte) error {
	for _, line := range strings.Split(string(b), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != "boottime" {
			continue
		}
		if len(fields) != 3 {
			return errors.New("invalid ownership boottime offset")
		}
		sec, errSec := strconv.ParseInt(fields[1], 10, 64)
		nsec, errNSec := strconv.ParseUint(fields[2], 10, 32)
		if errSec != nil || errNSec != nil || nsec >= 1_000_000_000 {
			return errors.New("invalid ownership boottime offset")
		}
		if sec != 0 || nsec != 0 {
			return errors.New("nonzero time-namespace boottime offset: tracefs ownership requires a zero-offset clock view")
		}
		return nil
	}
	return errors.New("ownership boottime offset unavailable")
}

type ownerState uint8

const (
	ownerUnknown ownerState = iota
	ownerLive
	ownerDead
)

type processView struct {
	local, host              string
	localNamespace           uint64
	self                     Owner
	hostLoaded, hostComplete bool
	checkHost                func(string) (uint32, error)
	checkProc                func(string) error
	procVisibility           map[string]error
	hostOwnerErr             error
	live                     map[Owner]struct{}
	collectors               bool
	err                      error
	ctx                      context.Context
	errors                   int
}

func (v *processView) incomplete(err error) {
	v.hostComplete = false
	if v.errors < 8 {
		v.err = errors.Join(v.err, err)
	}
	v.errors++
}

func processGone(root, pid string) bool {
	_, err := os.Stat(filepath.Join(root, pid))
	return errors.Is(err, os.ErrNotExist)
}

func (v *processView) processAbsent(root, pid string) bool {
	if !processGone(root, pid) {
		return false
	}
	if v.checkProc == nil {
		return true
	}
	// hidepid can return ENOENT for a live PID outside our visibility.
	err, checked := v.procVisibility[root]
	if !checked {
		err = v.checkProc(root)
		if v.procVisibility == nil {
			v.procVisibility = make(map[string]error)
		}
		v.procVisibility[root] = err
		if err != nil {
			v.err = errors.Join(v.err, err)
		}
	}
	return err == nil
}

// ProcessExited proves that an unreaped process has no remaining live threads.
// A zombie leader alone is insufficient: its workers may still hold probe FDs.
// False includes unreadable or changing process information.
func ProcessExited(root, pid string) bool {
	base := filepath.Join(root, pid)
	before, err := readText(filepath.Join(base, "stat"), 8192)
	if err != nil {
		return false
	}
	if _, err := parseStat(before); err != nil {
		return false
	}
	fields := strings.Fields(string(before[strings.LastIndexByte(string(before), ')')+1:]))
	if fields[0] != "Z" && fields[0] != "X" {
		return false
	}
	status, err := readText(filepath.Join(base, "status"), 65536)
	if err != nil {
		return false
	}
	oneThread := false
	for _, line := range strings.Split(string(status), "\n") {
		if values := strings.Fields(line); len(values) == 2 && values[0] == "Threads:" {
			oneThread = values[1] == "1"
			break
		}
	}
	if !oneThread {
		return false
	}
	after, err := readText(filepath.Join(base, "stat"), 8192)
	return err == nil && string(before) == string(after)
}

func (v *processView) state(o Owner) ownerState {
	root := ""
	if v.localNamespace == o.Namespace {
		root = v.local
	}
	if root == "" && v.host != "" {
		if scope, err := procScope(v.host); err == nil && scope == o.Namespace {
			root = v.host
		}
	}
	if root != "" {
		pid := strconv.FormatUint(uint64(o.PID), 10)
		live, err := readScopedOwner(root, pid)
		if errors.Is(err, os.ErrNotExist) && v.processAbsent(root, pid) {
			if scope, scopeErr := procScope(root); scopeErr == nil && scope == o.Namespace {
				return ownerDead
			}
		}
		if err != nil {
			v.incomplete(err)
			return ownerUnknown
		}
		if live.Namespace != o.Namespace {
			return ownerUnknown
		}
		if live == o && !ProcessExited(root, pid) {
			return ownerLive
		}
		return ownerDead
	}
	// A complete scan in a different PID namespace does not prove absence in
	// this one. Never turn a mistaken HOST_PROC=/proc into cross-pod deletion.
	return ownerUnknown
}

func (v *processView) loadHost() {
	if v.hostLoaded {
		return
	}
	v.hostLoaded = true
	v.live = make(map[Owner]struct{})
	if v.host == "" {
		return
	}
	var selfPID uint32
	if v.checkHost != nil {
		var err error
		selfPID, err = v.checkHost(v.host)
		if err != nil {
			v.incomplete(err)
			return
		}
	}
	dirs, err := os.ReadDir(v.host)
	if err != nil {
		v.err = err
		return
	}
	v.hostComplete = true
	for _, dir := range dirs {
		if v.ctx != nil && v.ctx.Err() != nil {
			v.hostComplete = false
			v.err = v.ctx.Err()
			return
		}
		pid, err := strconv.ParseUint(dir.Name(), 10, 32)
		if err != nil {
			continue
		}
		if ProcessExited(v.host, dir.Name()) {
			continue
		}
		o, err := readOwner(v.host, dir.Name())
		if errors.Is(err, os.ErrNotExist) && processGone(v.host, dir.Name()) {
			continue
		} // Process exited during scan.
		if errors.Is(err, errNestedPIDUnavailable) {
			v.hostOwnerErr = err
		} else if err != nil {
			v.incomplete(err)
			continue
		} else {
			v.live[o] = struct{}{}
		}
		if uint32(pid) == selfPID || err == nil && o == v.self {
			continue
		}
		collector, err := isEBPFCollector(filepath.Join(v.host, dir.Name()))
		if errors.Is(err, os.ErrNotExist) && processGone(v.host, dir.Name()) {
			continue
		}
		if err != nil {
			v.incomplete(err)
			continue
		}
		if collector {
			v.collectors = true
		}
	}
}

// Collector discovery uses the host procfs entry and does not need to know
// what PID that process sees inside its own namespace.
func isEBPFCollector(base string) (bool, error) {
	comm, err := readText(filepath.Join(base, "comm"), 256)
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(string(comm)) == "datakit-ebpf" {
		return true, nil
	}
	cmdline, err := readText(filepath.Join(base, "cmdline"), 65536)
	if err != nil {
		return false, err
	}
	command, _, _ := strings.Cut(string(cmdline), "\x00")
	return filepath.Base(command) == "datakit-ebpf", nil
}

func hostProc(explicit string) (string, error) {
	if explicit == "" {
		explicit = os.Getenv("HOST_PROC")
	}
	paths := []string{explicit}
	if explicit == "" {
		paths = []string{"/rootfs/proc", "/host/proc"}
	}
	for _, path := range paths {
		if path == "" {
			continue
		}
		var stat unix.Statfs_t
		if err := unix.Statfs(path, &stat); err != nil {
			if explicit != "" {
				return "", err
			}
			continue
		}
		if stat.Type != unix.PROC_SUPER_MAGIC {
			return "", fmt.Errorf("host proc is not procfs: %s", path)
		}
		return filepath.Clean(path), nil
	}
	return "", nil
}
