package mori

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/leoomi/git-mori/internal/config"
	"github.com/leoomi/git-mori/internal/fsx"
)

// LinkType is the kind of link git-mori creates.
type LinkType string

const (
	LinkSymlink  LinkType = "symlink"
	LinkJunction LinkType = "junction"
)

func (t LinkType) kind() fsx.Kind {
	if t == LinkJunction {
		return fsx.Junction
	}
	return fsx.Symlink
}

func linkTypeOf(k fsx.Kind) LinkType {
	if k == fsx.Junction {
		return LinkJunction
	}
	return LinkSymlink
}

// Errors re-exported from the link layer.
var (
	ErrSymlinkPrivilege    = fsx.ErrSymlinkPrivilege
	ErrJunctionUnsupported = fsx.ErrJunctionUnsupported
	ErrJunctionTarget      = fsx.ErrJunctionTarget
	ErrNotLink             = fsx.ErrNotLink
)

// linkState caches the link type decision for a Project.
type linkState struct {
	once   sync.Once
	typ    LinkType
	reason string
	err    error
}

// ActiveLinkType returns the link type in use and why. With links.mode =
// "auto" it probes once whether symlinks can be created and falls back to
// junctions on Windows.
func (p *Project) ActiveLinkType() (LinkType, string, error) {
	s := &p.links
	s.once.Do(func() {
		s.typ, s.reason, s.err = p.detectLinkType()
	})
	return s.typ, s.reason, s.err
}

func (p *Project) detectLinkType() (LinkType, string, error) {
	switch p.cfg.Links.Mode {
	case config.LinkModeSymlink:
		return LinkSymlink, "links.mode = symlink", nil
	case config.LinkModeJunction:
		if runtime.GOOS != "windows" {
			return "", "", fmt.Errorf("links.mode = junction: %w", ErrJunctionUnsupported)
		}
		return LinkJunction, "links.mode = junction", nil
	}
	err := fsx.ProbeSymlink(p.root)
	switch {
	case err == nil:
		return LinkSymlink, "auto: symlinks are permitted", nil
	case errors.Is(err, fsx.ErrSymlinkPrivilege) && runtime.GOOS == "windows":
		return LinkJunction, "auto: symlinks not permitted (enable Developer Mode to use them); using junctions", nil
	default:
		return "", "", fmt.Errorf("checking symlink support: %w", err)
	}
}

// LinkPurpose says what a link is for.
type LinkPurpose string

const (
	PurposeRepo    LinkPurpose = "repo"
	PurposeRuntime LinkPurpose = "runtime"
	PurposeCurrent LinkPurpose = "current"
)

// RuntimeLinkName is the entry in a workspace folder that links to its runtime.
const RuntimeLinkName = "runtime"

// PlannedLink is one link a workspace should have.
type PlannedLink struct {
	Path    string // absolute path of the link
	Target  string // absolute path it points at
	Stored  string // what a symlink stores: relative inside the project, absolute outside
	Purpose LinkPurpose
	Repo    string // for PurposeRepo
}

// LinkPlan is the full set of links for one workspace.
type LinkPlan struct {
	Workspace string
	Dir       string // the workspace folder
	Links     []PlannedLink
}

// planLinks is pure: it turns a resolved workspace into the links it needs.
func planLinks(root string, r *Resolved) LinkPlan {
	dir := filepath.Join(root, config.WorkspacesDir, r.Name)
	plan := LinkPlan{Workspace: r.Name, Dir: dir}
	for _, rr := range r.Repos {
		link := filepath.Join(dir, rr.Repo)
		plan.Links = append(plan.Links, PlannedLink{
			Path: link, Target: rr.Worktree, Stored: relOrAbs(dir, rr.Worktree),
			Purpose: PurposeRepo, Repo: rr.Repo,
		})
	}
	if r.RuntimePath != "" {
		plan.Links = append(plan.Links, PlannedLink{
			Path: filepath.Join(dir, RuntimeLinkName), Target: r.RuntimePath, Stored: r.RuntimePath,
			Purpose: PurposeRuntime,
		})
	}
	return plan
}

// relOrAbs returns target relative to dir when possible (same volume).
func relOrAbs(dir, target string) string {
	if rel, err := filepath.Rel(dir, target); err == nil {
		return rel
	}
	return target
}

// PlanLinks resolves a workspace and returns the links it should have,
// without touching the disk.
func (p *Project) PlanLinks(name string) (LinkPlan, error) {
	r, err := p.Resolve(name)
	if err != nil {
		return LinkPlan{}, err
	}
	return planLinks(p.root, r), nil
}

// LinkAction is what Apply did with one link.
type LinkAction string

const (
	ActionCreated   LinkAction = "created"
	ActionUpdated   LinkAction = "updated"   // re-pointed or changed type
	ActionUnchanged LinkAction = "unchanged" // already correct
	ActionRemoved   LinkAction = "removed"   // stale link deleted
	ActionMissing   LinkAction = "missing"   // target doesn't exist yet; skipped
	ActionFailed    LinkAction = "failed"    // see Err
)

// LinkChange reports one link handled by Apply.
type LinkChange struct {
	Path    string
	Target  string
	Purpose LinkPurpose
	Repo    string
	Action  LinkAction
	Err     error
}

