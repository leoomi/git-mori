# git-mori — plan

Multi-repo git worktree manager. git-mori keeps **one concrete worktree per
(repo, branch)** in a central store. A **workspace** contains no worktrees,
only links: one per repo, pointing at the worktree for the branch that repo
resolves to, plus a link to a runtime directory. git-mori does not build or
deploy anything.

**Windows first**, and it must also work on Linux and macOS.

## Decisions

- **Language: Go.** Ships as a CLI binary plus a public library, so the
  existing Go CLI tool (and a TUI later) can import it.
- **TUI later, in Go**, using Bubble Tea (charmbracelet), built on the same library.
- **Module path:** `github.com/leoomi/git-mori`. Personal project, used at work.
- **Binary name:** `git-mori`. Git runs any `git-<name>` executable on `PATH`
  as a subcommand (also on Windows with `git-mori.exe`), so `git mori new ...`
  works. Caveat: `git mori --help` is intercepted by git, which looks for a
  man page. Use `git mori -h`, or generate one later.
- **One worktree per (repo, branch), shared through links.** Git allows a
  branch to be checked out in only one worktree. Instead of working around
  that, it becomes the model: workspaces that use the same branch point at the
  same worktree. Edits in it are visible in every workspace that links to it,
  and that is intended.
- **Fresh bare clones** in `.repos/<name>.git`. Existing clones are not adopted.
- **No build/deploy/hooks.** Runtimes are only paths to link to.
- **Shared runtimes are allowed.** Managing that is up to the user. No warnings.
- **No `branch_template`.** Branch names are always given explicitly.
- **Workspace, repo and runtime names:** `[A-Za-z0-9._-]+`, max 64 chars, no
  leading or trailing `.`, not a Windows reserved name (`CON`, `nul.txt`,
  `COM1`, …). Repos can't be called `runtime` (the workspace's runtime link
  uses that name). Branch names can be anything git allows.
- **Repos missing from every ancestor fall back to `base_branch`.** Every
  workspace sees every registered repo unless the repo is in `exclude`.
- **`new` fetches by default.** `--no-fetch` skips it.
- **Project discovery:** search upward from the current directory for `mori.toml`.
  Overridable with `--project` / `MORI_PROJECT`.

## Concepts

| Concept   | Definition                                                         | Git? |
|-----------|--------------------------------------------------------------------|------|
| Repo      | Registered repository → one bare clone                             | yes  |
| Worktree  | The single checkout of (repo, branch) in `.worktrees/`, shared      | yes  |
| Runtime   | Registered named directory (`main`, `perf`, …)                      | no   |
| Workspace | name + optional parent + branch choices + optional runtime → links | no   |

### Resolution

Each workspace resolves **every registered repo to a branch**, and each branch to its worktree:

1. repo in the effective `exclude` list (inherited from ancestors) → no link;
2. workspace sets a branch for it → that branch;
3. nearest ancestor sets a branch for it → that branch;
4. otherwise → `base_branch`.

Then `(repo, branch)` → `.worktrees/<repo>/<encoded-branch>`, created on
demand. A child that sets a branch for an excluded repo includes it again.

**Runtime:** the workspace's own, else the nearest ancestor's, else no link.

### Getting a worktree for (repo `R`, branch `B`)

If `.worktrees/R/<B>` already exists → reuse it. Otherwise, after a fetch:

1. Local `B` exists → check it out. (Checked first: `-b B` would fail if it exists.)
2. `origin/B` exists → create local `B` tracking `origin/B` (the normal flow,
   since branches are usually created on the remote first).
3. Otherwise create local `B` (not pushed) from a start point:
   a. the branch the **parent workspace** resolves to for `R`;
   b. else `base_branch`.
   Remote version preferred, local if it was never pushed.
4. The start point doesn't exist either → error, nothing created.

Created branches are reported in the output, so it's clear what is local-only.

### Lifetime of worktrees

