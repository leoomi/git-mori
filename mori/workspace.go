package mori

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/leoomi/git-mori/internal/config"
	"github.com/leoomi/git-mori/internal/fsx"
	"github.com/leoomi/git-mori/internal/names"
)

// ErrHasChildren means a workspace can't be removed while others inherit from it.
var ErrHasChildren = errors.New("workspace has child workspaces")

// WorkspaceSpec describes a workspace to create.
type WorkspaceSpec struct {
	Name    string
	Parent  string
	Runtime string
	Repos   map[string]string // repo -> branch
	Exclude []string
}

// ChangeOptions controls commands that change workspaces.
type ChangeOptions struct {
	Fetch bool // fetch the affected repos before creating worktrees
}

// OrphanedWorktree is a worktree that no workspace uses any more after a
// change. Nothing is deleted; Problem is set when it holds work that
// `prune` would refuse to delete (uncommitted changes or unpushed commits).
type OrphanedWorktree struct {
	Repo    string
	Branch  string
	Path    string
	Problem error
}

// ChangeResult reports what a workspace change did.
type ChangeResult struct {
	Synced   []SyncResult // the changed workspace first, then its descendants
	Orphaned []OrphanedWorktree
}

func (p *Project) manifestPath(name string) string {
	return filepath.Join(p.root, config.WorkspacesDir, name, config.ManifestFile)
}

// CreateWorkspace writes a new workspace manifest, creates the worktrees
// it needs and its links. Worktree failures are reported but the
// workspace is kept, so it can be fixed and relinked.
func (p *Project) CreateWorkspace(ctx context.Context, spec WorkspaceSpec, o ChangeOptions) (SyncResult, error) {
	if err := names.Validate(names.Workspace, spec.Name); err != nil {
		return SyncResult{}, err
	}
	m, err := p.model()
	if err != nil {
		return SyncResult{}, err
	}
	for existing := range m.workspaces {
		if strings.EqualFold(existing, spec.Name) {
			return SyncResult{}, fmt.Errorf("workspace %q: %w", existing, ErrExists)
		}
	}
	if _, err := os.Lstat(filepath.Join(p.root, config.WorkspacesDir, spec.Name)); err == nil {
		return SyncResult{}, fmt.Errorf("folder ws/%s already exists: %w", spec.Name, ErrExists)
	}
	w := Workspace{Name: spec.Name, Parent: spec.Parent, Runtime: spec.Runtime, Exclude: spec.Exclude, Repos: spec.Repos}
	_, before := m.problems()
	m.workspaces[w.Name] = w
	if _, after := m.problems(); newProblems(before, after) != nil {
		return SyncResult{}, newProblems(before, after)
	}
	if err := os.MkdirAll(filepath.Dir(p.manifestPath(w.Name)), 0o755); err != nil {
		return SyncResult{}, err
	}
	if err := config.SaveManifest(p.manifestPath(w.Name), manifestOf(w)); err != nil {
		return SyncResult{}, err
	}
	return p.Sync(ctx, w.Name, SyncOptions{Fetch: o.Fetch})
}

func manifestOf(w Workspace) *config.Manifest {
	m := &config.Manifest{Parent: w.Parent, Runtime: w.Runtime, Exclude: w.Exclude, Repos: w.Repos}
	if len(m.Repos) == 0 {
		m.Repos = nil
	}
	if len(m.Exclude) == 0 {
		m.Exclude = nil
	}
	return m
}

// change loads a workspace, lets edit modify it, validates the result for
// every workspace, saves it, then syncs it and its descendants and reports
// worktrees that became unused.
func (p *Project) change(ctx context.Context, name string, o ChangeOptions, edit func(m *model, w *Workspace) error) (ChangeResult, error) {
	m, err := p.model()
	if err != nil {
		return ChangeResult{}, err
	}
	w, ok := m.workspaces[name]
	if !ok {
		return ChangeResult{}, fmt.Errorf("workspace %q: %w", name, ErrNotFound)
	}
	before, beforeProbs := m.problems()
	w.Repos = cloneMap(w.Repos)
	w.Exclude = slices.Clone(w.Exclude)
	if err := edit(m, &w); err != nil {
		return ChangeResult{}, err
	}
	m.workspaces[name] = w
	after, afterProbs := m.problems()
	if err := newProblems(beforeProbs, afterProbs); err != nil {
		return ChangeResult{}, err
	}
	if err := config.SaveManifest(p.manifestPath(name), manifestOf(w)); err != nil {
		return ChangeResult{}, err
	}

	var res ChangeResult
	var errs []error
	for _, target := range append([]string{name}, m.descendants(name)...) {
		sr, err := p.Sync(ctx, target, SyncOptions{Fetch: o.Fetch && target == name})
		res.Synced = append(res.Synced, sr)
		if err != nil {
			errs = append(errs, err)
		}
	}
	res.Orphaned = p.newlyOrphaned(ctx, before, after)
	return res, errors.Join(errs...)
}

// descendants returns all workspaces that inherit from name, parents
// before children.
func (m *model) descendants(name string) []string {
	var out []string
	queue := []string{name}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		var kids []string
		for _, w := range m.workspaces {
			if w.Parent == cur {
				kids = append(kids, w.Name)
			}
		}
		sort.Strings(kids)
		out = append(out, kids...)
		queue = append(queue, kids...)
	}
	return out
}

