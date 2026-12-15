# A workspace is a tool offering

Repositories:
- a new `workspace-mcp`: the standard workspace tools, the
  server and client that offer them, and the maker offering's MCP
  mapping;
- agentworkspace: places of every kind (a local directory, a served
  workspace, a container), and parts that serve any of them, such as
  languages as config and fetching dependencies for a place with no
  network. The container is one kind it supports
  ([container-workspace.md](container-workspace.md));
- dax: the harness, which connects to an offering wherever the workspace
  is.

Status: draft for discussion; nothing is built. It folds in
container-workspace.md, which becomes the detailed design of one stage.

## The model

An agent's tools fall into four kinds. MCP can serve either of the
first two, and the maker offering serves the fourth ("All of it as
MCP"):

| Kind | Runs in | In dax today |
|---|---|---|
| Workspace tools | the place being worked on | `read`, `write`, `edit`, `glob`, `grep`, `ls`, `bash`, `background` (`tool/tool.go:37-38`, registered by `ext/coding`) |
| Harness tools | the session | `task`, `fork`, `tasks`/`task_output`/`task_cancel`, `peer_*`, memory, `skill`, `skill_manage`, `tool_search`, `read_output`, `exit_plan_mode` |
| AI tools | the provider, before the answer returns | provider-side search or code execution, recorded as items stamped with their issuer (openresponses v0.0.24) |
| MCP | either | a server started in the workspace is a workspace offering (`in: workspace`, a box's units); one called independently is a harness tool (`in: host`, `url`) |
| Maker operations | outside the place, by whoever made it | `box_fetch`, which fills a box's caches from the network the box does not have; the return of the work as packs at the end of a box, a tool the harness calls itself and never offers to the model |

A **maker operation** changes the place from outside it. The model may
be offered one as a harness tool, asked about like any other. It exists
only where the harness made the place, because only the maker can reach
around it: a place that someone else made has no maker operations in
this session. It never widens what runs inside the place. `box_fetch`
reaches the registries, but the box still has no network. Maker
operations are served as MCP too, by the maker offering, and the harness
calls most of them itself at fixed points (see "All of it as MCP").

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

### On the wire: MCP, plus facts, the place and a handshake

An offering is an MCP server over a place. Most of what it carries is
standard MCP. Three things are added (facts, the place statement and a
small handshake), task output fills a gap in MCP, and one optional
extension stays. This was checked against the MCP specification
(2025-11-25 and the 2026-07-28 draft) and against the Go SDK that
agenttool and dax pin (go-sdk v1.8.0).

| Need | Carried by | Status |
|---|---|---|
| tools | MCP `tools/list`, `tools/call` | standard |
| background tasks | MCP tasks: experimental core in 2025-11-25, the `io.modelcontextprotocol/tasks` extension in the 2026-07-28 draft (`tasks/get`, `tasks/update`, `tasks/cancel`) | standard. go-sdk v1.8.0 has none; agenttool implements the draft extension itself (`mcpserver/tasks.go:25-38`) |
| reading the project's files | MCP resources, with a resource template (RFC 6570); today `agentworkspace:///{op}{?path}` | standard |
| instructions | MCP server instructions | standard |
| **the handshake** | a capability `io.github.christopherdavenport.workspace/offering`, carrying: the placement descriptor (kind, ref, host, instance, root) for the env entry; the project, for session lists, memory, trust and grants; the tools in order, each with its set, `readOnly` and `strict` (MCP lists tools by name, and their order changes the request prefix, `serve.go:23-30`); the read limit the client asks for and the server grants; and, until the relay goes, the `box` member | **added**. It is dax's executor capability (`serve.go:71-104`) without the extension names. The reconnect check (`remote.go:345-380`) keeps comparing it, so a session never reconnects to another place unnoticed |
| **per-call facts** | `execution/facts`, declared under `capabilities.experimental` as `io.github.christopherdavenport.agenttool/facts` (`mcpserver/facts.go:224`), as agenttool does today | **added**, and built. MCP's tool annotations (`readOnlyHint`, `destructiveHint`) are fixed per tool; facts depend on the call's arguments. It stays experimental (the user's decision), so no agenttool change is needed |
| **the place statement** | an MCP resource at a fixed URI, `workspace:///place`, whose JSON follows a schema, also rendered into the instructions | **added**, as a schema, not a method. No MCP SEP describes an environment; SEP-2577 deprecates roots and points such context at resources |
| a running task's output | a resource per task under an agenttool URI template the server advertises, read as a blob from an offset, with the bytes' start offset and the total written so far in `_meta`; `background` sets the task's `statusMessage` to its last line. The server says which tasks keep output, and the client offers `TaskOutput` only for those | **gap in MCP**: no streaming of a task's output, and the draft forbids progress and log notifications on tasks. SEP-2998 (partial results) was closed; issue #2932 is open. A resource keeps this within standard MCP until MCP has a channel |
| byte streams the harness needs: MCP servers it runs in the place, `/port` forwarding | mcpworkspace's `process.*` and `servers.*` methods, as an **optional** extension | built. MCP has no byte-stream channel |

What changes from today's executor wire:
- dax's capability is renamed and loses the extension names. Tool-set
  identity takes their place.
- `process.*` stops being required. It stays as an optional extension,
  used by the harness only. Start bounds come from `process.info`.

**What about a plain MCP server over a directory?** It could serve as a
degraded workspace, but not in v1:
- it lacks the file resources, so there is no AGENTS.md, no skills and
  no project config;
- it has no root for the env entry, and none of its tools are standard;
- what it would give is what `mcp_servers` already gives.

So `connect` requires the handshake. A server without it is refused as
today, and so is an old executor, recognised by its old capability key.

The other way round, any MCP host can use an offering, seeing the tools
and the instructions. A host that does not declare tasks is not offered
`background`, whose description promises a task it could not read or
stop.

### `workspace-mcp`: the offering as a library

A new repository (the user's decision),
`github.com/ChristopherDavenport/workspace-mcp`:

- **`tools`**: `read`, `write`, `edit`, `glob`, `grep`, `ls`, `bash`,
  `background`, with their facts claims and bash's analyzer stamp, the
  safe-bash list, the environment scrubbing (`DefaultEnv`, `ChildEnv`),
  `Files`, and their tool-level tests.
- **`offer`**: the server, built from a `Workspace`, the standard set,
  any extra tool sets the program adds, and the context sources. It
  serves what the table above lists:
  - the tools, with their set in `_meta`;
  - MCP tasks for `background` (and any tool that runs as a task), with
    late results, resume, and each task's output as a resource;
  - the facts extension;
  - the file resources and the `workspace:///place` resource;
  - the instructions;
  - and, when the program enables it, the process extension.
- **`connect`**: the client.
  - It binds the tools as agenttool tools, with tasks, resume and
    output.
  - It requires the handshake, reads the place resource once it exists,
    and uses the facts extension.
  - It gives the harness its access (below), and lists the offered
    servers.
  - Its in-process form binds the same tools over a local `Workspace`,
    with no wire. This is dax's `inProcess` and `Set`, moved.
- **`cmd/workspace-mcp`**: a binary that serves a directory's
  offering over stdio, for programs other than dax.
- **The CLI form** (the user's decision: yes). The standard set is also
  declared as a `toolbundle.Bundle`, so it ships as toolbundle's CLI and
  its generated skill, for hosts that give a model a shell but no MCP.
  - `background` is left out of that form, because toolbundle runs one
    process per call (its README 232-256).
  - The CLI form is guarded by the host's permissions alone.
    toolbundle's `facts` command answers, but no host consults it unless
    built to. A bash stamp from the `facts` process would be refused by
    the next process anyway. Pre-approval runs a command by name,
    whatever it touches (toolbundle README 247-253), so none of these
    tools is pre-approved.

It depends on agenttool (tools, facts, tasks, mcpserver and mcpclient),
agentworkspace and mcpworkspace, agentpolicy (bash's shell analysis),
agentturn (if `Set`'s binding uses it), toolbundle and openresponses.

### The three parts, concretely

**Standard tools.** The set above, the same wherever you work, tasks
included.
- Each tool's `_meta` names its set and the set's version, such as
  `workspace-mcp/standard` at a version. This takes the place of
  dax's extension names.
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
  harness made the place, as box units are today. When it did not, the
  server is admitted by trust, recorded the way `--trust-mcp` records a
  project's servers (`agent/mcptrust.go`).
  - This is **new behaviour**. Today every offered server is connected
    with no trust check (`agent/agent.go:1249`; mcp-placement.md lines
    32-34). `--trust-mcp` covers only servers named in project config.

**Context**, for the model:
- **Instructions and skills.** The harness reads the project's files
  through the offering (built). A skill that a tool set or bundle
  generates is offered as files the same way.
- **The place, described** (new): the place statement, below.
  `connect` returns it, and the harness renders it into its prompt with
  the library's one renderer, so every harness tells the model the same
  thing. The offering also sets it as its MCP instructions, for MCP
  hosts that read them.
- **Per-call facts**: `execution/facts` (built).

### The harness's own access

`connect` gives the harness a view:
- **Files:** the read-only file resources (built).
- **`Exec`, when the offering enables the process extension:**
  `mcpworkspace.Exec` composed over `process.start` (`exec.go:52`), as
  agentworkspace RFC 0001 §6 allows.
  - The harness uses it for the checkout it records, snapshots, git
    status and nested instructions.
  - Today the view's `Exec` always refuses (`agent/executor.go:283-285`).
    So in boxes and under `--executor`, the snapshot fails and is
    recorded, git status stays stale, and checkouts are not followed
    (`agent/snapshot.go:93-125`, `agent/checkouts.go:93-182`,
    `status.go:147-151`). box-eval's box runs log exactly this. Using
    `mcpworkspace.Exec` there is a stage 0 fix.
- **`Start`, `Connect` and the offered servers**, over the same extension:
  - the MCP servers the person configured `in: workspace`, which the
    harness runs with a full MCP session of its own (prompts,
    elicitation, instructions). A proxy in the offering would have to
    carry all of that;
  - the place's offered servers;
  - `/port` forwarding (`commands.go:317-331`).
- **With no process extension**, those features are off, and the
  session says so.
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
  word") is clarified in stage 2, in one text with the place statement's
  rule below.

Confinement statements such as `box.confine` come only from the party
that built the place, out of what it built it with.

### The place statement

#### What the model is told today

Very little:
- The system prompt names the working directory and nothing else about
  the place (`internal/prompt/prompt.go:18-31`).
- In a box, `box_fetch`'s description says the box has no network
  (`ext/boxfetch/boxfetch.go:56-62`).
- The box's runtime, network, mounts, caches and ecosystem variables
  are set in the container, but never described.
- They exist in four places that do not agree:
  - the box host config (`internal/box/host.go:95-189`);
  - `ecosystems.json`, whose entries have no notes field
    (`ecosystems.go:38-71`);
  - the `box.confine` envelope (`agent/confine.go:44-54`: name, kind,
    runtime, files, internet, secrets, guard);
  - the `dax:box` header member.

Neither agentworkspace's `Descriptor` nor remote's `/v1/info` has an
image, runtime, network or mount field. RFC 0001 §13 leaves a narrower
version open: "#9 will define what a host says about an offered
server's isolation (files, network, secrets, runtime); it waits for a
second product". This proposal takes #9 up and widens it from an
offered server to the whole place.

#### Where each fact comes from

Every member of the statement has one of three sources. The source is
written with the member, because it decides who may rely on it.

| Source | Who knows it | Examples | Today |
|---|---|---|---|
| **made** | whoever built the place, from what it built it with | runtime, image digest, network mode and allowed hosts, mounts and their access, caches given, secret names, limits, ecosystem variables | box host config, `ecosystems.json`, the confine envelope |
| **observed** | the offering, by looking from inside at start | toolchains on `PATH` and their versions, whether each cache is warm, OS and architecture, the user | nothing |
| **declared** | the project | ecosystems detected from manifests (`go.mod`, `package.json`, `Cargo.toml`, `pyproject.toml`), notes in its config | ecosystems' `detect` |

The harness composes the statement:
- It writes the **made** part itself when it built the place: from
  `container.Config` and the ecosystems config, for a box.
- For local work, the made part is short: kind local, runtime none,
  network and reach the user's own.
- The harness hands the made part to the offering at start, so the
  offering can include it. The harness keeps its own copy for policy.
- The offering adds **observed** and **declared** members.

Trust follows the source:
- **Only a made statement from the maker may relax policy:** the one the
  harness wrote from a place it built itself, or the one a maker
  offering the person configured sends from outside the place (`dax box
  host` over the person's ssh). This is `box.confine`, and it is the
  isolation statement RFC 0001 §13 asks for.
- **Everything else only informs the model.** That covers observed and
  declared members, and any made member that arrives over the wire.
  The place resource is written inside the place, so its source labels are
  the place's own word.
- **A box on a remote host keeps `box.confine` only through a channel
  outside the box.** Today a box host's envelope relaxes policy through
  the relay. After the move, the channel is the maker offering that
  `dax box host` serves over the person's ssh (decided): its made
  statement is a resource of an offering the person configured, read
  before the box's own offering is reached ("All of it as MCP").

The two §13 changes, this rule and the facts rule above, go into RFC
0001 as one clarification: §13's MUST covers statements about the place;
tool facts the person chose to trust are a separate rule.

#### Members (first version)

| Member | Source | Holds |
|---|---|---|
| `isolation` | made | runtime (`runsc`, `kata`, `runc`, `none`), user, reach |
| `network` | made | `none`, `allow` with hosts, or `host` (the user's own) |
| `files` | made | each mount: path, access (`rw`, `ro`, `overlay`), and role (`project`, `cache`, `state`, `tmp`) |
| `secrets` | made | names only, never values |
| `limits` | made | CPUs, memory, PIDs |
| `ecosystems` | made + observed + declared | name; how detected; caches with path, access and whether warm; the variable names set; whether offline; the step to take after a fetch (`npm install --offline`) |
| `toolchains` | observed | name and version |
| `notes` | made or declared | short text from the maker's or the project's config |

#### Making it canonical

- **The vocabulary goes in agentworkspace RFC 0001**, as the "place
  statement" section that §13's open #9 promised, with a draft bump.
  - The section defines the members, the three sources, and the rule
    that only a made statement from the party that built the place may
    relax policy. That rule clarifies §13's MUST.
  - It adds a rule the RFC does not have yet: unknown members are
    ignored, so members can be added in later drafts.
- **The Go types go in agentworkspace's root**, standard library only:
  `Place`, with one type per member and a `Source` on each.
  `container.Config` gains a method that returns its made part.
- **The wire:** the statement is the MCP resource `workspace:///place`,
  whose JSON follows the RFC's schema. `workspace-mcp` has one
  fixed renderer. `connect` returns the statement for the harness to
  render, and the offering sets the same text as its MCP instructions,
  so the same place reads the same to every model.
- **The record:** agentsession's env entry gains an optional `place`
  member beside `workspace`, not inside it. Every member of `workspace`
  is compared for resume substitution (agentsession RFC 2013-2017), and
  the place must not take part in that comparison. This is an
  agentsession minor; unknown members are already kept (454-460).
  dax's `dax:box` header member is replaced by it.
- **The source of truth for ecosystems** stays config, as #283 made it,
  now in agentworkspace's `ecosystem` package (see "Places and the parts
  that serve them"). Each entry gains `notes` and `after_fetch`, and
  turns into made members.

### What stays outside the offering

These belong to whoever made the place:
- making it and ending it;
- what goes in and comes out: agentworkspace's `checkout` package in the root module, with
  its clones, carried directories and the return as packs (below);
- confinement statements.

For a box, the maker is dax, through agentworkspace's `container`
(container-workspace.md). For local work, there is nothing to make.

### Places and the parts that serve them

agentworkspace stays about places in general. A container is one kind
of place it supports, not what the module is for. Two things are kept
apart (the user's direction):
- **a workspace is general to the place.** It says where the work is
  and what may be done there, and knows nothing of languages;
- **an ecosystem gives a language what it needs** to be worked on in an
  isolated place: its toolchain, its caches, its dependencies and what
  the model should know, without opening the place.

The packages fall into two groups.

**Places**, each held to the `Workspace` contract:
- `Local`, a directory here;
- `remote`, a served workspace, with the hub and the tunnel;
- `container`, a place made by a constructor and ended by `Close`
  (container-workspace.md).

**Parts that serve any place.** These are new, in the root module,
standard library only, so they need no new release tag. They sit beside
`container`, not under it, because none of them needs a container.
They stay two packages (the user's decision), and `ecosystem` imports
`fetch`, never the reverse. `ecosystem` is the wider of the two and may
grow past what `fetch` covers, while `fetch` stays the engine it relies
on.
- **`fetch`: bringing outside files to a place with no network.**
  - It knows nothing of languages. A request names the commands to run,
    their variables, the hosts they may reach, the files they start
    from, and which files and caches to bring back.
  - It runs the request somewhere that reaches only those hosts, then
    returns the changed files and the staged caches, within bounds.
  - Where it runs is a `Runner` interface. `container.Run` with
    `Network: allow` and the egress sidecar is the first runner. Neither
    package imports the other; `checkout`'s docker package adapts one to
    the other.
  - It reads the starting files through an `fs.FS`. Their content at the
    last commit comes from a function the caller passes, because only
    the caller knows where the commits are.
  - It writes its results through `os.Root`, all or nothing.
- **`ecosystem`: what a language needs in an isolated place.**
  It is a contract, and each language is one implementation of it.

#### The ecosystem contract

`ecosystem.Ecosystem` is an interface with one part for each thing a
language needs from outside the place. Each part says where it runs.

| Part | Where it runs | Go, for example |
|---|---|---|
| **Recognise**: is the project this language | reads the project through an `fs.FS` | `go.mod` |
| **Toolchain**: the version wanted, the pins, and the check that the place has it | the check runs inside, offline | the `toolchain` line; `GOTOOLCHAIN=local`, so it never downloads one |
| **Caches**: shared ones from outside, read-only; build caches writable and kept to this place | applied or stated by the maker | the module cache read-only; `GOCACHE` per place |
| **Offline**: the variables that keep the toolchain from reaching out | inside | `GOPROXY=off` |
| **Dependencies**: add or resolve packages | outside, as a `fetch` request, asked under policy | `go get` against the proxy |
| **After a fetch**: the step that takes the new files in | inside, offline | for npm, `npm install --offline` |
| **Context**: what the model should know | the place statement's `ecosystems` member | notes such as "packages come through `box_fetch`" |

**The insulation rule.** A language reaches the outside only through its
implementation of the contract.
- Anything that needs the network runs outside, through `fetch` and its
  runner, which reach only the hosts the implementation names.
- What comes back enters the place as files: manifests, lockfiles and
  caches. It never enters as network.
- Registry credentials go to the `fetch` side only. The place never
  holds them.
- Anything that runs inside runs with the offline variables.
- Shared caches are read-only inside, so a place cannot poison the
  host's cache for the next one.

**Insulated both ways.** The place stays contained, because nothing in
the contract opens it. The workspace stays free of languages, because
`ecosystem` depends on agentworkspace's places and never the reverse.
`container` does not import `ecosystem`, and a `Workspace` knows nothing
of languages.

**Implementations.**
- `ecosystem.FromConfig(entry)` is the generic implementation. The four
  shipped languages stay config, as #283 made them: Go, Node with npm or
  pnpm, Rust, and Python with uv. #283's `ecosystems.json` becomes the
  package's defaults, and dax's config adds and overrides entries.
- A program may implement the interface in Go where config falls short.
  None of the shipped languages needs that.
- The toolchain part may use `fetch` too: a Go or Rust toolchain fetched
  outside and brought in as files. This is one way `ecosystem` grows
  wider than package fetching.

**Applied per place.** The contract returns a plan that names no kind of
place: caches as paths with their access, the variables, the steps.
- dax, making a box, turns the caches into the container's `Mounts` and
  `Tmpfs` and the variables into its `Env`.
- Local work is not isolated. It changes nothing, and uses the same
  implementations only to state what it found in the place statement.
- A served workspace states what its maker gave it.

**Conformance: `ecosystemtest`.** Like `workspacetest`, a table that holds
every implementation to the rule, in a place with no network:
- with a warm cache, a build succeeds;
- with a cold cache, a build fails fast. It does not hang and does not
  reach out;
- after a `fetch` and the after-fetch step, the build succeeds;
- nothing writes to a shared cache.

The table takes the isolated place and the `fetch` runner as
parameters, as `workspacetest` takes its backend, so it holds no kind of
place either. It ships in stage 2 with a fake runner. From stage 3 it
runs against real containers under the `docker` build tag, on the four
shipped languages. This makes "a language is config" a tested claim,
not a hope.

#### What stays with the maker

Bringing a fetch's caches into the place is the maker's business,
because only the maker knows how the place was built. For a dax box,
that means its overlays, so ingesting belongs to `checkout`'s docker
backend. The
container paths (`/home/dax`), the sidecar's argv,
labels, state directories and locks stay with whoever runs them. The
tool the model sees, `box_fetch`, and its policy question stay in
`ext/boxfetch`, as a maker operation.

#### Measured on #283

At `5b04f72`, ecosystems and `box_fetch` hold about 5,560 non-test
lines:

| Part | Lines | Goes to |
|---|---|---|
| ecosystem config: schema, checks, pins, variables, recipe schema, defaults | ~940 | `ecosystem` |
| fetch engine: running the commands, the snapshot walk, bring-back, staging | ~1,560 | `fetch` |
| box-specific: docker argv, the fetch network and sidecar, jobs over state directories, overlays, the daemon's fetch methods, wiring | ~2,170 | `checkout`'s docker backend and dax's maker config; the daemon's part goes |
| harness: the tool, its question and diff text, its result | ~890 | `ext/boxfetch` |

About 45% is generic. Lifting it means making parameters of what is now
fixed: the home directory, the dax binary, labels, the egress network,
the proxy runtime, the rules file, the staging paths, the manifest type,
the state directory layout, and the content at the last commit.
`Detect` and `ResolveCaches` stat host paths today; they move to the
`fs.FS`. The cargo entry's `/home/dax/.cargo` becomes a path relative
to the home directory the maker gives.

**`box_fetch`'s fixes, made as it moves:**
- It takes its snapshot when the call runs, not when it is asked about,
  so an edit made earlier in the same response is seen.
- Its description says to try the warm cache first. In box-eval it was
  called needlessly in 4 of 9 warm-cache runs.
- The recipe's `ingest` commands go. They were never supported
  (`fetchjob.go:234`).

### From a location to a place: the `checkout` package

Turning a location on the computer into what a place works on, and
bringing the work back at the end, is the same job for every maker of
an isolated place: a dax box, a remote host's `dax box host`, or
another runtime such as a VM. Git worktrees with no container are not
one: they share the person's `.git` config and hooks. It is not dax's
business as a harness. It becomes a package in agentworkspace's root
module (the user's direction: the user first chose a module of its own, and
later a package in the root module, since it needs no dependency),
`github.com/ChristopherDavenport/agentworkspace/checkout`.

**What it does, for any kind of place:**
- **Walk** a location into a plan. The location is a repository, or a
  folder of sibling repositories that is not one itself, such as a
  workspace of several projects. The walk finds the top repository, its
  submodules and worktrees, and the repositories below its untracked and
  ignored directories, to a depth limit, without following symlinks.
  Repositories that cannot be cloned are named in the plan with the
  reason.
- **Clone** each repository so the place has its own copy, with the
  start state carrying uncommitted changes. How the history gets in is
  the backend's choice. On the same machine the person's objects are
  shared read-only, which starts at once. A remote host clones from the
  repository's own remote and is sent a bundle of what that remote
  lacks: unpushed commits and the uncommitted state. A repository with
  no remote is sent its whole history as the bundle.
- **Carry** the ignored directories the plan names, such as build
  output and dependencies, as copies the place may write.
- **Two modes, both with commits** (the user's decisions: `files: rw`
  stays, and many commits are an option in a containerized workspace):
  - *clone*, the default: the place works on its own clones, and the
    person's tree is untouched until the return;
  - *rw*: the place gets the person's working tree read-write, and a
    git directory of its own over each repository's `.git`, a clone
    that shares the person's objects read-only. The agent edits the
    person's files live and commits as often as it likes into its own
    git directory. The person's real `.git` is never mounted writable;
    only its objects are mounted, read-only. "rw mode in detail" below
    says how.

  In both, the commits come back the same way, as packs. **Clone mode is
  isolated; rw mode is not.** In rw mode the box's files are live in the
  person's tree during the session, so whatever the person runs there
  meanwhile runs what the box wrote. A husky hook that calls
  `npx lint-staged` or `npm test` runs what `package.json` says on the
  person's next `git commit`, perhaps mid-session, before anything has
  been reviewed; pre-commit and lefthook run what their config in the
  tree says. No mount closes that. So rw is an explicit choice per
  project, made in the user's config, and the session says at start that
  the project is not isolated. `box.confine`, which lets a box's `bash`,
  `write` and `edit` run without asking, is claimed in clone mode only:
  main allows it only behind the git guard (`agent/confine.go:146-148`),
  and in rw mode an unasked edit to `package.json` reaches the person's
  hooks the same way. What rw adds is live edits; commits are
  in both modes. In either mode the return's summary lists changes to
  hook managers' config files (`.pre-commit-config.yaml`,
  `lefthook.yml`, `.husky/`) with the others to review.
- **Return** the work as packs (below), stored as branches in the
  person's repositories, and list what was discarded.
- **Record** a manifest and hold a lock from the first clone until the
  return is done, so a crash is recovered at the next start. **Resume**
  makes a new place from the branches of the last return.

**What the kind of place supplies** is a backend interface: how clones,
history and carried directories reach the place, how a command runs in
the live place with its output streamed back, how the same command runs
confined over what a dead place left, and how discards are read. The
first backend is docker's, over `container`:
- volumes and overlays;
- `ExecArgv` for the pack command;
- `container.Run` with no network for the same command after a crash;
- the overlay's upper directory for discards, read without following
  links.

It lives in the module as a package of its own, so the plan and the
state machine import no backend. A backend for another runtime is
another package beside it.

#### Isolation: nothing a place makes runs outside it

The goal of an isolated place (the user's words: "isolation from the
sneaking of execution outside the container") is that nothing written
inside it can cause a program to run outside it. Everything a place
produces is written by the agent, so it crosses to the host only as
**data that nothing on the host executes or configures itself from**.
`checkout` owns this rule for the work, and the same rule binds every
other channel out of a place.

**The work crosses as packs, and only as packs.** A git bundle is a
pack and a list of refs. It carries objects, and no config, no hooks and
no working tree.
1. The offering's stdin is closed, and it exits.
2. One command, run in the place, first ends every process in it but
   three: the init, its `sleep` child that keeps the container alive,
   and itself. Killing the `sleep` would end the init, the container and
   the pack command with it. A detached process (`setsid`) outlives the
   offering, so only now do refs stop moving. It then commits what is left, worktrees under
   `/tmp` or home included, and streams one bundle per repository to
   its output. It runs with the place's git and the agent's config,
   which is harmless there.
3. The host saves each bundle in its state directory as it arrives.
   Then the place is removed.
4. The host takes each repository's identity from its own manifest,
   never from the stream. It verifies each bundle, fetches it into the
   person's repository with every object checked (`fetch.fsckObjects`,
   which also refuses the `.gitmodules` path tricks), and stores the
   result under branch names it chooses. The place's ref names are
   labels only. Bundle sizes are bounded.

After a crash:
- if the place still runs, recovery starts at step 2, since there is
  no offering's stdin left to close;
- if it is gone, the bundles already saved are used;
- otherwise the same command runs in a fresh confined run (for docker,
  `container.Run` with no network) over what the dead place left. Its
  worktrees under `/tmp` are then lost, and the return says so.

#283 already returns bundles, but from a second container over the
volumes (`branchback.go:345-418`); that container is now only for
recovery. `FetchBack` already checks every object (`branchback.go:418`).
`FetchBundle`, which `dax box pull` uses, gains the same check.

**Host git never opens a repository a place could write.** It runs
only over the person's repositories, which the place reaches read-only,
with the bundle as input. Every host git command also runs with
`core.fsmonitor`, `core.hooksPath`, `core.sshCommand` and the pager
turned off. A location is never mounted into a place read-write with
its real `.git`, which is the hole in main's box host checkouts
(stage 0). rw mode does not meet this rule, as above. The measures in
"rw mode in detail" below keep the cheap, structural part of it: the
real `.git` is never writable or replaceable, the paths main's guard
holds read-only stay so, new gitlinks are refused, and new repositories
are disabled at the return. They do not stop the person's own tools
from running what the box wrote in the live tree.

#### rw mode in detail

Tested by the reviewer in a Linux mount namespace with git 2.43. Not
yet tested on docker, gVisor or Kata, which stage 3's tables do.

**Setting up each repository's git directory in the place:**
- HEAD names the person's branch, and the index is built from HEAD. The
  person's uncommitted changes then show as modifications. Versions
  that were only staged are not seen.
- `info/exclude` and the person's global excludes are copied in, or
  ignored files would land in the last commit.
- The person's objects are mounted read-only on their own path and
  named as alternates, since the real `.git` is covered.
- The starting commits are pinned with refs in the person's repository
  for the session, because the person's own `git gc` keeps running.
- A linked worktree's `.git` is a file, and a directory cannot be
  mounted over a file, so a generated `.git` file is mounted over it,
  pointing into the place's git directory. A submodule's relative
  pointer resolves into the covering git directory, which gets a
  `modules/` entry for it.

**Every `.git` that exists at the start is covered or read-only.**
- Before the place starts, `checkout` finds every git directory and
  `.git` entry in the project at any depth, ignored folders included,
  with no depth limit. It finds them by git's own rule: a `.git` entry,
  or a directory holding `HEAD` and either `commondir`, or `objects` and
  `refs`.
- Each one the plan clones is covered by the place's own git directory.
  Each `.git` file, a linked worktree's or a submodule's, gets a
  generated file mounted over it. Every other one, such as a repository
  deep in a dependency folder, an unborn one or a conflicted one, is
  mounted read-only over itself. If one cannot be, rw is refused for
  that project and clone mode is the way.
- A symlinked `.git` refuses rw, as main's guard does.
- A submodule that is not checked out has no `.git`, but its gitlink is
  in the index, so a `git init` there would be read by the person's
  `git status` in the superproject during the session. Its empty
  directory is mounted read-only.
- **What the person's effective git config points at is read-only
  too.** The effective config is read, system, global and repository
  together, since a global relative `core.hooksPath` such as
  `.githooks` names a path in every tree. Config and hooks can name
  paths in the tree: `core.hooksPath` (`.husky`, as husky sets it),
  `include.path` and `includeIf` targets, and hooks that are symlinks
  into the tree. Writing one would plant a hook that the person's next
  `git commit` runs. Each such path is mounted read-only, as main's
  guard does for `core.hooksPath` and `.husky` (`guard.go:50-51`). A
  named path that does not exist yet refuses rw for the project, as the
  guard refuses it (`guard.go:55-56`), and so does one that cannot be
  mounted. Configured commands are shell strings, so their paths cannot
  all be found, and this does not promise to.
- A folder of many repositories means many mounts. That is untested on
  Kata, and stage 3's tables test it.

**Renames cannot move a covered repository.** The kernel refuses to
rename a mount point but allows renaming its parent. So a box could
`mv sub sub2`, then `git init sub`, and the host would see the box's
repository where the person's was.
- Every directory from the project root down to each read-only or
  covered path (each `.git`, each path the config names, each empty
  submodule directory) is its own mount point, so such a rename fails.
- Before the place starts, `checkout` records each real `.git`
  directory's device and inode, and each `.git` file's content. Before
  any host git runs in a repository, at the return or after, it checks
  them and refuses on a mismatch. A device number that changes across a
  reboot fails safe.

**Repositories the session creates are kept out, not just recorded.**
- The pack command commits no repository the session created, and the
  host refuses a bundle that adds a gitlink the starting commit did
  not have. Otherwise the person's `git status` on that branch would
  run the nested repository's `core.fsmonitor`, with no `.gitmodules`
  needed.
- At the return, after the place is removed so nothing races it,
  `checkout` scans the whole tree again by the same rule, with no depth
  limit. That catches a bare repository too, which `core.worktree` can
  point anywhere. It disables each new one with a single rename: a git
  directory's `HEAD` gains a suffix, whether it sits in a `.git` entry
  or is bare, and a `.git` file does. Renaming a `.git` directory is not
  enough, since git run inside it still finds a repository there. Nothing is moved whole,
  since a box could make `src/` or the project root look like a bare
  repository, and nothing is copied across file systems.
- The tree is live during the session, so a repository the person made
  there meanwhile is disabled too. The summary names each one and the
  rename that restores it.

**After the return**, the person's HEAD still names the starting
commit, and the tree holds the work. `git switch` would refuse to
overwrite the modified files, although they match the branch. So the
return points HEAD at the returned branch and refreshes the index
(`git symbolic-ref`, then `git reset`), but only when all three hold:
HEAD has not moved since the start, the index still equals HEAD, and no
merge or rebase is in progress. `git reset` would otherwise discard
what the person staged. The return commits nothing in rw: what the
session left uncommitted stays in the tree and shows as modifications
after the move, with the person's own (a commit made then would carry
the person's edits onto the agent's branch). HEAD moves only to the
branch, or detached commit, that the place's own HEAD for that worktree
names, read as data. Otherwise the return leaves HEAD alone and the
summary says how.

**Kata.** Kata (4.2.0, virtio-fs) empties on the host a file that is
bind-mounted over a file inside a writable bind, at `docker start`. rw
on kata is refused when the plan mounts a file over a file in the tree
(a linked worktree's or submodule's `.git` file); runsc keeps it.

**The other channels out of a place, held to the same rule:**
- **Discards and memory worktrees** are read on the host as files,
  without following links and without git (`memoryWorktrees` already
  reads with `O_NOFOLLOW`).
- **A fetch** writes what it brings into the place through `os.Root`,
  never through a link the place planted. Its recipes run no package
  code: npm and pnpm with `--ignore-scripts`, uv without building
  source packages, `cargo fetch` and `go mod download` as they are.
  Such code would otherwise run with the registries' network. The uv
  rule was optional before; under this goal it is required.
- **Host programs an ecosystem runs**, such as a version check or
  finding a cache, never run with a place's directory as their working
  directory or read its files as config. Run in a clone, `go` would
  follow the clone's `toolchain` line, and npm would read the clone's
  `.npmrc`.
- **What the place tells the harness** (instructions, skills, the
  observed statement, facts) is text the model reads or the policy
  weighs. It never relaxes policy or starts a program (Trust, above).
  Servers a place offers start only with the person's trust.
- **The returned branch** is the agent's files. Checking it out runs
  nothing, but tools the person runs over it (direnv, editor tasks,
  `make`) read them. That is review, outside what isolation can promise,
  and the return's summary says which such files changed.

#### What stays in dax, the size, the release

**What stays in dax:** the `box.files` config and the checkouts allow
list, the CLI and its messages, the session wiring, and how a return is
recorded.

**Measured on #283.** The checkout layer is about 3,450 non-test lines
in its core files. About 78% is generic: the walk, cloning, making and
fetching bundles, the manifest, the lock and the sweep. It imports only the standard
library and git through `os/exec`, and nothing of dax's. About 13% is
docker's (volumes, overlays, the commit's `docker exec`, reading
discards), and about 10% is dax's. Moving it means splitting the git
runner from dax's checkouts config in `checkout.go`, and replacing the
manifest's docker fields with the backend's own record.

**Release.** `checkout` is a package in agentworkspace's root module.
It is released with the root at the root's version: no `checkout/vX` tag,
no second push and no `make release-checkout`. It uses the standard
library alone (it runs the git and docker command lines), and the root
module keeps standard-library packages, so the release and the Makefile
need no change for it. The root stays standard library only.

### All of it as MCP: the maker offering and the automation

Everything above is plain MCP behaviour (the user's direction):
- tools, with tasks when they run long;
- resources;
- facts under the experimental capability.

The harness adds automation around the tools and the offerings, and
nothing else. There are two offerings for an isolated place, one on
each side of its wall.

| | The workspace offering | The maker offering |
|---|---|---|
| Runs | inside the place | outside it, wherever the maker is |
| Served by | `workspace-mcp`'s `offer` | the maker: dax in process for a local docker, `dax box host` over ssh stdio for a remote one |
| Tools | the standard and extended tools | the maker operations: `make` the place, `fetch`, `return`, `discards`, `status`, `sweep` |
| Resources | file resources, `workspace:///place` with the observed part | the made statement, the manifest, the bundles a return streams |
| Tasks | `background` | a fetch and a return, which may take minutes |
| Facts | per call, for policy | per call: a fetch's hosts and packages, a return's repositories and branches |

**The automation is the harness calling maker tools at fixed points,**
not the model choosing to:
- at start, `sweep`, then `make`, which returns a place id and the made
  statement;
- then the harness connects to the place's workspace offering, and
  builds how it does so itself. For a local docker, the in-process
  implementation exposes the workspace offering's argv as a Go method,
  which is not mapped to MCP, and the harness runs that. For a remote host, it builds the ssh
  command from the person's config and the place id. It never runs a
  command line a maker returned, which would be a way to run something
  on the host;
- at the end, `return`, then removal;
- at the next start after a crash, `sweep` finishes what was left.

Each automated call is recorded in the session as a call the harness
made, so the record shows what was done to the place and when. The entry
shape is settled in stage 3.

**What the model sees is chosen by the same admission as extended
tools.** `fetch` is offered to the model as `box_fetch`, asked about
under policy with its facts, as today. `make`, `return` and `sweep` are
never offered. Their effects are the session's, not the model's.

**Trust follows the channel, not the words.**
- The maker offering is configured by the person: dax's own, in
  process, or `dax box host` over the person's ssh. So its made
  statement may relax policy (`box.confine`).
- The workspace offering's statement is a hint, as before.
- This replaces the special handshake `dax box host` was to send.
  Its made statement is a resource of an offering the person
  configured, read before the workspace offering is reached.

**Packs as resources.** A return's bundles are blob resources of the
maker offering, read from an offset. Stage 0's agenttool change makes
that resource general: task output is its first user and a return's
bundles its second. MCP has no upload, so the way in differs. A remote
host clones from the repository's own remote, as `box.checkout` does
today. What that remote lacks, unpushed commits and the uncommitted
state, goes in as a bundle in a `make` argument, taken in chunks by
offset.

**`dax box host` under a forced command.** The person's ssh key pins it
to one command, and it dispatches on `SSH_ORIGINAL_COMMAND`: `maker`
serves the maker offering, `attach <id>` pipes that place's workspace
offering, and nothing else runs.

**Where it lives.** It follows the pattern `Workspace` already has:
- the root module gains a `Maker` interface, standard library only:
  `Make`, `Fetch`, `Return`, `Discards`, `Status`, `Sweep`;
- `workspace-mcp` maps it onto MCP both ways, in `offer` and
  `connect` beside the workspace offering. The maker's tools need
  agenttool's tasks and facts, which `workspace-mcp` already
  uses. `mcpworkspace` depends only on go-sdk, which has no tasks, and
  carries custom methods, never tools, so the mapping cannot go there;
- `checkout`'s docker package implements it, composing `container`,
  `checkout`, `fetch` and `ecosystem`, and adapting `container.Run` to
  `fetch.Runner`.

dax wires its config into that implementation and serves it in process.
`dax box host` serves the same implementation over stdio. Any other
harness can drive an isolated place through the same tools.

### What moves from dax and what stays

**Moves to `workspace-mcp`:**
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

dax's executor capability goes, so a session of the new dax cannot use
an old `dax execute`, and the reverse. A box always mounts the session's
own binary, so the two match. A remote executor must be upgraded with
dax. The refusal names both versions. An old executor would otherwise
look like a degraded workspace, which hides the mistake.

### dax after it

- **Every session connects to an offering**:
  - in process for a local directory;
  - over stdio for a container, through its `ExecArgv`
    (container-workspace.md);
  - over ssh stdio for a remote host;
  - **for a served workspace** (`--workspace URL`): `connect`'s
    in-process form over the remote `Workspace`. The standard tools run
    in the session and act through `remote`, as today. The in-process
    form takes any `Workspace`, so this is not a second code path.
  - `--executor` stops being a mode.
- **Serving workspaces is preserved** (the user's decision). `dax
  workspace`, its token, grants and TLS, `workspace.hub` and `--connect`
  (the tunnel), and servers-only workspaces with secret-holding servers
  under scopes all stay as they are, over agentworkspace's `remote`.
  - Served this way, the tools run in the session, not in the place.
    The served workspace remains the plain cut that
    execution-boundary.md described for storage-only hosts.
  - A served workspace that should run its own tools can serve an
    offering as well. That is later work (stage 4), and it needs:
    - the offering behind `dax workspace`'s token, grants and TLS;
      today `dax execute --listen` authenticates nobody
      (`execute.go:86-90`);
    - `tunnel.Serve` taking any HTTP handler, not only
      `remote.NewHandler` (`tunnel/serve.go:196-251`);
    - `mcpworkspace` registering process and server methods
      separately, so a servers-only grant can be expressed.
- **The place statement reaches the model through dax.** `connect`
  returns the statement, and dax renders it into the system prompt with
  the library's renderer. The executor client reads no server
  instructions today, and agentkit's instructions path covers only its
  own MCP servers.
- **`dax execute`** becomes `workspace-mcp`'s server plus dax's
  extra tool sets, under dax's binary.
- **The box config** supplies the place description: ecosystems,
  caches and network.
- **`box_fetch` stays, as a maker operation.** The tool and its policy
  question stay in `ext/boxfetch`. What it runs moves to agentworkspace
  (see "Places and the parts that serve them"), and bringing the result
  into the box goes through `checkout`'s docker backend.

## How what exists translates

Each earlier design and each part of the box, placed in the model. "Kept"
means the mechanism survives as it is; "moves" means it changes owner;
"goes" means the model makes it unnecessary.

### Earlier proposals

| Proposal | What it introduced | In this model |
|---|---|---|
| execution-boundary.md | `Executor` (Tools, Facts, Call, Descriptor), facts as a per-call claim, `execution/facts`, `dax execute`, `-executor <url>` | **The basis.** The executor is the offering: `connect` is its client, `offer` its server, the in-process form local work. Facts are the context part. `-executor <url>` (`dax execute --listen`) is an offering at a URL; it gains authentication only if stage 4's served offering is built. Three of its open questions are answered: facts are a method; instructions and skills reach the harness as file resources; the plain cut is replaced by the harness view. Whether facts may depend on the batch stays open. |
| agentworkspace-module.md | the `Workspace` interface, `Local`, `remote`, `Descriptor` | **Kept, one level down.** It is what the standard tools are written against inside an offering, and the vocabulary of places. `remote` stays as how dax serves workspaces and how a session acts on a served one. The doc is stale: it still says the module does not exist. |
| mcp-placement.md | `in: workspace` / `in: host` / `url`, `ServerProvider` with `servers.list`/`servers.start`, `--trust-mcp` | **Kept, renamed, one change.** A server the place offers is an extended tool. `in: host` and `url` servers are harness tools. A server the person configures `in: workspace` is a workspace tool, admitted by the person's config and started through the harness view. The change: offered servers from a place the harness did not make need trust, which today they do not (`agent/agent.go:1249`). |
| instruction-sources-fs.md | agentsmd reading through an `fs.FS`, skills through `agentskill.Source` | **Kept, built.** It is how the context part's instructions are read, through `connect`'s view. agentsmd's `Options.FS` is in v0.0.6, which dax pins and sets (`agent/trust.go:149`). |
| box-host.md | `dax box serve` relay, `box-host.json`, profiles and units, `box.confine`, `dax/box.{status,down,pull}`, checkouts, `dax:box` | **Split.** The host config is the maker's config, and the source of the made statement. Units are extended tools. `box.confine` becomes the harness's policy over its own made statement, and a remote box keeps it through the maker offering `dax box host` serves over ssh (decided). The status/down/pull commands are the maker's. Checkouts are `checkout`'s, run by `dax box host` on the far machine, which clones from its kept checkout and never mounts it into a box read-write. The relay **goes**: the offering runs in the container and is reached over ssh stdio. `dax:box` becomes the recorded place statement. |
| session-box.md (#283) | process lifetime, daemon, finish and branch-back, clones, overlays, manifest, `--network none`, ecosystems config, `box_fetch`, read roots | **Mostly moves to the maker.** Lifetime goes to `container`. Finish, clones, overlays and the manifest become agentworkspace's `checkout` package in the root module. The daemon **goes**. Network, mounts, caches and ecosystems become the made statement, and also the container's `Config`. Read roots become `files` members and the offering's read roots. Ecosystems and the fetch engine move to agentworkspace's `ecosystem` and `fetch`, which serve any place. `box_fetch` stays in dax as a maker operation. Kept boxes **go** (none was ever used). |

### dax's packages

| Package | In this model |
|---|---|
| `tool` | moves to `workspace-mcp/tools`; `tool.Files` stays as an alias |
| `internal/executor` | moves to `offer` and `connect` |
| `ext/coding` | stays: the binding to the standard set, its policy, renderers and guide |
| `agent/confine.go` | stays: policy over the made statement, no longer read from the relay |
| `internal/box` (main and #283) | splits: agentworkspace `container` (lifecycle, networks, sidecar, one-shot runs); agentworkspace `ecosystem` (languages as config) and `fetch` (the fetch engine); agentworkspace `checkout`, a package in the root module (the walk, clones, the return as packs, manifest, sweep, resume; overlays and ingesting a fetch in its docker backend); dax's maker config (host config, profiles, admin limits, the ecosystem entries it adds). Goes: `daemon.go`, `relay.go`, kept boxes |
| `ext/boxfetch` | stays: the tool, its policy question and its renderer, over `fetch` and `checkout` |
| `internal/prompt` | stays, and gains the place statement, which `connect` returns and the library's renderer turns into text |
| `dax workspace` (with `workspace.hub`, `--connect`) | **kept as it is** (the user's decision): it serves the plain workspace over `remote`, and the session's in-process offering acts on it. Serving an offering beside it is stage 4. |

### What has no home yet

- The place statement, which is new (stage 2).
- `task_output` over the wire, which needs agenttool's output channel
  (stage 0).
- The harness's git queries in a box or a remote place, which need the
  harness view's `Exec` over the process extension (stage 0).

## Stages

0. **Fixes ahead of the move**, each a small PR:
   - **main's box host checkouts**, the first PR of the build (the
     user's decision).
     - The hole: a `box.checkout` directory is the workspace box's
       project, mounted read-write (`internal/box/box.go:751`,
       `host.go:428, 675`), and the guard is set only when `box.confine`
       is `workspace` (`internal/config/config.go:2032`). At each session start, `SyncCheckout` runs host
       git in it, outside any container: status, fetch, merge
       (`internal/box/checkout.go:274-391`). So a program in one
       session's box can plant a command that runs as the box host's
       user at the next start.
     - Turning keys off does not close it. `core.fsmonitor` and hooks
       are only two of them: `filter.*`, `credential.helper` and
       `remote.*.uploadpack` run programs from `.git/config` too. A
       guard keeps whatever a past session planted, and computing it
       runs host git over it (`guard.go:149, 185`). Guarding `.git`
       also breaks the feature: the agent cannot commit, and `dax box
       pull` is refused (`box.go:614`).
     - Checkouts are not the only place. `dax box status` runs
       `git status` on the host in any box project (`box.go:578`), and
       `dax box pull` runs git and bundles there (`box.go:617`). Over
       ssh that covers `box.project` too.
     - The fix: no host git in a directory a box has mounted writable.
       Until checkouts come back in clone mode through `dax box host`
       (stage 4), main refuses `box.checkout` in the session's config,
       and the box host refuses `serve --checkout` itself. `dax box
       status` drops its git fields for every box, and `dax box pull`
       is refused. They come back as the maker's `status` and the
       return as packs.
     - One host git call remains: the guard's own computation runs
       `git submodule status --recursive` and `git config` in the
       project (`internal/box/box.go:399`, `guard.go:149, 185`), today
       under `box.confine: workspace` and at every start now that the guard
       is the default. Those calls run with `core.fsmonitor`,
       hooks and filters turned off.
     - The release note says to delete existing checkouts and clone
       them again, and to check `.git/config` and hooks in any project
       that was boxed, since either may hold a planted command. The
       session history holds no box config, so no real use is lost;
   - **main's local box** (the user's decision: constrained by default,
     with the option of full access as today). Its default is
     `files: rw` with the real `.git`, guarded only under
     `box.confine: workspace` (`host.go:428`, `config.go:2032`). So a
     box can plant config that host git runs later: the person's own
     `git status` at least. The guard is therefore on by default. A
     guarded box cannot commit (`internal/box/box.go:414`), and the
     user wants commits possible, so an explicit opt-out, in the user's
     config only, keeps them and starts with a warning that names the
     risk. The guard does nothing
     for a project that is not a repository (`guard.go:31-34`), such as
     a folder of sibling repositories, so it gets the same warning
     rather than a refusal. Stage 3's rw mode, with the place's own git
     directory, gives commits without this hole, though rw mode is
     still not isolated;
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
   - the harness's `Exec` over the executor wire, through
     `mcpworkspace.Exec`, so snapshots, git status and checkout
     following work in boxes and under `--executor`.
   - **agenttool: a task's output as an MCP resource.** This goes in RFC
     0002, `mcpserver` and `mcpclient`, then a release.
     - `TasksOptions` gains the `KeepOutput` setting.
     - The server serves the output as a blob from an offset, under a
       URI template it advertises, and marks which tasks keep output.
     - `mcpclient` reads it as the handle's `TaskOutput`.
     - It stays within standard MCP: a resource, not a new method.
     - The blob-from-an-offset resource is general, not tied to tasks.
       Task output is its first user, and the maker offering's bundles
       are its second.
     - If MCP gains a streaming channel (issue #2932), agenttool moves
       to it.
     - dax bumps to it, and `task_output` works the same wherever you
       work.
1. **`workspace-mcp` v0.0.1.**
   - The tools, `offer`, `connect` and its in-process form, the renamed
     handshake with tool-set identity, prefixed extended tools, and the
     process extension made optional, all moved from dax with their
     tests. The place resource is not in this stage.
   - dax switches over. The executor tests, the served-workspace tests
     and both of box-eval's arms, local and box, must pass unchanged.
   - Releases: the new repository, then dax. No sibling change.
2. **Context.**
   - agentworkspace: the place statement section in RFC 0001 with a draft
     bump, the §13 clarification, the `Place` types, and the `ecosystem`
     package: the contract, `FromConfig`, and #283's entries as defaults
     (gaining `notes` and `after_fetch`). `fetch` ships in the same
     release, because `ecosystem` imports it, and so does
     `ecosystemtest`. Both are tested against a fake runner until stage 3
     gives them `container.Run`. A release.
   - agentsession: the optional `place` member of the env entry. A minor
     release.
   - `workspace-mcp`: the `workspace:///place` resource, the
     fixed renderer, the observed members (detected ecosystems among
     them, for local work too), offered skills.
   - dax: the made part from its box config and `ecosystem`, `box.confine`
     over it, and `dax:box` replaced.
3. **The container.** container-workspace.md stages 1 and 2:
   - agentworkspace, one release: the `container` lifecycle with
     `ExecArgv`, which becomes `fetch`'s first real runner, and
     `ecosystemtest` run on real containers for the four shipped
     languages;
   - agentworkspace's root module, a new package: `checkout`, with its docker
     backend over `container`, released with the root (no tag of its own);
   - the `Maker` interface in the root; its MCP mapping in
     `workspace-mcp`'s `offer` and `connect`; `checkout`'s docker
     package implements it. Releases in order: agentworkspace (root,
     with `checkout`), then `workspace-mcp`, then dax;
   - dax's process boxes on them, driven through the maker offering in
     process by the harness's automation, `box_fetch` over `fetch` with its
     fixes, and ingesting through `checkout`. The daemon and the
     local relay go.
4. **The rest of the box host.**
   - Units: each unit's server is run as stdio MCP through `ExecArgv`,
     so it needs no `ServerProvider`.
   - The remote host: `dax box host` serving the maker offering over
     ssh stdio.
   - Then the full primitive container workspace, for programs that
     want it.
   - Optionally, `dax workspace` serving an offering beside the plain
     workspace, with the agentworkspace changes listed under "dax after
     it".

### Stage 3 in dax, in detail

Written after `checkout` was built (agentworkspace #57-#59) and dax's box
code was surveyed on `place-statement` (`.worktrees/dax-place`).

**What a session runs on.** Three kinds, chosen by config as today:
- **native**: no box; `workspace.NewLocal` on the directory
  (`cli.go:529`). Unchanged by this stage.
- **clone box**: `checkout` clone mode. The agent works in clones of the
  project's repositories; the return lands `workspace/<id>/<branch>` refs
  and the review items. Isolated.
- **rw box**: `checkout` rw mode. The agent works in the person's own
  tree with the place's own git directories; not isolated, but no host
  git runs over what the box wrote. This replaces today's local box
  (`files: rw` with the real `.git` and the guard) and its opt-out.

**How the session reaches the place.** Today: `boxLauncher` →
`dax box serve` → relay → `docker exec -i <box> dax execute`. After:
the harness makes the place in process through the maker offering
(`workspace-mcp/maker` over `checkout`'s `DockerMaker`), then dials the
place's offer server over stdio with an argv the maker gives:
`docker exec -i <container> /usr/local/bin/workspace-offer …` as the
place user. `DialExecutor` already runs an argv over stdio, so the
executor connection stays and the relay goes.
- agentworkspace gap, to add first: `checkout` exports no way into a
  made place (`livePlace.Exec` is unexported; `Made` has no container).
  Add `DockerMaker.ExecArgv(ctx, id, ExecRequest) ([]string, error)` over
  `container.ExecArgv`, refusing an ended or gone place. It is not added
  to the maker offering: the argv names the host's docker, so it stays
  in process.

**Decided by the user (2026-12-15):** a box defaults to the container
in clone mode; rw is the opt-in. A place lives for the session by
default; a persistent option keeps one place per project across
sessions until it is returned or abandoned. Native stays the tools
working on the machine, as today. The box itself stays behind the flag
for now: `--box` or the config's `box` turns it on, and a session with
neither runs native.

**The harness's automation.**
- Session start: `sweep` (finishes or reruns what a crash left; a
  persistent place that is running is left alone), then `make` with the
  project's location, mode and ecosystems, or, with the persistent
  option, reconnect to the project's running persistent place.
- The session records the place id (the place header). A resumed session
  reconnects to a running place by id; a gone one is swept and a new
  place is made, saying so.
- Session end (`/exit`, end of `-p`): `return`, and the summary shows the
  landed refs, notes and review items. `/abandon` abandons. A crash leaves
  the place for the next start's sweep.
- `box_fetch` is the maker's `fetch` (with the plan's fixes: snapshot at
  run time, warm-cache first, no `ingest`), asked through the policy as
  today.

**Kept, moved or deleted in dax.**
- Kept: the `box` config layer (mapped onto `MakeRequest`), `confine.go`
  over the made statement, the place header, the `CheckMounts` home
  refusal, ssh (stage 4 still).
- Deleted: `internal/box` lifecycle, `HostedCommand`, `checkout.go`
  (host clones from a URL go with it), the relay, `hostproc`, `unitproc`,
  `dax box serve`/`up`/`down`/`pull`, `#283`'s daemon and fetchjob.
  `dax box status` and `ls` become the maker's `status` and the state
  directory's places.
- Units (MCP server containers with secrets) stay on the old path until
  stage 4, and so does the part of `dax box serve` and the relay that
  serves them; a config naming units with a box keeps working there.
  The session's own workspace never goes through it.

**Gaps in `checkout` the switch needs, each a small agentworkspace PR:**
- `ExecArgv` (above).
- Runtime names: accept docker's own names (`io.containerd.kata.v2`,
  `runsc-kvm`) by family, as dax's `placeRuntime` does.
- Per-place network: `MakeRequest.Network` (`none`, or `allow` with
  hosts), over `container`'s `allow`, so `box.internet` and its allow
  list carry over; exfiltration acceptance stays dax's config.
- Ceilings: the maker's limits as ceilings, not only defaults.
- Persistent places: `MakeRequest.Persistent`, recorded in the manifest;
  `Sweep` keeps a running persistent place; a way to find a project's
  running persistent place by location.

**Build parts in dax** (after a survey of `place-statement`):
1. No new agentworkspace call: a resumed session's session place, left
   by a session that did not end (a crash), is returned by the start's
   sweep, so its work lands, and the resumed session makes a new place;
   a persistent place is found again by its location.
2. dax branch off `place-statement`: a new package for the maker wiring
   (it imports `checkout`, `container`, `ecosystem`), with AGENTS.md's
   import rule for it; `internal/box` keeps its own rule and shrinks.
   dax uses `checkout`'s `DockerMaker` through the root `Maker`
   interface directly in process (the same API `connect.Maker` gives
   over a wire, so stage 4's ssh host swaps it); `ExecArgv` through a
   small interface the docker maker satisfies.
3. Config: `box.mode` (`clone` default, `rw`), `box.lifetime`
   (`session` default, `persistent`); a profile's image, runtime and
   limits map onto `MakeRequest`, the host config's limits onto
   `MaxLimits`, `internet` onto `Network` (`on` is `allow` with `*`),
   the state directory under dax's own state.
4. `dax box proxy` serves `container.ProxyMain` with rules written by
   `WriteProxyRules`, as the place's and the fetch's sidecar.
5. Session wiring: at start, reattach a resumed session's place
   (`Take`), sweep, then reconnect a persistent place or make one; the
   dax binary is the maker's `Offering`, mounted at
   `/usr/local/bin/workspace-offer`, and the session dials
   `ExecArgv(… workspace-offer execute --root <workdir> …)` through
   `DialExecutor`; the place id goes in the session's env entry; at the
   end of every front (TUI, `-p`, ACP, serve) a session place is
   returned and the summary shown; `/return` and `/abandon` for a
   persistent one.
6. `box_fetch` from #283 (`ext/boxfetch`) over the maker's `fetch`.
7. The old session path goes; units keep theirs until stage 4.
8. README, CHANGELOG, a live run in clone and rw mode on runsc.

**Built (dax branch `workspace-maker`, off `place-statement`, local):**
parts 1-6 and 8. A local box whose profile has no MCP units, with no ssh
host and no `box.checkout`, takes the maker's path; anything else keeps
the box host, which refuses `rw` and `persistent`. Part 7 waits for
stage 4, since ssh hosts and units still use the old path. Live on
runsc: clone (work and the uncommitted build output landed as
`workspace/<id>/main`), rw (HEAD names the landed branch, uncommitted
files left), persistent (left running, found by the next session,
`/return` landed it), and `box_fetch` (go: `go.mod`/`go.sum` came back,
the build ran offline; one proxy EOF on the first try).
Known gaps: `dax sessions` does not list a maker session under its box;
`/return` over `dax attach` says the session has no place; a persistent
place ends only through `/return` or `/abandon` in a session.

**Releases, in order:** agentworkspace (root with `checkout` and the gaps),
workspace-mcp (`maker`, `connect.Maker`, rw described as built), dax.

Cleanups found on the way, done in stage 1:
- execution-boundary.md lines 386 and 241-245 are stale: `WithClaims` is
  passed (`remote.go:214`), and replay crosses MCP. docs/plans/README.md
  line 122 has the same error.
- mcp-placement.md has no status line, although it is built.

## Decisions and open questions

Decided by the user:
- a new repository;
- the CLI form ships;
- serving workspaces is preserved (`dax workspace`, the hub, the tunnel);
- facts stay in agenttool's experimental capability;
- `box_fetch` is kept, and what it runs moves out of dax beside the
  container, with agentworkspace kept wide: the container is one kind of
  place it supports;
- `ecosystem` and `fetch` stay two packages, and `ecosystem` relies on
  `fetch`. `ecosystem` may grow wider than `fetch`;
- a workspace is general to the place, and an ecosystem is the contract
  a language implements to have what it needs in an isolated place;
- `ecosystems` is one place member, each entry marked with its sources
  (made, observed, declared), rather than three members;
- the statement is recorded as an optional `place` member of
  agentsession's env entry, not as a namespaced entry type;
- the remote docker host moves last, through `dax box host`, which sends
  its made statement outside the box over the person's ssh channel, so
  a remote box keeps `box.confine` (container-workspace.md, open
  question 3). After "all of it as MCP", that channel is the maker
  offering;
- all of it is plain MCP behaviour (tools, tasks, resources, facts),
  with the harness's automation around the tools and offerings: a maker
  offering outside the place beside the workspace offering inside it;
- kept boxes are dropped. The session history holds none: 25 box
  sessions, all with process lifetime, and no box config;
- `box_fetch` keeps its fixes (above): the snapshot at run time, the
  warm-cache guidance, and no `ingest` commands;
- main's box host checkout hole is fixed as part of this build, as the
  first PR of stage 0;
- turning a location into a place, and bringing the work back, is
  agentworkspace's `checkout`, a package in its root module, not dax's.
  The user first chose a module of its own; the user later chose a package
  in the root module, since it needs no dependency.

- the new repository is named `workspace-mcp`;

- `files: rw` stays after the move, and many commits are an option in
  a containerized workspace. rw mode gives the place its own git
  directory over `.git`, so it commits freely and the person's real
  `.git` is never mounted writable. Clone mode commits too and is the
  isolated one; rw mode is an explicit per-project choice that says at
  start it is not isolated.

- main's local box in stage 0 is constrained by default, with the
  option of full access as today: the guard is on unless the user's own
  config opts out (a project config may only tighten), and the opt-out
  keeps commits in the box and starts with a warning naming the risk. A
  project that is not a repository, such as a folder of sibling
  repositories, cannot be guarded, so it gets the same warning. Stage
  3's clone mode then gives commits with isolation.

Nothing is open for the user.
