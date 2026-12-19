// Package main is the svcs CLI entry point.
//
// Owns: cobra command tree wiring and exit-code translation.
// Does NOT own: any business logic — every command delegates to internal/.
package main

import (
	"fmt"
	"os"
	"runtime/debug"

	"github.com/spf13/cobra"
)

const defaultFragmentsDir = "~/.config/svcs/fragments"

// version is set at release build time via -ldflags "-X main.version=<tag>"
// (e.g. by GoReleaser). When empty — plain `go build`, or `go install
// module@vX.Y.Z` — resolveVersion derives it from the binary's embedded
// build info instead.
var version = ""

// resolveVersion reports the version for `svcs --version`, preferring an
// ldflags-injected value, then the module version embedded by
// `go install module@vX.Y.Z`, then the VCS commit for local builds.
func resolveVersion() string {
	if version != "" {
		return version
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "dev"
	}
	if v := info.Main.Version; v != "" && v != "(devel)" {
		return v
	}
	var rev string
	var dirty bool
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	if rev == "" {
		return "dev"
	}
	if len(rev) > 12 {
		rev = rev[:12]
	}
	if dirty {
		rev += "-dirty"
	}
	return "devel+" + rev
}

func main() {
	if err := newRootCmd().Execute(); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:           "svcs",
		Short:         "Schema-driven launchd reconciler for macOS user LaunchAgents",
		Version:       resolveVersion(),
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.PersistentFlags().String("fragments", defaultFragmentsDir, "directory of service fragments")

	root.AddCommand(
		newApplyCmd(),
		newDiffCmd(),
		newStatusCmd(),
		newRestartCmd(),
		newStopCmd(),
		newLogsCmd(),
		newDestroyCmd(),
		newDoctorCmd(),
	)

	return root
}
