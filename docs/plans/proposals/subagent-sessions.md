# Sub-agents as subsessions: an anchor, a grant, a join

Status: draft for review (2026-12-09), after two reviews on another
model. Nothing built. The second of two proposals: the first,
[subagent-models.md](subagent-models.md), is dax alone and buildable
now. This one crosses repositories and **waits on a prototype**
(Before anything is built): two of its earlier drafts' fixes were
wrong about what the code does, in ways a failing test shows in minutes.

Repositories: agentsession (cost: RFC 0001 and `DelegatedWork`; a
per-attempt id), agenteval (its cost report), agentturn (`session`,
`tools/agent`), agentkit (`WithChildAgent`), agentconsole (the child
view), agentredact (publishing a child), dax.

## The problem

A sub-agent that sees the parent's conversation keeps a copy of it, and
a sub-agent has no sub-agents.

- **A forked task copies.** `taskCall` puts the parent's transcript,
  without its reasoning items, into the child's prompt
  (`ext/agents/task.go:109-117`); `tools/agent` marks the items copied
  (`markCopied`, `agentturn/tools/agent/agent.go:776`) and the child
  records each again with `copied_from`. Every reasoning item is
  dropped, the same model's included. The record says a copy was made;
  it does not say where in the parent the child began.
- **`explore`** takes no context argument: always fresh
  (`ext/agents/agents.go:130-163`).
- **A sub-agent has no sub-agents.** `task`'s child gets `env.Tools()`
  and `env.SubagentTools()` (`task.go:78`); no Kit tool (dax-agents,
  dax-tasks, `skill`, `tool_search`) reaches a child, and `extension`
  has no way to offer one.
- **A child's limits are fixed**: 40 turns for `task`, 10 for
  `explore`, and the session's cost limit shared with everything else.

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
  naming the child.
- **The grant** is what the child is given to work with and must finish
  within: tools, model, turns, cost, time. It is recorded in the child,
  is never more than its caller holds, and is a plain value, so it can
  be applied to a child in process or handed to an agent elsewhere
  (Placement).
- **The root owns what outlives a child.** A child gets no late results
  and no events; what it leaves running is the root's.
- **Recursive.** A child may start children of its own, each anchored
  in its caller, each with a grant cut from its caller's.

The session format already has this: "A subsession that inherits its
parent's context is a fork whose header also carries `spawned_by`"
(`agentsession/docs/rfcs/0002-agent-session-store.md:267-268`), and
RFC 0001's `subsession` link check compares only `parent_session` and
`spawned_by`, so a `base` does not disturb it.

## Decisions (the user, 2026-12-09)

- **No change to the file format.** A child's file holds what its model
  and harness saw; the store keeps the prefix once. cas already does
  (`agentsession/cas/cas.go:2229-2326`, RFC 0002 lines 260-265). A
  prefix-omitted file was considered and dropped: it would break RFC
  0001's rule that a file is self-contained.
- **Fully forked children with a grant; only the original keeps tasks
  and events; recursive.**
- **`explore` may go**, decided by measuring (section 6).
- **`model` and `context` are independent**; `context` is `fresh` or
  `inherit` (`fork` accepted as a synonym for one release, since
  recorded sessions replay).

## Before anything is built

Three things to learn from a prototype in agentturn and dax, as tests,
before this document is revised again:

1. **The anchor** (section 1): a child forked before the response
   that made its call, with reasoning and parallel calls in that
   response, takes its brief as a first prompt and its hashes verify.
2. **Retries** (section 1): a second attempt of one call, and a child
   restored after a restart.
3. **The cost of inheriting** (section 2): the input tokens a child
   pays, cached and not, when it keeps the parent's instructions and
   tools and when it replaces them.

## The proposal

### 1. The anchor and the join

