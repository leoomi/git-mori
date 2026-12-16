package mori

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/leoomi/git-mori/internal/git"
	"github.com/leoomi/git-mori/internal/gittest"
)

func revParse(t *testing.T, dir, ref string) string {
	t.Helper()
	return gittest.Git(t, dir, "rev-parse", ref)
}

func TestEnsureWorktree(t *testing.T) {
	p, remotes := gitProject(t)
	ctx := context.Background()
	core := p.bareDir("core")

	tests := []struct {
		name, repo, branch, start string
		how                       WorktreeHow
		startPoint                string
		head                      string // ref in the bare repo the new HEAD must equal
	}{
		{"remote branch is tracked", "core", "feature/PAY-1", "", HowTrackedRemote, "", "origin/feature/PAY-1"},
		{"local base branch is checked out", "core", "develop", "", HowLocalBranch, "", "develop"},
		{"new branch from given start", "core", "feature/new", "epic/payments", HowCreated, "origin/epic/payments", "origin/epic/payments"},
		{"new branch from base", "ui", "feature/other", "", HowCreated, "origin/develop", "origin/develop"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := p.EnsureWorktree(ctx, tt.repo, tt.branch, tt.start)
			if err != nil {
				t.Fatal(err)
			}
			if res.How != tt.how || res.StartPoint != tt.startPoint || !res.Created() {
				t.Fatalf("result = %+v", res)
			}
			if res.Path != worktreePath(p.Root(), tt.repo, tt.branch) {
				t.Fatalf("path = %s", res.Path)
			}
			if got, want := revParse(t, res.Path, "HEAD"), revParse(t, p.bareDir(tt.repo), tt.head); got != want {
				t.Fatalf("HEAD = %s, want %s (%s)", got, want, tt.head)
			}
			if b := gittest.Git(t, res.Path, "branch", "--show-current"); b != tt.branch {
				t.Fatalf("branch = %q", b)
			}
			// Second call reuses it.
			again, err := p.EnsureWorktree(ctx, tt.repo, tt.branch, tt.start)
			if err != nil || again.How != HowExisting || again.Created() {
				t.Fatalf("second call = %+v, %v", again, err)
			}
		})
	}

	// Tracking: the remote branch is the upstream; new local branches have none.
	st, _ := p.git.Status(ctx, worktreePath(p.Root(), "core", "feature/PAY-1"))
	if st.Upstream != "origin/feature/PAY-1" {
		t.Errorf("upstream = %q", st.Upstream)
	}
	st, _ = p.git.Status(ctx, worktreePath(p.Root(), "core", "feature/new"))
	if st.Upstream != "" {
		t.Errorf("new branch should not track anything, got %q", st.Upstream)
	}

	// A branch that only exists locally can be a start point.
	if _, err := p.EnsureWorktree(ctx, "core", "feature/child", "feature/new"); err != nil {
		t.Fatal(err)
	}

	// Errors.
	if _, err := p.EnsureWorktree(ctx, "core", "x", "nope"); !errors.Is(err, ErrNoStartPoint) {
		t.Errorf("missing start: %v", err)
	}
	if _, err := p.EnsureWorktree(ctx, "ghost", "x", ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown repo: %v", err)
	}
	if _, err := p.EnsureWorktree(ctx, "core", "Feature/PAY-1", ""); !errors.Is(err, ErrBranchCaseClash) {
		t.Errorf("case clash: %v", err)
	}
	// Checked out somewhere git-mori doesn't manage.
	elsewhere := filepath.Join(t.TempDir(), "manual")
	if err := p.git.AddWorktree(ctx, core, elsewhere, git.AddOptions{Branch: "epic/payments", NewBranch: true, StartPoint: "origin/epic/payments"}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.EnsureWorktree(ctx, "core", "epic/payments", ""); !errors.Is(err, ErrBranchCheckedOut) {
		t.Errorf("checked out elsewhere: %v", err)
	}
	// Something in the way at the worktree path.
	blocker := worktreePath(p.Root(), "ui", "epic/payments")
	os.MkdirAll(blocker, 0o755)
	if _, err := p.EnsureWorktree(ctx, "ui", "epic/payments", ""); err == nil {
		t.Error("folder in the way should be an error")
	}
	_ = remotes
}

