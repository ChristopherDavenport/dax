# A container is a workspace: the box moves into agentworkspace

Repositories:
- agentworkspace: a package `container`, a container as a `Workspace`
  and `Starter`, made by its constructor and ended by `Close`.
- dax: its box rebuilt on that package; the process box's daemon and
  the box host's relay retired.

Status: draft for discussion; nothing is built.

## Why

A workspace is where the agent works: a directory here, a container, a
machine elsewhere. agentworkspace is the module for that, and its own
plan names the missing piece: "Planned, beside them: a container
starter" (its `AGENTS.md`); "a container is a `remote` workspace whose
server runs in the container ... starting the container is a
constructor, not the interface's concern" (agentworkspace-module.md).
RFC 0001's "Open:" notes in §12 and §16 hold the contract open: "#30
will hold a container backend to `Run` and `RunStarter`, to §12's
members, and to ending its instance at close". `Descriptor` has
`KindContainer`, which nothing implements.

The container was built in dax instead:
- `internal/box` is about 5,000 non-test lines on main: the box host,
  kept boxes, units, the egress proxy and the relay.
- PR #283 adds about 8,500 more there (process boxes, the daemon,
  clones and branch-back, caches, ecosystems, `box_fetch`), and about
  2,000 outside it, in the root `box.go`, `agent` and `extension`.

Both proposals behind it say "Repository: dax. No sibling release is
needed" (box-host.md, session-box.md). The reason was to avoid a
library change. Nobody decided that a container is a product concern.

What #283 bought has been measured (`examples/box-eval`, branch
`box-eval`, unpushed, run full-1: 72 runs on Haiku). The agent passes as
often in a box as locally: 35/36 against 36/36, and the one miss was the
model's own bug. A box run costs about 8 s more when no package is
needed, and about 22 s more when one must be fetched. The box is worth
having. This proposal is about where its code lives and what it is.

## The principle, applied

Three things are tangled in today's box. They separate:

1. **The place.** A container holds the project and some mounts. It has
   no network, or reaches only named hosts, and its processes are
   contained. It ends when its owner is done. That is a workspace, and
   it belongs in agentworkspace.
2. **What is put in the place and taken back out.** This means the
   clones of your repositories, the overlays of their ignored
   directories, and the branches brought back at the end. As built it
   is tied to a docker host: overlays are volumes dockerd mounts, and
   your objects are bind-mounted read-only (`overlay.go:25-115`). It
   stays in dax, beside the container, as the checkout layer.
3. **Where dax runs its tools.**
   - In the session, acting through `Workspace` (the primitive cut).
   - Or in `dax execute`, started in the place and sent tool calls (the
     tool-call cut, execution-boundary.md).

   Either works on a container through its `Start`. Today
   `--executor` and `--workspace` exclude each other
   (`config.go:1809-1812`). After the move, `executor: in-workspace` is
   a dax setting for any workspace that can start a matching dax
   binary. A container is given one by a read-only mount; elsewhere the
   user installs it.

So "a box" stops being a thing apart in dax. A session runs in a
workspace. The workspace may be a container dax made, and dax may put
its executor there. Which cut is the default for boxes is open question
1, settled by measurement.

## agentworkspace: package `container`

### Where it lives

The package is `github.com/ChristopherDavenport/agentworkspace/container`
in the root module.
- It needs only the standard library: the docker CLI through `os/exec`,
  and the `remote` wire over HTTP/2 without TLS, which Go 1.26's
  `net/http` speaks natively.
- `tunnel/link.go` imports `coder/websocket`, so only its
  standard-library parts move to a new package under the root's
  `internal/`, which `tunnel` and `container` both import:
  - the limit constants, the `http2()` config, `h2c()` and the
    one-connection listener;
  - the client connection setup from `hub.go`;
  - the bounds check `fits` from `serve.go`.

  `tunnel` keeps its exported constants, such as `MaxStreams`, as
  aliases, and the new packages join `rootPackages` in
  `boundary_test.go`.
- A root package avoids a fourth release tag: `make release` refuses
  more than three (`Makefile:143-149`).
- `boundary_test.go:21-22` says "A container starter, or anything with a
  dependency, is a nested module". Its rule is the dependency one, and
  the comment is updated to match.

### The workspace

- `New(ctx, Config) (*Container, error)` runs the container with
  `docker run -d --init <image> sleep infinity`, as today, so docker's
  init is PID 1 and reaps orphans. It then starts the server with
  `docker exec -i` and returns once the server answers.
- The server is `Local` rooted at `Config.WorkDir`, serving the `remote`
  wire over the exec's stdin and stdout. Its binary is `Config.Server`,
  mounted read-only.