**The anchor is before the response** that made the call: the parent of
the first entry that response wrote. It needs a new helper.
`EntryBefore` is not it: it returns the parent of the call's own item
entry, "with whatever its response put out ahead of it"
(`agentturn/session/session.go:5472-5489`), so reasoning and earlier
sibling calls of the same response would be in the child's prefix, the
calls unanswered, and the child's first prompt would be refused (`Run`
requires a prompt to open with the outputs of the calls the transcript
leaves unanswered, `agentturn/run.go:90`).

Before the response, the prefix stands alone: every call on it is
answered, no placeholder is needed, parallel children of one response
share one base, and the child gets its task as its first message, the
brief after the directive, as today.

**agentturn/session** already makes a child with a base:
`Recorder.ForkChild` / `ForkChildBefore` (`session.go:5335-5459`), its
agent seeded with `AgentOptions` (`session.go:2695`), which lines the
writer up with the prefix and records nothing again. It serves children
the host starts. The changes:

- **A call-keyed fork**: `SpawnedBy` the call id, and the parent's
  `subsession` link written when the call is dispatched, before the
  child's header exists, as RFC 0001 asks (`0001:2212-2216`); today
  `writer.link` runs at the child's run start.
- **A retry is another session**, as RFC 0002 says ("A retry of either
  is another session; a retry that inherits context has the same base",
  `0002:269-271`), with the id RFC 0001 recommends,
  `<parent>/<call_id>/<n>` (`0001:251`). Today a second `Execute` under
  one call id appends a new root to the same child
  (`agentsession/ids.go:66-73`, `ResetLeaf` at
  `agentturn/session/session.go:6143-6145`), which a session with a
  base refuses ("a session with a base has no second root",
  `agentsession/session.go:1052`); and every fresh `Execute` is marked
  a retry (`agentturn/tools/agent/agent.go:910-912`), so a pre-made
  fork would fail on its first run. So: agentsession gains the
  per-attempt id and `ids.go` says so; an attempt's number is the first
  whose session the store does not hold, which survives a restart with
  no counter; each attempt is a fork at the same base, sharing its
  prefix; the link names the attempt. Whether fresh children move to
  per-attempt sessions too is open question 1.
- **Restart.** A call's child is restored through `WithRecord` →
  `ChildRecord` (`agentkit/options.go:1300-1308`,
  `agentturn/session/session.go:4839`), not `ContinueChild`, which is
  the spawn path's. `ChildRecord` learns the inheriting child.
- **What the child is seeded with**: `AgentOptions` as it is. Person
  messages keep a person's words through a fold; reserved call ids are
  already seeded (`session.go:2700`).
- **A fork writes an interrupted run end first** (`closeOpenRun`,
  `session.go:5452`), then its run starts; the child's `config` is its
  first `config`, not its first entry.

**agentturn/tools/agent** cannot import agentsession, so the fork is a
hook: `WithCallConfig`'s result asks to inherit instead of returning
copied items, and a `WithFork` hook supplies the seed. **agentkit**
supplies it in `WithChildAgent` (`options.go:1279-1314`). **dax**:
`taskCall`'s `inherit` returns the directive and the brief and the
request to inherit; it no longer walks the parent's transcript.

**Readers of the whole path.** A session with a base has its parent's
entries on its path, and dax reads the whole path for its own state:
session grants (`agent/grants.go:213`), background work to close as
lost (`agent/lostbackground.go:67`), the env in force
(`agent/checkouts.go:149`), `dax.context` (`lastContext`,
`agent/window.go:230-243`). Each is decided and tested: a child takes
the parent's env and context settings from the prefix, and never its
grants or its open background work, which read the child's own path
(`OwnPath`, `agentturn/session/session.go:5493`).

### 2. The child's settings, and what inheriting costs

Two kinds of inheriting child, because a provider's prompt cache is
keyed on a request's beginning: on Anthropic, tools, then
instructions, then messages. (To be measured, item 3 above; the cache
is used, `open-responses/providers/anthropic/request.go:237`.)

