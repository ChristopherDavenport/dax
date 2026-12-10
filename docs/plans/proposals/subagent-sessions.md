# Sub-agents as subsessions: an anchor, a grant, a join

Status: draft for review (2026-12-09), revised after a review on
another model (fable, `claude -p`). Nothing built.

Repositories: agentsession (cost: RFC 0001 and `DelegatedWork`),
agenteval (its cost report), agentturn (`session`, `tools/agent`),
agentkit (`WithChildAgent`), agentconsole (the child view), agentredact
(publishing a child), dax. Released in the order at the end, as the
workspace's rules require.

## The problem

A sub-agent's model and context are fixed, and a sub-agent that sees the
parent's conversation keeps a copy of it rather than a reference to it.

- **The main model** is set by `model` / `--model` and changed with
  `/model <name>` (`commands.go:266` → `Session.SetModel`,
  `agent/agent.go:1815`). The change is recorded: the next run writes a
  `config` delta with the new `model`. When a session is resumed, the
  model the process runs with wins over the recorded one
  (`agent/agent.go:928`, `:1116`; `agent/names_test.go:45` asserts it).
  Nothing lists the models a provider offers: `internal/modelinfo`
  describes one model by id (`Describe`, `vendors.go:34`, `:78`, `:126`,
  `:193`) and has no list.
- **The sub-agent model** is `subagent_model`, read once at start into
  `agents.Options.Model` (`dax.go:188`, `ext/agents/agents.go:110`).
  Nothing changes it during a session, nothing records it in the
  parent, and `extension.Env` has no getter for it (`Env.Live` returns
  the main model and `/think` alone, `agent/extension.go:472`).
- **`task`** takes `model: subagent|main` and `context: fresh|fork`
  and refuses any other value (`ext/agents/task.go:41`, `:98-120`).
  **`explore`** takes neither: it always runs the sub-agent model on a
  fresh context, in 10 turns (`ext/agents/agents.go:130-163`).
- **A forked task copies.** `taskCall` puts the parent's transcript,
  without its reasoning items, into the child's prompt
  (`task.go:109-117`); `tools/agent` marks the items copied
  (`markCopied`, `agentturn/tools/agent/agent.go:776`) and the child
  records each again with `copied_from`. Every reasoning item is
  dropped, the same model's included.
- **A sub-agent has no sub-agents.** `task`'s child gets
  `env.Tools()` and `env.SubagentTools()` (`task.go:78`); no Kit tool
  (dax-agents, dax-tasks, `skill`, `tool_search`) reaches a child, and
  `extension` has no way to offer one.

## The model

A sub-agent is not a fork of the conversation. It is a **subsession**:
a session of its own, started at one point in the parent (the
**anchor**), that works independently as a subtree and whose result is
**joined** back into the parent's tree.

- **The anchor** is the parent's entry the child continues from. The
  child's header names it: `parent_session`, `spawned_by` (the call's
  `call_id`) and, when the child sees the parent's conversation, `base`.
  A fresh child has no `base`; it is the same thing seeing less.
- **The join** is what the child brings back, and all it brings back:
  its answer as the call's output, and the parent's `subsession` link
  naming the child. Nothing else of the child's path enters the
  parent's.
- **The child's own settings** are a `config` with `replace: true`: its
  model, instructions and tools, and `omit.reasoning: other_models`. It
  is the child's first `config`, after the entries a fork writes first
  (an interrupted run end, run start, env, info; `forkChild`,
  `agentturn/session/session.go:5452`). The child's settings never
  depend on the parent's; its items, when it has a `base`, are the
  parent's path up to the anchor.
- **The grant** is what the child is given to work with and must finish
  within: tools, model, turns, cost, time. It is recorded in the child
  and is never more than its caller holds.
- **Only the original keeps tasks and events.** A child loop already
  strips the tasks and events a parent's call carries
  (`agentturn/run.go:3039-3050`); that rule stands. A child neither
  starts background work nor receives events; it does its work and
  returns.
