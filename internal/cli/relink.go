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
	var all bool
	cmd := &cobra.Command{
		Use:   "relink [workspace]",
		Short: "Make a workspace's links match its configuration",
		Long: `Creates missing links, re-points wrong ones and removes stale ones.
Without arguments it relinks the workspace you are in; --all relinks every workspace.
It is safe to run any number of times.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := a.loadProject()
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if all {
				if len(args) > 0 {
					return errors.New("give a workspace or --all, not both")
				}
				results, err := p.RelinkAll(cmd.Context())
				for _, r := range results {
					printApply(out, r)
				}
				if err != nil && len(results) > 0 {
					return errReported
				}
				return err
			}
			name, err := a.workspaceArg(p, args)
			if err != nil {
				return err
			}
			res, err := p.Relink(cmd.Context(), name)
			printApply(out, res)
			if err != nil && res.Workspace != "" {
				return errReported
			}
			return err
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "relink every workspace")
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
