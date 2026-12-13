# A workspace is a tool offering

Repositories:
- a new `workspace-toolbundle`: the standard workspace tools and the
  server and client that offer them;
- agentworkspace: places, the container among them
  ([container-workspace.md](container-workspace.md));
- dax: the harness, connecting to an offering wherever the workspace
  is.

Status: draft for discussion; nothing is built. It folds in
container-workspace.md, which becomes the detailed design of one stage.

## The model

An agent's tools fall into three kinds, and MCP can serve the first two:

| Kind | Runs in | In dax today |
|---|---|---|
| Workspace tools | the place being worked on | `read`, `write`, `edit`, `glob`, `grep`, `ls`, `bash`, `background` (`tool/tool.go:37-38`, registered by `ext/coding`) |
| Harness tools | the session | `task`, `fork`, `tasks`/`task_output`/`task_cancel`, `peer_*`, memory, `skill`, `skill_manage`, `tool_search`, `read_output`, `exit_plan_mode` |
| AI tools | the provider, before the answer returns | provider-side search or code execution, recorded as items stamped with their issuer (openresponses v0.0.24) |
| MCP | either | a server started in the workspace is a workspace offering (`in: workspace`, a box's units); one called independently is a harness tool (`in: host`, `url`) |

A **workspace** is one offering of workspace tools, in three parts:

1. **Standard tools**: the same set wherever you work.
2. **Extended tools**: what this place adds, such as its MCP servers or a
   project's own tools.
3. **Context**: what the model and the harness need in order to work
   there. That covers the project's instructions and skills, what the
   place is and its limits, and the per-call facts the policy decides
   on.

The harness holds everything else: the model, the record, the policy,
the harness tools, and which offered tools it admits. Local work is one
offering among others, served in process. Neither local work nor a box
is a special case.

## What exists already

`dax execute` is very nearly this offering already (`internal/executor`):

- **Tools are listed, not known.** The session lists the executor's
  tools and binds each one it finds (`set.go:61-112`). It does not carry
  its own copy of the tool set.
- **Facts are on the wire.** The policy's per-call facts use agenttool's
  `execution/facts` method, batched per response, with replay
  (`remote.go:635-710`). agentpolicy consumes them (`engine.go:1708`).
  The claim is built end to end and marked experimental.
- **Files for the harness.** Read-only resources under
  `agentworkspace:///{op}{?path}` (mcpworkspace). The project's
  AGENTS.md, `.dax/skills`, `.dax/prompts` and `.dax/config.json` are
  read through them (`agent/agent.go:1088-1103`,
  `ext/skills/skills.go:235`, `cli.go:1127`).
- **Processes and offered servers** use mcpworkspace's `process.*` and
  `servers.{list,start}` methods. The session starts an offered server
  and binds it as `mcp__<name>__<tool>` (`agent/agent.go:2584`).
- **The in-process form** is `internal/executor`'s `inProcess`
  (`executor.go:207`): local work goes through the same interface,
  without a wire.
- **A handshake** carries the descriptor, the project, the tool list
  with each tool's facts mark, file and start bounds, and the servers,
  under a capability `io.github.christopherdavenport.dax/executor`
  version 1 (`serve.go:71-104`). It also checks that the shape is the
  same on reconnect (`remote.go:352`).
- **Server instructions** are carried. agenttool's `mcpserver` sets
  them, `mcpclient` reads them, and agentkit puts them in the system
  prompt labelled untrusted unless named (`instructions.go:529`).

What makes it dax's and not a workspace's:
- The tools live in dax's `tool` package. Only `process.go` imports a
  dax package (`internal/taskguide`, for task wording). They are
  registered by `ext/coding`, which imports dax's `extension`, `policy`
  and `toolrender`.
- The server and client import dax's `extension` and `tool`, and the
  capability carries dax's extension names.
- There is no place description. `Descriptor` is placement only (RFC
  0001 §12), and isolation statements are open (§13, #9). A box's
  ecosystem notes are written by dax's host config, not offered by the
  place.

## The proposal

### `workspace-toolbundle`: the offering as a library

This is a new repository, `github.com/ChristopherDavenport/workspace-toolbundle`.

- **`tools`**: `read`, `write`, `edit`, `glob`, `grep`, `ls`, `bash`,
  `background`, moved from dax's `tool` package with their facts claims,
  bash's analyzer stamp, the safe-bash checks and the git helpers.
  - They are written against agentworkspace's `Workspace` and agenttool,
    as they are today.
  - `taskguide`'s wording becomes a parameter.
  - Renderers stay in dax (`toolrender`), because drawing a call is the
    harness's job.
- **`offer`**: the server.
  - It is built from a `Workspace`, the standard tools, any extra
    agenttool tools the program adds, and the context sources below.
  - It serves MCP: the tools, `execution/facts`, the file resources,
    mcpworkspace's `process.*` and `servers.*`, and the instructions.
  - Its capability is `io.github.christopherdavenport.workspace/offering`.
    It carries what dax's carries today, minus extension names, plus the
    place description.
- **`connect`**: the client.
  - It checks the capability and binds the listed tools as agenttool
    tools whose claims the caller trusts or treats as hints. It exposes
    the read view and the offered servers.
  - It also has an in-process form, which binds the same tools over a
    local `Workspace` with no wire. This is dax's `inProcess`, moved.
- **`cmd/workspace-toolbundle`**: a binary that serves a directory's
  offering over stdio, for programs that are not dax.
- The standard tools are declared as a `toolbundle.Bundle`, so the same
  set can also ship as toolbundle's CLI and skill for hosts without MCP.
  `background` is left out of that form: toolbundle runs one process
  per call (its README 232-256).

What it depends on: agenttool (tools, facts, mcpserver and mcpclient),
agentworkspace and its mcpworkspace module, agentpolicy (bash's shell
analysis, `tool/shell.go`), toolbundle and openresponses.

### The three parts, concretely

**Standard tools.** The set above, the same wherever you work. A
program can leave some out. It can never rename one, because the
policy's rules name them.

**Extended tools** come in two forms, both of which exist:
- Tools compiled into the offering by the program that builds it: extra
  agenttool tools passed to `offer`. This is what a dax extension with
  `Tools` is today.
- Servers the place offers (agentworkspace `ServerProvider`/`Offer`, RFC
  0001 §11). A project's own toolbundle run as `mcp` is one of them.

The harness admits extended tools, and the place does not decide:
- An offered server from a place the harness made, such as a box, is
  admitted by the harness's config, as box units are today.
- One from a place it did not make is admitted by trust, as `--trust-mcp`
  admits a project's servers (`agent/mcptrust.go`).

**Context**, for the model and the harness:
- **Instructions and skills**: the project's files, read by the harness
  through the offering's read view (built). A skill a bundle generates
  is offered as files the same way.
- **The place, described** (new): a `place` member in the capability.
  - It holds kind, network (`none` or the hosts allowed), the caches it
    was given and whether they are warm, its limits, its read roots, and
    notes such as "after a fetch, run `npm install --offline`".
  - The offering also renders it into its MCP instructions, so a model
    sees it as it sees any server's instructions.
  - The box's ecosystem notes move here, from dax's host config to
    whoever builds the place.
- **Per-call facts**: `execution/facts` (built).

Trust is one rule. Everything an offering says about itself is its own
word:
- It may inform the model, and a harness may use it to tighten policy.
  It never loosens policy (RFC 0001 §13).
- agentkit already labels server instructions untrusted.
- A statement that relaxes policy, such as `box.confine`, comes only from
  the party that built the place, from what it built it with.

### What stays outside the offering

These belong to whoever made the place:
- making it and ending it;
- what is put in and taken out: for a dax box, the checkout layer, its
  clones, overlays and branch-back;
- confinement statements.

For a box, the maker is dax, through agentworkspace's `container`
(container-workspace.md). For local work, there is nothing to make.

### dax after it

- **Every session connects to an offering**: in process for a local
  directory; over stdio for a container, started with the container's
  `Start`; over stdio or `--listen` for a remote host.
  - `--executor` stops being a mode.
  - Today's `--workspace URL` primitive path is open question 3.
- **`ext/coding` shrinks** to the renderers, the policy defaults for the
  standard tools, and their guide text.
- **`dax execute` becomes** `workspace-toolbundle`'s server plus dax's
  extra tools, under dax's binary.
- **The box config** names the place description's contents (ecosystems,
  caches, network), and dax passes them to the offering it starts in the
  container.
- **`box_fetch` stays a harness tool**, if kept. It changes the place's
  caches from outside, which is the maker's business, not the offering's.

## Stages

0. **Main's box gateway fix.** As in container-workspace.md, a small PR
   that comes before everything else.
1. **`workspace-toolbundle` v0.0.1.**
   - The tools, `offer`, `connect` with its in-process form, and the
     capability without `place`, moved from dax with their tests.
   - dax switches to it with no behaviour change. Its executor tests and
     `examples/box-eval`'s local arm must pass unchanged.
   - Releases: the new repository; dax.
2. **Context.**
   - `place` in the capability and the instructions.
   - The box's ecosystem notes move to it.
   - Offered skills.
   - agentworkspace RFC §13's isolation statements are drafted beside it,
     as the advisory description and not as the confinement claim.
3. **The container.** container-workspace.md's agentworkspace
   `container` stages 1 and 2. dax starts the offering in the container
   through `Start`; the daemon and the local relay go for process boxes.
   The container's full primitive workspace server is not needed for
   this and comes later, for programs that want it.
4. **The rest of the box host.** Kept boxes, units, the remote host.

Cleanups found on the way, done in stage 1:
- execution-boundary.md lines 386 and 241-245 are stale: `WithClaims` is
  passed (`remote.go:214`), and replay crosses MCP. The same is true of
  docs/plans/README.md:122.
- mcp-placement.md has no status line, although it is built.

## Open questions

1. **The home.** Options:
   - a new repository `workspace-toolbundle` (this draft);
   - a nested module of toolbundle;
   - `tools/` in agentworkspace, which its AGENTS.md (195-197) leaves to
     products, and whose release already pushes the three tags GitHub
     allows.
2. **The CLI form.** Should the standard set also ship as a toolbundle
   CLI and skill (without `background`), or only as an offering?
3. **The primitive path.** Today the session can act on a remote
   `Workspace` through the plain interface (`--workspace URL`). Under
   this proposal every workspace that can run the offering does. Keep
   the plain path as a fallback for places that cannot run it, or drop
   it?
4. **The place description's fields.** Settle them beside agentworkspace
   RFC §13's isolation statements, or define them in
   `workspace-toolbundle` first and move them later?
5. Carried from container-workspace.md: where the checkout layer lives;
   the remote docker host; kept boxes; `box_fetch`.
