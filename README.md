# git-mori

**git-mori** manages git worktrees across several repositories that are used
together. Each epic or feature becomes a **workspace**: a folder of links, one
per repo, each pointing at the worktree for the branch that workspace uses,
plus a link to a **runtime** folder.

*Mori* (森) is Japanese for forest.

- **One worktree per (repo, branch).** Workspaces that use the same branch share
  its worktree; nothing is checked out twice.
- **Inheritance.** A feature workspace names only the repos it changes. Every
  other repo comes from its parent (e.g. the epic), or falls back to the base branch.
- **Runtimes.** Each workspace links to a runtime folder (inherited too), so your
  deploy tools always find the right one.
- **Windows first**, works on Linux and macOS. It uses symlinks when allowed and
  falls back to directory junctions on Windows.
- **Library first.** All logic lives in the Go package
  [`github.com/leoomi/git-mori/mori`](mori). The CLI is a thin layer over it.

git-mori doesn't build or deploy anything.

## Install

**Windows:** download `git-mori_<version>_windows_amd64.zip` from the
[Releases](https://github.com/leoomi/git-mori/releases) page, unzip it, and put
`git-mori.exe` in a folder on your `PATH`.

**With Go (1.25+):**

```sh
go install github.com/leoomi/git-mori/cmd/git-mori@latest
```

Because the binary is called `git-mori`, git runs it as a subcommand:
`git mori status` is the same as `git-mori status`. (`git mori --help` makes git
look for a man page; use `git mori -h` instead.)

### Windows: symlinks or junctions

Windows only lets you create symlinks when **Developer Mode** is on
(Settings → System → For developers) or when running as administrator. Without
that, git-mori uses **directory junctions** instead. They behave the same for
almost everything, but they can't point at network shares. `git mori doctor`
shows which link type is in use and why. To force one, set `links.mode` in
`mori.toml` to `symlink` or `junction`.

## Quick start

```sh
git mori init C:\work\proj --base-branch develop
cd C:\work\proj

git mori repo add core git@host:org/core.git
git mori repo add ui   git@host:org/ui.git
git mori runtime add perf D:\runtimes\perf

# An epic: core and ui on the epic branch, linked to the perf runtime.
git mori new epic-payments --runtime perf --repo core=epic/payments --repo ui=epic/payments

# A feature on top of it: only core changes; ui and the runtime are inherited.
git mori new PAY-123 --parent epic-payments --repo core=feature/PAY-123 --use

git mori status
```

The project folder now looks like this:

```
proj\
  mori.toml
  .repos\        core.git  ui.git                 bare clones
  .worktrees\    core\epic+payments  core\feature+PAY-123  ui\epic+payments
  ws\
    epic-payments\  core  ui  runtime              links
    PAY-123\        core  ui  runtime              links (ui shared with the epic)
  current -> ws\PAY-123
```

Work in `ws\PAY-123\core`, or in `current\core`, which always points at the workspace
picked with `git mori use`.

## How branches are chosen

For each registered repo, the closest workspace up the parent chain that
mentions the repo decides:

1. it **sets a branch** → that branch;
2. it **excludes** the repo → no folder for it;
3. nobody mentions it → the project's `base_branch`.

When a worktree for that branch doesn't exist yet, git-mori creates it:

1. a local branch exists → it is checked out;
2. the branch exists on the remote → a local branch tracking it is created
   (the usual case when branches are created on the remote first);
3. otherwise a **new local branch** (not pushed) is created from the branch the
   parent workspace uses for that repo, or from `base_branch`.

## Commands

| Command | What it does |
|---|---|
| `init [dir] --base-branch B` | Create a project |
| `repo add/ls/rm` | Register a repo (bare clone), list, remove |
| `runtime add/ls/rm/set` | Register runtime folders; `runtime set <ws> <rt\|->` picks one per workspace |
| `new <ws> [--parent P] [--runtime R] [--repo r=branch]… [--exclude r] [--use]` | Create a workspace |
| `set <ws> <repo> <branch>` / `unset <ws> <repo>` | Override a repo's branch / go back to inheriting |
| `exclude <ws> <repo>` / `include <ws> <repo> [branch]` | Leave a repo out / bring it back |
| `use [ws]` | Point `current` at a workspace (no argument: show it) |
| `status [ws]` | Branch, origin (own / parent / base), shared worktrees, git state |
| `ls` | Workspace tree with runtimes |
| `worktrees` | Every worktree and the workspaces using it |
| `rm <ws>` | Remove a workspace's links and manifest (worktrees are kept) |
| `prune [--force] [--dry-run]` | Delete worktrees no workspace uses |
| `relink [ws\|--all] [--fetch]` | Create missing worktrees and fix links |
| `fetch` | Fetch all repos, fast-forward worktrees that are safely behind |
| `exec [ws] -- <cmd>` | Run a command in each repo folder (`--own`: only the workspace's own repos) |
| `doctor [--fix]` | Find and fix problems (broken links, moved project, stale records…) |

`relink`, `status` and `exec` default to the workspace you're in; `status`
and `exec` then fall back to the current one. The other commands need the
workspace named.

### Safety

- Changing or removing a workspace never deletes a worktree. Worktrees nobody
  uses any more are reported, and you get a **warning** if they still hold
  uncommitted changes or unpushed commits.
- `prune` only deletes unused worktrees without local work unless you pass `--force`.
  It never deletes branches, so commits are kept.
- git-mori never deletes through a link and never replaces a real file or folder
  with a link.
- Editing inside a shared worktree changes it for every workspace that uses it.
  That's by design. If you `git switch` inside one, `doctor` warns you.

## Configuration

`mori.toml` (project):

```toml
[project]
base_branch = "develop"
remote = "origin"          # default

[links]
mode = "auto"              # auto | symlink | junction

[repos.core]
url = "git@host:org/core.git"

[runtimes.perf]
path = 'D:\runtimes\perf'
```

`ws/<name>/.mori.toml` (workspace, written by the commands above):

```toml
parent = "epic-payments"
runtime = "perf"           # optional: inherited when omitted
exclude = ["tools"]        # optional
[repos]
core = "feature/PAY-123"   # only the repos this workspace overrides
```

The project is found by searching upward from the current folder for
`mori.toml`, or set with `--project` or `MORI_PROJECT`.

## Shell completion

Completion covers workspace, repo, runtime and branch names.

```powershell
# PowerShell: add to your $PROFILE
git-mori completion powershell | Out-String | Invoke-Expression
```

```sh
source <(git-mori completion bash)      # bash
git-mori completion zsh > "${fpath[1]}/_git-mori"   # zsh
git-mori completion fish | source       # fish
```

## Using the library

```go
import "github.com/leoomi/git-mori/mori"

p, err := mori.Find(".")
if err != nil { ... }
res, err := p.CreateWorkspace(ctx, mori.WorkspaceSpec{
    Name:   "PAY-123",
    Parent: "epic-payments",
    Repos:  map[string]string{"core": "feature/PAY-123"},
}, mori.ChangeOptions{Fetch: true})
st, err := p.Status(ctx, "PAY-123")
```

The package never prints, prompts or exits. Results are structured values,
and errors can be checked with `errors.Is` (`mori.ErrDirty`, `mori.ErrHasChildren`,
`mori.ErrSymlinkPrivilege`, …).

## Development

```sh
go test ./...
```

CI runs the tests on Windows, Linux and macOS. Pushing a `v*` tag publishes a
release with binaries for all three.

## License

[MIT](LICENSE)