- `*Container` is a `Workspace`, a `Starter` and `ReadRooted`. When
  `Config.Servers` names servers, it is also a `ServerProvider`. The
  in-box server wraps its `Local` in an `agentworkspace.Offer` of those
  servers, and the wire carries the offer as `remote` already does.
- If the server dies while the container lives, `New`'s supervisor
  starts it again once, keeping the instance. A second death fails
  every later call with `ErrClosed`.
- `Descriptor`:
  - `kind` is `container`, overriding remote's `remote`.
  - `ref` is the image digest.
  - `instance` is the container's id, new with every `New`.
  - `host` names the docker host when it is not the local one.
- `Env` is exactly `Config.Env`, as RFC §4 and `RunStarter` require
  (`start.go:353-383`). An image's own `ENV` (`PATH`,
  `RUSTUP_TOOLCHAIN`) is not added behind the caller's back.
  `container.ImageEnv(ctx, image)` reads it, so a caller that wants it
  passes it in.
- Reach is `descendants`, the in-box `Local`'s. Everything ends at
  `Close`, with the container.
- `Connect`/`Forward`: the server dials the in-box address and carries
  the bytes over the link, with no host listener. `workspacetest` gains
  a `Backend` option to replace its loopback `connects` case
  (`workspacetest.go:872-886`) with one that dials inside the backend.

### Config

| Field | Meaning |
|---|---|
| `Image`, `Runtime`, `User` | `Runtime` is `runsc`, `kata`, `runc` or any runtime name. |
| `Name` | Optional. A stable name lets `Open` find the container later. |
| `WorkDir` | The server's root. |
| `Env` | Exactly the processes' environment (above). |
| `Mounts` | Bind directories and named volumes, read-write or read-only. `Close` never removes a volume the caller named. |
| `Tmpfs` | Paths with sizes. Cargo, for one, wants a writable home. |
| `ReadRoots` | Declared explicitly, since writable cache overlays are not read roots. |
| `Servers` | The servers to offer: command, the names of the secret variables each one takes, and whether it needs an output filter. |
| `EnvFile` | A host file passed with `--env-file`, so a unit's secrets are never in the arguments. Its variables reach the in-box server process only. The server hands each to the offered servers that name it, never to `Local`'s processes, whose `Env` stays exactly `Config.Env`. |
| `Network` | `none`, or `allow` with host names, served by the egress sidecar. |
| `Limits` | CPUs, memory, PIDs. PIDs is `--pids-limit` plus `--ulimit nproc` for gVisor and Kata (`box.go:963-969`). On Kata, CPUs and memory go through its `default_vcpus`/`default_memory` annotations. |
| `Labels` | The program's prefix, so a sweep finds only its own. |
| `State` | The directory holding the containers' locks. |
| `Keep` | Labels the container as kept: no sweep, outlives its maker. |
| `Server`, `Proxy` | Host paths of the binaries that serve the workspace and run the egress sidecar, mounted read-only. |

- The server and the proxy are functions, `container.Serve` and
  `container.ServeProxy`. A program runs them as hidden subcommands of
  its own binary. In dax, `ServeProxy` replaces `dax box proxy`, and
  `Serve` is a new subcommand: `dax execute` is the MCP executor, not
  this server.
- `Serve` takes the output filter that `Offer` requires for a server
  holding secrets. The root module cannot import a redactor, so the
  program supplies it: dax passes agentredact's.
- A small `cmd/agentworkspace` offers both functions for programs that
  would rather mount that. It has no filter, so it refuses to offer a
  server that takes secrets.
- `Network: allow` uses an internal network with an isolated gateway
  (`gateway_mode_ipv4=isolated`). The option is read back after the
  network is made. Docker 28 or newer is required and checked.
- The hardening is #283's: no capabilities, a read-only root, tmpfs for
  `/tmp`, `no-new-privileges`, the given user, and the limits.

### Lifetime, ownership and sweeping

- `New` takes the container's lock, an exclusive flock in `State`, and
  holds it until `Close`.
- `Close` on a container this value made:
  1. Ends the in-box processes, INT, then TERM, then KILL, through the
     server.
  2. Removes the container, its sidecar, its network, and any volume
     `New` made.
  3. Releases the lock.
- A `Keep` container drops to a shared lock once it is made, so other
  sessions can `Open` it while its maker runs. It survives `Close`: its
  maker closes the link, releases its lock, and the container stays.
- `New` writes a `Keep` container's `WorkDir`, `Env`, `ReadRoots` and
  `Servers` to `State`, because `Open` takes no `Config`.
- `Open(ctx, name, state)` attaches to an existing container under a
  shared lock. `Close` on an opened container closes the link only.
