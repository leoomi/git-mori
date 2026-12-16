package cli

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/leoomi/git-mori/mori"
)

func (a *app) newFetchCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "fetch",
		Short: "Fetch all repos and fast-forward worktrees that are safely behind",
		Long: `Fetches every repo, then fast-forwards each worktree that tracks a remote
branch, is behind, and has no local commits or uncommitted changes. Others are
reported and left alone.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := a.loadProject()
			if err != nil {
				return err
			}
			items, err := p.FetchAll(cmd.Context())
			out := cmd.OutOrStdout()
			for _, it := range items {
				switch it.Action {
				case mori.FetchUpdated:
					fmt.Fprintf(out, "updated   %s %s (%d new commit(s))\n", it.Repo, it.Branch, it.Behind)
				case mori.FetchDirty:
					fmt.Fprintf(out, "skipped   %s %s: %d behind, but has uncommitted changes\n", it.Repo, it.Branch, it.Behind)
				case mori.FetchDiverged:
					fmt.Fprintf(out, "skipped   %s %s: diverged from upstream (%d behind); merge or rebase yourself\n", it.Repo, it.Branch, it.Behind)
				case mori.FetchFailed:
					fmt.Fprintf(out, "failed    %s %s: %v\n", it.Repo, it.Branch, it.Err)
				}
			}
			if err != nil {
				return err
			}
			fmt.Fprintln(out, "Fetch complete.")
			return nil
		},
	}
}

func (a *app) newExecCommand() *cobra.Command {
	var own bool
	cmd := &cobra.Command{
		Use:   "exec [workspace] -- <command> [args...]",
		Short: "Run a command in each repo folder of a workspace",
		Long: `Runs the command directly (no shell) in each repo folder of the workspace,
continuing after failures. For shell features use e.g. "-- cmd /c ...",
"-- pwsh -c ..." or "-- sh -c ...". MORI_WORKSPACE, MORI_REPO and MORI_BRANCH
are set. Without a workspace: the one you're in, else the current one.`,
		Example: `  git mori exec PAY-123 -- git status --short
  git mori exec --own -- git pull`,
		RunE: func(cmd *cobra.Command, args []string) error {
			dash := cmd.ArgsLenAtDash()
			if dash < 0 {
				return errors.New("put the command after --, e.g. git mori exec -- git status")
			}
			wsArgs, argv := args[:dash], args[dash:]
			if len(wsArgs) > 1 {
				return errors.New("give at most one workspace before --")
			}
			p, err := a.loadProject()
			if err != nil {
				return err
			}
			name, err := a.workspaceArgOrCurrent(p, wsArgs)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			results, err := p.Exec(cmd.Context(), name, argv, mori.ExecOptions{
				Own: own, Stdin: os.Stdin, Stdout: out, Stderr: cmd.ErrOrStderr(),
				Before: func(repo, branch, _ string) { fmt.Fprintf(out, "==> %s (%s)\n", repo, branch) },
			})
			if len(results) == 0 {
				return err
			}
			if err != nil {
				fmt.Fprintln(cmd.ErrOrStderr())
				for _, r := range results {
					if r.Err != nil {
						fmt.Fprintf(cmd.ErrOrStderr(), "failed: %v\n", r.Err)
					}
				}
				return errReported
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&own, "own", false, "only repos the workspace sets a branch for")
	return cmd
}

func (a *app) newDoctorCommand() *cobra.Command {
	var o mori.DoctorOptions
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check the project for problems (and fix what can be fixed)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := a.loadProject()
			if err != nil {
				return err
			}
			rep, err := p.Doctor(cmd.Context(), o)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if rep.LinkType != "" {
				fmt.Fprintf(out, "Links: %s (%s)\n", rep.LinkType, rep.LinkReason)
			}
			if rep.GitVersion != "" {
				fmt.Fprintf(out, "Git:   %s\n", rep.GitVersion)
			}
			fixable := 0
			for _, f := range rep.Findings {
				status := string(f.Severity)
				switch {
				case f.Fixed:
					status = "fixed"
				case f.FixErr != nil:
					status = "fix failed"
				case f.Fixable:
					fixable++
				}
				fmt.Fprintf(out, "%-10s %s: %s\n", status, f.Subject, f.Message)
				if f.FixErr != nil {
					fmt.Fprintf(out, "           %v\n", f.FixErr)
				}
			}
			if n := rep.Problems(); n > 0 {
				if fixable > 0 && !o.Fix {
					fmt.Fprintf(out, "\n%d problem(s); run git mori doctor --fix to fix %d of them.\n", n, fixable)
				} else {
					fmt.Fprintf(out, "\n%d problem(s) need your attention.\n", n)
				}
				return errReported
			}
			fmt.Fprintln(out, "No problems found.")
			return nil
		},
	}
	cmd.Flags().BoolVar(&o.Fix, "fix", false, "fix what can be fixed")
	return cmd
}
