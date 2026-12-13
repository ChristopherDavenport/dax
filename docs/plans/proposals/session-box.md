# A session's box: made at start, gone at exit, its work left as branches

Repository: dax. No sibling release is needed: everything here is the
box host's (`internal/box`, `box.go`), the executor it relays to, and
the session's side of the executor connection.

Draft 11 (2026-12-12), reviewed until nothing blocked. Drafts 9 to 11 make languages config (section 4). Draft 2 replaced `GOCACHEPROG` with overlays for
every language; draft 3 put a daemon behind each box and fetched
packages in an incoming directory; draft 4 finishes with the box's
overlays mounted, so worktrees the agent adds come back; draft 5
fetches in containers, since a package manager run on the host over a
box-written project runs box code: one with the registry reachable and
only the manifests, one with no network that writes into the box's
shared cache volumes.

## The requirement

Starting `dax --box` should feel like starting dax here, with one
difference you can rely on: the tools act on the project in a box that
sees nothing else, and when dax exits, the box and everything in it are
gone. What the session changed is left behind as git branches in the
repositories it changed, and nothing else.

- **Behaviour as here.** The project at its own path, the host's uid,
  glibc, git and bash (`images/`, `images/parity.sh`), the toolchains
  the project builds with (Go, Node with TypeScript, Rust), the same
  `git status`, warm caches, and build outputs that can be written.
- **Contained.** The box reaches the project and the caches, and
  nothing else: no network, no home of yours, no `.git` of yours.
- **Ephemeral.** Container, clones and overlays are removed at exit;
  only the branches stay.

Decided by the user (2026-12-12):

1. The box starts from HEAD plus your uncommitted changes.
2. Branch-back is `--box`'s default; editing the project in place
   stays a setting.
3. A branch that exists already is added to when it fast-forwards,
   else the work goes to a new name.
4. Files outside any repository carry no change back. (Told to the
   user with draft 2: they are writable in the box and discarded, so
   `git worktree add` into `.worktrees/` works; finish lists what was
   discarded.)
5. A directory of repositories (this workspace: 19 repositories, three
   plain directories, loose files, `.worktrees/` with 27 worktrees) is a
   tree: each repository, worktrees included, is handled on its own.
6. No network in the box: fetching happens in the harness, on the box
   host, and the caches come through without the box writing them.
7. Not only Go: TypeScript and JavaScript, Go, Rust and Python (uv), with no
   network in the box, and each language added through config, not
   code: an ecosystem is data (section 4).

## What exists

`docs/sandbox.md`, "A box"; `internal/box/box.go`:

- A box is per directory, `dax-<base>-<hash>` (`NameFor`), made once
  and reused until `dax box down`. Nothing removes it when a session
  ends: the relay returns at EOF and `serveBoxHost` exits, leaving the
  container, sidecar and network running.
- The project is mounted read-write at its own path; with
  `box.confine: workspace` its `.git` and hooks are mounted read-only
  over it (`GuardMounts`), which `agent/confine.go` requires to treat
  the tools as confined.
- Every box has an internal network and an egress sidecar.
- `HOME` and `GOPATH` are a tmpfs: caches start empty.
- `box.checkout` and `dax box pull` (a verified bundle of HEAD,
  fetched into a branch, `--no-tags`) exist for a box on another
  machine, by hand.
- The executor is dialled before the session's record is opened
  (`cli.go`), and closed through the MCP SDK's `CommandTransport`
  (`agent/executor.go`): stdin closed, SIGTERM after 5 s, SIGKILL after
  5 s more, by pid. A dropped connection is closed the same way and
  redialled at the next request, and the redial must describe the same
  workspace (`remote.go`'s `shape.differs`, which includes the
  instance).

## 1. A box per dax process, owned by a daemon

