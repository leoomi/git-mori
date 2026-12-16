package cli

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/leoomi/git-mori/mori"
)

func (a *app) newRmCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "rm <workspace>",
		Short: "Remove a workspace (its links and manifest; worktrees are kept)",
		Long: `Removes the workspace's links and manifest. Worktrees are never deleted here:
those no longer used by any workspace are listed, and "git mori prune" deletes them.
Refused while other workspaces have it as their parent.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := a.loadProject()
			if err != nil {
				return err
			}
			res, err := p.RemoveWorkspace(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "Removed workspace %s\n", args[0])
			if res.WasCurrent {
				fmt.Fprintln(out, "It was the current workspace; current is now unset.")
			}
			for _, f := range res.KeptFiles {
				fmt.Fprintf(out, "Kept your file %s\n", f)
			}
			printChange(out, cmd.ErrOrStderr(), mori.ChangeResult{Orphaned: res.Orphaned})
			return nil
		},
	}
}

func (a *app) newPruneCommand() *cobra.Command {
	var o mori.PruneOptions
	cmd := &cobra.Command{
		Use:   "prune",
		Short: "Delete worktrees no workspace uses",
		Long: `Deletes unused worktrees that have no uncommitted changes and no unpushed
commits. --force deletes the others too: uncommitted changes are lost, commits
stay on their local branch (prune never deletes branches). Base-branch worktrees
and worktrees outside .worktrees are never touched.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := a.loadProject()
			if err != nil {
				return err
			}
			items, err := p.Prune(cmd.Context(), o)
			out := cmd.OutOrStdout()
			verb := "removed"
			if o.DryRun {
				verb = "would remove"
			}
			removed := 0
			for _, it := range items {
				switch {
				case it.Removed && it.Problem != nil:
					fmt.Fprintf(out, "%s %s %s (discarded: %s)\n", verb, it.Repo, it.Branch, problemText(it.Problem))
					removed++
				case it.Removed:
					fmt.Fprintf(out, "%s %s %s\n", verb, it.Repo, it.Branch)
					removed++
				case errors.Is(it.Problem, mori.ErrBaseWorktree):
					// Expected; not worth a line each.
				default:
					fmt.Fprintf(out, "kept    %s %s: %s (use --force to discard)\n", it.Repo, it.Branch, problemText(it.Problem))
				}
			}
			if removed == 0 {
				fmt.Fprintln(out, "Nothing to remove.")
			}
			return err
		},
	}
	cmd.Flags().BoolVar(&o.Force, "force", false, "also delete worktrees with uncommitted changes or unpushed commits")
	cmd.Flags().BoolVar(&o.DryRun, "dry-run", false, "show what would be deleted")
	return cmd
}
