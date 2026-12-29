# dax

A coding agent: a terminal client, a REPL and a one-shot `-p` mode over
an Open Responses model, under a policy, recording every session. It is a
product that assembles the sibling libraries, and a minimal core meant to
be extended: the session knows no tool, and everything the model can do
comes from an `extension.Extension`. dax's own capabilities are
extensions like any other (dax-coding, dax-skills,
dax-memory, dax-a2a), and a Go program runs `dax.Main` with its own. Where the
tools act is a `workspace.Workspace` (the agentworkspace module), and
this machine's directory is one implementation of it: dax should behave the same whether its tools
act here or elsewhere. The design,
who owns what and the extension points are in `docs/design.md`; read it
before changing the shape.

## Module

- Module path: `github.com/ChristopherDavenport/dax`.
- Go 1.26 is the floor (agentconsole, on Bubble Tea v2, needs it; `os.Root`
  and its `MkdirAll`, `ReadFile` and `WriteFile` need 1.25). The binary
  is `./cmd/dax`, which is `dax.Main` with no options.
- This is a product, so unlike the siblings it has no dependency
  boundary: it depends on every sibling it assembles, and on
  `anthropic-sdk-go` and `google.golang.org/genai` through the
  provider adapters, pinned to the versions the adapters require.
- Public API: the root package `dax` (`Main`, `Option`, `WithName`,
  `WithExtension`, `WithoutExtension`), `agent`, `extension`, `policy`,
  `tool`, `toolrender`, and `ext/coding`, `ext/agents`, `ext/skills`,
  `ext/memory`, `ext/a2a`, `ext/hooks`, `ext/shadow`, `ext/plan`, `ext/toolsearch`,
  `ext/tasks`, `ext/language`, `ext/boxcheck`, `ext/boxservice`, `ext/workspaces`. Where the tools act is agentworkspace's
  `Workspace`, which the public API names directly (imported as
  `workspace`); dax keeps no copy or alias of it. Everything else is in `internal/`. Before v1.0.0 the public API may change in a minor
  version; a change to it gets a `Changed:` line in the changelog. Keep
  it small: export what a program built on dax needs, and say why in the
  doc comment.

## Layout

One line a package. `docs/design.md` (the planes, who owns what, the
rules that hold, the fronts, the workspaces, extending) and each
package's doc comment have the detail; read them before changing a
package's shape.

- `dax` (root): `dax.go`, `Main`, its options and the default
  extensions; `cli.go`, the command tree, the session and `dax
  sessions`; `flags.go`, the flag definitions, the rules between flags
  and the two-dashes guidance; the
  fronts `front.go` (REPL, `-p`), `tui.go` (agentconsole), `acp.go`
  (`--front acp`), `attach.go`, with `commands.go` (slash commands) and
  `status.go`; `trace.go` and `shadow.go`, two of the `dax sessions` commands; the served modes `serve.go` and `serve_a2a.go` (`dax
  serve`), `execute.go` (`dax execute`), `workspacemcp.go` (`dax
  workspace-mcp`, hidden: workspace-mcp's command serving dax's tool
  sets, which a box's place and a directory over ssh run), `workspace.go` (`dax
  workspace`, `--workspace`), `tunnel.go` (`--connect`, `workspace.hub`),
  `place.go` (a `--box` session's place, and its end) and `boxcmd.go` (`dax box`), `boxworkspaces.go` (the places of made workspaces).
- `cmd/dax`: `dax.Main` with no options, nothing else.
- `extension`: the `Extension` type and `Env`, what every extension,
  dax's own included, is built from.
- `agent`: the session: one `agentkit.New`, the extensions, the policy, MCP
  servers, workspace, record, modes, grants, the human plane (`plane.go`),
  A2A callers' conversations, and the executor a box, a command, a URL or
  ssh (`--workspace ssh://`) reaches, all opened from one entry (`entry.go`:
  `Workspace`, `OpenWorkspace`).
