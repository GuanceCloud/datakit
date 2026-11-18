// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package ebpflifecycle

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	maxInventoryBytes   = 64 << 20
	maxInventoryRecords = 500000
	maxEventLine        = 4096
)

type Class string

const (
	Owned         Class = "owned"
	LegacyDK      Class = "legacy-datakit"
	LegacyGeneric Class = "legacy-ambiguous"
)

type Event struct {
	Control     string `json:"control"`
	Definition  string `json:"definition"`
	Group       string `json:"group"`
	Name        string `json:"name"`
	Class       Class  `json:"class"`
	Owner       Owner  `json:"owner"`
	controlInfo os.FileInfo
}

func (e Event) ID() string { return e.Group + "/" + e.Name }

type Report struct {
	Scanned    int           `json:"scanned"`
	Selected   int           `json:"selected"`
	Removed    int           `json:"removed"`
	Absent     int           `json:"absent"`
	Live       int           `json:"live"`
	Unknown    int           `json:"unknown"`
	Ambiguous  int           `json:"ambiguous"`
	Enabled    int           `json:"enabled"`
	Busy       int           `json:"busy"`
	Failed     int           `json:"failed"`
	Unverified int           `json:"unverified_kernel"`
	Pending    int           `json:"pending"`
	Elapsed    time.Duration `json:"elapsed_ns"`
	Repeated   int           `json:"repeated_targets"`
	Extra      int           `json:"extra_definitions"`
	Omitted    int           `json:"statistics_omitted"`
	AutoLegacy int           `json:"auto_legacy_candidates"`
}

func (r Report) String() string {
	return fmt.Sprintf("scanned=%d selected=%d removed=%d absent=%d live=%d unknown=%d ambiguous=%d enabled=%d busy=%d unverified_kernel=%d failed=%d pending=%d elapsed=%s repeated_targets=%d extra_definitions=%d statistics_omitted=%d auto_legacy_candidates=%d",
		r.Scanned, r.Selected, r.Removed, r.Absent, r.Live, r.Unknown, r.Ambiguous, r.Enabled, r.Busy, r.Unverified, r.Failed, r.Pending, r.Elapsed.Round(time.Millisecond), r.Repeated, r.Extra, r.Omitted, r.AutoLegacy)
}

type Options struct {
	// Apply=false is an inventory/plan: no control file is opened for writing.
	Apply    bool
	HostProc string
	// LegacyGeneric is the operator's assertion that ambiguous legacy names
	// belong to DataKit. All legacy collectors must have been stopped first.
	LegacyGeneric bool
	// LegacyProbeThreshold permits heuristic recovery of excessive
	// historical DK-compatible definitions. Zero keeps ambiguous names untouched.
	LegacyProbeThreshold int
	// Startup reports protected legacy events without delaying new attachments.
	Startup bool
	// Owner restricts post-exit recovery to one captured process incarnation.
	Owner *Owner
	// OwnedOnly restricts a caller to new-format identities. Normal startup
	// also includes provable legacy DataKit events.
	OwnedOnly bool
	// Self permits final recovery of our own events after all runtimes close.
	Self       bool
	Progress   func(Report)
	Preview    func(Event)
	Statistics func(DefinitionStatistics)
}

func traceRoots() []string {
	roots := []string{"/sys/kernel/tracing", "/sys/kernel/debug/tracing", "/rootfs/sys/kernel/tracing", "/rootfs/sys/kernel/debug/tracing", "/host/sys/kernel/tracing", "/host/sys/kernel/debug/tracing"}
	if root := os.Getenv("HOST_ROOT"); root != "" {
		roots = append(roots, filepath.Join(root, "sys/kernel/tracing"), filepath.Join(root, "sys/kernel/debug/tracing"))
	}
	if sys := os.Getenv("HOST_SYS"); sys != "" {
		roots = append(roots, filepath.Join(sys, "kernel/tracing"), filepath.Join(sys, "kernel/debug/tracing"))
	}
	return roots
}

func classify(control, line string) (Event, bool) {
	e, ok := parseProbeEvent(control, line)
	if !ok {
		return Event{}, false
	}
	group, event := e.Group, e.Name
	return classifyProbe(e, group, event)
}

func parseProbeEvent(control, line string) (Event, bool) {
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return Event{}, false
	}
	kind, name, ok := strings.Cut(fields[0], ":")
	if !ok || len(kind) == 0 || (kind[0] != 'p' && kind[0] != 'r') {
		return Event{}, false
	}
	if len(kind) > 1 {
		if kind[0] != 'r' {
			return Event{}, false
		}
		if _, err := strconv.ParseUint(kind[1:], 10, 32); err != nil {
			return Event{}, false
		}
	}
	group, event, ok := strings.Cut(name, "/")
	if !ok || !identifier(group) || !identifier(event) {
		return Event{}, false
	}
	return Event{Control: control, Definition: line, Group: group, Name: event}, true
}