- **Same model as the parent**: the child keeps the parent's
  instructions and tools **unchanged** and gets its task as a message;
  what it may do is held by the policy (`ChildPolicy`) and the grant,
  not by a shorter tool list. Its requests begin as the parent's do, so
  it reads the parent's cache. Its `config` is a delta naming nothing,
  or none; reasoning stays (same model).
- **Another model**: no cache is shared whatever the settings. The
  child's first `config` is full, `replace: true`, its own model,
  instructions and tools, with `omit.reasoning: other_models`, and the
  parent's `omit` trims carried over (a `replace` drops them). It pays
  full input for the parent's conversation; the tool's description
  says so, and a fresh context with a complete brief is usually the
  better call.

If the measurement shows no saving, the first kind falls away and every
child replaces.

### 3. The grant

| grant | recorded in the child | bounded by | enforced by |
|---|---|---|---|
| tools | its `config`, or the policy for a same-model child | a subset of the caller's | exists |
| model | its `config` | [subagent-models.md](subagent-models.md): the policy, a price | that proposal |
| turns | `dax:max_turns` header member | the caller's remaining turns, else the tool's default | exists (`MaxTurns`) |
| cost | `dax:max_cost` header member | the caller's remainder | not yet |
| time | `dax:timeout` header member | the caller's remaining deadline | not yet |

- `dax:` members, not dotted: limits stop requests and do not change
  them (`agentsession/docs/rfcs/0001-agent-session-format.md:267-282`).
- A grant only narrows: a call asking for more than its caller holds is
  refused, not clipped.
- **Staged.** Tools, model and turns first; they need nothing new.
  Cost needs a meter that exists when no limit is set (today it is nil
  then, `agent/limits.go:39-41`), a per-child budget found by context,
  and the amount set aside when the child starts, so parallel children
  cannot each spend the remainder. Time needs a run deadline, which
  neither dax nor agentturn has. Neither blocks section 1.
- A child that reaches its grant ends as a run stopped by a guard does,
  answering with what it has ([subagent-models.md](subagent-models.md),
  section 5), and the call's output says which limit.

### 4. The root owns what outlives a child

- A child loop gets no Tasks and no Events from its caller
  (`agentturn/run.go:3039-3050`). That stands: a child receives no late
  result and starts no run from an event.
- dax-agents' `background: true` and the task tools are not a child's.
- **A child keeps `process`.** A coding task starts a server to test
  against. The process registry is the session's
  (`tool/process.go:452-464`), so what a child starts is the root's
  already; the child's answer lists what it left running, and the root's
  process tools reach it.

### 5. Recursion

