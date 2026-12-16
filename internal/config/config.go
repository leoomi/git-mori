// Package config loads and saves git-mori's TOML files: the project-level
// mori.toml and the per-workspace .mori.toml manifests.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	toml "github.com/pelletier/go-toml/v2"
)

// File and directory names inside a project root.
const (
	ProjectFile   = "mori.toml"
	ManifestFile  = ".mori.toml"
	ReposDir      = ".repos"
	WorktreesDir  = ".worktrees"
	WorkspacesDir = "ws"
	CurrentLink   = "current"
)

// Defaults applied when a field is left empty.
const (
	DefaultRemote   = "origin"
	DefaultLinkMode = LinkModeAuto
)

// LinkMode selects how workspace links are created.
type LinkMode string

const (
	LinkModeAuto     LinkMode = "auto"
	LinkModeSymlink  LinkMode = "symlink"
	LinkModeJunction LinkMode = "junction" // Windows only
)

// Valid reports whether m is a known link mode.
func (m LinkMode) Valid() bool {
	switch m {
	case LinkModeAuto, LinkModeSymlink, LinkModeJunction:
		return true
	}
	return false
}

// Project is the content of mori.toml.
type Project struct {
	Project  ProjectSection     `toml:"project"`
	Links    LinksSection       `toml:"links"`
	Repos    map[string]Repo    `toml:"repos,omitempty"`
	Runtimes map[string]Runtime `toml:"runtimes,omitempty"`
}

// ProjectSection is the [project] table.
type ProjectSection struct {
	BaseBranch string `toml:"base_branch"`
	Remote     string `toml:"remote,omitempty"`
}

// LinksSection is the [links] table.
type LinksSection struct {
	Mode LinkMode `toml:"mode,omitempty"`
}

// Repo is one [repos.<name>] table.
type Repo struct {
	URL string `toml:"url"`
}

// Runtime is one [runtimes.<name>] table.
type Runtime struct {
	Path string `toml:"path"`
}

// Manifest is the content of ws/<name>/.mori.toml.
type Manifest struct {
	Parent  string            `toml:"parent,omitempty"`
	Runtime string            `toml:"runtime,omitempty"`
	Exclude []string          `toml:"exclude,omitempty"`
	Repos   map[string]string `toml:"repos,omitempty"`
}

// ValidationError lists every problem found in a config file.
type ValidationError struct {
	File     string
	Problems []string
}

func (e *ValidationError) Error() string {
	msg := fmt.Sprintf("%s: invalid configuration", e.File)
	for _, p := range e.Problems {
		msg += "\n  - " + p
	}
	return msg
}

// ApplyDefaults fills in empty optional fields.
func (p *Project) ApplyDefaults() {
	if p.Project.Remote == "" {
		p.Project.Remote = DefaultRemote
	}
	if p.Links.Mode == "" {
		p.Links.Mode = DefaultLinkMode
	}
	if p.Repos == nil {
		p.Repos = map[string]Repo{}
	}
	if p.Runtimes == nil {
		p.Runtimes = map[string]Runtime{}
	}
}

// Validate checks the structure of the project config. Name syntax rules
// live in internal/names and are applied by the mori package.
func (p *Project) Validate() []string {
	var probs []string
	if p.Project.BaseBranch == "" {
		probs = append(probs, "project.base_branch is required")
	}
	if !p.Links.Mode.Valid() {
		probs = append(probs, fmt.Sprintf("links.mode %q is invalid (want auto, symlink or junction)", p.Links.Mode))
	}
	for _, name := range sortedKeys(p.Repos) {
		if p.Repos[name].URL == "" {
			probs = append(probs, fmt.Sprintf("repos.%s.url is required", name))
		}
	}
	for _, name := range sortedKeys(p.Runtimes) {
		if p.Runtimes[name].Path == "" {
			probs = append(probs, fmt.Sprintf("runtimes.%s.path is required", name))
		}
	}
	return probs
}

// LoadProject reads and validates mori.toml at path.
func LoadProject(path string) (*Project, error) {
	var p Project
	if err := decodeFile(path, &p); err != nil {
		return nil, err
	}
	p.ApplyDefaults()
	if probs := p.Validate(); len(probs) > 0 {
		return nil, &ValidationError{File: path, Problems: probs}
	}
	return &p, nil
}

// SaveProject validates p and writes it to path atomically.
func SaveProject(path string, p *Project) error {
	p.ApplyDefaults()
	if probs := p.Validate(); len(probs) > 0 {
		return &ValidationError{File: path, Problems: probs}
	}
	return encodeFile(path, p)
}

// LoadManifest reads a workspace manifest.
func LoadManifest(path string) (*Manifest, error) {
	var m Manifest
	if err := decodeFile(path, &m); err != nil {
		return nil, err
	}
	if probs := m.Validate(); len(probs) > 0 {
		return nil, &ValidationError{File: path, Problems: probs}
	}
	return &m, nil
}

// SaveManifest writes a workspace manifest atomically.
func SaveManifest(path string, m *Manifest) error {
	if probs := m.Validate(); len(probs) > 0 {
		return &ValidationError{File: path, Problems: probs}
	}
	return encodeFile(path, m)
}

// Validate checks the structure of a manifest.
func (m *Manifest) Validate() []string {
	var probs []string
	for _, repo := range sortedKeys(m.Repos) {
		if m.Repos[repo] == "" {
			probs = append(probs, fmt.Sprintf("repos.%s: branch must not be empty", repo))
		}
	}
	seen := map[string]bool{}
	for _, repo := range m.Exclude {
		if repo == "" {
			probs = append(probs, "exclude: empty repo name")
		} else if seen[repo] {
			probs = append(probs, fmt.Sprintf("exclude: %q listed twice", repo))
		}
		seen[repo] = true
	}
	return probs
}

func decodeFile(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	dec := toml.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var strict *toml.StrictMissingError
		if errors.As(err, &strict) {
			return fmt.Errorf("%s: %s", path, strict.String())
		}
		var de *toml.DecodeError
		if errors.As(err, &de) {
			row, col := de.Position()
			return fmt.Errorf("%s:%d:%d: %s", path, row, col, de.Error())
		}
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// encodeFile writes v to a temp file next to path, then renames it into
// place so a crash never leaves a half-written config.
func encodeFile(path string, v any) error {
	data, err := toml.Marshal(v)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after a successful rename
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
