package mori

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/leoomi/git-mori/internal/config"
	"github.com/leoomi/git-mori/internal/fsx"
	"github.com/leoomi/git-mori/internal/names"
)

// ---------- fetch ----------

// FetchAction is what FetchAll did with one worktree.
type FetchAction string

const (
	FetchUpdated    FetchAction = "updated"     // fast-forwarded
	FetchUpToDate   FetchAction = "up-to-date"  // nothing to do
	FetchAhead      FetchAction = "ahead"       // local commits not pushed; nothing to pull
	FetchDiverged   FetchAction = "diverged"    // both sides have commits; left alone
	FetchDirty      FetchAction = "dirty"       // behind, but has local changes; left alone
	FetchNoUpstream FetchAction = "no-upstream" // local-only branch
	FetchFailed     FetchAction = "failed"
)

// FetchItem reports one worktree.
type FetchItem struct {
	Repo   string
	Branch string
	Path   string
	Action FetchAction
	Behind int // commits behind before updating
	Err    error
}

// FetchAll fetches every repo, then fast-forwards every managed worktree
// that tracks a remote branch, is behind, has no local commits and no
// uncommitted changes. Others are reported and left alone.
func (p *Project) FetchAll(ctx context.Context) ([]FetchItem, error) {
	var errs []error
	if err := p.Fetch(ctx); err != nil {
		errs = append(errs, err)
	}
	list, err := p.Worktrees(ctx)
	if err != nil {
		return nil, errors.Join(append(errs, err)...)
	}
	var out []FetchItem
	for _, wt := range list {
		if wt.External || wt.Prunable || wt.Branch == "" {
			continue
		}
		it := FetchItem{Repo: wt.Repo, Branch: wt.Branch, Path: wt.Path}
		st, err := p.git.Status(ctx, wt.Path)
		switch {
		case err != nil:
			it.Action, it.Err = FetchFailed, err
		case st.Upstream == "":
			it.Action = FetchNoUpstream
		case st.Behind == 0 && st.Ahead == 0:
			it.Action = FetchUpToDate
		case st.Behind == 0:
			it.Action = FetchAhead
		case st.Ahead > 0:
			it.Action, it.Behind = FetchDiverged, st.Behind
		case st.Dirty():
			it.Action, it.Behind = FetchDirty, st.Behind
		default:
			it.Behind = st.Behind
			if err := p.git.FastForward(ctx, wt.Path); err != nil {
				it.Action, it.Err = FetchFailed, err
			} else {
				it.Action = FetchUpdated
			}
		}
		if it.Err != nil {
			errs = append(errs, fmt.Errorf("%s %s: %w", it.Repo, it.Branch, it.Err))
		}
		out = append(out, it)
	}
	return out, errors.Join(errs...)
}

// ---------- exec ----------

// ExecOptions controls Exec.
type ExecOptions struct {
	Own    bool // only repos the workspace sets a branch for itself
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// Before is called before each command runs (e.g. to print a header).
	Before func(repo, branch, dir string)
}

// ExecResult reports one command run.
type ExecResult struct {
	Repo     string
	Dir      string
	ExitCode int
	Err      error // nil when the command exited 0
}

// Exec runs argv (no shell) in the folder of each repo the workspace links
// to, one after the other, continuing after failures. MORI_WORKSPACE,
// MORI_REPO and MORI_BRANCH are set for the command.
func (p *Project) Exec(ctx context.Context, ws string, argv []string, o ExecOptions) ([]ExecResult, error) {
	if len(argv) == 0 {
		return nil, errors.New("no command given")
	}
	r, err := p.Resolve(ws)
	if err != nil {
		return nil, err
	}
	var out []ExecResult
	var errs []error
	for _, rr := range r.Repos {
		if o.Own && rr.Source != SourceOwn {
			continue
		}
		dir := filepath.Join(p.root, config.WorkspacesDir, ws, rr.Repo)
		res := ExecResult{Repo: rr.Repo, Dir: dir}
		if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
			res.ExitCode, res.Err = -1, fmt.Errorf("%s: no worktree (git mori relink %s)", rr.Repo, ws)
			errs = append(errs, res.Err)
			out = append(out, res)
			continue
		}
		if o.Before != nil {
			o.Before(rr.Repo, rr.Branch, dir)
		}
		cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
		cmd.Dir = dir
		cmd.Stdin, cmd.Stdout, cmd.Stderr = o.Stdin, o.Stdout, o.Stderr
		cmd.Env = append(os.Environ(), "MORI_WORKSPACE="+ws, "MORI_REPO="+rr.Repo, "MORI_BRANCH="+rr.Branch)
		if err := cmd.Run(); err != nil {
			res.Err = fmt.Errorf("%s: %w", rr.Repo, err)
			res.ExitCode = -1
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				res.ExitCode = ee.ExitCode()
			}
			errs = append(errs, res.Err)
		}
		out = append(out, res)
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
	}
	return out, errors.Join(errs...)
}

