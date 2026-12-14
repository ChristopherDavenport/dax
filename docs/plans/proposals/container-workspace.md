# A container is a workspace: the box moves into agentworkspace

Repositories:
- agentworkspace: a package `container`. First, a container's lifecycle
  (made by its constructor, ended by `Close`), its networks, one-shot
  runs, and the argv that runs a program in it. Later, the container as
  a full `Workspace` and `Starter`. The container is one kind of place
  among agentworkspace's others (`Local`, `remote`). The parts that
  serve any place, `ecosystem` and `fetch`, sit beside it, not in it
  (workspace-offering.md, "Places and the parts that serve them").
- agentworkspace: a package `checkout` in the root module, which turns a
  location into what a place works on and brings the work back, with a
  docker backend over `container`.
- dax: its box rebuilt on those; the process box's daemon and
  the box host's relay retired.

Status: draft for discussion; nothing is built. This is stage 3 of
[workspace-offering.md](workspace-offering.md), which settles where the
tools run: always in the place, as its offering.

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
   becomes agentworkspace's `checkout`, a package in the root module, with the
   docker part as one backend (workspace-offering.md, "From a location
   to a place"). Any maker of an isolated place needs it, not only
   dax.
3. **The tools.** These are the place's offering
   (workspace-offering.md): the standard workspace tools, served in the
   place and started through the container's `ExecArgv`, the way local
   work is served in process. The session never acts on a container
   through the primitive interface.

So "a box" stops being a thing apart in dax. A session connects to a
workspace's offering, and the workspace may be a container dax made.

For dax, the container therefore needs its lifecycle, `Run`, and
`ExecArgv(argv)`: the `docker exec -i` command line that runs a program
in it. dax's existing executor client runs that argv and speaks MCP over
its pipes (`agent/executor.go:111-118`), as the box does today
(`box.go:238`).
- The offering is never signalled. Its stdin closes, then the container
  is removed.
- So stage 1 needs no `Starter`, and no signal helper in the box.

The full primitive `Workspace`, described below as "The full workspace"
(`Serve`, the `remote` wire, `Connect`, offered servers through
`Offer`), is for programs that want the plain interface. It is built
after dax's boxes move, and the conformance tables hold it to the whole
contract.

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

### The container (stage 1)

- `New(ctx, Config) (*Container, error)` runs the container with
  `docker run -d --init <image> sleep infinity`, as today, so docker's
  init is PID 1 and reaps orphans.
- `ExecArgv(argv []string) []string` returns the `docker exec -i`
  command line for running a program in it, with the user, work
  directory and environment of the `Config`. `docker exec` cannot
  remove the image's `ENV`, so such a program sees the image's
  environment with `Config.Env` over it. The exactness rule below holds
  for the full workspace only.
- `Descriptor`, `Close`, `Run` and the rest of this section follow.

### The full workspace (after dax's boxes move)

- With `Config.Server` set, `New` also starts the workspace server with
  `docker exec -i` and returns once it answers.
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
| `Name` | Optional. A stable name, which `List`, `Remove` and the sweep report. |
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
  1. Once the full workspace exists, ends the in-box processes through
     the server: INT, then TERM, then KILL. In stage 1 there is no
     server. The caller first closes the offering's stdin and waits for
     it to exit, which ends its processes properly, because `docker stop`
     signals only PID 1, and `docker exec` processes are killed when the
     PID namespace ends. Between the two, the caller may still run
     commands through `ExecArgv`, such as `checkout`'s pack command.
  2. Removes the container, its sidecar, its network, and any volume
     `New` made.
  3. Releases the lock.
- Every container ends with its maker. There are no kept containers,
  and so no `Open`. The session history holds no use of dax's kept
  boxes, and RFC 0001's "ending its instance at close" holds as it is.
- `List(ctx, labels, state)` reports the containers carrying the labels:
  name, running or not, and whether a lock is held.
- `Remove(ctx, name, state)` takes the exclusive lock and ends a
  container.
- `Sweep(ctx, labels, state, recover)` considers only containers that
  carry the labels, have a lock file in `state`, and whose lock it can
  take.
  - It calls `recover(name)` while holding the lock, and removes the
    container only if that succeeds.
  - A container with no lock file there is someone else's and is left
    alone. That covers another state directory, or another machine on a
    shared docker host.
- `Run(ctx, RunConfig)` runs a one-shot container with the same
  hardening and the same network choices, for work that is not the
  workspace's: a fetch, and a return's pack command after a crash.

### Tests

- The conformance tables (`workspacetest.Run`, `RunStarter`,
  `RunReadRoots`) run against a real container under a `docker` build
  tag: runc in CI, runsc and Kata on a developer's machine.
- For the tables, the test's temporary directory is mounted at the same
  path, and the test image carries `sh`, `setsid` and `stty`.
- FIFOs under gVisor and Kata are unverified. Running the tables there
  is the first step of the full workspace stage. A runtime that fails a
  case is documented as failing it.
- Stage 1 is tested by unit tests against the fake runner, plus a
  build-tagged test that makes, runs in, and ends a container on each
  runtime.

The estimate is 3,500 to 4,500 non-test lines. Most of it is moved from
`internal/box`: the run arguments and lifecycle, `proxy.go`, the network
helpers and the volume code. The new parts are the supervisor, the
locks and `Sweep`, and the `Connect` path.

## dax after the move

### What stays in dax

- **The box config and its validation**, host profiles, `box.tighten`,
  admin limits, and the CLI.
- **`box.confine` for containers dax made on a local docker.**
  - Today it is read from the executor's handshake through the relay,
    and `confineBox` returns nothing without an executor
    (`confine.go:341`).
  - It is rebuilt on the `container.Config` dax passed to `New`. That
    is dax's own statement about its own `docker run`, and it no longer
    depends on the relay.
  - A container made on another host gets `box.confine` only from the
    maker offering `dax box host` serves over the person's ssh
    (open question 3). RFC §13 forbids relaxing policy on a workspace's
    own word.
- **Calling `checkout`.** dax keeps the `box.files` config, the
  checkouts allow list and the messages. The work itself is
  agentworkspace's `checkout` package in the root module, with its docker backend. It makes
  the clones and hands their directories and its overlay volumes to
  `Config.Mounts`. Its return moves the work only as packs
  (workspace-offering.md, "Isolation"):
  1. Close the offering's stdin and wait for it to exit.
  2. Run the pack command through `ExecArgv`. It first ends every
     process in the box but the init, its `sleep` child and itself,
     since a detached one outlives the offering.
     Then it commits what is left, worktrees under `/tmp` or home
     included, and streams one bundle per repository to its output.
     The host saves each as it arrives.
  3. `Close`, which removes the container.
  4. On the host, take each repository's identity from the manifest,
     verify each bundle and fetch it into the person's repository with
     every object checked, under branch names the host chooses. Host
     git never opens a clone.
  5. Remove the volumes.

  Today's order (`finish.go:97-145`) is the same, except that the
  bundles come from a second container over the volumes. That container
  is now only for recovery.

  `checkout` keeps its own manifest and lock in its state directory,
  as `finish.go` does today. It holds the lock from the clones until
  step 5 succeeds, and deletes the manifest only then.
  - It sweeps its own state directories at start, whether or not a
    container still exists (`daemon.go:977-1028` today).
  - If the crashed session's container is still running, recovery
    starts at step 2. If it is gone, the bundles already saved are
    used. Otherwise the same pack command runs in a `container.Run`
    with no network over the volumes, and recovery goes on at step 4;
    worktrees under `/tmp` are then lost, and the return says so.
  - A failed step leaves the manifest for the next sweep.

  `container.Sweep` is then only the container's half. The `recover`
  dax passes it calls `checkout` for step 2: after a crash there is no
  offering's stdin to close.
- **Applying ecosystems to its boxes.** The contract and its entries
  live in agentworkspace's `ecosystem` package, which gives a language
  what it needs in an isolated place, whatever the kind of place
  (workspace-offering.md, "Places and the parts that serve them"). dax
  turns the plan it returns into `Mounts`, `Tmpfs` and `Env`, with
  `ImageEnv` underneath. The entries' notes go into the place statement.
- **Starting the offering** in the container through `ExecArgv`, with
  the dax binary mounted read-only.
- **`box_fetch`, as a maker operation.** The tool and its policy
  question stay in `ext/boxfetch`. It runs agentworkspace's `fetch`
  with `container.Run` as the runner, and `checkout`'s docker backend
  ingests the result into the box's overlays.

### Today's features, one by one

Each feature is marked keep, move, change or drop, for the user to
confirm.

| Feature today | After |
|---|---|
| process box made per session, ended at exit | keep: `New`/`Close` in the session |
| a box per session (two dax processes in one project) | keep locally: a `Name` and a lock per session. Over a remote host, see the last rows. |
| daemon, reattach and grace period | drop: the session owns its container. A crashed session's box is recovered and swept at the next start. A resumed session gets a fresh box from its finish branches (`boxresume.go`, kept). |
| `box_fetch` sidecar run by the daemon (`daemon.go:47-55`) | move: agentworkspace `fetch`, run by the session with `container.Run` as its runner |
| `box.checkout` (a git URL and ref that an ssh box host clones and keeps on its own machine, `config.go:585-591`) | follows open question 3: something on the far host must keep the clone |
| kept boxes (`lifetime: kept`) | drop: never used in the session history |
| `dax box status`, `dax box down` | keep: thin commands over `container.List` and `Remove`, for leftover boxes |
| `dax box pull` (bundle the box host checkout's HEAD into your repository, `box.go:1343-1400`) | keep, through `dax box host`: the pack command run on that host, its bundle streamed to you and fetched with every object checked |
| MCP units in containers | move: a unit is a per-session container, and its server runs as stdio MCP through `ExecArgv`, with no `ServerProvider`. Secrets go in `EnvFile`. Redaction of what a unit returns, and the admin unit rules, stay dax's. |
| `box.files: rw` (the person's project and real `.git` mounted read-write) | change (the user's decision to keep it): the working tree stays read-write, but each repository's `.git` is covered by the place's own git directory, which shares the person's objects read-only. The agent commits freely and the commits return as packs; the real `.git` is never mounted writable. A covered repository cannot be moved by renaming its parent, and repositories the session creates are disabled at the return (workspace-offering.md, "rw mode in detail"). rw is an explicit per-project choice and is not isolated: the person's tools run what the box writes in the live tree; clone mode is the isolated one |
| admin limits on boxes (CPU, memory, images), `box.tighten`, host profiles | keep: dax checks them before `New` |
| one-project forced commands on the box host | keep: with `dax box host` over ssh (open question 3), the ssh forced command pins it to one project, as today |
| box host over ssh, no listener on the far side | open question 3 |

The estimate for dax's box code after the move:
- at least 6,200 non-test lines without `box_fetch`, before the box
  config and unit code, of the roughly 15,500 main and #283 hold
  together, before `checkout` moves. The checkout layer's core files
  hold about 3,450 of them, and about 90% of that moves to `checkout`
  with its docker backend;
- `box_fetch` and ecosystems hold about 5,560 non-test lines on #283,
  of which about 2,500 are generic and move to agentworkspace's
  `ecosystem` and `fetch` (workspace-offering.md). Of the rest, the
  box-specific 2,170 go mostly to `checkout`'s docker backend, dax's
  maker config keeps its part, and the daemon's fetch methods go. The
  harness's 890 stay in `ext/boxfetch`;
- agentworkspace gains 3,500 to 4,500 lines for `container`, held to
  the workspace contract and its tables, and about 2,500 for
  `ecosystem` and `fetch`.

The point is not a smaller total. It is that the container meets the
workspace contract, its conformance is tested, and any program built on
agentworkspace can use it.

## Stages

0. **Fix main first.**
   - First, main's box host checkouts: host git runs in a directory the
     box writes. Main refuses `box.checkout` until clone mode
     (workspace-offering.md, stage 0, which also asks the user about
     main's unguarded local box).
   - Every box on main has a hole, `internet: off` included, because each
     gets an internal network (main `box.go:750, 822`) whose gateway
     reaches host services.
   - #283's `b228210`, `c28f9bb` and `58e46ae` go to main as a small PR.
   - Its release note says that Docker before 28 is refused, and that
     existing kept boxes must be removed with `dax box down` and made
     again.
1. **agentworkspace `container` and `checkout`, and their release.**
   - `ecosystem` and the `fetch` it relies on are already released, with
     the place statement (workspace-offering.md, stage 2). `container.Run`
     becomes `fetch`'s first real runner here, through an adapter in
     `checkout`'s docker package.
   - What dax needs: `New`, `Close`, `Mounts`, `Tmpfs`, `Env`/`ImageEnv`,
     `Limits`, both networks with the sidecar and `ServeProxy`, the
     locks, `Sweep` and `Run`.
   - `ExecArgv`, which dax's executor client runs to start the offering
     and `checkout` runs for its pack command at the end. There is no
     `Starter` and no signal helper.
   - `checkout`, a package in the root module, released with the root (no
     tag of its own): the walk, clones, return, manifest, lock
     and sweep, with its docker backend, which implements the root's
     new `Maker` interface (workspace-offering.md, "All of it as
     MCP").
   - The full primitive `Workspace` (the link code into `internal/`,
     `Serve` and its supervisor, `Connect`, `Servers`, and the tables on
     runc, runsc and Kata) comes after stage 2. It is not on dax's path.
2. **dax process boxes on it.**
   - A session with a box drives the maker offering in process, which
     `checkout`'s docker package implements. It makes a
     `container.Container`, runs the
     workspace offering in it through `ExecArgv`, and finishes through
     `checkout`.
   - `box.confine` is rebuilt on the `Config`.
   - `box_fetch` runs `fetch` with `container.Run` as its runner, with
     its fixes (workspace-offering.md), and `checkout` ingests the
     result.
   - Kept boxes are removed from dax's config and code.
   - Local process boxes without MCP units stop using the daemon and
     the relay. Both stay in the tree for boxes with units and the ssh
     host.
   - `examples/box-eval` runs again and must match full-1's pass rate
     and timing, the 12 new-package runs included.
3. **The rest.**
   - Units as per-session containers offering servers.
   - The remote host by open question 3's answer.
   - Then `daemon.go`, `relay.go` and the box host's old code are
     deleted.

PR #283 is not merged as it is. Its images, ecosystems config, clone
and branch-back code, Kata annotations and network fixes are carried
into stages 0 to 2.

## Open questions

1. **The cut for boxes** is settled by workspace-offering.md: the
   offering runs in the place, so the inspections (grep, the bash
   analyzer, the facts) stay in the sandbox.
2. **Where the checkout layer lives.** Decided by the user: in
   agentworkspace, as a package in the root module, `checkout`, because turning
   a location into a place is every isolated maker's job. About 78% of
   its 3,450 lines on #283 is generic already. The docker part is one
   backend, and ingesting a fetch belongs to it. The package owns the
   rule that host git never runs over a directory a place could write,
   which clone mode meets and rw mode, by the user's choice per
   project, does not (workspace-offering.md). The user first chose a module
   of its own; the user later chose a package in the root module, since it
   needs no dependency.
3. **The remote docker host.** The session reaches the offering the same
   way there, over ssh stdio with no listener. The question was who
   makes the container on that host and keeps its checkouts. It is
   decided below.
   - A small far-side command, `dax box host`, built on `container`
     and `checkout`. It serves the maker offering over ssh stdio. Under
     the person's forced command it dispatches on
     `SSH_ORIGINAL_COMMAND`: `maker`, or `attach <id>`, which pipes that
     place's workspace offering.

   Decided by the user: `dax box host`, built last, in stage 3. The
   channel is the maker offering it serves over ssh stdio: plain MCP,
   with the made statement as a resource and `make`, `fetch`, `return`
   and `sweep` as tools (workspace-offering.md, "All of it as MCP").
4. **Kept boxes.** Decided by the user: dropped. The session
   history holds 25 box sessions, all with process lifetime, and no box
   config that keeps one.
5. **`box_fetch`.** Kept (the user's decision).
   - It worked in every run that needed one (12/12).
   - In real dax sessions, 21% added a package and 9% a third-party one,
     and it has no real-work use yet.
   - It moves as workspace-offering.md says: the engine to
     agentworkspace's `fetch`, ingesting to `checkout`, and the
     tool to `ext/boxfetch`. Its fixes go with it: the snapshot when the
     call runs, try the warm cache first, and no recipe `ingest`
     commands.
