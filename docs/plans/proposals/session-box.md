# A session's box: made at start, gone at exit, its work left as branches

Repository: dax. No sibling release is needed: everything here is the
box host's (`internal/box`, `box.go`), the executor it relays to, and
the session's side of the executor connection.

Draft 8 (2026-12-12; reviewed until nothing blocked). Draft 2 replaced `GOCACHEPROG` with overlays for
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
  the project builds with (Go, Node and TypeScript first), the same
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
7. Not only Go: TypeScript (Node) as well, so nothing here may be one
   language's mechanism.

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
6. The repository is pinned: `refs/dax/<box>/start` and
   `refs/dax/<box>/stash` hold what the clone borrows, so no `gc`
   prunes it. Finish removes them.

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

## 4. Caches, toolchains, fetching

### Caches

A cache is an overlay of the host's cache directory at its own path,
with its variable set to that path. Warm as here; the box's writes
stay in the box. The box host config lists them per ecosystem; the
defaults, when the host has the directory:

| Ecosystem | Directory | In the box |
|---|---|---|
| Go modules | `go env GOMODCACHE` | `GOMODCACHE`, `GOPROXY=off`, `GOSUMDB=off` |
| Go builds | `go env GOCACHE` | `GOCACHE` |
| npm | `npm config get cache` | `npm_config_cache`, `npm_config_offline=true` |
| pnpm | `pnpm store path` | `npm_config_store_dir`, offline |

`GOSUMDB=off` because the box cannot reach `sum.golang.org`: what it
reads was verified against it on the host, when the host's `go`
fetched it into your cache or `box_fetch` did (below), and
`go.sum` still pins every module.

The directories are asked in an empty directory of the daemon's, with
`GOENV=off` for Go and `COREPACK_ENABLE_PROJECT_SPEC=0` for Node, so a
project's `.npmrc` or `go.env` cannot name one; a directory that is the
home, one of its ancestors, or holds credentials (`.ssh`, `.gnupg`,
`.config/gh`, `.docker`, `.aws`) is refused.

The module cache is also a read root of the box's `dax execute`
(`execute.go` gains `--read-root`, repeated), so `read`, `grep` and
`glob` follow a dependency into it. These caches hold other projects'
code and test output, which the box can read.

### Toolchains

A cache entry is keyed by its toolchain, so the images carry the
host's versions: `images/go`, `images/node` (Node, npm, pnpm;
TypeScript is the project's dependency), and `images/full` (both, for a
project of Go and TypeScript, as a unit has one image); the base gains
`gcc` and `libc6-dev` for cgo and `go test -race`. `images/Makefile`
takes each version from the host (`go env GOVERSION`, `node
--version`) and checks the archive against the release's published
sums. At start the daemon compares the box's versions with the host's
and warns on a difference.

### Fetching in the harness

A package no cache holds is fetched in containers, never on the
host: a package manager given a box-written project runs what the
project tells it to (verified: a `pnpm-workspace.yaml` naming a
`pnpmfile`, and an npm `--git=` option smuggled into a package spec,
each ran a box-written script under `--ignore-scripts`), so no list of
refused forms is enough, and the fix is to run it where that does not
matter.

The tool is `box_fetch` (`{ecosystem, dir, add}`: `add` the packages
to add, `module@version` or `@latest` for Go, a name and range for npm
and pnpm), which asks every time by default and shows what it would
run. It is two containers, because whatever runs with a network must hold
as little as it can: a registry that serves downloads also takes
uploads (`npm publish`, with a token the script brings), and the
sidecar tunnels HTTPS, so it cannot tell one from the other.

