package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMaintenanceCommands(t *testing.T) {
	root, p := cliProject(t)
	mustRunT(t, append(p, "new", "a", "--repo", "core=feature/PAY-1", "--use", "--no-fetch")...)

	out, _ := mustRunT(t, append(p, "fetch")...)
	if !strings.Contains(out, "Fetch complete") {
		t.Fatalf("fetch: %q", out)
	}

	out, _ = mustRunT(t, append(p, "exec", "a", "--", "git", "branch", "--show-current")...)
	if !strings.Contains(out, "==> core (feature/PAY-1)") || !strings.Contains(out, "==> ui (develop)") {
		t.Fatalf("exec: %q", out)
	}
	out, _ = mustRunT(t, append(p, "exec", "--own", "--", "git", "status", "--short")...) // current workspace
	if strings.Contains(out, "==> ui") {
		t.Fatalf("exec --own ran in ui: %q", out)
	}
	if _, errOut, code := run(t, append(p, "exec", "a", "--", "git", "rev-parse", "--verify", "--quiet", "nope")...); code == 0 || !strings.Contains(errOut, "failed: core") {
		t.Fatalf("failing exec: code=%d err=%q", code, errOut)
	}
	if _, _, code := run(t, append(p, "exec", "a", "git", "status")...); code == 0 {
		t.Fatal("exec without -- should fail")
	}

	out, _ = mustRunT(t, append(p, "doctor")...)
	if !strings.Contains(out, "No problems found") {
		t.Fatalf("doctor: %q", out)
	}
	os.Remove(filepath.Join(root, "ws", "a", "ui"))
	out, _, code := run(t, append(p, "doctor")...)
	if code == 0 || !strings.Contains(out, "ui: link missing") || !strings.Contains(out, "doctor --fix") {
		t.Fatalf("doctor broken: code=%d %q", code, out)
	}
	out, _ = mustRunT(t, append(p, "doctor", "--fix")...)
	if !strings.Contains(out, "fixed") {
		t.Fatalf("doctor --fix: %q", out)
	}
}
