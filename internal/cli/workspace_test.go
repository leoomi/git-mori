package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leoomi/git-mori/internal/gittest"
)

// cliProject creates a project with repos core and ui via the CLI and
// returns the --project args.
func cliProject(t *testing.T) (root string, p []string) {
	t.Helper()
	gittest.Isolate(t)
	root = filepath.Join(t.TempDir(), "proj")
	core := gittest.NewRemote(t, "develop", "epic/payments", "feature/PAY-1")
	ui := gittest.NewRemote(t, "develop", "epic/payments")
	mustRunT(t, "init", root, "--base-branch", "develop")
	p = []string{"--project", root}
	mustRunT(t, append(p, "repo", "add", "core", core)...)
	mustRunT(t, append(p, "repo", "add", "ui", ui)...)
	return root, p
}

func mustRunT(t *testing.T, args ...string) (stdout, stderr string) {
	t.Helper()
	out, errOut, code := run(t, args...)
	if code != 0 {
		t.Fatalf("%v: code=%d out=%q err=%q", args, code, out, errOut)
	}
	return out, errOut
}

func TestWorkspaceCommands(t *testing.T) {
	root, p := cliProject(t)
	rt := t.TempDir()
	mustRunT(t, append(p, "runtime", "add", "perf", rt)...)

	out, _ := mustRunT(t, append(p, "new", "epic", "--runtime", "perf", "--repo", "core=epic/payments", "--repo", "ui=epic/payments")...)
	if !strings.Contains(out, "3 created") || !strings.Contains(out, "tracking remote branch") {
		t.Fatalf("new epic: %q", out)
	}
	out, _ = mustRunT(t, append(p, "new", "PAY-2", "--parent", "epic", "--repo", "core=feature/PAY-2", "--use", "--no-fetch")...)
	if !strings.Contains(out, "new local branch from origin/epic/payments") || !strings.Contains(out, "current -> PAY-2") {
		t.Fatalf("new PAY-2: %q", out)
	}
	if out, _ := mustRunT(t, append(p, "use")...); strings.TrimSpace(out) != "PAY-2" {
		t.Fatalf("use: %q", out)
	}

	// Bad input.
	for _, args := range [][]string{
		{"new", "x", "--repo", "core"},
		{"new", "x", "--repo", "core=a", "--repo", "core=b"},
		{"new", "epic"},
		{"set", "ghost", "core", "x"},
	} {
		if _, _, code := run(t, append(p, args...)...); code == 0 {
			t.Errorf("%v should fail", args)
		}
	}

	// set / unset with a dirty worktree left behind.
	mustRunT(t, append(p, "set", "PAY-2", "ui", "develop", "--no-fetch")...)
	wt := filepath.Join(root, ".worktrees", "core", "feature+PAY-2")
	os.WriteFile(filepath.Join(wt, "wip.txt"), []byte("x"), 0o644)
	_, errOut := mustRunT(t, append(p, "unset", "PAY-2", "core")...)
	if !strings.Contains(errOut, "uncommitted changes") {
		t.Fatalf("unset warning: %q", errOut)
	}

	// exclude / include.
	mustRunT(t, append(p, "exclude", "PAY-2", "ui")...)
	if _, err := os.Lstat(filepath.Join(root, "ws", "PAY-2", "ui")); err == nil {
		t.Fatal("ui still linked after exclude")
	}
	mustRunT(t, append(p, "include", "PAY-2", "ui", "--no-fetch")...)
	if _, err := os.Stat(filepath.Join(root, "ws", "PAY-2", "ui")); err != nil {
		t.Fatal("ui not linked after include")
	}

	// runtime set.
	rt2 := t.TempDir()
	mustRunT(t, append(p, "runtime", "add", "other", rt2)...)
	mustRunT(t, append(p, "runtime", "set", "PAY-2", "other")...)
	mustRunT(t, append(p, "runtime", "set", "PAY-2", "-")...)
	if _, _, code := run(t, append(p, "runtime", "rm", "perf")...); code == 0 {
		t.Fatal("runtime in use must not be removable")
	}
}
