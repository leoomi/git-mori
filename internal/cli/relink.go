package cli

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/leoomi/git-mori/mori"
)

func (a *app) newRelinkCommand() *cobra.Command {
	var all, fetch bool
	cmd := &cobra.Command{
		Use:   "relink [workspace]",
		Short: "Make a workspace complete: create missing worktrees and fix links",
		Long: `Creates any worktree the workspace needs, then creates missing links,
re-points wrong ones and removes stale ones. Without arguments it relinks the
workspace you are in; --all relinks every workspace. Safe to run any number of times.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := a.loadProject()
			if err != nil {
				return err
			}
			var targets []string
			if all {
				if len(args) > 0 {
					return errors.New("give a workspace or --all, not both")
				}
				ws, err := p.Workspaces()
				if err != nil {
					return err
				}
				for _, w := range ws {
					targets = append(targets, w.Name)
				}
				if fetch {
					if err := p.Fetch(cmd.Context()); err != nil {
						return err
					}
					fetch = false
				}
			} else {
				name, err := a.workspaceArg(p, args)
				if err != nil {
					return err
				}
				targets = []string{name}
			}
			failed := false
			for _, name := range targets {
				res, err := p.Sync(cmd.Context(), name, mori.SyncOptions{Fetch: fetch})
				if res.Links.Workspace == "" && len(res.Worktrees) == 0 {
					return err // couldn't resolve: nothing was printed
				}
				printSync(cmd.OutOrStdout(), res)
				if err != nil {
					failed = true
				}
			}
			if failed {
				return errReported
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "relink every workspace")
	cmd.Flags().BoolVar(&fetch, "fetch", false, "fetch the repos first")
	return cmd
}

// workspaceArg returns the workspace named in args, or the one containing
// the current directory.
func (a *app) workspaceArg(p *mori.Project, args []string) (string, error) {
	if len(args) > 0 {
		return args[0], nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	if name, ok := p.WorkspaceAt(cwd); ok {
		return name, nil
	}
	return "", errors.New("not inside a workspace folder: name a workspace")
}

func printSync(w io.Writer, r mori.SyncResult) {
	printApply(w, r.Links)
	for _, wt := range r.Worktrees {
		printWorktree(w, wt)
	}
}

func printWorktree(w io.Writer, wt mori.WorktreeResult) {
	switch {
	case wt.Err != nil:
		fmt.Fprintf(w, "  failed   %s: %v\n", wt.Repo, wt.Err)
	case wt.How == mori.HowTrackedRemote:
		fmt.Fprintf(w, "  new      %s: %s (tracking remote branch)\n", wt.Repo, wt.Branch)
	case wt.How == mori.HowLocalBranch:
		fmt.Fprintf(w, "  new      %s: %s (existing local branch)\n", wt.Repo, wt.Branch)
	case wt.How == mori.HowCreated:
		fmt.Fprintf(w, "  new      %s: %s (new local branch from %s, not pushed)\n", wt.Repo, wt.Branch, wt.StartPoint)
	}
}

func printApply(w io.Writer, r mori.ApplyResult) {
	if r.Workspace == "" {
		return
	}
	fmt.Fprintf(w, "%s (%s): %d created, %d updated, %d removed, %d unchanged\n", r.Workspace, r.Type,
		r.Count(mori.ActionCreated), r.Count(mori.ActionUpdated), r.Count(mori.ActionRemoved), r.Count(mori.ActionUnchanged))
	for _, c := range r.Changes {
		switch c.Action {
		case mori.ActionMissing:
			fmt.Fprintf(w, "  missing  %s -> %s (target does not exist)\n", c.Path, c.Target)
		case mori.ActionFailed:
			fmt.Fprintf(w, "  failed   %s: %v\n", c.Path, c.Err)
		}
	}
}