- **Recursive.** A child may start children of its own, each anchored
  in its caller, each with a grant cut from its caller's.

The session format already has this. RFC 0002 (Sessions: "A subsession
that inherits its parent's context is a fork whose header also carries
`spawned_by`") defines it, and RFC 0001's `subsession` link check
compares only `parent_session` and `spawned_by`, so a `base` does not
disturb it.

## Decisions (the user, 2026-12-09)

- **The recorded model wins** on resume, main and sub-agent alike, over
  the config file and the flags. To change it, change it again.
- **`model` and `context` are independent** on every sub-agent tool.
  `model` takes `subagent`, `main`, or a model id as the session's
  provider spells it. No table of roles per provider ("doesn't scale");
  another provider comes later as `profile:model`, a config file's name.
- **No change to the file format.** A child's file holds what its model
  and harness saw; the store keeps the prefix once. cas already does
  (`agentsession/cas/cas.go:2229-2326`, RFC 0002 lines 260-271). A
  prefix-omitted file (a 0.24 header member) was considered and
  dropped: it would break RFC 0001's rule that a file is self-contained
  (Ingress), for no saving in the store dax uses.
- **Fully forked children with a grant; only the original keeps tasks
  and events; recursive**, as The model says.
- **`explore` may go.** Whether it stays is decided by measuring, not by
  argument (section 7).
- **The review's answers to the open questions are taken**: the anchor
  is before the response; a child starts no background work; grant
  limits are `dax:` header members; a nested child's default grant is
  its caller's remainder; `context: fork` becomes `inherit`.

## The proposal

### 1. Models

**Recorded wins.** On every resume path, read the recorded model and
put it in force; the config and flags give only a new session's model.

- `resumed()` (`agent/agent.go:1608-1679`): read the leaf's
  `Context().Settings.Model` and, when set and different,
  `SetModel(recorded)`.
- `Reopen` (`agent/reopen.go:92-104`) calls `resumed(id)` and then
  `SetModel` with the live model, which would undo it: with an id, it
  skips that `SetModel`.
- **Plan mode.** The model to put back when plan mode is left
  (`modes.before`, `agent/mode.go:51-54`) is held in memory alone, so a
  session recorded on `plan_model` and resumed outside plan mode would
  stay on it. The mode switch records `dax:mode_model` (the model it
  replaced) as a `custom` entry, and resume reads it back: in plan mode,
  `before` is restored; outside it, the recorded model is the leaf's.
- **The other paths say what they do.** ACP `session/load` goes
  through `Reopen` (`acp.go:285`) and needs nothing more. `/resume` is
  `Reopen`. An outside A2A caller's conversation opens through
  `session.Resume` directly (`agent/peers.go:107-108`), but its model
  is not the recorded one: `PeerConfig` (`agent/peers.go:50`) gives
  every task the served session's live config, so the person serving
  decides the model and each conversation's `config` records what it
  ran. That stays (the caller has no say in the model); a peer dax
  creates is section 10's and runs the model it was created with.
- `names_test.go:45` flips: the resumed session runs the model it
  recorded, not "the live other". New tests: a plan-mode session
  resumed in and out of plan mode; a peer's resume.

**The sub-agent model is recorded in the parent.** It shapes the
requests of the children the parent starts, not the parent's own, and
each child's `config` already records the model it ran. So it is not a
dotted setting (RFC 0001:267-282 reserves `<slug>.<name>` for settings
that change the session's own requests, and a writer MUST NOT give that
form to another member). It is `dax:subagent_model`: in the header when
the session starts, and a `custom` entry, `ns` `dax`, when it changes.

- Read back from the session's **own** entries only: the last `dax`
  entry holding it, else the header. `dax.context`'s reader
  (`lastContext`, `agent/window.go:230-243`) walks the whole path, the
  prefix included, so a child with a base would read its parent's
  entries over its own header; the new reader stops at the session's
  own path (`OwnPath`, `agentturn/session/session.go:5493`), and
  `lastContext` gets the same fix.
- Unlike `dax.context`, whose live value wins and is recorded when it
  differs (`resumedContext`, `window.go:249-258`), the recorded value
  wins.

**`extension.Env` gets the live sub-agent model.** `Env.Live` grows to
return it (or a `SubagentLive()` beside it), held on `Session` beside
`live.main`; `agents.Options.Model` becomes the starting value. Every
extension reads it the same way (nothing is special); the memory pass
reads it in place of the fixed name (`ext/memory/pass.go:263`).

**Commands.**

- `/model subagent <name>`: sets the sub-agent model, idle-only as
  `/model` is. The served `model` command (`serve.go:578-590`) takes the
  same form. It is a session command, not config: `subagent_model`
  stays refused in the project layer (`internal/config/config.go:1134`).
- `/model` with no argument lists models: new work per provider
  (section 1b), since nothing lists today.

### 1b. Any model id

Separate from section 1 because it needs work that does not exist yet.

- **Listing.** A `Lister` beside `Describer` in `internal/modelinfo`:
  anthropic and gemini through their SDKs' model lists, openrouter's
  `/models`, ollama's `/api/tags`, claude-cli its aliases. A provider
  with no list accepts any id, unchecked.
- **The id is checked before the child starts**: where the provider
  lists, an unknown id is refused with the list. Reasoning effort is
  fitted to it as today (`agents.go:120-124`).
- **Pricing per call.** Today a call to a model with no price sets
  `meter.unpriced`, and under `max_cost` every later check fails, for
  the rest of the session (`agent/limits.go:69`, `:83`). Only the main
  and sub-agent models are checked at start (`cli.go:637-642`). The
  meter instead refuses a sub-agent call on an unpriced model before it
  starts (a check through `Env`), and `unpriced` stays only for a model
  the session reached anyway.
- **A facts claim on `task` and `explore`.** A policy rule cannot name
  `task(model:…)` today: neither tool claims facts, and dax-agents ships
  only `Allow: explore, task` (`ext/agents/agents.go:75`); the subjects
  are read from the registered tool (`agent/extension.go:302`). Each tool
  claims itself plus, for a model other than the two configured ones, a
  call `task_model {model}`, and dax-agents ships an ask for it,
  with the policy test AGENTS.md requires. Because a background child
  with no front has its asks answered as a cancel
  (`ext/agents/background.go:164-172`), the claim is read when the
  call is decided, in the parent, never from inside the child.

### 2. Arguments

Every sub-agent tool takes, independently:

| argument | values | default |
|---|---|---|
| `model` | `subagent`, `main`, or (1b) a model id in the provider's spelling | `subagent` |
| `context` | `fresh` (the brief alone), `inherit` (the parent's path to the anchor, then the brief) | `fresh` |
| `max_turns`, `max_cost`, `timeout` | a narrowing of the grant (section 4) | the caller's remainder |

- `fork` is accepted as a synonym of `inherit` for one release, since
  sessions recorded with it replay; the schema offers `inherit` alone.
- The description names the live main and sub-agent models, so the
  model sees how the provider spells an id.
- `explore` takes the same arguments until section 7 decides its fate.

### 3. The anchor and the join

**The anchor is before the response** that made the call: `EntryBefore`
of the call (`agentturn/session/session.go:5476`), as `ForkChild`'s doc
already says a host forking for its own model's call does
(`session.go:5318-5321`). Anchoring at the `function_call` was
rejected: item entries are written before their response entry, so the
child's path would lack the response (its usage, its `request_hash`)
and hold only the sibling calls written before its own; the child's
first run would be a resume, since it opens with outputs for calls on
the path (RFC 0001:1380-1385); and placeholders for the siblings would
have no honest shape (`copied_from` names an output that exists).
Before the response, the prefix stands alone, needs no placeholder,
and parallel children of one response share one base and its storage.
The child gets its task as its first message, the brief after the
directive, as today.

**agentturn/session** already makes a child with a base:
`Recorder.ForkChild` / `ForkChildBefore` (`session.go:5335-5459`), its
agent seeded with `AgentOptions` (`session.go:2695`), which lines the
writer up with the prefix and records nothing again (`writer.seed`).
It serves children the host starts (a `spawn` link carrying
`agentturn:fork_base`). The changes:

- **A call-keyed fork.** The child's id is `SubsessionID(parent,
  call_id)`, `SpawnedBy` the call id, and the parent's link the
  `subsession` link a call's child gets today (`writer.link`,
  `session.go:8550-8559`).
- **Retries.** A second `Execute` under one call id appends a new root
  to the same child session (`agentsession/ids.go:66-73`), and
  `tools/agent` marks every fresh `Execute` a retry
  (`tools/agent/agent.go:905-912`), which makes `newChild` call
  `ResetLeaf` (`session.go:6143-6145`). For an inheriting child, a
  retry's "new root" is a return to the base, not an empty leaf: the
  writer resets its leaf to `base`, so each attempt is a branch from the
  base within the one child session, and the RFC's "a retry that
  inherits context has the same base" (RFC 0002) holds without a new
  id. A test: two attempts of one call, both branches from the base,
  the second's leaf the one the join names.
- **The child's first `config` is full, `replace: true`**, with
  `omit.reasoning: other_models`. Today a fork's first settle writes a
  delta, since the prefix holds a config (`wroteConfig`,
  `session.go:7087`); `omitFor`'s early return when nothing was
  written (`:6999`) has to be revisited once `wroteConfig` is cleared.
- **Reasoning**: `other_models` drops only another model's reasoning; a
  child on the parent's model keeps the parent's.
- **Restart.** A call's child is restored through `WithRecord` →
  `ChildRecord` (`agentkit/options.go:1300-1308`,
  `session.go:4839`), which seeds with the record's pending calls,
  `AgentOptions` and `ReplayAnswers`; `ContinueChild` is the spawn
  path's and is not involved. `ChildRecord` learns the inheriting
  child: its seed is the child's own path from the base.

**What the child is seeded with.** `AgentOptions` as it is: the
transcript, reasoning models, person messages (which keep a person's
words verbatim through a fold, `agentturn/persons.go:131-135`; dropping
them would change the child's compaction), pending calls, owed notes,
reserved call ids (already seeded, `session.go:2700`). With the anchor
before the response, the prefix holds no call of that response; any
other call unanswered at the anchor is pending in the child, rebuilt
from the transcript (`agentturn/agent.go:295-299`), and the child's
first prompt must open with its output (`agentturn/run.go:88`). So:

- The parent's open tasks are calls whose output is the task's handle,
  already answered on the path: they are history to the child, and the
  task tools that could reach them are not the child's (section 5).
- A call held or deferred at the anchor (a question awaiting a person)
  is answered in the child by an `answer` decision plus output saying
  it belongs to the parent, the RFC's shape for answering a prefix
  call, written as the child's own entries before its first prompt.

**agentturn/tools/agent** cannot import agentsession, so the fork is a
hook: `WithCallConfig`'s result asks to inherit instead of returning
copied items, and `WithFork(func(ctx, callID) (context.Context,
[]agentturn.Option, error))` supplies the seed. `Execute`
(`tools/agent/agent.go:752-958`) builds the child with those options
and prompts it with the brief alone.

**agentkit** supplies the hook in `WithChildAgent`
(`options.go:1279-1314`): fork the child at `EntryBefore` of the call
through the recorder, open it, `session.AgentOptions(child,
rec.ReadOptions()...)`, run it through `childRun` as `childContext`
does today, and restore it through `childRecord`. A line in
`docs/manual.md`.

**dax**: `taskCall`'s `inherit` returns the directive and the brief,
and the request to inherit; it no longer walks the parent's transcript.

### 4. The grant

| grant | recorded in the child | bounded by |
|---|---|---|
| tools | its `config` (`tools_added`, `replace: true`) | a subset of the caller's tools, under the caller's policy (`ChildPolicy`, as now) |
| model | its `config` (`model`, `reasoning`) | sections 1b and 2: the policy and, under `max_cost`, a price |
| turns | `dax:max_turns` header member | the caller's remaining turns, else the tool's default (task 40, explore 10) |
| cost | `dax:max_cost` header member | the caller's remainder; one meter counts the whole tree |
| time | `dax:timeout` header member | the caller's remaining deadline |

- `dax:` members, not dotted ones: limits stop requests but do not
  change them, so they are not settings in RFC 0001's sense
  (`0001:267-282`). No RFC change.
- A grant only narrows: a call asking for more than its caller holds is
  refused, not clipped, so the model learns the bound.
- **What exists to enforce it.** Turns: agentturn's `MaxTurns`. Cost:
  the session's meter, unexported, with no `Env` access; it gains
  a per-child sub-budget read through `Env` (a child's spend still
  counts against the session's). Time: nothing; neither dax nor
  agentturn has a run deadline. A child's run gets a context deadline,
  and its expiry ends the run as a guard stop.
- A child that reaches its grant ends as a run stopped by a guard does,
  and the call's output says which limit.

### 5. Only the original keeps tasks and events

- A child loop gets no Tasks and no Events from its caller
  (`agentturn/run.go:3039-3050`); the rule stands, deliberately.
- **A child starts no background work.** dax-agents' `background: true`
  is not offered to a child, and the task tools (dax-tasks) are not
  among its tools. The root already owns any process a child's bash
  starts (`tool/process.go:459`), which ends with the session.
- What a child brings back is its answer, nothing else.

### 6. Recursion

- **A capability in `extension`**, for every extension: an extension
  says which of its Kit tools a child may have (dax-agents' `task` and
  `explore`; not dax-tasks', not `skill`, not `tool_search`), and the
  session offers them to children through `Env`. Today no Kit tool
  reaches a child, and dax-agents needs no special path.
- Each child's anchor is in its caller; each grant is cut from its
  caller's remainder, so turns, cost and time shrink down the tree.
- **A depth limit**: user config `max_subagent_depth` (default 3, 0 for
  no sub-agents), validated like `max_turns`
  (`internal/config/config.go:2590-2595`), with a precedence test and a
  README line; the project layer may only lower it. The depth is a
  `dax:depth` header member on each child.

### 7. explore

Measure before deciding. Run a fixed set of questions (the explores of
recent sessions) through `explore` and through `task` with
`model: subagent` and a read-only tool grant, and compare:

- the bytes the answer adds to the parent's context;
- whether the parent acted on the answer without re-reading what the
  child read;
- turns used and answers cut off (both explores of 2026-12-09 stopped at
  10 turns after ~30s with no answer).

If `task` with a read-only grant answers as cleanly, `explore` becomes
a grant (`tools: read-only`) rather than a tool. agenteval's replay is
the place to run it.

### 8. Cost across sessions

RFC 0001's Cost across sessions (`0001:2386-2398`) counts a child's path
"the prefix included". For a child inheriting at an anchor, the prefix
is the parent's own path, already counted: the parent's model calls are
counted twice. The only once-only rule today is for one child counted
at several leaves.

- **RFC 0001**: entries of a child's path that are also on the path
  being counted are not counted again. Either a minor (0.24, with
  "Changes since 0.23") or a "changed after writers were released"
  note on the precedent of `0001:3948-3953`; agentsession decides.
  A conformance case: a parent and an inheriting child, the prefix
  counted once.
- **agentsession** `DelegatedWork` (`cost.go:151`, `:268-278`) dedupes
  per child only; it drops entries on the counting path. Its callers,
  `export/atif.go:1519` and agenteval's `runner.go:1370`, follow.
- **agenteval** releases with it.
- **dax's meter**: `meter.seed` adds every response entry of each
  linked child's session (`agent/limits.go:156-181`), so after a resume
  an inheriting child would count the parent's spend again and could
  trip `max_cost`. It counts a child's own entries only (those after
  its base).

All of this ships before any inheriting child is written.

### 9. Views and publishing

- **agentconsole** draws a child by its whole path
  (`agentconsole/internal/tui/nav.go:527-545`,
  `agentconsole/view/view.go:893-923`); only `copied_from` items are
  marked (`internal/tui/render.go:484-485`). An inheriting child would
  show the parent's conversation as its own. The child view draws the
  child's own path, with the prefix folded into one row naming the
  anchor.
- **agentredact**: `ownRedacted` skips prefix entries
  (`agentredact/publish/publish.go:247-250`) and `push` sends the whole
  file (`:283-296`), so a child cleared by its judges would publish the
  parent's redacted conversation up to the anchor even while the parent
  is held back. A child with a base is published only after its parent
  (`parent_session`) is, or as a redaction without a base, its prefix
  flattened into a summary, which RFC 0001 permits (`0001:2749`).
  Today's copies carry a similar exposure; the inheriting child makes it
  the whole path.

### 10. One contract, two placements: in process and A2A

Should every sub-agent be an A2A agent? No: every sub-agent is the
**same contract** (anchor, grant, join), and A2A is its remote
placement, as in-process is its local one. It is the arrangement the
plan already has for every part: an interface whose in-process
implementation is the bypass (`docs/plans/README.md`, The model), as
`internal/executor` has `InProcess` and `Remote`. agentturn already
pairs the two: `tools/a2a`'s `TaskInfo` is "the counterpart of
tools/agent's ChildInfo" (`agentturn/tools/a2a/a2a.go:64-65`).

**Why not A2A for all.**

- **`inherit` needs a shared store.** A2A carries a request and an
  answer, not a conversation, lossy by design. An inheriting child reads
  the parent's path from the store; over A2A the conversation would have
  to be sent, across a trust boundary redaction would then guard.
- **Questions change authority.** An in-process child's calls are the
  parent's policy's (`ChildPolicy`) and its questions the parent's, one
  session. A callee decides under its own policy, and reaching the
  caller needs escalation (`--a2a-escalate`).
- **Tasks and events.** A callee is a root with tasks of its own; in
  process, section 5's rule holds by construction
  (`agentturn/run.go:3039-3050`).
- **Cost.** The meter sees an in-process child's calls as they go out
  and can stop it; a remote child's spend arrives after the fact,
  through its record.
- **Overhead.** A process, a token, a card fetch and HTTP per call, and
  the workspace's write lock (`Update`) across processes, for what is
  often a short read-only question.

**What A2A gives that in process cannot.** A child elsewhere: another
machine, a box, a workspace host, another provider, an agent someone
else runs; isolation; and a lifetime that outlives the call (the `peer`
relation). And a model the session's provider cannot reach: the
`profile:model` case (Decisions) is a created peer.

**Creating a peer.** Today dax only calls peers the user's config names
(`ext/a2a`, `Remote`, `ext/a2a/a2a.go:75-90`); the tool takes `input`
alone (`agentturn/tools/a2a/a2a.go:60`) and the callee runs the served
session's live model (`PeerConfig`). The proposal: dax may create a
peer, and a created peer's model is controlled as a sub-agent's is.

- **The grant is a value that travels.** Model, sub-agent model, tools,
  turns, cost, time: in process it becomes the child's `config` and
  `dax:` header members (section 4); for a created peer, the peer's
  start configuration and limits, so the peer enforces them itself. One
  type, two applications.
- **A placement argument** beside `model` and `context`: `placement:
  local` (the default) or `peer`. `peer` creates a peer, a `dax serve
  --a2a` with a generated token and a configuration dax writes from the
  grant, and calls it through `tools/a2a`. `context: inherit` with
  `peer` is refused unless the peer shares the caller's store.
- **The created peer's model is the one it was created with**, recorded
  in its sessions and winning on its resume (section 1's rule on its
  side), not the live model of a served session: `PeerConfig` gains a
  fixed configuration for a peer started from a grant.
- **Its policy is no wider than its creator's**: the extensions and
  rules the grant names, a subset of the creator's; its asks escalate
  to the creator (`--a2a-escalate`), where the creator's policy and
  person answer.
- **The join is the same**: the call's output and a link, `subsession`
  (the peer ends when the call's work does) or `peer` (it outlives the
  call, and is the root's, never a child's). Its cost is counted through
  its record, linked as a subsession's is (section 8).
- **Creating a peer always asks.** It starts a process and may reach a
  host; no shipped rule allows it.

## Changes by repository

| Repository | Change |
|---|---|
| agentsession | RFC 0001 cost rule and its case; `DelegatedWork` counts a shared prefix once; a storetest case for a subsession with `base` and `spawned_by` on every store |
| agenteval | the cost report on the new `DelegatedWork` |
| agentturn | `session`: call-keyed `ForkChild`, a retry branching from the base, a full `replace` config for a fork's first settle, `ChildRecord` for an inheriting child, prefix calls held at the anchor answered. `tools/agent`: the fork hook (`WithCallConfig` / `WithFork`) |
| agentkit | `WithChildAgent` supplies the hook and restores through `childRecord`; manual |
| agentconsole | the child view draws the child's own path, the prefix one row |
| agentredact | a child with a base is published after its parent, or flattened |
| dax | sections 1-7 and the meter (8): recorded model wins on every resume path, plan mode's restore target recorded; `dax:subagent_model`; `Env` live sub-agent model; `/model subagent`; listing and any id with a claim and a per-call price; `model`/`context`/grant arguments; the Kit-tool capability and depth; `taskCall` inherits; README config table and CHANGELOG. Section 10: the grant as one type; `placement: peer` creating a `dax serve --a2a` from a grant; `PeerConfig` fixed for a created peer |
| agentturn (10) | `tools/a2a` and `front/a2a`: whatever a created peer needs to receive its grant that a start configuration cannot carry (none, if the grant is the peer's config) |

## Order

1. **dax 1a**, no sibling release: the recorded model wins (`resumed`,
   `Reopen`, peers, plan mode's `dax:mode_model`); `dax:subagent_model`
   recorded and read from the session's own path; the `Env` getter;
   `/model subagent`; `lastContext` reads the own path.
2. **dax 1b**: model listing (`modelinfo.Lister`), any id on `task` and
   `explore` with its facts claim and ask, the per-call price check.
   This is the review-on-another-model case.
3. **agentsession** cost (RFC and `DelegatedWork`), then **agenteval**.
4. **agentturn**: the call-keyed fork, retries from the base, the first
   config, `ChildRecord`, the hook.
5. **agentkit**: the hook wired. **agentconsole** and **agentredact**:
   the child view and publishing.
6. **dax**: the meter counts a child's own entries; `context: inherit`;
   the grant; the Kit-tool capability and recursion with its depth.
7. The explore measurement, then its fate.
8. **dax 10**: created peers, `placement: peer`, the grant applied as
   a peer's configuration. It needs the grant type (step 6) and not the
   in-process fork; it can follow step 2 if the remote model is wanted
   sooner.

## Open questions

1. **The cost rule's version**: 0.24, or a note on a rule changed after
   writers were released. agentsession's call.
2. **Plan mode's restore target**: recorded as `dax:mode_model`, or
   should leaving plan mode on resume simply keep the recorded model?
3. **A held call at the anchor**: answered in the child as "the
   parent's", or should a call with a held sibling wait to start its
   child until the hold is settled?
4. **A redacted child**: published after its parent, or flattened
   always.
5. **Where a created peer runs first**: a local process, a box, or a
   workspace host.
6. **A created peer's store**: ours (so `inherit` and cost counting
   work as in process), or its own, published to us over RFC 0003.
7. **Creating a peer**: `placement: peer` on `task`, or a tool of its
   own in `ext/a2a`.
