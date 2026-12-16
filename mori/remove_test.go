package mori

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/leoomi/git-mori/internal/gittest"
)

func TestRemoveWorkspace(t *testing.T) {
	p, _ := gitProject(t)
	ctx := context.Background()
	create := func(spec WorkspaceSpec) {
		t.Helper()
		if _, err := p.CreateWorkspace(ctx, spec, ChangeOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	create(WorkspaceSpec{Name: "epic", Repos: map[string]string{"ui": "epic/payments"}})
	create(WorkspaceSpec{Name: "PAY-1", Parent: "epic", Repos: map[string]string{"core": "feature/PAY-1"}})
	p.Use("PAY-1")

	if _, err := p.RemoveWorkspace(ctx, "epic"); !errors.Is(err, ErrHasChildren) {
		t.Fatalf("want ErrHasChildren, got %v", err)
	}
	if _, err := p.RemoveWorkspace(ctx, "ghost"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}

	core := worktreePath(p.Root(), "core", "feature/PAY-1")
	os.WriteFile(filepath.Join(core, "wip.txt"), []byte("x"), 0o644)
	notes := filepath.Join(p.Root(), "ws", "PAY-1", "notes.txt")
	os.WriteFile(notes, []byte("mine"), 0o644)

	res, err := p.RemoveWorkspace(ctx, "PAY-1")
	if err != nil {
		t.Fatal(err)
	}
	if !res.WasCurrent || len(res.KeptFiles) != 1 {
		t.Fatalf("result = %+v", res)
	}
	if len(res.Orphaned) != 1 || res.Orphaned[0].Branch != "feature/PAY-1" || !errors.Is(res.Orphaned[0].Problem, ErrDirty) {
		t.Fatalf("orphaned = %+v", res.Orphaned)
	}
	// Worktree content and user files are kept; links and manifest are gone.
	for _, keep := range []string{filepath.Join(core, "wip.txt"), notes} {
		if _, err := os.Stat(keep); err != nil {
			t.Errorf("%s should be kept", keep)
		}
	}
	for _, gone := range []string{filepath.Join(p.Root(), "ws", "PAY-1", "core"), filepath.Join(p.Root(), "ws", "PAY-1", ".mori.toml"), filepath.Join(p.Root(), "current")} {
		if _, err := os.Lstat(gone); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s should be gone", gone)
		}
	}
	if _, err := p.Workspace("PAY-1"); !errors.Is(err, ErrNotFound) {
		t.Fatal("workspace still listed")
	}

	// Without user files the folder goes too.
	if _, err := p.RemoveWorkspace(ctx, "epic"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(p.Root(), "ws", "epic")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("empty workspace folder should be removed")
	}
}

func TestPrune(t *testing.T) {
	p, _ := gitProject(t)
	ctx := context.Background()
	if _, err := p.CreateWorkspace(ctx, WorkspaceSpec{Name: "a", Repos: map[string]string{
		"core": "feature/PAY-1", "ui": "epic/payments",
	}}, ChangeOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.CreateWorkspace(ctx, WorkspaceSpec{Name: "b", Repos: map[string]string{
		"core": "feature/local",
	}}, ChangeOptions{}); err != nil {
		t.Fatal(err)
	}
	dirty := worktreePath(p.Root(), "core", "feature/PAY-1")
	unpushed := worktreePath(p.Root(), "core", "feature/local")
	clean := worktreePath(p.Root(), "ui", "epic/payments")
	os.WriteFile(filepath.Join(dirty, "wip.txt"), []byte("x"), 0o644)
	gittest.Commit(t, unpushed, "local.txt", "x")
	// Drop both workspaces: every worktree becomes unused.
	p.RemoveWorkspace(ctx, "a")
	p.RemoveWorkspace(ctx, "b")

	// Dry run changes nothing.
	items, err := p.Prune(ctx, PruneOptions{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(clean); err != nil {
		t.Fatal("dry run deleted something")
	}

	items, err = p.Prune(ctx, PruneOptions{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]PruneItem{}
	for _, it := range items {
		got[it.Repo+":"+it.Branch] = it
	}
	if it := got["ui:epic/payments"]; !it.Removed || it.Problem != nil {
		t.Errorf("clean = %+v", it)
	}
	if it := got["core:feature/PAY-1"]; it.Removed || !errors.Is(it.Problem, ErrDirty) {
		t.Errorf("dirty = %+v", it)
	}
	if it := got["core:feature/local"]; it.Removed || !errors.Is(it.Problem, ErrUnpushed) {
		t.Errorf("unpushed = %+v", it)
	}
	for k, it := range got {
		if it.Base && (it.Removed || !errors.Is(it.Problem, ErrBaseWorktree)) {
			t.Errorf("base %s = %+v", k, it)
		}
	}
	if _, err := os.Stat(clean); !errors.Is(err, os.ErrNotExist) {
		t.Error("clean orphan not deleted")
	}
	if _, err := os.Stat(dirty); err != nil {
		t.Error("dirty orphan deleted without force")
	}

	// Force removes the rest, but the unpushed branch (and its commit) survives.
	if _, err := p.Prune(ctx, PruneOptions{Force: true}); err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{dirty, unpushed} {
		if _, err := os.Stat(gone); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s not deleted with force", gone)
		}
	}
	if ok, _ := p.git.LocalBranchExists(ctx, p.bareDir("core"), "feature/local"); !ok {
		t.Error("prune must keep local branches")
	}

	// A worktree folder deleted by hand is cleaned out of git's records.
	if _, err := p.CreateWorkspace(ctx, WorkspaceSpec{Name: "c", Repos: map[string]string{"ui": "epic/payments"}}, ChangeOptions{}); err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(clean)
	if _, err := p.Prune(ctx, PruneOptions{}); err != nil {
		t.Fatal(err)
	}
	list, _ := p.git.ListWorktrees(ctx, p.bareDir("ui"))
	for _, wt := range list {
		if wt.Prunable {
			t.Errorf("stale record left: %+v", wt)
		}
	}
}