// ApplyResult reports what Apply did for one workspace.
type ApplyResult struct {
	Workspace string
	Type      LinkType
	Changes   []LinkChange
}

// Count returns how many changes had the given action.
func (r ApplyResult) Count(a LinkAction) int {
	n := 0
	for _, c := range r.Changes {
		if c.Action == a {
			n++
		}
	}
	return n
}

// Apply makes the workspace folder match the plan: missing links are
// created, wrong ones re-pointed, and links that are no longer planned are
// removed. Real files and folders are never touched; a real folder where a
// link should be is reported as failed. Links whose target doesn't exist
// yet are reported as missing. The returned error joins all failures.
func (p *Project) Apply(ctx context.Context, plan LinkPlan) (ApplyResult, error) {
	typ, _, err := p.ActiveLinkType()
	if err != nil {
		return ApplyResult{}, err
	}
	res := ApplyResult{Workspace: plan.Workspace, Type: typ}
	if err := os.MkdirAll(plan.Dir, 0o755); err != nil {
		return res, err
	}
	var errs []error
	wanted := map[string]bool{}
	for _, l := range plan.Links {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		wanted[strings.ToLower(filepath.Base(l.Path))] = true
		c := applyLink(l, typ)
		if c.Err != nil {
			errs = append(errs, c.Err)
		}
		res.Changes = append(res.Changes, c)
	}

	// Remove links that are no longer part of the plan.
	entries, err := os.ReadDir(plan.Dir)
	if err != nil {
		return res, err
	}
	for _, e := range entries {
		name := e.Name()
		if name == config.ManifestFile || wanted[strings.ToLower(name)] {
			continue
		}
		path := filepath.Join(plan.Dir, name)
		if ok, _ := fsx.IsLink(path); !ok {
			continue // user files are left alone
		}
		target, _ := fsx.Target(path)
		c := LinkChange{Path: path, Target: target, Action: ActionRemoved}
		if err := fsx.Remove(path); err != nil {
			c.Action, c.Err = ActionFailed, err
			errs = append(errs, err)
		}
		res.Changes = append(res.Changes, c)
	}
	return res, errors.Join(errs...)
}

// applyLink makes one link correct.
func applyLink(l PlannedLink, typ LinkType) LinkChange {
	c := LinkChange{Path: l.Path, Target: l.Target, Purpose: l.Purpose, Repo: l.Repo}
	if fi, err := os.Stat(l.Target); err != nil || !fi.IsDir() {
		c.Action = ActionMissing
		return c
	}
	stored := l.Stored
	if typ == LinkJunction {
		stored = l.Target // junctions only store absolute paths
	}
	isLink, err := fsx.IsLink(l.Path)
	if err != nil {
		c.Action, c.Err = ActionFailed, err
		return c
	}
	if isLink {
		same, err := fsx.PointsTo(l.Path, l.Target)
		kind, kerr := fsx.LinkKind(l.Path)
		if err == nil && kerr == nil && same && linkTypeOf(kind) == typ {
			c.Action = ActionUnchanged
			return c
		}
		if err := fsx.Replace(l.Path, stored, typ.kind()); err != nil {
			c.Action, c.Err = ActionFailed, err
			return c
		}
		c.Action = ActionUpdated
		return c
	}
	if _, err := os.Lstat(l.Path); err == nil {
		c.Action = ActionFailed
		c.Err = fmt.Errorf("%s: a real file or folder is in the way: %w", l.Path, fsx.ErrNotLink)
		return c
	}
	if err := fsx.Create(l.Path, stored, typ.kind()); err != nil {
		c.Action, c.Err = ActionFailed, err
		return c
	}
	c.Action = ActionCreated
	return c
}

// Relink makes one workspace's links match its resolved configuration.
func (p *Project) Relink(ctx context.Context, name string) (ApplyResult, error) {
	plan, err := p.PlanLinks(name)
	if err != nil {
		return ApplyResult{}, err
	}
	return p.Apply(ctx, plan)
}

// RelinkAll relinks every workspace that resolves. Problems (workspaces
// that can't be resolved, link failures) are collected and returned together.
func (p *Project) RelinkAll(ctx context.Context) ([]ApplyResult, error) {
	all, err := p.ResolveAll()
	if all == nil && err != nil {
		return nil, err
	}
	var out []ApplyResult
	var errs []error
	if err != nil {
		errs = append(errs, err)
	}
	for _, r := range all {
		res, err := p.Apply(ctx, planLinks(p.root, r))
		out = append(out, res)
		if err != nil {
			errs = append(errs, fmt.Errorf("workspace %q: %w", r.Name, err))
		}
	}
	return out, errors.Join(errs...)
}

// WorkspaceAt returns the workspace whose folder contains path, if any.
func (p *Project) WorkspaceAt(path string) (string, bool) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", false
	}
	wsRoot := filepath.Join(p.root, config.WorkspacesDir)
	rel, err := filepath.Rel(wsRoot, abs)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return "", false
	}
	name := strings.SplitN(rel, string(filepath.Separator), 2)[0]
	if _, err := p.Workspace(name); err != nil {
		return "", false
	}
	return name, true
}
