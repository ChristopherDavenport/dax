# Sub-agents as subsessions: an anchor, a grant, a join

Status: draft for review (2026-12-09), after two reviews on another
model; **revised by its prototype (2026-12-10)**, see What the
prototype showed. Nothing built. The second of two proposals: the
first, [subagent-models.md](subagent-models.md), is dax alone and
shipped in v0.0.67 but for its `profile:id` and its model listing. This
one crosses repositories.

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

## Decisions (the user, 2026-12-09 and 2026-12-10)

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
- After the prototype (2026-12-10):
  - **A fresh child's retry stays as it is**, a second root in the
    one session. Only a fork gets a session an attempt.
  - **An inheriting child has its parent's tools, whatever its
    model**, and is held by the policy; a fork with another tool list
    is not offered (section 2).
  - **A redacted child is published after its parent** (section 8).

## What the prototype showed (2026-12-10)

Two earlier drafts were wrong about what the code does, so the three
things below were built as tests before this revision. They are on
scratch branches, not for merging as they stand: agentturn
`subagent-proto` (`session/proto_forkcall.go`, a `WithFork` hook in
`tools/agent`, and `session/proto_*_test.go`) and dax `subagent-proto`
(`internal/protolive`, a live measurement that runs only when asked).

1. **The anchor works, and with less than the last draft asked.** A
   child forked from inside its call's `Execute`, at the entry before
   the response that made the call, opens with what the model had seen
   and its brief as its first prompt; nothing of that response, its
   reasoning, its message or its sibling calls, is in the child. Two
   parallel calls of one response share one base. Every response of
   child and parent verifies, and so do the parent's links. Tested
   with the host's `ForkChild` as it is today, and through
   `tools/agent` with a call-keyed fork.
   - The helper is small: an item entry names its response
     (`response`), so the anchor is the parent of the first item entry
     that names the call's response. When `Execute` runs, every item of
     the response is on the path (items are written before the
     `response` entry, `dispatch` and `link` after it).
   - The link was already written before the child's header by
     `ForkChild`. What a call-keyed fork adds is the link's `call_id`
     in place of a `spawn_id`, the child's ID given and not derived at
     the run's start, and no second link from the run's start or the
     call's end.
2. **Retries and restarts.**
   - **A restart needs no new code in `ChildRecord`.** A process
     stopped inside the child's tool, or once the child had answered,
     and the call run again under its dispatch's key: the child is
     restored from the session its link names, prefix and all, goes on
     in that session, and no second session is made. `AgentOptions`
     seeds a session with a base as it seeds any.
   - **A cut-off call run again is a restore, not a retry.**
     `Agent.Resume` runs it under its dispatch's key, so `WithRecord`
     restores the child. A second attempt, a new child under a call ID
     that has one, happens only where nothing restores: no record
     loader, a detached call (dax's `background: true`), a call ID the
     model used again.
   - **A second attempt as a session of its own works**, with the ID
     RFC 0001 recommends and no counter: `<parent>/<call_id>/<n>`, n
     the first the store does not hold. Both attempts fork at the one
     base, each has a link carrying the same `call_id`, the links
     verify, and `DelegatedWork` counts both. agentsession refuses
     nothing here, so it needs no change to its checks: a helper for
     the ID, and `SubsessionID`'s comment, which says a second child
     appends a root.
   - A fork's first run must not carry the retry mark (it resets the
     leaf, which a session with a base refuses); the prototype's hook
     skips it.
   - **Found, not yet fixed:** a restored run is filed by
     `ChildContext` and `observedChild` under
     `SubsessionID(parent, call)`, the first attempt's session. A
     restored second attempt would be written into the first's. The
     restored run's session has to come from the link `ChildRecord`
     read. Read from the code; the case could not be reached in a test
     without the fix.
