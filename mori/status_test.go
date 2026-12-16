package mori

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/leoomi/git-mori/internal/gittest"
)

func TestStatus(t *testing.T) {
	p, _ := gitProject(t)
	ctx := context.Background()
	p.AddRuntime("perf", t.TempDir())
	p.CreateWorkspace(ctx, WorkspaceSpec{Name: "epic", Runtime: "perf",
		Repos: map[string]string{"ui": "epic/payments"}}, ChangeOptions{})
	if _, err := p.CreateWorkspace(ctx, WorkspaceSpec{Name: "PAY-1", Parent: "epic",
		Repos: map[string]string{"core": "feature/PAY-1"}}, ChangeOptions{}); err != nil {
		t.Fatal(err)
	}
	p.Use("PAY-1")
	core := worktreePath(p.Root(), "core", "feature/PAY-1")
	gittest.Commit(t, core, "local.txt", "x")
	os.WriteFile(filepath.Join(core, "wip.txt"), []byte("x"), 0o644)

	st, err := p.Status(ctx, "PAY-1")
	if err != nil {
		t.Fatal(err)
	}
	if st.Parent != "epic" || !st.Current || st.Runtime != "perf" || st.RuntimeFrom != "epic" || !st.RuntimeExists {
		t.Fatalf("status = %+v", st)
	}
	byRepo := map[string]RepoStatus{}
	for _, r := range st.Repos {
		byRepo[r.Repo] = r
	}
	c := byRepo["core"]
	if !c.Exists || c.Source != SourceOwn || c.Git.Ahead != 1 || c.Git.Unpushed != 1 || c.Git.Untracked != 1 || !c.Git.Dirty() {
		t.Fatalf("core = %+v", c)
	}
	u := byRepo["ui"]
	if u.Source != SourceAncestor || u.From != "epic" || len(u.SharedWith) != 1 || u.SharedWith[0] != "epic" || u.Git.Dirty() {
		t.Fatalf("ui = %+v", u)
	}

	if _, err := p.Status(ctx, "ghost"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ghost: %v", err)
	}
}

func TestList(t *testing.T) {
	p := diskProject(t, "auto",
		epic, pay, exc, re, solo,
		Workspace{Name: "orphan", Parent: "gone"},
	)
	p.Use("PAY-1")
	list, err := p.List()
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		name  string
		depth int
	}
	var got []row
	for _, e := range list {
		got = append(got, row{e.Name, e.Depth})
	}
	want := []row{{"epic", 0}, {"PAY-1", 1}, {"no-ui", 1}, {"re-ui", 2}, {"orphan", 0}, {"solo", 0}}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	for _, e := range list {
		switch e.Name {
		case "PAY-1":
			if !e.Current || e.Runtime != "perf" || e.RuntimeFrom != "epic" {
				t.Errorf("PAY-1 = %+v", e)
			}
		case "epic":
			if e.Runtime != "perf" || e.RuntimeFrom != "" {
				t.Errorf("epic = %+v", e)
			}
		case "orphan":
			if !errors.Is(e.Err, ErrInvalidWorkspace) {
				t.Errorf("orphan err = %v", e.Err)
			}
		}
	}
}

func TestListCycle(t *testing.T) {
	p := diskProject(t, "auto", Workspace{Name: "a", Parent: "b"}, Workspace{Name: "b", Parent: "a"})
	list, err := p.List()
	if err != nil || len(list) != 2 || !errors.Is(list[0].Err, ErrCycle) {
		t.Fatalf("list = %+v, %v", list, err)
	}
}
