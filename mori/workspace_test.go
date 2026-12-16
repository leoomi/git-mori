package mori

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/leoomi/git-mori/internal/gittest"
)

func readThrough(t *testing.T, p *Project, ws, repo, file string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(p.Root(), "ws", ws, repo, file))
	if err != nil {
		t.Fatalf("read %s/%s/%s: %v", ws, repo, file, err)
	}
	return string(data)
}

func TestCreateWorkspace(t *testing.T) {
	p, _ := gitProject(t)
	ctx := context.Background()
	rt := t.TempDir()
	p.AddRuntime("perf", rt)

	res, err := p.CreateWorkspace(ctx, WorkspaceSpec{
		Name: "epic", Runtime: "perf",
		Repos: map[string]string{"core": "epic/payments", "ui": "epic/payments"},
	}, ChangeOptions{Fetch: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Links.Count(ActionCreated) != 3 {
		t.Fatalf("links = %+v", res.Links)
	}
	if readThrough(t, p, "epic", "ui", "branch.txt") != "epic/payments\n" {
		t.Fatal("ui not on epic/payments")
	}

	_, err = p.CreateWorkspace(ctx, WorkspaceSpec{Name: "PAY-1", Parent: "epic",
		Repos: map[string]string{"core": "feature/PAY-1"}}, ChangeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	w, err := p.Workspace("PAY-1")
	if err != nil || w.Parent != "epic" || w.Repos["core"] != "feature/PAY-1" {
		t.Fatalf("manifest = %+v, %v", w, err)
	}

	for _, tt := range []struct {
		spec WorkspaceSpec
		want error
	}{
		{WorkspaceSpec{Name: "epic"}, ErrExists},
		{WorkspaceSpec{Name: "EPIC"}, ErrExists},
		{WorkspaceSpec{Name: "x", Parent: "ghost"}, ErrInvalidWorkspace},
		{WorkspaceSpec{Name: "x", Runtime: "ghost"}, ErrInvalidWorkspace},
		{WorkspaceSpec{Name: "x", Repos: map[string]string{"ghost": "b"}}, ErrInvalidWorkspace},
		{WorkspaceSpec{Name: "x/y"}, nil},
	} {
		_, err := p.CreateWorkspace(ctx, tt.spec, ChangeOptions{})
		if err == nil || (tt.want != nil && !errors.Is(err, tt.want)) {
			t.Errorf("CreateWorkspace(%+v) = %v, want %v", tt.spec, err, tt.want)
		}
	}
	// Failed creates leave no folder behind.
	if _, err := os.Stat(filepath.Join(p.Root(), "ws", "x")); !errors.Is(err, os.ErrNotExist) {
		t.Error("failed create left ws/x")
	}
}

func TestChangeWorkspace(t *testing.T) {
	p, _ := gitProject(t)
	ctx := context.Background()
	rtA, rtB := t.TempDir(), t.TempDir()
	p.AddRuntime("a", rtA)
	p.AddRuntime("b", rtB)
	mustCreate := func(spec WorkspaceSpec) {
		t.Helper()
		if _, err := p.CreateWorkspace(ctx, spec, ChangeOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	mustCreate(WorkspaceSpec{Name: "epic", Runtime: "a", Repos: map[string]string{"ui": "epic/payments"}})
	mustCreate(WorkspaceSpec{Name: "PAY-1", Parent: "epic", Repos: map[string]string{"core": "feature/PAY-1"}})

	// Changing the parent relinks the child too.
	res, err := p.SetBranch(ctx, "epic", "ui", "develop", ChangeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Synced) != 2 || res.Synced[1].Links.Workspace != "PAY-1" {
		t.Fatalf("synced = %+v", res.Synced)
	}
	if readThrough(t, p, "PAY-1", "ui", "README.md") != "base\n" {
		t.Fatal("child ui should follow the parent to develop")
	}
	// ui/epic/payments is clean: orphaned without a problem.
	if len(res.Orphaned) != 1 || res.Orphaned[0].Branch != "epic/payments" || res.Orphaned[0].Problem != nil {
		t.Fatalf("orphaned = %+v", res.Orphaned)
	}

	// Leaving a dirty worktree behind is reported.
	wt := worktreePath(p.Root(), "core", "feature/PAY-1")
	os.WriteFile(filepath.Join(wt, "wip.txt"), []byte("x"), 0o644)
	res, err = p.UnsetBranch(ctx, "PAY-1", "core")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Orphaned) != 1 || !errors.Is(res.Orphaned[0].Problem, ErrDirty) {
		t.Fatalf("orphaned = %+v", res.Orphaned)
	}
	if _, err := os.Stat(filepath.Join(wt, "wip.txt")); err != nil {
		t.Fatal("orphaned worktree must be kept")
	}
	if _, err := p.UnsetBranch(ctx, "PAY-1", "core"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unset twice: %v", err)
	}

	// Exclude removes the link; include brings it back (inherited again).
	if _, err := p.Exclude(ctx, "PAY-1", "ui"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(p.Root(), "ws", "PAY-1", "ui")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("excluded repo still linked")
	}
	if _, err := p.Include(ctx, "PAY-1", "ui", "", ChangeOptions{}); err != nil {
		t.Fatal(err)
	}
	if w, _ := p.Workspace("PAY-1"); len(w.Exclude) != 0 || w.Repos["ui"] != "" {
		t.Fatalf("after include: %+v", w)
	}

	// Excluded by the parent: include needs a branch and defaults to base.
	if _, err := p.Exclude(ctx, "epic", "core"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(p.Root(), "ws", "PAY-1", "core")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("child should inherit the exclusion")
	}
	if _, err := p.Include(ctx, "PAY-1", "core", "", ChangeOptions{}); err != nil {
		t.Fatal(err)
	}
	if w, _ := p.Workspace("PAY-1"); w.Repos["core"] != "develop" {
		t.Fatalf("include under excluding parent: %+v", w)
	}

	// Runtime: child inherits, can override, can go back to inheriting.
	if _, err := p.SetRuntime(ctx, "PAY-1", "b"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := samePlaceLink(p, "PAY-1", rtB); !ok {
		t.Fatal("runtime should be b")
	}
	if _, err := p.SetRuntime(ctx, "PAY-1", ""); err != nil {
		t.Fatal(err)
	}
	if ok, _ := samePlaceLink(p, "PAY-1", rtA); !ok {
		t.Fatal("runtime should be inherited a")
	}
	if _, err := p.SetRuntime(ctx, "PAY-1", "ghost"); !errors.Is(err, ErrInvalidWorkspace) {
		t.Fatalf("unknown runtime: %v", err)
	}
	if _, err := p.SetBranch(ctx, "ghost", "core", "x", ChangeOptions{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown workspace: %v", err)
	}
}

func samePlaceLink(p *Project, ws, want string) (bool, error) {
	return samePlace(filepath.Join(p.Root(), "ws", ws, RuntimeLinkName), want), nil
}

func TestUse(t *testing.T) {
	gittest.Isolate(t)
	p := diskProject(t, "auto", epic, pay)
	if _, ok := p.Current(); ok {
		t.Fatal("no current yet")
	}
	if err := p.Use("PAY-1"); err != nil {
		t.Fatal(err)
	}
	if cur, ok := p.Current(); !ok || cur != "PAY-1" {
		t.Fatalf("current = %q, %v", cur, ok)
	}
	if err := p.Use("epic"); err != nil {
		t.Fatal(err)
	}
	if cur, _ := p.Current(); cur != "epic" {
		t.Fatalf("current = %q", cur)
	}
	if _, err := os.Stat(filepath.Join(p.Root(), "current", ".mori.toml")); err != nil {
		t.Fatal("current link doesn't reach the workspace")
	}
	if err := p.Use("ghost"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("use ghost: %v", err)
	}
}

func TestBrokenWorkspaceDoesNotBlockOthers(t *testing.T) {
	p, _ := gitProject(t)
	ctx := context.Background()
	writeManifest(t, p.Root(), Workspace{Name: "broken", Parent: "deleted-by-hand"})

	if _, err := p.CreateWorkspace(ctx, WorkspaceSpec{Name: "ok", Repos: map[string]string{"core": "feature/PAY-1"}}, ChangeOptions{}); err != nil {
		t.Fatalf("create next to a broken workspace: %v", err)
	}
	if _, err := p.SetBranch(ctx, "ok", "ui", "develop", ChangeOptions{}); err != nil {
		t.Fatalf("change next to a broken workspace: %v", err)
	}
	if _, err := p.Status(ctx, "ok"); err != nil {
		t.Fatalf("status: %v", err)
	}
	if _, err := p.Worktrees(ctx); err != nil {
		t.Fatalf("worktrees: %v", err)
	}
	if _, err := p.Sync(ctx, "broken", SyncOptions{}); !errors.Is(err, ErrInvalidWorkspace) {
		t.Fatalf("sync broken: %v", err)
	}
	results, err := p.RelinkAll(ctx)
	if !errors.Is(err, ErrInvalidWorkspace) || len(results) != 1 {
		t.Fatalf("relink all: %d results, %v", len(results), err)
	}
	// A change that introduces a new problem is still refused.
	if _, err := p.SetBranch(ctx, "ok", "ui", "develop", ChangeOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.CreateWorkspace(ctx, WorkspaceSpec{Name: "clash", Repos: map[string]string{"core": "Feature/PAY-1"}}, ChangeOptions{}); !errors.Is(err, ErrBranchCaseClash) {
		t.Fatalf("new case clash: %v", err)
	}
}
