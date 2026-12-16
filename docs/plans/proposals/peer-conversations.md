# Peers the main agent establishes and converses with

Status: the last stage did not happen as written: dax v0.0.80 removed
the `task` tool and the `DAX_TASK_ENGINE` switch instead of moving
`task` onto the peer engine; side work is a created peer's.
Stages 1 to 3 built for dax v0.0.71 (2026-12-11): the peer
tool set over configured and created peers, created peers in process
on the shared A2A code, background messages, held tasks and resume,
and `instructions` on `task`, on agenttool v0.0.37 and agentturn
v0.0.51. Not yet built: `task` moved onto the peer engine (section 10's
last stage; behind the experimental `DAX_TASK_ENGINE=peer` switch
until it is), and what the stages left for later. The prototype's
findings are in the sections they touched. It takes up what
[subagent-sessions.md](subagent-sessions.md) left under "Placement,
later" and answers it another way: instead of dax starting a second
process and calling it over A2A, what a remote A2A agent can do is
brought to an agent that runs inside dax.

Repositories: agenttool (a per-call resource), agentturn (`tools/a2a`,
`front/a2a`, `session`), agentkit, agentconsole, dax; one check for agentsession, believed to
need no format change.

## The problem

Every agent dax can call answers once and is gone.

- **A call to a configured peer is a new conversation every time.**
  `ext/a2a` builds each peer's tool with no context ID
  (`ext/a2a/a2a.go:227-286`), and agentturn's `WithContextID` is fixed
  when the tool is built (`agentturn/tools/a2a/a2a.go:175-178`), so the
  model cannot say "the conversation we had before". The remote side
  already keeps one: a second message in the same context continues it
  (`agentturn/front/a2a/executor.go:656`, and dax's own
  `serve_a2a.go:265`, one session per context).
- **Nothing reaches a peer that is working.** A2A allows a message to a
  working task; agentturn has both halves, `Steer` on the calling side
  (`agentturn/tools/a2a/a2a.go:363-377`) and `WithDeliverWhileBusy` on
  the served side (`agentturn/front/a2a/steer.go:50`). dax calls
  neither (`serve_a2a.go:112-126` sets no such option).
- **A question a peer asks after its call returned has no answer.** A
  held task that later wants input ends saying what it waits on
  (v0.0.70); the model has no call that answers it.
- **The only agent dax can return to is one the user set up.** Peers
  come from the user's config, read once when the session is built
  (`ext/a2a/a2a.go:168-218`). The main agent can brief a sub-agent
  (`task`) or branch itself (`fork`); it cannot set up an agent of its
  own choosing and then work with it over several exchanges.
- **A peer dax starts as a process** was set aside for four reasons
  that still hold (`subagent-sessions.md:509-521`): its cost cannot be
  counted, an escalated call skips the creator's rules, two processes
  on one directory lose writes, and its token, lifetime and tool have
  no home.

## The model

A **peer** is an established agent: it has a name, a description and
settings of its own, and it holds conversations. It is not a sub-agent.
A sub-agent is briefed by one call and is that call's work; a peer
exists before the message and after the answer.

Peers differ in who established them, and in nothing else the main
agent can see:

| | A configured peer | A created peer |
|---|---|---|
| established by | the user, in `peers` of their config | the main agent, with `peer_create` |
| when | before the session | during it |
| its settings | its own, wherever it runs: dax has a URL and a token | chosen by the main agent: its instructions, its model, its tools |
| runs | elsewhere, over A2A | in this process |
| belongs to | the user; any session may call it | this session: its record, its cost, its policy, its end |
| after the session | goes on | its conversations are in the session's record, and come back when the session is resumed |

**Establishing differs; conversing is the same.** One tool set
addresses both kinds, and a message to a created peer does what the
same message to a configured peer does: the equivalence of section 6,
which is the measure of this proposal.

