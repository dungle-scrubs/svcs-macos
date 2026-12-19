// Owns: shared fragment loading + run-context construction used by every
// command that touches the fragment union or launchctl.
// Does NOT own: the apply algorithm, plist rendering, wrapper generation.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/dungle-scrubs/svcs-macos/internal/config"
	"github.com/dungle-scrubs/svcs-macos/internal/fragments"
	"github.com/dungle-scrubs/svcs-macos/internal/launchctl"
	"github.com/dungle-scrubs/svcs-macos/internal/marker"
	"github.com/dungle-scrubs/svcs-macos/internal/paths"
	"github.com/dungle-scrubs/svcs-macos/internal/reconcile"
	"github.com/dungle-scrubs/svcs-macos/internal/wrapper"
)

// runCtx is the resolved environment for a CLI command — fragment union,
// paths, and the production launchctl/wrapper helpers.
type runCtx struct {
	Load            *fragments.LoadResult // full loader outcome (union + issues)
	Config          *config.Config        // convenience: Load.Config
	Warnings        []config.Warning      // aggregated parse warnings from valid fragments
	LaunchAgentsDir string
	StateDir        string
	InstallID       string
	UID             int
	LaunchCtl       *launchctl.Client
	WrapperGen      *wrapper.Generator
}

func loadCtx(cmd *cobra.Command) (*runCtx, error) {
	rc, err := loadReadCtx(cmd)
	if err != nil {
		return nil, err
	}
	rc.InstallID, err = reconcile.Initialize(rc.LaunchAgentsDir, rc.StateDir)
	if err != nil {
		return nil, err
	}
	return rc, nil
}

// An absent ID must stay absent for every ownership decision.
func loadInspection(cmd *cobra.Command) (*runCtx, error) {
	rc, err := loadReadCtx(cmd)
	if err != nil {
		return nil, err
	}
	id, found, err := marker.ExistingID(rc.StateDir)
	if err != nil {
		return nil, err
	}
	if !found {
		fmt.Fprintln(cmd.ErrOrStderr(), "svcs is not initialized. Apply will create an install ID.")
	}
	rc.InstallID = id
	return rc, nil
}

func reportIncomplete(cmd *cobra.Command, load *fragments.LoadResult) error {
	if load == nil || len(load.Invalid)+len(load.Duplicates)+len(load.Conflicts) == 0 {
		return nil
	}
	printFragmentDiagnostics(cmd, load)
	return fmt.Errorf("incomplete configuration: invalid fragments, duplicate services or conflicting labels")
}

// loadReadCtx resolves fragments and runtime paths without creating state.
func loadReadCtx(cmd *cobra.Command) (*runCtx, error) {
	fragDir, _ := cmd.InheritedFlags().GetString("fragments")
	resolved, err := paths.Expand(fragDir)
	if err != nil {
		return nil, fmt.Errorf("expand --fragments: %w", err)
	}
	load, err := fragments.LoadDir(resolved)
	if err != nil {
		return nil, err
	}

	if cmd.Flags().Changed("service") {
		name, err := cmd.Flags().GetString("service")
		if err != nil {
			return nil, err
		}
		if name == "" {
			return nil, fmt.Errorf("--service requires a nonempty name")
		}
		if load.Config.Services[name] == nil {
			printFragmentDiagnostics(cmd, load)
			return nil, fmt.Errorf("service %q is not in the fragment union", name)
		}
	}
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("resolve home dir: %w", err)
	}
	launchAgentsDir := filepath.Join(homeDir, "Library", "LaunchAgents")
	stateDir := filepath.Join(homeDir, ".local", "share", "svcs")
	uid := os.Getuid()
	return &runCtx{
		Load:            load,
		Config:          load.Config,
		Warnings:        load.Warnings,
		LaunchAgentsDir: launchAgentsDir,
		StateDir:        stateDir,
		UID:             uid,
		LaunchCtl:       launchctl.New(uid),
		WrapperGen:      &wrapper.Generator{Dir: filepath.Join(stateDir, "wrappers")},
	}, nil
}

// printWarnings sends parser warnings to stderr in a stable format.
func printWarnings(cmd *cobra.Command, warns []config.Warning) {
	stderr := cmd.ErrOrStderr()
	for _, w := range warns {
		fmt.Fprintf(stderr, "warning [%s] %s: %s\n", w.Code, w.Service, w.Message)
	}
}

// plistPath returns the LaunchAgents plist path for label.
func (c *runCtx) plistPath(label string) string {
	return filepath.Join(c.LaunchAgentsDir, label+".plist")
}

// requireService returns cfg.Services[name] or an error explaining it isn't
// in the fragment union.
func (c *runCtx) requireService(name string) (*config.Service, error) {
	svc, ok := c.Config.Services[name]
	if !ok {
		return nil, fmt.Errorf("service %q is not in the fragment union", name)
	}
	return svc, nil
}

// applyOptions builds reconcile.Options from a loaded fragment set: invalid
// fragments and duplicate names constrain the prune pass.
func (c *runCtx) applyOptions(force bool, service string) reconcile.Options {
	opts := reconcile.Options{
		Force:       force,
		OnlyService: service,
	}
	for _, f := range c.Load.Invalid {
		opts.InvalidFragments = append(opts.InvalidFragments, f.Fragment)
	}
	for _, d := range c.Load.Duplicates {
		opts.DuplicateNames = append(opts.DuplicateNames, d.Name)
	}
	for _, conflict := range c.Load.Conflicts {
		opts.ConflictNames = append(opts.ConflictNames, conflict.Names...)
		opts.ConflictLabels = append(opts.ConflictLabels, conflict.Label)
	}
	return opts
}
