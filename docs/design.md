# Design

dax is a coding agent built as one session that owns the conversation's
state, a loop that emits fine-grained events, and fronts that are thin
subscribers. It is a minimal core, meant to be extended. The session
knows no tool: everything the model can do comes from an extension, and
dax's own capabilities are extensions like any other (see Extending). A
Go program built on dax adds its own at compile time. There is no runtime
plugin system; at run time the user adds tools only as MCP servers.

Where the tools act is no more special than which tools there are. dax
should feel the same whether its tools act on this machine or elsewhere:
the session runs over one `workspace.Workspace` (the agentworkspace
module's), every tool and every
check the policy makes goes through it, and this machine's directory is
one implementation of it (see Workspaces).

Most of the machinery is not in this repository. dax is the product that
assembles sibling libraries, each independently versioned, and keeps
only what is specific to a coding agent. This document says what that is
and the rules the assembly keeps.

## Planes

A turn is where three planes meet, and dax is built so that each is
reached through an interface a wire can stand behind. In one process the
execution plane keeps its wire, in memory, and the others leave theirs
out. Which machine provides any of them makes no difference to the turn.

| Plane | What it does | What the turn sees | In process | Elsewhere |
|---|---|---|---|---|
| AI | inference | `openresponses.Streamer` | Ollama on this host | any provider, any host |
| Execution | acts on files, processes and the world, through the tools | the executor (workspace-mcp's `offer` and `connect`, with dax's tool sets from `agent/toolsets.go`): the extensions' tools, their facts and their calls, over a `workspace.Workspace` | the same tools served in dax's own process over the session's workspace (`offer.NewServer`) and reached over MCP in memory (`connect.Remote`) | `dax execute` in a container or on a host: the same tools served over stdio MCP (`offer.NewServer`), their facts, replay claims and stamps made there, reached by `--executor` (`connect.Remote`); or `dax workspace-mcp serve`, this program's binary copied to another machine and run over ssh, reached by `--workspace ssh://` (`connect.SSH`, the same executor); or the tools here over a workspace served elsewhere, `dax workspace` (agentworkspace's `remote`), reached by `--workspace` |
| Human or autonomous | prompts, steers, answers permissions and questions | agentturn's control contract (`agentturn.Control`), which the session implements over the kit's (`agentkit.Control`); a view follows the record and the events and sends intents (agentconsole) | the REPL, `-p` (`agent.Drive`), the terminal client | a front over a wire (`agentturn/front/control`, beside `front/a2a`), or a controller that answers by rule |
| The record | what the planes agree happened | `agentsession.Store` | the local content-addressed store | a store over the wire (agentsession RFC 0003) |

So running dax on a laptop, in a container with the user attached from
elsewhere, or headless under a controller are one system with the
planes in different places, not three modes. A person at a terminal and
a controller that answers by rule are the same plane: whoever holds the
session's control. The plane's control contract is agentturn's
(`agentturn.Control`: prompt, queue, resume with answers, abort, the
run's events, the questions asked while a call runs as events, answered
with `Reply`), beside its A2A and Responses fronts, and served over HTTP
by `agentturn/front/control`. The session is dax's controller: it
implements the contract over agentkit's `Kit.Control` (the run context,
the engine's release of held calls, the queued entries, the head move)
with dax's own rules on top (the calls an abort left answered on the
next prompt, `ErrHeld`, the questions no front here can answer not
asked). What a view shows is the record, which leaves through
agentsession (a Follower here, RFC 0003's `remote` over a wire), and the
events: agentconsole is such a view, and it is not the controller. It
takes the record and the events in and sends what the user asks out as
intents, which the terminal client hands to the session
(`client.Direct`). `dax serve` puts a session's control and record on
the wire (`serve.go`), and `dax attach` is the terminal client over them
(`attach.go`). A session is one conversation: every view attached to it
drives it, and independent work forks.

A2A is not a plane. It is the boundary between two such systems, each
with its own turn, planes and record: to the caller the other system is
part of its execution plane, a tool call its policy decides
(through `a2a-mcp`); to the callee the caller is its human or
autonomous plane, the controller that prompts it (`agentturn/front/a2a`).
Each side sees tasks and artifacts, never the other's transcript, which is
why a front uses the control contract and not A2A. A call the callee's policy asks
about is answered by the callee's own human plane; the caller's tools it
was lent come back to the caller to run.

An agent the main agent makes (dax-a2a's `agent_create`), a *made agent*,
is both sides in one process: the callee is front/a2a's executor over its
configuration, the caller is `a2a-mcp`, as for any agent, and the two are
joined by an HTTP request in memory (front/a2a's `HandlerRoundTripper`),
not by a direct call, so the served run sees none of the caller's context.
Only making it and the transport differ from an agent elsewhere; reaching
it goes through the same code.

`dax serve --a2a` is dax as the callee (`serve_a2a.go`): front/a2a on
serve's listener, its JSON-RPC and its card behind an A2A token of their
own under the principal `a2a`, which the control and the store do not
take, so a caller lent the agent is not lent the human plane or the
store. Each A2A context is a conversation, so it is a session of its own
(one session, one conversation): an agent per task under the served
agent's configuration (`agent.Session.PeerConfig`: the same model,
extensions, policy, MCP servers and workspace), seeded from front/a2a's
conversation store and recorded through `WithRecorderFor` in a dax
session in the served session's store (`agent.Session.OpenPeer`,
`PeerRecord.Attach`, opened for each task and let go after it, with the
task's skill grants). A grant therefore lasts for its task: under
`--a2a-escalate` a grant made before the task went input-required is gone
when the caller's approval resumes it, so a later call the grant would
have let run is asked again, which fails closed, where the served
session keeps its grants across an approval. The run's context carries
that session's recorder, so the kit's hooks write their verdicts there,
and the conversation it comes from, which every question names. A
question from a conversation, a call the policy asks about, a
sub-agent's asked call or a tool's own, is asked only of a view attached
when it is asked, one following the control's events
(`agent.Session.Viewing`, `SubscribeView`), not of serve's hold on the
session's questions: with none it is refused at once. When the last view
goes while it waits, it waits a grace (`Options.ViewGrace`, five
seconds) for a view to attach again, as a client reconnecting after a
broken stream does, which the agent shows the questions still waiting;
past the grace it is refused, never allowed, and a reply that came first
stands. `--a2a-escalate` puts the model's own calls the policy asks about
to the caller (`WithEscalation`) instead, for a host nobody attaches to;
front/a2a leaves a nested call to the loop, so a sub-agent's asked call
and a tool's question still go to a view. The transcripts, the owners,
the escalated calls and the waiting tasks are kept in a private
directory under `~/.dax/a2a`, one per session store (its resolved root),
working directory on this machine and workspace (its kind, ref and
root), locked by the serve that keeps it, so a restart keeps them and
two serves never share them. Closing stops taking A2A work first, then
ends and waits for the runs, then refuses every write to the directory
before it lets go of the lock. front/a2a saves a transcript when a task
is over, so a run cut by a kill is on the session's record alone. The
store marks a task while it is at work (`working/`), and as the next serve
starts, `session/a2arecord`'s `Recover` puts what the record has of such a
turn back into the conversation. A session that holds a run of anyone else's,
or one a person has open, is left alone. The tasks are kept there too, so a
caller can read, answer and cancel its task after a restart; one that was
under way is then failed. All of it is front/a2a's `FileStore` and `Server`
and that `Recover`; dax says where the directory is, who may call and which
session records a conversation. The
conversations and the served session act in one workspace at the same
time, as parallel sub-agents do.

Where dax does not keep to this yet, and what each needs:

- The human plane over a wire: `dax serve` listens on loopback only
  unless it serves HTTPS with a certificate (`--tls-cert`, `--tls-key`),
  and a view cannot move the head from the tree over it. agentconsole's `client.Direct` takes the first
  run start it sees after a prompt as that prompt's, so a prompt refused
  in the instant another view's run starts is reported as taken.
- The execution plane: `dax execute` serves the tools over stdio MCP
  and `--executor` (`agent.Options.Executor`, `connect.Remote`) runs a
  session's tools there, reading the project's files (AGENTS.md,
  `.dax/skills`, `.dax/config.json`) through it, and starts the MCP
  servers in it; the project's files are read one request per stat,
  listing or read. An MCP stdio server starts in the workspace only
  when the workspace can start a long-lived process with pipes
  (`workspace.Starter`, which an executor's view is); in a workspace
  that cannot, it starts where the turn runs, and with an executor
  that cannot, it does not start. `dax execute` advertises
  `workspace-mcp/standard` (`toolset.StandardID`), and the tools it
  serves are workspace-mcp's `tools` (dax's package `tool` aliases them),
  so the offering names the set whose tools it runs. `--workspace
  ssh://` takes the same executor path (`agent.SSHWorkspace`): it needs no
  dax installed there. A server over ssh keeps the default read ceiling.
- Agents, of `dax serve --a2a`: front/a2a writes a conversation's transcript, its escalated
  calls and the task it waits on in three calls, each replacing the one
  record whole, so a crash between them leaves the record a step behind,
  not torn; and a conversation runs under the model and reasoning serve
  started with, not a later `/model`, though its MCP servers are the
  session's as they are.

## Who owns what

| Concern | Owner | dax's part |
|---|---|---|
| Wire types, the provider client | `openresponses` and its `providers/anthropic`, `providers/gemini` | `internal/provider` picks one from the config; `vertex` routes each request by model family to the anthropic or the gemini adapter over Vertex AI clients |
| The agent loop, events, steering, follow-ups, retry | `agentturn` | `agent` configures and drives it |
| Assembling a loop from parts | `agentkit` | `agent.open` is one `agentkit.New` call over the session's options and every extension's |
| What the model can do | dax's extensions; a program's | `extension` is the type; `ext/coding` (dax-coding), `ext/skills` (dax-skills), `ext/memory` (dax-memory), `ext/a2a` (dax-a2a), `ext/language` (dax-language, off unless `language_servers`, or a box's config names them), `ext/boxcheck` (dax-check), `ext/boxservice` (dax-service): claims in every executor session (box, executor command or URL, ssh), whose tools and instructions the session has only when the workspace serves the set at the version dax runs (`Extension.InstructWhenBound`, read when the tools are bound, not guessed from the mode); `ext/workspaces` (dax-workspaces): `workspace_create`, `workspaces` and `workspace_close`, in a `--box` session, or with the user's `workspaces` |
| Where an agent's words came from | `agentturn/session` writes it: the link of a call to the agent it reached, by a2a-mcp's record beside the result, and the entry of the agent's session that wrote its words, once it is found there; `front/a2a` carries that between the two sides; `agentsession`'s `Trace` walks it | says which tools' word a link is written on, those its extensions own (`linkedTools` in `agent/agent.go`, for every recorder it opens), and asks a2a-mcp's server alone for that record (`connectAgents` in `ext/a2a`), no server of the user's config; and for an agent it made, and no other, that the two sides may name each other's sessions, and which `agent_send` a message is of (`peer.origin` in `ext/a2a`) |
| Judging the calls beside the policy | `agentmonitor`: what a judge is shown of a session, the two judges, the runner that judges in the background under a cap, their record | dax-shadow: which calls it is told of (`ext/shadow/gate.go`, from the verdict alone: `Verdict.AllowedBy`, never a second decision), the live sessions, the judges' store beside the sessions', the models (`Env.UnmeteredModel`, past the session's limits, which the judges must not reach for it, counted under the extension's name in `agent.Info.Beside`); `dax sessions gc sweep` prunes the store of sessions that are gone; `shadow.go`, `dax sessions shadow`. No verdict of a judge reaches the engine, the agent or the judged session's record |
| Reaching an agent | `a2a-mcp`: an MCP server over A2A agents, its card and client (`connect`), following tasks and finding them again, what a model reads | dax-a2a: a server and client of its own for each loop, in memory (`Env.ConnectMCP`); `agents`, `agent_send`, `agent_read`, `agent_cancel` passed to it; the claim by a configured agent's name, files read from paths, the person's answer to an approval (`Options.Approve`), events to the inbox of the call whose task they are of |
| A made agent | `agentturn/front/a2a`, joined in memory to `a2a-mcp` | dax-a2a: `agent_create`, `agent_close`; what it is and has from `ext/agents` (`agents.Options.Define`, one `agentkit.Definition`), one kit for all its conversations (`Env.NewAgent`), each recorded as subsessions |
| The agent served to A2A callers | `agentturn/front/a2a` over a2a-go's server | `serve_a2a.go`: the A2A token, a session per conversation, where the conversations are kept; `agent.Session.PeerConfig`, `OpenPeer` and `Viewing` |
| Tool contract, MCP client, the facts claim | `agenttool` | `tool`: dax-coding's read, write, edit, glob, grep, ls, bash, each making the facts claim (`agenttool.Factual`), and `Files`, the tools' view of a workspace; `facts/factspolicy`: the policy's subjects and the rewrite hook from those claims |
| Where the tools act | `agentworkspace`: the `Workspace` interface, `Starter`, and `Local`, this machine's directory | the session's workspace (`Options.Workspace`, or a `Local` over `Dir`); MCP stdio servers started in it through `Start` |
| Where the tools run | workspace-mcp (`toolset`, `connect`, `offer`, `internal/bind`); dax | `agent/entry.go`: `agent.Workspace`, how a box, a directory over ssh or an executor is reached and what dax knows of it, and `agent.OpenWorkspace`, the one function that opens them (trust, saved grants and lists still tell an ssh directory by its recorded ref, and only the prompt's `Workspaces:` section goes by how dax reached it), with, for every session, the local directory's included, what dax itself knows of its workspace (made by dax, reached over a connection, this machine's directory), which the rest of the package asks in place of looking for an executor, and the opening of the workspace and its tools; `agent/executor.go`: `agent.Executor`, the client a session started with `--executor` runs the extensions' tools through (`connect.Remote`), with each model response's facts read together for its decisions; `agent/ssh.go`: what is the ssh entry's own and the identity of a directory there; `agent/toolsets.go`: the extensions' tool sets, served in this process over MCP in memory (`inProcess`) or served by `dax workspace-mcp serve` and `dax execute` (`workspacemcp.go`, `execute.go`, `ServedSets`) |
| Allow, ask, deny | `agentpolicy` | `policy` merges one source per extension with the user's and the project's; dax-coding's rules, matchers and the bash splitter's use are in `ext/coding` |
| The session record | `agentsession` | `Options.Store` or the store at `Root`, `dax sessions list`, `dax sessions verify`, `--resume`, `dax sessions gc`; or `Options.Recorder`, a recorder an evaluation runner opened (`agent/eval.go`: `HeaderOf`, `SessionOptionsOf` and `Build` for agenteval's `Runner`, a header that is not dax's refused before anything is written) |
| AGENTS.md | `agentsmd` | the session: the chain's extent, reading it through the workspace, screening and budget |
| Skills | `agentskill` | dax-skills: directories, trust |
| Memory | `agentmemory` and its MCP `server`, which the kit reaches (`WithMemoryServer`) as any harness reaches one, in memory here; agentkit's `memorypass` | dax-memory: where the store is, the scopes, that it is the person's, when a pass runs and who is asked |
| Settings | dax | `internal/config` |
| Presentation | dax (REPL); agentconsole (the terminal client) | `front.go`, `internal/render`; `toolrender` draws dax-coding's and dax-a2a's calls, and the removed sub-agent tools', in the terminal client |
| The command line | dax | `dax.Main`; `cmd/dax` calls it with no options |

## Rules that hold

1. **One owner of conversation state.** The `agentturn.Agent` holds the
   transcript and the pending calls. A front sends it commands
   (`Prompt`, `Steer`, `FollowUp`, `Abort`); it does not hold a pointer
   into state. `State()` is a snapshot.
2. **Events are dispatched in order, synchronously, from the loop.** A
   subscriber that wants to be decoupled owns its own buffered channel.
   This is what keeps a renderer consistent with the transcript.
3. **The event stream is the interface to a front.** The REPL, print mode
   and any future front consume the same events. If a front needs
   something the stream does not carry, the event is added in the loop;
   there is no side channel.
4. **Nothing above the session imports a provider or a tool.** A front
   gets a `*agent.Session` and the callbacks it supplied; the model, the
   tools and the policy are chosen before it runs.
5. **Everything durable is an entry in the session store.** If it is not
   in the record it does not survive a restart: the transcript, each
   policy verdict, the memory manifest, a model switch. `dax sessions verify`
   rebuilds every recorded request and checks its hash.
6. **Unknown kinds decode, they do not fail.** The record is read by
   newer and older dax alike; the format's own versioning says when a
   reader is too old, and dax says so on `--resume`.
7. **`context.Context` is the only cancellation mechanism.** `Abort`
   cancels the run's context; a call cut off in flight is answered on the
   next prompt as having possibly run.
8. **Fail toward asking.** The policy's default is ask. A bash command it
   cannot read is asked about or blocked, never allowed because a rule
   happened to match its first word.
9. **Background work reports to the session that started it, framed as
   data.** What the model starts and goes on without (a `background`
   process, or a message to an agent) hands its
   result back as the agent's own input. Run as a task (agenttool RFC
   0002), its end is its call's late result and starts a run when the
   session is idle; handed over through `Env.Deliver`, it starts none
   and is taken by the next run, or by the run in flight before its
   next model call. The session frames it, never the
   extension that made it, and labels it untrusted. The work ends with
   the session and is not kept for a restart.

## The run

A turn is one assistant message plus its tool calls and their results.
Calls in a batch run concurrently, except that `bash` is a barrier
(agenttool's `Barrier`): a command runs alone in its place in the
batch, after every call before it and before every call after it, so
it never races a concurrent edit of the same file, while the calls on
either side of it still overlap each other. That is dax's whole
concurrency policy. Sub-agents, and under
`dax serve --a2a` the A2A callers' conversations, run beside the main
agent in the same workspace, and nothing orders their calls against
its.

After each tool batch the loop polls for steering messages and, when the
model returns with no tool calls, for follow-ups. A line typed during a
run is steering; `/follow text` is a follow-up.

A call the policy asks about ends the run with the call pending. The front
asks the user, the answer is recorded as a person's, and the run is
resumed. Calls the policy allowed but held because a sibling asks are
released with the answer.

The rules may change while calls wait: a mode switch, a saved grant, or a
restart under another config. A waiting call is then decided again, only
ever more strictly (agentpolicy's `Release` and `Reopen`). One the rules now
deny does not run, approved or not, and the model reads why. A held call
they now ask about does not run either, and the model reads that it may call
it again. An approval of a call they still allow or ask about stands.

A restart reads the waiting calls when the session opens
(`Kit.ReadAgentOptions`), once the session has its kit: a policy hook that
came first (`notYet`) leaves them unread while the kit is being built. So
the question and its reason are today's, a call now denied is no question,
"yes, always" is offered again, and the call runs with a stamp of this
process, since the one on the record holds only in the process that made it.
Nothing runs and no model is called by opening. When no question is left,
the next prompt goes past the calls that still wait: none of them runs
because somebody typed something else. The model reads the prompt once, with
an output for each call: the refusal, for one the rules deny, and for one
they allow that it did not run and may be called again. That is
agentkit's `Control.Prompt`; dax answers the calls itself where one was cut
off or is a removed tool's. A run that ends waiting on held calls alone is
another matter: the turn is the same, nobody typed anything, and it goes on
with them (`releaseAlone`).

In one process nothing reads the calls again at the switch itself. The
question stays as it was asked, so a trip into plan mode and back keeps it.
The answer is what meets the new rules.

A sub-agent's question is the exception: it is asked while the sub-agent's
run goes on, not by a run that ended, and the rules are not read again after
the answer. A call you approve there runs though a switch made meanwhile
would deny it.

A call a resumed session found that nobody was asked about is
answered with text that says what is known: it was cut off and may have
run; it never reached its tool; it was denied.

## The prompt

The session's part of the system prompt is a role line, each extension's
instructions in order (dax-coding's nudge toward glob, grep and ls over
shell commands; dax-a2a's guide to agents), the user's
`instructions_file`, and the working directory. `agentkit` renders and
joins the rest in a fixed order: the skill catalogue, the memory block,
then the AGENTS.md chain (`~/.dax/AGENTS.md`, then every `AGENTS.md`
from the repository's root down to the working directory, nearest last).
The chain follows the convention (https://agents.md), which places files
at the repository's root and below it: the repository's root is the
nearest directory at or above the start holding a `.git`, nothing above
it is read, and with no repository the chain is the start directory's
file alone. The project's files are named in the prompt by their names
in the workspace (`AGENTS.md`), as agentkit renders the chain it reads
through the workspace's file system; the user's file keeps its absolute
path. Between the user's file and the chain come the files the user
names in `agents_md_global`, for every session whatever the repository
holds; like `~/.dax/AGENTS.md` they are the user's, not the project's,
so they are read on this machine whatever the workspace, a container's
included, and are not screened. A project's config may not set it.
The agents the main agent makes read the chain with the user's
`~/.dax/AGENTS.md` and without `agents_md_global`, which is the main agent's.
An A2A caller's requests carry the chain without
the user's files (`agent/caller.go`): a BeforeModelCall after the
kit's put the part rendered without them in its place, and refuse a request
that still names one (a guard rewrote the part), so the caller's record
holds what it was sent. The agents a caller makes are defined without them
(`Env.AgentDefault`).
What a layer left out, a file over the budget or a skill that
would not load, is printed at start as `omitted:`. The AGENTS.md
chain's budget is the user's `agents_md_budget` (64 KiB by default),
spent on the person's own files first; a project's lower one bounds the
repository's files alone, after those, so it never pushes the person's
out (`Options.AgentsMDProjectBudget`). The chain is read under
agentsmd's `Truncate`: the first file over the budget is cut at a line,
with agentsmd's marker, and sent, and the files after it are left out
whole (`agentsMDOptions` in `agent/trust.go`, which the start chain, the
kit's part and the nested hook share; the omission's `Kept`, agentkit's
from agentsmd, is the bytes of it sent). A file cut or left out is the one omission every front
says without `-v` (`agentsMDNotice` in `front.go`): the model was not
given instructions the person may count on, and the nearest file, the
most specific, is the one to go.

Side work is a made agent's (dax-a2a, below). dax had sub-agent tools
of its own, in the extension dax-agents: `explore` until v0.0.69, `task`
until v0.0.80, which ran a child agent for one message, and `fork`,
which continued the main agent on a branch of its conversation. A
made agent with a complete brief does their work and can be sent to
again, so they were removed; `task` can come back if sessions show agents
mostly made for one message and costing noticeably more turns or
tokens than a task did, and `fork` if work turns up that a brief cannot
carry. A record that holds their calls still resumes and draws: dax-a2a,
which is in every session, declares them retired and keeps their
renderers and origins. `ext/agents` is what is left, a library of what a
made agent is built from. `max_subagent_depth` bounds how deep
agents make agents (`Env.SubagentDepth`).

An `agent_create` may name a working directory, `workdir`, for its agent:
focus and not isolation. It is carried on the context of the agent's run
(`extension.WithWorkdir`), set where the run is recorded (`peer.record`),
which its hooks and tools derive from, and the session's binding of the executor
(`agent/indir.go`) has a call, its claim and its replay made from that
directory by the extension's `InDir` (dax-coding's `ext/coding/indir.go`:
the file tools' paths joined to it, a command prefixed with `cd`), so the
policy decides on the paths the call touches in the workspace and the tool
runs the same call, on any executor. The directory is in the agent's
`Definition` on the record; an agent it makes inherits it or names one
relative to it. The AGENTS.md of a directory below the session's is
delivered to a made agent as to the main one (`nestedmd.go`), after a tool
touches a path in it; the agent's first request does not hold it.

A made workspace (`workspace_create`, `ext/workspaces`) is a place the box
server makes or derives, on a connection of its own (`boxworkspaces.go`),
joined to the session as an MCP server (`extension.Env.Workspaces`,
`agent/made.go`). Its `group` is the box server's own argument, with the
workspace's name as the member's: the network is agentworkspace's. It is
never reconnected: the connection holds the place.
The session grants `mcp__<name>__*`, bound to the place's id and never
kept, and agentkit's tool filter keeps the box's lifecycle tools from every
model. The extension keeps the table; a name is used once. A close marks
the workspace closing, so that no agent starts in it, then returns the
place, and brings a copy's work into its source or lands it. An agent made
with `workspace` is built from what the join found (`agents.Options.Define`),
and no resumed session builds it again.

A made agent given the three tools makes its own. What an agent may list and
close is one rule, what it holds a tool of: the main agent the session's
tools, a made one those its `extension.Holder` notes, which dax-a2a puts on
the context of the agent's runs. A holder notes made workspaces' tools
alone. A server whose maker is a made agent is filtered out of the session's
tools, and reaches its maker, and whom it hands it to, through
`extension.Workspaces.Tool`, from the maker's next turn (a `ToolProvider`
over the agent's own). The holder also keeps what the agent and those under
it made: `agent_close` calls it, which closes each as `workspace_close` does
without dropping, and keeps the agent if one fails. An agent's definition
records which of its tools were a workspace's (`made`), so that an agent
built again leaves those out.

An `agent_create` may name its agent's tools (`ext/agents/grant.go`):
any of the creating conversation's, resolved by name through `Env.Tool`,
which finds an extension's, the kit's own and a deferred MCP server's
that is not loaded. The list is the new agent's configuration, recorded in
its conversations' sessions; it grants nothing, since every call a
child makes is decided by `Env.ChildPolicy`. An agent hands on no more
than it has (`agents.Holding`), and refused is what acts on the main
conversation, a name an extension owns and does not give a made agent
(`Extension.PeerTools`, `Env.PeerRefused`). A child's verdict that asks
for want of a rule is decided again under the session's grant scope
(`sessionGrantFor`), so a child inherits the grants the main
conversation holds, the person's and a skill's.

The main agent's prompt carries dax-a2a's guide to agents, which follows
what the session has: the
whole of it when an agent can be made, the lines on reaching an agent
when there are configured ones alone, and none with
neither. It says that the main agent's context lasts the session, so
broad reading and a change it can brief completely go to a made agent, the
first with only the tools that look (`Env.ReadOnlyTools`, which
`agent_create`'s description names), while a known file, a small change
or code it must see to decide stays with it. It checks a report before
building on it and passes the findings on in its reply, since a front
shows only the start of a report. The tools' descriptions say how each
works; the guide says how to divide the work. A made agent is told
the main prompt without it (`Env.SystemPrompt` leaving dax-a2a out). The memory block and the AGENTS.md chain
follow as parts of its own kit: rendered again for
each of the child's requests and recorded in its session with their
source and trust, so a memory entry a model wrote is recorded as
untrusted there as it is in the main session, not as the product's
prompt. An `AGENTS.md` below the start directory reaches the model the
turn after the work reaches its directory, through a file tool's path or
the reads and writes a bash line's facts claim names, as one message
recorded as composed from the file (`nestedmd.go`, read back from the
transcript, so a resume or a fold needs no state); the made agents have the
same hook (`Env.NewAgent`), so each is given what its own work
reaches. A message dax composes from someone else's text and sends with
the person's line, an MCP server's prompt (`/mcp__S__P`) or a resource
the line mentions (`@S:uri`, `agent/mcpresource.go`), is marked with
agentturn's `WithProvenance`: the prompt or the resource as
its instructions layer, and untrusted, so the record never reads a
server's text as the person's words. Of the memory tools a made agent has
`memory_search` and `memory_read` alone by default (dax-memory's `Extension.Agent`); another
extension's kit tool reaches it only when its `agent_create` names it.

## Tools

The tools below are dax-coding's. `read`, `write`, `edit`, `glob`,
`grep` and `ls` go through `tool.Files` over the session's workspace,
and `bash` runs through the workspace's `Exec`; none uses `os` or
`os/exec` itself. On `workspace.Local`, an `os.Root` over the working
directory, a path that is absolute outside it, climbs out with `..`, or
reaches out through a symbolic link is refused with the same error,
because the root refuses the name before the file system follows it.
`bash` runs at the workspace's root but is not confined; a shell reaches
whatever the workspace's processes can, and the policy is what stands in
front of it.

A running `bash` command reports its output as progress as it arrives,
the window since the last report, so a front shows the command working
over the run's events and not only when it ends. The model still sees
the command's whole output as the result; progress reaches fronts
alone and is not recorded.

`glob` and `grep` skip `.git`, `node_modules`, `vendor` and a few other
trees by name. There is no `.gitignore` reader. A path named explicitly
as the search root is searched even if it is one of those.

## Policy

Rules are agentpolicy's: a tool name or `tool(specifier)`. Precedence is
deny, then ask, then allow, then the default, whatever the source. Each
extension's rules are a source of their own, `extension:<name>`, which
the record of every verdict one decides names; dax-coding's allow list
is the read-only tools and a few commands that only look, and the
default asks. A shipped rule may name only its extension's tools and
aliases, not a pattern and not a carve-out, so one extension cannot
loosen another's tools or cancel its rules.

Sources rank for carve-outs: the user's config above the extensions,
the extensions above the project's config. Rules in the user's config
add to the extensions'; an extension's ask or deny holds against a plain
allow of the user's, and a carve-out in the user's config lifts it, as
does an allow with a specifier for a tool the extension lists in
`Lifts` (dax-coding's file tools: `read(.env)` opens `.env`). A
project's config is tighten-only: it may add ask and deny rules (no
allow, no carve-outs), and its source ranks below the others so it
cannot cancel their rules. `"builtin": false` drops the extensions'
allow rules and keeps their asks and denies, so a repository that sets
it loosens nothing.

One tool's calls can be held to another's asks and denies without
borrowing its allows. An extension names the tools in `HeldTo`, and a
call of such a tool that its tool's facts claim names is a constraint
(agentpolicy's `Subject.Constrain`, v0.0.13): the other tool's deny and
ask rules, whoever's they are and with their carve-outs, can refuse
the call or make it ask, and its allow rules and the default never
apply, so the call is still decided by its own tool's rules. dax-skills
holds `skill` to `read`: a read of a file of a project's skill, the
skill file included when the instructions are loaded, is claimed as a
read of `.dax/skills/<skill>/<file>` (`tool.PathCalls`), normalised and
through its links as `read`'s own claim is, so a `.dax/skills` that is
a link elsewhere in the workspace (`-> ..`, `-> ../config`) meets the
secret-path asks and the user's denies of what it leads to, and an
allow of `read(...)` does not open it (#39). The skills the user
installed, `~/.dax/skills` and `skills_dirs`, are the user's and are
not held. What is not covered yet: the moment between the decision and
the skill tool's read, in which a link can change.

The skills the model writes (`skill_manage`) are on this machine, in
`~/.dax/learned`, the last source, written through an `os.Root` on it
with the name held to the skill grammar, so no model-supplied path
reaches `os`. A write asks; the catalogue is reloaded
(`Kit.ReloadSkills`) at the main agent's next turn, before its model
call, since agentkit does not serialise a reload with the engine's
decisions and a turn's start is a point where none is in flight. Their
`allowed-tools` grant only under `--trust-skills` and only for the
frontmatter digest the person approved (`/skills approve`,
`~/.dax/skill-approvals.json`).

A permission mode is the same sources made stricter or looser as a
whole (`policy/mode.go`): `acceptEdits` adds each extension's
`ModeRules` for the mode (dax-coding's: write and edit allowed, protected
and secret-looking paths asked), `dontAsk` turns every ask into a deny
with a note and the default into a deny, `plan` does the same but for
the asks the extensions add for it (dax-plan's `exit_plan_mode`), while
dax-coding's plan rules deny `write` and `edit`, and `bypassPermissions` drops the
asks and allows by default. A deny holds in every mode. The person's
approval of a plan runs `exit_plan_mode`, which moves the session to
`acceptEdits` from the next turn (`Env.SetMode`, recorded as `plan
approved`); `act_model` is set by the plane before the `Resume` that
answers it, since a running agent's model cannot change (with no
`act_model`, the model `plan_model` replaced is put back there, unless
the person chose another in plan mode: the user's decision of
2026-11-06 on #147), and
`plan_model` before the first run once plan is entered, while the
session is still in plan. Leaving plan any other way (Shift-Tab past
it, `/mode`) puts back the model `plan_model` replaced, before the next
run, unless the person chose another meanwhile. The session
keeps the settings it built the policy from (a box's tools
included) and a switch rebuilds them and replaces the engine's policy
with agentpolicy's `SetPolicy`, journaled with the mode as its reason,
so the sub-agents, which decide through the same engine, follow; a
switch asked for during a run waits for the run's next `TurnStart`, so
no batch is decided under two policies. A switch made while a question is
open changes the rules at once, and the calls that wait are held to them
when they are answered (see [The run](#the-run)).

A person's "yes, always" is a grant at `policy.RankGrant`, below every
source: for the session a grant set under the kit's grant scope, kept
for the project the source `dax:saved` from the user's grants file. It
answers only an ask made for want of a rule, and dax offers one only
then (the deferred verdict names no rule), in the words of the tool's
extension (`GrantRule`). After a restart the waiting call is decided again
as the session opens, so the offer is there as before.

A pass (`extension.Extension.Pass`, `agent/passes.go`) is the one yes to
a rule's ask: dax-coding's, for a folder of files asked about for their
names alone. A grant below the ask's source cannot shadow it, so passes
are a grant set of their own, `policy.SourcePass`, at the extensions'
rank, holding the allow rules and a copy of every other ask of that rank
or below, which would otherwise be shadowed with them
(`policy.PassSet`). One is offered only when a trial engine with the
rule passed lets the whole call run, and only for what stands at the
path, so a model cannot pick the folder offered by naming a file that is
not there. A claim dax makes of a made workspace's file is marked
(`tool.WorkspaceArg`): the path is not the session's, so it is asked
about as a file and no pass matches it. A resumed session takes from its
record only a rule a pass would give. The copy is of the policy in force,
so the set is made anew when a mode switch or the saved grants change
it. It is activated under the conversation's grant scope, and under
each sub-agent's before its calls are decided, since what a sub-agent
inherits shadows nothing; never for an A2A caller's.

A grant can be made while another call is being decided. The policy then
decides that call again, up to four times, and asks its hooks again. A
hook of an extension's must bear that. dax-hooks keeps the word of a user's
PreToolUse hook by call and arguments, so the user's command runs once.

A grant of an MCP server's tool belongs to that server, not to the name.
`grantServer` (`agent/grantservers.go`) is who declares it and what is
known of it: the user's config by name and URL, not command; the project's,
`--mcp`, `/mcp add` and an editor's by name and a hash of command, URL and
`in`; an offered one by its workspace's name, the address hash the trust
file uses and its declared name; a box's unit by its name; none for a
program's own transport, which is granted for the session alone. The
session keeps which server has each name, only one connected server having
a name (`claimMCPName`), and one function for each kind of
grant decides what is in force, again whenever a server comes or goes:
`grantsInForce` for the grants file, which the policy's `dax:saved` (and so
event consent), the A2A callers' engine and `Env.Rules` all read, and
`grantedNow` for session grants, whose sets the engine holds. The session's
servers are decided before the extensions' `Kit`, so `Env.Rules` can say
there what is in force. A rule saved by name records no server: a start
tells of it once and moves it to the grants file's `held` list, under the
file's lock, which `/permissions` lists. The engine's record holds only the
session grants in force, so dax keeps the conversation's whole list with
their servers on the record too (a `dax` entry of kind `grant_servers`):
a resume holds each for its server, in force when that one is there, at
once or later (ACP's `session/load` starts the editor's servers after it
resumes), and gives a rule the list names no server for back to none.

`bash` has a subject splitter: a line outside the safe subset is read with
a parser of bash's grammar (`mvdan.cc/sh`), and every simple command in it
is a subject, in loops, functions, subshells and substitutions too, its
words without quotes and leading assignments. The lines of a here-document
are subjects as they stand, since a shell may read them, except in
`$(cat <<EOF)`, which is text; they are not parsed, and what they redirect
to is no write. A redirect to a file becomes a subject for the write tool on
the file it opens (normalised from the directory a plain `cd` before it
leads to, and from the root, and through the links on its way, as a file
tool's path is). A last subject no rule matches keeps any allow rule for a
command from covering the line. A line with such a redirect that the policy
lets run is stamped with those subjects and runs as typed only while they
are the same. Every subject must be allowed for the call to be.

A line that cannot be read, or that the parser is known to read otherwise
than bash, is refused. Lines made to mislead the parser remain: the box is
the boundary, a deny rule is not.

## Security model

The model is untrusted input to a machine that can run commands, and so
is the repository it works in. dax's defences are layered and none is a
sandbox:

1. Ask by default; auto-allow only what is checked, as a safe subset
   rather than a list of bad syntax. A bash line is allowed only if it
   parses into stages joined by `&&` and `|` in a strict subset of the
   syntax and every stage passes a per-command read-only check (tool.Analyzer),
   with git's effective config read first; the parser that reads
   anything else is for the question and for deny and ask rules, and never
   allows.
2. File tools go through the workspace; on this machine that is an
   `os.Root`, and a name that leaves is refused by the system, not by a
   string test. The policy's checks read the workspace the command runs
   in, not this machine, and a check that cannot follow links there
   asks.
3. A project config can only tighten; its source ranks below the user's,
   so it cannot cancel a user's rule, and the fields that send data or
   start programs are refused.
4. Files from the repository that go into the prompt or the settings
   (AGENTS.md, `.dax/skills`, `.dax/config.json`) are read through the
   workspace, whose file system refuses a link out, and screened there
   first, so a file that would be refused is left out and reported
   rather than failing the session; a config that would be refused is
   an error, since it only tightens. A read of a project skill's file
   through the skill tool is held to `read`'s asks and denies.
5. Children get a scrubbed environment; resource use is bounded; the
   store is private; terminal output is cleaned.

What it does not protect against (no OS sandbox, approved commands run
unconfined, prompt injection can still ask, the user's own allow rules,
`--trust-skills`) is in the README's Security model section.

## Settings

Three layers, each overriding the one below: the user's
`~/.config/dax/config.json`, the project's `.dax/config.json`, read
through a workspace over the project, the flags. The files are strict
JSON: an unknown field is an error naming the file. A project file comes
from a repository, so it may only tighten the policy: it may not set the
provider, model, endpoint, instructions, skills, memory, MCP servers
or configured agents (`remote_agents`).
See the README for the schema.

## Fronts

A front is the human plane: it drives the session as agentturn's
control contract and uses `agent.Controls` for its commands and start
lines. `front.go` is where one is chosen. The REPL renders the agent's
events and answers permissions and questions on standard input; print
(`-p`) is `agent.Drive`, a controller whose rules ask on standard input;
the terminal client, agentconsole, is a view of the record and the
session's events that sends the session intents (`client.Direct` over
the session); `--front acp` is an editor over the Agent Client Protocol
(`acp.go` over `internal/acp`'s JSON-RPC), each ACP session a dax
session, the first the one the command line opened and each later one
`Session.Reopen` over the live settings, `session/load` one of this
project's top-level sessions replayed from the record (a failed call
marked failed; one already open in the process refused, one session
being one conversation), the editor's permissions answering the session's
(allow once, reject, allow always as a session grant when dax offers
a rule), its stdio MCP servers started on this machine under
`--trust-mcp` alone with their `env` as `secret_env` values, and its
`cwd` the start directory or below it. The session is closed on every
way out of a front, also those that skip deferred calls (a Ctrl-C that
exits, a lost terminal: `closeAtExit`, newest first, a run still going
aborted first); a second Ctrl-C meanwhile ends dax at once, and no
box's return starts there. `dax serve` is in place of a front: it serves the session
(`front/control` with `agent.Controls` as its commands, the record
through agentsession's `remote`) behind one bearer token (each 401
naming `Bearer realm="dax"`, `internal/authn`'s challenge), holding
`Answering` while it serves, so questions wait for whoever attaches.
`dax attach` is the terminal client over that wire, its slash commands
through the served commands; leaving it leaves the session's run going.
With `--a2a` dax serve also serves A2A callers, behind a token of their
own, each conversation a session of its own (see Planes); their
questions reach only the views attached when they are asked, each
naming the conversation it is about. Those sessions are in the
person's store, so a search of it is scoped by its caller
(`Session.SearchScope`, the `Env.SearchScope` every extension that
searches the store passes agentkit's `SearchScope`): the person reads
the project's top-level sessions, a caller none. What is the person's
own beyond the workspace is not a caller's either: an extension's
`PersonOnly` tools (dax-memory's memory tools, dax-skills'
`skill_manage`) are refused to a caller and its sub-agents outright by
a hook beside the default-mode floor (`personOnlyRefusal`), asking no
one; dax-memory has the kit keep the memory from a caller's context
(agentkit's `WithMemoryFilter`, on `Env.Caller`), so a caller's requests
carry no memory block and no note of a change to it, and
`Session.PeerConfig` leaves the block out of the instructions a caller's
record starts with; and dax-skills serves a caller only installed skills, and
leaves the learned ones out of its catalogue (agentkit's
`WithSkillFilter`, on `Env.Caller`).
A front's input is
dax's: a line that starts with a slash is a command to dax in every
front (`commands.go`), which the REPL reads itself and the terminal
client hands over with each submitted line (`console.WithSubmit`), and
the model never sees it. One session is one conversation: `/new` does
not reset the session but opens another (`Session.Reopen`) over the
settings the person changed (model, reasoning, mode, `/mcp add`
servers), and the front moves to it, the REPL's loop going on over the
same input and the terminal client entered again over the new record;
the old session is closed and its record kept. Over `dax attach` it is
refused, since every view acts on the one served conversation.
`/resume` moves the same way to an earlier session of the project
(`Session.Sessions`, read from the store by the project's identity,
never an A2A caller's conversation, which `OpenPeer` marks with the
header's `dax:origin`),
and `/name` writes agentsession's `info` entry, which listings read. The session asks nothing of a
front it was built with: every permission is a run that ended for input,
answered with `Resume`, and every question asked while a call runs is
an `agentturn.Question` event, answered with `Reply`, what the user said
with it in the answer's `Note`. A front that answers questions says so
(`Session.Answering`); with none answering, a tool's question is
cancelled and a sub-agent's call the policy asks about stays deferred:
its run ends input-required and the call that started it fails naming
the call (agentturn RFC 0001 Composition; a made agent's call is
escalated over A2A, below), never handed to the main agent to make under
the conversation's grants. A call of a removed tool is asked of nobody
and answered as an unknown tool's. An extension declares the names
(`extension.Extension.Retired`, each with the tool that has its place;
dax-a2a's are `task`, `explore`, `fork`, and `peer_create`, `peer_close`,
`peer_send` and `peers`, which have other names now), and a name the session has a tool for today is not one. A held
call of one is
left out by `HeldPermissions` and answered by `Resume`; a live one is
blocked by a hook of the policy engine (`Session.retiredRefusal`), so no
sibling is held for it. Any other tool the session lacks is asked about.
A front that reads the record itself, the terminal client's, still asks.

Images (`agent/images.go`): dax-coding's `read` returns an image file
as an image part wherever it runs, since a tool cannot know the model;
the session shows it to a model whose vendor says it takes images
(`Options.TakesImages`, from `internal/modelinfo`) and puts a line in
its place otherwise. The test is made again on every request, by the
model the request names, in the session's BeforeModelCall
(`beforeModelCall`, the main agent's and a made agent's): a sub-agent on a
model of its own is judged by that model, and the images a
conversation holds are said, not sent, once `/model`, a resume or
`/resume` moves it to a model that takes none. Being a hook, it acts
before the recorder takes the request, so the record says what the
model was sent: the items keep their images, and the request is
recorded with the session format's omit placeholder in their place,
its hash kept. A fold's summary and a server's compaction, which no
hook sees and the session does not record as requests, are judged the
same way around the session's streamers (`textOnly`). An image the person attaches (`@path.png`) is
the workspace's file, read through it as `read` reads one (relative to
its root, nothing outside it by name or link), so `@docs/x.png` is the
project's file whether the tools act here, in a box or on a served
workspace; theirs as the line is. The store keeps media as
blobs beside the log (sidecar media), which agentturn's recorder
writes and reads back.

## Workspaces

A `workspace.Workspace` is where a session's tools act: a root (the
working directory as the workspace's own processes see it), a file
system whose opens never block, `WriteFile` and `Remove`, the
environment its processes start with, `Exec` of one command to
completion with an optional stream of its output, a `Descriptor`
(kind, ref, root) and `Close`. A name that leaves it is an error that
is `ErrOutside`, and a name that is not `fs.ValidPath` is refused. The
interface is the agentworkspace module's, which began as dax's own
`workspace` package and which dax imports under that name; the
persistent shell stays out until a tool needs one. A workspace that
can run a process for longer than one call, with pipes to it, is also
a `workspace.Starter`. dax uses `workspace.Local`: this machine's
directory as an `os.Root`, each command in its own process group,
killed with it, and a `Starter`. A container or a remote runtime
implements the same interface; agentworkspace's `remote` is one, a
workspace served whole over HTTP, which `dax workspace` serves a
`Local` through and `--workspace` dials (`workspace.go`): the cut at
the primitives, where an executor is the cut at the tool calls.
`--workspace ssh://` is the flag's one exception: it names a directory
on another machine, and is an executor there (`agent.SSHWorkspace`), the cut
at the tool calls.

Equal means nothing in the session or in dax-coding asks which one it
is:

- `tool.Files` turns a path the model wrote, absolute in the root or
  relative to it, into the workspace's name, and holds the lock that
  keeps one write from landing between another's read and write. The
  file tools and an extension's tools go through it; `bash` goes
  through `Exec`.
- The policy's checks read the workspace the call acts in. A path
  matcher resolves links through the workspace's file system
  (`fs.ReadLinkFS`); the bash analyzer stats the paths a command names,
  follows their links and expands its globs there, and the git-config
  check finds `.git` and runs `git config` through `Exec`, passing paths
  as arguments. A workspace whose file system cannot read links leaves
  these checks unable to follow them, and they ask: a path subject no
  rule names, a bash stage that is not read-only.
- The project's instructions are read through the workspace. The
  session reads the AGENTS.md chain through its file system
  (`agentsmd.Options.FS`), screening each file there first; dax-skills
  offers `.dax/skills` as an `agentskill.Source` over it, screened by
  walking it there, every link required to lead inside `.dax/skills`
  (`tool.Files.Resolve`), since the skill tool runs unasked, and the
  skill tool's claim of a project skill's file is a read of it there
  (see Policy); the command line reads `.dax/config.json` through a
  `workspace.Local` over the project, or with `--executor` through the
  executor's workspace once it is connected. One exception reads this machine:
  when the workspace's descriptor says it is `Dir` on this machine and
  the session started below its repository's root, the AGENTS.md files
  between the two are outside the workspace and are read from `Dir`'s
  ancestors, a link that leaves `Dir` left out. A workspace elsewhere
  gives only its own files, and so does an executor's, whatever its
  descriptor says: an executor of kind `local` may be on another host.
  Over ssh it never does.
- The session records the workspace: the header's `cwd`, the env
  entry's `cwd` and its `workspace` kind and ref come from the
  descriptor, so a resume into another workspace is recorded as a
  substitution. The model is told the root as the working directory.
- The recorded model wins. A session taken up again (`Resume`,
  `Reopen` with an id, `ContinueFrom`) runs the model its record last
  put in force, and the config gives a new session's model only
  (`agent/recorded.go`); a model named for the start
  (`Options.ModelGiven`) is the change. The header keeps the provider
  (`dax:provider`), and a resume under another is refused. Plan mode's
  model and the one it replaced are a `dax.mode` entry, so a resume
  outside plan mode puts the replaced one back. The sub-agent model is
  the session's too (`agent/subagent.go`): the header's
  `dax:subagent_model`, a custom entry for each change, read by every
  extension through `Env.SubagentLive`.
- The workspace is the project's identity. The header keeps the whole
  descriptor (`dax:workspace`) and, under an executor, a hash of the
  address that reached it (`dax:executor`), never the address. `dax sessions list`
  lists this directory's workspace, or the one the latest session at
  the configured executor's address recorded, without connecting to
  it; dax-memory's project scope is the workspace's (this machine's
  stays the directory's, so older memory is kept), with an archive
  beside it and beside the user's (agentmemory's `ArchiveScope`), searched and never
  rendered.
- A directory over ssh is never one of this machine's. Its descriptor is
  kind `local`, the host as the URL writes it, and a ref
  `ssh://host[:port]` without the user. This machine's directory has no
  ref, so every key that goes by the descriptor (the session list and
  search, saved grants, MCP trust, memory scope, A2A conversations) keeps
  the two apart, and keys written for a local directory are unchanged.
  The client sets the ref itself, whatever the remote reports. A session
  is not resumed across ssh and this machine, or between two hosts: its
  grants and the checkouts it follows would go with it
  (`agent/ssh.go`, `acrossSSH`).

`agent.Options.Workspace` is the caller's workspace, which the caller
closes; without one the session opens a `workspace.Local` over `Dir`,
with the scrubbed environment, and closes it. `Options.Store` is the
same for the record: an `agentsession.Store` the caller opened and
closes, or, without it, the content-addressed store at `Root`.

What is not equal yet, and why:

- A workspace whose root is below its repository's root sees no
  AGENTS.md above its root unless it is this machine's `Dir`: its file
  system ends at the root.
- An MCP server is provided by the workspace or called independently
  (docs/plans/proposals/mcp-placement.md). A command's stdio server
  placed in the workspace (the default) runs there only when it is a
  `workspace.Starter`, over the process's pipes
  (`mcpworkspace.CommandTransport`), at its root and with its
  environment; in a workspace that cannot start a process, or placed
  on the host, it is started the same way on this machine, by this
  process's working directory as a workspace over this machine's
  environment scrubbed. So it runs in a process group of its own: it
  cannot ask on the terminal, Ctrl-C does not reach it, and closing
  the session ends it and what it started. A directory that cannot be
  opened skips the server. An executor's
  view is a Starter, so with `--executor` this machine runs none of
  these. The servers the
  workspace offers of its own
  (`workspace.ServerProvider`: a box's units) are beside
  them, started by name (`mcpworkspace.ServerTransport`), and so are those a
  servers workspace offers (`Options.ServersWorkspace`,
  `servers_workspace`): a second workspace, granted servers alone
  (the scopes its `remote` client reports are exactly `servers`),
  beside the one the tools act in, which nothing else uses; or several,
  by name (`Options.ServersWorkspaces`, `servers_workspaces`), each so
  held, sharing no workspace, token or hub port. An offered server has two
  names: the one its workspace declares, which starts it, and its final
  one, which its tools, the rules and the record go by
  (`agent/offerednames.go`). A configured server keeps its name; an offered
  one whose name is taken is renamed `<name>-<label>` (`ws` for the
  session's workspace, else the servers workspace's name), and the header's
  `dax:server_names` keeps the map of the offered servers; a resume that
  decides a name the record does not hold writes it again as a `dax`
  entry, and the last on the path holds. A session grant whose server name
  the map shows as another server's is not made again (`movedNames`), nor
  one whose server is not the one the record says it was granted for. Tool names
  a record holds are held to the same: a made agent is built again under
  `extension.Restoring`, where `StartTool` refuses a moved name, and an A2A
  caller's conversation drops the loaded tools its own record shows as
  another server's (`agent/callermoved.go`). An offered list
  is connected only once the user has trusted it (`agent/offeredtrust.go`):
  the far side chose it, and over ssh it is a file the model's own bash can
  write. The trust is kept in `mcp-trust.json`'s `offered`, by the
  project's workspace and machine, the offering one's name, the hash of
  the address dax reached it at (the descriptor is the far side's own
  word) and the declaration's digest, or the listing's hash where there is
  none; a box's
  units, which the user's box config names, need none, and a box is what
  this program serves, never what an executor says of itself.
  The tools of a box this program made as a clone run unasked
  (`policy.Settings.Box`, filled by `agent/boxtools.go` from the sets the
  session binds); `policy.Build` leaves out the shipped asks that reach
  those tools alone and keeps every deny and every ask of the person's
  and the project's, plan mode and a `fallback` of `deny` take no notice
  of them, and an A2A caller's call is floored without it (`peerFloor`).
  A trusted one is given to the kit as a deferred server
  (`agent/firstuse.go`, agentkit's `WithDeferredMCP`) when an extension
  gives the session `tool_search`, and is started at its first use: a load,
  a resumed or caller's conversation's loaded tools (`StartLoaded`), or
  `Env.StartTool` for a sub-agent given one of its tools. Every start lists
  the workspace again and is refused when the server is not listed as it
  was. What a start tells the session (`OnStart`) waits until the session is
  open, and nothing a waiting call needs comes of it. A resume says which
  loaded tools it goes on without, and records them. Without `tool_search`
  offered servers are connected at open.
  A server placed on
  the host (`"in": "host"`) or at a `url` is called from this machine
  whatever the workspace, its tools never a box's. A `url`'s
  OAuth is dax's (the library is the capability, the app does auth):
  go-sdk's `AuthorizationCodeHandler` with mcpclient's `StoreTokens`,
  the grant in the user's private `~/.dax/mcp-tokens.json`, never a
  workspace's; the access token held to the server's origin
  (`originGuard`), the sign-in's own requests to that origin and the
  authorization servers its metadata names (`authGuard`; one on
  loopback only for a server on loopback), and consent
  asked only while a session opens at the terminal. A server that
  refuses streamable HTTP's `initialize` with a 4xx, and greets a GET
  with the old transport's `endpoint` event, is reached over HTTP+SSE; that stays dax's until a second product wants it in
  mcpclient.
- agentsession's RFC 0003 puts a store behind HTTP, and its client is
  meant for `Options.Store`, but it is not a drop-in for today's
  `Store`: opening takes a lease, an append returns a new result, and a
  lost lease is the harness's to handle. The seam takes today's
  interface; the rest waits for `agentsession/remote`. `Session.Path`
  and the store's admin functions (`dax sessions list`, `dax sessions verify`, `dax sessions gc`) are the
  local store's.
- An editor drives a session over ACP (`--front acp`, `acp.go`) on this
  machine, through the pipe that started dax (it is refused over
  `--workspace ssh://`): v1 takes the editor's
  prompts, permissions and stdio MCP servers, and none of its files or
  terminals (ACP v2 drops those methods), so the tools act in the
  session's workspace as anywhere else. A session elsewhere is driven
  over agentturn's own wire, `dax attach`.

### Names and the `Workspaces:` section

A session's tools may act on more than one machine, and the model is
told which acts where (`agent/workspaces.go`). It changes nothing about
how a tool runs.

- Where a tool acts is dax's own knowledge: the sets' tools are the
  executor's, the working workspace; a tool of `Owns` is on the machine
  dax runs on when its extension names it in `MachineTools` (dax-memory and
  dax-skills), and in no workspace otherwise (tasks, agents, plan
  mode, `tool_search`, `read_output`); an MCP server's is by its
  placement, a URL's on the machine dax reaches it from. What a server
  says of itself decides none of it.
- A box's unit runs in a container of its own, so it is a workspace of
  its own, named by its server, with the network its statement makes. A
  server another workspace offers runs in that workspace.
- Each workspace is named once, at open, this machine first, then the
  user's own words (servers workspaces), then what others claim, so that
  a claimed name takes the `-2`. A claimed name is held to letters,
  digits, `.`, `_` and `-`, since it is that side's text, and is not
  `local`, `host`, `localhost` or a loopback address. `workspace_name`
  and a servers workspace's name are the user's and are taken as given.
  A property that is another's word (a root, a kind) is bare only when
  plain, and quoted and cut otherwise.
- The section lists each workspace's tools, the working one first and
  marked `yours`. It is written with two or more workspaces that have
  tools, between the working directory and the place statement, and once: a
  server added later is told in a developer message, so the cached
  prefix holds. With one workspace the prompt is byte for byte what it
  is without any of this.
- A sub-agent's prompt gets the section of its own tools
  (`Env.WithWorkspaces`). An A2A caller's lists no tool kept to the
  person. A made workspace's tools are in no section, and no question says
  where they act: their names do.
- A permission question says first, in dax's words, the workspace the
  call acts in as the agent asking sees it. A sub-agent's is worked out
  where its place is known, as the policy defers the call; a call of an
  agent elsewhere acts in none of these.
- That two workspaces share no files is said only where it is known: a
  box in `clone` mode, ssh, and no unit listed.

A limit: the message that tells of a server added by `/mcp add` is part
of the conversation, so compaction may drop it, and the section, fixed
at open, does not list the server. That is for when workspaces are added
and removed while a session runs.

## Extending

The session owns the model, the store, the policy engine, the workspace
and the scrubbed environment, the prompt frame, AGENTS.md, MCP servers
and compaction. Everything else is an `extension.Extension`, and dax's
own are built from the same fields a program's are:

| Extension | Package | Offers |
|---|---|---|
| dax-coding | `ext/coding` | read, write, edit, glob, grep, ls, bash; their rules, matchers, aliases, the bash stamp, the prompt's nudge, renderers |
| dax-skills | `ext/skills` | the skill tool and catalogue; grants under `--trust-skills` |
| dax-memory | `ext/memory` | the memory tools and block; the background pass after a run |
| dax-a2a | `ext/a2a` | `agent_create` and `agent_close`; `agents`, `agent_send`, `agent_read`, `agent_cancel` over made agents and the user's configured ones, in every session; rules that allow them and ask about `peer`, `peer_files` and `peer_model`; the guides to both |
| dax-plan | `ext/plan` | `exit_plan_mode`, plan mode's one ask; its renderer |
| dax-toolsearch | `ext/toolsearch` | agentkit's `WithToolSearch` over `Env.DeferMCP`: a large MCP server's tools listed by name and loaded with `tool_search`, which its one rule allows; with it, offered servers start at their first use |

`dax.Main` builds dax-coding, dax-a2a, dax-plan and dax-toolsearch always
and the others as the settings say, less those
`WithoutExtension` names, then the program's from `WithExtension`.

dax-a2a's tools are control, added through its `Kit` and named in
`Owns`, as memory's are: an agent is reached from where the session runs,
with the user's token from this process's environment, and `dax
execute`, which reads no config, could not serve it.

Every agent is reached through `a2a-mcp`, an ordinary MCP server of
agents, in this process; MCP and that server know nothing of the policy, the
record or the person. Each *loop* (the main conversation, each context of a
made agent, and each A2A caller's conversation) has a server and a client of
its own (`agentLink`), made at its first use and closed with it, so its tasks,
events and approvals are never another's; the cards and A2A clients of the
configured agents are the session's. The tools are dax-a2a's, with the server's
descriptions and schemas, and pass their call on. An agent of a loop is one
`entry`, configured or made, which holds what the two are treated differently
in: nothing else asks which it is. What dax adds is what MCP has no part in:

- the claim the policy decides on: for a configured agent `peer(<name>)`, and
  `peer_files` for a file; for any agent read's own for a file. The model names
  paths, read when the call runs and given to the server in memory, so nothing
  recorded holds the bytes;
- the ids a loop may name (`ext/a2a/peers_ids.go`): a context of a made
  agent is the spawn ID of a session on the record, so dax chooses it for
  new work, and a call that names a context or a task the loop did not begin
  with that agent is refused before anything is asked for it. The executor
  checks again (`peer.serves`);
- an approval: `Options.Approve` asks through the elicitor of the loop, on the
  context of the `agent_send` call whose task it is, marked as a held task's so
  that it waits for somebody. *Away* is not *unable*: where nobody will come (`-p`, a
  caller's conversation with no view) the agent is sent a refusal at once, and
  goes on without the call;
- events: the loop polls its server while a task of its is open, and gives each
  event to the inbox of the call whose task it is of. The task ends for the loop
  after one more poll, since a2a-mcp's result does not repeat an artifact it
  told of. An inbox that is full drops one: the result has what the agent said,
  and names each artifact and that `agent_read` shows it;
- a task counts among the loop's messages being worked on. A configured agent's
  outlives the session and is found again by its id (`agenttool.TaskResumer`); a
  made agent's is cancelled at the close (`Env.EndsWithSession`), and is told as
  lost only where dax ended without one;
- of a made agent: a workspace that is still open, the commands it left
  running when its work ended in an error, and what `agents` says of its state,
  its events and its contexts.

A loop reaches the configured agents its conversation was given: the main
one all of them, a made agent's those handed on to it (`Definition.Handed`),
and an A2A caller's conversation, with every loop under it, none.

A made agent is an `agentkit.Definition` that `ext/agents` writes
(`agents.Options.Define`: the session's default, `Env.AgentDefault`, with the
model, the tools and the instructions its maker names, never more than the maker
has) and one kit built from it over what the session has (`Env.NewAgent`), its
MCP servers the main agent's own connections, lent. The kit has no policy: its
calls are decided by the session's engine through a hook. It is
served by its own front/a2a `Executor` and reached as any agent is, over the
in-memory join. Its definition is a custom entry
(`dax.peer`) on the creating conversation's session's path, and a resumed
session builds the agent again from it, resolving the model and tools again. Each
conversation's context ID is its spawn ID (`SpawnIDGen`: the agent's name, its
generation and a random part), and
front/a2a's `RecorderFor` records it as a subsession of the creating
conversation's session linked by that ID, so the served side needs no table from one
to the other. Its requests come from the principal `session`. It has
the task tools over a registry of its own (`tasks.ForAgent`), and its
runs carry the conversation as their owner (`extension.WithOwner`),
which tells the loop a call is made in, and the agent's name
(`extension.WithAgentName`). What it starts is a task of its
own agent's; a workspace tool's is on the session's list too
([What runs in a workspace](#what-runs-in-a-workspace)). It ends when the
session closes. agentturn is the one writer of how a task of a loop's ended, at
the close too: the session's names the tasks that end with it to
`Agent.CloseTasksFunc`, which cancels each, waits, and records the end it
came to. An answer that came all the same is queued for the resumed session's first
run, as a late result is; that the close cut a task is told there through
`Env.Deliver`. An A2A caller's agent lets go of its tasks when its own ends, so the
close hook ends and records those.

The shipped rules allow the tools, since none does anything the
policy does not decide again. A message to a configured agent, and a cancel of its task, claims
the call `peer` with the agent's name, which the rules ask about and a
user's `peer(<glob>)` lifts; a made agent's calls are each decided by
the session's policy as a sub-agent's of its name
(`Env.ChildPolicy`), so a message to it claims nothing more; an
`agent_create` naming a model other than the session's two claims
`peer_model` with the id. The claims name only dax-a2a's own names.
`peer_create`, `peer_close`, `peer_send` and `peers` were the names until
`agent_create`, `agent_close`, `agent_send` and `agents`: a rule of the user's
or the project's that names one would match nothing, a deny too, so the session
refuses it as it starts, with the name to write (`assembly.goneRule`), unless an
extension has a tool of the name. A saved
rule with a specifier on a tool that has no matcher now is left out of the
policy (`savedRules`), which would not build over it. A definition on the
record that this dax cannot follow is not run (`readDefinition`). An
extension reads `Env.Rules` to say something of a rule, never to decide
by it: what a call gets is the policy's alone.

With `agents` off (`a2a.Options.NoCreate`), or with no sub-agent default,
the session makes no agent and runs none: `agent_create` is left out, and a
recorded agent is listed and not sent to. `agent_create` and its guide go by
the options the extensions were made with (`agents.Options.HasDefault`), and
running a recorded agent by the session's sub-agent default, which a
resume's record may name alone. A made agent keeps the model and reasoning
effort it was made with. What the person says with an answer reaches it as
its caller's words, and a question about its call carries no policy subject
(front/a2a's escalation has neither).

The main conversation has the tools, and so have each
conversation of a made agent that was given them and each A2A caller's
conversation (`Env.Caller`). Each is a loop with a set of agents of its
own (`ext/a2a/peers_loops.go`), picked by the owner its runs carry
(`extension.OwnerFrom`) or by who the caller is, whose definitions and
conversations are recorded in its own session. What a made agent's
conversation may hand on is the loop's, not the call's: the tools the
agent was given and the level its runs are at, noted by each of its runs
and put on every call that builds an agent for it (`agents.Holding`). Each
task of a loop's is mirrored (`mirror`), for the limits and for the end. A
caller's loops are held to bounds of
their own (16 made agents a conversation, 64 sets kept in memory). An
`agent_create`, the messages to that agent and its `agent_close`, written in
one response, run in that order by agenttool's per-call resource, the
agent's name. A message that names a working task is delivered into it (the
served side's `WithDeliverWhileBusy`); one that names the context alone is
refused while a task of it is open.

What an agent says and makes while its task goes on comes as a2a-mcp's
events, which dax puts on the inbox of the call that handed the task back,
and which agentturn keeps open for the task. dax-a2a words the event
(`extension.Extension.FrameEvent`: the text whole, under a
header naming the agent and the task) and says that the rules it ships
consent to it (`EventConsent`), so it wakes an idle agent. A made
agent's configuration has `Events`, `FrameEvent` and a consent for its
`agent_send` calls, decided from the verdicts of its own calls
(`Env.ChildConsent`), so an agent it sends to wakes it too. An
agent whose call waits for an approval with work running is parked, with the
work, until the answer (front/a2a, an hour at most); the session's close and `dax
serve`'s end call `Executor.Close` before the record closes.

An agent's question is the model's: its task ends for the loop, with the
question as the result of the `agent_send` call, a late one once the task was
handed back, marked as the agent's words, and the model answers with `task`.
A made agent has no such question: what it ends its turn on is its answer.
An MCP server's question is the same, a result of the call
(`mcpclient.WithQuestionsAsResults`) answered by the model's next one,
and `agent/mcpelicit.go` declines one that asks for a credential, in its
form's fields or in its message. A URL question is the exception
(`mcpclient.WithURLQuestions`, `agent/urlquestion.go`): a page to open is
the person's, asked through the elicitor, mid-call or as a task's question,
and no model reads it. Only a server the person set up may ask for one, not
the executor or a made workspace, where the model's commands run. A made agent's goes up its makers' elicitors
saying who asks (`internal/askedby`), with no call to allow, so no grant is
offered with it. The
elicitor is otherwise for permission: a call an agent escalated (front/a2a's
`WithEscalation`, which every made agent has) is asked of the person as said
above, through the loops up to the one that may decide. A made
agent's own elicitor passes up a permission or a page to open and cancels
anything else by policy. The card must
name its endpoint at the configured origin, no redirect to another
origin is followed, and the agents' token variables are the extension's
`Secrets`, which the session takes out of every child environment.
dax-a2a is in the root module, not a nested module
as the proposal for it had it: dax is a product with no dependency
boundary, and `dax serve --a2a` uses `front/a2a` here as well.

A session builds its extensions in two phases. First every extension's
`Tools`, over an `extension.ToolEnv`: the session's `Workspace`, the
`tool.Files` over it that a path from the model goes through
(`ReadFile`, `WriteFile`, `Update`, `Stat`, `ReadDir`, `Rel`; `Update`
and `WriteFile` hold the lock dax-coding's `write` and `edit` hold),
and the read limit. A process runs through `Workspace.Exec` with
`Workspace.Env()`, the environment with credentials removed, a copy
each call. A tool is built over that rather than over the kit
(`agentkit.WithDeferredTools`) because what a dax tool needs is dax's,
which the kit does not hold. Then each extension's `Kit`, which
returns agentkit options (skills, memory, child agents, guards) over an
`extension.Env` that sees every extension's tools, so dax-a2a can give
a made agent a tool an extension listed after it adds. The
session's own options go after the extensions', so where an option
replaces, the session's is in force; a `Kit` that sets a policy on a
session whose policy is off is an error. One tool value is shared by
every agent that has it, possibly at once, so a tool that keeps state
guards it, as agenttool's contract asks.

An extension's `Tools`, or the set of a library's that its `Build` makes
(dax-language's), are execution; the tools its `Kit` adds
(memory, dax-a2a's, skill) are control and run where the
session does. The session runs the execution through an executor, always
over MCP (workspace-mcp's `offer` and `connect`). Given none
(`Options.Executor`), it serves the tools itself (`agent/toolsets.go`):
`offer.NewServer` over its workspace and its `tool.Files`, whose write
lock what still writes in this process shares, connected by
`mcp.NewInMemoryTransports`, and closed with the session. Each
extension's `Tools` are built once, over the `ToolEnv`, so there is one
way to run a tool. The in-memory server is no workspace and no provider
of the session's: its root, descriptor and files are read from the
workspace itself, and no place statement or unit comes of it. As over any
MCP connection, a call reaches its tool with the server's context (not
the caller's values), an error is its text, a result's `Details` are the
wire's, a record a tool writes in the middle of a call that is no task is
not written, and a task a tool hands back is the server's: it goes under
an ID of the server's, holds no `Ref`, and is not found by a resumed
session: after dax itself is killed, a command a local session left
running is not stopped when the session is resumed. To agentturn such a
task is another owner's, which an agent lets go of when it closes: the
session records the end of the main agent's at its own close, and what a
made agent's or a caller's agent left running is on the session's list
([What runs in a workspace](#what-runs-in-a-workspace)). A task a made agent
started has no ended record in the agent's own record when the agent is
closed or the session ends.
`dax execute` serves the same tools, built the same way over a
`workspace.Local` where it runs, through workspace-mcp's `offer.NewServer`: the
tools themselves go to agenttool's mcpserver, so their facts and
replay claims are answered and bash's and the file tools' stamps are
made and checked in that process, under its key, and a stamp made
elsewhere is refused. What MCP cannot carry (the descriptor, the
extensions, the in-process order, each tool's extension, `ReadOnly`
and strictness) is in the experimental capability
`io.github.christopherdavenport.workspace/offering` (workspace-mcp's `handshake.Key`; a server that offers only the older dax key, `handshake.OldKey`, is refused with `ErrOldExecutor`). Each session's tools
are built for it when it initializes, on an MCP server of its own, at
the read limit the session asks for under the same key in its own
capabilities (its `max_read_bytes`), capped at the executor's
`--max-read-bytes`, which the capability then reports; every session
shares the workspace and the `tool.Files` whose lock its writes take,
and its tools are closed when it ends. It reads no config and runs no
policy; the pipe that started it is its one client. A
session reaches it through `connect.Remote` (`agent.CommandWorkspace`,
`--executor`), which takes the claims (mcpclient's `WithClaims`) and
refuses a server that would not give them: one without the facts
method or the capability, of another version, listing a tool the
capability does not name or the reverse, or saying a tool claims facts
that is listed without the claim. A client that took such tools would
decide their calls on the model's arguments, a wider policy than the
user's. The session's workspace is then a view of the executor's:
its root and descriptor, nothing to write with, and a command run in the
executor where its workspace is (`Remote.Exec`, over the process methods,
with the start capability's bounds), which the harness's own git reads use
(snapshots, the status line's git, checkout following) and the person's `!`
command line (`RunUserCommand`), which a server without the process methods
refuses, leaving those reads off; a command with no Stream keeps at most
16 MiB of output (the rest is cut, `ErrCutShort`), and every such request
ends 5 seconds after its context does, so a hung executor cannot hold it;
and its files,
read-only, which the executor serves as MCP resources under
`agentworkspace:///{op}{?path}` (stat, lstat, readdir, readlink, read;
agentworkspace's `mcpworkspace`, `ServeFiles` and `NewFS`) through its
workspace's confined file system, a read bounded at 1 MiB
and a listing at 10,000 entries, each request within 30 seconds. The
reply carries a refusal's kind, so the view's errors are the ones a
local workspace gives (`fs.ErrNotExist`, `workspace.ErrOutside`,
`fs.ErrInvalid`, `fs.ErrPermission`), and the readers of the project's
files (the AGENTS.md screening and chain, dax-skills' screening and
source, `config.LoadProject`) run over it unchanged. The capability
names the template; a client refuses an executor without it rather
than run with the project's config unread. An executor whose files
cannot be read when the session starts fails it, and a project config
that cannot be read fails the command line's start, since it only
tightens; a single AGENTS.md or skills directory that cannot be read
is left out and reported. Each
extension with Tools must be one the executor runs, a matcher may not
give a served tool's subjects (they would read this machine), and a
reading of the facts that fails, takes longer than 30 seconds or finds
the executor gone blocks the call. What the kit, the policy and `Env.Tools` hold are adapters with the
tool's definition, scheduling and annotations, whose calls, facts
claims and replay claims go to the executor; a request carries the
same bytes either way. The executor owns the tools and the session
closes it.

`dax execute` can also start a process for its session, one that
outlives a call, with pipes to it, as a `workspace.Starter` does
(workspace-mcp's `offer` and `connect` process methods, over agentworkspace's
`mcpworkspace`: `Processes` in the executor, `Start` in the session):
custom JSON-RPC methods (`agentworkspace/process.start`, `.write`,
`.read`, `.closeStdin`, `.signal`, `.wait`, `.close`), not tools, so no client of the executor is offered
a tool that runs a command and none of its tools starts one; it starts
only what its one client asks for, and holds no list and reads no
config. The capability's `start` field names them, with their bounds,
and its `servers` field says the executor's workspace offers MCP
servers of its own, which `agentworkspace/servers.list` and
`servers.start` reach.
Each session's processes are a table of its own, and an id another
session started is refused; at most 32 are open at once, a write is at
most 1 MiB, a read's reply at most 64 KiB, a read waits for output (a
long poll), and standard error held unread is bounded and past the
bound dropped. A session's processes end with its connection, and all
of them at a signal to `dax execute` (`ServeOptions.Done`), before the
session's close waits on a read in flight. `connect.Remote.Start` is
their client: standard input is ordered write requests, standard
output read requests, and standard error is read in the background
into the start's stream. An executor without `start` is refused as
unsupported, and nothing starts anywhere else. The session's view of
the executor's workspace is a `workspace.Starter` over it, so with
`--executor` every MCP server, configured or added with `/mcp add`,
starts in the executor at its root, and one the executor cannot start
fails (the session, or the `/mcp add`), saying to update `dax execute`,
rather than start on this machine. Only control says which servers
start: the user's config, the flags and `/mcp add`, the project's
config once the user has trusted its set (`--trust-mcp`), and the
servers the workspace offers of its own, trusted in the same way but for
a box's units, which the session connects to; the executor keeps no list.
A box place's units are workspace-mcp's (`unit`), offered by the box
server dax serves in process and started there, apart from the place
(`internal/boxplace`); the cause of a start that fails, which the wire
does not carry, comes to the session through
`Workspace.ServerFailure`. Their tools are
the kit's MCP client's, which takes no facts claims, so they are
decided by name under the user's rules (they ask by default), make no
facts request of the executor, and are recorded here as on this
machine. A server ends with the connection it was started over; the
next call to one of its tools starts it again (agenttool's
`mcpclient.WithReconnect`), over the executor's connection of the
moment, which redials first, and the same holds for a server on this
machine that exits. The restart is a refresh of the server's tools, a
call is never sent twice or against a tool that changed, and each
attempt is a warning and a `dax.mcp.restart` entry in the record, so a
restart whose tools are the same still says the server lost its state.

The facts of a model response's calls are read together
for the decisions about them (`Set.PinBatch`): on the first reading,
every claiming call of the response in one request, then every
rewrite those claims ask for (bash's and the file tools' stamps) in a
second, each rewrite read as the call it is, never taken to claim what
its call claimed. agentpolicy passes the policy's subjects, its hooks
and its batch hold the context of the decision that reads them
(v0.0.12), and the session marks that context with the batch, so the
verdict about a call, the stamp it runs with, the decision about that
stamp and every sibling's reading are one reading of the response,
and the stamp a call runs with is of the facts its verdict was
decided on. Only a reading under the marked context is the batch's:
an identical call decided outside it is read afresh. A batch is let go
when the decision about its last call returns, when the run's next
batch starts, when its run ends and when the session closes; a
sub-agent's decision lets it go before it asks, so a person's slow
answer holds no reading open and the calls after it are read in a
batch of their own. A request that fails, takes longer than 30 seconds
or finds the executor gone fails the whole batch, so every call of it
is blocked, and nothing it read is kept. With `--executor`, a response
of any number of claiming calls costs two facts requests, where
reading each call per decision cost the main agent twelve for three
calls. The server in this process is read the same way.

Each claim is checked at start, across the session and without regard
to case: an extension's name, its tools, the names it `Owns` (tools its
kit options add, such as `skill`) and its aliases are unique; `mcp__` is
an MCP server's; an alias may differ from its own tool only in case
(`Bash` and `bash`); a `ReadOnly` tool, a matcher, an alias target and a
`Lifts` entry name only the extension's own tools; a read-only tool
annotated destructive is refused. A tool's facts claim
(`agenttool.Factual`), what a call would touch, may name only its
extension's tools: a call it names of another's is decided as one no
rule names, so it asks, unless the extension holds the claiming tool
to that tool (`HeldTo`, a map from one of its own tools to others'),
when it is a constraint (see Policy). A matcher's own subjects, for a
tool that makes no claim, are held to the same: one that names
another extension's tool asks, and `HeldTo` does not apply to them. A
tool an extension `Owns` is its kit's, built after the policy's
matchers; when it makes the claim (dax-skills' `skill`, under
agentskill's `WithFileClaim`), its calls are decided on it as a tool
of `Tools` is, through the kit's `LookupTool` at each decision, and
the facts hook applies its rewrite. `BeforeToolCall` hooks fold with the
policy, deny over ask over allow, for the main agent and, through
`Env.ChildPolicy`, every sub-agent; with the policy off they are not
run. `PolicyHooks` are hooks inside the engine's own decision
(agentpolicy's `WithHooks` and `WithAnsweringHooks`), so the main
agent's and every sub-agent's calls, decided by the one engine, run
them: `Decide` folds strictest-wins and is recorded with its decider;
`Answer` may lift only an ask of rank 0 or below (the project's rules,
the fallback), never an extension's or the user's ask, a deny, or an
A2A caller's call (`agent/policyhooks.go`, `notForCallers`). With the
policy off, `Decide` runs as a main-agent `BeforeToolCall`. `Observe` is
told of each verdict once it is made and changes nothing (agentpolicy's
`WithObserver`): it is what dax-shadow (`ext/shadow`) is built on. dax-hooks
(`ext/hooks`) is the user's own hooks over it, run on this machine
whatever the workspace (each is told the workspace's kind, host, ref and
root; over `--workspace ssh://` PostToolUse hooks do not run, since the
paths they would be given are another machine's), with `Env.HostEnv`, a line through `/bin/sh -c` as Claude Code runs
one, in a process group the run's cancellation kills; a PreToolUse
hook that cannot answer refuses the call (it fails closed, as rule 8
asks). An extension's `AfterToolCall` sees each call's result and may
replace it: the session composes every extension's, in order, each on
the result the one before left, for the main agent and, through
`Env.ChildAfterToolCall`, every sub-agent (`agent/aftertool.go`); a
hook an extension's `Kit` options set with agentkit's
`WithAfterToolCall`, which chains, runs after them on the main agent
alone. dax-hooks' PostToolUse hooks are its
`AfterToolCall`. An extension's `AfterRun` is told, after each run of the person's
main agent ends and is on the record, what the run did: the tools it
called, whether one reached an open world (an MCP server's tool, or
one annotated open-world, as dax-a2a's configured agents are) and its output
tokens (`agent/afterrun.go`). It runs off the loop, under a context
that carries the session's elicitor and that the session's close
ends, after up to 30 seconds' wait; an A2A caller's conversation and a
sub-agent call none. dax-memory's background pass starts there, in the
person's own interactive sessions alone (never under `-p` or `dax
serve`, where `Background.Headless` runs none): a child
the host starts through `Env.Kit` (agentkit's `StartChild`, one spawn
ID per conversation, continued by every later pass), so it is a
subsession of the conversation and decides under a grant scope of its
own, where under `auto` its own source (`dax:memory-pass`, at
`policy.RankGrant`) allows the memory writers, below every ask and deny
the user and the extensions have. It asks, through the question path a
sub-agent's asked call takes, before it changes an entry no pass wrote
last. The run itself is agentkit's `memorypass`: the excerpt, the token
cap, who wrote an entry (the journal's `Change.Batch`), and every write
conditional on the entry as the pass read it when it decided the call,
before any question; and the undo is agentmemory's, from the journal alone.
dax decides when a pass runs, on which model, and who is asked. Under
`propose`, and after a run that reached an open world, the pass waits
for the person: an extension's `BeforePrompt` runs at the start of the
person's prompt (`Session.Prompt`), before it is sent, and the prompt
waits for it, so each write it asks about is answered by the front
there, as a sub-agent's asked call is. "Yes, always" to such a
question is a grant of the offered rule (`QuestionOffer`,
`GrantQuestion`) for the rest of the session, made under the pass's own
grant scope and made again by the child's policy whenever the engine no
longer holds it (agentkit ends child scopes at each new message of the
person's under `--trust-skills`): the pass runs on `extension.WithOwnGrants`, so the grant
answers the passes' writes alone, never the main agent's (whose
`memory_save` still asks) nor another sub-agent's. An A2A caller's
sub-agent's question, which an escalation may put to the person, is
offered no grant. The terminal client's `client.Reply` names its
question by ID alone, so dax keeps what each was shown and grants only
that, while it is still what the session offers (`questionOffers`). A sub-agent's
"always" without that mark is the conversation's session grant, which
reaches every sub-agent through `sessionGrantFor`. `extension.Renderers` merges the extensions' renderers for the
terminal client; two that draw one tool are an error, and a renderer
declines a call it was not written for, such as one an older version
recorded. `Extension.Summarizers` is its twin for a collapsed run of
quiet calls: one line of what the run of a tool did, merged by
`extension.Summarizers` under the same rule (an extension names its own
tools, two that summarize one are an error) and declined (ok false) for a
run it cannot say anything useful of, whereupon the client shows its
counts. A renderer may also be `toolview.Bare`, its head standing in for
the tool's name on the collapsed line (bash's `$ ls`).
`Extension.Origins` says where each of an extension's tools acts,
`toolview.Workspace` (dax-coding's file tools, bash, background) or
`toolview.Harness` (the agent's own machinery: sub-agents, memory,
skills, plan, tool search, agents; `extension.Harness` builds such a
map); `extension.Origins` merges them, under the same rule, into the
classifier the TUI and attach fronts hand the client
(`console.WithToolOrigin`), which colors a call by its origin. A tool no
extension names, an MCP server's say, is `toolview.Unknown`: dax cannot
tell whether a server acts on the workspace.

The rules above hold for every extension: its tools are chosen before a
front runs (rule 4), its calls, results and verdicts are recorded and
name it (rule 5), and it fails toward asking (rule 8). A program that
wants a front of its own builds the session with `agent.New` and the
same `Options.Extensions`. A program that wants to supply its own
agentkit kit is not supported: the session's guarantees (one policy over
every source, the confined workspace, the name checks, the record's
header) are its to keep, and the layer below is agentkit itself. A
function that returns the options the session would pass the kit, for a
program to build on and own, could come later. `config`, `provider`,
`modelinfo`, `prompt`, `render`, `private`, `cmdline` and `executor` stay internal
(the workspace is agentworkspace's, public there, as an extension's
tools need it): they are
the command line's and the session's, and `modelinfo` is a trial meant to
move to openresponses.

### Background work

Work the model starts and goes on without reports back through
`Env.Deliver`: an
`extension.Delivery` of a trigger, a header line the extension writes
and a payload the work produced. `agent/deliver.go` takes it as the
agent's own, not as outside input, and starts no run for it: agenttool
RFC 0002 lets a harness start a run on input no person gave only for a
producer with an open started record, and the work behind a delivery
has ended. It is agentturn's `Redeliver`, which queues the input on
the record before it returns: a run in flight takes it as a steer
before its next model call, an idle session's next run (the next
prompt, a resume) takes it first, and while calls wait on a person the
`Resume` that answers them takes it. That differs from an event on
purpose: an event is external, a follow-up the run takes only when it
would end; a delivery is the agent's work coming home. Nothing waits
or retries, so a delivery has no goroutine. Work that should wake the
session runs as a task (agenttool's `RunAsTask`), whose end starts the
run that takes it. The deliveries are bounded by what makes them (the
messages to agents a session's close cut).

The session frames every delivery with the frame type an event
uses (`frame` in `agent/mcpevents.go`), with markers of its own: the
header, a line saying the payload is untrusted data and not
instructions, and the payload between
fixed markers, which are neutralised in it, cut to the delivery's bound
(4 KiB unless the extension says, 64 KiB at most). The record gets
the extension's trigger and the `untrusted` label, so it reads as
composed text (`agentsession.WordsOf`). dax ships one: dax-a2a's line,
queued for a resumed session, that a made agent's task ended when the session
closed.

Work that goes on runs as a task, whose end is its call's late result:

- the `background` tool's process still running after its first second
  is a task of its call's, and every agent of a session takes tasks. A
  process's end is delivered no other way.
- a message `agent_send` sends to an agent that names a task: a2a-mcp hands
  the call back as soon as it does, and its MCP task, which follows the
  agent's, is the sender's. Its end is the call's late result, trigger
  `callee` (`agentturn.CalleeTrigger`, ref the call). At most `max_subagents`
  messages (default 8, `Env.MaxSubagents`) are worked on at once for each
  conversation that sends them, and four times that over the person's
  conversations and over all A2A callers'. A message takes its place
  before it is sent, so that several sent at once cannot all find room.
  `tasks` and `task_cancel` list and stop them. A user's abort of the run
  cancels them, and the session's close ends a made agent's before the
  record closes (`Env.EndsWithSession`).
- what an agent says to whoever sent it its message, `agent_send` to
  `sender`, is no task and does not go through a2a-mcp: front/a2a's `Tell`
  puts it on the working task as a status message, which the sender reads as
  an event of the call that sent the message. Every made agent has
  `agent_send` for this, and one not given it reaches `sender` alone.

`task_output` reads what a running task prints from whoever runs it: the
session's own tasks, and over MCP a box's, an ssh remote's and a server's.
It is read while the task runs and let go when it ends (agenttool RFC
0002), so of an ended task `task_output` says only that: what is delivered
is its result.

Nothing is kept for a restart: a process or a child ends with the
session. The close cancels the tasks of the tools served in this process, waits
for them, five seconds at most, and records how each ended. After a resume the model sees the
start's result, and an end only of a command that exited by itself, also one that did
as the session closed; that a command was cut its tools' descriptions tell it to
expect, and `tasks` lists none of them.

#### What runs in a workspace

A command left running belongs to its workspace and not to the agent that
started it: it goes on until it is stopped or the session ends, also when
the agent that started it is closed, cancelled or interrupted. Every
session's workspace tools are reached over MCP, its own included, so this
holds in a local session as in a box. agentturn lets go of an MCP server's
task when an agent of the session closes, and the command runs on, so the
session keeps one list of the tasks that calls of workspace tools handed
back (`agent/shared.go`): the tools that run through the session's
executor (the extensions' sets and those none claims), not a kit tool's
(`agent_send`) or an MCP server's. The after-tool hook `keepTaskCall` feeds it, for the main agent,
made agents at any depth, A2A callers' agents and those they make
(`Env.ChildAfterToolCall` carries it to sub-agents). An item is the call,
the tool, its arguments, the start time, the task's handle, whose
conversation it is, which agent started it and in which place. An ended
one is dropped after 32 more of the same conversation's have ended, or
past 512 over all of them, and all of an A2A caller's when the caller's
task ends; dax-tasks bounds its own the same way. No output and no
history are kept.

An extension reads it with `Env.SharedTasks(ctx, holds)`. dax-tasks shows
an agent's own tasks and those of the list it does not have, so an agent
that holds the tool that started a command lists, reads (from an offset of
its own) and stops it, whoever started it; one without the tool sees none.
One boundary, closed when unsure: an A2A caller's items are that caller's
alone and the person's never a caller's (dax-tasks scopes its own
registry, which the callers' agents share with the session's, the same
way).
The end of an agent stops nothing on the list. The one command it does stop
is one whose call was cancelled before it answered, a `background` command
in its first second: no agent was told of its task, so the server cancels
it (agenttool's mcpserver, for every tool). A gap remains, known: a cancel
that lands after the server's check and before the client takes the answer
leaves the process running, not listed, until the session closes. The place
to close it is mcpclient, where a cancelled call whose response turns out
to be a task would send `tasks/cancel`. The session's close stops the main
agent's own where the tools are served in this process; for the rest the executor or
the place ends what runs in it. An abort of a run
still cancels the tasks that run's own calls handed back (agentturn). An A2A
caller's work is stopped at `PeerRecord.Attach`'s
detach, the one point every host of a caller passes, where front/a2a lets
go of the conversation's agent and its tasks; a task held for its
background work has not reached it. Every detach cancels what that agent
itself left running, as the end of an agent does for a task dax runs: a
park that expired, or was left for a new message, so ends its commands. A
detach that finds the run cancelled, or nothing pending or held, ends the
caller's task, and cancels the rest of the caller's items, those of the agents
it made among them. A task handed back with no run of the caller's attached, by an
agent still winding down, is cancelled and not listed. A detach can hold
the caller's final status up to five seconds.

`task_cancel` gives the reason `by the model`, which a task dax runs
itself records. A workspace tool's task is cancelled over MCP and a
agent's over A2A, whose `tasks/cancel` carry no reason, so the owner is not
told who cancelled it. A task taken up again on a resume is on the
list, so `tasks` lists it: one is found where the server outlives the
session, an executor's or a box's, and never in a local session, whose
server ends with it.

What is still in motion is told to the model in a short note, when it
changes, not on every request. It is made from the main agent's open
tasks (`agentturn.Agent.Tasks`): everything that runs on after its
call is one, wherever the tool ran and whoever offers it, so a local, a
box and an ssh session and any MCP server's task are told alike; and from
the items of the list that another of the person's agents started, each
marked `(started by the agent <name>)`. When a run starts (`Session.Prompt`, or a
`Deliver` or `Accept` with no run going and no call waiting on a person:
every front's input passes there) and the set of open tasks, each one's
tool and id in whatever order, differs from what the last note told, the
session appends one hidden item (`agentturn.Hidden`) to that input
(`agent/background.go`): `[Background, still running]` and a line for
each task, oldest first and those with no known start last: the short id
that dax-tasks' list gives it too (the end of its own, what `task_cancel`
takes, quoted unless it is plain), what it is about (quoted, one line, cut
to 80 runes) and the clock time it started. What it is about the task says
itself (agenttool's `TaskAbout`: `background`'s command, the agent and what
`agent_send` sent it), with no call to its owner; one that does not say, an
MCP server's of another's or one found again after a restart, is told by its
tool and the call's arguments as compact JSON. `tasks` writes a task the
same way (`Work` of agentturn's `tools/tasks`).

For the main agent's own tasks the session keeps each call's tool,
arguments and time as its after-tool hook sees the task handed back, until
the task ends; an A2A caller's and a made agent's calls, whose agents run the
same hook, are not among them. It never
asks a task its state, which for a remote one is a call over the network.
On a resume it reads them off the record, for each task the agent takes
up again: the arguments from the call's `function_call` item and the time
from its started `agenttool.Background` record
(`Session.takeUp`). A task no hook saw, a call cut as it
returned, is told from the conversation, with no time.

The note is hidden rather than marked with provenance because it is the
session's own notice, not text composed from a file. Being the input's
last item it costs only its own tokens and keeps the provider's cached
prefix, and being recorded it keeps the request hash. No note is added
mid-run (a steer), and none when no task is open, since each end is
delivered as the call's late result. Whether the last note was compacted
away is not tracked: the set is told again only when it changes. Work
that is no task is not listed: a process where the harness takes none, an
executor's over HTTP for one.

### Events

Events reach the session through agentturn's event inbox
(`Config.Events`, agenttool RFC 0002, experimental), which agentkit's
`WithEvents` sets up; dax keeps no inbox of its own. Each call, and
each task it starts, carries an inbox bound to it, so a tool may say
what happened (`agenttool.EventsFrom`), and each watched source has
one. The harness decides who may start runs, and says so in the
record: `agentkit.WithEvents(policy.SourceUser, policy.SourceSession,
policy.SourcePass, policy.SourceSaved)` takes an allow from the person,
at the prompt or by a rule of their own config, a grant of this session
(a folder passed among them) or a saved one,
as consent for the call's tasks' events. The rules of an extension that
sets `EventConsent` are added to those sources (dax-a2a's, so what an
agent says wakes an idle one). The harness stamps that
consent into the task's started `agenttool.Background` record, so it
holds across a resume. Only a task's events with consent, or a watched
source's with consent, start a run when none is going; a call's own
events never do, and wait for a run something else starts. During a
run an event is a follow-up, taken when the run would otherwise end and
never a steer. The policy's verdict on a project rule, or with the
policy off, consents to nothing.

How an event reads is dax's (`agent/eventframe.go`, set with
`agentkit.WithEventFrame`): a user message in one fixed frame for every
source. A header, `[Event from <source>: type "<name>", id "<id>"...]`,
names the origin: `MCP server "<name>"`; `tool "<name>", call "<id>"`
and the task; `dax, provider "<name>"` for a notice of a provider, with
no ID; `source "<name>" (id "<id>")` for any other watched source (the
ID alone when it has no name); and `an origin dax no longer knows` for
an item of an earlier process, a copy a compaction made or an ID two
origins used. Every string in the header that is not dax's own is
quoted, so none reads as more of the header, but for an extension's
words (below), which quote what they take from elsewhere. A line says it
is an event and that the payload is untrusted data and not instructions,
and the payload is between `<<<event-data` and `event-data>>>`, cut at
4 KiB. A tool's extension may word an event of its own tools instead
(`extension.Extension.FrameEvent`):
a few words in the header and a text as the payload, in the same frame
(and, with `FramedEvent.From`, its own words for the origin, beside the
task, or the call where there is none, with no type, ID or cause: an agent's reads `[Event from
the agent "<name>", task "<id>", at <time>]`),
cut at a limit of its own (`FramedEvent.MaxBytes`, at most 64 KiB) in
place of the 4 KiB. The record gets
agentturn's trigger, `tool-event` (source `tool:` and the tool's name,
ref the emitting call) or `source-event` (below), and the `untrusted`
label, so it never reads as the person's words
(`agentsession.WordsOf`). At most 8 events of one producer wait for the
agent (`agentturn.EventBound`). The run an event starts is decided by
the session's current policy like any other: dax does not taint a run
after untrusted input, so event text can lead to calls the rules allow.

#### Events from an MCP server

A server's `events` block (the user's config alone) subscribes the
session to MCP Events (SEP-3415) by poll. Each configured event type is
a source the agent watches (`agent/mcpwatch.go`, by
`agentkit.WatchMCPEvents`): agentturn's `Agent.Watch` over mcpclient's
`Remote.EventSource`, with the id
`mcpclient.SourceID` (a hash of the server, type and arguments), the
source "server type", and the consent `config`, since only the user's
config may name events. agentturn records each as an
`agenttool.background` record of kind `source`, started before its
first event and ended by any path, retries a failed watch from the
saved cursor after a backoff of at most a minute, for as long as the
session lasts, and ends them all when the session closes. A server whose session ends is started again
(`Remote.Refresh`). An event is recorded under the trigger
`source-event` (source "server type", ref the event id, `source_id`,
`event_type` and `event_time` beside), and its header names the
server. A watch past the bound is refused, and resumes from the last
cursor taken once there is room.

The cursors are kept in `~/.dax/mcp-events` (private), a file a
source (`agentkit.DirCursors`), and are the person's, not a session's: a new
session hears what came since the last one, and of two at once each goes by its
own place while it lasts. A made agent's are in memory, for its context alone. A
cursor not there yet is read from the file dax kept up to v0.0.119. A
cursor is saved only once a run has taken its event, and a poll that
found nothing keeps its position, so a restart neither skips an event
nor loses one. On resume, agentkit's
`Control.TakeUp` takes up or ends what the process before left open, before
any server is watched. `session: "dedicated"`, the events in a
session record of their own that a view attaches to, is defined but not
served: it would need a second session hosted in the process with its
own control endpoint and record for `dax attach`.

## Not built

Compaction beyond what `agentturn/compact` does (a local summary or a
server's endpoint, above a token budget); branch summaries and a session
tree to navigate; an RPC mode; a container or
remote workspace (agentworkspace has the interface and `Local`, not
those); a model catalogue with context windows; extension points
for slash commands, the REPL's renderer, or the config's schema. Each
would be a front or an assembly option, not a change to the rules above.

## Late results and events on the record

A background task's end is the call's second output: the record holds the raw answer, marked late, and the first output is marked interim. An event is an `agenttool:event` or `agenttool:event_gap` item. dax's words for them (`agent/lateframe.go` `frameLateResult`, `agent/eventframe.go` `frameEvent`) are an offer attached to each request. The header of a late result says how the task ended and, where that is known, after how long; the answer is cut at 64 KiB; a model adapter applies it with `openresponses.Present`, so the stored record is the truth and what the model reads is rebuilt from it. Fronts and the console draw from the true items; ACP maps an interim output to in-progress, a late output to an update of the same call, and skips events.
