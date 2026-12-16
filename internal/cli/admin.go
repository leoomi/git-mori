package cli

import (
	"fmt"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/leoomi/git-mori/mori"
)

func (a *app) newInitCommand() *cobra.Command {
	var o mori.InitOptions
	var mode string
	cmd := &cobra.Command{
		Use:   "init [dir]",
		Short: "Create a git-mori project in dir (default: current directory)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir := "."
			if len(args) > 0 {
				dir = args[0]
			}
			o.LinkMode = mori.LinkMode(mode)
			p, err := mori.Init(dir, o)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "Created git-mori project in %s (base branch %s)\n", p.Root(), p.BaseBranch())
			typ, reason, err := p.ActiveLinkType()
			if err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: %v\n", err)
			} else {
				fmt.Fprintf(out, "Links: %s (%s)\n", typ, reason)
			}
			fmt.Fprintln(out, "Next: git mori repo add <name> <url>")
			return nil
		},
	}
	cmd.Flags().StringVar(&o.BaseBranch, "base-branch", "", "branch repos fall back to, e.g. develop or master (required)")
	cmd.Flags().StringVar(&o.Remote, "remote", "", "remote name (default origin)")
	cmd.Flags().StringVar(&mode, "link-mode", "", "auto, symlink or junction (default auto)")
	cmd.MarkFlagRequired("base-branch")
	return cmd
}

func (a *app) newRepoCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "repo",
		Short: "Add, list and remove repositories",
	}

	add := &cobra.Command{
		Use:   "add <name> <url>",
		Short: "Register a repository and make a bare clone of it",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := a.loadProject()
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Cloning %s...\n", args[1])
			res, err := p.AddRepo(cmd.Context(), args[0], args[1])
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Added repo %s\n", res.Repo.Name)
			if !res.BaseBranchFound {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s/%s does not exist in %s; workspaces that fall back to the base branch can't check it out\n",
					p.Remote(), p.BaseBranch(), res.Repo.Name)
			}
			return nil
		},
	}

	ls := &cobra.Command{
		Use:   "ls",
		Short: "List repositories",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := a.loadProject()
			if err != nil {
				return err
			}
			infos, err := p.RepoInfos(cmd.Context())
			if err != nil {
				return err
			}
			if len(infos) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No repos yet. Add one with: git mori repo add <name> <url>")
				return nil
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "NAME\tWORKTREES\tURL")
			for _, r := range infos {
				wt := fmt.Sprint(r.Worktrees)
				if !r.Cloned {
					wt = "not cloned"
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\n", r.Name, wt, r.URL)
			}
			return tw.Flush()
		},
	}

	var force bool
	rm := &cobra.Command{
		Use:   "rm <name>",
		Short: "Unregister a repository and delete its clone and worktrees",
		Long: `Deletes the repo's bare clone, all its worktrees and the links to them.
Refused while a workspace sets a branch for it or excludes it, and while any
of its worktrees has uncommitted changes or unpushed commits (--force discards them).`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := a.loadProject()
			if err != nil {
				return err
			}
			if err := p.RemoveRepo(cmd.Context(), args[0], mori.RemoveRepoOptions{Force: force}); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Removed repo %s\n", args[0])
			return nil
		},
	}
	rm.Flags().BoolVar(&force, "force", false, "delete worktrees even with uncommitted or unpushed work")

	cmd.AddCommand(add, ls, rm)
	return cmd
}

func (a *app) newRuntimeCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "runtime",
		Short: "Add, list and remove runtime directories",
	}

	add := &cobra.Command{
		Use:   "add <name> <path>",
		Short: "Register a runtime directory",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := a.loadProject()
			if err != nil {
				return err
			}
			// Relative paths are taken from where the command runs, like any CLI argument.
			path, err := filepath.Abs(args[1])
			if err != nil {
				return err
			}
			exists, err := p.AddRuntime(args[0], path)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Added runtime %s -> %s\n", args[0], path)
			if !exists {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s does not exist (yet)\n", path)
			}
			return nil
		},
	}

	ls := &cobra.Command{
		Use:   "ls",
		Short: "List runtimes",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := a.loadProject()
			if err != nil {
				return err
			}
			infos, err := p.RuntimeInfos()
			if err != nil {
				return err
			}
			if len(infos) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No runtimes yet. Add one with: git mori runtime add <name> <path>")
				return nil
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "NAME\tPATH\tSET BY")
			for _, r := range infos {
				path := r.AbsPath
				if !r.Exists {
					path += " (missing)"
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\n", r.Name, path, strings.Join(r.SetBy, ", "))
			}
			return tw.Flush()
		},
	}

	rm := &cobra.Command{
		Use:   "rm <name>",
		Short: "Unregister a runtime (the directory itself is not touched)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := a.loadProject()
			if err != nil {
				return err
			}
			if err := p.RemoveRuntime(args[0]); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Removed runtime %s\n", args[0])
			return nil
		},
	}

	cmd.AddCommand(add, ls, rm, a.newRuntimeSetCommand())
	return cmd
}