- `List(ctx, labels, state)` reports the containers carrying the labels:
  name, kept or not, running or not, and whether a lock is held.
- `Remove(ctx, name, state)` takes the exclusive lock and ends a
  container.
- The RFC text "ending its instance at close" becomes "ending at close
  the instance it started, unless it was made to be kept". That
  amendment goes with stage 3.
- `Sweep(ctx, labels, state, recover)` considers only containers that
  carry the labels, have a lock file in `state`, are not `Keep`, and
  whose lock it can take.
  - It calls `recover(name)` while holding the lock, and removes the
    container only if that succeeds.
  - A container with no lock file there is someone else's and is left
    alone. That covers another state directory, or another machine on a
    shared docker host.
- `Run(ctx, RunConfig)` runs a one-shot container with the same
  hardening and the same network choices, for work that is not the
  workspace's: bringing branches back, a fetch.

### Tests

- The conformance tables (`workspacetest.Run`, `RunStarter`,
  `RunReadRoots`) run against a real container under a `docker` build
  tag: runc in CI, runsc and Kata on a developer's machine.
- For the tables, the test's temporary directory is mounted at the same
  path, and the test image carries `sh`, `setsid` and `stty`.
- FIFOs under gVisor and Kata are unverified. Running the tables there
  is the first step of stage 1. A runtime that fails a case is
  documented as failing it.
- Unit tests run against a fake docker runner otherwise.

The estimate is 3,500 to 4,500 non-test lines. Most of it is moved from
`internal/box`: the run arguments and lifecycle, `proxy.go`, the network
helpers and the volume code. The new parts are the supervisor, `Open`,
the locks and `Sweep`, and the `Connect` path.

## dax after the move

### What stays in dax

- **The box config and its validation**, host profiles, `box.tighten`,
  admin limits, and the CLI.
- **`box.confine` for containers dax made on a local docker.**
  - Today it is read from the executor's handshake through the relay,
    and `confineBox` returns nothing without an executor
    (`confine.go:341`).
  - It is rebuilt on the `container.Config` dax passed to `New`. That
    is dax's own statement about its own `docker run`, so it holds
    under either cut.
  - A container on another host, reached through a workspace server
    there, gets no `box.confine`: RFC §13 forbids relaxing policy on a
    workspace's own word.
- **The checkout layer.** It makes the clones and hands their
  directories and its overlay volumes to `Config.Mounts`. Finishing
  keeps today's order (`finish.go:97-145`):
  1. Commit worktrees under `/tmp` or home with `Exec` in the live box.
  2. `Close`. The agent's processes are now gone, so refs cannot move.
  3. Bring the branches back with `branch-back` in a `container.Run`
     over the volumes it owns. Git never runs on the host over a clone.
  4. Remove the volumes.

  The checkout layer keeps its own manifest and lock in its state
  directory, as `finish.go` does today. It holds the lock from the
  clones until step 4 succeeds, and deletes the manifest only then.
  - It sweeps its own state directories at start, whether or not a
    container still exists (`daemon.go:977-1028` today).
  - If the crashed session's container is still running, recovery
    starts at step 1. Otherwise it starts at step 3.
  - A failed step leaves the manifest for the next sweep.

  `container.Sweep` is then only the container's half. dax's `recover`
  for it runs steps 1 and 2.
- **Ecosystems as config.** Which caches to mount, and which variables
  make a toolchain offline, are turned into `Mounts`, `Tmpfs` and
  `Env`, with `ImageEnv` underneath.
- **The executor option**, for any workspace that can start a dax
  binary.
- **`box_fetch`**, as an extension over `container.Run` with `Network:
  allow`, if it is kept (open question 5).

### Today's features, one by one

Each feature is marked keep, move, change or drop, for the user to
confirm.

