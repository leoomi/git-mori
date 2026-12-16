// Package cli implements the git-mori command line. It is the only layer
// that prints; all logic lives in the public mori package.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/leoomi/git-mori/mori"
)

// Version is set at build time with -ldflags "-X .../internal/cli.Version=...".
var Version = "dev"

type app struct {
	projectFlag string
	rawArgs     []string // command-line arguments as given (for completion)
}

// NewRootCommand builds the command tree.
func NewRootCommand() *cobra.Command { return newRoot(&app{}) }

func newRoot(a *app) *cobra.Command {
	root := &cobra.Command{
		Use:   "git-mori",
		Short: "Manage git worktrees across multiple repositories",
		Long: `git-mori keeps one worktree per (repo, branch) and builds workspaces out of
links to them, plus a link to a runtime directory.

Run it as "git-mori" or, when it is on PATH, as "git mori".`,
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       Version,
	}
	root.PersistentFlags().StringVar(&a.projectFlag, "project", "",
		"project root (default: $"+mori.EnvProject+", else search upward from the current directory)")

	root.AddCommand(
		newVersionCommand(),
		a.newInitCommand(),
		a.newRepoCommand(),
		a.newRuntimeCommand(),
		a.newNewCommand(),
		a.newUseCommand(),
		a.newSetCommand(),
		a.newUnsetCommand(),
		a.newExcludeCommand(),
		a.newIncludeCommand(),
		a.newRmCommand(),
		a.newPruneCommand(),
		a.newStatusCommand(),
		a.newLsCommand(),
		a.newWorktreesCommand(),
		a.newRelinkCommand(),
		a.newFetchCommand(),
		a.newExecCommand(),
		a.newDoctorCommand(),
	)
	a.registerCompletions(root)
	return root
}

// loadProject opens the project selected by --project, $MORI_PROJECT or cwd.
func (a *app) loadProject() (*mori.Project, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	return mori.Locate(a.projectFlag, cwd)
}

func newVersionCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the git-mori version",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			fmt.Fprintln(cmd.OutOrStdout(), "git-mori", Version)
		},
	}
}

// errReported means the command already printed the details of its failure.
var errReported = errors.New("failed (details above)")

// Execute runs the CLI and returns the process exit code.
func Execute(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	root := newRoot(&app{rawArgs: args})
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)
	if err := root.ExecuteContext(ctx); err != nil {
		if !errors.Is(err, errReported) {
			fmt.Fprintln(stderr, "git-mori:", err)
		}
		return 1
	}
	return 0
}
