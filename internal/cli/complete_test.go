package cli

import (
	"strings"
	"testing"
)

// complete runs cobra's hidden __complete command and returns the candidates.
func complete(t *testing.T, args ...string) []string {
	t.Helper()
	out, _, _ := run(t, append([]string{"__complete"}, args...)...)
	var got []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line == "" || strings.HasPrefix(line, ":") {
			continue // directive line
		}
		got = append(got, strings.SplitN(line, "\t", 2)[0])
	}
	return got
}

func contains(list []string, want ...string) bool {
	for _, w := range want {
		found := false
		for _, x := range list {
			if x == w {
				found = true
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func TestCompletions(t *testing.T) {
	_, p := cliProject(t)
	mustRunT(t, append(p, "runtime", "add", "perf", t.TempDir())...)
	mustRunT(t, append(p, "new", "epic", "--repo", "ui=epic/payments", "--no-fetch")...)

	cases := []struct {
		args []string
		want []string
	}{
		{[]string{"status", ""}, []string{"epic"}},
		{[]string{"set", ""}, []string{"epic"}},
		{[]string{"set", "epic", ""}, []string{"core", "ui"}},
		{[]string{"set", "epic", "core", ""}, []string{"develop", "epic/payments", "feature/PAY-1"}},
		{[]string{"runtime", "set", "epic", ""}, []string{"perf", "-"}},
		{[]string{"new", "x", "--parent", ""}, []string{"epic"}},
		{[]string{"new", "x", "--repo", ""}, []string{"core=", "ui="}},
		{[]string{"new", "x", "--repo", "core="}, []string{"core=develop", "core=feature/PAY-1"}},
		{[]string{"exec", ""}, []string{"epic"}},
		{[]string{"init", "--link-mode", ""}, []string{"auto", "symlink", "junction"}},
	}
	for _, c := range cases {
		got := complete(t, append(p, c.args...)...)
		if !contains(got, c.want...) {
			t.Errorf("complete %v = %v, want %v", c.args, got, c.want)
		}
	}
	for _, shell := range []string{"bash", "zsh", "fish", "powershell"} {
		out, _ := mustRunT(t, "completion", shell)
		if len(out) < 100 {
			t.Errorf("%s completion script too short", shell)
		}
	}
}

func TestExecCompletionAfterDash(t *testing.T) {
	_, p := cliProject(t)
	mustRunT(t, append(p, "new", "epic", "--no-fetch")...)
	if got := complete(t, append(p, "exec", "epic", "--", "")...); contains(got, "epic") {
		t.Fatalf("after -- the shell should complete the command, got %v", got)
	}
}
