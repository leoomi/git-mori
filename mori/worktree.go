package mori

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/leoomi/git-mori/internal/fsx"
	"github.com/leoomi/git-mori/internal/git"
	"github.com/leoomi/git-mori/internal/names"
)

var (
	// ErrNoStartPoint means a new branch has nothing to start from.
	ErrNoStartPoint = errors.New("no start point for new branch")
	// ErrBranchCheckedOut means git already has the branch checked out in a
	// worktree git-mori doesn't manage.
	ErrBranchCheckedOut = errors.New("branch is already checked out elsewhere")
	// ErrNotCloned means a registered repo has no bare clone.
	ErrNotCloned = errors.New("repo is not cloned")
)

// WorktreeHow says how EnsureWorktree got a worktree.
type WorktreeHow string

const (
	HowExisting      WorktreeHow = "existing"       // worktree was already there
	HowLocalBranch   WorktreeHow = "local-branch"   // checked out an existing local branch
	HowTrackedRemote WorktreeHow = "tracked-remote" // new local branch tracking <remote>/<branch>
	HowCreated       WorktreeHow = "created"        // new local-only branch from StartPoint
)

// WorktreeResult reports one EnsureWorktree call.
type WorktreeResult struct {
	Repo       string
	Branch     string
	Path       string
	How        WorktreeHow
	StartPoint string // for HowCreated: the ref the branch started from
	Err        error
}

// Created reports whether a new worktree was made.
func (r WorktreeResult) Created() bool { return r.How != HowExisting && r.Err == nil }

type gitVersionState struct {
	once sync.Once
	v    git.Version
	err  error
}

func (p *Project) gitVersion(ctx context.Context) (git.Version, error) {
	s := &p.version
	s.once.Do(func() { s.v, s.err = p.git.Version(ctx) })
	return s.v, s.err
}

// Fetch fetches the given repos (all registered repos if none are given).
func (p *Project) Fetch(ctx context.Context, repos ...string) error {
	if len(repos) == 0 {
		for _, r := range p.Repos() {
			repos = append(repos, r.Name)
		}
	}
	var errs []error
	for _, repo := range repos {
		if err := p.git.Fetch(ctx, p.bareDir(repo), p.Remote()); err != nil {
			errs = append(errs, fmt.Errorf("fetching %s: %w", repo, err))
		}
	}
	return errors.Join(errs...)
}

// EnsureWorktree makes sure the single worktree for (repo, branch) exists
// in .worktrees/ and returns how it got there. For a new worktree:
//
//  1. a local branch exists: check it out;
//  2. <remote>/<branch> exists: create the local branch tracking it;
//  3. otherwise create a local-only branch from startBranch, or from
//     base_branch if startBranch is empty (remote version preferred,
//     local if it was never pushed). If that doesn't exist: ErrNoStartPoint.
//
// It doesn't fetch; call Fetch first for up-to-date remote branches.
func (p *Project) EnsureWorktree(ctx context.Context, repo, branch, startBranch string) (WorktreeResult, error) {
	res := WorktreeResult{Repo: repo, Branch: branch, Path: worktreePath(p.root, repo, branch)}
	if _, ok := p.cfg.Repos[repo]; !ok {
		return res, fmt.Errorf("repo %q: %w", repo, ErrNotFound)
	}
	bare := p.bareDir(repo)
	if _, err := os.Stat(bare); err != nil {
		return res, fmt.Errorf("repo %q: %w (git mori repo add)", repo, ErrNotCloned)
	}
	list, err := p.git.ListWorktrees(ctx, bare)
	if err != nil {
		return res, err
	}

	for _, wt := range list {
		if wt.Bare || wt.Prunable {
			continue
		}
		if samePlace(wt.Path, res.Path) {
			// On case-insensitive file systems Feature/x and feature/x share a folder.
			if wt.Branch != "" && names.CaseClash(wt.Branch, branch) {
				return res, fmt.Errorf("repo %q: %q and %q: %w", repo, wt.Branch, branch, ErrBranchCaseClash)
			}
			if wt.Branch != branch {
				return res, fmt.Errorf("%s: worktree is on %q, expected %q (switch it back or remove it)", res.Path, wt.Branch, branch)
			}
			res.How = HowExisting
			return res, nil
		}
		if wt.Branch == branch {
			return res, fmt.Errorf("%s in %s is checked out at %s: %w", branch, repo, wt.Path, ErrBranchCheckedOut)
		}
		if wt.Branch != "" && names.CaseClash(wt.Branch, branch) {
			return res, fmt.Errorf("repo %q: %q and %q: %w", repo, wt.Branch, branch, ErrBranchCaseClash)
		}
	}
	if _, err := os.Lstat(res.Path); err == nil {
		return res, fmt.Errorf("%s exists but is not a worktree of %s (move it away and retry)", res.Path, repo)
	}

	opts := git.AddOptions{Branch: branch}
	remote := p.Remote()
	local, err := p.git.LocalBranchExists(ctx, bare, branch)
	if err != nil {
		return res, err
	}
	switch {
	case local:
		res.How = HowLocalBranch
	default:
		onRemote, err := p.git.RemoteBranchExists(ctx, bare, remote, branch)
		if err != nil {
			return res, err
		}
		if onRemote {
			res.How = HowTrackedRemote
			opts.NewBranch, opts.Track, opts.StartPoint = true, true, remote+"/"+branch
			break
		}
		from := startBranch
		if from == "" {
			from = p.BaseBranch()
		}
		start, err := p.startPoint(ctx, bare, from)
		if err != nil {
			return res, fmt.Errorf("creating %s in %s: %w", branch, repo, err)
		}
		res.How, res.StartPoint = HowCreated, start
		opts.NewBranch, opts.NoTrack, opts.StartPoint = true, true, start
	}

	if v, err := p.gitVersion(ctx); err == nil && v.SupportsRelativePaths() {
		opts.RelativePaths = true
	}
	if err := os.MkdirAll(filepath.Dir(res.Path), 0o755); err != nil {
		return res, err
	}
	if err := p.git.AddWorktree(ctx, bare, res.Path, opts); err != nil {
		return res, err
	}
	return res, nil
}

