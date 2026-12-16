package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/leoomi/git-mori/internal/gittest"
)

func TestParseVersion(t *testing.T) {
	tests := []struct {
		in   string
		want Version
		rel  bool
	}{
		{"git version 2.56.1", Version{2, 56, 1}, true},
		{"git version 2.45.1.windows.1", Version{2, 45, 1}, false},
		{"git version 2.39.5 (Apple Git-154)", Version{2, 39, 5}, false},
		{"git version 2.48.0", Version{2, 48, 0}, true},
		{"git version 3.0", Version{3, 0, 0}, true},
	}
	for _, tt := range tests {
		got, err := ParseVersion(tt.in)
		if err != nil || got != tt.want {
			t.Errorf("ParseVersion(%q) = %v, %v", tt.in, got, err)
		}
		if got.SupportsRelativePaths() != tt.rel {
			t.Errorf("%v.SupportsRelativePaths() = %v", got, !tt.rel)
		}
	}
	if _, err := ParseVersion("nope"); err == nil {
		t.Error("expected error")
	}
}

func TestParseWorktrees(t *testing.T) {
	out := "worktree C:/proj/.repos/core.git\nbare\n\n" +
		"worktree C:/proj/.worktrees/core/feature+x\nHEAD abc123\nbranch refs/heads/feature/x\n\n" +
		"worktree C:/proj/.worktrees/core/old\nHEAD def456\ndetached\nlocked reason here\nprunable gitdir file points to non-existent location\n"
	got := parseWorktrees(out)
	want := []Worktree{
		{Path: filepath.Clean(filepath.FromSlash("C:/proj/.repos/core.git")), Bare: true},
		{Path: filepath.Clean(filepath.FromSlash("C:/proj/.worktrees/core/feature+x")), Head: "abc123", Branch: "feature/x"},
		{Path: filepath.Clean(filepath.FromSlash("C:/proj/.worktrees/core/old")), Head: "def456", Detached: true, Locked: true, Prunable: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}

func TestParseStatus(t *testing.T) {
	out := "# branch.oid abc\n# branch.head feature/x\n# branch.upstream origin/feature/x\n# branch.ab +2 -3\n" +
		"1 .M N... 100644 100644 100644 a b file.go\n" +
		"2 R. N... 100644 100644 100644 a b R100 new\told\n" +
		"u UU N... 1 2 3 4 a b c conflict.go\n" +
		"? untracked.txt\n? other\n"
	got := parseStatus(out)
	want := Status{Branch: "feature/x", Upstream: "origin/feature/x", Ahead: 2, Behind: 3, Changed: 3, Untracked: 2}
	if got != want || !got.Dirty() {
		t.Fatalf("got %+v", got)
	}
	clean := parseStatus("# branch.oid abc\n# branch.head (detached)\n")
	if clean.Branch != "" || clean.Dirty() {
		t.Fatalf("detached clean status = %+v", clean)
	}
}

// setup clones a remote with develop, feature/a and feature/b into a bare repo.
func setup(t *testing.T) (r *Runner, remote, bare string) {
	t.Helper()
	gittest.Isolate(t)
	remote = gittest.NewRemote(t, "develop", "feature/a", "feature/b")
	bare = filepath.Join(t.TempDir(), "core.git")
	r = &Runner{}
	if err := r.CloneBare(context.Background(), remote, bare, "origin"); err != nil {
		t.Fatal(err)
	}
	return r, remote, bare
}

func TestCloneBare(t *testing.T) {
	r, _, bare := setup(t)
	ctx := context.Background()

	for _, b := range []string{"develop", "feature/a", "feature/b"} {
		if ok, err := r.RemoteBranchExists(ctx, bare, "origin", b); err != nil || !ok {
			t.Errorf("origin/%s missing: %v", b, err)
		}
	}
	// Only HEAD's branch stays local, and it tracks the remote.
	if ok, _ := r.LocalBranchExists(ctx, bare, "develop"); !ok {
		t.Error("local develop missing")
	}
	if ok, _ := r.LocalBranchExists(ctx, bare, "feature/a"); ok {
		t.Error("local feature/a should have been pruned")
	}
	if up, err := r.Run(ctx, bare, "rev-parse", "--abbrev-ref", "develop@{upstream}"); err != nil || up != "origin/develop" {
		t.Errorf("develop upstream = %q, %v", up, err)
	}
	if v, _ := r.Run(ctx, bare, "config", "core.longpaths"); v != "true" {
		t.Errorf("core.longpaths = %q", v)
	}
	if ok, err := r.RefExists(ctx, bare, "refs/remotes/origin/nope"); err != nil || ok {
		t.Errorf("RefExists(nope) = %v, %v", ok, err)
	}
}

func TestWorktreeLifecycle(t *testing.T) {
	r, remote, bare := setup(t)
	ctx := context.Background()
	v, err := r.Version(ctx)
	if err != nil {
		t.Fatal(err)
	}
	store := t.TempDir()

	// 1. Track an existing remote branch.
	wtA := filepath.Join(store, "feature+a")
	err = r.AddWorktree(ctx, bare, wtA, AddOptions{
		Branch: "feature/a", NewBranch: true, StartPoint: "origin/feature/a", Track: true,
		RelativePaths: v.SupportsRelativePaths(),
	})
	if err != nil {
		t.Fatal(err)
	}
	st, err := r.Status(ctx, wtA)
	if err != nil {
		t.Fatal(err)
	}
	if st.Branch != "feature/a" || st.Upstream != "origin/feature/a" || st.Ahead != 0 || st.Dirty() {
		t.Fatalf("status = %+v", st)
	}

	// 2. New local branch from the base, without tracking.
	wtX := filepath.Join(store, "local+x")
	err = r.AddWorktree(ctx, bare, wtX, AddOptions{Branch: "local/x", NewBranch: true, StartPoint: "origin/develop", NoTrack: true})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := r.UnpushedCommits(ctx, wtX, "origin"); err != nil || n != 0 {
		t.Fatalf("unpushed = %d, %v", n, err)
	}
	gittest.Commit(t, wtX, "x.txt", "x\n")
	if n, _ := r.UnpushedCommits(ctx, wtX, "origin"); n != 1 {
		t.Fatalf("unpushed after commit = %d", n)
	}
	st, _ = r.Status(ctx, wtX)
	if st.Upstream != "" || st.Branch != "local/x" {
		t.Fatalf("status = %+v", st)
	}

	// 3. Existing local branch (develop) checked out as is.
	wtDev := filepath.Join(store, "develop")
	if err := r.AddWorktree(ctx, bare, wtDev, AddOptions{Branch: "develop"}); err != nil {
		t.Fatal(err)
	}

	// The same branch can't be checked out twice.
	if err := r.AddWorktree(ctx, bare, filepath.Join(store, "dup"), AddOptions{Branch: "develop"}); err == nil {
		t.Fatal("second worktree on develop should fail")
	}

	list, err := r.ListWorktrees(ctx, bare)
	if err != nil {
		t.Fatal(err)
	}
	branches := map[string]string{}
	for _, w := range list {
		if w.Bare {
			continue
		}
		branches[w.Branch] = w.Path
	}
	for b, p := range map[string]string{"feature/a": wtA, "local/x": wtX, "develop": wtDev} {
		if !samePath(t, branches[b], p) {
			t.Errorf("worktree for %s = %q, want %q", b, branches[b], p)
		}
	}

	// Fast-forward develop after the remote moves on.
	newHead := gittest.Commit(t, remote, "more.txt", "more\n")
	if err := r.Fetch(ctx, bare, "origin"); err != nil {
		t.Fatal(err)
	}
	st, _ = r.Status(ctx, wtDev)
	if st.Behind != 1 {
		t.Fatalf("develop behind = %d, want 1", st.Behind)
	}
	if err := r.FastForward(ctx, wtDev); err != nil {
		t.Fatal(err)
	}
	if head, _ := r.Run(ctx, wtDev, "rev-parse", "HEAD"); head != newHead {
		t.Fatalf("HEAD = %s, want %s", head, newHead)
	}

	// Dirty worktrees aren't removed without force.
	os.WriteFile(filepath.Join(wtA, "dirty.txt"), []byte("x"), 0o644)
	if st, _ := r.Status(ctx, wtA); st.Untracked != 1 {
		t.Fatalf("untracked = %d", st.Untracked)
	}
	if err := r.RemoveWorktree(ctx, bare, wtA, false); err == nil {
		t.Fatal("removing a dirty worktree should fail")
	}
	if err := r.RemoveWorktree(ctx, bare, wtA, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wtA); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("worktree folder still exists")
	}

	// Prune drops records of folders deleted behind git's back.
	if err := os.RemoveAll(wtX); err != nil {
		t.Fatal(err)
	}
	if err := r.PruneWorktrees(ctx, bare); err != nil {
		t.Fatal(err)
	}
	list, _ = r.ListWorktrees(ctx, bare)
	if len(list) != 2 { // bare + develop
		t.Fatalf("after prune: %+v", list)
	}
}

func TestErrorIncludesStderr(t *testing.T) {
	gittest.Isolate(t)
	r := &Runner{}
	_, err := r.Run(context.Background(), t.TempDir(), "rev-parse", "HEAD")
	var ge *Error
	if !errors.As(err, &ge) || ge.ExitCode == 0 || ge.Stderr == "" {
		t.Fatalf("want *Error with stderr, got %#v", err)
	}
}

func TestContextCancel(t *testing.T) {
	gittest.Isolate(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := (&Runner{}).Run(ctx, "", "version")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
}

func samePath(t *testing.T, a, b string) bool {
	t.Helper()
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	return err1 == nil && err2 == nil && ra == rb
}

func TestBranches(t *testing.T) {
	r, _, bare := setup(t)
	got, err := r.Branches(context.Background(), bare, "origin")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"develop", "feature/a", "feature/b"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Branches = %v, want %v", got, want)
	}
}