1. **Resolve and download, with network, holding only the manifests.** The daemon
   copies the manifests out of the clone through `os.Root` (`go.mod`,
   `go.sum`, and the `go.mod` of each module a `replace` names inside
   the project, one outside it refused; or `package.json`, the lockfile,
   every workspace member's `package.json` and the workspace file) into
   a scratch directory, with an empty staging cache beside it. The
   container mounts those two and nothing else (no clone, no objects,
   no overlay, none of your caches), with the box's image and user, no
   capabilities, a read-only root, and the egress sidecar the box host
   already has, allowing the registry hosts alone (`proxy.golang.org`
   and `sum.golang.org`, which served zips directly when checked on
   2026-12-12; `registry.npmjs.org`; or the box host config's). It runs
   the ecosystem's commands with scripts off, each `add` entry after
   `--`: `go get <add>` then `go mod download all` (a bare `go mod
   download` misses indirect dependencies: verified), with
   `GOMODCACHE` the staging cache and `GOTOOLCHAIN=local`; `npm install
   --package-lock-only --ignore-scripts` then `npm pack
   --pack-destination <staging>` of each lockfile package; `pnpm add --lockfile-only
   --ignore-scripts --ignore-pnpmfile` then `pnpm fetch
   --ignore-pnpmfile` into a staging store. A project whose pnpm
   setup loads code (a `.pnpmfile.cjs`, or the text `pnpmfile` or
   `configDependencies` anywhere in its workspace file or
   `package.json`, erring towards refusing) is refused with the
   reason: a pnpmfile changes resolution, so a lockfile resolved
   without it fails `--frozen-lockfile` in the box (verified). The
   other settings (overrides, catalogs, `patchedDependencies`) are
   copied unchanged, with the patch files they name, through
   `os.Root`, from inside the project only. (npm's staging is tarballs, from `npm
   pack`, since `npm cache add` stores content by hash.)
2. The daemon brings the changes back into the clone. It reads the
   scratch directory through `os.Root` as well, only the names it
   copied in, only regular files, opened non-blocking with a 64 MiB
   cap, and writes through `os.Root` on the clone, replacing by
   rename, and refuses a file of the clone that no longer matches what
   it snapshotted (the box changed it since the prompt). What it brings
   back is the result, never its own edits:
   `go.mod`, `go.sum` and the lockfile whole; from each scratch
   `package.json`, only the dependency fields (`dependencies`,
   `devDependencies`, `optionalDependencies`, `peerDependencies`),
   applied to the clone's own `package.json`, the rest of it kept.
   The workspace file is never brought back; an `add` that would
   change it (a catalog entry) is refused with the reason.
3. **Ingest, without network.** A second container, `--network none`,
   with the box's mounts and the staging cache read-only, writes what
   the box's caches lack from staging into them, through the shared
   cache volumes: Go, `go mod download all` in `dir` with
   `GOPROXY=file://<staging>/cache/download`; npm, `npm cache add` of
   each staged tarball (verified to serve `npm ci --offline`); pnpm, to
   be settled in part 5 (`pnpm store add` of a tarball records a
   `file:` package that a frozen offline install refuses: verified; a
   copy of the staged store's content files and index is the
   candidate).
4. The daemon removes the staging and scratch directories.

The box sees the ingested packages at once: a cache overlay is a
Docker volume, mounted once by dockerd and shared by every container
that names it, so the ingest container writes through it, not under
it. Verified 2026-12-12: a box under runsc, and one under Kata, each
looked up a missing file, a runc container then wrote it and a new
directory through the same volume, and the box read both within a
second; the lower directory was unchanged. The agent then runs the
offline step in the box: `go mod tidy`, `npm ci`, `pnpm install
--frozen-lockfile`. `npm install` of a package the lockfile lacks
still fails offline, so the guide tells the model to fetch first.

No credential by default. A private registry's token is a box host
setting, given to the first container alone; the README says to give a
read-only one. The egress sidecar refuses private addresses and ports
other than 80 and 443 (`internal/box/proxy.go`), so a registry on your
network needs the box host config to name it, host and port, as an
exception for fetch containers alone.

What remains, said plainly: the box writes the manifests, so it can
put anything it can read into them, and the first container sends
them to the registry hosts, where box-written code may also run; so
`box_fetch` is a way out for anything the box can read. The public Go
proxy also fetches from whatever host a module path names. This is
why it asks every time, and on exactly what runs: the daemon copies
the manifests into the scratch directory before the prompt, the prompt
shows the packages to add and that copy's difference from the
repository's HEAD (terminal control sequences removed, since the text
is the box's), and step 1 runs on that copy, whatever the box changes
meanwhile. Each file's difference is shown inline up to 100 lines and
8 KiB; a larger one (a lockfile, usually) is shown as its size and
line counts, with the whole difference written to a file on the host
the prompt names, so a lockfile does not hide a `package.json`. So a manifest carrying more than
dependencies is visible; the tool's description
says so, and the README advises against an allow rule for it.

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
4. **Caches and toolchains**: the cache table and its discovery,
   `execute --read-root`, `images/node`, `images/full`, the C compiler,
   versions from the host, the warning.
5. **Fetching**: the two fetch containers, the registry exception,
   `box_fetch`, Go, then npm, then pnpm's ingest settled.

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
- **Other ecosystems** (pip, cargo) are rows in the cache table and
  fetchers of the same shape.
