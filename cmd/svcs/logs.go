// Owns: `svcs logs` command — print or tail the configured log paths
// for a service. --follow shells out to `tail -f`; --stderr selects the
// stderr log path instead of stdout.
// Does NOT own: log rotation, log aggregation, log search.
package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"

	"github.com/spf13/cobra"
)

func newLogsCmd() *cobra.Command {
	var (
		follow bool
		stderr bool
	)
	c := &cobra.Command{
		Use:   "logs <service>",
		Short: "Tail the configured log paths for a service",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			rc, err := loadReadCtx(cmd)
			if err != nil {
				return err
			}
			printWarnings(cmd, rc.Warnings)

			svc, err := rc.requireService(args[0])
			if err != nil {
				return err
			}
			if svc.Logs == nil {
				return fmt.Errorf("service %s has no logs.{stdout,stderr} configured", svc.Name)
			}
			path := svc.Logs.Stdout
			label := "stdout"
			if stderr {
				path = svc.Logs.Stderr
				label = "stderr"
			}
			if path == "" {
				return fmt.Errorf("service %s has no %s log path configured", svc.Name, label)
			}

			if follow {
				return runTailFollow(cmd, path)
			}
			return runCat(cmd, path)
		},
	}
	c.Flags().BoolVar(&follow, "follow", false, "tail -f the log instead of cat'ing once")
	c.Flags().BoolVar(&stderr, "stderr", false, "select the stderr log path instead of stdout")
	return c
}

func runCat(cmd *cobra.Command, path string) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("log file %s does not exist (yet?)", path)
	}
	if err != nil {
		return err
	}
	_, _ = cmd.OutOrStdout().Write(data)
	return nil
}

// runTailFollow shells out to `tail -f`. Pragmatic choice for a personal
// tool — `tail -f` handles rotation and EOF semantics correctly without us
// having to reimplement them. Inherits stdin/stdout/stderr so Ctrl-C
// reaches the child.
func runTailFollow(cmd *cobra.Command, path string) error {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("log file %s does not exist (yet?)", path)
	}
	c := exec.Command("tail", "-f", path)
	c.Stdin = os.Stdin
	c.Stdout = cmd.OutOrStdout()
	c.Stderr = cmd.ErrOrStderr()
	return c.Run()
}