// newlyOrphaned lists existing worktrees used before but not after.
func (p *Project) newlyOrphaned(ctx context.Context, before, after []*Resolved) []OrphanedWorktree {
	used := map[string]bool{}
	for _, r := range after {
		for _, rr := range r.Repos {
			used[rr.Repo+"\x00"+rr.Branch] = true
		}
	}
	seen := map[string]bool{}
	var out []OrphanedWorktree
	for _, r := range before {
		for _, rr := range r.Repos {
			k := rr.Repo + "\x00" + rr.Branch
			if used[k] || seen[k] {
				continue
			}
			seen[k] = true
			if _, err := os.Stat(rr.Worktree); err != nil {
				continue
			}
			out = append(out, OrphanedWorktree{
				Repo: rr.Repo, Branch: rr.Branch, Path: rr.Worktree,
				Problem: p.checkClean(ctx, rr.Worktree),
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Repo != out[j].Repo {
			return out[i].Repo < out[j].Repo
		}
		return out[i].Branch < out[j].Branch
	})
	return out
}

// SetBranch makes the workspace use branch for repo (and includes the repo
// if it was excluded at this level).
func (p *Project) SetBranch(ctx context.Context, ws, repo, branch string, o ChangeOptions) (ChangeResult, error) {
	if branch == "" {
		return ChangeResult{}, errors.New("branch must not be empty")
	}
	return p.change(ctx, ws, o, func(m *model, w *Workspace) error {
		if w.Repos == nil {
			w.Repos = map[string]string{}
		}
		w.Repos[repo] = branch
		w.Exclude = slices.DeleteFunc(w.Exclude, func(s string) bool { return s == repo })
		return nil
	})
}

// UnsetBranch removes the workspace's own branch for repo, so it inherits again.
func (p *Project) UnsetBranch(ctx context.Context, ws, repo string) (ChangeResult, error) {
	return p.change(ctx, ws, ChangeOptions{}, func(m *model, w *Workspace) error {
		if _, ok := w.Repos[repo]; !ok {
			return fmt.Errorf("workspace %q doesn't set a branch for %q: %w", ws, repo, ErrNotFound)
		}
		delete(w.Repos, repo)
		return nil
	})
}

// Exclude leaves repo out of the workspace (and its children, unless they
// set a branch for it). A branch the workspace set for repo is dropped.
func (p *Project) Exclude(ctx context.Context, ws, repo string) (ChangeResult, error) {
	return p.change(ctx, ws, ChangeOptions{}, func(m *model, w *Workspace) error {
		if !slices.Contains(m.repos, repo) {
			return fmt.Errorf("repo %q: %w", repo, ErrNotFound)
		}
		delete(w.Repos, repo)
		if !slices.Contains(w.Exclude, repo) {
			w.Exclude = append(w.Exclude, repo)
			sort.Strings(w.Exclude)
		}
		return nil
	})
}

// Include brings an excluded repo back. If the workspace excluded it
// itself, the exclusion is dropped and the repo inherits again. If an
// ancestor excludes it, the workspace needs its own branch: branch, or
// base_branch when empty.
func (p *Project) Include(ctx context.Context, ws, repo, branch string, o ChangeOptions) (ChangeResult, error) {
	return p.change(ctx, ws, o, func(m *model, w *Workspace) error {
		if !slices.Contains(m.repos, repo) {
			return fmt.Errorf("repo %q: %w", repo, ErrNotFound)
		}
		w.Exclude = slices.DeleteFunc(w.Exclude, func(s string) bool { return s == repo })
		if branch != "" {
			if w.Repos == nil {
				w.Repos = map[string]string{}
			}
			w.Repos[repo] = branch
			return nil
		}
		m.workspaces[w.Name] = *w
		r, err := m.resolve(w.Name)
		if err != nil {
			return err
		}
		if _, ok := r.Repo(repo); !ok {
			if w.Repos == nil {
				w.Repos = map[string]string{}
			}
			w.Repos[repo] = m.baseBranch
		}
		return nil
	})
}

// SetRuntime sets the workspace's runtime; an empty name means inherit.
func (p *Project) SetRuntime(ctx context.Context, ws, runtime string) (ChangeResult, error) {
	return p.change(ctx, ws, ChangeOptions{}, func(m *model, w *Workspace) error {
		w.Runtime = runtime
		return nil
	})
}

// Use points the project's `current` link at the workspace folder.
func (p *Project) Use(name string) error {
	if _, err := p.Workspace(name); err != nil {
		return err
	}
	typ, _, err := p.ActiveLinkType()
	if err != nil {
		return err
	}
	link := filepath.Join(p.root, config.CurrentLink)
	target := filepath.Join(config.WorkspacesDir, name)
	if typ == LinkJunction {
		target = filepath.Join(p.root, target)
	}
	return fsx.Replace(link, target, typ.kind())
}

// Current returns the workspace the `current` link points at.
func (p *Project) Current() (string, bool) {
	link := filepath.Join(p.root, config.CurrentLink)
	target, err := fsx.Target(link)
	if err != nil {
		return "", false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(p.root, target)
	}
	return p.WorkspaceAt(filepath.Join(target, config.ManifestFile))
}

func cloneMap(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
