package mori

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/leoomi/git-mori/internal/config"
	"github.com/leoomi/git-mori/internal/git"
	"github.com/leoomi/git-mori/internal/gittest"
)

func TestInit(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "proj")
	p, err := Init(dir, InitOptions{BaseBranch: "develop"})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{config.ReposDir, config.WorktreesDir, config.WorkspacesDir} {
		if fi, err := os.Stat(filepath.Join(dir, d)); err != nil || !fi.IsDir() {
			t.Errorf("%s not created", d)
		}
	}
	if p.BaseBranch() != "develop" || p.Remote() != "origin" || p.LinkModeSetting() != LinkModeAuto {
		t.Errorf("settings: %s %s %s", p.BaseBranch(), p.Remote(), p.LinkModeSetting())
	}
	if _, err := Init(dir, InitOptions{BaseBranch: "develop"}); !errors.Is(err, ErrExists) {
		t.Fatalf("second init: want ErrExists, got %v", err)
	}
	if _, err := Init(t.TempDir(), InitOptions{}); err == nil {
		t.Fatal("init without base branch should fail")
	}
}

// gitProject creates a project with real remotes for core and ui.
func gitProject(t *testing.T) (*Project, map[string]string) {
	t.Helper()
	gittest.Isolate(t)
	p, err := Init(filepath.Join(t.TempDir(), "proj"), InitOptions{BaseBranch: "develop"})
	if err != nil {
		t.Fatal(err)
	}
	remotes := map[string]string{
		"core": gittest.NewRemote(t, "develop", "epic/payments", "feature/PAY-1"),
		"ui":   gittest.NewRemote(t, "develop", "epic/payments"),
	}
	for _, name := range []string{"core", "ui"} {
		res, err := p.AddRepo(context.Background(), name, remotes[name])
		if err != nil {
			t.Fatal(err)
		}
		if !res.BaseBranchFound {
			t.Fatalf("%s: base branch not found", name)
		}
	}
	return p, remotes
}

func TestAddRepo(t *testing.T) {
	p, remotes := gitProject(t)
	ctx := context.Background()

	// Persisted to mori.toml.
	reopened, err := Open(p.Root())
	if err != nil {
		t.Fatal(err)
	}
	if got := reopened.Repos(); len(got) != 2 || got[0].Name != "core" || got[0].URL != remotes["core"] {
		t.Fatalf("repos = %+v", got)
	}
	infos, err := p.RepoInfos(ctx)
	if err != nil || len(infos) != 2 || !infos[0].Cloned || infos[0].Worktrees != 0 {
		t.Fatalf("infos = %+v, %v", infos, err)
	}

	for _, tt := range []struct {
		name, url string
		want      error
	}{
		{"core", remotes["core"], ErrExists},
		{"CORE", remotes["core"], ErrExists},
		{"runtime", remotes["core"], nil}, // reserved name: invalid
		{"broken", filepath.Join(t.TempDir(), "nope"), nil},
	} {
		_, err := p.AddRepo(ctx, tt.name, tt.url)
		if err == nil || (tt.want != nil && !errors.Is(err, tt.want)) {
			t.Errorf("AddRepo(%s) = %v, want %v", tt.name, err, tt.want)
		}
	}
	// A failed clone leaves nothing behind.
	if _, err := os.Stat(p.bareDir("broken")); !errors.Is(err, os.ErrNotExist) {
		t.Error("failed clone left a folder")
	}
	if len(p.Repos()) != 2 {
		t.Error("failed add must not register the repo")
	}
}