- `policy`: the permission modes, and one source per extension merged
  with the user's and the project's rules.
- `ext/coding` (dax-coding): the coding tools, their rules and the
  policy tests (`exploit_test.go`, `widen_test.go`, `gitconfig_test.go`).
- `ext/agents`: no extension; what an agent dax makes is built from (its
  model, tools, prompt, workdir and workspace).
- `ext/skills` (dax-skills): skill directories, the project's screened,
  and `skill_manage`.
- `ext/memory` (dax-memory): the memory store, its tools and the
  background pass.
- `ext/plan` (dax-plan): plan mode's `exit_plan_mode`.
- `ext/hooks` (dax-hooks): the user's PreToolUse and PostToolUse hooks.
- `ext/shadow` (dax-shadow): agentmonitor's shadow over the session, off without the user's `shadow`: which calls the judges are told of (`gate.go`), and their store beside the sessions'. It changes nothing.
- `ext/a2a` (dax-a2a): the agents the main agent makes, served in
  process, and the user's configured A2A agents, all reached through a2a-mcp.
- `ext/boxfetch` (dax-box): claims a box's `fetch` (set workspace-mcp/fetch), asked of the person by default, unasked in a clone box.
- `ext/boxcheck` (dax-check): owns the check set (workspace-mcp/check: `check`, `check_status`, `check_output`), allowed unasked: claims a box's, an executor's or ssh's (in any executor session, its text given only when the set is bound), or builds the in-place set itself (`checks_local.go` in the root), served as the session's other tools are: the checks file's and, by default, those derived from the project's ecosystem, whose run asks first.
- `ext/boxservice` (dax-service): claims the service set a workspace serves (workspace-mcp/service: `services`, `service_logs`, `service_restart`; a box serves it when its host config has `services`), in any executor session; allowed unasked (a restart touches only the place's own throwaway service, which starts empty).
- `ext/language` (dax-language): language servers as tools (workspace-mcp's `language` set), off unless `language_servers` (or a box's host config) turns them on, and in an executor session claimed where served, never failing the session; its rules allow every call but the start of a server the person did not name, which asks (not in a clone box); an A2A caller's stop or rescan asks, and its start ends no other server. In process it is the library's own set (`Extension.Build`).
- `ext/workspaces` (dax-workspaces): `workspace_create`, `workspaces` and `workspace_close`, over the program's `Maker` and `extension.Env.Workspaces`.
- `ext/tasks` (dax-tasks): `tasks`, `task_output` and `task_cancel`
  (agentturn's `tools/tasks`) over the tasks each agent may see: its own, a
  caller's apart, and those others left running in the workspace.
- `ext/toolsearch` (dax-toolsearch): large MCP servers' tools held
  back until `tool_search` loads them (agentkit's `WithToolSearch`
  over `Env.DeferMCP`, `agent/mcpdefer.go`).
- `tool`: aliases of workspace-mcp's `tools`: dax-coding's tools, `Files`
  (the tools' view of a workspace) and the analysis their facts claims
  make, each a name, constant, variable or function that forwards to the
  library.
- `facts/factspolicy`: a tool's facts claim as the policy's subjects
  and the session's one rewrite hook.
- `toolrender`: the terminal client's renderers of dax's tool calls,
  from the record alone.
- The execution plane is workspace-mcp's: `offer`, the MCP server `dax
  workspace-mcp serve` runs (a box's place, a directory over ssh) and
  `dax execute` serves (kept for `executor` configs), and `connect`, its
  client (`agent/executor.go`, `agent.Executor`). dax's tool sets for
  them are `agent/toolsets.go`. A session given no executor serves them
  with the same `offer` server in its own process and reaches it over MCP
  in memory: no tool of an extension is called directly. An MCP server's
  command starts through workspace-mcp's `servers`, never in dax itself.
- `internal/boxconfig`: the box host config and its validation, a session's request of it and what it resolves to; the standard library alone.
- `internal/boxplace`: the project a box is of, its images and secret references, and a box session's place as workspace-mcp's in-process box server: the box host config as the maker's options, the box server's options (its checks too), and the MCP units beside the place (workspace-mcp's `unit`, which starts, redacts and sweeps them) and how a secret reference is resolved. The client that makes and ends places, and the words of a return, are workspace-mcp's `connect.Box`.
- `internal/config`: the JSON config layers, validation, `Resolve`.
- `internal/authn`: dax's bearer tokens and the tunnel's proof.
- `internal/acp`: ACP's JSON-RPC wire and v1 messages.
- `internal/cmdline`: `Split`, a command line as a program and its
  arguments.
- `internal/provider`: the provider setting as an
  `openresponses.Streamer`.
- `internal/modelinfo`: what a model takes, and each request's effort
  fitted to it.
- `internal/prompt`: dax's part of the system prompt.
- `internal/render`: the REPL's event printer.
- `internal/private`: the private-directory check.
- `internal/heldtask`: the mark of a held task's question on its way up
  through the agents dax made.
- `internal/askedby`: who asks a question for the person: the tool, and the
  agent dax made that runs it.
- `internal/foreign`: cuts and quotes what a remote chose for the model's text outside any markers; a task's ID, status and subject are written by `tools/tasks`.

## Siblings

Sibling repositories, each independently versioned; bump them by hand with
an `Unreleased` changelog line:

- `../open-responses` (openresponses and `providers/*`): the model.
- `../agentturn`, `../agentkit`, `../agenttool`: the loop, the assembly,
  the tool contract.
- `../agentpolicy`, `../agentsession`, `../agentskill`, `../agentsmd`,
  `../agentmemory`.
- `../agentmonitor`: the judges dax-shadow runs, and their record.
- `../agentconsole`: the terminal client, a dependency.
- `../a2a-mcp`: A2A agents as an MCP server, which dax-a2a runs in
  process over the user's configured agents and the made ones.
- `../agentworkspace`: where the tools act, `Workspace` and `Local`;
  its nested module `mcpworkspace`, a workspace's processes and files
  over MCP, which the executor serves and the session reaches; and
  `tunnel`, `remote` through a connection the workspace dials, which
  `dax workspace --connect` and `workspace.hub` use.
- `../workspace-mcp`: the standard workspace tools as a library, the
  offering and its `command` (`dax workspace-mcp`, `dax execute`), the box
  server and its client `connect`, which dax uses for the execution plane,
  over ssh too.

## Conventions

- `make check` (fmt, tidy-check, vet, staticcheck, govulncheck, race
  tests) must pass before any commit. In a workspace with a go.work,
  run `GOWORK=off GOFLAGS=-mod=readonly make check`. CI runs it on
  pushes to main and on pull requests.
- The changelog, commits, pull requests and releases follow the
  `release` skill (`.dax/skills/release/SKILL.md`): load it, or read
  the file, before any of them.
- Tests are table-driven and offline. A model is the `echo` adapter or a
  scripted streamer; nothing in `go test` needs Ollama or a key.
- Keep the config small and strict. A new field needs validation, a test
  of its precedence, and a line in the README's table; a field that a
  repository could abuse is refused in the project layer.
- Keys come from the environment and are never printed, logged or
  written to a config file.
- A bash command is auto-allowed only through the Analyzer's safe
  subset, workspace-mcp's unexported `safeWords` and `readOnlyArgs` (in
  its `tools` package, where the Analyzer and its `Check` live too, a
  change there being that repository's, under its own test rules).
  Widening either is tested by the library's `diff_test.go`, which runs
  the words through real bash, and needs a reason here. ext/coding's
  exploit tests (`ext/coding/exploit_test.go`) run against the library
  when dax bumps it, and a widening needs a test with the review's
  exploit strings there.
- A secret stays on the machine whose environment holds it, and its
  server runs and is filtered there: a session's `secret_env` server
  is `"in": "host"` alone (refused in validation, `Resolve` and
  `agent.New` otherwise), and `dax workspace --servers` gives its own
  servers their values on its own host, offers a secret holder alone,
  under a grant without `exec` or `write`. No secret is sent to a
  workspace; every other child (bash, the key command among them)
  loses the variables.
- A project config field is refused unless it can only tighten. The one
  exception is `mcp_servers`: a project's servers start only once the
  user trusts that project's exact set (`--trust-mcp`), and a project's
  server may name no `token_env`, no `secret_env` and no name the
  user's config gives.
- Tools, dax's and any extension's, act through `tool.Files` over the
  session's `workspace.Workspace` (`ReadFile`, `WriteFile`, `Update`,
  `Stat`, `ReadDir`) and its `Exec`; never `os` or `os/exec` on a
  model-supplied path or command, so the tool runs on any workspace. A
  read-modify-write uses `Update`, which holds the lock dax's `write`
  and `edit` hold. `Files` and its methods are workspace-mcp's
  `tools.Files`, so a new file tool, or a new exported `Files` method,
  gets a case in the library's confinement test (`tools/confine_test.go`).
  `workspace.Local`'s own confinement is agentworkspace's, whose tables
  every backend runs.
- A check the policy makes of a call is the tool's facts claim
  (`agenttool.Factual`, set with `agenttool.WithFacts`): the tool says what the call would touch, and the
  policy decides on that and reads no machine itself. The claim
  inspects the workspace the call acts in, through its file system and
  `Exec`, never this machine's; where the workspace cannot answer (a
  file system that cannot read links), the claim says so with a call
  no rule names, and the policy asks. A rewrite a tool needs when
  allowed (bash's stamp) is in its claim, never in a hook of the
  extension's. A claim names only its own extension's tools (one that
  names another's asks, unless the extension's `HeldTo` holds the
  claiming tool to it: then that tool's asks and denies apply, never
  its allows), and so does a matcher's own subjects. A claim that reads a field of the arguments
  refuses a key that is that field in another case, which the tool's
  decoder would take (workspace-mcp's `tools` `exactKeys`), and the tool refuses
  it again when it runs. A check is the library's (`Check`, and the facts
  claims in `tools`), so a new one is tested there, and its
  cross-workspace cases are `tools/helpers_test.go`'s `served` and
  `tunneled`. dax's own `tool/remote_test.go` runs its tools on `Local`,
  on a stand-in container, and on that container served over `remote`
  and through a tunnel.
- Nothing is special: a capability dax ships is an extension built only
  from what package `extension` offers any extension. If dax's own needs
  something more, add it to `extension` for everyone.
- An extension is compile-time and goes through the same policy, record
  and workspace as any other: its tools ask by default, its rules are its
  own source and name only its own tools (no patterns, no carve-outs),
  and nothing a repository's config says can add one.
- A new shipped allow rule, dax's or any extension's, needs a policy
  test that says what a compound command with it does.
- Package boundaries: `agent` names no tool, and `policy` is generic.
  `toolrender` does not import `tool`; its tests run the real tools, so
  a change to a tool's output format fails them. Kit tools are control
  and never go through the executor. Every command dax runs from a line
  (`--executor`, MCP servers, the key command) goes through
  `internal/cmdline`'s `Split`. `internal/authn` and `internal/acp` are
  standard library only, and so is `internal/boxconfig`.
  `internal/boxplace` may import agentworkspace's root, `checkout`, `container` and `ecosystem`, agentecosystem's root, `agenttool`, workspace-mcp's `box`, `command` (its services config), `connect`, `language`, `maker`, `place`, `tools`, `toolset` and `unit` (the box server, its units and its lifecycle client) and `internal/boxconfig`. `internal/config` takes its box types from `internal/boxconfig`, so it stays free of the maker and docker. Bearer tokens are `internal/authn`'s:
  no dax code uses a library's `BearerTokens` or `WithBearerToken`.
