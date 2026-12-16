package mori

import (
	"errors"
	"path/filepath"
	"reflect"
	"testing"
)

func testModel(ws ...Workspace) *model {
	m := &model{
		root:       filepath.FromSlash("/proj"),
		baseBranch: "develop",
		repos:      []string{"core", "tools", "ui"},
		runtimes:   map[string]string{"main": filepath.FromSlash("/rt/main"), "perf": "runtimes/perf"},
		workspaces: map[string]Workspace{},
	}
	for _, w := range ws {
		m.workspaces[w.Name] = w
	}
	return m
}

var (
	epic = Workspace{Name: "epic", Runtime: "perf", Repos: map[string]string{"core": "epic/payments", "ui": "epic/payments"}}
	pay  = Workspace{Name: "PAY-1", Parent: "epic", Repos: map[string]string{"core": "feature/PAY-1"}}
	exc  = Workspace{Name: "no-ui", Parent: "epic", Exclude: []string{"ui"}}
	re   = Workspace{Name: "re-ui", Parent: "no-ui", Repos: map[string]string{"ui": "feature/ui"}}
	solo = Workspace{Name: "solo", Runtime: "main", Exclude: []string{"tools"}}
)

// summary turns a Resolved into repo -> "branch|source|from" for compact asserts.
func summary(r *Resolved) map[string]string {
	out := map[string]string{}
	for _, rr := range r.Repos {
		out[rr.Repo] = rr.Branch + "|" + string(rr.Source) + "|" + rr.From
	}
	return out
}

func TestResolve(t *testing.T) {
	m := testModel(epic, pay, exc, re, solo)
	tests := []struct {
		name        string
		repos       map[string]string
		excluded    []string
		runtime     string
		runtimeFrom string
		chain       []string
	}{
		{
			name: "epic",
			repos: map[string]string{
				"core": "epic/payments|own|epic", "ui": "epic/payments|own|epic", "tools": "develop|base|",
			},
			runtime: "perf", runtimeFrom: "epic", chain: []string{"epic"},
		},
		{
			name: "PAY-1",
			repos: map[string]string{
				"core": "feature/PAY-1|own|PAY-1", "ui": "epic/payments|ancestor|epic", "tools": "develop|base|",
			},
			runtime: "perf", runtimeFrom: "epic", chain: []string{"PAY-1", "epic"},
		},
		{
			name:     "no-ui",
			repos:    map[string]string{"core": "epic/payments|ancestor|epic", "tools": "develop|base|"},
			excluded: []string{"ui"},
			runtime:  "perf", runtimeFrom: "epic", chain: []string{"no-ui", "epic"},
		},
		{
			// A child that sets a branch for an excluded repo includes it again.
			name: "re-ui",
			repos: map[string]string{
				"core": "epic/payments|ancestor|epic", "ui": "feature/ui|own|re-ui", "tools": "develop|base|",
			},
			runtime: "perf", runtimeFrom: "epic", chain: []string{"re-ui", "no-ui", "epic"},
		},
		{
			name:     "solo",
			repos:    map[string]string{"core": "develop|base|", "ui": "develop|base|"},
			excluded: []string{"tools"},
			runtime:  "main", runtimeFrom: "solo", chain: []string{"solo"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, err := m.resolve(tt.name)
			if err != nil {
				t.Fatal(err)
			}
			if got := summary(r); !reflect.DeepEqual(got, tt.repos) {
				t.Errorf("repos = %v\nwant    %v", got, tt.repos)
			}
			if !reflect.DeepEqual(r.Excluded, tt.excluded) {
				t.Errorf("excluded = %v, want %v", r.Excluded, tt.excluded)
			}
			if r.Runtime != tt.runtime || r.RuntimeFrom != tt.runtimeFrom {
				t.Errorf("runtime = %q from %q", r.Runtime, r.RuntimeFrom)
			}
			if !reflect.DeepEqual(r.Chain, tt.chain) {
				t.Errorf("chain = %v", r.Chain)
			}
		})
	}
}

