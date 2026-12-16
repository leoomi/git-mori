package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRmAndPrune(t *testing.T) {
	root, p := cliProject(t)
	mustRunT(t, append(p, "new", "epic", "--repo", "ui=epic/payments", "--no-fetch")...)
	mustRunT(t, append(p, "new", "PAY-1", "--parent", "epic", "--repo", "core=feature/PAY-1", "--use", "--no-fetch")...)

	if _, errOut, code := run(t, append(p, "rm", "epic")...); code == 0 || !strings.Contains(errOut, "PAY-1") {
		t.Fatalf("rm parent: code=%d err=%q", code, errOut)
	}
	os.WriteFile(filepath.Join(root, ".worktrees", "core", "feature+PAY-1", "wip.txt"), []byte("x"), 0o644)
	out, errOut := mustRunT(t, append(p, "rm", "PAY-1")...)
	if !strings.Contains(out, "current is now unset") || !strings.Contains(errOut, "uncommitted changes") {
		t.Fatalf("rm: out=%q err=%q", out, errOut)
	}
	mustRunT(t, append(p, "rm", "epic")...)

	out, _ = mustRunT(t, append(p, "prune", "--dry-run")...)
	if !strings.Contains(out, "would remove ui epic/payments") || !strings.Contains(out, "kept    core feature/PAY-1") {
		t.Fatalf("dry run:\n%s", out)
	}
	out, _ = mustRunT(t, append(p, "prune")...)
	if !strings.Contains(out, "removed ui epic/payments") {
		t.Fatalf("prune:\n%s", out)
	}
	out, _ = mustRunT(t, append(p, "prune", "--force")...)
	if !strings.Contains(out, "discarded: uncommitted changes") {
		t.Fatalf("prune --force:\n%s", out)
	}
	out, _ = mustRunT(t, append(p, "prune")...)
	if !strings.Contains(out, "Nothing to remove") {
		t.Fatalf("prune again:\n%s", out)
	}
}
