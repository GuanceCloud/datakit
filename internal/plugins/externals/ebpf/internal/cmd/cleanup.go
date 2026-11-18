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
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/ebpflifecycle"
)

func newCleanupCmd() *cobra.Command {
	var opt ebpflifecycle.Options
	cmd := &cobra.Command{
		Use:   "cleanup",
		Short: "Inspect or recover DataKit tracefs probes (read-only unless --apply)",
		Long: "Inspect DataKit kprobe/uprobe remnants. --apply removes proven dead owners. " +
			"--legacy-generic asserts that matching ebpf_<hex>, old manager names (including UIDs), " +
			"and maxactive compatibility remnants belong to DataKit; " +
			"stop all legacy eBPF collectors and disable their restart before using it. " +
			"Legacy migration and cross-namespace recovery require a complete host procfs view.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer cancel()
			shown := 0
			opt.Statistics = func(stats ebpflifecycle.DefinitionStatistics) {
				for _, row := range stats.Top {
					fmt.Fprintf(cmd.OutOrStdout(), "repeat=%d %s %s %.200s (diagnostic only)\n", row.Count, row.Type, row.Kind, row.Target) //nolint:errcheck
				}
			}
			opt.Preview = func(e ebpflifecycle.Event) {
				if shown < 20 {
					fmt.Fprintf(cmd.OutOrStdout(), "%s %s %s\n", e.Class, e.Control, e.ID())
				} //nolint:errcheck
				shown++
			}
			opt.Progress = func(r ebpflifecycle.Report) { fmt.Fprintln(cmd.ErrOrStderr(), r.String()) } //nolint:errcheck
			report, err := ebpflifecycle.Recover(ctx, opt)
			if report.Ambiguous > 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "%d ambiguous legacy candidates kept; --legacy-generic requires confirmed DataKit ownership and stopped collectors.\n", report.Ambiguous) //nolint:errcheck
				if opt.Apply {
					err = errors.Join(err, ebpflifecycle.ErrUnresolved)
				}
			}
			if shown > 20 {
				fmt.Fprintf(cmd.OutOrStdout(), "... %d additional candidates (output capped at 20)\n", shown-20)
			} //nolint:errcheck
			if !opt.Apply {
				fmt.Fprintln(cmd.OutOrStdout(), "Read-only. Use --apply to execute the selected recovery plan.")
			} //nolint:errcheck
			if err != nil {
				return fmt.Errorf("eBPF cleanup incomplete (%s): %w", report, err)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&opt.Apply, "apply", false, "Remove selected events; otherwise only inspect")
	cmd.Flags().StringVar(&opt.HostProc, "host-proc", "", "Host procfs mount, e.g. /rootfs/proc (on the host: /proc)")
	cmd.Flags().BoolVar(&opt.LegacyGeneric, "legacy-generic", false, "Assert ambiguous legacy ebpf/manager events belong to DataKit and include them")
	return cmd
}
