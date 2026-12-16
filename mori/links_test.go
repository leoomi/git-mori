package mori

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/leoomi/git-mori/internal/config"
	"github.com/leoomi/git-mori/internal/fsx"
)

// linkModes are the modes to exercise on this OS.
func linkModes() []string {
	if runtime.GOOS == "windows" {
		return []string{"auto", "junction"}
	}
	return []string{"auto"}
}

// diskProject writes a project with repos core/ui/tools, a runtime folder,
// and the given workspaces. Worktree folders are faked with mkdir.
func diskProject(t *testing.T, mode string, ws ...Workspace) *Project {
	t.Helper()
	root := t.TempDir()
	rt := filepath.Join(root, "rt-perf")
	mustMkdir(t, rt)
	cfg := &config.Project{
		Project: config.ProjectSection{BaseBranch: "develop"},
		Links:   config.LinksSection{Mode: config.LinkMode(mode)},
		Repos: map[string]config.Repo{
			"core": {URL: "u"}, "ui": {URL: "u"}, "tools": {URL: "u"},
		},
		Runtimes: map[string]config.Runtime{"perf": {Path: rt}},
	}
	if err := config.SaveProject(filepath.Join(root, config.ProjectFile), cfg); err != nil {
		t.Fatal(err)
	}
	for _, w := range ws {
		writeManifest(t, root, w)
	}
	p, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func writeManifest(t *testing.T, root string, w Workspace) {
	t.Helper()
	dir := filepath.Join(root, config.WorkspacesDir, w.Name)
	mustMkdir(t, dir)
	m := &config.Manifest{Parent: w.Parent, Runtime: w.Runtime, Exclude: w.Exclude, Repos: w.Repos}
	if err := config.SaveManifest(filepath.Join(dir, config.ManifestFile), m); err != nil {
		t.Fatal(err)
	}
}

func mustMkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}

// fakeWorktrees creates the worktree folders a workspace resolves to, each
// holding a marker file naming its branch.
func fakeWorktrees(t *testing.T, p *Project, name string) {
	t.Helper()
	r, err := p.Resolve(name)
	if err != nil {
		t.Fatal(err)
	}
	for _, rr := range r.Repos {
		mustMkdir(t, rr.Worktree)
		os.WriteFile(filepath.Join(rr.Worktree, "BRANCH"), []byte(rr.Branch), 0o644)
	}
}

func actions(res ApplyResult) map[string]LinkAction {
	out := map[string]LinkAction{}
	for _, c := range res.Changes {
		out[filepath.Base(c.Path)] = c.Action
	}
	return out
}

func readBranch(t *testing.T, p *Project, ws, repo string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(p.Root(), config.WorkspacesDir, ws, repo, "BRANCH"))
	if err != nil {
		t.Fatalf("read through %s/%s: %v", ws, repo, err)
	}
	return string(data)
}

func TestRelinkLifecycle(t *testing.T) {
	for _, mode := range linkModes() {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			p := diskProject(t, mode, epic, pay)
			typ, reason, err := p.ActiveLinkType()
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("link type %s (%s)", typ, reason)
			fakeWorktrees(t, p, "PAY-1")

			// First run creates everything.
			res, err := p.Relink(ctx, "PAY-1")
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]LinkAction{"core": ActionCreated, "ui": ActionCreated, "tools": ActionCreated, "runtime": ActionCreated}
			if got := actions(res); fmt.Sprint(got) != fmt.Sprint(want) {
				t.Fatalf("actions = %v", got)
			}
			if readBranch(t, p, "PAY-1", "core") != "feature/PAY-1" || readBranch(t, p, "PAY-1", "ui") != "epic/payments" {
				t.Fatal("links point at the wrong worktrees")
			}
			if k, _ := fsx.LinkKind(filepath.Join(p.Root(), "ws", "PAY-1", "core")); linkTypeOf(k) != typ {
				t.Fatalf("link kind %v, want %v", k, typ)
			}

			// Second run changes nothing.
			res, err = p.Relink(ctx, "PAY-1")
			if err != nil || res.Count(ActionUnchanged) != 4 {
				t.Fatalf("second run: %v, %v", actions(res), err)
			}

			// A user file in the workspace folder is left alone.
			notes := filepath.Join(p.Root(), "ws", "PAY-1", "notes.txt")
			os.WriteFile(notes, []byte("mine"), 0o644)

			// Change the manifest: own ui branch, exclude tools.
			writeManifest(t, p.Root(), Workspace{Name: "PAY-1", Parent: "epic",
				Repos: map[string]string{"core": "feature/PAY-1", "ui": "feature/PAY-1"}, Exclude: []string{"tools"}})
			fakeWorktrees(t, p, "PAY-1")
			res, err = p.Relink(ctx, "PAY-1")
			if err != nil {
				t.Fatal(err)
			}
			want = map[string]LinkAction{"core": ActionUnchanged, "ui": ActionUpdated, "tools": ActionRemoved, "runtime": ActionUnchanged}
			if got := actions(res); fmt.Sprint(got) != fmt.Sprint(want) {
				t.Fatalf("actions = %v", got)
			}
			if readBranch(t, p, "PAY-1", "ui") != "feature/PAY-1" {
				t.Fatal("ui not re-pointed")
			}
			if _, err := os.Stat(notes); err != nil {
				t.Fatal("user file removed")
			}
			// The old ui worktree is untouched.
			if _, err := os.Stat(filepath.Join(p.Root(), ".worktrees", "ui", "epic+payments", "BRANCH")); err != nil {
				t.Fatal("old worktree content deleted")
			}
		})
	}
}