- **A capability in `extension`**, for every extension: an extension
  says which of its Kit tools a child may have (dax-agents' `task` and
  `explore`; not dax-tasks', not `skill`, not `tool_search`), and the
  session offers them to children through `Env`.
- A nested child's `task` call is decided inside its caller, a child
  (`ChildPolicy`, `ext/agents/task.go:82`), whose asks reach the person
  only while a front is attached; a background child stops on one
  (`ext/agents/background.go:160-166`). So a nested call may name only
  the two configured models unless a rule allows the model.
- Each grant is cut from its caller's remainder.
- **A depth limit**: user config `max_subagent_depth` (default 3, 0 for
  no nested sub-agents), validated as `max_turns` is
  (`internal/config/config.go:1085-1086`), with a precedence test and a
  README line; the project layer may only lower it. `dax:depth` on each
  child's header.

### 6. explore

Measure before deciding. Run a fixed set of questions (the explores of
recent sessions) through `explore` and through `task` with
`model: subagent` and a read-only tool grant, and compare the bytes the
answer adds to the parent's context, whether the parent re-read what
the child read, and the turns used. If `task` with a read-only grant
answers as cleanly, `explore` becomes a grant rather than a tool.

### 7. Cost across sessions

RFC 0001 counts a child's path "the prefix included"
(`0001:2386-2398`). For a child inheriting at an anchor the prefix is
the parent's own path: the parent's model calls are counted twice.

- **RFC 0001**: each entry is counted once across the tree. A minor
  (0.24), since readers' totals change.
- **agentsession** `DelegatedWork` (`cost.go:151`) dedupes per child
  only; its callers follow (`export/atif.go`, agenteval's
  `runner.go:1370`). **agenteval** releases with it.
- **dax's meter**: `meter.seed` adds every response entry of each
  linked child (`agent/limits.go:156-181`), so a resume would count an
  inheriting child's prefix again. It counts a child's own entries.

All of it ships before any inheriting child is written.

### 8. Views and publishing

- **agentconsole** draws a child by its whole path
  (`agentconsole/internal/tui/nav.go:527-545`,
  `agentconsole/view/view.go:893-923`), so an inheriting child would
  show the parent's conversation as its own. The child view draws the
  child's own path, the prefix one row naming the anchor.
- **agentredact**: `ownRedacted` skips prefix entries
  (`agentredact/publish/publish.go:247-250`) and `push` sends the whole
  file, so a child cleared by its judges would publish the parent's
  redacted conversation up to the anchor while the parent is held back.
  A child with a base is published only after its parent.

## Placement, later

The grant is a value, so the same contract could be met by an agent
elsewhere: a peer dax creates over A2A, given its model and limits as a
sub-agent is. That is not in this proposal. A model on another provider
needs no peer ([subagent-models.md](subagent-models.md), section 4),
and what is left, isolation or another machine, raises its own
questions, each found in review:

- a peer's cost cannot be counted: its `Callee` record names a URL, a
  task and a context, no session
  (`agentturn/tools/a2a/callee.go:39-50`), and `DelegatedWork` skips a
  link with none (`agentsession/cost.go:179`);
- an escalated call is approved by a person and runs "without asking
  the policy again" (`agentturn/front/a2a/escalation.go:93-96`), so the
  creator's rules and mode do not hold the peer;
- the write lock is one process's (`tool/workspace.go:178-192`), so two
  processes on one directory lose updates: a created peer wants its own
  worktree, and is then a worker on a branch, not a sub-agent sharing
  files;
- its lifetime, its token and its tool (peer tools are built once at
  start).

It gets a proposal of its own if the need comes.

## Changes by repository

| Repository | Change |
|---|---|
| agentsession | the per-attempt subsession id; RFC 0001 cost, 0.24, and `DelegatedWork`; a storetest case for a subsession with `base` and `spawned_by` |
| agenteval | the cost report on the new `DelegatedWork` |
| agentturn | `session`: the before-response anchor, call-keyed fork with its link at dispatch, per-attempt sessions, `ChildRecord` for an inheriting child. `tools/agent`: the fork hook, no retry mark on a fork's first run |
| agentkit | `WithChildAgent` supplies the hook and restores through `childRecord`; manual |
| agentconsole | the child view draws the child's own path |
| agentredact | a child with a base is published after its parent |
| dax | `context: inherit`; the whole-path readers; the grant, staged; the Kit-tool capability, recursion and its depth; the meter's seed |

## Order

1. [subagent-models.md](subagent-models.md), all of it.
2. The prototype (Before anything is built), then this document
   revised by what it shows.
3. agentsession (the id, cost), agenteval.
4. agentturn, then agentkit; agentconsole and agentredact.
5. dax: `inherit`, the grant's first stage, recursion.
6. The grant's cost and time. The explore measurement.

## Open questions

1. **Retries of a fresh child**: per-attempt sessions too, as the RFC
   recommends, or leave them appending a root as today.
2. **A same-model child keeping the parent's tools**: is the policy
   enough to hold it, or must its tool list be cut even at the cache's
   cost? The measurement decides how much is at stake.
3. **A redacted child**: published after its parent (recommended), or
   flattened into entries of its own.
