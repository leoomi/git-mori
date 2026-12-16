package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRelinkCommand(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) {
		path := filepath.Join(root, filepath.FromSlash(rel))
		os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("mori.toml", "[project]\nbase_branch='main'\n[repos.core]\nurl='u'\n")
	write("ws/a/.mori.toml", "[repos]\ncore='feature/a'\n")
	write("ws/b/.mori.toml", "")
	os.MkdirAll(filepath.Join(root, ".worktrees", "core", "feature+a"), 0o755)

	out, errOut, code := run(t, "--project", root, "relink", "a")
	if code != 0 || !strings.Contains(out, "a (") || !strings.Contains(out, "1 created") {
		t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
	}

	// b's worktree (core on main) is missing: reported, not an error.
	out, _, code = run(t, "--project", root, "relink", "--all")
	if code != 0 || !strings.Contains(out, "missing") || !strings.Contains(out, "1 unchanged") {
		t.Fatalf("code=%d out=%q", code, out)
	}

	_, errOut, code = run(t, "--project", root, "relink", "ghost")
	if code == 0 || !strings.Contains(errOut, "ghost") {
		t.Fatalf("code=%d err=%q", code, errOut)
	}

	// A real folder in the way: details printed once, non-zero exit.
	os.RemoveAll(filepath.Join(root, "ws", "a", "core"))
	os.MkdirAll(filepath.Join(root, "ws", "a", "core"), 0o755)
	out, errOut, code = run(t, "--project", root, "relink", "a")
	if code == 0 || !strings.Contains(out, "failed") || strings.Contains(errOut, "real file") {
		t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
	}
}