3. **The cost of inheriting**, measured through the claude-cli
   provider on Haiku with a recorded dax session's real instructions
   and tools (24 tools; about 18k tokens of settings) and a 52k-token
   conversation, each request carrying its session as a dax run's does:

   | the child's first request | input | read from cache | written |
   |---|---|---|---|
   | inherits, the parent's instructions and tools unchanged | 70,134 | 69,730 | 402 |
   | a second child of the same anchor, the same | 70,134 | 69,730 | 402 |
   | inherits, the parent's instructions, `task` and `explore` cut from the tools | 69,219 | 6,639 | 62,578 |
   | inherits, the task's own instructions and tools | 62,090 | 2,804 | 59,284 |
   | fresh, the task's own instructions and tools | 10,503 | 9,851 | 650 |

   - Keeping the parent's settings reads the whole prefix. Changing
     the tool list alone loses all of it, the instructions too, since
     tools come first in the request.
   - A fresh child's settings are shared between siblings once one has
     written them; in recorded sessions three explores started in one
     response each wrote their own 10k.
   - **What an inheriting child costs is not its first request.** It
     sends the prefix again with every request. In recorded sessions a
     `task` makes about 35 requests and an `explore` about 10, and the
     parent's context when it delegated was 67k and 207k tokens. A
     35-request child at a 207k anchor reads 7.2M cached tokens for
     the prefix alone, against 2.5M for the whole of a fresh task.
   - **The saving is only between same-model children.** Kept settings
     save one write of the prefix (59k tokens above: $0.59 at Fable's
     5-minute write price, $0.012 read). A child on the sub-agent
     model, the default, shares nothing whatever its settings, and is
     still the cheaper child: the same prefix written on Haiku costs
     $0.007.
   - Not measured: the anthropic provider (no key in the shell the
     prototype ran in; the test takes a profile). There the main
     conversation's cache is written for one hour and a sub-agent's
     requests ask for five minutes, through another adapter
     (`internal/provider/cache.go`); whether such a request reads the
     main one's entry is the thing to check before relying on it.
4. **Section 7's double count is real**: with a model call before the
   anchor, `DelegatedWork` counts it once more for each child.

## The proposal

### 1. The anchor and the join

**The anchor is before the response** that made the call: the parent of
the first item entry naming that response (`ItemEntry.ResponseID`). It
needs a new helper, `EntryBeforeResponse`, fifteen lines in the
prototype. `EntryBefore` is not it: it returns the parent of the call's
own item entry, "with whatever its response put out ahead of it"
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

- **A call-keyed fork** (`Recorder.ForkCall` in the prototype):
  `SpawnedBy` the call id, the session's ID the attempt's, and the
  parent's `subsession` link, carrying the `call_id` and the fork's
  base, written before the child's header exists, as RFC 0001 asks
  (`0001:2212-2216`). The run's start and the call's end, which link a
  child today (`writer.link`), write none for a fork.
- **A second attempt is another session**, as RFC 0002 says ("A retry
  of either is another session; a retry that inherits context has the
  same base", `0002:269-271`), with the id RFC 0001 recommends,
  `<parent>/<call_id>/<n>` (`0001:251`). Today a second `Execute` under
  one call id appends a new root to the same child
  (`agentsession/ids.go:66-73`, `ResetLeaf` at
  `agentturn/session/session.go:6143-6145`), which a session with a
  base refuses ("a session with a base has no second root",
  `agentsession/session.go:1052`); and every fresh `Execute` is marked
  a retry (`agentturn/tools/agent/agent.go:910-912`), so a fork's
  first run carries no mark. An attempt's number is the first whose
  session the store does not hold, which survives a restart with no
  counter; each attempt is a fork at the same base, sharing its
  prefix; the link names the attempt. It is rare: a cut-off call run
  again is restored, not retried (What the prototype showed, 2).
  agentsession gains a helper for the id and no check. Fresh children
  stay as they are (open question 1).
- **Restart.** A call's child is restored through `WithRecord` →
  `ChildRecord` (`agentkit/options.go:1300-1308`,
  `agentturn/session/session.go:4839`), not `ContinueChild`, which is
  the spawn path's. `ChildRecord` restores an inheriting child as it
  is. What changes is where the restored run is written: the session
  its link names, which `ChildContext` and `observedChild` derive from
  the call alone today, and so get wrong for a second attempt.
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

**An inheriting child has its parent's tools, always** (the user,
2026-12-10). There is one kind of inheriting child, not two: `inherit`
with a list of the child's own is not offered, and a call that wants
other tools asks for a fresh context.

- The child keeps the parent's tool list and instructions
  **unchanged**, as they are at the anchor, and gets its task as a
  message. The instructions stay with the list because they describe
  it: the delegation guide, the skill catalogue and the deferred
  tools' listing are accounts of tools the child is sent.
- What it may do is held by the policy (`ChildPolicy`) and the grant,
  not by a shorter list: a call to a tool that is not a child's
  (dax-tasks', `skill`, `tool_search`, section 5) is refused, and the
  brief names them.
- **On the parent's model** its requests begin as the parent's do, so
  it reads the parent's cache (What the prototype showed, 3: 69.7k of
  70.1k tokens read, where a list two tools shorter read 6.6k). Its
  first `config` is a delta naming nothing, or none; reasoning stays.
- **On another model** no cache is shared whatever the settings. Its
  first `config` is a delta naming the model, with
  `omit.reasoning: other_models`; no `replace`, so the parent's `omit`
  trims carry over by themselves. It pays full input for the parent's
  conversation; the tool's description says so.

Why one kind: a provider's prompt cache is keyed on a request's
beginning (on Anthropic tools, then instructions, then messages), so
any other list loses the prefix; a child that read its parent's
conversation would otherwise meet calls in it to tools it is not
sent; and the grant, the policy and the record each have one case
instead of two.

