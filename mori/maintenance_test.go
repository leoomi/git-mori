package mori

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leoomi/git-mori/internal/git"
	"github.com/leoomi/git-mori/internal/gittest"
)

// commitOnRemote adds a commit to branch in a (non-bare) remote.
func commitOnRemote(t *testing.T, remote, branch, file string) {
	t.Helper()
	gittest.Git(t, remote, "switch", "--quiet", branch)
	gittest.Commit(t, remote, file, file+"\n")
	gittest.Git(t, remote, "switch", "--quiet", "develop")
}

func TestFetchAll(t *testing.T) {
	p, remotes := gitProject(t)
	ctx := context.Background()
	mustCreate := func(spec WorkspaceSpec) {
		t.Helper()
		if _, err := p.CreateWorkspace(ctx, spec, ChangeOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	mustCreate(WorkspaceSpec{Name: "a", Repos: map[string]string{"core": "feature/PAY-1", "ui": "epic/payments"}})
	mustCreate(WorkspaceSpec{Name: "b", Repos: map[string]string{"core": "epic/payments", "ui": "feature/local"}})

	commitOnRemote(t, remotes["core"], "feature/PAY-1", "ff.txt")     // fast-forward
	commitOnRemote(t, remotes["ui"], "epic/payments", "dirty.txt")    // behind but dirty
	commitOnRemote(t, remotes["core"], "epic/payments", "remote.txt") // diverged...
	gittest.Commit(t, worktreePath(p.Root(), "core", "epic/payments"), "local.txt", "x")
	os.WriteFile(filepath.Join(worktreePath(p.Root(), "ui", "epic/payments"), "wip.txt"), []byte("x"), 0o644)

	items, err := p.FetchAll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]FetchAction{}
	for _, it := range items {
		got[it.Repo+":"+it.Branch] = it.Action
	}
	want := map[string]FetchAction{
		"core:feature/PAY-1": FetchUpdated,
		"ui:epic/payments":   FetchDirty,
		"core:epic/payments": FetchDiverged,
		"ui:feature/local":   FetchNoUpstream,
	}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("%s = %s, want %s", k, got[k], w)
		}
	}
	if _, err := os.Stat(filepath.Join(worktreePath(p.Root(), "core", "feature/PAY-1"), "ff.txt")); err != nil {
		t.Error("fast-forward didn't bring ff.txt")
	}
	items, _ = p.FetchAll(ctx)
	for _, it := range items {
		if it.Repo == "core" && it.Branch == "feature/PAY-1" && it.Action != FetchUpToDate {
			t.Errorf("second fetch: %s", it.Action)
		}
	}
}