// ---------- doctor ----------

// Severity of a doctor finding.
type Severity string

const (
	SeverityInfo    Severity = "info"
	SeverityWarning Severity = "warning"
	SeverityError   Severity = "error"
)

// Finding is one thing doctor noticed.
type Finding struct {
	Severity Severity
	Subject  string // e.g. "repo core", "workspace PAY-1"
	Message  string
	Fixable  bool  // doctor --fix can fix it
	Fixed    bool  // --fix fixed it
	FixErr   error // --fix tried and failed
}

// DoctorReport is the result of Doctor.
type DoctorReport struct {
	LinkType   LinkType
	LinkReason string
	GitVersion string
	Findings   []Finding
}

// Problems counts warnings and errors that are still there.
func (r DoctorReport) Problems() int {
	n := 0
	for _, f := range r.Findings {
		if f.Severity != SeverityInfo && !f.Fixed {
			n++
		}
	}
	return n
}

// DoctorOptions controls Doctor.
type DoctorOptions struct {
	Fix bool
}

// Doctor checks the project: link support, git, clones, runtimes,
// workspaces and their links, and worktree records. With Fix it clones
// missing repos, repairs and prunes worktree records, re-syncs workspaces
// with link problems and removes a broken current link.
func (p *Project) Doctor(ctx context.Context, o DoctorOptions) (DoctorReport, error) {
	var rep DoctorReport
	add := func(f Finding) *Finding {
		rep.Findings = append(rep.Findings, f)
		return &rep.Findings[len(rep.Findings)-1]
	}
	fix := func(f *Finding, do func() error) {
		if !o.Fix || !f.Fixable {
			return
		}
		if err := do(); err != nil {
			f.FixErr = err
		} else {
			f.Fixed = true
		}
	}

	// Links and git.
	typ, reason, err := p.ActiveLinkType()
	if err != nil {
		add(Finding{Severity: SeverityError, Subject: "links", Message: err.Error()})
	} else {
		rep.LinkType, rep.LinkReason = typ, reason
	}
	v, err := p.gitVersion(ctx)
	if err != nil {
		add(Finding{Severity: SeverityError, Subject: "git", Message: err.Error()})
		return rep, nil
	}
	rep.GitVersion = v.String()
	if !v.SupportsRelativePaths() {
		add(Finding{Severity: SeverityInfo, Subject: "git",
			Message: "git < 2.48: worktrees store absolute paths; after moving the project run doctor --fix"})
	}

	// Repos.
	for _, r := range p.Repos() {
		bare := p.bareDir(r.Name)
		if _, err := os.Stat(bare); err != nil {
			f := add(Finding{Severity: SeverityError, Subject: "repo " + r.Name, Message: "not cloned", Fixable: true})
			fix(f, func() error { return p.git.CloneBare(ctx, r.URL, bare, p.Remote()) })
			if !f.Fixed {
				continue
			}
		}
		p.doctorWorktrees(ctx, r.Name, add, fix)
	}

	// Runtimes.
	for _, rt := range p.Runtimes() {
		abs := runtimePath(p.root, rt.Path)
		if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
			add(Finding{Severity: SeverityWarning, Subject: "runtime " + rt.Name, Message: abs + " does not exist"})
		}
	}

	// Workspaces.
	m, err := p.model()
	if err != nil {
		return rep, err
	}
	all, probs := m.problems()
	for _, k := range sortedKeys(probs) {
		subject := "workspace " + k
		if strings.HasPrefix(k, "case:") {
			subject = "branches"
		}
		add(Finding{Severity: SeverityError, Subject: subject, Message: probs[k].Error()})
	}
	for _, r := range all {
		issues := p.inspectLinks(planLinks(p.root, r), typ)
		if len(issues) == 0 {
			continue
		}
		f := add(Finding{Severity: SeverityWarning, Subject: "workspace " + r.Name,
			Message: strings.Join(issues, "; "), Fixable: typ != ""})
		fix(f, func() error {
			if _, err := p.Sync(ctx, r.Name, SyncOptions{}); err != nil {
				return err
			}
			if left := p.inspectLinks(planLinks(p.root, r), typ); len(left) > 0 {
				return fmt.Errorf("still: %s", strings.Join(left, "; "))
			}
			return nil
		})
	}

	// Current link.
	link := filepath.Join(p.root, config.CurrentLink)
	if ok, _ := fsx.IsLink(link); ok {
		if _, ok := p.Current(); !ok {
			f := add(Finding{Severity: SeverityWarning, Subject: "current", Message: "points at a workspace that doesn't exist", Fixable: true})
			fix(f, func() error { return fsx.Remove(link) })
		}
	}
	return rep, nil
}

