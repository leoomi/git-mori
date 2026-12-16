package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/leoomi/git-mori/mori"
)

func (a *app) newNewCommand() *cobra.Command {
	var spec mori.WorkspaceSpec
	var repoFlags []string
	var noFetch, use bool
	cmd := &cobra.Command{
		Use:   "new <workspace>",
		Short: "Create a workspace",
		Long: `Creates a workspace, the worktrees it needs and its links.

Repos you don't give a branch inherit from --parent (or use the base branch).
For each --repo branch: a local branch is checked out if it exists, else the
remote branch is tracked, else a new local branch is created from the parent's
branch for that repo (or the base branch).`,
		Example: `  git mori new epic-payments --runtime perf --repo core=epic/payments --repo ui=epic/payments
  git mori new PAY-123 --parent epic-payments --repo core=feature/PAY-123 --use`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := a.loadProject()
			if err != nil {
				return err
			}
			spec.Name = args[0]
			spec.Repos, err = parseRepoFlags(repoFlags)
			if err != nil {
				return err
			}
			res, err := p.CreateWorkspace(cmd.Context(), spec, mori.ChangeOptions{Fetch: !noFetch})
			if res.Links.Workspace == "" && len(res.Worktrees) == 0 {
				return err // nothing was created
			}
			out := cmd.OutOrStdout()
			printSync(out, res)
			if use {
				if uerr := p.Use(spec.Name); uerr != nil {
					return uerr
				}
				fmt.Fprintf(out, "current -> %s\n", spec.Name)
			}
			if err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "Workspace %s was created with problems; fix them and run: git mori relink %s\n", spec.Name, spec.Name)
				return errReported
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&spec.Parent, "parent", "", "workspace to inherit repos and runtime from")
	cmd.Flags().StringVar(&spec.Runtime, "runtime", "", "runtime to link (default: inherited)")
	cmd.Flags().StringArrayVar(&repoFlags, "repo", nil, "repo=branch for this workspace (repeatable)")
	cmd.Flags().StringSliceVar(&spec.Exclude, "exclude", nil, "repos to leave out (repeatable or comma-separated)")
	cmd.Flags().BoolVar(&noFetch, "no-fetch", false, "don't fetch before creating worktrees")
	cmd.Flags().BoolVar(&use, "use", false, "point current at the new workspace")
	return cmd
}

func parseRepoFlags(flags []string) (map[string]string, error) {
	repos := map[string]string{}
	for _, f := range flags {
		repo, branch, ok := strings.Cut(f, "=")
		if !ok || repo == "" || branch == "" {
			return nil, fmt.Errorf("--repo %q: want repo=branch", f)
		}
		if _, dup := repos[repo]; dup {
			return nil, fmt.Errorf("--repo %s given twice", repo)
		}
		repos[repo] = branch
	}
	return repos, nil
}

// changeCommand builds set/unset/exclude/include style commands.
func (a *app) changeCommand(use, short string, args cobra.PositionalArgs, withFetch bool,
	do func(cmd *cobra.Command, p *mori.Project, args []string, o mori.ChangeOptions) (mori.ChangeResult, error)) *cobra.Command {
	var noFetch bool
	cmd := &cobra.Command{
		Use:   use,
		Short: short,
		Args:  args,
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := a.loadProject()
			if err != nil {
				return err
			}
			res, err := do(cmd, p, args, mori.ChangeOptions{Fetch: withFetch && !noFetch})
			if len(res.Synced) == 0 {
				return err
			}
			printChange(cmd.OutOrStdout(), cmd.ErrOrStderr(), res)
			if err != nil {
				return errReported
			}
			return nil
		},
	}
	if withFetch {
		cmd.Flags().BoolVar(&noFetch, "no-fetch", false, "don't fetch before creating worktrees")
	}
	return cmd
}

func (a *app) newSetCommand() *cobra.Command {
	return a.changeCommand("set <workspace> <repo> <branch>", "Use a branch for a repo in a workspace", cobra.ExactArgs(3), true,
		func(cmd *cobra.Command, p *mori.Project, args []string, o mori.ChangeOptions) (mori.ChangeResult, error) {
			return p.SetBranch(cmd.Context(), args[0], args[1], args[2], o)
		})
}

func (a *app) newUnsetCommand() *cobra.Command {
	return a.changeCommand("unset <workspace> <repo>", "Go back to the inherited branch for a repo", cobra.ExactArgs(2), false,
		func(cmd *cobra.Command, p *mori.Project, args []string, _ mori.ChangeOptions) (mori.ChangeResult, error) {
			return p.UnsetBranch(cmd.Context(), args[0], args[1])
		})
}

func (a *app) newExcludeCommand() *cobra.Command {
	return a.changeCommand("exclude <workspace> <repo>", "Leave a repo out of a workspace (and its children)", cobra.ExactArgs(2), false,
		func(cmd *cobra.Command, p *mori.Project, args []string, _ mori.ChangeOptions) (mori.ChangeResult, error) {
			return p.Exclude(cmd.Context(), args[0], args[1])
		})
}

func (a *app) newIncludeCommand() *cobra.Command {
	cmd := a.changeCommand("include <workspace> <repo> [branch]", "Bring an excluded repo back", cobra.RangeArgs(2, 3), true,
		func(cmd *cobra.Command, p *mori.Project, args []string, o mori.ChangeOptions) (mori.ChangeResult, error) {
			branch := ""
			if len(args) == 3 {
				branch = args[2]
			}
			return p.Include(cmd.Context(), args[0], args[1], branch, o)
		})
	cmd.Long = `Removes the workspace's own exclusion so the repo is inherited again.
If a parent excludes the repo, the workspace gets its own branch: the one
given, or the base branch.`
	return cmd
}

func (a *app) newRuntimeSetCommand() *cobra.Command {
	cmd := a.changeCommand("set <workspace> <runtime|->", "Set a workspace's runtime ('-' = inherit)", cobra.ExactArgs(2), false,
		func(cmd *cobra.Command, p *mori.Project, args []string, _ mori.ChangeOptions) (mori.ChangeResult, error) {
			rt := args[1]
			if rt == "-" {
				rt = ""
			}
			return p.SetRuntime(cmd.Context(), args[0], rt)
		})
	return cmd
}

func (a *app) newUseCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "use [workspace]",
		Short: "Point the project's current link at a workspace (no argument: show it)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := a.loadProject()
			if err != nil {
				return err
			}
			if len(args) == 0 {
				cur, ok := p.Current()
				if !ok {
					return errors.New("no current workspace set")
				}
				fmt.Fprintln(cmd.OutOrStdout(), cur)
				return nil
			}
			if err := p.Use(args[0]); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "current -> %s\n", args[0])
			return nil
		},
	}
}

func printChange(out, errOut io.Writer, res mori.ChangeResult) {
	for _, s := range res.Synced {
		printSync(out, s)
	}
	clean := 0
	for _, o := range res.Orphaned {
		if o.Problem != nil {
			fmt.Fprintf(errOut, "warning: %s %s is no longer used by any workspace and has %v (kept, nothing deleted)\n",
				o.Repo, o.Branch, problemText(o.Problem))
		} else {
			clean++
		}
	}
	if clean > 0 {
		fmt.Fprintf(out, "%d worktree(s) no longer used; `git mori prune` removes them\n", clean)
	}
}

func problemText(err error) string {
	switch {
	case errors.Is(err, mori.ErrDirty):
		return "uncommitted changes"
	case errors.Is(err, mori.ErrUnpushed):
		return "unpushed commits"
	}
	return err.Error()
}
