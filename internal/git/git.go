// Package git is a thin wrapper around the git executable. It runs git
// non-interactively and parses the porcelain output git-mori needs.
package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Runner runs git commands. The zero value uses "git" from PATH.
type Runner struct {
	Bin string   // git executable; default "git"
	Env []string // extra environment entries (KEY=VALUE)
}

// Error is returned when git exits with a non-zero status.
type Error struct {
	Args     []string
	Dir      string
	ExitCode int
	Stderr   string
}

func (e *Error) Error() string {
	msg := strings.TrimSpace(e.Stderr)
	if msg == "" {
		msg = fmt.Sprintf("exit status %d", e.ExitCode)
	}
	return fmt.Sprintf("git %s: %s", strings.Join(e.Args, " "), msg)
}

// Run executes git in dir and returns stdout with trailing newlines removed.
// Stdin is empty and terminal prompts are disabled, so git fails instead of
// waiting for input (use an SSH agent or a credential manager).
func (r *Runner) Run(ctx context.Context, dir string, args ...string) (string, error) {
	bin := r.Bin
	if bin == "" {
		bin = "git"
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	cmd.Env = append(cmd.Env, r.Env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return "", &Error{Args: args, Dir: dir, ExitCode: ee.ExitCode(), Stderr: stderr.String()}
		}
		return "", fmt.Errorf("running git: %w", err)
	}
	return strings.TrimRight(stdout.String(), "\r\n"), nil
}

// Version is a parsed git version.
type Version struct{ Major, Minor, Patch int }

func (v Version) String() string { return fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch) }

// AtLeast reports whether v >= major.minor.
func (v Version) AtLeast(major, minor int) bool {
	return v.Major > major || v.Major == major && v.Minor >= minor
}

// SupportsRelativePaths reports whether `git worktree add --relative-paths` exists (2.48+).
func (v Version) SupportsRelativePaths() bool { return v.AtLeast(2, 48) }

var versionRE = regexp.MustCompile(`git version (\d+)\.(\d+)(?:\.(\d+))?`)

// ParseVersion parses `git version` output, e.g. "git version 2.45.1.windows.1".
func ParseVersion(s string) (Version, error) {
	m := versionRE.FindStringSubmatch(s)
	if m == nil {
		return Version{}, fmt.Errorf("unrecognised git version %q", s)
	}
	var v Version
	v.Major, _ = strconv.Atoi(m[1])
	v.Minor, _ = strconv.Atoi(m[2])
	if m[3] != "" {
		v.Patch, _ = strconv.Atoi(m[3])
	}
	return v, nil
}

// Version returns the installed git version.
func (r *Runner) Version(ctx context.Context) (Version, error) {
	out, err := r.Run(ctx, "", "version")
	if err != nil {
		return Version{}, err
	}
	return ParseVersion(out)
}

// CloneBare clones url into dest as a bare repository with remote-tracking
// branches set up (a plain bare clone has none) and long paths enabled.
func (r *Runner) CloneBare(ctx context.Context, url, dest, remote string) error {
	if _, err := r.Run(ctx, "", "clone", "--bare", "--origin", remote, url, dest); err != nil {
		return err
	}
	settings := [][2]string{
		{"remote." + remote + ".fetch", "+refs/heads/*:refs/remotes/" + remote + "/*"},
		{"core.longpaths", "true"},
	}
	for _, kv := range settings {
		if err := r.SetConfig(ctx, dest, kv[0], kv[1]); err != nil {
			return err
		}
	}
	if err := r.Fetch(ctx, dest, remote); err != nil {
		return err
	}
	// A bare clone copies remote branches as local ones. Drop them, except
	// whatever HEAD points at, so local branches only exist once checked out.
	return r.pruneClonedBranches(ctx, dest, remote)
}