Worktrees are **reference-counted by workspaces**. Removing a workspace only
removes its links and manifest. A worktree that no workspace references any
more is an **orphan**:
- `git mori rm <ws>` lists the orphans it left behind;
- `git mori prune` deletes orphans that are clean and fully pushed, and
  reports the rest (`--force` deletes them anyway, after listing what would be lost).
- The `base_branch` worktrees are never pruned automatically.

## On-disk layout

```
<project>\
  mori.toml
  .repos\
    core.git  ui.git  tools.git
  .worktrees\                                   # the only real checkouts
    core\develop\
    core\epic+payments\                         # branch epic/payments
    core\feature+PAY-123\
    ui\develop\
    ui\epic+payments\
    tools\develop\
  ws\
    epic-payments\
      .mori.toml
      core    -> ..\..\.worktrees\core\epic+payments
      ui      -> ..\..\.worktrees\ui\epic+payments
      tools   -> ..\..\.worktrees\tools\develop      # base
      runtime -> D:\runtimes\perf
    PAY-123\
      .mori.toml
      core    -> ..\..\.worktrees\core\feature+PAY-123
      ui      -> ..\..\.worktrees\ui\epic+payments   # inherited
      tools   -> ..\..\.worktrees\tools\develop      # base
      runtime -> D:\runtimes\perf                    # inherited
  current -> ws\PAY-123                              # optional, set by `use`
```

### Branch → folder name

Flat, one folder per branch, reversible encoding that is valid on every OS:
- `/` → `+`;
- `%`, `+`, and characters invalid on Windows (`<>:"|?*`, control chars)
  → `%XX`;
- trailing `.` or space, and Windows reserved names → `%XX`-escaped.

The folder name is only for humans. The real branch is always read from
`git worktree list --porcelain`. Two branches differing only in case
(`Feature/x` vs `feature/x`) clash on Windows/macOS. git-mori detects this and errors.

### `mori.toml`

```toml
[project]
base_branch = "develop"
remote = "origin"

[links]
mode = "auto"        # auto | symlink | junction (junction = Windows only)

[repos.core]
url = "git@host:org/core.git"
[repos.ui]
url = "git@host:org/ui.git"

[runtimes.main]
path = 'C:\proj\runtime-main'
[runtimes.perf]
path = 'D:\runtimes\perf'
```

### `ws/<name>/.mori.toml`

```toml
parent = "epic-payments"   # optional
runtime = "perf"           # optional, inherited if omitted
exclude = ["tools"]        # optional, inherited by children
[repos]
core = "feature/PAY-123"   # only the repos this workspace overrides
```

Manifests store only what the user chose. Branch, dirty and ahead/behind
state is read live from git.

## Windows and links

### The two link types on Windows

| | Symbolic link | Directory junction |
|---|---|---|
| Privilege needed | **Developer Mode** on, or admin | none |
| Target | relative or absolute | **absolute only** |
| Target location | anywhere, incl. other drives and network shares (UNC) | local volumes only |
| Survives moving the project | yes, if relative | no (fixed by `relink`) |

On Linux/macOS there are only symlinks, and no privilege is needed.

### `links.mode = "auto"` (default)

1. On first use (and in `doctor`), **probe**: create a test directory
   symlink in the project. Go's `os.Symlink` already passes the
   unprivileged-create flag that works under Developer Mode.
2. Probe succeeds → use relative symlinks for everything.
3. Probe fails with `ERROR_PRIVILEGE_NOT_HELD` → fall back to **junctions**
   for worktree and `current` links (always local), and print a one-time hint:
   *"Enable Developer Mode (Settings → System → For developers) to use symlinks."*
4. A runtime on a network share can't be a junction → error with that same hint.

`symlink` and `junction` force one type. `doctor` reports which mode is active and why.

### Windows rules for `fsx`

- **Detecting links:** since Go 1.23, `Lstat` no longer reports junctions as
  `ModeSymlink` (they show as `ModeIrregular`). `fsx.IsLink` must handle
  both, and `os.Readlink` reads both.
- **Removing links:** only ever `os.Remove` the link itself. Never
  `RemoveAll` a path that is, or might be inside, a link or junction.
  Check with `fsx.IsLink` before any recursive delete.
