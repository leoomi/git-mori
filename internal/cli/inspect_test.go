package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInspectCommands(t *testing.T) {
	root, p := cliProject(t)
	if out, _ := mustRunT(t, append(p, "ls")...); !strings.Contains(out, "No workspaces") {
		t.Fatalf("empty ls: %q", out)
	}
	mustRunT(t, append(p, "runtime", "add", "perf", t.TempDir())...)
	mustRunT(t, append(p, "new", "epic", "--runtime", "perf", "--repo", "ui=epic/payments", "--no-fetch")...)
	mustRunT(t, append(p, "new", "PAY-1", "--parent", "epic", "--repo", "core=feature/PAY-1", "--use", "--no-fetch")...)
	os.WriteFile(filepath.Join(root, ".worktrees", "core", "feature+PAY-1", "wip.txt"), []byte("x"), 0o644)

	out, _ := mustRunT(t, append(p, "status")...) // falls back to current
	for _, want := range []string{"Workspace PAY-1 (current), parent epic", "Runtime: perf", "(from epic)",
		"feature/PAY-1", "1 untracked", "epic/payments", "epic"} {
		if !strings.Contains(out, want) {
			t.Errorf("status missing %q:\n%s", want, out)
		}
	}

	out, _ = mustRunT(t, append(p, "ls")...)
	if !strings.Contains(out, "* ") || !strings.Contains(out, "  PAY-1") || !strings.Contains(out, "perf (inherited)") {
		t.Fatalf("ls:\n%s", out)
	}

	mustRunT(t, append(p, "unset", "PAY-1", "core")...)
	out, _ = mustRunT(t, append(p, "worktrees")...)
	if !strings.Contains(out, "unused") || !strings.Contains(out, "base") || !strings.Contains(out, "PAY-1, epic") {
		t.Fatalf("worktrees:\n%s", out)
	}

	if _, _, code := run(t, append(p, "status", "ghost")...); code == 0 {
		t.Fatal("status ghost should fail")
	}
}
