package cli

import (
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/leoomi/git-mori/mori"
)

// Shell completion. Completion must never print errors, so every helper
// returns nothing when the project can't be opened.

type completeFunc = func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective)

const noFiles = cobra.ShellCompDirectiveNoFileComp

func (a *app) project() *mori.Project {
	p, err := a.loadProject()
	if err != nil {
		return nil
	}
	return p
}

func (a *app) workspaceNames() []string {
	p := a.project()
	if p == nil {
		return nil
	}
	ws, _ := p.Workspaces()
	var out []string
	for _, w := range ws {
		out = append(out, w.Name)
	}
	return out
}

func (a *app) repoNames() []string {
	p := a.project()
	if p == nil {
		return nil
	}
	var out []string
	for _, r := range p.Repos() {
		out = append(out, r.Name)
	}
	return out
}

func (a *app) runtimeNames() []string {
	p := a.project()
	if p == nil {
		return nil
	}
	var out []string
	for _, r := range p.Runtimes() {
		out = append(out, r.Name)
	}
	return out
}

func (a *app) branchNames(cmd *cobra.Command, repo string) []string {
	p := a.project()
	if p == nil {
		return nil
	}
	b, _ := p.Branches(cmd.Context(), repo)
	return b
}

// positional completes each positional argument with its own source.
// A source receives the arguments given so far.
func positional(sources ...func(cmd *cobra.Command, args []string) []string) completeFunc {
	return func(cmd *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
		if len(args) >= len(sources) {
			return nil, noFiles
		}
		return sources[len(args)](cmd, args), noFiles
	}
}

func (a *app) wsSource() func(*cobra.Command, []string) []string {
	return func(*cobra.Command, []string) []string { return a.workspaceNames() }
}

func (a *app) repoSource() func(*cobra.Command, []string) []string {
	return func(*cobra.Command, []string) []string { return a.repoNames() }
}

func (a *app) runtimeSource(extra ...string) func(*cobra.Command, []string) []string {
	return func(*cobra.Command, []string) []string { return append(a.runtimeNames(), extra...) }
}

// branchSource completes branches of the repo given as positional arg i.
func (a *app) branchSource(i int) func(*cobra.Command, []string) []string {
	return func(cmd *cobra.Command, args []string) []string { return a.branchNames(cmd, args[i]) }
}

// completeRepoFlag completes --repo values: "repo=" first, then branches.
func (a *app) completeRepoFlag(cmd *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	repo, _, hasEq := strings.Cut(toComplete, "=")
	if !hasEq {
		var out []string
		for _, r := range a.repoNames() {
			out = append(out, r+"=")
		}
		return out, noFiles | cobra.ShellCompDirectiveNoSpace
	}
	var out []string
	for _, b := range a.branchNames(cmd, repo) {
		out = append(out, repo+"="+b)
	}
	return out, noFiles
}

func flagValues(values func() []string) completeFunc {
	return func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
		return values(), noFiles
	}
}

// registerCompletions wires completion functions into the command tree.
func (a *app) registerCompletions(root *cobra.Command) {
	find := func(path ...string) *cobra.Command {
		c, _, err := root.Find(path)
		if err != nil {
			panic("completion: no command " + strings.Join(path, " "))
		}
		return c
	}
	ws, repo, rt := a.wsSource(), a.repoSource(), a.runtimeSource()

	for _, name := range []string{"use", "status", "rm", "relink"} {
		find(name).ValidArgsFunction = positional(ws)
	}
	find("set").ValidArgsFunction = positional(ws, repo, a.branchSource(1))
	find("unset").ValidArgsFunction = positional(ws, repo)
	find("exclude").ValidArgsFunction = positional(ws, repo)
	find("include").ValidArgsFunction = positional(ws, repo, a.branchSource(1))
	find("runtime", "set").ValidArgsFunction = positional(ws, a.runtimeSource("-"))
	find("runtime", "rm").ValidArgsFunction = positional(rt)
	find("repo", "rm").ValidArgsFunction = positional(repo)
	find("exec").ValidArgsFunction = func(cmd *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
		// Cobra adds its own "--" while completing, so look at what was typed.
		typed := a.rawArgs
		if len(typed) > 0 {
			typed = typed[:len(typed)-1] // the word being completed
		}
		if slices.Contains(typed, "--") {
			return nil, cobra.ShellCompDirectiveDefault // the command itself: let the shell complete
		}
		if len(args) == 0 {
			return a.workspaceNames(), noFiles
		}
		return []string{"--"}, noFiles
	}

	newCmd := find("new")
	newCmd.ValidArgsFunction = cobra.NoFileCompletions
	newCmd.RegisterFlagCompletionFunc("parent", flagValues(a.workspaceNames))
	newCmd.RegisterFlagCompletionFunc("runtime", flagValues(a.runtimeNames))
	newCmd.RegisterFlagCompletionFunc("exclude", flagValues(a.repoNames))
	newCmd.RegisterFlagCompletionFunc("repo", a.completeRepoFlag)
	find("init").RegisterFlagCompletionFunc("link-mode", flagValues(func() []string {
		return []string{"auto", "symlink", "junction"}
	}))
}