**A task is one unit of a peer.** The peer is the general thing: an
agent with instructions, a model and tools of the main agent's
choosing, conversations, tasks of its own, questions and a life as
long as its session. `task` is that with no name: established,
sent one message and ended by a single call. It is set up by the same
rules, runs on the same engine and behaves the same; every difference
between the two follows from the task having no name to be addressed
by again (section 10). `fork` is neither: it is the main agent on a
side branch, and shares its conversation, which no peer does.

## Decisions (the user, 2026-12-11)

- **A peer tool set of its own**, mirroring A2A's configuration: a
  peer is a different thing from a sub-agent, so it is not an argument
  of `task`. (The first version of this draft put `name` and `to` on
  `task`.)
- **The main agent converses with the peer.** A peer's question goes
  to the main agent, not past it to the person.
- **Native**: a created peer runs inside dax.
- **Configured peers are the established ones; a created peer is
  established by the main agent**, which sets up its context, its
  model and the rest, and it is tied to the main session.
- **What is built natively is to be exactly equivalent to the remote
  equivalent** (section 6), **on fully shared code**: a created peer
  is the A2A serving and calling code joined in process, not a second
  implementation held equal by tests.
- **Configured peers' own tools go**, with no release of overlap: a
  configured peer is addressed through the set.
- **A created peer has background tasks**, as a remote one does.
- **A task is a limited subset of a peer**, not a peer a stretched
  task.
- **A created peer's tools are given exactly as `task`'s are**: any of
  the tools the main agent has. That is what makes `peer_create` its
  own step: the base context and the tools are set before anything is
  said to the peer, and a message carries neither.
- **The main agent sets the instructions, of a peer and of a task
  alike.** With that, **`task` is a distinct unit of a peer that
  behaves the same** (section 10), not a separate mechanism kept in
  step with it.