func TestAddRepoMissingBaseBranch(t *testing.T) {
	gittest.Isolate(t)
	p, err := Init(t.TempDir(), InitOptions{BaseBranch: "develop"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := p.AddRepo(context.Background(), "core", gittest.NewRemote(t, "main"))
	if err != nil {
		t.Fatal(err)
	}
	if res.BaseBranchFound {
		t.Error("develop doesn't exist in the remote")
	}
}

func TestRemoveRepo(t *testing.T) {
	p, _ := gitProject(t)
	ctx := context.Background()
	r := &git.Runner{}

	// Make a worktree for core plus a workspace link to it.
	wt := worktreePath(p.Root(), "core", "develop")
	if err := r.AddWorktree(ctx, p.bareDir("core"), wt, git.AddOptions{Branch: "develop"}); err != nil {
		t.Fatal(err)
	}
	writeManifest(t, p.Root(), Workspace{Name: "a"})
	if _, err := p.Relink(ctx, "a"); err != nil {
		t.Fatal(err)
	}

	// Named by a manifest: refused.
	writeManifest(t, p.Root(), Workspace{Name: "b", Exclude: []string{"core"}})
	if err := p.RemoveRepo(ctx, "core", RemoveRepoOptions{}); !errors.Is(err, ErrInUse) {
		t.Fatalf("want ErrInUse, got %v", err)
	}
	os.RemoveAll(filepath.Join(p.Root(), "ws", "b"))

	// Dirty worktree: refused unless forced.
	os.WriteFile(filepath.Join(wt, "dirty.txt"), []byte("x"), 0o644)
	if err := p.RemoveRepo(ctx, "core", RemoveRepoOptions{}); !errors.Is(err, ErrDirty) {
		t.Fatalf("want ErrDirty, got %v", err)
	}
	os.Remove(filepath.Join(wt, "dirty.txt"))

	// Unpushed commit: refused unless forced.
	gittest.Commit(t, wt, "local.txt", "x")
	if err := p.RemoveRepo(ctx, "core", RemoveRepoOptions{}); !errors.Is(err, ErrUnpushed) {
		t.Fatalf("want ErrUnpushed, got %v", err)
	}

	if err := p.RemoveRepo(ctx, "core", RemoveRepoOptions{Force: true}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{wt, p.bareDir("core"), filepath.Join(p.Root(), "ws", "a", "core")} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s still exists", path)
		}
	}
	if _, err := os.Stat(filepath.Join(p.Root(), "ws", "a", config.ManifestFile)); err != nil {
		t.Error("workspace folder damaged")
	}
	reopened, _ := Open(p.Root())
	if len(reopened.Repos()) != 1 {
		t.Fatalf("repos after rm = %+v", reopened.Repos())
	}
	if err := p.RemoveRepo(ctx, "core", RemoveRepoOptions{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestRuntimes(t *testing.T) {
	p, err := Init(t.TempDir(), InitOptions{BaseBranch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	existing := t.TempDir()
	if ok, err := p.AddRuntime("main", existing); err != nil || !ok {
		t.Fatalf("AddRuntime = %v, %v", ok, err)
	}
	if ok, err := p.AddRuntime("later", "runtimes/later"); err != nil || ok {
		t.Fatalf("AddRuntime(missing) = %v, %v", ok, err)
	}
	if _, err := p.AddRuntime("main", existing); !errors.Is(err, ErrExists) {
		t.Fatalf("duplicate: %v", err)
	}
	if _, err := p.AddRuntime("CON", existing); err == nil {
		t.Fatal("invalid name accepted")
	}

	writeManifest(t, p.Root(), Workspace{Name: "a", Runtime: "main"})
	infos, err := p.RuntimeInfos()
	if err != nil || len(infos) != 2 {
		t.Fatalf("infos = %+v, %v", infos, err)
	}
	if infos[0].Name != "later" || infos[0].Exists || infos[0].AbsPath != filepath.Join(p.Root(), "runtimes", "later") {
		t.Errorf("later = %+v", infos[0])
	}
	if infos[1].Name != "main" || !infos[1].Exists || len(infos[1].SetBy) != 1 {
		t.Errorf("main = %+v", infos[1])
	}

	if err := p.RemoveRuntime("main"); !errors.Is(err, ErrRuntimeInUse) {
		t.Fatalf("want ErrRuntimeInUse, got %v", err)
	}
	if err := p.RemoveRuntime("later"); err != nil {
		t.Fatal(err)
	}
	if err := p.RemoveRuntime("later"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	reopened, _ := Open(p.Root())
	if rts := reopened.Runtimes(); len(rts) != 1 || rts[0].Name != "main" {
		t.Fatalf("runtimes = %+v", rts)
	}
}
