// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package ebpflifecycle

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

var ErrUnresolved = errors.New("DataKit tracefs recovery incomplete")

// Recover inventories tracefs before removing events. Owned events require
// a dead owner. Generic history requires explicit migration or the bulk policy.
func Recover(ctx context.Context, opt Options) (Report, error) {
	self, err := readScopedOwner("/proc", "self")
	if opt.Self && err == nil {
		self, err = CurrentOwner()
	}
	if err != nil {
		return Report{}, fmt.Errorf("identify eBPF owner: %w", err)
	}
	var host string
	if !opt.Self && opt.Owner == nil {
		host, err = hostProc(opt.HostProc)
		if err != nil {
			return Report{}, fmt.Errorf("host proc: %w", err)
		}
	}
	localNamespace, err := procScope("/proc")
	if err != nil {
		return Report{}, fmt.Errorf("identify procfs namespace: %w", err)
	}
	if !opt.Self && opt.Owner == nil && host == "" && localNamespace == initialPIDNamespace {
		// Host installs can use native procfs, subject to the same visibility check.
		host = "/proc"
	}
	v := &processView{
		local: "/proc", host: host, localNamespace: localNamespace, self: self, ctx: ctx,
		checkHost: verifyHostProc, checkProc: verifyProcVisibility,
	}
	return recoverEvents(ctx, opt, v, traceRoots(), removeEvent)
}

func legacyState(v *processView, e Event) ownerState {
	// Namespace-tagged dknf groups can be checked without guessing the PID
	// namespace of an old container. Older PID-only/API groups cannot.
	if e.Owner.Namespace != 0 {
		if v.localNamespace == e.Owner.Namespace {
			pid := strconv.FormatUint(uint64(e.Owner.PID), 10)
			_, err := readOwner(v.local, pid)
			if errors.Is(err, os.ErrNotExist) && v.processAbsent(v.local, pid) || ProcessExited(v.local, pid) {
				return ownerDead
			}
			if err != nil {
				return ownerUnknown
			}
			return ownerLive
		}
		v.loadHost()
		for o := range v.live {
			if o.Namespace == e.Owner.Namespace && o.PID == e.Owner.PID {
				return ownerLive
			}
		}
		if v.hostComplete && v.hostOwnerErr == nil {
			return ownerDead
		}
		return ownerUnknown
	}
	v.loadHost()
	if !v.hostComplete {
		return ownerUnknown
	}
	if v.collectors {
		return ownerLive
	}
	return ownerDead
}

func recoverEvents(ctx context.Context, opt Options, view *processView, roots []string, remove func(Event) error) (report Report, result error) {
	start := time.Now()
	defer func() {
		report.Elapsed = time.Since(start)
		if opt.Progress != nil {
			opt.Progress(report)
		}
	}()
	events, scanned, err := inventory(ctx, roots)
	report.Scanned = scanned
	if err != nil {
		return report, err
	}
	if !opt.Self && opt.Owner == nil {
		stats := SummarizeDefinitions(events)
		report.Repeated, report.Extra, report.Omitted = stats.Repeated, stats.Extra, stats.Omitted
		if opt.Statistics != nil {
			opt.Statistics(stats)
		}
	}
	var bulk map[string]bool
	if !opt.LegacyGeneric && !opt.Self && opt.Owner == nil && !opt.OwnedOnly {
		bulk, report.AutoLegacy = bulkLegacyDefinitions(events, opt.LegacyProbeThreshold)
	}
	states := make(map[Owner]ownerState)
	selected := make([]Event, 0, len(events))
	var unresolved, unknownOwner bool
	for _, event := range events {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		if opt.Self && (event.Class != Owned || event.Owner != view.self) {
			continue
		}
		if opt.Owner != nil && (event.Class != Owned || event.Owner != *opt.Owner) {
			continue
		}
		if opt.OwnedOnly && event.Class != Owned {
			continue
		}
		if opt.Preview != nil {
			opt.Preview(event)
		}
		if event.Class == LegacyGeneric && !opt.LegacyGeneric {
			if !bulk[event.Control+":"+event.ID()] {
				report.Ambiguous++
				continue
			}
		}
		var state ownerState
		if event.Class == Owned {
			var ok bool
			state, ok = states[event.Owner]
			if !ok {
				state = view.state(event.Owner)
				states[event.Owner] = state
			}
			if opt.Self && event.Owner == view.self {
				state = ownerDead
			}
		} else {
			state = legacyState(view, event)
		}
		switch state {
		case ownerDead:
			selected = append(selected, event)
		case ownerLive:
			report.Live++
		case ownerUnknown:
			report.Unknown++
			if !opt.Startup || event.Class == Owned {
				unknownOwner = true
			}
		}
	}
	report.Selected, report.Pending = len(selected), len(selected)
	report.Elapsed = time.Since(start)
	if opt.Progress != nil && opt.Apply && report.Selected > 0 {
		opt.Progress(report)
	}
	if !opt.Apply {
		return report, nil
	}
	if opt.LegacyGeneric && view.collectors {
		return report, errors.Join(ErrUnresolved, errors.New("legacy migration requires all other datakit-ebpf collectors to be stopped and restart disabled"))
	}
	lastProgress := time.Now()
	for _, event := range selected {
		if err := ctx.Err(); err != nil {
			return report, errors.Join(result, err)
		}
		strict := !opt.Startup || event.Class == Owned
		err := remove(event)
		var pathError *os.PathError
		controlFailure := errors.As(err, &pathError) && pathError.Path == event.Control && (pathError.Op == "open" || pathError.Op == "verify")
		switch {
		case err == nil:
			report.Removed++
		case errors.Is(err, ErrProbeEnabled):
			report.Enabled++
			unresolved = unresolved || strict
		case !controlFailure && errors.Is(err, os.ErrNotExist):
			report.Absent++
		case !controlFailure && errors.Is(err, unix.EBUSY):
			report.Busy++
			unresolved = unresolved || strict
		case errors.Is(err, ErrUnverifiedKernel):
			report.Unverified++
			if strict && !errors.Is(result, ErrUnverifiedKernel) {
				result = errors.Join(result, err)
			}
		default:
			report.Failed++
			// Keep error reporting bounded even when thousands of events fail.
			if report.Failed <= 8 {
				result = errors.Join(result, fmt.Errorf("remove %s: %w", event.ID(), err))
			}
		}
		report.Pending--
		if time.Since(lastProgress) >= 5*time.Second {
			report.Elapsed = time.Since(start)
			if opt.Progress != nil {
				opt.Progress(report)
			}
			lastProgress = time.Now()
		}
		if controlFailure || errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) {
			break
		}
	}
	if err := ctx.Err(); err != nil {
		return report, errors.Join(result, err)
	}
	if unknownOwner || unresolved || report.Failed > 0 || report.Pending > 0 || errors.Is(result, ErrUnverifiedKernel) {
		result = errors.Join(result, ErrUnresolved)
		if unknownOwner {
			result = errors.Join(result, errors.New("cannot verify probe owners; provide a complete host procfs view"), view.err, view.hostOwnerErr)
		}
	}
	return report, result
}

