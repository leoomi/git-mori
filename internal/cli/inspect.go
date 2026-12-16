package cli

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/leoomi/git-mori/mori"
)

// workspaceArgOrCurrent is workspaceArg falling back to the current link.
func (a *app) workspaceArgOrCurrent(p *mori.Project, args []string) (string, error) {
	name, err := a.workspaceArg(p, args)
	if err == nil {
		return name, nil
	}
	if cur, ok := p.Current(); ok {
		return cur, nil
	}
	return "", fmt.Errorf("%w (or set one with git mori use)", err)
}

func (a *app) newStatusCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "status [workspace]",
		Short: "Show a workspace's repos, branches and worktree state",
		Long: `Shows each repo's branch, where it comes from (own, a parent, or the base
branch), which other workspaces share its worktree, and its git state.
Without an argument: the workspace you're in, else the current one.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := a.loadProject()
			if err != nil {
				return err
			}
			name, err := a.workspaceArgOrCurrent(p, args)
			if err != nil {
				return err
			}
			st, err := p.Status(cmd.Context(), name)
			if err != nil {
				return err
			}
			printStatus(cmd.OutOrStdout(), st)
			return nil
		},
	}
}

func printStatus(w io.Writer, st mori.WorkspaceStatus) {
	header := "Workspace " + st.Name
	if st.Current {
		header += " (current)"
	}
	if st.Parent != "" {
		header += ", parent " + st.Parent
	}
	fmt.Fprintln(w, header)
	switch {
	case st.Runtime == "":
		fmt.Fprintln(w, "Runtime: none")
	default:
		rt := fmt.Sprintf("Runtime: %s -> %s", st.Runtime, st.RuntimePath)
		if st.RuntimeFrom != st.Name {
			rt += " (from " + st.RuntimeFrom + ")"
		}
		if !st.RuntimeExists {
			rt += " (missing)"
		}
		fmt.Fprintln(w, rt)
	}
	fmt.Fprintln(w)
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "REPO\tBRANCH\tFROM\tSTATE\tSHARED WITH")
	for _, r := range st.Repos {
		from := string(r.Source)
		if r.Source == mori.SourceAncestor {
			from = r.From
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", r.Repo, r.Branch, from, repoState(r), strings.Join(r.SharedWith, ", "))
	}
	tw.Flush()
	if len(st.Excluded) > 0 {
		var parts []string
		for _, repo := range st.Excluded {
			by := st.ExcludedBy[repo]
			if by == st.Name {
				parts = append(parts, repo)
			} else {
				parts = append(parts, repo+" (by "+by+")")
			}
		}
		fmt.Fprintf(w, "\nExcluded: %s\n", strings.Join(parts, ", "))
	}
}

func repoState(r mori.RepoStatus) string {
	switch {
	case !r.Exists:
		return "no worktree (git mori relink)"
	case r.Err != nil:
		return "error: " + r.Err.Error()
	}
	g := r.Git
	var parts []string
	if g.Changed > 0 {
		parts = append(parts, fmt.Sprintf("%d changed", g.Changed))
	}
	if g.Untracked > 0 {
		parts = append(parts, fmt.Sprintf("%d untracked", g.Untracked))
	}
	if g.Upstream == "" {
		if g.Unpushed > 0 {
			parts = append(parts, fmt.Sprintf("local only, %d unpushed", g.Unpushed))
		} else {
			parts = append(parts, "local only")
		}
	} else {
		if g.Ahead > 0 {
			parts = append(parts, fmt.Sprintf("ahead %d", g.Ahead))
		}
		if g.Behind > 0 {
			parts = append(parts, fmt.Sprintf("behind %d", g.Behind))
		}
	}
	if g.Branch != r.Branch {
		parts = append(parts, "checked out: "+orDetached(g.Branch))
	}
	if len(parts) == 0 {
		return "clean"
	}
	return strings.Join(parts, ", ")
}

func orDetached(b string) string {
	if b == "" {
		return "(detached)"
	}
	return b
}

func (a *app) newLsCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "ls",
		Short: "List workspaces as a tree",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := a.loadProject()
			if err != nil {
				return err
			}
			list, err := p.List()
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if len(list) == 0 {
				fmt.Fprintln(out, "No workspaces yet. Create one with: git mori new <name> --repo <repo>=<branch>")
				return nil
			}
			tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "  WORKSPACE\tRUNTIME\tOWN BRANCHES")
			for _, e := range list {
				mark := " "
				if e.Current {
					mark = "*"
				}
				name := strings.Repeat("  ", e.Depth) + e.Name
				rt := e.Runtime
				if rt != "" && e.RuntimeFrom != "" {
					rt += " (inherited)"
				}
				own := ownBranches(e.Own)
				if e.Err != nil {
					own = "error: " + e.Err.Error()
				}
				fmt.Fprintf(tw, "%s %s\t%s\t%s\n", mark, name, rt, own)
			}
			return tw.Flush()
		},
	}
}

func ownBranches(m map[string]string) string {
	var parts []string
	for _, k := range sortedKeys(m) {
		parts = append(parts, k+"="+m[k])
	}
	return strings.Join(parts, " ")
}

func (a *app) newWorktreesCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "worktrees",
		Short: "List every worktree and the workspaces using it",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := a.loadProject()
			if err != nil {
				return err
			}
			list, err := p.Worktrees(cmd.Context())
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if len(list) == 0 {
				fmt.Fprintln(out, "No worktrees yet.")
				return nil
			}
			tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "REPO\tBRANCH\tUSED BY\tNOTE")
			orphans := 0
			for _, wt := range list {
				var notes []string
				switch {
				case wt.External:
					notes = append(notes, "not managed by git-mori: "+wt.Path)
				case wt.Orphan:
					notes = append(notes, "unused")
					orphans++
				}
				if wt.Base {
					notes = append(notes, "base")
				}
				if wt.Prunable {
					notes = append(notes, "folder missing")
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", wt.Repo, orDetached(wt.Branch), strings.Join(wt.UsedBy, ", "), strings.Join(notes, ", "))
			}
			tw.Flush()
			if orphans > 0 {
				fmt.Fprintf(out, "\n%d unused worktree(s); `git mori prune` removes those without local work.\n", orphans)
			}
			return nil
		},
	}
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
