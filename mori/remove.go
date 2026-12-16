package mori

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/leoomi/git-mori/internal/config"
	"github.com/leoomi/git-mori/internal/fsx"
)

// ErrBaseWorktree means a base_branch worktree was left alone by prune.
var ErrBaseWorktree = errors.New("base branch worktree (never pruned automatically)")

// RemoveResult reports what RemoveWorkspace did.
type RemoveResult struct {
	Orphaned   []OrphanedWorktree // worktrees no workspace uses any more (kept)
	KeptFiles  []string           // user files left in the workspace folder
	WasCurrent bool               // the current link pointed at it and was removed
}

// RemoveWorkspace deletes a workspace's links and manifest. Worktrees are
// never deleted here; those no longer used are reported (see Prune). It
// refuses while other workspaces inherit from it. Files you put in the
// workspace folder yourself are kept, together with the folder.
func (p *Project) RemoveWorkspace(ctx context.Context, name string) (RemoveResult, error) {
	m, err := p.model()
	if err != nil {
		return RemoveResult{}, err
	}
	if _, ok := m.workspaces[name]; !ok {
		return RemoveResult{}, fmt.Errorf("workspace %q: %w", name, ErrNotFound)
	}
	if kids := m.descendants(name); len(kids) > 0 {
		direct := []string{}
		for _, k := range kids {
			if m.workspaces[k].Parent == name {
				direct = append(direct, k)
			}
		}
		return RemoveResult{}, fmt.Errorf("workspace %q: %w: %s (remove them or change their parent first)",
			name, ErrHasChildren, strings.Join(direct, ", "))
	}
	before, _ := m.problems()
	delete(m.workspaces, name)
	after, _ := m.problems()

	var res RemoveResult
	if cur, ok := p.Current(); ok && cur == name {
		if err := fsx.Remove(filepath.Join(p.root, config.CurrentLink)); err != nil {
			return res, err
		}
		res.WasCurrent = true
	}
	dir := filepath.Join(p.root, config.WorkspacesDir, name)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return res, err
	}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if e.Name() == config.ManifestFile {
			continue
		}
		if ok, _ := fsx.IsLink(path); ok {
			if err := fsx.Remove(path); err != nil {
				return res, err
			}
			continue
		}
		res.KeptFiles = append(res.KeptFiles, path)
	}
	if err := os.Remove(filepath.Join(dir, config.ManifestFile)); err != nil {
		return res, err
	}
	if len(res.KeptFiles) == 0 {
		if err := os.Remove(dir); err != nil {
			return res, err
		}
	}
	res.Orphaned = p.newlyOrphaned(ctx, before, after)
	return res, nil
}

// PruneOptions controls Prune.
type PruneOptions struct {
	// Force also deletes unused worktrees with uncommitted changes or
	// unpushed commits. Uncommitted changes are lost; commits stay on the
	// (local) branch, which Prune never deletes.
	Force bool
	// DryRun reports what would happen without deleting anything.
	DryRun bool
}

// PruneItem is one unused worktree Prune looked at.
type PruneItem struct {
	WorktreeInfo
	Problem error // why it holds work (dirty/unpushed); set even when forced
	Removed bool
}

// Prune deletes worktrees no workspace uses. Worktrees with uncommitted
// changes or unpushed commits are kept unless forced; base_branch
// worktrees and worktrees outside .worktrees/ are never touched. Local
// branches are kept, so committed work is never lost. Records of worktree
// folders that were deleted by hand are cleaned up too.
func (p *Project) Prune(ctx context.Context, o PruneOptions) ([]PruneItem, error) {
	list, err := p.Worktrees(ctx)
	if err != nil {
		return nil, err
	}
	var out []PruneItem
	var errs []error
	stale := map[string]bool{}
	for _, wt := range list {
		if wt.Prunable {
			stale[wt.Repo] = true
			continue
		}
		if !wt.Orphan {
			continue
		}
		item := PruneItem{WorktreeInfo: wt}
		if wt.Base {
			item.Problem = ErrBaseWorktree
			out = append(out, item)
			continue
		}
		item.Problem = p.checkClean(ctx, wt.Path)
		if item.Problem != nil && !o.Force {
			out = append(out, item)
			continue
		}
		if !o.DryRun {
			if err := p.git.RemoveWorktree(ctx, p.bareDir(wt.Repo), wt.Path, true); err != nil {
				errs = append(errs, err)
				out = append(out, item)
				continue
			}
		}
		item.Removed = true
		out = append(out, item)
	}
	if !o.DryRun {
		for repo := range stale {
			if err := p.git.PruneWorktrees(ctx, p.bareDir(repo)); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return out, errors.Join(errs...)
}
