// Package mori is the public library behind git-mori: a multi-repo git
// worktree manager. The CLI, a future TUI and other tools are thin layers
// over this package. It never prints, prompts or exits the process.
package mori

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/leoomi/git-mori/internal/config"
	"github.com/leoomi/git-mori/internal/git"
	"github.com/leoomi/git-mori/internal/names"
)

// EnvProject names the environment variable that overrides project discovery.
const EnvProject = "MORI_PROJECT"

var (
	// ErrProjectNotFound is returned when no mori.toml is found.
	ErrProjectNotFound = errors.New("not inside a git-mori project (no " + config.ProjectFile + " found)")
	// ErrNotFound is returned when a named repo, runtime or workspace does not exist.
	ErrNotFound = errors.New("not found")
)

// Project is an opened git-mori project.
type Project struct {
	root    string
	cfg     *config.Project
	links   linkState
	git     *git.Runner
	version gitVersionState
}

// Find searches start and its parent directories for mori.toml and opens
// the first project found.
func Find(start string) (*Project, error) {
	dir, err := filepath.Abs(start)
	if err != nil {
		return nil, err
	}
	for {
		_, err := os.Stat(filepath.Join(dir, config.ProjectFile))
		if err == nil {
			return Open(dir)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil, ErrProjectNotFound
		}
		dir = parent
	}
}

// Locate opens a project using the standard lookup order: an explicit
// path if given, else $MORI_PROJECT, else Find from cwd.
func Locate(explicit, cwd string) (*Project, error) {
	if explicit != "" {
		return Open(explicit)
	}
	if env := os.Getenv(EnvProject); env != "" {
		return Open(env)
	}
	return Find(cwd)
}

// Open opens the project whose mori.toml is in root.
func Open(root string) (*Project, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	// Use the canonical path (no symlinks, no Windows 8.3 short names), the
	// same form git prints, so paths from git compare equal to ours.
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	cfg, err := config.LoadProject(filepath.Join(abs, config.ProjectFile))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%s: %w", abs, ErrProjectNotFound)
		}
		return nil, err
	}
	var probs []string
	for name := range cfg.Repos {
		if err := names.Validate(names.Repo, name); err != nil {
			probs = append(probs, err.Error())
		}
	}
	lower := map[string]string{}
	for name := range cfg.Repos {
		if other, ok := lower[strings.ToLower(name)]; ok {
			a, b := min(name, other), max(name, other)
			probs = append(probs, fmt.Sprintf("repos %q and %q differ only in case", a, b))
		}
		lower[strings.ToLower(name)] = name
	}
	for name := range cfg.Runtimes {
		if err := names.Validate(names.Runtime, name); err != nil {
			probs = append(probs, err.Error())
		}
	}
	if len(probs) > 0 {
		sort.Strings(probs)
		return nil, &config.ValidationError{File: filepath.Join(abs, config.ProjectFile), Problems: probs}
	}
	return &Project{root: abs, cfg: cfg, git: &git.Runner{}}, nil
}

// Root returns the absolute project root directory.
func (p *Project) Root() string { return p.root }

// BaseBranch returns the project's base branch.
func (p *Project) BaseBranch() string { return p.cfg.Project.BaseBranch }

// Remote returns the name of the remote used by all repos.
func (p *Project) Remote() string { return p.cfg.Project.Remote }

// LinkMode selects how workspace links are created.
type LinkMode = config.LinkMode

// Link modes.
const (
	LinkModeAuto     = config.LinkModeAuto
	LinkModeSymlink  = config.LinkModeSymlink
	LinkModeJunction = config.LinkModeJunction // Windows only
)

// LinkModeSetting returns the configured link mode (auto, symlink or junction).
func (p *Project) LinkModeSetting() LinkMode { return p.cfg.Links.Mode }

// Repo describes a registered repository.
type Repo struct {
	Name string
	URL  string
}

// Runtime describes a registered runtime directory.
type Runtime struct {
	Name string
	Path string
}

// Repos returns registered repositories sorted by name.
func (p *Project) Repos() []Repo {
	out := make([]Repo, 0, len(p.cfg.Repos))
	for name, r := range p.cfg.Repos {
		out = append(out, Repo{Name: name, URL: r.URL})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Runtimes returns registered runtimes sorted by name.
func (p *Project) Runtimes() []Runtime {
	out := make([]Runtime, 0, len(p.cfg.Runtimes))
	for name, r := range p.cfg.Runtimes {
		out = append(out, Runtime{Name: name, Path: r.Path})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Workspace is a workspace's stored configuration: only what the user chose.
// Inherited values are not filled in here.
type Workspace struct {
	Name    string
	Parent  string            // empty for a root workspace
	Runtime string            // empty = inherit
	Exclude []string          // repos left out (inherited by children)
	Repos   map[string]string // repo -> branch overrides
}

func workspaceFromManifest(name string, m *config.Manifest) Workspace {
	return Workspace{Name: name, Parent: m.Parent, Runtime: m.Runtime, Exclude: m.Exclude, Repos: m.Repos}
}

// Workspaces reads every manifest under ws/ and returns them sorted by name.
// Directories without a manifest are ignored.
func (p *Project) Workspaces() ([]Workspace, error) {
	dir := filepath.Join(p.root, config.WorkspacesDir)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Workspace
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		m, err := config.LoadManifest(filepath.Join(dir, e.Name(), config.ManifestFile))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, workspaceFromManifest(e.Name(), m))
	}
	return out, nil // ReadDir is already sorted by name
}

// Workspace reads one workspace's manifest.
func (p *Project) Workspace(name string) (Workspace, error) {
	path := filepath.Join(p.root, config.WorkspacesDir, name, config.ManifestFile)
	m, err := config.LoadManifest(path)
	if errors.Is(err, os.ErrNotExist) {
		return Workspace{}, fmt.Errorf("workspace %q: %w", name, ErrNotFound)
	}
	if err != nil {
		return Workspace{}, err
	}
	return workspaceFromManifest(name, m), nil
}
