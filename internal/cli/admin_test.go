package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/leoomi/git-mori/internal/gittest"
)

func TestAdminCommands(t *testing.T) {
	gittest.Isolate(t)
	root := filepath.Join(t.TempDir(), "proj")
	remote := gittest.NewRemote(t, "develop", "feature/x")

	mustRun := func(args ...string) string {
		t.Helper()
		out, errOut, code := run(t, args...)
		if code != 0 {
			t.Fatalf("%v: code=%d out=%q err=%q", args, code, out, errOut)
		}
		return out
	}

	if _, errOut, code := run(t, "init", root); code == 0 || !strings.Contains(errOut, "base-branch") {
		t.Fatalf("init without --base-branch: code=%d err=%q", code, errOut)
	}
	out := mustRun("init", root, "--base-branch", "develop")
	if !strings.Contains(out, "base branch develop") || !strings.Contains(out, "Links:") {
		t.Fatalf("init out = %q", out)
	}

	p := []string{"--project", root}
	mustRun(append(p, "repo", "add", "core", remote)...)
	out = mustRun(append(p, "repo", "ls")...)
	if !strings.Contains(out, "core") || !strings.Contains(out, remote) {
		t.Fatalf("repo ls = %q", out)
	}

	rt := t.TempDir()
	mustRun(append(p, "runtime", "add", "main", rt)...)
	_, errOut, _ := run(t, append(p, "runtime", "add", "later", filepath.Join(rt, "nope"))...)
	if !strings.Contains(errOut, "does not exist") {
		t.Fatalf("missing runtime warning: %q", errOut)
	}
	out = mustRun(append(p, "runtime", "ls")...)
	if !strings.Contains(out, "main") || !strings.Contains(out, "(missing)") {
		t.Fatalf("runtime ls = %q", out)
	}
	mustRun(append(p, "runtime", "rm", "later")...)
	mustRun(append(p, "repo", "rm", "core")...)
	out = mustRun(append(p, "repo", "ls")...)
	if !strings.Contains(out, "No repos") {
		t.Fatalf("repo ls after rm = %q", out)
	}
}
