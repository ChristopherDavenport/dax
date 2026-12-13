# A workspace is a tool offering

Repositories:
- a new `workspace-toolbundle`: the standard workspace tools, and the
  server and client that offer them;
- agentworkspace: places, the container among them
  ([container-workspace.md](container-workspace.md));
- dax: the harness, which connects to an offering wherever the workspace
  is.

Status: draft for discussion; nothing is built. It folds in
container-workspace.md, which becomes the detailed design of one stage.

## The model

An agent's tools fall into three kinds, and MCP can serve either of the
first two:

| Kind | Runs in | In dax today |
|---|---|---|
| Workspace tools | the place being worked on | `read`, `write`, `edit`, `glob`, `grep`, `ls`, `bash`, `background` (`tool/tool.go:37-38`, registered by `ext/coding`) |
| Harness tools | the session | `task`, `fork`, `tasks`/`task_output`/`task_cancel`, `peer_*`, memory, `skill`, `skill_manage`, `tool_search`, `read_output`, `exit_plan_mode` |
| AI tools | the provider, before the answer returns | provider-side search or code execution, recorded as items stamped with their issuer (openresponses v0.0.24) |
| MCP | either | a server started in the workspace is a workspace offering (`in: workspace`, a box's units); one called independently is a harness tool (`in: host`, `url`) |

A **workspace** is one offering of workspace tools, in three parts the
model sees:

1. **Standard tools**: the same set, behaving the same, wherever you
   work.
2. **Extended tools**: what this place adds, such as its MCP servers or
   a project's own tools.
3. **Context**: what is needed to work there. That means the project's
   instructions and skills, what the place is and its limits, and the
   per-call facts the policy decides on.

The offering also gives the harness its own access to the place. The
model never sees it; this is the harness's reads and git queries.

The harness holds everything else: the model, the record, the policy,
the harness tools, and which offered tools it admits. Whoever made the
place holds its lifecycle. Local work is one offering among others,
served in process. Neither local work nor a box is a special case.

## What exists already

`dax execute` is most of this offering (`internal/executor`):

- **Tools are listed, not known.** The session lists the executor's
  tools and binds each one (`set.go:61-112`).
- **Facts are on the wire.** The policy's per-call facts use agenttool's
  `execution/facts`, batched per response, with replay
  (`remote.go:635-710`). agentpolicy consumes them (`engine.go:1708`).
  This is built end to end, and marked experimental.
- **Files for the harness.** Read-only resources under
  `agentworkspace:///{op}{?path}` (mcpworkspace). The project's
  AGENTS.md, `.dax/skills`, `.dax/prompts` and `.dax/config.json` are
  read through them (`agent/agent.go:1088-1103`,
  `ext/skills/skills.go:235`, `cli.go:1127`).
- **Processes and offered servers.** mcpworkspace's `process.*` and
  `servers.{list,start}`. The session starts an offered server and binds
  it as `mcp__<name>__<tool>` (`agent/agent.go:2584`).
- **The in-process form.** `inProcess` (`executor.go:169`, built by
  `InProcess` at :117): local work goes through the same interface with
  no wire.
- **A handshake.** It carries the descriptor, the project, the tools
  with their facts marks and their extension, file and start bounds,
  and the servers. They travel under the capability
  `io.github.christopherdavenport.dax/executor` v1 (`serve.go:71-104`).
  A reconnect is refused if the shape changed (`remote.go:352`).
- **Server instructions.** agenttool's `mcpserver` sets them, and agentkit
  puts them in the system prompt, labelled untrusted unless named
  (`instructions.go:529`).

What is missing or broken:

- **Background processes do not cross the wire.**
  - The executor serves no agenttool tasks (RFC 0002): its server
    registers none, and its client asks for none (`remote.go:213-232`).
  - A remote executor cannot resume a task (`executor.go:86-93`).
  - So under `--executor` and in boxes, `background` returns a plain
    result (`tool/process.go:541`). No exit notice arrives, and
    `task_output`/`task_cancel` never see the process, though the
    tool's description promises all three (`process.go:206-210`).
  - This is a live bug today, and the reason "the same wherever you
    work" has to be a requirement, not a claim.
- **The harness cannot run anything in the place.**
  - The harness's view of an executor refuses `Exec`, write and remove
    (`agent/executor.go:277-285`).
  - The harness runs git in the place: the checkout recorded with a
    session (`tool/checkout.go:104`), snapshots, git status, and finding
    nested AGENTS.md.
  - box-eval's box runs log `snapshot: git rev-parse: … unsupported`.
- **The tools are dax's.** They live in its `tool` package and are
  registered by `ext/coding`. The server and client import dax's
  `extension` and `tool`, and the capability carries dax's extension
  names. The session pairs offered tools to extensions by those names,
  for rules, matchers, read-only lists and renderers
  (`agent/extension.go:135-182, 282-286`).
- **The place is not described.** `Descriptor` covers placement only
  (agentworkspace RFC 0001 §12), and isolation statements are open
  (§13, #9). A box's ecosystem notes come from dax's host config.

## The proposal

### `workspace-toolbundle`: the offering as a library

A new repository, `github.com/ChristopherDavenport/workspace-toolbundle`:

- **`tools`**: `read`, `write`, `edit`, `glob`, `grep`, `ls`, `bash`,
  `background`, with their facts claims and bash's analyzer stamp, the
  safe-bash list, the environment scrubbing (`DefaultEnv`, `ChildEnv`),
  `Files`, and their tool-level tests.
- **`offer`**: the server, built from a `Workspace`, the standard set,
  any extra tool sets the program adds, and the context sources. It
  serves MCP:
  - the tools;
  - `execution/facts`;
  - agenttool tasks for `background` (and any tool that runs as a
    task), with late results and resume;
  - the file resources;
  - mcpworkspace's `process.*` and `servers.*`;
  - the instructions;
  - the capability `io.github.christopherdavenport.workspace/offering`.
- **`connect`**: the client.
  - It checks the capability and binds the tools, as agenttool tools,
    with tasks and resume.
  - It gives the harness its access (below), and lists the offered
    servers.
  - Its in-process form binds the same tools over a local `Workspace`,
    with no wire. This is dax's `inProcess` and `Set`, moved.
- **`cmd/workspace-toolbundle`**: a binary that serves a directory's
  offering over stdio, for programs other than dax.
- The standard set is also declared as a `toolbundle.Bundle`, so it can
  ship as toolbundle's CLI and skill for hosts without MCP. `background`
  is left out of that form, because toolbundle runs one process per call
  (its README 232-256).

It depends on agenttool (tools, facts, tasks, mcpserver and mcpclient),
agentworkspace and mcpworkspace, agentpolicy (bash's shell analysis),
agentturn (if `Set`'s binding uses it), toolbundle and openresponses.

### The three parts, concretely

**Standard tools.** The set above, the same wherever you work, tasks
included.
- The capability names the set and its version as a tool set:
  `{"set": "workspace-toolbundle/standard", "version": …}`. This takes
  the place of dax's extension names.
- dax's coding extension binds to that identity for its rules,
  matchers, renderers and read-only list.
- A claim may name tools of its own set only, as `bash` names `read`
  today.
- A program may leave tools out. It may never rename one, because rules
  name them.

**Extended tools** come in two forms, both of which exist:
- Tool sets compiled into the offering by the program that builds it.
  Each set has an identity, as the standard set does.
- Servers the place offers (agentworkspace `ServerProvider`/`Offer`, RFC
  0001 §11). A project's own toolbundle run as `mcp` is one of these.

The harness admits them; the place does not decide:
- **A tool set the harness knows by identity** is bound under its own
  extension and rules. That is dax's own sets, today the extensions with
  `Tools`.
- **Any other tool** is named with its set or server as a prefix, as
  `mcp__<server>__<tool>` is. An offering can therefore never shadow
  `task` or `memory_save`, and such a tool is asked about unless a rule
  allows it.
- **An offered server** is admitted by the harness's config when the
  harness made the place, as box units are today. It is admitted by
  trust when it did not, as `--trust-mcp` admits a project's servers
  (`agent/mcptrust.go`).

**Context**, for the model:
- **Instructions and skills.** The harness reads the project's files
  through the offering (built). A skill that a tool set or bundle
  generates is offered as files the same way.
- **The place, described** (new): a `place` member in the capability.
  - It holds kind, network (`none` or the hosts allowed), the caches
    given and whether they are warm, limits, read roots, and notes such
    as "after a fetch, run `npm install --offline`".
  - The offering also renders it into its MCP instructions.
  - The box's ecosystem notes move here, written by whoever builds the
    place.
- **Per-call facts**: `execution/facts` (built).

### The harness's own access

`connect` gives the harness a view: the read-only files (built), plus
`Exec` composed over `process.start`. That is `mcpworkspace.Exec`
(`exec.go:52`), which exists and which agentworkspace RFC 0001 §6
allows.
- Only the harness uses it: for the checkout it records, snapshots, git
  status and nested instructions.
- Its commands are fixed in the harness's code. They are never the
  model's, and never subject to the model's policy.
- Writes stay with the tools.

### Trust

What an offering says about the place (its `place` description, its
instructions, its offered servers) is its own word. It informs the
model, and a harness may use it to tighten policy, but it never loosens
policy (RFC 0001 §13). agentkit already labels server instructions
untrusted.

**Facts are the exception, and they are stated as one.** The facts
decide which calls run unasked, and bash's analyzer runs in the place.
- **Why trusting them is sound.** For a sandbox, the reason is the one
  execution-boundary.md gives: a place that lies about what a call does
  can only affect itself. For a place that is not a sandbox, the place
  runs the calls anyway, so trusting its account of them gives it
  nothing new.
- **Trust comes from the person's config, never from the offering.** It
  covers the in-process offering, boxes this session made, and
  executors the person configured. A tool set's identity and version
  are the offering's own word: checking them catches a stale but honest
  binary, and proves nothing more.
- **From any other offering, claims are hints.** They may still deny or
  ask: a deny on `.env` must stop `cat .env` there too. They never
  allow. dax-coding's allow rules are not bound to such an offering,
  since a bare allow needs no claim.
- **RFC 0001 §13** ("MUST NOT relax its policy on a workspace's own
  word") is clarified in stage 2 to cover isolation statements, not
  tool facts the person chose to trust.

Confinement statements such as `box.confine` come only from the party
that built the place, out of what it built it with.

### What stays outside the offering

These belong to whoever made the place:
- making it and ending it;
- what goes in and comes out: for a dax box, the checkout layer, with
  its clones, overlays and branch-back;
- confinement statements.

For a box, the maker is dax, through agentworkspace's `container`
(container-workspace.md). For local work, there is nothing to make.

### What moves from dax and what stays

**Moves to `workspace-toolbundle`:**
- `tool`'s tool implementations, `Files`, the safe-bash list, the shell
  analysis glue, the environment scrubbing and the git readers the
  tools use;
- their tool-level tests, plus analyzer-level copies of the exploit
  strings, so the library refuses a safe-list change that lets one
  through by its own tests;
- `internal/executor`'s server, client, `Set` and in-process form.

**Stays in dax:**
- `toolrender`;
- `ext/coding`'s policy defaults, `grantRule`, guide text and binding;
- the policy-level tests, the exploit tests among them. They build
  dax's policy, `factspolicy` and dax-coding's matchers
  (`ext/coding/policy_test.go:32-109`). A library release that changes
  the safe list reaches dax only through a bump PR, and dax's
  `make check` runs these tests against it there. dax's AGENTS.md rule
  on widening the safe list stays and names both repositories;
- the harness's own git and checkout code, now over the harness view;
- `taskguide`'s wording, passed to `background` as a parameter.

**Public API:** `extension.ToolEnv.Files` is `*tool.Files`
(`extension.go:330`). dax keeps `tool.Files` as an alias of the moved
type, so extension authors are not broken. The change is listed as
`Changed:` all the same.

### Compatibility

The capability is renamed, so a session of the new dax cannot use an old
`dax execute`, and the reverse. A box always mounts the session's own
binary, so the two match. A remote executor must be upgraded with dax.
The refusal names both versions.

### dax after it

- **Every session connects to an offering.** In process for a local
  directory. Over stdio for a container, through its `ExecArgv`
  (container-workspace.md). Over ssh stdio, or `--listen`, for a remote
  host.
  - `--executor` stops being a mode.
  - Today's plain `--workspace URL` path is open question 3.
- **`dax execute`** becomes `workspace-toolbundle`'s server plus dax's
  extra tool sets, under dax's binary.
- **The box config** supplies the place description: ecosystems,
  caches and network.
- **`box_fetch`, if kept, stays a harness tool.** It changes the place's
  caches from outside, which is the maker's business.

## Stages

0. **Fixes ahead of the move**, each a small PR:
   - main's box gateway (container-workspace.md, stage 0);
   - background tasks over the executor wire. The pinned agenttool
     already has the hooks: `mcpserver.AddTasks`, and `mcpclient`'s
     `WithTasks` and `ResumeTask`.
     - `WithTasks` goes after `WithClientOptions`, which replaces the
       options (`mcpclient/mcp.go:400-402`). The HTTP path also needs
       `mcpclient.TaskHeaders`.
     - This brings start, list, cancel, the end's delivery and resume to
       boxes and `--executor`.
     - A task's output does not cross MCP (agenttool RFC 0002 line 387).
       So until the agenttool change below, `task_output` over the wire
       shows the task's message, and `background`'s description says
       so there.
   - **agenttool: a task output channel over MCP**, in RFC 0002,
     `mcpserver` and `mcpclient`, then a release. dax bumps to it, and
     `task_output` works the same wherever you work. The library builds
     on it, so no private method is inherited.
1. **`workspace-toolbundle` v0.0.1.**
   - The tools, `offer`, `connect` and its in-process form, tool-set
     identity, prefixed extended tools, and the capability without
     `place`, all moved from dax with their tests.
   - dax switches over. The executor tests and both of box-eval's arms,
     local and box, must pass unchanged.
   - Releases: the new repository, then dax.
2. **Context and the harness view.**
   - `place` in the capability and the instructions; the box's ecosystem
     notes move to it; offered skills.
   - The harness view's `Exec`, with snapshots and the checkout record
     over it.
   - agentworkspace RFC §13's isolation statements are drafted beside
     it, as the advisory description and not as a confinement claim.
3. **The container.** container-workspace.md stages 1 and 2: the
   agentworkspace `container` lifecycle with `ExecArgv`, and dax's
   process boxes on it. The daemon and the local relay go.
4. **The rest of the box host.**
   - Kept boxes.
   - Units: each unit's server is run as stdio MCP through `ExecArgv`,
     so it needs no `ServerProvider`.
   - The remote host.
   - Then the full primitive container workspace, for programs that
     want it.

Cleanups found on the way, done in stage 1:
- execution-boundary.md lines 386 and 241-245 are stale: `WithClaims` is
  passed (`remote.go:214`), and replay crosses MCP. docs/plans/README.md
  line 122 has the same error.
- mcp-placement.md has no status line, although it is built.

## Open questions

1. **The home.** Options:
   - a new repository `workspace-toolbundle` (this draft);
   - a nested module of toolbundle;
   - `tools/` in agentworkspace, which its AGENTS.md (195-197) leaves to
     products, and whose release already pushes the three tags GitHub
     allows.
2. **The CLI form.** Should the standard set also ship as a toolbundle
   CLI and skill, without `background`?
3. **The plain path.** Today a session can act on a remote `Workspace`
   through the primitive interface (`--workspace URL`). Keep it as a
   fallback for places that cannot run an offering, or drop it?
4. **The place description's fields.** Settle them beside agentworkspace
   RFC §13's isolation statements, or define them in
   `workspace-toolbundle` first?
5. Carried from container-workspace.md: where the checkout layer lives,
   the remote docker host, kept boxes, and `box_fetch`.