func (r *Runner) pruneClonedBranches(ctx context.Context, gitDir, remote string) error {
	head, _ := r.Run(ctx, gitDir, "symbolic-ref", "--quiet", "--short", "HEAD")
	if head != "" {
		if ok, _ := r.RemoteBranchExists(ctx, gitDir, remote, head); ok {
			if _, err := r.Run(ctx, gitDir, "branch", "--set-upstream-to="+remote+"/"+head, head); err != nil {
				return err
			}
		}
	}
	out, err := r.Run(ctx, gitDir, "for-each-ref", "--format=%(refname:short)", "refs/heads/")
	if err != nil {
		return err
	}
	for _, b := range splitLines(out) {
		if b == head {
			continue
		}
		if _, err := r.Run(ctx, gitDir, "branch", "-D", b); err != nil {
			return err
		}
	}
	return nil
}

// SetConfig sets a repository config value.
func (r *Runner) SetConfig(ctx context.Context, gitDir, key, value string) error {
	_, err := r.Run(ctx, gitDir, "config", key, value)
	return err
}

// Fetch fetches remote and prunes deleted remote branches.
func (r *Runner) Fetch(ctx context.Context, gitDir, remote string) error {
	_, err := r.Run(ctx, gitDir, "fetch", "--prune", remote)
	return err
}

