package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leoomi/git-mori/internal/gittest"
)

func TestRelinkCommand(t *testing.T) {
	gittest.Isolate(t)
	root := filepath.Join(t.TempDir(), "proj")
	remote := gittest.NewRemote(t, "main", "feature/a")
	write := func(rel, content string) {
		path := filepath.Join(root, filepath.FromSlash(rel))
		os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, e, code := run(t, "init", root, "--base-branch", "main"); code != 0 {
		t.Fatal(e)
	}
	if _, e, code := run(t, "--project", root, "repo", "add", "core", remote); code != 0 {
		t.Fatal(e)
	}
	write("ws/a/.mori.toml", "[repos]\ncore='feature/a'\n")
	write("ws/b/.mori.toml", "[repos]\ncore='feature/b'\n")

	out, errOut, code := run(t, "--project", root, "relink", "a")
	if code != 0 || !strings.Contains(out, "1 created") || !strings.Contains(out, "tracking remote branch") {
		t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
	}

	out, _, code = run(t, "--project", root, "relink", "--all", "--fetch")
	if code != 0 || !strings.Contains(out, "a (") || !strings.Contains(out, "new local branch from origin/main") {
		t.Fatalf("code=%d out=%q", code, out)
	}

	_, errOut, code = run(t, "--project", root, "relink", "ghost")
	if code == 0 || !strings.Contains(errOut, "ghost") {
		t.Fatalf("code=%d err=%q", code, errOut)
	}

	// A real folder in the way: details printed once, non-zero exit.
	os.Remove(filepath.Join(root, "ws", "a", "core"))
	os.MkdirAll(filepath.Join(root, "ws", "a", "core"), 0o755)
	out, errOut, code = run(t, "--project", root, "relink", "a")
	if code == 0 || !strings.Contains(out, "failed") || strings.Contains(errOut, "real file") {
		t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
	}
}
