// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/ebpflifecycle"
)

func newTraceFSCleanupCmd() *cobra.Command {
	var root, group, event string
	var apply bool
	cmd := &cobra.Command{
		Use:   "tracefs-cleanup",
		Short: "Inspect or clean tracefs probes by group and event name",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return runTraceFSCleanup(ctx, cmd, root, group, event, apply)
		},
	}
	cmd.Flags().StringVar(&root, "tracefs", "", "Tracefs root; defaults to native, /rootfs and /host discovery")
	cmd.Flags().StringVar(&group, "group", "*", "Group glob, e.g. 'ebpf_*'")
	cmd.Flags().StringVar(&event, "event", "*", "Event glob, e.g. 'r_tcp_recvmsg_*'")
	cmd.Flags().BoolVar(&apply, "apply", false, "Delete selected probes after their collectors and automatic restart are stopped")
	return cmd
}

type cleanupReport struct{ scanned, selected, removed, absent, enabled, busy, failed, pending int }

func (r cleanupReport) String() string {
	return fmt.Sprintf("scanned=%d selected=%d removed=%d absent=%d enabled=%d busy=%d failed=%d pending=%d", r.scanned, r.selected, r.removed, r.absent, r.enabled, r.busy, r.failed, r.pending)
}

// This is an operator-selected cleanup, independent of DataKit ownership.
// Defaults are inventory only; --apply asserts the matching tools are stopped.
func runTraceFSCleanup(ctx context.Context, cmd *cobra.Command, root, group, event string, apply bool) error {
	out, errout := cmd.OutOrStdout(), cmd.ErrOrStderr()
	for _, pattern := range []string{group, event} {
		if _, err := path.Match(pattern, "probe"); err != nil {
			return err
		}
	}
	if apply && !hasLiteralIdentifier(group) && !hasLiteralIdentifier(event) {
		return errors.New("--apply requires a specific --group or --event scope containing a literal name fragment outside glob character classes")
	}
	var roots []string
	if root != "" {
		roots = []string{root}
	}
	events, scanned, err := ebpflifecycle.InspectProbes(ctx, roots)
	if err != nil {
		return err
	}
	selected := make([]ebpflifecycle.Event, 0)
	for _, candidate := range events {
		groupMatches, _ := path.Match(group, candidate.Group)
		eventMatches, _ := path.Match(event, candidate.Name)
		if groupMatches && eventMatches {
			selected = append(selected, candidate)
		}
	}
	for i, candidate := range selected {
		if i >= 20 {
			break
		}
		fmt.Fprintf(out, "%s %s\n", path.Base(candidate.Control), candidate.ID()) //nolint:errcheck
	}
	if len(selected) > 20 {
		fmt.Fprintf(out, "... %d more candidates (preview capped at 20)\n", len(selected)-20)
	} //nolint:errcheck
	stats := ebpflifecycle.SummarizeDefinitions(selected)
	fmt.Fprintf(out, "repeated_targets=%d extra_definitions=%d statistics_omitted=%d (diagnostic only, not orphan proof)\n", stats.Repeated, stats.Extra, stats.Omitted) //nolint:errcheck
	for _, row := range stats.Top {
		fmt.Fprintf(out, "repeat=%d %s %s %.200s\n", row.Count, row.Type, row.Kind, row.Target)
	} //nolint:errcheck
	report := cleanupReport{scanned: scanned, selected: len(selected)}
	if !apply {
		fmt.Fprintln(out, report.String(), "Read-only. Use --apply after stopping the matching collectors.") //nolint:errcheck
		return nil
	}
	return applySelected(ctx, selected, report, errout)
}

// Wildcards and character classes alone can select every valid tracefs name.
// Require an operator-selected literal fragment before touching shared controls.
func hasLiteralIdentifier(pattern string) bool {
	class, escaped := false, false
	for _, char := range pattern {
		if escaped {
			escaped = false
		} else {
			switch char {
			case '\\':
				escaped = true
				continue
			case '[':
				class = true
				continue
			case ']':
				class = false
				continue
			}
		}
		if !class && (char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '_') {
			return true
		}
	}
	return false
}

func applySelected(ctx context.Context, selected []ebpflifecycle.Event, report cleanupReport, errout io.Writer) error {
	report.pending = len(selected)
	defer func() { fmt.Fprintln(errout, report.String()) }() //nolint:errcheck
	lastProgress := time.Now()
	shownErrors := 0
	for _, candidate := range selected {
		if err := ctx.Err(); err != nil {
			return err
		}
		enabled, err := ebpflifecycle.ProbeEnabled(candidate)
		if err != nil {
			report.failed++
		} else if enabled {
			report.enabled++
		} else {
			err = ebpflifecycle.DeleteProbe(candidate)
			var controlError *os.PathError
			controlFailure := errors.As(err, &controlError) && controlError.Path == candidate.Control
			switch {
			case err == nil:
				report.removed++
			case errors.Is(err, ebpflifecycle.ErrProbeEnabled):
				report.enabled++
			case !controlFailure && errors.Is(err, syscall.EBUSY):
				report.busy++
			case !controlFailure && errors.Is(err, os.ErrNotExist):
				report.absent++
			default:
				report.failed++
			}
		}
		report.pending--
		if errors.Is(err, ebpflifecycle.ErrUnverifiedKernel) {
			return err
		}
		if err != nil && shownErrors < 8 {
			fmt.Fprintf(errout, "%s: %v\n", candidate.ID(), err) //nolint:errcheck
			shownErrors++
		}
		if time.Since(lastProgress) >= 5*time.Second {
			fmt.Fprintln(errout, report.String()) //nolint:errcheck
			lastProgress = time.Now()
		}
		if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
			break
		}
		var pathError *os.PathError
		if errors.As(err, &pathError) && pathError.Path == candidate.Control {
			break
		}
	}
	if report.enabled+report.busy+report.failed+report.pending > 0 {
		return errors.New("cleanup incomplete; enabled, busy or failed probes were preserved")
	}
	return nil
}
