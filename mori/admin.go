package mori

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/leoomi/git-mori/internal/config"
	"github.com/leoomi/git-mori/internal/fsx"
	"github.com/leoomi/git-mori/internal/git"
	"github.com/leoomi/git-mori/internal/names"
)

var (
	// ErrExists means a project, repo, runtime or workspace already exists.
	ErrExists = errors.New("already exists")
	// ErrInUse means something still refers to the item being removed.
	ErrInUse = errors.New("still in use")
	// ErrDirty means a worktree has uncommitted or untracked changes.
	ErrDirty = errors.New("uncommitted changes")
	// ErrUnpushed means a worktree has commits that are on no remote branch.
	ErrUnpushed = errors.New("unpushed commits")
	// ErrRuntimeInUse means a workspace still uses the runtime.
	ErrRuntimeInUse = fmt.Errorf("runtime %w", ErrInUse)
)

// InitOptions configures a new project.
type InitOptions struct {
	BaseBranch string   // required
	Remote     string   // default "origin"
	LinkMode   LinkMode // default auto
}

// Init creates a project in dir: mori.toml plus the .repos, .worktrees and
// ws folders. It refuses to overwrite an existing mori.toml.
func Init(dir string, o InitOptions) (*Project, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(abs, config.ProjectFile)
	if _, err := os.Stat(path); err == nil {
		return nil, fmt.Errorf("%s: project %w", path, ErrExists)
	}
	cfg := &config.Project{
		Project: config.ProjectSection{BaseBranch: o.BaseBranch, Remote: o.Remote},
		Links:   config.LinksSection{Mode: o.LinkMode},
	}
	for _, d := range []string{"", config.ReposDir, config.WorktreesDir, config.WorkspacesDir} {
		if err := os.MkdirAll(filepath.Join(abs, d), 0o755); err != nil {
			return nil, err
		}
	}
	if err := config.SaveProject(path, cfg); err != nil {
		return nil, err
	}
	return Open(abs)
}

func (p *Project) save() error {
	return config.SaveProject(filepath.Join(p.root, config.ProjectFile), p.cfg)
}

func (p *Project) bareDir(repo string) string {
	return filepath.Join(p.root, config.ReposDir, repo+".git")
}

// AddRepoResult reports on a newly added repo.
type AddRepoResult struct {
	Repo            Repo
	BaseBranchFound bool // false: origin has no base_branch, so base worktrees can't be created
}

// AddRepo registers a repo and makes a bare clone of it in .repos/.
func (p *Project) AddRepo(ctx context.Context, name, url string) (AddRepoResult, error) {
	if err := names.Validate(names.Repo, name); err != nil {
		return AddRepoResult{}, err
	}
	for existing := range p.cfg.Repos {
		if strings.EqualFold(existing, name) {
			return AddRepoResult{}, fmt.Errorf("repo %q: %w", existing, ErrExists)
		}
	}
	if url == "" {
		return AddRepoResult{}, errors.New("repo URL must not be empty")
	}
	dest := p.bareDir(name)
	if _, err := os.Lstat(dest); err == nil {
		return AddRepoResult{}, fmt.Errorf("%s: folder %w (remove it or pick another name)", dest, ErrExists)
	}
	if err := p.git.CloneBare(ctx, url, dest, p.Remote()); err != nil {
		fsx.RemoveTree(dest)
		return AddRepoResult{}, fmt.Errorf("cloning %s: %w", url, err)
	}
	found, err := p.git.RemoteBranchExists(ctx, dest, p.Remote(), p.BaseBranch())
	if err != nil {
		return AddRepoResult{}, err
	}
	p.cfg.Repos[name] = config.Repo{URL: url}
	if err := p.save(); err != nil {
		delete(p.cfg.Repos, name)
		return AddRepoResult{}, err
	}
	return AddRepoResult{Repo: Repo{Name: name, URL: url}, BaseBranchFound: found}, nil
}

// RemoveRepoOptions controls RemoveRepo.
type RemoveRepoOptions struct {
	// Force removes worktrees even if they have uncommitted changes or
	// unpushed commits. Those changes are lost.
	Force bool
}

// RemoveRepo unregisters a repo, deleting its worktrees, the links to them
// and its bare clone. It refuses while any workspace manifest names the
// repo, and (unless forced) while any of its worktrees has uncommitted
// changes or unpushed commits.
func (p *Project) RemoveRepo(ctx context.Context, name string, o RemoveRepoOptions) error {
	if _, ok := p.cfg.Repos[name]; !ok {
		return fmt.Errorf("repo %q: %w", name, ErrNotFound)
	}
	workspaces, err := p.Workspaces()
	if err != nil {
		return err
	}
	var users []string
	for _, w := range workspaces {
		if _, ok := w.Repos[name]; ok || slices.Contains(w.Exclude, name) {
			users = append(users, w.Name)
		}
	}
	if len(users) > 0 {
		return fmt.Errorf("repo %q is %w by workspaces %s (unset or include it there first)",
			name, ErrInUse, strings.Join(users, ", "))
	}

	bare := p.bareDir(name)
	var worktrees []git.Worktree
	if _, err := os.Stat(bare); err == nil {
		list, err := p.git.ListWorktrees(ctx, bare)
		if err != nil {
			return err
		}
		for _, wt := range list {
			if !wt.Bare && !wt.Prunable {
				worktrees = append(worktrees, wt)
			}
		}
	}
	if !o.Force {
		var probs []error
		for _, wt := range worktrees {
			if err := p.checkClean(ctx, wt.Path); err != nil {
				probs = append(probs, err)
			}
		}
		if len(probs) > 0 {
			return fmt.Errorf("repo %q: %w", name, errors.Join(probs...))
		}
	}
	for _, wt := range worktrees {
		if err := p.git.RemoveWorktree(ctx, bare, wt.Path, true); err != nil {
			return err
		}
	}
	for _, w := range workspaces {
		if err := fsx.Remove(filepath.Join(p.root, config.WorkspacesDir, w.Name, name)); err != nil && !errors.Is(err, fsx.ErrNotLink) {
			return err
		}
	}
	if err := fsx.RemoveTree(filepath.Join(p.root, config.WorktreesDir, name)); err != nil {
		return err
	}
	if err := fsx.RemoveTree(bare); err != nil {
		return err
	}
	delete(p.cfg.Repos, name)
	return p.save()
}