| Feature today | After |
|---|---|
| process box made per session, ended at exit | keep: `New`/`Close` in the session |
| a box per session (two dax processes in one project) | keep locally: a `Name` and a lock per session. Over a remote host, see the last rows. |
| daemon, reattach and grace period | drop: the session owns its container. A crashed session's box is recovered and swept at the next start. A resumed session gets a fresh box from its finish branches (`boxresume.go`, kept). |
| `box_fetch` sidecar run by the daemon (`daemon.go:47-55`) | move: run by the session over `container.Run`, or dropped |
| `box.checkout` (a git URL and ref that an ssh box host clones and keeps on its own machine, `config.go:585-591`) | follows open question 3: something on the far host must keep the clone |
| kept boxes (`lifetime: kept`) | keep: `Keep`, `Open`, `Remove` |
| `dax box status`, `dax box down` | keep: thin commands over `container.List` and `Remove` |
| `dax box pull` (bundle the box host checkout's HEAD into your repository, `box.go:1343-1400`) | keep, by open question 3's answer: `branch-back` in a `container.Run` on that host, fetched to you |
| MCP units in containers | move: a unit is a `Keep` or per-session container offering its server through `ServerProvider`. Secrets go in `EnvFile`. Redaction of what a unit returns, and the admin unit rules, stay dax's. |
| admin limits on boxes (CPU, memory, images), `box.tighten`, host profiles | keep: dax checks them before `New` |
| one-project forced commands on the box host | change: the far side's workspace server is pinned to one project by its own config |
| box host over ssh, no listener on the far side | open question 3 |

The estimate for dax's box code after the move:
- at least 6,200 non-test lines without `box_fetch`, before the box
  config and unit code, and about 10,000 with it, of the roughly 15,500
  main and #283 hold together;
- agentworkspace gains 3,500 to 4,500 lines, held to the workspace
  contract and its tables.

The point is not a smaller total. It is that the container meets the
workspace contract, its conformance is tested, and any program built on
agentworkspace can use it.

## Stages

0. **Fix main first.**
   - Every box on main has a hole, `internet: off` included, because each
     gets an internal network (main `box.go:750, 822`) whose gateway
     reaches host services.
   - #283's `b228210`, `c28f9bb` and `58e46ae` go to main as a small PR.
   - Its release note says that Docker before 28 is refused, and that
     existing kept boxes must be removed with `dax box down` and made
     again.
1. **agentworkspace `container`, and a release.**
   - First, the link code into `internal/`, and the tables on runsc and
     Kata (FIFOs).
   - Then `New`, `Close`, `Mounts`, `Tmpfs`, `Env`/`ImageEnv`, `Limits`,
     both networks with the sidecar, the server and its supervisor,
     `Serve`/`ServeProxy`, the locks, `Sweep`, `Run`, and the tables
     under the build tag.
   - `Keep` and `Open` may wait for stage 3.
2. **dax process boxes on it.**
   - A session with a box makes a `container.Container`, acts through
     it or starts its executor in it, and finishes through the checkout
     layer.
   - `box.confine` is rebuilt on the `Config`.
   - `box_fetch` is moved onto `container.Run` or dropped, decided
     before this stage.
   - Local process boxes without MCP units stop using the daemon and
     the relay. Both stay in the tree for kept boxes, boxes with units
     and the ssh host.
   - `examples/box-eval` runs again and must match full-1's pass rate
     and timing. If `box_fetch` was dropped, the comparison leaves out
     the 12 new-package runs, which cannot pass without it.
3. **The rest.**
   - `Keep` and `Open`, with the RFC amendment.
   - Units as containers offering servers.
   - The remote host by open question 3's answer.
   - Then `daemon.go`, `relay.go` and the box host's old code are
     deleted.

PR #283 is not merged as it is. Its images, ecosystems config, clone
and branch-back code, Kata annotations and network fixes are carried
into stages 0 to 2.

## Open questions

1. **The default cut for boxes.**
   - The executor in the container keeps the inspections (grep, the bash
     analyzer, the facts) inside the sandbox, as execution-boundary.md
     argued. Each call costs a facts request plus the call itself.
   - The primitive cut puts no dax *executor* in the box; the
     workspace server still goes in, and so does `branch-back`, in its
     own one-shot container.
   - execution-boundary.md's other objection was that a sandbox could
     feed the inspections whatever it chooses to serve. For a container
     dax made, holding only the project, a lying box can mislead them
     only about itself.
   - Measure it with a third box-eval arm, the primitive cut on the
     container, once stage 1 exists. Then set the default.
2. **Where the checkout layer lives**: dax (this draft), a package in
   agentworkspace, or a module of its own. Today it is docker-specific,
   which argues for keeping it with its one user.
3. **The remote docker host.** Choices:
   - a workspace server on the far side over `tunnel`. That needs a
     listener or an ssh-forwarded socket, and `dax workspace` serving a
     container is new work.
   - Or keep today's ssh-stdio box host for that case alone, on the
     daemon and relay.
   - In both cases a remote box gets no `box.confine`.
4. **Kept boxes**: build `Keep`/`Open` with the RFC amendment, or drop
   kept boxes and units' long-lived containers.
5. **`box_fetch`.**
   - It worked in every run that needed one (12/12).
   - In 4 of the 9 warm-cache runs it was called before trying the
     cache, and its snapshot misses edits made in the same response.
   - Whether its weight (about 3,800 code lines) pays depends on how
     often real sessions add packages. Count that in the session history
     before stage 2.
