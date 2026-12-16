package mori

import (
	"context"
	"os"
	"sort"
)

// GitState is the git state of one worktree.
type GitState struct {
	Branch    string // checked-out branch (empty if detached)
	Upstream  string // e.g. origin/feature/x; empty if none
	Ahead     int    // commits ahead of upstream
	Behind    int    // commits behind upstream
	Changed   int    // staged, unstaged or conflicted entries
	Untracked int
	Unpushed  int // commits on no remote branch
}

// Dirty reports uncommitted or untracked changes.
func (g GitState) Dirty() bool { return g.Changed > 0 || g.Untracked > 0 }

// RepoStatus is one repo of a workspace with its worktree state.
type RepoStatus struct {
	ResolvedRepo
	Exists     bool     // the worktree folder exists
	SharedWith []string // other workspaces using the same worktree
	Git        GitState
	Err        error // reading git state failed
}

// WorkspaceStatus is a workspace with inheritance applied and the state of
// each of its worktrees.
type WorkspaceStatus struct {
	*Resolved
	Parent        string
	Repos         []RepoStatus
	RuntimeExists bool
	Current       bool
}

func (p *Project) gitState(ctx context.Context, path string) (GitState, error) {
	st, err := p.git.Status(ctx, path)
	if err != nil {
		return GitState{}, err
	}
	g := GitState{Branch: st.Branch, Upstream: st.Upstream, Ahead: st.Ahead, Behind: st.Behind,
		Changed: st.Changed, Untracked: st.Untracked}
	g.Unpushed, err = p.git.UnpushedCommits(ctx, path, p.Remote())
	return g, err
}

// Status reports a workspace's repos, where their branches come from, who
// else shares each worktree, and each worktree's git state.
func (p *Project) Status(ctx context.Context, name string) (WorkspaceStatus, error) {
	if _, err := p.Resolve(name); err != nil {
		return WorkspaceStatus{}, err
	}
	all, _ := p.ResolveAll() // other broken workspaces don't matter here
	var r *Resolved
	users := map[string][]string{}
	for _, x := range all {
		if x.Name == name {
			r = x
		}
		for _, rr := range x.Repos {
			users[rr.Repo+"\x00"+rr.Branch] = append(users[rr.Repo+"\x00"+rr.Branch], x.Name)
		}
	}
	if r == nil {
		_, err := p.Resolve(name)
		return WorkspaceStatus{}, err
	}
	st := WorkspaceStatus{Resolved: r}
	if len(r.Chain) > 1 {
		st.Parent = r.Chain[1]
	}
	if cur, ok := p.Current(); ok && cur == name {
		st.Current = true
	}
	if r.RuntimePath != "" {
		fi, err := os.Stat(r.RuntimePath)
		st.RuntimeExists = err == nil && fi.IsDir()
	}
	for _, rr := range r.Repos {
		rs := RepoStatus{ResolvedRepo: rr}
		for _, u := range users[rr.Repo+"\x00"+rr.Branch] {
			if u != name {
				rs.SharedWith = append(rs.SharedWith, u)
			}
		}
		if fi, err := os.Stat(rr.Worktree); err == nil && fi.IsDir() {
			rs.Exists = true
			rs.Git, rs.Err = p.gitState(ctx, rr.Worktree)
		}
		st.Repos = append(st.Repos, rs)
	}
	return st, nil
}

// TreeEntry is one workspace in the List tree.
type TreeEntry struct {
	Name        string
	Parent      string
	Depth       int // 0 for root workspaces
	Runtime     string
	RuntimeFrom string // empty or the workspace it's inherited from
	Own         map[string]string
	Current     bool
	Err         error // the workspace couldn't be resolved
}

// List returns all workspaces as a tree in depth-first order (children
// sorted by name under their parent). Workspaces whose parent is missing
// are listed as roots with Err set.
func (p *Project) List() ([]TreeEntry, error) {
	m, err := p.model()
	if err != nil {
		return nil, err
	}
	cur, _ := p.Current()
	children := map[string][]string{}
	var roots []string
	for name, w := range m.workspaces {
		if _, ok := m.workspaces[w.Parent]; w.Parent == "" || !ok {
			roots = append(roots, name)
		} else {
			children[w.Parent] = append(children[w.Parent], name)
		}
	}
	sort.Strings(roots)
	for k := range children {
		sort.Strings(children[k])
	}
	var out []TreeEntry
	seen := map[string]bool{}
	var walk func(name string, depth int)
	walk = func(name string, depth int) {
		if seen[name] {
			return
		}
		seen[name] = true
		w := m.workspaces[name]
		e := TreeEntry{Name: name, Parent: w.Parent, Depth: depth, Own: w.Repos, Current: name == cur}
		if r, err := m.resolve(name); err != nil {
			e.Err = err
		} else {
			e.Runtime = r.Runtime
			if r.RuntimeFrom != name {
				e.RuntimeFrom = r.RuntimeFrom
			}
		}
		out = append(out, e)
		for _, c := range children[name] {
			walk(c, depth+1)
		}
	}
	for _, r := range roots {
		walk(r, 0)
	}
	// Workspaces in a parent cycle are unreachable from any root.
	for _, name := range sortedKeys(m.workspaces) {
		walk(name, 0)
	}
	return out, nil
}