- **No atomic swap on Windows:** `rename` can't replace an existing directory
  link. Remove, then create. Unix keeps temp link + `rename`.
- **Directory symlinks need the target to exist** when they are created
  (Go picks the dir flag by looking at the target). Always create the worktree
  first, then the link.
- **Junction creation:** no stdlib support. Implement with
  `golang.org/x/sys/windows` (`FSCTL_SET_REPARSE_POINT`), not by running `mklink`.
- **Long paths:** set `core.longpaths=true` on every bare repo. Go handles
  long paths itself. Keep the store short (`.worktrees\<repo>\<branch>`).
- **Paths from git:** git prints forward slashes. Normalise with
  `filepath.FromSlash` + `Clean`, and compare paths case-insensitively on Windows/macOS.
- **Relocatable worktrees:** use `git worktree add --relative-paths`
  (git ≥ 2.48) when available, so moving the project folder doesn't break
  the worktree ↔ bare repo links. Otherwise `doctor --fix` runs `git worktree repair`.
- **`exec`:** run argv directly (no shell). Shell features need `-- cmd /c ...`,
  `-- pwsh -c ...` or `-- sh -c ...`.

## Commands

Setup:
- `git mori init [dir] --base-branch develop [--remote origin] [--link-mode auto]`.
  `--base-branch` is required. Also runs the link probe.
- `git mori repo add <name> <url>`: bare clone, fetch refspec, `core.longpaths`, fetch
- `git mori repo ls` / `repo rm <name> [--force]`. Refused while a workspace manifest
  names the repo (branch or exclude). Otherwise deletes its worktrees, the links to
  them and the bare clone, but only if no worktree has uncommitted or unpushed work
  (`--force` discards it). (Every workspace links every repo through the base-branch
  fallback, so "refuse while any worktree exists" would make removal impossible.)
- `git mori runtime add <name> <path>` / `ls` / `rm`. Refused while in use.