// startPoint returns <remote>/<branch> if it exists, else the local branch.
func (p *Project) startPoint(ctx context.Context, bare, branch string) (string, error) {
	remoteRef := p.Remote() + "/" + branch
	if ok, err := p.git.RemoteBranchExists(ctx, bare, p.Remote(), branch); err != nil {
		return "", err
	} else if ok {
		return remoteRef, nil
	}
	if ok, err := p.git.LocalBranchExists(ctx, bare, branch); err != nil {
		return "", err
	} else if ok {
		return branch, nil
	}
	return "", fmt.Errorf("%w: neither %s nor %s exists", ErrNoStartPoint, remoteRef, branch)
}

// SyncOptions controls Sync.
type SyncOptions struct {
	Fetch bool // fetch the workspace's repos first
}

// SyncResult reports what Sync did.
type SyncResult struct {
	Worktrees []WorktreeResult
	Links     ApplyResult
}

// Sync makes a workspace complete: every repo it resolves to gets its
// worktree (new branches start from the branch the parent workspace uses
// for that repo, else base_branch), then the links are applied. Failures
// for one repo don't stop the others; all errors are returned joined.
func (p *Project) Sync(ctx context.Context, name string, o SyncOptions) (SyncResult, error) {
	m, err := p.model()
	if err != nil {
		return SyncResult{}, err
	}
	all, probs := m.problems()
	if err, ok := probs[name]; ok {
		return SyncResult{}, err
	}
	var r *Resolved
	for _, x := range all {
		if x.Name == name {
			r = x
		}
	}
	if r == nil {
		if _, err := m.resolve(name); err != nil {
			return SyncResult{}, err
		}
		return SyncResult{}, fmt.Errorf("workspace %q: %w", name, ErrNotFound)
	}
	var parent *Resolved
	if len(r.Chain) > 1 {
		for _, x := range all {
			if x.Name == r.Chain[1] {
				parent = x
			}
		}
	}

	var errs []error
	if o.Fetch {
		var repos []string
		for _, rr := range r.Repos {
			repos = append(repos, rr.Repo)
		}
		if err := p.Fetch(ctx, repos...); err != nil {
			errs = append(errs, err)
		}
	}
	var out SyncResult
	for _, rr := range r.Repos {
		start := ""
		if parent != nil {
			if pr, ok := parent.Repo(rr.Repo); ok && pr.Branch != rr.Branch {
				start = pr.Branch
			}
		}
		wr, err := p.EnsureWorktree(ctx, rr.Repo, rr.Branch, start)
		if err != nil {
			wr.Err = err
			errs = append(errs, err)
		}
		out.Worktrees = append(out.Worktrees, wr)
	}
	links, err := p.Apply(ctx, planLinks(p.root, r))
	out.Links = links
	if err != nil {
		errs = append(errs, err)
	}
	return out, errors.Join(errs...)
}

// WorktreeInfo describes one worktree of a registered repo.
type WorktreeInfo struct {
	Repo     string
	Branch   string // empty if detached
	Path     string
	UsedBy   []string // workspaces that resolve to it, sorted
	Orphan   bool     // in .worktrees/ but no workspace uses it
	Base     bool     // on base_branch (never pruned automatically)
	External bool     // outside .worktrees/ (not managed by git-mori)
	Prunable bool     // git says the folder is gone
}

// Worktrees lists every worktree of every cloned repo with the workspaces
// that use it.
func (p *Project) Worktrees(ctx context.Context) ([]WorktreeInfo, error) {
	all, err := p.ResolveAll()
	if all == nil && err != nil {
		return nil, err
	}
	type key struct{ repo, branch string }
	users := map[key][]string{}
	for _, r := range all {
		for _, rr := range r.Repos {
			k := key{rr.Repo, rr.Branch}
			users[k] = append(users[k], r.Name)
		}
	}
	var out []WorktreeInfo
	for _, repo := range p.Repos() {
		bare := p.bareDir(repo.Name)
		if _, err := os.Stat(bare); err != nil {
			continue
		}
		list, err := p.git.ListWorktrees(ctx, bare)
		if err != nil {
			return nil, err
		}
		for _, wt := range list {
			if wt.Bare {
				continue
			}
			info := WorktreeInfo{
				Repo: repo.Name, Branch: wt.Branch, Path: wt.Path, Prunable: wt.Prunable,
				Base: wt.Branch == p.BaseBranch(),
			}
			managed := wt.Branch != "" && samePlace(wt.Path, worktreePath(p.root, repo.Name, wt.Branch))
			info.External = !managed
			if managed {
				info.UsedBy = users[key{repo.Name, wt.Branch}]
				info.Orphan = len(info.UsedBy) == 0
			}
			out = append(out, info)
		}
	}
	return out, nil
}

// samePlace reports whether two paths name the same folder, also when one
// of them goes through a symlink or (on Windows) uses a short 8.3 name.
func samePlace(a, b string) bool {
	if fsx.SamePath(a, b) {
		return true
	}
	fa, err1 := os.Stat(a)
	fb, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(fa, fb)
}