func TestRelinkMissingAndBlocked(t *testing.T) {
	ctx := context.Background()
	p := diskProject(t, "auto", pay, epic)
	// Only core's worktree exists; ui and tools are missing.
	r, _ := p.Resolve("PAY-1")
	core, _ := r.Repo("core")
	mustMkdir(t, core.Worktree)
	// A real folder sits where the runtime link should go.
	mustMkdir(t, filepath.Join(p.Root(), "ws", "PAY-1", "runtime"))

	res, err := p.Relink(ctx, "PAY-1")
	if !errors.Is(err, ErrNotLink) {
		t.Fatalf("want ErrNotLink in error, got %v", err)
	}
	want := map[string]LinkAction{"core": ActionCreated, "ui": ActionMissing, "tools": ActionMissing, "runtime": ActionFailed}
	if got := actions(res); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("actions = %v", got)
	}
	if fi, err := os.Lstat(filepath.Join(p.Root(), "ws", "PAY-1", "runtime")); err != nil || !fi.IsDir() {
		t.Fatal("real folder must be left in place")
	}
}

func TestRelinkAll(t *testing.T) {
	ctx := context.Background()
	p := diskProject(t, "auto", epic, pay)
	fakeWorktrees(t, p, "epic")
	fakeWorktrees(t, p, "PAY-1")
	results, err := p.RelinkAll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 || results[0].Count(ActionCreated) != 4 || results[1].Count(ActionCreated) != 4 {
		t.Fatalf("results = %+v", results)
	}
	// Both workspaces share the ui worktree of epic/payments.
	if readBranch(t, p, "epic", "ui") != readBranch(t, p, "PAY-1", "ui") {
		t.Fatal("ui should be shared")
	}
}

func TestLinkModeSettings(t *testing.T) {
	p := diskProject(t, "symlink")
	if typ, _, err := p.ActiveLinkType(); err != nil || typ != LinkSymlink {
		t.Fatalf("symlink mode: %v %v", typ, err)
	}
	p = diskProject(t, "junction")
	typ, _, err := p.ActiveLinkType()
	if runtime.GOOS == "windows" {
		if err != nil || typ != LinkJunction {
			t.Fatalf("junction mode: %v %v", typ, err)
		}
	} else if !errors.Is(err, ErrJunctionUnsupported) {
		t.Fatalf("junction mode on %s: want ErrJunctionUnsupported, got %v", runtime.GOOS, err)
	}
}

func TestWorkspaceAt(t *testing.T) {
	p := diskProject(t, "auto", epic, pay)
	fakeWorktrees(t, p, "PAY-1")
	if _, err := p.Relink(context.Background(), "PAY-1"); err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(p.Root(), "ws")
	tests := map[string]string{
		filepath.Join(ws, "PAY-1"):              "PAY-1",
		filepath.Join(ws, "PAY-1", "core"):      "PAY-1",
		filepath.Join(ws, "epic", "deep", "er"): "epic",
		ws:                                      "",
		p.Root():                                "",
		filepath.Join(ws, "ghost"):              "",
	}
	for path, want := range tests {
		got, ok := p.WorkspaceAt(path)
		if got != want || ok != (want != "") {
			t.Errorf("WorkspaceAt(%s) = %q, %v; want %q", path, got, ok, want)
		}
	}
}
