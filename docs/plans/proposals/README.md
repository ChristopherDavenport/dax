# Proposals to the siblings

The plan they serve, its order and how each fits its repository, is
[../README.md](../README.md).

Drafts of issues for the libraries dax assembles, written in each
repository's terms. None is filed. Each says what dax does once it ships;
dax's step waits on its release, as the workspace's rules require
(siblings are depended on by published tag).

The primary one is the execution boundary: everything that touches the
world can run in a sandbox, and the rest of a turn is orchestration whose
placement is a choice. The others are either what a remote executor
builds on or choices about where the orchestration runs.

| Proposal | Repository | dax's next step blocked on it |
|---|---|---|
| [execution-boundary.md](execution-boundary.md) (primary) | dax first (an `executor` with an in-process and a remote form); agenttool (facts as a per-call claim in the contract, carried over MCP), agentpolicy (subjects from facts, with a context) | `dax execute` inside a sandbox and `-executor <url>`: the in-process form needs no sibling release; the remote form waits on the facts call |
| [agentturn-control.md](agentturn-control.md) (built; dax serve and dax attach, #64) | agentturn (`Control`, questions as events, `front/control`), agentkit (`Kit.Control`) | `dax serve` / `dax attach`: every front over the human plane's control on another machine, with dax's model, think and MCP controls as commands |
| [agentconsole-view.md](agentconsole-view.md) (built) | agentconsole (the view: record and events in, intents out; `client/native` and `client/kitbackend` left) | dax hands the terminal client its session as source and controller (`client.Direct`) and a record, instead of a `client.Backend` (#62) |
| [agentworkspace-module.md](agentworkspace-module.md) | new: agentworkspace | the workspace interface an executor runs over, `dax/workspace` replaced by a rename; its remote workspace is the primitive cut, for storage-only hosts (see execution-boundary.md) |
| [instruction-sources-fs.md](instruction-sources-fs.md) | agentsmd (`Options.FS`), agentkit (a release that pins it) | AGENTS.md read through the workspace; skills need no sibling change and the project config is dax's own |
| [workspace-offering.md](workspace-offering.md) (draft) | new: workspace-toolbundle (the standard workspace tools, the offering server and its client, moved from dax's `tool` and `internal/executor`); agentworkspace (the container) | every session connects to its workspace's offering (standard tools, extended tools, context), in process for local work; dax keeps the harness tools, the policy and the box lifecycle |
| [container-workspace.md](container-workspace.md) (draft, stage 3 of workspace-offering.md) | agentworkspace (a `container` package in the root module: a container as a `Workspace` and `Starter`, ended at `Close`), dax (its box rebuilt on it) | the box as a workspace: stage 0 fixes main's box gateway, stage 1 is the agentworkspace release, stage 2 moves dax's process boxes onto it; the daemon and relay go in stage 3 |
| [box-host.md](box-host.md) | dax only (`dax box serve`, the box host config) | a box that behaves the same here and on a build host: step 1 is the relay and ssh, step 2 units (every tool group an envelope of files, connectivity and secrets), step 3 checkouts the box host keeps and `dax box status|down|pull` through it; HTTPS follows |
| [mcp-placement.md](mcp-placement.md) | agentworkspace (`ServerProvider`, `mcpworkspace.CommandTransport`, `ServerTransport`, the server methods; v0.0.3) | MCP servers provided by the workspace (started in it, or offered by it: a box host's units) or called independently (`"in": "host"`, `url`), and a project's servers once trusted (`-trust-mcp`) |
| [subagent-models.md](subagent-models.md) (draft) | dax only | the recorded model wins on resume; the sub-agent model recorded and settable (`/model subagent`); any model id, or another profile's provider, on `task` and `explore`, asked about and priced per call; a child out of turns answers with what it has |
| [subagent-sessions.md](subagent-sessions.md) (draft, revised by its prototype) | agentsession (per-attempt subsession id helper, cost rule and `DelegatedWork`), agenteval, agentturn (the before-response anchor, call-keyed fork, the fork hook), agentkit (a fork child), agentconsole (child view), agentredact (publishing a child) | sub-agents and forks as subsessions anchored in the parent, joined back as the call's output: `task` and `explore` always fresh, with a grant (tools, model, turns, cost, time); `fork` a tool of its own, the parent continued on a branch with its model, instructions and tools; recursion |
| [model-catalogue.md](model-catalogue.md) (draft) | dax; open-responses (other providers' `claudecli.` items skipped, an issuer on `ClientAdapter` reasoning) | a `models` config of named entries, each with its provider, connection and use: `task`, `peer_create` and `/model` take an entry, listed entries run unasked, `subagent_default` replaces the sub-agent role, and the main model can move between providers mid-session |
| [agentturn-peers.md](agentturn-peers.md) | agentturn (`tools/a2a`, `front/a2a`), agentsession (a `peer` link relation) | an `ext/a2a` extension for calling peers, and `front/a2a` in `dax serve` |
| [peer-conversations.md](peer-conversations.md) (stages 1-3 built for v0.0.71; `task` on the engine not yet) | agenttool (a per-call resource), agentturn (`tools/a2a`: a conversation named by the call, a message to a working task, the SDK's JSON-RPC client joined in memory to `front/a2a`'s handler), agentkit, agentconsole (a child opened at a later run); agentsession a check only | a peer tool set (`peer_create`, `peer_send`, `peers`) over the user's configured peers and peers the main agent establishes itself, with instructions, a model and tools it chooses, run in process and tied to the session; conversing with a created peer equivalent to conversing with a remote one, and `task` one unnamed unit of a peer on the same engine |