// checkClean returns ErrDirty or ErrUnpushed (wrapped with the path) if
// the worktree has work that removing it would lose.
func (p *Project) checkClean(ctx context.Context, worktree string) error {
	st, err := p.git.Status(ctx, worktree)
	if err != nil {
		return err
	}
	if st.Dirty() {
		return fmt.Errorf("%s: %w", worktree, ErrDirty)
	}
	n, err := p.git.UnpushedCommits(ctx, worktree, p.Remote())
	if err != nil {
		return err
	}
	if n > 0 {
		return fmt.Errorf("%s: %d %w", worktree, n, ErrUnpushed)
	}
	return nil
}

// RepoInfo is a registered repo with its on-disk state.
type RepoInfo struct {
	Repo
	Cloned    bool // bare clone exists
	Worktrees int  // number of worktrees
}

// RepoInfos lists registered repos with clone and worktree counts.
func (p *Project) RepoInfos(ctx context.Context) ([]RepoInfo, error) {
	var out []RepoInfo
	for _, r := range p.Repos() {
		info := RepoInfo{Repo: r}
		bare := p.bareDir(r.Name)
		if _, err := os.Stat(bare); err == nil {
			info.Cloned = true
			list, err := p.git.ListWorktrees(ctx, bare)
			if err != nil {
				return nil, err
			}
			for _, wt := range list {
				if !wt.Bare && !wt.Prunable {
					info.Worktrees++
				}
			}
		}
		out = append(out, info)
	}
	return out, nil
}

// AddRuntime registers a runtime directory. A relative path is relative to
// the project root. The directory doesn't have to exist yet (it may be on
// a drive that isn't mounted); exists reports whether it does.
func (p *Project) AddRuntime(name, path string) (exists bool, err error) {
	if err := names.Validate(names.Runtime, name); err != nil {
		return false, err
	}
	if _, ok := p.cfg.Runtimes[name]; ok {
		return false, fmt.Errorf("runtime %q: %w", name, ErrExists)
	}
	if path == "" {
		return false, errors.New("runtime path must not be empty")
	}
	p.cfg.Runtimes[name] = config.Runtime{Path: path}
	if err := p.save(); err != nil {
		delete(p.cfg.Runtimes, name)
		return false, err
	}
	fi, err := os.Stat(runtimePath(p.root, path))
	return err == nil && fi.IsDir(), nil
}

// RemoveRuntime unregisters a runtime. It refuses while a workspace sets it.
func (p *Project) RemoveRuntime(name string) error {
	if _, ok := p.cfg.Runtimes[name]; !ok {
		return fmt.Errorf("runtime %q: %w", name, ErrNotFound)
	}
	users, err := p.runtimeUsers(name)
	if err != nil {
		return err
	}
	if len(users) > 0 {
		return fmt.Errorf("runtime %q: %w by workspaces %s", name, ErrRuntimeInUse, strings.Join(users, ", "))
	}
	delete(p.cfg.Runtimes, name)
	return p.save()
}

func (p *Project) runtimeUsers(name string) ([]string, error) {
	workspaces, err := p.Workspaces()
	if err != nil {
		return nil, err
	}
	var users []string
	for _, w := range workspaces {
		if w.Runtime == name {
			users = append(users, w.Name)
		}
	}
	return users, nil
}

// RuntimeInfo is a registered runtime with its state.
type RuntimeInfo struct {
	Runtime
	AbsPath string
	Exists  bool
	SetBy   []string // workspaces that set it directly (children inherit it)
}

// RuntimeInfos lists registered runtimes.
func (p *Project) RuntimeInfos() ([]RuntimeInfo, error) {
	var out []RuntimeInfo
	for _, rt := range p.Runtimes() {
		info := RuntimeInfo{Runtime: rt, AbsPath: runtimePath(p.root, rt.Path)}
		fi, err := os.Stat(info.AbsPath)
		info.Exists = err == nil && fi.IsDir()
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			info.Exists = false
		}
		users, err := p.runtimeUsers(rt.Name)
		if err != nil {
			return nil, err
		}
		info.SetBy = users
		out = append(out, info)
	}
	return out, nil
}

// Branches lists the branch names known in a repo's clone: local branches
// and remote branches (without the remote prefix), sorted and de-duplicated.
func (p *Project) Branches(ctx context.Context, repo string) ([]string, error) {
	if _, ok := p.cfg.Repos[repo]; !ok {
		return nil, fmt.Errorf("repo %q: %w", repo, ErrNotFound)
	}
	return p.git.Branches(ctx, p.bareDir(repo), p.Remote())
}