- **The in-process join is the SDK's HTTP pair in memory**, not a
  direct call (after the prototype's first step; section 6).
- **A created peer's asked call is escalated over A2A**, the shared
  path, not put to the person by a route of its own (after the
  prototype's second step; section 4).
- **The order of a response's messages to one conversation is kept
  by agenttool**, not by a rule for the model (after the prototype's
  third step; section 3).
- **Where a task, a created peer and a configured peer behaved
  differently, there is one rule for all three** (after the
  prototype's fifth step). The two it settled: with nobody to answer
  an approval, the call ends saying which call it waits on, and
  nothing is refused in the person's place (section 4); and a task
  has background work of its own, as a peer does (section 10).

## The proposal

### 1. The tool set

Three tools, in dax-a2a, present from the start of every session, so
no tool joins or leaves the list when a peer is created (a tool added
mid-session rewrites the whole prefix on Claude):

- **`peer_create`** establishes a peer. Its arguments mirror what a
  configured peer's entry and card say, with the settings in place of
  the address:

  | argument | |
  |---|---|
  | `name` | lowercase letters, digits and hyphens; unique among this session's created peers and the configured ones |
  | `description` | one line: what this peer is for, as a card's |
  | `instructions` | the peer's instructions, written by the main agent: who it is, what it knows, what it is to do; omitted, the default a `task` has |
  | `model` | `subagent`, `main` or a model id, as `task` takes; asked about and priced as `task`'s is |
  | `tools` | `task`'s `tools`, by the same rule and the same code: the exact list, any of the main agent's tools by name; omitted, `task`'s default |

  It runs nothing and returns the peer as established. It is the only
  call that sets any of this: `peer_send` takes no instructions, model
  or tools, so a peer is what it was established as for every message.
  The argument is `instructions`, not `context`: `task` refuses a
  `context` argument since v0.0.68, with an error that names `fork`
  (`ext/agents/task.go:124-135`), and the two tools take the same
  names.
- **`peer_send`** sends a message: `peer`, `input`, and optionally
  `conversation` and `background`. It returns the peer's answer and
  the conversation it was said in. It is A2A's `message/send`.
- **`peers`** lists the peers this session can address, configured and
  created, each with its description, where it runs, and its
  conversations with their state. It is the card and `tasks/get`.

Cancel is `task_cancel` and the abort, as now (section 5).

```
peer_create {name: "reviewer", description: "reviews changes to internal/box",
             instructions: "You review Go changes for races and ...", model: "main",
             tools: ["read", "grep", "glob", "ls", "bash"]}
peer_send   {peer: "reviewer", input: "Review the relay change on this branch."}
peer_send   {peer: "reviewer", input: "Fixed both; look again at relay.go."}
peer_send   {peer: "staging",  input: "Is build 412 deployed?"}
```

**Each configured peer's own tool goes.** Today a configured peer is a
tool named by its config key. With the set, it is addressed as
`peer_send {peer: "staging"}`, like any other, in the release that
ships the set. A user's rule that allows a peer by its tool name stops
matching and is written `peer(staging)` (section 7): a `Changed:` line
in the changelog, and a line at start-up for a rule that names a peer's
old tool, since such a rule would otherwise go quiet and the peer
start asking.

### 2. A created peer

- **Its instructions are the main agent's to set**, and so are a
  task's: `instructions` on `peer_create` and on `task`, one rule.
  - Given, the text is the agent's own part of its instructions, in
    place of the default's: the main agent says who this agent is and
    how it works, and dax's prompt is not put under it (open
    question 1).
  - Omitted, the default is the one a `task` has today: the sub-agent
    preamble and dax's prompt (`ext/agents/task.go:69`).
  - What is not the main agent's to drop stays in either case, as
    parts of their own: the project's AGENTS.md chain, the line that
    holds an agent to the tools it was given
    (`ext/agents/agents.go:161`), and what dax tells every agent about
    where it runs.
  - Instructions allow nothing: each call is decided by the session's
    policy, whatever the agent was told.
  - They are on the record: the agent's session records what it was
    told, part by part, as a child's does now.
- **Its model** is the one named, as `task`'s is, asked about and
  priced by the same claim.
- **Its tools are given as `task` gives a sub-agent's**
  (`ext/agents/grant.go:45-93`), not as a served dax offers a
  caller's:
  - any tool the main agent has, by name: dax's, an extension's, an
    MCP server's, one held back until `tool_search` loads it included
    (`extension.Env.Tool`), and so a tool a served dax keeps from its
    callers too, since it is the person's own main agent that gives
    it;
  - the exact list; omitted, `task`'s default;
  - naming a tool allows nothing: each call the peer makes is decided
    by the session's policy as a sub-agent's is (`Env.ChildPolicy`),
    so what asks in the main conversation asks in the peer;
  - refused, as for `task`: the tools that act on the main
    conversation itself, and `fork`, which is the main agent's own
    continuation;
  - `task` among them hands on no more than the peer was given, as a
    sub-agent's does.
  One function resolves a list for `task` and for `peer_create`. It is
  in dax-agents today; it moves to `extension`, where dax-a2a can use
  it as any extension could.
- **What is a peer's by being one is not in the list.** A peer has
  tasks of its own (section 5), so the task tools come with it and act
  on its own tasks; `task` refuses them to a sub-agent today because
  there they are the main conversation's (section 10 for what changes).
  A peer may also `peer_send` to the user's configured peers. It does not have `peer_create`, which is
  the main conversation's (open question 3).
- **Tied to the session:**
  - recorded in the session's store, each conversation a subsession
    of the main session (section 3);
  - under the session's policy, mode and rules, as a sub-agent is;
  - in the session's workspace, under its write lock and process
    registry: one process, one lock, which answers the write-lock
    point of the placement list;
  - counted by the session's meter and stopped by its cost limit;
  - ended with it: a run in flight stops when the process does; the
    peer and its conversations are read back from the record when the
    session is resumed;
  - nobody else's: no other session lists it, and an A2A caller of
    this dax cannot address it.
- **Who may create one**: the main conversation. `peer_create` is
  kept to it as a person-only tool is
  (`extension.Extension.PersonOnly`): a sub-agent, a fork, a created
  peer and an A2A caller's run are not given it.
- **Its definition is on the record.** `peer_create` writes the
  settings as an entry of the session (namespace `dax`, as the mode
  entry is), and each conversation's session records the configuration
  it ran under, as any session does. A resumed session rebuilds its
  created peers from its path.

### 3. Conversations

A peer holds conversations, as an A2A agent holds contexts.

- **`conversation`** is a label the main agent chooses. Omitted, it is
  the peer's default conversation, so the plain case is one peer, one
  thread. A label not yet used starts another conversation with the
  same peer, and the result says a new one began.
- **Configured**: the label maps to the remote's context ID, which is
  the remote's string: recorded on the call's `Callee` record
  (`agentturn/tools/a2a/callee.go:40`), sent back on the next message,
  never shown to the model as something to type.
- **Created**: the conversation is a session of its own, a subsession
  of the main session linked by `spawn_id` (RFC 0001 0.19), the ID
  derived from the peer's name and the label. Each call's output names
  the conversation's leaf in its `parents`, which is how a reader gets
  from a call to the run that answered it
  (`agentsession/docs/rfcs/0001-agent-session-format.md:2249-2252`).
- **One task at a time in a conversation.** A message starts a task;
  the call is the task. Two calls to one conversation in one response
  run in the order the model wrote them, and calls to other peers and
  conversations run alongside. The prototype found this needs
  agenttool: a response's calls run at once, a call does not know its
  place in the response, and a tool's `Resource` is one name for every
  call of the tool, which would run every `peer_send` one at a time.
  So a tool may name the state each call touches from its arguments
  (`CallResource`, read by the executor through `ResourceOfCall`), and
  `peer_send` names its conversation. Without it the second message
  was refused as busy; with a lock of dax's own alone, the two were
  delivered in arrival order, the second first in 20 runs of 20.
- **A message to a working conversation is delivered to it.** A
  conversation is working, from the main agent's side, when its task
  is in the background (`background: true`, or a held task dax still
  follows). `peer_send` to it puts the message into the running task:
  the peer takes it before its next model request, the call returns at
  once saying it was delivered, and the answer comes as the task's
  result. At most 16 untaken messages
  (`agentturn/front/a2a/steer.go:57`); text and files.
- **Served dax**: `dax serve --a2a` turns on `WithDeliverWhileBusy`,
  so a caller's message reaches the task it names. dax already mounts
  the handler that carries it (`serve_a2a.go:181`).

### 4. Questions and approvals

- **A question goes to the main agent.** A peer that needs something
  from its caller ends its task asking (A2A's input-required). The
  call returns the question, marked as one, and the main agent answers
  with its next `peer_send`, after asking the person in its own words
  if it must. This holds for both kinds. For a configured peer it
  replaces today's wiring, which puts the remote's question to the
  person inside the call (`ext/a2a/a2a.go:280`).
- **An approval is the person's.** A call the peer's own policy asks
  about is not a question for the main agent, which could then approve
  what the person's rules withhold. It goes to the person, named as
  the peer's: for a remote, as an escalated call does now
  (`WithAskCaller`); for a created peer, by the same path. With nobody
  to ask, the task ends saying which call it waits on, and stays
  answerable. That is one rule for a task, a created peer and a
  configured one (the user, 2026-12-11). It is `task`'s rule today.
  It replaces dax-a2a's for a remote peer, which refuses the call in
  the person's place with a note (`ext/a2a/a2a.go`, `refuseEscalated`)
  and lets the peer go on: run on the peer's engine, a task whose
  write nobody approved answered "written" and the main agent read a
  success.

The prototype's second step ran both routes. Put straight to the
session's elicitor, the question named no run, no `peer_send` call and
no peer. Escalated (`front/a2a`'s `WithEscalation`, answered by
`tools/a2a`'s `WithAskCaller` from the `peer_send` call), it carries
all three, and a decline reaches the peer with the person's note. So a
created peer's executor escalates, under an authenticator that names
the session for every in-process request, and has no elicitor of its
own. The policy's reason still says "sub-agent"
(`Env.ChildPolicy`), which wants a peer's wording.

### 5. A peer's background work, cancel, end, restart

- **A peer has tasks of its own.** A created peer starts background
  sub-agents and processes and gets their late results, as a caller's
  run in a served dax does. "Only the original keeps tasks and events"
  ([subagent-sessions.md](subagent-sessions.md), section 4) was
  decided for children. It stands for a fork; a peer is not a child;
  and a task, a unit of a peer, has tasks of its own as a peer does
  (the user, 2026-12-11), which reverses it for `task`.
- **Its work holds its task open, and the main agent holds a task for
  it**, by what v0.0.70 built for remote peers, unchanged: the peer's
  A2A task stays working while its background work runs
  (`agentturn/front/a2a/executor.go:973`), the call returns the answer
  so far and hands the main agent a task
  (`agentturn/tools/a2a/tasks.go:92`), and the peer's later answer is
  that task's result, which wakes the main agent. The conversation is
  working until then, so a `peer_send` to it is delivered into it
  (section 3).
- **What a peer leaves running is the peer's**, not the root's: its
  task list is its own, and `task_cancel` on the main agent's mirrored
  task cancels the peer's task and, with it, the work that held it. A
  process a created peer starts is in the session's registry, as a
  sub-agent's is, since the workspace is shared (section 6, files).
- **Cancel** ends a task, never a peer or a conversation:
  `task_cancel` for a background or held task, the abort for a
  foreground call. For a configured peer the `relation` decides
  whether the abort reaches it, as now.
- **No close** in the first stage. An idle created peer is sessions on
  disk and nothing in memory. Open question 4.
- **Restart.** A resumed session finds its created peers and their
  conversations on its path, and its remote conversations in its
  `Callee` records. A remote task that was held is found again
  (`ResumeTask`, v0.0.70). A created peer's task in flight, and the
  background work holding it, is lost with the process, as a served
  dax's is when it restarts: the same call finds it gone and says so
  (`ErrTaskLost`).
- **Rewind.** A created peer's name and a conversation's label are the
  session's on every branch. After a rewind to before `peer_create`,
  the peer is not on this path: `peer_send` does not find it and
  `peer_create` refuses the name as taken, saying to choose another.

### 6. Equivalence

**The claim.** Put a `dax serve --a2a` in the same directory, with the
same model and rules, in place of a created peer, and the main agent
cannot tell: the same tool, arguments, result text, states and
refusals for every message, and a record of the same shape. A
difference is allowed only where the boundary between two processes
makes it, and each is listed below.

**Fully shared code** (the user, 2026-12-11). What a remote
conversation does (one task a context, busy, delivery to a working
task, the question, cancel settling pending calls, the hold) is a
state machine in agentturn's `front/a2a`, and what a call to it does
is `tools/a2a`. A second implementation for the native case would
drift. So a created peer is those two halves, joined in process, and
dax has no code path that is a created peer's alone past the
transport and the settings:

- one `front/a2a` executor a created peer, built with the peer's
  configuration (section 2), recording each conversation through
  `WithRecorderFor` into the session's store, as `dax serve` does for
  a caller (`serve_a2a.go:265`, `agent/peers.go:103`);
- one `tools/a2a` remote a peer, configured or created, behind
  `peer_send`: the same code builds the message, follows the task,
  hands a held one back and reads the answer;
- between them, for a created peer, the SDK's own JSON-RPC client
  transport and JSON-RPC handler, joined by a round tripper that
  serves each request in memory: no listener, no socket, no token.
  The encoding, the streaming and the error objects are then the
  SDK's, the same as over a network. agentturn adds the round
  tripper, about 150 lines; a2a-go ships none (checked at v0.3.15).

The states, refusals and texts are then equal because they are the
same lines of code. What differs is configuration, and only where
`peer_create` set it: the context, the model, the tools and, with
them, whose policy decides a call (settings, below).

**Why HTTP in memory, and not a direct call** (the prototype's first
step; the user, 2026-12-11). Three joins were built and `tools/a2a`'s
suite run over each, 39 tests with no assertion changed, all passing.
Probes of what a caller or a served run can observe then told them
apart:

- a direct call, client to handler with the same pointers and the
  caller's context, is not equivalent: the peer's run sees the
  caller's context (its tool asked the caller's person, and its
  record was written into the caller's), raw errors cross that a
  remote never shows, values are shared where a wire copies them and
  numbers keep their Go type, and a request's context outlives a
  reader that left its stream;
- a hand-written wire-faithful form removes those, and restates the
  SDK's encoding and error mapping, to be kept in step with it;
- the in-memory HTTP form restates nothing, and differs from a
  network call in the URL recorded (`inprocess:<name>`) and three
  headers net/http adds.

So nothing reaches a created peer from its caller's context by
accident: the person's approvals and the session's record are wired
on the peer's side, as a served dax wires them.

**The rule for a change.** A capability a peer gains is built in the
shared halves and reaches both kinds at once. A branch on "created" in
dax-a2a, outside establishing a peer and choosing its transport, is a
defect; the review of each change looks for one.

**What cannot be equal, and is said so:**

| | remote | created |
|---|---|---|
| files | its own directory | this session's, under one write lock |
| lifetime | outlives the session; a task in flight, and its background work, survives our restart | a task in flight and its background work end with the process |
| failures | the network's: a dropped stream, a timeout, a lost task | none of them |
| identity | a token, an owner per context | one process, one person |
| settings | the user's, fixed: a served dax offers a caller its tools without the person's own, under the caller floor (`agent/mode.go:377-392`) | the main agent's, at `peer_create`: any of its tools, decided as a sub-agent's calls are |
| the record | the remote's store; ours names a URL, a task, a context | this session's store; the link names the session |
| cost | not counted | counted, and under the session's limit |

**The test that keeps it.** One table of conversations (a first
message, a second, a new label, a message to a working task, a
question and its reply, an asked call, cancel in each state, a
peer's background work holding its task and its late answer,
a restart) run twice by the same test body: against a created
peer, and against a served dax reached over HTTP. It asserts the same
results and the same record shape, and names each row of the table
above where it lets them differ.

### 7. Policy

- dax-a2a's rules name its own tools. `peer_send` claims the peer it
  addresses, `peer {name}`, as `task` claims its model, so a rule
  names a peer: `peer(staging)`.
- **A configured peer asks** unless the user allowed it, as now.
- **`peer_create` and a message to a created peer are allowed**, as
  `task` is: the peer acts under this session's policy, and every call
  it makes is decided there. Its model asks as `task`'s does.
- A project's config can add no peer and allow none, as now.

### 8. What the model is told, and the views

- The delegation guide gains the distinction: `task` for work you can
  brief completely and want one answer from; `fork` for work that
  needs this conversation; a peer for an agent you will come back to
  (a reviewer you send revisions to, a worker you redirect).
- The peers and conversations in being are in the hidden note at the
  start of a run, appended only when the set changed, and again after
  a fold; `peers` lists them on request.
- **toolrender**: `peer_create` draws the name, the model and the
  description; `peer_send` the peer, the label, the message and the
  start of the answer; a delivered message says delivered.
- **agentconsole**: a conversation is one child with several runs.
  Opening a call's row shows the conversation at the run that call
  started, found by the output's `parents`.
- **Status line**: unchanged; `background` counts tasks in motion.
- **On a real model** (the prototype's last step; Haiku through the
  `claude` CLI, one run of each, so a first reading and no more):
  - told to create a reviewer, have it review a file, fix what it
    found and send it a second message, the model called
    `peer_create` once and `peer_send` twice to one conversation, and
    the reviewer confirmed the fixes;
  - asked only for a review that "stays consistent across rounds",
    with no tool named and no line in the delegation guide, it did
    the same, from the tools' descriptions alone;
  - asked a question one task answers, it used `task` and created no
    peer, on today's path and on the engine alike;
  - the reviewer's second message read its first from the cache
    (3,416 of 4,728 input tokens on its first request), and with
    instructions of the main agent's writing its requests began at
    about 2,800 tokens, against the main agent's 8,200;
  - every session, main and child, verified.
  The model itself remarked that a peer it gave four tools had three
  more, the task tools: `peer_create`'s answer should say why. Both
  times it named the conversation itself and did not use the default.
  Still to measure before it ships: several runs, another model, and
  whether the guide's new line changes how often a peer is chosen
  where a task would do.

### 9. Limits

- Turns are a task's, as the peer's configuration sets them.
- A created peer's cost is the session's.
- A grant of cost or time for a peer's whole life waits on the grant's
  second stage ([subagent-sessions.md](subagent-sessions.md), section
  3). A peer is the first thing the main agent starts whose total is
  not bounded by one call's turns, which raises that stage's priority.
- Four background sub-agents at once, one count for the session
  (`ext/agents/background.go:129-134`), which the main agent and its
  created peers share, as a served dax's callers share its four today.
  Open question 6.
- No limit on the number of peers in the first stage.

### 10. `task` is one unit of a peer

```
task {input, instructions, model, tools, background}
  =  peer_create {instructions, model, tools}   with no name
   + peer_send   {input, background}            once
   + the end of that peer
```

- **One set of rules.** `instructions`, `model` and `tools` mean on
  `task` what they mean on `peer_create`, resolved by the same
  functions; `input` and `background` what they mean on `peer_send`.
  An argument added to one is added to the other.
- **One engine.** A task's run is a conversation of an unnamed peer on
  the engine of section 6, so its states, its refusals, its cancel and
  its result text are a peer's because they are the same code. dax
  keeps no second path for a sub-agent.
- **One policy.** Each call is decided as section 2 says, which is
  what `task` does now (`Env.ChildPolicy`).
- **Every difference follows from having no name:**

  | a peer | a task |
  |---|---|
  | named, listed by `peers` | unnamed, not listed |
  | conversations, each many messages | one conversation, one message |
  | its question is answered by the next message | its question is its answer, and nothing can reply: brief another, or establish a peer |
  | a message while it works | none: nothing addresses it |
  | lives as long as the session | ends with its answer |
  | recorded as a subsession linked by its name | recorded as a subsession linked by its call, as now |

- **What follows, and changes `task`:**
  - `task` gains `instructions`.
  - A task that leaves background work running holds its call open as
    a peer's does, and the call becomes a task of its caller's that
    ends with the late answer (section 5). Today a sub-agent has no
    background work of its own, so a child that starts a command and
    ends its turn says "started it" and is never heard from again;
    on the engine its call is held and its answer follows.
  - A task started by a peer or by a task is a unit of its own, and
    counts a level of `max_subagent_depth`, as now.
- **What must not change**: a `task` call that gives no `instructions`
  reads to the model as it does today (its description, its result,
  its renderer), and a session recorded before the move still draws
  and verifies. The task tests in `ext/agents` run unchanged against
  the engine before the old path is removed.
- **What the prototype showed** (its fifth step): `task` ran as an
  unnamed peer behind a switch, in about 150 lines of dax and no
  library change. The tool the model is offered was byte-identical,
  a plain answer and `background: true` read the same, and the record
  verified. Of task's 40 tests, unchanged, 30 passed. The ten that
  did not:
  - five assert the child's tool list, which gains the three task
    tools: the decision above, so their expectation changes;
  - three are the nobody-to-ask rule of section 4;
  - one: a child out of turns answered with nothing and no error,
    where `task` says it stopped and why. The stop cause has to
    travel in the A2A task's final status (agentturn);
  - one: in one response, an allowed call seems to have run ahead of
    an asked one before it (not yet traced; agentturn `front/a2a`).
  A person's note also reached the child as "The caller session
  said: …", where a task gives the note alone: the framing is kept
  for all three (the user, 2026-12-11), so a task's child reads it
  framed too. Not yet examined on the
  engine: the depth limit, "yes, always" grants, progress while the
  child works, a foreground abort, the retry.
- **Still to settle**: a call cut off by a restart. Today
  the replay rule continues the task's child from the record
  (`agentturn/tools/agent/agent.go:591-632`); a peer's task in flight
  is lost with the process. One of the two becomes the behaviour of
  both.
- **Where it lives.** `task` stays dax-agents' tool and the peer tools
  dax-a2a's. The engine is offered to both through `extension`, as
  anything two extensions need is.

## What is not proposed

- **A process of its own.** A created peer shares the directory. Work
  that needs its own checkout or machine is a configured peer, a
  `dax serve --a2a` the user starts there.
- **The person speaking to a peer directly.** The main agent
  converses.
- **A peer that outlives its session**, or one another session can
  address. That is a configured peer.

## Changes by repository

| Repository | Change |
|---|---|
| agentsession | none expected. A check, and a storetest case: a `spawn_id` child continued by several calls, each output's `parents` naming the child's leaf, verifies and is counted once |
| agenttool | `CallResource`: the shared state a call touches, named from its arguments, which the executor chains a batch by; `WithCallResource`, `ResourceOfCall`, forwarded by `Wrap` and `Follow`; RFC 0001, and whether it is carried over MCP |
| agentturn | `front/a2a`: a run's stop cause in the task's final status, a batch's allowed call held behind an asked one before it, a note given as the answerer's words; `tools/a2a`: the stop cause read back as the call's error. `tools/a2a`: the conversation taken from the call, with a store the host supplies; a reply to a waiting task; a message to a working one; an in-memory round tripper joining the SDK's JSON-RPC client to its handler, with no listener; a callee record that names a session. `session`: such a link, and the output's `parents` |
| agentkit | whatever the kit must expose for a second executor over a narrowed configuration with tasks of its own; manual |
| agentconsole | a child opened at the run a later call started |
| dax | `extension`: the tool grant `task` uses and the peer engine, for any extension. dax-agents: `instructions` on `task`, and `task` moved onto the engine. dax-a2a: `peer_create`, `peer_send`, `peers`; configured peers behind them and their own tools removed, with the start-up line for a rule naming one; created peers, their executors, their tasks and their record; the claim and the rules; the question to the main agent. `serve_a2a.go`: `WithDeliverWhileBusy`. toolrender, the delegation guide, README, design.md, the equivalence test |

## Order

1. **The tool set over configured peers**: agentturn (`tools/a2a`),
   then dax: `peer_send` and `peers`, conversations, delivery to a
   working task, the question to the main agent; the per-peer tools
   removed in the same release. Remote only, so it fixes the behaviour
   a created peer must then equal.
2. **A prototype of the created peer**, scratch branches as `fork`
   had: the in-memory join (done, section 6), one executor, `peer_create`, a
   peer's background work held and mirrored, `task` run as an unnamed
   peer beside today's, the record verified, the equivalence table run
   both ways, the model's use measured. This document is revised by
   it.
3. **Created peers**: agentsession's check, agentturn, agentkit,
   agentconsole, dax. `instructions` on `task` ships here, on the path
   `task` has.
4. **`task` onto the engine**: the old sub-agent path removed once the
   task tests pass against the peer's.
5. Later: a grant of cost and time; an end for a peer; peers creating
   peers.

## Open questions

The shared engine, the cut-over of the per-peer tools, a peer's
background tasks, its tools, who sets the instructions, `task` as a
unit of a peer, a task's own background work and the rule with nobody
to ask are decided (Decisions).

1. **Given `instructions` stand in place of dax's prompt** (section
   2), with the project's AGENTS.md and the harness's own lines kept.
   The other reading puts them after dax's prompt, so an agent always
   has dax's conventions and the main agent only adds to them.
2. **A task call cut off by a restart** (section 10): continued from
   the record, as `task` is today, or lost with the process, as a
   peer's task in flight is. One rule for both.
3. **Peers of peers.** Proposed: a created peer may message the
   user's configured peers and may not create peers. A task may do
   neither.
4. **An end for a peer.** Proposed: none yet.
5. **A remote's question no longer reaches the person directly**
   (section 4). It follows from the main agent conversing, and it
   changes what a configured peer does today.
6. **Background limits** (section 9): one count of four shared by the
   main agent, its peers and their tasks, or a count each. Shared, a
   busy peer can leave the main agent none.
7. **A created peer's calls are decided as a sub-agent's**, not under
   the caller floor (section 2). It follows from giving it the main
   agent's tools as `task` does. The other reading keeps the floor,
   and a created peer in a permissive mode is then held to the default
   one.
