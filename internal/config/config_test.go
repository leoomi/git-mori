package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadProject(t *testing.T) {
	dir := t.TempDir()
	path := writeFile(t, dir, ProjectFile, `
[project]
base_branch = "develop"

[repos.core]
url = "git@host:org/core.git"

[runtimes.perf]
path = 'D:\runtimes\perf'
`)
	p, err := LoadProject(path)
	if err != nil {
		t.Fatal(err)
	}
	if p.Project.BaseBranch != "develop" {
		t.Errorf("base_branch = %q", p.Project.BaseBranch)
	}
	if p.Project.Remote != DefaultRemote {
		t.Errorf("remote default = %q", p.Project.Remote)
	}
	if p.Links.Mode != LinkModeAuto {
		t.Errorf("links.mode default = %q", p.Links.Mode)
	}
	if p.Repos["core"].URL != "git@host:org/core.git" {
		t.Errorf("repos = %+v", p.Repos)
	}
	if p.Runtimes["perf"].Path != `D:\runtimes\perf` {
		t.Errorf("runtimes = %+v", p.Runtimes)
	}
}

func TestLoadProjectInvalid(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    []string // substrings expected in the error
	}{
		{"missing base branch", `[project]`, []string{"base_branch is required"}},
		{"bad link mode", "[project]\nbase_branch='main'\n[links]\nmode='hardlink'", []string{`links.mode "hardlink"`}},
		{"repo without url", "[project]\nbase_branch='main'\n[repos.core]\nurl=''", []string{"repos.core.url"}},
		{"runtime without path", "[project]\nbase_branch='main'\n[runtimes.x]\npath=''", []string{"runtimes.x.path"}},
		{"multiple problems", "[project]\n[repos.a]\nurl=''", []string{"base_branch", "repos.a.url"}},
		{"unknown field", "[project]\nbase_branch='main'\nbranch_template='x'", []string{"branch_template"}},
		{"syntax error", "[project\n", []string{ProjectFile}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeFile(t, t.TempDir(), ProjectFile, tt.content)
			_, err := LoadProject(path)
			if err == nil {
				t.Fatal("expected error")
			}
			for _, w := range tt.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not mention %q", err, w)
				}
			}
		})
	}
}

func TestLoadProjectMissingFile(t *testing.T) {
	_, err := LoadProject(filepath.Join(t.TempDir(), ProjectFile))
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("want ErrNotExist, got %v", err)
	}
}

func TestProjectRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), ProjectFile)
	in := &Project{
		Project:  ProjectSection{BaseBranch: "master", Remote: "upstream"},
		Links:    LinksSection{Mode: LinkModeJunction},
		Repos:    map[string]Repo{"core": {URL: "u1"}, "ui": {URL: "u2"}},
		Runtimes: map[string]Runtime{"main": {Path: `C:\proj\rt`}},
	}
	if err := SaveProject(path, in); err != nil {
		t.Fatal(err)
	}
	out, err := LoadProject(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(in, out) {
		t.Fatalf("round trip mismatch\n in: %+v\nout: %+v", in, out)
	}
	// No temp files left behind.
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Errorf("expected only %s, got %d entries", ProjectFile, len(entries))
	}
}

func TestSaveProjectRejectsInvalid(t *testing.T) {
	path := filepath.Join(t.TempDir(), ProjectFile)
	err := SaveProject(path, &Project{})
	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("want ValidationError, got %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Error("invalid config must not be written")
	}
}

func TestManifestRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), ManifestFile)
	in := &Manifest{
		Parent:  "epic-payments",
		Runtime: "perf",
		Exclude: []string{"tools"},
		Repos:   map[string]string{"core": "feature/PAY-123"},
	}
	if err := SaveManifest(path, in); err != nil {
		t.Fatal(err)
	}
	out, err := LoadManifest(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(in, out) {
		t.Fatalf("round trip mismatch\n in: %+v\nout: %+v", in, out)
	}
}

func TestEmptyManifest(t *testing.T) {
	path := filepath.Join(t.TempDir(), ManifestFile)
	if err := SaveManifest(path, &Manifest{}); err != nil {
		t.Fatal(err)
	}
	m, err := LoadManifest(path)
	if err != nil {
		t.Fatal(err)
	}
	if m.Parent != "" || len(m.Repos) != 0 || len(m.Exclude) != 0 {
		t.Errorf("expected empty manifest, got %+v", m)
	}
}

func TestManifestInvalid(t *testing.T) {
	tests := []struct {
		name, content, want string
	}{
		{"empty branch", "[repos]\ncore=''", "repos.core"},
		{"duplicate exclude", "exclude=['a','a']", `"a" listed twice`},
		{"empty exclude", "exclude=['']", "empty repo name"},
		{"unknown field", "parnet='x'", "parnet"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeFile(t, t.TempDir(), ManifestFile, tt.content)
			_, err := LoadManifest(path)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("want error mentioning %q, got %v", tt.want, err)
			}
		})
	}
}