// doctorWorktrees checks one repo's worktree records against .worktrees/.
// Repair runs before prune: after the project folder moves, git's records
// look stale until repair reconnects them.
func (p *Project) doctorWorktrees(ctx context.Context, repo string,
	add func(Finding) *Finding, fix func(*Finding, func() error)) {
	bare := p.bareDir(repo)
	subject := "repo " + repo
	list, err := p.git.ListWorktrees(ctx, bare)
	if err != nil {
		add(Finding{Severity: SeverityError, Subject: subject, Message: err.Error()})
		return
	}

	// Folders in .worktrees/<repo>/ that git doesn't know (e.g. the project moved).
	dir := filepath.Join(p.root, config.WorktreesDir, repo)
	entries, _ := os.ReadDir(dir)
	var unknown []string
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		known := false
		for _, wt := range list {
			if !wt.Bare && !wt.Prunable && samePlace(wt.Path, path) {
				known = true
			}
		}
		if !known && e.IsDir() {
			unknown = append(unknown, path)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		f := add(Finding{Severity: SeverityWarning, Subject: subject,
			Message: "folders git doesn't know as worktrees (moved project?): " + strings.Join(unknown, ", "), Fixable: true})
		fix(f, func() error { return p.git.RepairWorktrees(ctx, bare, unknown...) })
		if f.Fixed {
			if list, err = p.git.ListWorktrees(ctx, bare); err != nil {
				add(Finding{Severity: SeverityError, Subject: subject, Message: err.Error()})
				return
			}
		}
	}

	var stale []string
	for _, wt := range list {
		switch {
		case wt.Bare:
		case wt.Prunable:
			stale = append(stale, wt.Path)
		case wt.Branch != "" && !samePlace(wt.Path, worktreePath(p.root, repo, wt.Branch)):
			if within(dir, wt.Path) {
				want, _ := names.DecodeBranch(filepath.Base(wt.Path))
				add(Finding{Severity: SeverityWarning, Subject: subject,
					Message: fmt.Sprintf("worktree for %q has %q checked out; every workspace using it sees that branch (switch it back)", want, wt.Branch)})
			} else {
				add(Finding{Severity: SeverityInfo, Subject: subject, Message: "worktree not managed by git-mori: " + wt.Path})
			}
		}
	}
	if len(stale) > 0 {
		f := add(Finding{Severity: SeverityWarning, Subject: subject,
			Message: fmt.Sprintf("%d worktree record(s) point at deleted folders", len(stale)), Fixable: true})
		fix(f, func() error { return p.git.PruneWorktrees(ctx, bare) })
	}
}

// inspectLinks predicts what Apply would change, without changing anything.
func (p *Project) inspectLinks(plan LinkPlan, typ LinkType) []string {
	var issues []string
	wanted := map[string]bool{}
	for _, l := range plan.Links {
		name := filepath.Base(l.Path)
		wanted[strings.ToLower(name)] = true
		if fi, err := os.Stat(l.Target); err != nil || !fi.IsDir() {
			what := "worktree"
			if l.Purpose == PurposeRuntime {
				what = "runtime folder"
			}
			issues = append(issues, fmt.Sprintf("%s: %s missing", name, what))
			continue
		}
		isLink, _ := fsx.IsLink(l.Path)
		if !isLink {
			if _, err := os.Lstat(l.Path); err == nil {
				issues = append(issues, name+": a real file or folder is in the way (move it)")
			} else {
				issues = append(issues, name+": link missing")
			}
			continue
		}
		if ok, _ := fsx.PointsTo(l.Path, l.Target); !ok {
			issues = append(issues, name+": points at the wrong place")
			continue
		}
		if k, err := fsx.LinkKind(l.Path); err == nil && typ != "" && linkTypeOf(k) != typ {
			issues = append(issues, fmt.Sprintf("%s: is a %s, expected a %s", name, linkTypeOf(k), typ))
		}
	}
	entries, _ := os.ReadDir(plan.Dir)
	for _, e := range entries {
		if e.Name() == config.ManifestFile || wanted[strings.ToLower(e.Name())] {
			continue
		}
		if ok, _ := fsx.IsLink(filepath.Join(plan.Dir, e.Name())); ok {
			issues = append(issues, e.Name()+": stale link")
		}
	}
	return issues
}

// within reports whether path is inside dir.
func within(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != "." && !strings.HasPrefix(rel, "..")
}
