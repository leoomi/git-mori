package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leoomi/git-mori/mori"
)

func run(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	var out, errb bytes.Buffer
	code = Execute(context.Background(), args, &out, &errb)
	return out.String(), errb.String(), code
}

func TestVersion(t *testing.T) {
	out, _, code := run(t, "version")
	if code != 0 || !strings.Contains(out, "git-mori "+Version) {
		t.Fatalf("code=%d out=%q", code, out)
	}
}

func TestUnknownCommand(t *testing.T) {
	_, errOut, code := run(t, "frobnicate")
	if code == 0 || !strings.Contains(errOut, "unknown command") {
		t.Fatalf("code=%d stderr=%q", code, errOut)
	}
}

func TestLoadProjectFlag(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "mori.toml"), []byte("[project]\nbase_branch='main'\n"), 0o644)
	t.Setenv(mori.EnvProject, "")

	a := &app{projectFlag: root}
	p, err := a.loadProject()
	if err != nil {
		t.Fatal(err)
	}
	if p.BaseBranch() != "main" {
		t.Errorf("BaseBranch = %q", p.BaseBranch())
	}

	a = &app{projectFlag: t.TempDir()}
	if _, err := a.loadProject(); err == nil {
		t.Error("expected error for directory without mori.toml")
	}
}