// RefExists reports whether ref resolves to a commit.
func (r *Runner) RefExists(ctx context.Context, gitDir, ref string) (bool, error) {
	_, err := r.Run(ctx, gitDir, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	var ge *Error
	if errors.As(err, &ge) && ge.ExitCode == 1 {
		return false, nil
	}
	return err == nil, err
}

// LocalBranchExists reports whether refs/heads/<branch> exists.
func (r *Runner) LocalBranchExists(ctx context.Context, gitDir, branch string) (bool, error) {
	return r.RefExists(ctx, gitDir, "refs/heads/"+branch)
}

// RemoteBranchExists reports whether refs/remotes/<remote>/<branch> exists.
func (r *Runner) RemoteBranchExists(ctx context.Context, gitDir, remote, branch string) (bool, error) {
	return r.RefExists(ctx, gitDir, "refs/remotes/"+remote+"/"+branch)
}

// Worktree is one entry of `git worktree list --porcelain`.
type Worktree struct {
	Path     string // native, cleaned path
	Head     string // commit hash
	Branch   string // short branch name; empty when detached or bare
	Bare     bool
	Detached bool
	Locked   bool
	Prunable bool // git thinks the folder is gone
}

// ListWorktrees lists every worktree of the repository at gitDir,
// including the bare repository itself (Bare = true).
func (r *Runner) ListWorktrees(ctx context.Context, gitDir string) ([]Worktree, error) {
	out, err := r.Run(ctx, gitDir, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	return parseWorktrees(out), nil
}

func parseWorktrees(out string) []Worktree {
	var list []Worktree
	var cur *Worktree
	for _, line := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		key, val, _ := strings.Cut(line, " ")
		switch key {
		case "worktree":
			list = append(list, Worktree{Path: filepath.Clean(filepath.FromSlash(val))})
			cur = &list[len(list)-1]
		case "HEAD":
			if cur != nil {
				cur.Head = val
			}
		case "branch":
			if cur != nil {
				cur.Branch = strings.TrimPrefix(val, "refs/heads/")
			}
		case "bare":
			if cur != nil {
				cur.Bare = true
			}
		case "detached":
			if cur != nil {
				cur.Detached = true
			}
		case "locked":
			if cur != nil {
				cur.Locked = true
			}
		case "prunable":
			if cur != nil {
				cur.Prunable = true
			}
		}
	}
	return list
}

// AddOptions controls AddWorktree.
type AddOptions struct {
	Branch        string // branch to check out, or to create with NewBranch
	NewBranch     bool   // create Branch (-b) from StartPoint
	StartPoint    string // commit-ish for a new branch
	Track         bool   // --track (StartPoint must be a remote branch)
	NoTrack       bool   // --no-track
	RelativePaths bool   // --relative-paths (git 2.48+)
}

// AddWorktree creates a worktree at path.
func (r *Runner) AddWorktree(ctx context.Context, gitDir, path string, o AddOptions) error {
	args := []string{"worktree", "add"}
	if o.RelativePaths {
		args = append(args, "--relative-paths")
	}
	if o.Track {
		args = append(args, "--track")
	}
	if o.NoTrack {
		args = append(args, "--no-track")
	}
	if o.NewBranch {
		args = append(args, "-b", o.Branch, path)
		if o.StartPoint != "" {
			args = append(args, o.StartPoint)
		}
	} else {
		args = append(args, path, o.Branch)
	}
	_, err := r.Run(ctx, gitDir, args...)
	return err
}

// RemoveWorktree removes a worktree; force discards local changes.
func (r *Runner) RemoveWorktree(ctx context.Context, gitDir, path string, force bool) error {
	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	_, err := r.Run(ctx, gitDir, append(args, path)...)
	return err
}

// PruneWorktrees drops records of worktrees whose folders are gone.
func (r *Runner) PruneWorktrees(ctx context.Context, gitDir string) error {
	_, err := r.Run(ctx, gitDir, "worktree", "prune")
	return err
}

// RepairWorktrees fixes the links between a repository and worktrees that moved.
func (r *Runner) RepairWorktrees(ctx context.Context, gitDir string, paths ...string) error {
	_, err := r.Run(ctx, gitDir, append([]string{"worktree", "repair"}, paths...)...)
	return err
}

// Status summarises a worktree's state.
type Status struct {
	Branch    string // empty when detached
	Upstream  string // e.g. origin/feature/x; empty if none
	Ahead     int
	Behind    int
	Changed   int // staged, unstaged or conflicted entries
	Untracked int
}

// Dirty reports whether there are uncommitted or untracked changes.
func (s Status) Dirty() bool { return s.Changed > 0 || s.Untracked > 0 }

// Status reads `git status --porcelain=v2 --branch` in a worktree.
func (r *Runner) Status(ctx context.Context, worktree string) (Status, error) {
	out, err := r.Run(ctx, worktree, "status", "--porcelain=v2", "--branch")
	if err != nil {
		return Status{}, err
	}
	return parseStatus(out), nil
}

func parseStatus(out string) Status {
	var s Status
	for _, line := range splitLines(out) {
		switch {
		case strings.HasPrefix(line, "# branch.head "):
			if h := strings.TrimPrefix(line, "# branch.head "); h != "(detached)" {
				s.Branch = h
			}
		case strings.HasPrefix(line, "# branch.upstream "):
			s.Upstream = strings.TrimPrefix(line, "# branch.upstream ")
		case strings.HasPrefix(line, "# branch.ab "):
			fmt.Sscanf(strings.TrimPrefix(line, "# branch.ab "), "+%d -%d", &s.Ahead, &s.Behind)
		case strings.HasPrefix(line, "? "):
			s.Untracked++
		case strings.HasPrefix(line, "1 "), strings.HasPrefix(line, "2 "), strings.HasPrefix(line, "u "):
			s.Changed++
		}
	}
	return s
}

// UnpushedCommits counts commits reachable from HEAD in worktree that are
// on no branch of remote. Works without an upstream.
func (r *Runner) UnpushedCommits(ctx context.Context, worktree, remote string) (int, error) {
	out, err := r.Run(ctx, worktree, "rev-list", "--count", "HEAD", "--not", "--remotes="+remote)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(out))
}

// FastForward merges the upstream into the current branch only if no merge
// commit is needed.
func (r *Runner) FastForward(ctx context.Context, worktree string) error {
	_, err := r.Run(ctx, worktree, "merge", "--ff-only", "--quiet", "@{upstream}")
	return err
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
}

// Branches returns local branch names plus remote branch names of remote
// (prefix stripped), sorted and de-duplicated.
func (r *Runner) Branches(ctx context.Context, gitDir, remote string) ([]string, error) {
	out, err := r.Run(ctx, gitDir, "for-each-ref", "--format=%(refname)", "refs/heads/", "refs/remotes/"+remote+"/")
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var list []string
	for _, ref := range splitLines(out) {
		name, ok := strings.CutPrefix(ref, "refs/heads/")
		if !ok {
			name, _ = strings.CutPrefix(ref, "refs/remotes/"+remote+"/")
		}
		if name == "" || name == "HEAD" || seen[name] {
			continue
		}
		seen[name] = true
		list = append(list, name)
	}
	sort.Strings(list)
	return list, nil
}