The saving is real and narrow. It is one write of the prefix at the
parent model's price, for a child that asks for the parent's model
(`model: main`); the default child runs the sub-agent model and shares
nothing. Either sends the prefix with every request it makes, which is
what an inheriting child costs: `task`'s description says so, and that
a fresh context with a complete brief is usually the better call. The
kit renders the memory block for each request, so the child takes the
parent's instruction parts as they are at the anchor and loses the
cache when one of them changes, as the parent does.

**Can a child's tools change as a suffix, as delayed loading does?**
(Asked 2026-12-10.) Not with what is built, and never for taking a
tool away.

- **Delayed loading is not a suffix on Claude today.** `tool_search`
  appends the loaded tool to the request's tool list
  (`agentkit/toolsearch.go:67-71`, which says the cached prefix
  holds). On Claude the tool list is the start of the request, before
  the instructions and the messages, so the append rewrites
  everything. The record shows it: the three loads in the recorded
  sessions each read nothing from the cache on the next request and
  wrote the whole context again (26.8k, 24.4k and 83.9k tokens, the
  last at Opus's 1-hour write price about $0.67). The held server's
  instructions join the instructions at the same request, which alone
  would lose the messages.
- **The Messages API has the real thing**: a tool sent with
  `defer_loading: true` is in the list from the first request and out
  of the context, and enters it where a tool result carries a
  `tool_reference` block naming it. The list never changes, and a
  load is a block at the end of the conversation. The SDK the
  anthropic provider pins has both; the provider sends neither. That
  is a change to open-responses (a deferred tool, a reference in a
  call's output), the anthropic provider and agentkit's `tool_search`,
  and it pays for itself in the main conversation, sub-agents or not.
  It gets a proposal of its own. The claude-cli provider cannot do
  it: the CLI builds the request.
- **For a child it gives adding, not removing.** With it, a child
  could be given a tool its parent never loaded, at the cache's price
  of one block. What an inheriting child needs is the opposite, fewer
  tools than its parent, and whatever is in the prefix, listed or
  loaded before the anchor, is the child's context too. No provider
  takes a removal after the fact. What stands for one, in suffix
  position, is what was decided: the policy refuses the call, and the
  brief, the child's first message, names the tools that are not its
  own.
- So the decision stands and nothing in this proposal waits on native
  deferral. The two meet in one place: once the parent's rarely used
  tools are deferred, an inheriting child's context holds only those
  the parent had loaded by the anchor, and the list the policy has to
  refuse from is shorter.

### 3. The grant

| grant | recorded in the child | bounded by | enforced by |
|---|---|---|---|
| tools | a fresh child: its `config`. An inheriting child: the parent's list, and the policy | a fresh child: a subset of the caller's. An inheriting child: what the policy leaves it of the caller's | exists |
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
| agentsession | a helper for the per-attempt subsession id, and `SubsessionID`'s comment (no check changes: two links of one `call_id` already verify); RFC 0001 cost, 0.24, and `DelegatedWork`; a storetest case for a subsession with `base` and `spawned_by` |
| agenteval | the cost report on the new `DelegatedWork` |
| agentturn | `session`: `EntryBeforeResponse`, the call-keyed fork with its link (`ForkCall`), per-attempt sessions, a restored run written to the session its link names. `tools/agent`: the fork hook (`WithFork`), asked for by the call's configuration, no retry mark on a fork's first run |
| agentkit | `WithChildAgent` supplies the hook and restores through `childRecord`; manual |
| agentconsole | the child view draws the child's own path |
| agentredact | a child with a base is published after its parent |
| dax | `context: inherit`, with the parent's tools and instructions; the whole-path readers; the grant, staged; the Kit-tool capability, recursion and its depth; the meter's seed |

## Order

1. [subagent-models.md](subagent-models.md), all of it.
2. The prototype, and this document revised by it: done (What the
   prototype showed).
3. agentsession (the id, cost), agenteval.
4. agentturn, then agentkit; agentconsole and agentredact.
5. dax: `inherit`, the grant's first stage, recursion.
6. The grant's cost and time. The explore measurement.

## Open questions

None of the three this section held is open: a fresh child's retry, an
inheriting child's tools and a redacted child are decided (Decisions).

1. **Native deferral of tools on Claude** (section 2): its own
   proposal, and when. It is independent of this one; its saving is
   in every session that loads a tool.
2. **The sub-agents' cache TTL on the anthropic provider**: whether a
   request asking for five minutes reads the main conversation's
   1-hour entry (What the prototype showed, 3). To measure with a key
   before `inherit` ships, since it decides whether a same-model child
   uses the main streamer.