func TestResolvePaths(t *testing.T) {
	m := testModel(epic, pay)
	r, err := m.resolve("PAY-1")
	if err != nil {
		t.Fatal(err)
	}
	core, _ := r.Repo("core")
	want := filepath.FromSlash("/proj/.worktrees/core/feature+PAY-1")
	if core.Worktree != want {
		t.Errorf("worktree = %q, want %q", core.Worktree, want)
	}
	// Relative runtime paths are relative to the project root.
	if r.RuntimePath != filepath.FromSlash("/proj/runtimes/perf") {
		t.Errorf("runtime path = %q", r.RuntimePath)
	}
	if _, ok := r.Repo("nope"); ok {
		t.Error("unknown repo should not resolve")
	}
}

func TestResolveNoRuntime(t *testing.T) {
	m := testModel(Workspace{Name: "a"})
	r, err := m.resolve("a")
	if err != nil {
		t.Fatal(err)
	}
	if r.Runtime != "" || r.RuntimePath != "" || len(r.Repos) != 3 {
		t.Fatalf("got %+v", r)
	}
}

func TestResolveErrors(t *testing.T) {
	tests := []struct {
		name string
		ws   []Workspace
		get  string
		want error
	}{
		{"missing workspace", nil, "nope", ErrNotFound},
		{"missing parent", []Workspace{{Name: "a", Parent: "ghost"}}, "a", ErrInvalidWorkspace},
		{"cycle", []Workspace{{Name: "a", Parent: "b"}, {Name: "b", Parent: "a"}}, "a", ErrCycle},
		{"self parent", []Workspace{{Name: "a", Parent: "a"}}, "a", ErrCycle},
		{"unknown repo", []Workspace{{Name: "a", Repos: map[string]string{"nope": "x"}}}, "a", ErrInvalidWorkspace},
		{"unknown excluded repo", []Workspace{{Name: "a", Exclude: []string{"nope"}}}, "a", ErrInvalidWorkspace},
		{"unknown runtime", []Workspace{{Name: "a", Runtime: "nope"}}, "a", ErrInvalidWorkspace},
		{"excluded and set", []Workspace{{Name: "a", Exclude: []string{"ui"}, Repos: map[string]string{"ui": "x"}}}, "a", ErrInvalidWorkspace},
		{"bad name", []Workspace{{Name: "CON"}}, "CON", ErrInvalidWorkspace},
		{"bad ancestor", []Workspace{{Name: "a", Parent: "b"}, {Name: "b", Runtime: "nope"}}, "a", ErrInvalidWorkspace},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := testModel(tt.ws...).resolve(tt.get)
			if !errors.Is(err, tt.want) {
				t.Fatalf("want %v, got %v", tt.want, err)
			}
		})
	}
}

func TestResolveAllCaseClash(t *testing.T) {
	m := testModel(
		Workspace{Name: "a", Repos: map[string]string{"core": "Feature/X"}},
		Workspace{Name: "b", Repos: map[string]string{"core": "feature/x"}},
	)
	if _, err := m.resolveAll(); !errors.Is(err, ErrBranchCaseClash) {
		t.Fatalf("want ErrBranchCaseClash, got %v", err)
	}
	// The same branch in two workspaces is fine: they share the worktree.
	m = testModel(
		Workspace{Name: "a", Repos: map[string]string{"core": "feature/x"}},
		Workspace{Name: "b", Repos: map[string]string{"core": "feature/x"}},
	)
	all, err := m.resolveAll()
	if err != nil || len(all) != 2 {
		t.Fatalf("resolveAll = %v, %v", all, err)
	}
	a, _ := all[0].Repo("core")
	b, _ := all[1].Repo("core")
	if a.Worktree != b.Worktree {
		t.Errorf("shared branch should share a worktree: %q vs %q", a.Worktree, b.Worktree)
	}
}

func TestPlanLinks(t *testing.T) {
	m := testModel(epic, pay)
	r, _ := m.resolve("PAY-1")
	plan := planLinks(m.root, r)
	if plan.Dir != filepath.FromSlash("/proj/ws/PAY-1") {
		t.Errorf("dir = %q", plan.Dir)
	}
	got := map[string]string{}
	for _, l := range plan.Links {
		got[filepath.Base(l.Path)] = filepath.ToSlash(l.Stored)
	}
	want := map[string]string{
		"core":    "../../.worktrees/core/feature+PAY-1",
		"ui":      "../../.worktrees/ui/epic+payments",
		"tools":   "../../.worktrees/tools/develop",
		"runtime": "/proj/runtimes/perf",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("links = %v\nwant    %v", got, want)
	}
}