func TestExec(t *testing.T) {
	p, _ := gitProject(t)
	ctx := context.Background()
	p.CreateWorkspace(ctx, WorkspaceSpec{Name: "epic", Repos: map[string]string{"ui": "epic/payments"}}, ChangeOptions{})
	if _, err := p.CreateWorkspace(ctx, WorkspaceSpec{Name: "a", Parent: "epic", Repos: map[string]string{"core": "feature/PAY-1"}}, ChangeOptions{}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	var seen []string
	res, err := p.Exec(ctx, "a", []string{"git", "branch", "--show-current"}, ExecOptions{
		Stdout: &out, Stderr: &out,
		Before: func(repo, branch, dir string) { seen = append(seen, repo+"="+branch) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 2 || strings.Join(seen, ",") != "core=feature/PAY-1,ui=epic/payments" {
		t.Fatalf("results=%+v seen=%v", res, seen)
	}
	if !strings.Contains(out.String(), "feature/PAY-1") || !strings.Contains(out.String(), "epic/payments") {
		t.Fatalf("output = %q", out.String())
	}

	// --own: only repos the workspace sets itself.
	res, err = p.Exec(ctx, "a", []string{"git", "status", "--short"}, ExecOptions{Own: true})
	if err != nil || len(res) != 1 || res[0].Repo != "core" {
		t.Fatalf("own: %+v, %v", res, err)
	}

	// Failures are collected; every repo still runs.
	res, err = p.Exec(ctx, "a", []string{"git", "rev-parse", "--verify", "--quiet", "nope"}, ExecOptions{})
	if err == nil || len(res) != 2 || res[0].ExitCode == 0 || res[1].ExitCode == 0 {
		t.Fatalf("failing command: %+v, %v", res, err)
	}
	if _, err := p.Exec(ctx, "a", nil, ExecOptions{}); err == nil {
		t.Fatal("empty command should fail")
	}
	if _, err := p.Exec(ctx, "ghost", []string{"git"}, ExecOptions{}); err == nil {
		t.Fatal("unknown workspace should fail")
	}
}

func findingFor(rep DoctorReport, subject, contains string) *Finding {
	for i, f := range rep.Findings {
		if f.Subject == subject && strings.Contains(f.Message, contains) {
			return &rep.Findings[i]
		}
	}
	return nil
}

func TestDoctor(t *testing.T) {
	p, _ := gitProject(t)
	ctx := context.Background()
	rt := t.TempDir()
	p.AddRuntime("perf", rt)
	p.AddRuntime("gone", filepath.Join(t.TempDir(), "missing"))
	if _, err := p.CreateWorkspace(ctx, WorkspaceSpec{Name: "a", Runtime: "perf",
		Repos: map[string]string{"core": "feature/PAY-1", "ui": "epic/payments"}}, ChangeOptions{}); err != nil {
		t.Fatal(err)
	}
	p.Use("a")

	rep, err := p.Doctor(ctx, DoctorOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.LinkType == "" || rep.GitVersion == "" {
		t.Fatalf("report = %+v", rep)
	}
	if rep.Problems() != 1 || findingFor(rep, "runtime gone", "does not exist") == nil {
		t.Fatalf("healthy project should only flag the missing runtime: %+v", rep.Findings)
	}

	// Break things.
	ws := filepath.Join(p.Root(), "ws", "a")
	os.Remove(filepath.Join(ws, "ui"))                                                               // missing link
	os.Symlink(t.TempDir(), filepath.Join(ws, "stale"))                                              // stale link (best effort on Windows)
	os.RemoveAll(worktreePath(p.Root(), "core", "feature/PAY-1"))                                    // worktree deleted by hand
	gittest.Git(t, worktreePath(p.Root(), "ui", "epic/payments"), "switch", "--quiet", "-c", "oops") // wrong branch
	writeManifest(t, p.Root(), Workspace{Name: "broken", Parent: "ghost"})

	rep, _ = p.Doctor(ctx, DoctorOptions{})
	for _, c := range []struct{ subject, msg string }{
		{"workspace a", "ui: link missing"},
		{"workspace a", "core: worktree missing"},
		{"repo core", "deleted folders"},
		{"repo ui", `has "oops" checked out`},
		{"workspace broken", "ghost"},
	} {
		if findingFor(rep, c.subject, c.msg) == nil {
			t.Errorf("missing finding %s: %s\n%+v", c.subject, c.msg, rep.Findings)
		}
	}

	gittest.Git(t, worktreePath(p.Root(), "ui", "epic/payments"), "switch", "--quiet", "epic/payments")
	os.RemoveAll(filepath.Join(p.Root(), "ws", "broken"))
	rep, err = p.Doctor(ctx, DoctorOptions{Fix: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range rep.Findings {
		if f.Fixable && !f.Fixed {
			t.Errorf("not fixed: %+v", f)
		}
	}
	rep, _ = p.Doctor(ctx, DoctorOptions{})
	if rep.Problems() != 1 { // only the missing runtime folder is left
		t.Fatalf("after fix: %+v", rep.Findings)
	}
	if _, err := os.Stat(filepath.Join(ws, "core", "README.md")); err != nil {
		t.Fatal("core worktree not recreated")
	}
}

func TestDoctorAfterMovingProject(t *testing.T) {
	t.Run("relative paths", func(t *testing.T) { testMove(t, false) })
	// Old git stores absolute paths, so worktrees must be repaired after a move.
	t.Run("absolute paths", func(t *testing.T) { testMove(t, true) })
}

func testMove(t *testing.T, oldGit bool) {
	p, _ := gitProject(t)
	ctx := context.Background()
	if oldGit {
		p.version.once.Do(func() { p.version.v = git.Version{Major: 2, Minor: 40} })
	}
	if _, err := p.CreateWorkspace(ctx, WorkspaceSpec{Name: "a", Repos: map[string]string{"core": "feature/PAY-1"}}, ChangeOptions{}); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(t.TempDir(), "moved")
	if err := os.Rename(p.Root(), moved); err != nil {
		t.Fatal(err)
	}
	p2, err := Open(moved)
	if err != nil {
		t.Fatal(err)
	}
	if oldGit {
		p2.version.once.Do(func() { p2.version.v = git.Version{Major: 2, Minor: 40} })
		if st, _ := p2.Status(ctx, "a"); st.Repos[0].Err == nil {
			t.Log("note: worktree still worked before repair")
		}
	}
	if _, err := p2.Doctor(ctx, DoctorOptions{Fix: true}); err != nil {
		t.Fatal(err)
	}
	rep, _ := p2.Doctor(ctx, DoctorOptions{})
	if rep.Problems() != 0 {
		t.Fatalf("after moving and fixing: %+v", rep.Findings)
	}
	st, err := p2.Status(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range st.Repos {
		if r.Err != nil || !r.Exists {
			t.Errorf("%s after move: %+v", r.Repo, r)
		}
	}
}
