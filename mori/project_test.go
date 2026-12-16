package mori

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/leoomi/git-mori/internal/config"
)

const minimalConfig = `
[project]
base_branch = "develop"

[repos.ui]
url = "u2"
[repos.core]
url = "u1"

[runtimes.perf]
path = "/rt/perf"
`

// newProject creates a project root with a minimal mori.toml.
func newProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, config.ProjectFile), []byte(minimalConfig), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func samePath(t *testing.T, got, want string) {
	t.Helper()
	// Resolve symlinks (e.g. macOS /var -> /private/var) before comparing.
	g, err1 := filepath.EvalSymlinks(got)
	w, err2 := filepath.EvalSymlinks(want)
	if err1 != nil || err2 != nil || g != w {
		t.Fatalf("path = %q, want %q", got, want)
	}
}

func TestFindFromRoot(t *testing.T) {
	root := newProject(t)
	p, err := Find(root)
	if err != nil {
		t.Fatal(err)
	}
	samePath(t, p.Root(), root)
	if p.BaseBranch() != "develop" || p.Remote() != "origin" || p.LinkModeSetting() != LinkModeAuto {
		t.Errorf("unexpected settings: %q %q %q", p.BaseBranch(), p.Remote(), p.LinkModeSetting())
	}
}

func TestFindFromSubdirectory(t *testing.T) {
	root := newProject(t)
	deep := filepath.Join(root, "ws", "PAY-123", "core", "src")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := Find(deep)
	if err != nil {
		t.Fatal(err)
	}
	samePath(t, p.Root(), root)
}

func TestFindNotFound(t *testing.T) {
	_, err := Find(t.TempDir())
	if !errors.Is(err, ErrProjectNotFound) {
		t.Fatalf("want ErrProjectNotFound, got %v", err)
	}
}

func TestFindInvalidConfig(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, config.ProjectFile), []byte("[project]\n"), 0o644)
	_, err := Find(root)
	var ve *config.ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("want ValidationError, got %v", err)
	}
}

func TestOpenMissing(t *testing.T) {
	_, err := Open(t.TempDir())
	if !errors.Is(err, ErrProjectNotFound) {
		t.Fatalf("want ErrProjectNotFound, got %v", err)
	}
}

func TestLocateOrder(t *testing.T) {
	explicit := newProject(t)
	fromEnv := newProject(t)
	fromCwd := newProject(t)

	t.Setenv(EnvProject, fromEnv)
	p, err := Locate(explicit, fromCwd)
	if err != nil {
		t.Fatal(err)
	}
	samePath(t, p.Root(), explicit)

	p, err = Locate("", fromCwd)
	if err != nil {
		t.Fatal(err)
	}
	samePath(t, p.Root(), fromEnv)

	t.Setenv(EnvProject, "")
	p, err = Locate("", fromCwd)
	if err != nil {
		t.Fatal(err)
	}
	samePath(t, p.Root(), fromCwd)
}

func TestReposAndRuntimesSorted(t *testing.T) {
	p, err := Open(newProject(t))
	if err != nil {
		t.Fatal(err)
	}
	wantRepos := []Repo{{"core", "u1"}, {"ui", "u2"}}
	if got := p.Repos(); !reflect.DeepEqual(got, wantRepos) {
		t.Errorf("Repos() = %v", got)
	}
	wantRT := []Runtime{{"perf", "/rt/perf"}}
	if got := p.Runtimes(); !reflect.DeepEqual(got, wantRT) {
		t.Errorf("Runtimes() = %v", got)
	}
}

func TestWorkspaces(t *testing.T) {
	root := newProject(t)
	p, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	// No ws/ directory yet.
	if ws, err := p.Workspaces(); err != nil || len(ws) != 0 {
		t.Fatalf("Workspaces() = %v, %v", ws, err)
	}

	write := func(name string, m *config.Manifest) {
		dir := filepath.Join(root, config.WorkspacesDir, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := config.SaveManifest(filepath.Join(dir, config.ManifestFile), m); err != nil {
			t.Fatal(err)
		}
	}
	write("epic-payments", &config.Manifest{Runtime: "perf", Repos: map[string]string{"core": "epic/payments"}})
	write("PAY-123", &config.Manifest{Parent: "epic-payments", Exclude: []string{"ui"}, Repos: map[string]string{"core": "feature/PAY-123"}})
	os.MkdirAll(filepath.Join(root, config.WorkspacesDir, "stray"), 0o755) // no manifest: ignored

	ws, err := p.Workspaces()
	if err != nil {
		t.Fatal(err)
	}
	want := []Workspace{
		{Name: "PAY-123", Parent: "epic-payments", Exclude: []string{"ui"}, Repos: map[string]string{"core": "feature/PAY-123"}},
		{Name: "epic-payments", Runtime: "perf", Repos: map[string]string{"core": "epic/payments"}},
	}
	if !reflect.DeepEqual(ws, want) {
		t.Fatalf("Workspaces() =\n%+v\nwant\n%+v", ws, want)
	}

	one, err := p.Workspace("PAY-123")
	if err != nil || !reflect.DeepEqual(one, want[0]) {
		t.Fatalf("Workspace() = %+v, %v", one, err)
	}
	if _, err := p.Workspace("nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestOpenRejectsBadNames(t *testing.T) {
	root := t.TempDir()
	cfg := "[project]\nbase_branch='main'\n[repos.runtime]\nurl='u'\n[runtimes.CON]\npath='p'\n"
	os.WriteFile(filepath.Join(root, config.ProjectFile), []byte(cfg), 0o644)
	_, err := Open(root)
	var ve *config.ValidationError
	if !errors.As(err, &ve) || len(ve.Problems) != 2 {
		t.Fatalf("want 2 problems, got %v", err)
	}
}