Workspaces:
- `git mori new <ws> [--parent P] [--runtime R] [--repo core=feature/X ...] [--exclude tools] [--no-fetch] [--use]`
- `git mori set <ws> <repo> <branch>`: override a repo's branch
- `git mori unset <ws> <repo>`: go back to the inherited branch
- `git mori exclude <ws> <repo>` (drops the workspace's own branch for it) /
  `include <ws> <repo> [branch]` (drops its own exclusion; if a parent excludes the
  repo, the workspace gets its own branch: the one given, or `base_branch`)
- `git mori runtime set <ws> <runtime|->` (`-` = inherit)
- `git mori rm <ws>`. Refused if it has children. Removes links and manifest (files you
  added to the folder are kept), unsets `current` if it pointed there, reports orphaned worktrees.
- `git mori use [ws]`: point `current` at it (no argument: print it)
- Every change re-syncs the workspace and all its descendants.

Worktrees / maintenance:
- `git mori ls`: workspace tree with runtimes
- `git mori status [ws]`: repo × branch, where it came from (own / ancestor / base),
  which other workspaces share the worktree, dirty, ahead/behind
- `git mori worktrees`: every worktree with its referencing workspaces, orphans marked
- `git mori prune [--force] [--dry-run]`: delete orphans (clean + pushed only, unless
  forced). Never deletes branches, base-branch worktrees or external worktrees; also
  clears git's records of worktree folders deleted by hand.
- `git mori relink [ws|--all] [--fetch]`: create any missing worktrees, then make links
  match manifests (idempotent). Defaults to the workspace you're in.
- `git mori doctor [--fix]`: link mode, broken or wrong-type links, missing runtime
  paths, worktrees git-mori doesn't know about, `git worktree prune`/`repair`
- `git mori exec <ws> -- <cmd>`: run in each worktree the workspace links to
  (`--own` = only repos it sets a branch for)
- `git mori fetch`: fetch all repos, then fast-forward clean worktrees whose
  branch tracks a remote; dirty or diverged ones are reported and skipped

## Library design

The library is the product. The CLI and the TUI are thin layers on top of it.

```
github.com/leoomi/git-mori/
  cmd/git-mori/main.go
  mori/                     # PUBLIC API (package mori)
    project.go              # Find, Open, Init
    workspace.go            # Create, Remove, Set/Unset, Exclude/Include, SetRuntime, Use
    worktree.go             # Ensure, List, Prune
    status.go               # Status, List
    plan.go                 # Resolve + PlanLinks (pure)
    apply.go                # Apply plan to disk
    errors.go
  internal/config/          # TOML load/save (pelletier/go-toml/v2)
  internal/git/             # exec wrapper around the git binary
  internal/fsx/             # links: symlink/junction, IsLink, safe remove, probe
    link_unix.go
    link_windows.go         # junctions via x/sys/windows
  internal/names/           # branch ↔ folder encoding, name validation
  internal/cli/             # cobra commands (only place that prints)
```

API sketch:

```go
p, err := mori.Find(cwd)
res, err := p.CreateWorkspace(ctx, mori.WorkspaceSpec{
    Name: "PAY-123", Parent: "epic-payments",
    Repos: map[string]string{"core": "feature/PAY-123"},
})   // res: per repo → branch, source (own/ancestor/base), worktree created/reused, branch tracked/local/created-from
st, err := p.Status(ctx, "PAY-123")
wts, err := p.Worktrees(ctx)          // with referencing workspaces + orphan flag
plan, err := p.PlanLinks("PAY-123")   // pure
err = p.Apply(ctx, plan)
orphans, err := p.RemoveWorkspace(ctx, "PAY-123")
pruned, err := p.Prune(ctx, mori.PruneOpts{})
mode, err := p.LinkMode()             // symlink | junction, plus why
```

Library rules:
- Never print, never `os.Exit`, never prompt. Return structured results.
- Every git-touching call takes `context.Context`.
- Typed errors usable with `errors.Is` / `errors.As`: `ErrDirty`,
  `ErrUnpushed`, `ErrHasChildren`, `ErrRuntimeInUse`, `ErrNotFound`,
  `ErrSymlinkPrivilege`, `ErrBranchCaseClash`, …
- Optional logger / progress callback for clone and fetch.
- Resolution and link planning are pure functions, unit-tested without git
  or the file system.

## Testing

- Unit: resolution, link planning, branch-name encoding (table tests).
- Integration: temp "remote" repos created with git in the test, full flows.
- **CI matrix: windows-latest, ubuntu-latest, macos-latest** (GitHub Actions).
  On Windows, run the link tests twice: forced `symlink` and forced `junction`.

## Milestones (for /loop implementation)

1. [x] Module skeleton, cobra root, config + manifests, project discovery, CI matrix
2. [x] `internal/names`: branch ↔ folder encoding, name validation
3. [x] `internal/fsx`: symlink + junction, `IsLink`, safe remove, probe (tested on all OSes)
4. [x] `internal/git` wrapper + temp repo test helpers
5. [x] Resolution + link planning (pure) + `Apply` + `relink`
6. [x] `init`, `repo add/ls/rm`, `runtime add/ls/rm`
7. [x] Worktree store: ensure with branch resolution, list, reference counting
8. [x] `new`, `use`, `set`/`unset`, `exclude`/`include`, `runtime set`
9. [x] `status`, `ls`, `worktrees`
10. [x] `rm`, `prune` with safety checks
11. [x] `doctor`, `exec`, `fetch`
12. [ ] Shell completions (incl. PowerShell), README
13. [ ] (later) Bubble Tea TUI on top of `mori/`

## Settled details

- `set` / `unset` / `exclude` / `rm` **warn (but proceed)** when they leave a
  dirty or unpushed worktree orphaned. Nothing is deleted until `prune`.
- Go 1.25+, MIT licence, remote `origin` (configurable).
- git version: no hard minimum. Use `--relative-paths` when git supports it
  (≥ 2.48, detected at runtime), otherwise `doctor --fix` runs `git worktree repair`.

## Open questions

None.
