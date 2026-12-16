package mori

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/leoomi/git-mori/internal/config"
	"github.com/leoomi/git-mori/internal/names"
)

var (
	// ErrCycle means a workspace is its own ancestor.
	ErrCycle = errors.New("workspace parent cycle")
	// ErrInvalidWorkspace means a manifest refers to unknown repos or runtimes,
	// or contradicts itself.
	ErrInvalidWorkspace = errors.New("invalid workspace")
	// ErrBranchCaseClash means two branches of one repo differ only in case,
	// which can't coexist on Windows or macOS file systems.
	ErrBranchCaseClash = errors.New("branch names differ only in case")
)

// Source says where a repo's branch came from.
type Source string

const (
	SourceOwn      Source = "own"      // set by the workspace itself
	SourceAncestor Source = "ancestor" // set by a parent, grandparent, …
	SourceBase     Source = "base"     // nobody set it: base_branch
)

// ResolvedRepo is one repo of a resolved workspace.
type ResolvedRepo struct {
	Repo     string
	Branch   string
	Source   Source
	From     string // workspace that set the branch (empty for base)
	Worktree string // absolute path of the worktree in .worktrees/
}

// Resolved is a workspace with inheritance applied.
type Resolved struct {
	Name        string
	Chain       []string // the workspace, then its parent, … up to the root
	Repos       []ResolvedRepo
	Excluded    []string // repos left out, sorted
	ExcludedBy  map[string]string
	Runtime     string // runtime name; empty = none
	RuntimeFrom string // workspace that set it
	RuntimePath string // absolute runtime directory
}

// Repo returns the resolved entry for repo, if it isn't excluded.
func (r *Resolved) Repo(name string) (ResolvedRepo, bool) {
	for _, rr := range r.Repos {
		if rr.Repo == name {
			return rr, true
		}
	}
	return ResolvedRepo{}, false
}

// model is the pure input to resolution: no disk or git access.
type model struct {
	root       string
	baseBranch string
	repos      []string          // sorted registered repo names
	runtimes   map[string]string // name -> configured path
	workspaces map[string]Workspace
}

func (p *Project) model() (*model, error) {
	ws, err := p.Workspaces()
	if err != nil {
		return nil, err
	}
	m := &model{
		root:       p.root,
		baseBranch: p.cfg.Project.BaseBranch,
		runtimes:   map[string]string{},
		workspaces: map[string]Workspace{},
	}
	for name := range p.cfg.Repos {
		m.repos = append(m.repos, name)
	}
	sort.Strings(m.repos)
	for name, rt := range p.cfg.Runtimes {
		m.runtimes[name] = rt.Path
	}
	for _, w := range ws {
		m.workspaces[w.Name] = w
	}
	return m, nil
}

// worktreePath is where the single worktree of (repo, branch) lives.
func worktreePath(root, repo, branch string) string {
	return filepath.Join(root, config.WorktreesDir, repo, names.EncodeBranch(branch))
}

// runtimePath makes a configured runtime path absolute (relative paths
// are relative to the project root).
func runtimePath(root, configured string) string {
	if filepath.IsAbs(configured) || strings.HasPrefix(configured, `\\`) {
		return filepath.Clean(configured)
	}
	return filepath.Join(root, configured)
}

// validateWorkspace checks one manifest against the registered names.
func (m *model) validateWorkspace(w Workspace) error {
	var probs []string
	if err := names.Validate(names.Workspace, w.Name); err != nil {
		probs = append(probs, err.Error())
	}
	if w.Parent != "" {
		if _, ok := m.workspaces[w.Parent]; !ok {
			probs = append(probs, fmt.Sprintf("parent %q does not exist", w.Parent))
		}
	}
	if w.Runtime != "" {
		if _, ok := m.runtimes[w.Runtime]; !ok {
			probs = append(probs, fmt.Sprintf("runtime %q is not registered", w.Runtime))
		}
	}
	for _, repo := range sortedKeys(w.Repos) {
		if !slices.Contains(m.repos, repo) {
			probs = append(probs, fmt.Sprintf("repo %q is not registered", repo))
		}
	}
	for _, repo := range w.Exclude {
		if !slices.Contains(m.repos, repo) {
			probs = append(probs, fmt.Sprintf("excluded repo %q is not registered", repo))
		}
		if _, ok := w.Repos[repo]; ok {
			probs = append(probs, fmt.Sprintf("repo %q is both excluded and given a branch", repo))
		}
	}
	if len(probs) > 0 {
		return fmt.Errorf("workspace %q: %w: %s", w.Name, ErrInvalidWorkspace, strings.Join(probs, "; "))
	}
	return nil
}