func removeEvent(event Event) error {
	// No O_TRUNC: tracefs is shared with every other tracing tool on the node.
	fd, err := unix.Open(event.Control, unix.O_WRONLY|unix.O_APPEND|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return &os.PathError{Op: "open", Path: event.Control, Err: err}
	}
	defer unix.Close(fd) //nolint:errcheck
	// A disappearing/remounted control file is not an already deleted event.
	// Verify the filesystem and snapshot inode before writing any command.
	verify := func() error {
		var fs unix.Statfs_t
		if err := unix.Fstatfs(fd, &fs); err != nil {
			return err
		}
		if fs.Type != unix.TRACEFS_MAGIC && fs.Type != unix.DEBUGFS_MAGIC {
			return errors.New("control is not tracefs/debugfs")
		}
		if event.controlInfo != nil {
			var actual unix.Stat_t
			if err := unix.Fstat(fd, &actual); err != nil {
				return err
			}
			expected, ok := event.controlInfo.Sys().(*syscall.Stat_t)
			if !ok || actual.Dev != expected.Dev || actual.Ino != expected.Ino {
				return errors.New("tracefs control changed since inventory")
			}
		}
		return nil
	}
	if err := verify(); err != nil {
		return &os.PathError{Op: "verify", Path: event.Control, Err: err}
	}
	if err := checkRemovalKernel(); err != nil {
		return err
	}
	// Older kernels do not protect every in-use deletion path consistently.
	// Enablement is an additional guard, not proof of absent perf references.
	enabled, err := ProbeEnabled(event)
	if err != nil {
		return fmt.Errorf("check %s enablement: %w", event.ID(), err)
	}
	if enabled {
		return ErrProbeEnabled
	}
	command := []byte("-:" + event.ID() + "\n")
	n, err := unix.Write(fd, command)
	if err == nil && n != len(command) {
		return errors.New("short tracefs delete write")
	}
	return err
}

// FindOwnProbe resolves one SDK attachment prefix to its tracefs record.
// An empty record means the control file was read and the attachment was absent.
func FindOwnProbe(control, prefix string) (Event, error) {
	file := filepath.Base(control)
	switch file {
	case "kprobe_events", "uprobe_events":
	default:
		return Event{}, fmt.Errorf("invalid probe control %q", control)
	}
	var fs unix.Statfs_t
	if err := unix.Statfs(control, &fs); err != nil {
		return Event{}, err
	}
	if fs.Type != unix.TRACEFS_MAGIC && fs.Type != unix.DEBUGFS_MAGIC {
		return Event{}, errors.New("probe control is not tracefs/debugfs")
	}
	prefix += "_"
	self, err := CurrentOwner()
	if err != nil {
		return Event{}, err
	}
	events, _, err := inventoryWithParser(context.Background(), []string{filepath.Dir(control)}, func(path, line string) (Event, bool) {
		event, ok := classify(path, line)
		suffix, matches := strings.CutPrefix(event.Group, prefix)
		return event, ok && matches && randomSuffix(suffix) && event.Class == Owned && event.Owner == self
	}, file)
	if err != nil || len(events) == 0 {
		return Event{}, err
	}
	if len(events) != 1 {
		return Event{}, fmt.Errorf("multiple probe definitions match attachment %q", prefix)
	}
	return events[0], nil
}

// RemoveOwnProbe retries an exact deletion after the SDK has closed its FDs.
func RemoveOwnProbe(event Event) error {
	err := DeleteProbe(event)
	var pathError *os.PathError
	if errors.Is(err, os.ErrNotExist) && (!errors.As(err, &pathError) || pathError.Path != event.Control) {
		return nil
	}
	return err
}