func classifyProbe(e Event, group, event string) (Event, bool) {
	if owner, ok := parseOwner(group); ok {
		e.Class, e.Owner = Owned, owner
		return e, true
	}
	parts := strings.Split(group, "_")
	if strings.HasPrefix(group, "datakit_api_order_") && randomSuffix(strings.TrimPrefix(group, "datakit_api_order_")) {
		e.Class = LegacyDK
		return e, true
	}
	if (len(parts) == 3 || len(parts) == 4) && parts[0] == "dknf" && randomSuffix(parts[len(parts)-1]) {
		pid, err := strconv.ParseUint(parts[1], 10, 32)
		if err == nil && pid > 0 {
			e.Owner.PID = uint32(pid)
			if len(parts) == 4 && strings.HasPrefix(parts[2], "n") {
				e.Owner.Namespace, err = strconv.ParseUint(parts[2][1:], 10, 64)
				if err != nil || e.Owner.Namespace == 0 {
					return Event{}, false
				}
			} else if len(parts) != 3 {
				return Event{}, false
			}
			e.Class = LegacyDK
			return e, true
		}
	}
	if strings.HasPrefix(group, "ebpf_") && randomSuffix(strings.TrimPrefix(group, "ebpf_")) {
		e.Class = LegacyGeneric
		return e, true
	}
	if legacyManagerEvent(group, event) {
		e.Class = LegacyGeneric
		return e, true
	}
	return Event{}, false
}

func legacyManagerEvent(group, event string) bool {
	if group != "kprobes" && group != "uprobes" ||
		!strings.HasPrefix(event, "p_") && !strings.HasPrefix(event, "r_") {
		return false
	}
	i := strings.LastIndexByte(event, '_')
	if i <= 2 {
		return false
	}
	pid, err := strconv.ParseUint(event[i+1:], 10, 32)
	if err != nil {
		return false
	}
	// The manager sanitizes <p|r>_<function>_<UID>_<PID>. Empty UID gives
	// __PID; TLS and Go uprobes and APIFlow kprobes also use nonempty UIDs.
	if pid > 0 {
		return strings.Contains(event[2:i], "_")
	}
	// maxactive compatibility may temporarily create the kernel-generated
	// r_<function>_0 before the library removes it and retries. A kill in
	// between leaves no PID or DK identity. Operator assertion is required.
	return group == "kprobes" && strings.HasPrefix(event, "r_")
}

func identifier(s string) bool {
	if s == "" {
		return false
	}
	for i, c := range s {
		if c != '_' && !(c >= 'a' && c <= 'z') && !(c >= 'A' && c <= 'Z') && !(i > 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

// inventory closes every reader before any mutation. Mutating a seq_file during
// iteration can skip records. Aliases of the same inode are visited only once.
func inventory(ctx context.Context, roots []string) ([]Event, int, error) {
	return inventoryWithParser(ctx, roots, classify)
}

func inventoryWithParser(ctx context.Context, roots []string, parse func(string, string) (Event, bool), files ...string) ([]Event, int, error) {
	explicit := len(files) != 0
	if !explicit {
		files = []string{"kprobe_events", "uprobe_events"}
	}
	var events []Event
	var seen []os.FileInfo
	scanned, consumed := 0, int64(0)
	for _, root := range roots {
		for _, file := range files {
			if err := ctx.Err(); err != nil {
				return nil, scanned, err
			}
			path := filepath.Join(root, file)
			info, err := os.Stat(path)
			if !explicit && errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, scanned, err
			}
			duplicate := false
			for _, previous := range seen {
				if os.SameFile(info, previous) {
					duplicate = true
					break
				}
			}
			if duplicate {
				continue
			}
			seen = append(seen, info)
			fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
			if err != nil {
				return nil, scanned, err
			}
			err = func() error {
				defer unix.Close(fd) //nolint:errcheck
				scanner := bufio.NewScanner(io.LimitReader(rawReader{fd}, maxInventoryBytes-consumed+1))
				scanner.Buffer(make([]byte, 1024), maxEventLine)
				for scanner.Scan() {
					if err := ctx.Err(); err != nil {
						return err
					}
					line := scanner.Text()
					consumed += int64(len(line) + 1)
					scanned++
					if consumed > maxInventoryBytes || scanned > maxInventoryRecords {
						return errors.New("tracefs inventory budget exceeded; no events removed")
					}
					if event, ok := parse(path, line); ok {
						event.controlInfo = info
						events = append(events, event)
					}
				}
				return scanner.Err()
			}()
			if err != nil {
				return nil, scanned, fmt.Errorf("inventory %s: %w", path, err)
			}
		}
	}
	return events, scanned, nil
}

type rawReader struct{ fd int }

func (r rawReader) Read(b []byte) (int, error) {
	for {
		n, err := unix.Read(r.fd, b)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if n < 0 {
			n = 0
		}
		if n == 0 && err == nil {
			err = io.EOF
		}
		return n, err
	}
}