// chain returns name, its parent, … up to the root workspace.
func (m *model) chain(name string) ([]Workspace, error) {
	var out []Workspace
	seen := map[string]bool{}
	for cur := name; cur != ""; {
		if seen[cur] {
			return nil, fmt.Errorf("workspace %q: %w through %q", name, ErrCycle, cur)
		}
		seen[cur] = true
		w, ok := m.workspaces[cur]
		if !ok {
			return nil, fmt.Errorf("workspace %q: %w", cur, ErrNotFound)
		}
		if err := m.validateWorkspace(w); err != nil {
			return nil, err
		}
		out = append(out, w)
		cur = w.Parent
	}
	return out, nil
}

// resolve applies inheritance. For each registered repo the nearest
// workspace in the chain that mentions it decides: a branch includes it,
// an exclude leaves it out. If nobody mentions it, it uses base_branch.
// The runtime comes from the nearest workspace that sets one.
func (m *model) resolve(name string) (*Resolved, error) {
	chain, err := m.chain(name)
	if err != nil {
		return nil, err
	}
	res := &Resolved{Name: name, ExcludedBy: map[string]string{}}
	for _, w := range chain {
		res.Chain = append(res.Chain, w.Name)
	}
	for _, repo := range m.repos {
		rr := ResolvedRepo{Repo: repo, Branch: m.baseBranch, Source: SourceBase}
		excluded := false
	walk:
		for i, w := range chain {
			if b, ok := w.Repos[repo]; ok {
				rr.Branch, rr.From, rr.Source = b, w.Name, SourceAncestor
				if i == 0 {
					rr.Source = SourceOwn
				}
				break walk
			}
			if slices.Contains(w.Exclude, repo) {
				excluded = true
				res.ExcludedBy[repo] = w.Name
				break walk
			}
		}
		if excluded {
			res.Excluded = append(res.Excluded, repo)
			continue
		}
		rr.Worktree = worktreePath(m.root, repo, rr.Branch)
		res.Repos = append(res.Repos, rr)
	}
	for _, w := range chain {
		if w.Runtime != "" {
			res.Runtime, res.RuntimeFrom = w.Runtime, w.Name
			res.RuntimePath = runtimePath(m.root, m.runtimes[w.Runtime])
			break
		}
	}
	return res, nil
}

// problems resolves every workspace it can. Workspaces that can't be
// resolved, and pairs of branches that differ only in case, are returned
// as problems keyed by workspace name (or "case:<repo>:<a>:<b>").
func (m *model) problems() ([]*Resolved, map[string]error) {
	var out []*Resolved
	probs := map[string]error{}
	for _, name := range sortedKeys(m.workspaces) {
		r, err := m.resolve(name)
		if err != nil {
			probs[name] = err
			continue
		}
		out = append(out, r)
	}
	for k, err := range caseClashes(out) {
		probs[k] = err
	}
	return out, probs
}

// resolveAll is the strict form of problems: any problem is an error.
func (m *model) resolveAll() ([]*Resolved, error) {
	out, probs := m.problems()
	if err := joinProblems(probs); err != nil {
		return nil, err
	}
	return out, nil
}

// newProblems returns the problems in after that weren't in before, so a
// change is only refused for problems it introduces.
func newProblems(before, after map[string]error) error {
	fresh := map[string]error{}
	for k, err := range after {
		if _, ok := before[k]; !ok {
			fresh[k] = err
		}
	}
	return joinProblems(fresh)
}

func joinProblems(probs map[string]error) error {
	var errs []error
	for _, k := range sortedKeys(probs) {
		errs = append(errs, probs[k])
	}
	return errors.Join(errs...)
}

func caseClashes(all []*Resolved) map[string]error {
	byRepo := map[string]map[string]bool{} // repo -> set of branches
	for _, r := range all {
		for _, rr := range r.Repos {
			if byRepo[rr.Repo] == nil {
				byRepo[rr.Repo] = map[string]bool{}
			}
			byRepo[rr.Repo][rr.Branch] = true
		}
	}
	out := map[string]error{}
	for _, repo := range sortedKeys(byRepo) {
		branches := sortedKeys(byRepo[repo])
		for i := range branches {
			for j := i + 1; j < len(branches); j++ {
				if names.CaseClash(branches[i], branches[j]) {
					out["case:"+repo+":"+branches[i]+":"+branches[j]] =
						fmt.Errorf("repo %q: %q and %q: %w", repo, branches[i], branches[j], ErrBranchCaseClash)
				}
			}
		}
	}
	return out
}

// Resolve applies inheritance to one workspace.
func (p *Project) Resolve(name string) (*Resolved, error) {
	m, err := p.model()
	if err != nil {
		return nil, err
	}
	return m.resolve(name)
}

// ResolveAll applies inheritance to every workspace. It returns every
// workspace that resolves, plus an error joining all problems (workspaces
// that can't be resolved, branch case clashes), so one broken workspace
// doesn't hide the others.
func (p *Project) ResolveAll() ([]*Resolved, error) {
	m, err := p.model()
	if err != nil {
		return nil, err
	}
	out, probs := m.problems()
	return out, joinProblems(probs)
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