func TestSync(t *testing.T) {
	p, remotes := gitProject(t)
	ctx := context.Background()
	rt := t.TempDir()
	if _, err := p.AddRuntime("perf", rt); err != nil {
		t.Fatal(err)
	}
	writeManifest(t, p.Root(), Workspace{Name: "epic", Runtime: "perf",
		Repos: map[string]string{"core": "epic/payments", "ui": "epic/payments"}})
	// feature/local exists nowhere: it must start from the parent's branch.
	writeManifest(t, p.Root(), Workspace{Name: "PAY-1", Parent: "epic",
		Repos: map[string]string{"core": "feature/local"}})

	res, err := p.Sync(ctx, "PAY-1", SyncOptions{Fetch: true})
	if err != nil {
		t.Fatal(err)
	}
	hows := map[string]WorktreeHow{}
	for _, w := range res.Worktrees {
		hows[w.Repo] = w.How
	}
	if !reflect.DeepEqual(hows, map[string]WorktreeHow{"core": HowCreated, "ui": HowTrackedRemote}) {
		t.Fatalf("hows = %v", hows)
	}
	if res.Worktrees[0].StartPoint != "origin/epic/payments" {
		t.Fatalf("core start point = %q", res.Worktrees[0].StartPoint)
	}
	if res.Links.Count(ActionCreated) != 3 { // core, ui, runtime
		t.Fatalf("links = %+v", res.Links)
	}
	// Reading through the workspace works.
	ws := filepath.Join(p.Root(), "ws", "PAY-1")
	if data, err := os.ReadFile(filepath.Join(ws, "ui", "branch.txt")); err != nil || string(data) != "epic/payments\n" {
		t.Fatalf("ui through link: %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(ws, "runtime")); err != nil {
		t.Fatal("runtime link missing")
	}

	// Syncing the parent reuses ui's worktree and creates core's.
	res, err = p.Sync(ctx, "epic", SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range res.Worktrees {
		want := HowExisting
		if w.Repo == "core" {
			want = HowTrackedRemote
		}
		if w.How != want {
			t.Errorf("epic %s: %s, want %s", w.Repo, w.How, want)
		}
	}

	// Worktrees reports who uses what.
	infos, err := p.Worktrees(ctx)
	if err != nil {
		t.Fatal(err)
	}
	used := map[string][]string{}
	for _, wi := range infos {
		if wi.External || wi.Orphan {
			t.Errorf("unexpected %+v", wi)
		}
		used[wi.Repo+":"+wi.Branch] = wi.UsedBy
	}
	want := map[string][]string{
		"core:epic/payments": {"epic"},
		"core:feature/local": {"PAY-1"},
		"ui:epic/payments":   {"PAY-1", "epic"},
	}
	if !reflect.DeepEqual(used, want) {
		t.Fatalf("used = %v", used)
	}

	// PAY-1 switches core back to inherited: feature/local becomes an orphan.
	writeManifest(t, p.Root(), Workspace{Name: "PAY-1", Parent: "epic"})
	if _, err := p.Sync(ctx, "PAY-1", SyncOptions{}); err != nil {
		t.Fatal(err)
	}
	infos, _ = p.Worktrees(ctx)
	for _, wi := range infos {
		if wi.Branch == "feature/local" && !wi.Orphan {
			t.Errorf("feature/local should be an orphan: %+v", wi)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(ws, "core", "branch.txt")); string(data) != "epic/payments\n" {
		t.Errorf("core should now be epic's worktree, got %q", data)
	}

	// A worktree outside .worktrees is external.
	if err := p.git.AddWorktree(ctx, p.bareDir("core"), filepath.Join(t.TempDir(), "x"),
		git.AddOptions{Branch: "feature/PAY-1", NewBranch: true, StartPoint: "origin/feature/PAY-1"}); err != nil {
		t.Fatal(err)
	}
	infos, _ = p.Worktrees(ctx)
	external := 0
	for _, wi := range infos {
		if wi.External {
			external++
		}
	}
	if external != 1 {
		t.Errorf("external = %d", external)
	}
	_ = remotes
}

func TestSyncCollectsErrors(t *testing.T) {
	p, _ := gitProject(t)
	ctx := context.Background()
	// ui has no "only-core" branch and the start point doesn't exist in ui.
	writeManifest(t, p.Root(), Workspace{Name: "base", Repos: map[string]string{"core": "feature/PAY-1", "ui": "feature/PAY-1"}})
	writeManifest(t, p.Root(), Workspace{Name: "child", Parent: "base", Repos: map[string]string{"ui": "feature/x"}})
	// Make base's ui branch unusable as a start point: it doesn't exist in ui's remote.
	res, err := p.Sync(ctx, "child", SyncOptions{})
	if !errors.Is(err, ErrNoStartPoint) {
		t.Fatalf("want ErrNoStartPoint, got %v", err)
	}
	// core still got its worktree and link.
	if res.Worktrees[0].Repo != "core" || res.Worktrees[0].Err != nil {
		t.Fatalf("core = %+v", res.Worktrees[0])
	}
	if res.Links.Count(ActionCreated) != 1 || res.Links.Count(ActionMissing) != 1 {
		t.Fatalf("links = %+v", res.Links)
	}
}