A unit's `lifetime` is `process` (the workspace unit's new default) or
`kept` (today's). `dax box up` makes `kept` boxes only.

### Identity

A process box has a random 8-hex id, `<box>`, and is
`dax-<base>-<hash>-<box>`; its units and sidecars take that prefix.
`--project` stays `NameFor(dir)` (`HostedCommand` gains a project name
apart from the container name), so memory, grants, MCP trust, the
record's `ref` and `dax sessions list --box` keep working. The header's
`dax:box` member gains the box id. A box lives as long as the dax
process: `/new` and `/resume` inside one process keep it, and `dax
serve` and ACP keep one box for the server's life. Unit state
directories are keyed by the project name, not the container's.

### The daemon

`dax box serve` no longer owns the box. At its first start for a
project it starts a **box daemon** (the same binary, `setsid`, its
output to a log file in the box's state directory, SIGINT, SIGTERM,
SIGHUP and SIGPIPE ignored), which makes the box, holds its lock and
listens on a Unix socket in the box's state directory
(`~/.local/state/dax/box/<box>/`, mode 0700). `box serve` is then a
proxy between its stdio and that socket. The transport's kill ladder,
Ctrl-C to the process group and a dropped ssh connection end the proxy,
never the daemon.

- The box's first answer gives the session a reattach token, in a
  member of its own, never in the `box` member the header records
  (`BoxInfo`), so no record holds it. A redial
  is a new `box serve` naming the box and the token; it connects to the
  same daemon, so the container and the descriptor are the same.
- The session's dialler sends a heartbeat (every 15 s) so a drop is
  seen and redialled at once, not at the next request.
- **Finish.** Before closing the executor the session sends `finish`
  (answered by the daemon, not relayed into the box) and waits for its
  answer, showing progress. The daemon does section 2's branch-back,
  removes everything, and answers with the branches and the list of
  outside paths it discarded. The session writes them in an entry
  (`dax.box`, `{box, branches: [{repo, branch, commits}], discarded}`)
  in its current session and prints them; earlier sessions of the same
  process find them later by the box id in their header (section 2,
  Resume). Then the transport closes.
- **Grace.** With no connection and no `finish`, the daemon waits
  (30 minutes by default, a box host setting, so a sleeping laptop
  comes back to its box), then finishes by itself and writes the
  result in the box's state directory. A session that redials after
  that is told the box was finished and which branches it left, records
  them, and its next tool call fails with that message: start dax again
  to get a new box.

### Locks and the sweep

The daemon takes a `flock` on `lock` in the box's state directory
before it creates anything, and holds it until removal. The manifest
(section 2) is written by rename beside it. Each `box serve` that
starts a daemon also starts, in that daemon, after the handshake, a
sweep of state directories whose lock is free: it takes the lock,
recovers the work (section 2), and removes the box, its volumes and its
state; a directory with no manifest yet (made, never finished) only has
its containers and volumes, by label, removed. A recovery that fails is
retried at three later sweeps, then left for `dax box status`, which
lists it with the reason, and `dax box recover`.

### Other commands and checks

- `dax box down` finishes a process box (branch-back first) before
  removing it; `status` and `ls` list every box of the project.
- `dataDirs` matches exact names only.
- The session asks for what the user's config says: `box.project`,
  `clone` (the default) or `rw`, and `box.lifetime`, `process` (the
  default) or `kept`. The box host grants it when its unit allows it (a
  unit with `rw` allows either; one with `clone` allows only `clone`;
  `kept` allows either lifetime, `process` only `process`) and refuses
  it otherwise. The session refuses a box whose envelope says other
  than it asked: an older box host ignores fields it does not know
  (`relay.go`).

## 2. The project: clones in, branches out

A unit's `files.project` gains `clone` beside `rw`, `ro` and `none`
(`checkUnit` accepts it), the workspace unit's new default. A session
may narrow `rw` to `clone`; `clone` to `rw` is refused.

### Requirements on the machine

Overlays (below) need dockerd running as root on the machine the
project's files are on: not Docker Desktop's VM and not rootless
Docker. A box host that finds otherwise refuses `clone` with the reason
(`rw` still works). A project path holding `:` or `,` is refused, since
neither docker's `-v` nor overlay's options can carry it.

### The tree

At start the daemon walks the project, on the host, never following a
symbolic link:

- A directory with `.git` (a directory or a file: worktree, submodule)
  is a **repository**. Inside one, the walk finds checked-out
  submodules (`git submodule status --recursive`), the repository's
  worktrees within the project (`git worktree list`), and repositories
  below its untracked and ignored directories: `git ls-files --others
  --directory` (with and without `--ignored`) collapses a directory to
  its top (`.worktrees/` for `.worktrees/x/.git`), so the walk descends
  each such directory on the file system, without following links, to
  depth 8, looking for `.git`. Each is a repository of its own; the
  parent's clone excludes their paths in `info/exclude`, so `git add
  -A` records no gitlink for them.
- Everything else is **outside**; the walk descends it to depth 8.
- Started in a subdirectory of a repository, the project is that
  repository (`git rev-parse --show-toplevel`), with the working
  directory where dax started.
- A tree with no repository is refused: `git init` it, or set
  `files.project: rw`. A repository with an unborn HEAD or unmerged
  paths cannot be cloned. The box is refused with the reason, naming
  it (finish the merge, or make the first commit), unless it lies
  below an ignored directory (deep in `node_modules`, say): there its
  directory is bind-mounted read-only from the host, its `.git`
  included, so that one `.git` is readable in the box, and the session
  says which.

### What the box sees

- **Outside**: an overlay of the project directory. The box can write
  there, and nothing written there comes back; finish lists the paths
  in its upper directory as discarded. A bare repository, or one below
  depth 8, is readable through it; the session says how many.
- **Each repository**: its clone, bind-mounted read-write over its
  path, shallower before deeper, with the mount points for deeper
  mounts made in the clone first, so docker makes none as root.
- **Objects**: each repository's object directory (a worktree's common
  git dir's, and every directory its own `objects/info/alternates`
  names, followed), bind-mounted read-only at `/dax/objects/<n>` and
  named in the clone's alternates.
- **Ignored entries** of each repository (`git ls-files --others
  --ignored --exclude-standard --directory`), less a directory that is
  itself a repository (a repository deeper inside one, such as a git
  dependency in `node_modules`, is a clone mounted over the overlay):
  a directory is an overlay of the host's at its path in the clone, a
  file is copied (each up to 1 MiB, 64 MiB together). At most 64
  overlays per tree, the largest first; past that the rest are absent
  and the session says which.

Your `.git` directories, their config, hooks and refs, are not
reachable: each repository's path is covered by its clone.

### Overlays

One mechanism for what the box may write but must not change on the
host: a Docker volume of the local driver with `type=overlay`,
`lowerdir` the host directory, `upperdir` and `workdir` in the box's
state directory, `metacopy=on` where the kernel has it (a file whose
times alone change, as Go's cache entries on a hit, is then not copied
up). dockerd mounts it, so the box needs no capability and runc, runsc
and Kata see a plain directory. Verified 2026-12-12 under runsc and
Kata with the Go module and build caches: a warm build, writes in the
upper directory, the host's caches unchanged. The manifest lists the
volumes. The upper and work directories are removed through a container
of the daemon's (`docker run --rm -v <dir>:/s <image> sh -c 'rm -rf
/s/* /s/.[!.]*'`), since overlay leaves `workdir` owned by root.

An overlay shows what its lower directory held when the box first
looked. A file the host adds later is not reliably seen (a lookup that
missed stays missed), so nothing relies on that: fetched packages
are written through the shared cache volumes (section 4). An ignored
directory is a mount point, so it cannot itself be removed: `rm -rf
dist` fails with "busy" where emptying it works (`npm ci` empties
`node_modules`, so it is fine); a clean script that removes the
directory is the one difference from here this leaves. The upper
directories have no size limit; `dax box status` shows their size.

### A clone

Made by the daemon in `~/.local/state/dax/box/<box>/clones/` (not a
cache: it can hold work), for each repository:

1. `git init`; the alternates written; `git fetch --no-tags
   --update-head-ok <repo> '+refs/heads/*:refs/heads/*'
   '+refs/remotes/*:refs/remotes/*' '+refs/tags/*:refs/tags/*'` (no
   objects transfer); each remote's URL copied, so `origin/main` is
   upstream's as here.
2. HEAD set to the repository's (its branch, or detached), then `git
   reset -q`, so the index is HEAD's.
3. `git stash create` in the repository gives a commit of the tracked
   changes (none on a clean tree); the clone runs `git restore
   --source=<that or HEAD> --worktree :/`, which keeps deletions.
   Untracked files that are not ignored are copied. Verified: a deleted
   and a modified file show as ` D` and ` M`.
4. Its config gets `user.name` and `user.email` from the host's git
   config and `core.hooksPath=/dev/null`; the repository's
   `info/exclude` and your global excludes file are copied in.
5. The **start state** is recorded in the manifest: the start tree,
   written from a temporary index over the clone's working tree
   (`GIT_INDEX_FILE=<tmp>`: `git read-tree HEAD`, so tracked files that
   match an ignore rule and submodule entries stay, then `git add -A`
   and `git write-tree`), run by the daemon before the box starts,
   while the box cannot have touched the clone; and every ref and its
   target. Finish computes the end tree the same way, in the
   throwaway container. Verified: an untouched repository's two trees
   match.
6. The repository is pinned: `refs/dax/<box>/<n>/start` and
   `refs/dax/<box>/<n>/stash` (n the clone's number, since worktrees of
   one repository share its refs) hold what the clone borrows, so no
   `gc` prunes it. Finish removes them.

The manifest (`manifest.json` in the box's state directory) holds each
repository's path, clone, start tree, start refs, the image, and the
volumes. The box cannot write it. Git on the host runs in your
repositories and, in steps 1 to 5, in a clone before the box exists;
never in a clone after.

### Finish and branch-back

Finish first commits, in the live box, the worktrees of each clone
whose path is in the box's own memory (`/tmp`, the home), since they
end with it: the daemon finds them by reading each clone's
`.git/worktrees/*/gitdir` without running git there: each opened
with `O_NOFOLLOW` and `O_NONBLOCK`, read only when it is a regular
file, at most 4 KiB, its path resolved inside the clone with `os.Root`.
It then removes the box (its processes end with it), and runs
branch-back in a **throwaway container**: the same image, no network,
the same mounts at the same paths as the box (clones, objects, the
outside and ignored overlay volumes, which outlive the box until
finish removes them) and nothing else, every command with a timeout.
A worktree the agent added under `.worktrees/` is in the outside
overlay, so it is there. Recovery (below) is the same path, so there
is one; a worktree that was in a crashed box's memory is lost, and
recovery says so.

For each clone, and for each worktree in it (`git worktree list`,
since the agent may have added some):

1. When the working tree differs from its start (the start tree for
   the main one, HEAD at creation for an added worktree), `git add -A`
   and `git commit --no-verify -m "dax: work left uncommitted in box
   <box>"`; when `git add -A` stages nothing (a carried change undone),
   no commit.
2. Every local branch that is new or whose tip differs from its start
   ref, and HEAD when detached and moved, is bundled: `git bundle create
   - <refs> --not <every start ref target>`, streamed with a 256 MiB
   cap. A ref with nothing beyond the start brings nothing back.

On the host, for each bundle, in the repository: `git bundle verify`,
then `git -c fetch.fsckObjects=true fetch --no-tags
--recurse-submodules=no <bundle> <ref>:refs/heads/dax/<box>/<name>`,
fast-forward only. `<name>` is the branch's name in the clone, or
`detached` for a detached HEAD. A name that exists and does not
fast-forward, or is checked out, takes `-2`, `-3`, in order of the
clones' paths. A repository whose clone moved nothing leaves no branch.
Fetching a bundle runs no code of the box's.

The session's last lines name each branch and its commits (`dax: box:
agentturn → dax/1a2b3c4d/main (3 commits)`) and the count of discarded
outside paths.

### Resume

The box id is in each session's header, so a session's branches are
found by name (`dax/<box>/*`) in its repositories, whether or not an
entry recorded them.

- `dax --resume` reads the resumed session's record before dialling
  the box host and names its box and its branches in the request: the
  names its `dax.box` entries recorded (the last of each), or, with no
  entry (a crash), the highest suffix of each `dax/<old box>/<name>`.
  Each clone then starts from that branch where it exists, carrying no
  working tree, and the new box's work goes to the same names, so it
  fast-forwards them. A branch deleted or merged since starts the
  clone from HEAD as usual, and the session says so.
- `/resume` inside a running process keeps the current box; when the
  resumed session's branches are not in it, the session says so and
  names them: start dax again with `--resume` to work from them.

### Recovery

The sweep runs branch-back from the manifest exactly as finish does
(the box already gone or removed first), fetches, and then removes the
clones and volumes. Clones are deleted only after their bundles are
fetched, or when branch-back finds nothing.

### Edit in place, and units

`files.project: rw` is today's mount with `box.confine`'s guard, under
either lifetime. Under `clone`, confinement is a guard state of its
own, `"guard": "on: clones"`, which `agent/confine.go` counts as on. MCP
units with `files.project` mount the same clones and overlays
(read-only for `ro`), so a unit and the workspace see one tree.

## 3. No network

With `internet: off` (the workspace unit's default) the box is made
with `--network none`: no internal network, no sidecar, no proxy
variables, and no Docker DNS, which answers in neither gVisor nor
Kata. A unit with internet keeps today's network.

## 4. Ecosystems: caches, toolchains and fetching, as config

Nothing in the box host's code names a language. What a language needs
is an **ecosystem** entry in the box host config, built from a few
generic operations the code provides: an overlaid cache, variables in
the box, a version compared, and a fetch made of commands. dax ships
entries for Go, npm (JavaScript and TypeScript), pnpm, Cargo (Rust)
and uv (Python) as data, `internal/box/ecosystems.json`, embedded; the box host
config's `ecosystems` adds entries and replaces shipped ones by name,
and `"go": null` removes one. A language dax does not ship is a config
entry and, where it needs a toolchain, an image fragment (below).

### An entry

```json
{
  "ecosystems": {
    "cargo": {
      "detect": ["Cargo.toml"],
      "caches": [
        { "name": "registry", "dir": ["sh", "-c", "echo \"${CARGO_HOME:-$HOME/.cargo}/registry\""], "at": "/home/dax/.cargo/registry",
          "replace": ["index/**"] },
        { "name": "git",      "dir": ["sh", "-c", "echo \"${CARGO_HOME:-$HOME/.cargo}/git\""],      "at": "/home/dax/.cargo/git" }
      ],
      "env": { "CARGO_HOME": "/home/dax/.cargo", "CARGO_NET_OFFLINE": "true" },
      "version": ["rustc", "--version"],
      "pins": [{ "file": "rust-toolchain.toml", "match": "channel\\s*=\\s*\"([^\"]+)\"" },
               { "file": "rust-toolchain", "match": "^\\s*(\\S+)" }],
      "fetch": {
        "hosts": ["index.crates.io", "static.crates.io"],
        "manifests": ["Cargo.toml", "Cargo.lock", "**/Cargo.toml"],
        "stubs": ["**/*.rs"],
        "env": { "CARGO_HOME": "{staging}" },
        "run": [["cargo", "add", "--", "{add}"], ["cargo", "fetch"]],
        "back": { "whole": ["**/Cargo.lock", "**/Cargo.toml"] },
        "refuse": { "exists": [], "contains": {} }
      }
    }
  }
}
```

- **`detect`**: files whose presence in a repository's directory (or
  the fetch's `dir`) make the entry apply there: `box_fetch` offers
  the ecosystems detected, and the session's start line names them.
- **`caches`**: each an overlay (section 2) of a host directory. `dir`
  is a literal path or a command printing one, run by the daemon in an
  empty directory of its own with a minimal environment (`HOME`,
  `PATH`, and the entry's own names), so a project's configuration
  (`.npmrc`, `go.env`, `.cargo/config.toml`) cannot choose it. `at` is
  where the box sees it, by default the same path; `env`, when given,
  names the variable set to it. A directory that is the home, one of
  its ancestors, or holds credentials (`.ssh`, `.gnupg`, `.config/gh`,
  `.docker`, `.aws`, a `credentials.toml`, an `.npmrc`) is refused,
  which is why Cargo mounts `registry` and `git`, never `~/.cargo`; so
  is one that contains, or lies inside, the project or any
  repository's git directory, as `dir` or as `at`. A cache whose host
  directory does not exist (an unused tool) gets an empty lower
  directory in the box's state, so it still mounts and an ingest has
  somewhere to write. The `name` keys the
  cache within the entry, for `fetch`; `replace` lists paths within it
  that an ingest overwrites rather than keeps (Cargo's index: a crate
  already cached would otherwise keep its old index file, and a newer
  version fetched would not resolve offline, verified). Each directory
  between the box's home and an `at` is a tmpfs owned by the box's user
  (`/home/dax/.cargo`), since docker would make it as root.
- **`env`**: set in the box (and in units of the same profile): the
  offline switches.
- **`version`**: run on the host and in the box at start; a difference
  is a warning, since a build cache is keyed by its toolchain. On the
  host it runs as `dir` does, in an empty directory with a minimal
  environment, never in the project: a `rust-toolchain.toml` with a
  `path` there would run the binary it names (verified).
- **`pins`**: files in a repository that ask for a toolchain (Rust's
  `rust-toolchain.toml`, Go's `toolchain` line in `go.mod`), each a
  file name and an RE2 expression whose first group is the version;
  read as text at start, and a pin the box's `version` output does not
  contain is a warning naming it, since the box cannot download
  another toolchain. A pin may name its own `version` command, when
  the toolchain it pins is not the entry's tool (uv's
  `.python-version` is checked against `uv python list
  --only-installed`). The image's toolchain wins over a pin, as
  `GOTOOLCHAIN=local` makes Go's do: the rust fragment sets
  `ENV RUSTUP_TOOLCHAIN=<its version>` in the image, which the box's
  environment keeps, since rustup takes `stable` or `1.95` for another
  toolchain than an installed `1.95.0` and would try to download it.
- **`fetch`**: section "Fetching", below. Absent, the ecosystem has
  caches but no `box_fetch`.

The shipped entries, in short:

| Entry | Caches (host → box) | In the box | Fetch hosts | Fetch runs | Brought back |
|---|---|---|---|---|---|
| `go` | `GOMODCACHE`, `GOCACHE` (same paths) | `GOPROXY=off`, `GOSUMDB=off`, `GOTOOLCHAIN=local` | `proxy.golang.org`, `sum.golang.org` | `go get -- {add}`, `go mod download all` (fetch env `GOFLAGS=-modcacherw`, so staging can be removed) | `**/go.mod`, `**/go.sum` whole |
| `npm` | `npm config get cache` | `npm_config_offline=true` | `registry.npmjs.org` | `npm install --package-lock-only --ignore-scripts -- {add?}`, `npm ci --ignore-scripts` | `**/package-lock.json` whole; `**/package.json` dependency fields |
| `pnpm` | `pnpm store path` | `npm_config_offline=true` | `registry.npmjs.org` | `pnpm install --lockfile-only --ignore-scripts --ignore-pnpmfile` or `pnpm add … -- {add}`, then `pnpm fetch --ignore-pnpmfile` | `**/pnpm-lock.yaml` whole; `**/package.json` dependency fields |
| `cargo` | `~/.cargo/registry` (index replaced on ingest), `~/.cargo/git` | `CARGO_NET_OFFLINE=true` (`RUSTUP_TOOLCHAIN` from the image) | `index.crates.io`, `static.crates.io` | `cargo add -- {add}`, `cargo fetch`, with every `.rs` file stubbed empty | `**/Cargo.lock`, `**/Cargo.toml` whole |
| `uv` | `uv cache dir` (`simple-v*` index replaced on ingest), `uv python dir` (same paths, so existing `.venv`s find their interpreter) | `UV_OFFLINE=1`, `UV_PYTHON_DOWNLOADS=never`, `UV_LINK_MODE=copy` | `pypi.org`, `files.pythonhosted.org` | `uv add --no-sync -- {add}` or `uv lock`, then `uv sync --frozen --no-install-workspace --all-packages --all-extras --all-groups` (else without `--all-extras`, where extras conflict), Python from the image; manifests include `**/.python-version` | `**/pyproject.toml`, `**/uv.lock` whole |

`GOSUMDB=off` because the box cannot reach `sum.golang.org`: what it
reads was verified against it when fetched, on the host into your
cache or by `box_fetch`, and `go.sum` still pins every module. Build
outputs that live in the project (`target/`, `dist/`, `node_modules`)
are ignored directories, so they are overlays of the host's (section
2): a Rust build starts from your `target/` at the same path, as warm
as here.

### Toolchains

The images are assembled from fragments, so a language is a directory,
not a Dockerfile edit: `images/toolchains/<name>/Dockerfile` takes
`ARG BASE` and adds one toolchain at a version given as a build
argument (`go`, `node` with npm and pnpm, `rust` through rustup, `uv`
with the Python versions the host's uv has installed, from `uv python
list --only-installed`, in the image's own directory), and
`images/Makefile` stacks the ones named (`make -C images
TOOLCHAINS="go node rust uv"` builds `dax-workspace-go-node-rust-uv`),
each version taken from the host (`go env GOVERSION`, `node
--version`, `rustc --version`, `uv --version`) and each archive checked against its release's
published sums. The base gains `gcc` and `libc6-dev` (cgo, `go test
-race`, Rust's linker). A profile names its image, as now.

The module cache and other dependency caches are also read roots of
the box's `dax execute` (`execute.go` gains `--read-root`, repeated; an
entry's cache with `"read_root": true`), so `read`, `grep` and `glob`
follow a dependency into it as `allowed.read_roots` does here. These
caches hold other projects' code and test output, which the box can
read.

### Fetching in the harness

A package no cache holds is fetched in containers, never on the host:
a package manager given a box-written project runs what the project
tells it to (verified: a `pnpm-workspace.yaml` naming a `pnpmfile`, and
an npm `--git=` option smuggled into a package spec, each ran a
box-written script under `--ignore-scripts`). The steps are the same
for every entry; only the entry's data differs.

The tool is `box_fetch` (`{ecosystem, dir, add}`), which follows the
normal ask rules: it is asked unless an allow rule says otherwise. Its
facts claim prepares the fetch on the box host before the policy
decides, so the question shows the commands, the hosts and each
manifest's changes; an allowed call runs the fetch the claim prepared.

1. **Snapshot.** Before the prompt, the daemon copies the entry's
   `manifests` out of the clone through `os.Root`: paths relative to
   the **root** of the repository holding `dir`, each a literal file
   name, alone or after `**/` (no other wildcard, so no entry can ask
   for the tree: `**` alone, `*.env` and the like are refused when the
   config is loaded), at most depth 6, never into an ignored
   directory; regular files
   only, opened non-blocking, 64 MiB each, into a scratch directory.
   The entry's `stubs` then creates, in the scratch copy, an empty file
   at the path of every file of the repository matching it (`**/` and a
   file name, which alone may hold a `*`: Cargo's `**/*.rs`), found by
   walking the clone through `os.Root` as the manifests are, so the
   download container gets those names and none of their contents:
   `cargo fetch` refuses a manifest whose targets (`src/lib.rs`, a
   `[[bench]]`, a `[[bin]]`) are missing, verified. Stubs are never
   brought back.
   The entry's `refuse` is checked on the copy: `exists` (a file whose
   presence refuses, such as pnpm's `.pnpmfile.cjs`) and `contains` (a
   manifest name and strings whose presence refuses, such as `pnpmfile`
   and `configDependencies` for pnpm: a pnpmfile changes resolution,
   so a lockfile resolved without it fails `--frozen-lockfile` in the
   box, verified). The prompt shows the ecosystem, `add`, the commands
   with `add` filled in, and each manifest's difference from the
   repository's HEAD, inline up to 100 lines and 8 KiB per file, else
   its size and line counts with the whole difference written to a file
   on the host; terminal control sequences are removed, since the text
   is the box's. What runs is this copy, whatever the box changes
   meanwhile.
2. **Download, with network, holding only the manifests.** A container
   of the box's image and user, no capabilities, a read-only root,
   mounting the scratch directory and an empty staging directory and
   nothing else (no clone, no objects, no overlay, none of your
   caches), alone on an isolated internal network of its own
   (`<box>-fetch-net`) with a sidecar of its own (`<box>-fetch-proxy`)
   allowing the entry's `hosts` alone, both removed after the fetch. The entry's `fetch.env` points its caches
   at the staging directory (`{staging}`, one subdirectory per cache
   `name`), and its `run` commands run in order in the scratch copy of
   `dir`; `{add}` expands to the `add` entries, each its own argument,
   after the `--` the template puts before it. A command holding
   `{add}` is skipped when `add` is empty (`go get`, `cargo add` need
   one); `{add?}` expands to nothing instead, so the command still runs
   (`npm install --package-lock-only`, to resolve a `package.json` the
   agent edited by hand). A `run` entry may be a list of alternatives,
   the first whose placeholders are satisfied running (pnpm: `pnpm add
   … -- {add}`, else `pnpm install --lockfile-only …`). No credential is
   given, and the sidecar takes ports 80 and 443 only and refuses private
   addresses, so a private registry, or one on your network, cannot be
   fetched from yet. Not built: a registry token as a box host setting
   for this container alone, and a host-and-port exception to the private
   address refusal for fetch containers alone. The commands run in the scratch
   copy of `dir` (a workspace member, say), the snapshot being of its
   repository's root, so a root lockfile is there.
3. **Bring back.** The daemon reads the scratch copy through `os.Root`
   (the names it copied in, and every name `back` can match beside a
   copied manifest, so a `go.sum` or a lockfile the fetch created comes
   back too; regular files, non-blocking, 64 MiB) and
   writes the clone through `os.Root`, replacing by rename. It refuses
   a clone file that no longer matches its snapshot (the box changed it
   since, or one that has appeared there since, where the fetch made
   one). `back.whole` patterns (the same literal grammar as
   `manifests`, relative to the root) are brought back whole; `back.json_fields`
   (`{"package.json": ["dependencies", "devDependencies",
   "optionalDependencies", "peerDependencies"]}`) brings back only
   those members, applied to the clone's own file, the rest of it kept.
   A manifest that changed in scratch and is in neither is refused with
   the reason (a pnpm catalog entry in the workspace file, say), so no
   setting is ever written back.
4. **Ingest, without network.** A second container, `--network none`,
   the box's mounts and the staging directory read-only, copies each
   staging cache into the box's cache of the same `name`, keeping what
   the cache holds (`cp -a --no-clobber`) except under the cache's
   `replace` paths, which are overwritten, through the shared cache
   volumes: every cache the
   shipped entries name is a directory a package manager reads files
   from by path or by hash, so the staging cache has the cache's own
   layout and a copy is the whole ingest. An entry may instead give
   `fetch.ingest` commands, run there.
5. The daemon removes the staging and scratch directories.

The box sees the ingested files at once: a cache overlay is a Docker
volume, mounted once by dockerd and shared by every container that
names it, so the ingest container writes through it, not under it.
Verified 2026-12-12: a box under runsc, and one under Kata, each looked
up a missing file, a runc container then wrote it and a new directory
through the same volume, and the box read both within a second; the
lower directory was unchanged. The agent then runs the offline step in
the box (`go mod tidy`, `npm ci`, `pnpm install --frozen-lockfile`,
`cargo build`); the guide tells the model to fetch before installing,
since an install that resolves a new package fails offline.

What remains, said plainly: the box writes the manifests, so it can put
anything it can read into them, and the download container sends them
to the entry's hosts, where box-written code may also run; so
`box_fetch` is a way out for anything the box can read, as is the Go
proxy, which fetches from whatever host a module path names. That is
why it follows the normal ask rules and its question shows exactly what
runs, prepared by the facts claim; the tool's description says so, and
docs/sandbox.md advises against an allow rule for it.

What stays code, whatever the config says: the overlays, the mounts
and their refusals (home, credentials, the project and its git
directories), the manifest grammar, where host commands run, `os.Root` on every read and write the daemon makes,
the snapshot, the two containers and what each mounts, the sidecar's
host list, and the bring-back rules. An entry chooses commands, files
and hosts; it cannot give the download container more to hold or the
box a network: what the download container holds is the files the
grammar can name, and what the box writes into them.

## Parts

Each part is a PR: `make check`, tests against the fake docker
(`internal/box/box_test.go`'s `fake`, root `box_test.go`'s
`boxDocker`), and a live run under runsc and Kata.

1. **The daemon, lifetime and network**: `lifetime: process`, the box
   id and project name, the daemon and socket, `box serve` as its
   proxy, the token and heartbeat, `finish` and the entry, grace, lock,
   manifest skeleton and sweep, `--network none`, unit state by
   project, `dataDirs`, the envelope checks, `down`, `status`, `ls`.
2. **Overlays and clones for one repository**: the machine check,
   overlays and their removal, the clone and start state, finish and
   branch-back in a throwaway container, resume, recovery,
   `files.project: clone` as the default, the `clones` guard state,
   units on the clones.
3. **The tree**: repositories below the project, worktrees,
   submodules, untracked and ignored repositories, ignored entries, the
   subdirectory start. Live on this workspace: time to start and to
   finish under runsc and Kata, and how many mounts Kata takes.
4. **Ecosystems and toolchains**: the `ecosystems` config and the
   shipped `ecosystems.json` (go, npm, pnpm, cargo, uv), caches and their
   discovery and refusals, env, the version warning, `execute
   --read-root`; `images/toolchains/` fragments (go, node, rust, uv) and the
   stacking Makefile, the C compiler.
5. **Fetching**: snapshot, the two containers, bring-back, copy
   ingest, the registry exception, `box_fetch`; live for each shipped
   entry (Go, npm, pnpm, Cargo, uv), offline install in the box after.

## Open points

- **Start time on a large tree.** 46 working trees checked out and
  their untracked files copied at every start. Part 3 measures it; if
  slow, a repository could be cloned when first written, which needs a
  mount that can change under a running box.
- **Kata and many mounts.** Each mount crosses virtio-fs; ~100 is
  untested.
- **Uncommitted changes in a branch.** Branch-back commits what you had
  not committed with the agent's work; splitting them is possible and
  not proposed.
- **Git identity.** Commits in the box are yours; a trailer naming the
  box is the alternative.
- **ssh box hosts** run the daemon on their machine, with their caches
  and clones of their repositories; `dax box pull` gains a ref argument
  to fetch a `dax/<box>/<name>` branch.
- **Computed metadata.** A Python project whose version or metadata
  is computed from its sources (`dynamic = ["version"]`) may not lock
  from manifests alone; part 5's live run checks it, and the entry's
  `stubs` (or a refusal) is the answer if it does not.
- **Other ecosystems** (pip, Poetry, Maven) are entries of the same shape;
  whether every one ingests by copying its cache is checked per entry,
  and `fetch.ingest` is the way out for one that does not.
