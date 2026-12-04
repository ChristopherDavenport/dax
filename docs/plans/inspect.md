# Inspect: see what the model will see, without running dax

Status: draft plan, reviewed for transparency of the harness. Nothing
here is built.

## The goal

From the directory dax will run in, with the flags and config it will
run with, a person can read exactly how the session is set up and what
the model is given, without starting the terminal client, a REPL, a
run or a model call. Full transparency: nothing the model is sent, and
nothing that decides what it may do, is knowable only by running dax
and looking inside.

Two questions, answered together:

1. What does the model see? The system prompt as its parts, the tool
   definitions (name, description, schema), what the layers left out,
   and the first request as it would go on the wire.
2. How is dax set up? Which model and provider, where the tools act,
   which MCP servers and skills, which policy rules from which source,
   the memory and AGENTS.md files read, and where each setting came
   from.
3. What else does dax do with the model and the machine? Every model
   call it can make and with what prompt, what is done to what comes
   back, what leaves the machine, what is written to disk, and what the
   tools' processes are given.

The output is what is happening, directly. It is not redacted, and it
is not summarised away: text the model sees is printed as the model sees
it (see "No redaction").

## What exists (checked against origin/main, 2026-11)

| Piece | Where | Gives | Gap |
|---|---|---|---|
| Instructions as named parts | `Kit.Parts()`, `Kit.PartsFor`, `Kit.Omitted()` | each part's ID and text, what was dropped and why | no CLI output |
| Base request | `Kit.Config().BaseRequest(ctx)` (agentturn `run.go`) | instructions, model, reasoning, tool definitions with schemas | not the final wire request (see "Exactness") |
| Tool list | `Session.Tools()`, `/tools`, `assemblyLines` (`front.go`) | names, sources, deferred flag | no description or schema |
| Session facts | `Session.Info()` (`agent/plane.go`): workspace, MCP servers, policy, loaded tools | much of "how is dax set up" | only reachable inside a running front |
| Policy in force | `PolicyInfo`, `PolicySource` (`agent/permissions.go`) | every source's allow/ask/deny rules as written, mode, default, grants | same |
| Policy summary | `policySummary` (`cli.go`) | counts only | too coarse |
| Git and checkouts | `Session.Git`, `agent/checkouts.go` (env entry) | branch, dirty, followed checkouts | recorded and shown in the status line; not sent to the model |
| After the fact | `-project <id>` exports a recorded session | what a past run saw | cannot show the next run |

Not in the model's prompt today, and the inspect output must say so
instead of implying it: git state, date, OS, shell, user and host, the
permission mode and rules, environment variables. The prompt is the role
line, the extensions' instructions, the user's `instructions_file`, the
working directory, then the AGENTS.md, skill, memory and MCP parts.

## Design

### Surface

One flag with sections, plus a format flag:

    dax -inspect [all|prompt|tools|request|setup|calls|agents|permissions|
                  mcp|io|env]
        [-inspect-online] [-full] [-format text|json] [-p "prompt"]
        [-call "tool: args"]... [other flags as for a run]

- `-inspect` with no value is `all`; sections can be listed, separated by
  commas.
- Offline by default: it connects nothing and starts nothing (see
  "Offline by default"). `-inspect-online` connects what a run would.
- A summary by default (counts, sizes, IDs, one line a tool); naming a
  section, or `-full`, prints it whole: every part's text, every tool's
  description and schema.
- It runs with the flags and config a run would, so the answer is for
  this setup. `-p "text"` makes `request` include that input and the
  one-shot part; without it the request is for an interactive front.
- It is an admin mode that needs a built session, so it is not in the
  early `switch` of `cli.go` with `-list` and `-verify`. It goes after
  `openSession` and before `f.Run`: print, close, exit 0.
- Output is for people by default (`text`) and for tooling as `json`
  with a `schema` version, so a CI job can diff a setup. `json` leaves
  out the volatile fields (session ID, timestamps) unless asked, and
  sorts every list that has no order of its own, so two runs of an
  unchanged setup are byte-identical.
- `/inspect [section]` in the running front reuses the same function
  (phase 4), so what a person saw before starting is what they can ask
  for during the session.

### One function, not several printers

Add `agent.Session.Inspect(ctx, InspectOptions) (Inspection, error)`.
`Inspection` holds one field per section, built only from what the
session already owns:

- `Prompt`: the parts (ID, source, size, text), the joined instructions,
  `Omitted` (with `Truncated` and the bytes kept), the AGENTS.md budget
  and which files were read, and the nested AGENTS.md files that exist
  below the root and would be injected when work reaches their
  directories (`nestedmd.go`), listed with the directory that triggers
  each.
- `Tools`: per tool, name, source (extension, `mcp:<server>`), whether it
  is in the request in full, held back by tool search (then the model
  has its name only, no schema) or loaded, description, input schema,
  and its standing under the policy (see "Permissions").
- `Request`: see "Exactness".
- `Setup`: model and provider, sub-agent model, reasoning and effort,
  context window and where it came from, compaction budget, limits (max
  turns, tokens, cost), memory directory, skills directories, recording
  on or off and the store path, and the config layers consulted: the
  user file, the project file and `~/.dax`, each with its path, found or
  absent, trusted or not, and the project fields refused (phase 1; the
  per-field provenance is phase 4).
- `Calls`: every model call dax can make, in the "Model calls" section.
- `Agents`: the sub-agents' configurations (explore, task).
- `Results`: what is done to what comes back to the model.
- `IO`: what leaves the machine and what is written to it.
- `Workspace`: kind, ref, root, executor or box line, and the
  environment the tools' processes are given.
- `Permissions`: see "Permissions" below: `PolicyInfo` as it is, each
  tool's standing, the withheld rules, the hooks, and the verdict of each
  `-call`.
- `MCP`: `MCPServerInfo`, and the tool names each connected server
  contributes (offline: configured, "not connected", tools unknown).
- `Env`: the git checkouts and `vcs`, marked "recorded, not sent".

`agent` stays generic: it names no tool. Rendering for the terminal
(`text`) lives in the root package (`inspect.go`), where `front.go`'s
helpers are. Any new exported type gets a doc comment saying why, and a
`Changed:` or `Added:` changelog line.

### Exactness: say which numbers are exact

Two ways to get the request, with different promises:

- Static: `Kit.Config().BaseRequest(ctx)`. Cheap, and exact for
  instructions and tools at session start. It is not the wire request:
  `beforeModelCall` (`agent/images.go`: the A2A caller filter, the
  image gate), modelinfo's effort fitting and the input guards run
  later; the memory block is re-rendered per request; nested AGENTS.md
  files are injected as work reaches their directories; tool-search
  and mode changes alter the tool list.
- Captured: run the first turn through a capturing `openresponses.Streamer`
  that records the request it receives and returns without a network call.
  Exact by construction, since it is the request after every hook, guard
  and fit. It is the only way to show the input for `-p`.

Plan: `prompt`, `tools`, `setup` and the rest come from the static path
and are labelled "at session start". `request` uses the capture and is
labelled "the first request, as sent". A test (below) proves the two
agree where the promise is that they do.

The preview audits itself. `request` prints a content hash of the
captured request, comparable with the request hashes a real run records
and `-verify` checks, so a person can confirm after a run that it sent
what the preview showed. When the static instructions and the captured
ones differ (a hook rewrote them), the output says so and shows both; it
never silently picks one.

What stays unknowable without a run, and is listed in the output as such:
memory changes during the session, tools an MCP server adds later, the
mode's effect once changed, and what the model asks for. (The nested
AGENTS.md files are not on this list: they are enumerated in `Prompt`.)

### Flags: inspect runs with the flags a run takes

Inspect goes after the flags are folded into `agent.Options` and before
the front runs, so every flag that shapes the session applies as it does
in a run, with no code of its own. A flag added later is honoured the same
way; phase 5's guard test checks it.

Accepted and honoured:

- Model and provider: `-provider`, `-model`, `-subagent-model`,
  `-base-url`, `-api-key-env`, `-api-key-command`, `-api-key-login`,
  `-cache-ttl`, `-subagent-cache-ttl`, `-effort`, `-think`,
  `-context-window`, `-compact`, `-compact-server`, `-pricing-file`.
- Policy and config: `-mode`, `-no-policy`, `-config`, `-bare`.
- What reaches the prompt and the tool list: `-agents`, `-agents-md`,
  `-agents-md-global`, `-skills`, `-trust-skills`, `-memory`,
  `-memory-background`, `-mcp`, `-trust-mcp`.
- Where the tools act: `-executor`, `-workspace`, `-servers-workspace`,
  `-box` and the `-box-*` flags, `-executor-pass-env`.
- Limits: `-max-turns`, `-max-tokens`, `-max-cost`.
- `-p "text"`: adds the one-shot part and, in the captured request, the
  input.

Rules:

- `-timeout`, `-result`, `-trajectory`, `-snapshot` go with `-p` and do
  nothing here; inspect refuses them, so no one reads them as checked.
- `-resume <id>` is allowed. A resumed session restores its recorded
  state, so the output is headed "resumed session <id>" and says it is
  not what a fresh run would see.
- `-front` and `-v` are ignored, since no front runs. If a front adds
  its own commands or instructions (`-front acp`), inspect names the
  front it did not preview.
- `-sessions` still names the store that `-resume` and the saved grants
  read; recording is forced off regardless.
- `-list`, `-verify`, `-project`, `-repair`, `-gc`, `-import` are
  exclusive modes; `-inspect` with any of them is refused. The serve
  flags (`-listen`, `-tls-*`, `-a2a*`) are refused outside `dax serve`,
  as now.
- `dax serve`, `dax execute`, `dax workspace` and `dax box` have flags
  of their own; `-inspect` is the session mode only. `dax serve -inspect`
  (a served session's setup) is a later step.
- Files and environment are read as a run reads them: the user config,
  the project config, `~/.dax/`. For the environment, inspect prints the
  names it read (`api-key-env`, `token_env`) and whether each is set,
  never the values.

`-inspect-online` is accepted only with `-inspect`.

### Offline by default

Inspect is meant to be run before the stack, so by default it starts and
connects nothing. A repository just cloned can be inspected without its
config spawning a process.

Offline, inspect does not:

- start MCP servers (the user's or the project's), so their tools are
  not listed; each configured server is listed as "not connected" with
  its command or URL (origin only), placement and trust state;
- dial a served workspace, an executor, a box host or a hub, or start a
  box; the workspace section is read from the config and the flags, and
  says "not connected";
- make the vendor's model-info call (`describeModel`, `cli.go`), so the
  context window is the config's or the flag's, else "unknown (offline)";
- run `-api-key-command` or `-api-key-login`, or read any key's value;
- make a model call, run a tool, run a hook, record, or start the memory
  pass.

Everything else is exact, because it comes from local files and the
extensions: the prompt parts, the extensions' tools with schemas, the
policy, the limits and the config layers.

`-inspect-online` connects what a run would, and the output says what it
started: MCP servers, the workspace or box dial, the vendor call. The
tool list then includes the servers' tools.

This is one new piece in `agent`: an option that builds the session with
no MCP connections and a stand-in workspace for a served or boxed one (a
`workspace.Workspace` whose `Exec` and file calls return "not connected").
The stand-in matters to permissions: a facts claim reads the workspace, so
`-call` against a served or boxed workspace needs `-inspect-online` and
says so; against this machine's directory it works offline, reading only
what the policy reads. Phase 1 builds the option, and its test proves, with
a stand-in that records every call, that nothing is dialed, executed or
written.

### Permissions

Part of the first version, in three layers, from the rules to the answer
for one call. All of it is "at session start": a grant, a mode switch
or a skill's grant changes it, and the output says so.

1. Rules in force: `PolicyInfo` and `PolicySource` as `/permissions`
   shows them today (mode, default, each source's allow, ask and deny
   with path, trusted flag and rank, grants, the `box.confine` note),
   printed without a running front.
2. Standing of each tool: for each tool in the tool list, ask
   `agentpolicy.Engine.Would` with empty arguments (it returns the
   verdict, rule, reason and confinement without deciding, remembering
   or reaching the observer) and report allow, ask, deny or the default,
   with the rule's source. A tool whose answer depends on its arguments
   (bash's safe subset in `ext/coding/policy.go`, any tool with a facts
   claim, a rule with a subject pattern) is reported "depends on the
   call", with the rules that name it listed, rather than a guess.
3. One call, `-call "tool: arguments"` (repeatable): run the call's
   facts claim through the session's workspace and ask `Would`, and print
   the action, the rule that fired and its source, the reason (the text
   the model would read), the subjects the claim named, and the
   confinement. Nothing runs. `bash: git status -sb` and `edit:
   {"path":"x"}` are the forms; the tool must be in the tool list, and
   arguments must be valid for it or the claim says why not. A claim
   reads the workspace only through the same read-only calls the policy
   makes (`Stat`, `ReadDir`, `Exec` of a safe read); the test for it runs
   the cross-workspace table as `tool/remote_test.go` does.

Also shown:

- Withheld rules: `Engine.Withheld()`, allow rules held back from a
  source the user has not trusted (a project's, a skill's) and never
  consulted, with the flag that would trust them. It answers "my project
  allows it, why does it ask?".
- The mode: `-mode` is honoured as for a run; `-inspect permissions
  -mode all` prints the standing table under each mode side by side.
- The user's hooks (`ext/hooks`): their matchers and commands, and for
  each tool whether a PreToolUse hook matches it.

Hooks are the hazard. A PreToolUse hook is a command the user wrote, and
it takes part in the engine's decision, so `Would` would run it on every
probe. Inspect does not run commands to answer a question: the hooks
runner takes a context marker that inspect sets, and a hook that sees it
reports "no word" and is listed as one that may change the answer
(`dax-hooks` only; no sibling change). `-call ... -run-hooks` is the
opt-in that runs them, and says so in its output. Confirm in phase 2
that `Would` passes the context to the hooks, and that no hook of an
extension other than dax-hooks has a side effect.

Sub-agents (explore is read-only, task writes) have their own standing;
they come with `-inspect agents`.

### Model calls dax can make

The main loop's request is one of several. `Calls` lists each, with
when it is made, its model, its instructions (whole with `-full`) and
its tools, so nothing is sent to a model that this output does not
show:

- the main agent's turns (`Request`);
- the explore and task sub-agents (`Agents`): their instructions
  (`ext/agents/agents.go`, `task.go`), tools, model and policy, each
  built the way the session builds it (check whether `Kit.ChildConfig`
  gives it directly);
- the background memory pass (`passInstructions`, `ext/memory/pass.go`):
  what of the conversation it sends, the model it uses, and
  `-memory-background`'s setting (off, propose, auto);
- compaction: the summary request and its instructions, the threshold,
  and whether it is local or the server's (`-compact-server`);
- the vendor's model-info call, online only.

The sub-agents are in the first version, since the `task` tool's own
description does not say what the child is told.

### What is done to what the model gets back

The model sees a tool's result after dax has shaped it. `Results` lists:
the caps (`bash_max_output`, `tool_max_output`, `max_read_bytes`) and
what is said when one cuts; the image gate (images shown only to a model
that takes them); the redaction of an MCP server's `secret_env` values,
with the variable names and never the values; the input guards; the
text a refused call returns to the model (the policy's reason); and a
hook's `additionalContext`, when the hooks are listed.

### What leaves the machine, and what is written

`IO` has two lists, each entry with its setting and where it comes from.

Leaves: the model endpoint (the provider, the base URL) and the headers
dax sets (`-session-header`, `-client-header`, the cache TTL's, the auth
scheme by name, never the key); the vendor's model-info call; each MCP
server's endpoint (origin only) and each A2A peer; a served workspace,
executor or box host.

Written: the session store, the grants file, the MCP trust file, OAuth
tokens, the memory directory, skills written by `skill_manage`, the
snapshot of a `-p` run, `-result` and `-trajectory`; and under `-inspect`
none of them.

The tools' processes: the environment variables they are given and the
ones they lose (`pass_env`, `-executor-pass-env`, `toolsEnv`), by name;
the box's profile, internet setting and `box.confine`; whether bash runs
confined. Names, never values: a value is not collected, so this is not a
redaction.

### Side effects and safety

- No model call, no tool run, no recording: force `Root: ""` for this
  mode, and check the memory pass and the post-run hooks do not start
  without a completed run. Offline, nothing is dialed or started (above).
- Partial failure is a result. If an MCP server is down, a workspace
  unreachable or a config layer invalid, inspect prints every section it
  can, marks each one that failed with its error, and exits with a status
  of its own (not the usage error's), so a script can tell "set up
  wrongly" from "invoked wrongly". This is the case a person most needs
  it for.
- A project config is untrusted input; inspect must not make it more
  powerful, and it reports which project settings were refused or held
  back (untrusted MCP servers, project skills screened out).

### No redaction

The output is not redacted. It is what is happening: text the model
sees is printed as the model sees it, which is already after the input
guards (`Kit.Parts` holds the guarded text), and a second pass would let
the preview differ from the run. Secrets are kept out by not collecting
them, never by a filter: environment variables and keys are shown by name
and set or unset, and no value is read. If a secret is in a file the
model is sent (an instructions file, an AGENTS.md), the model is sent it
too, and the output shows that; that is the point.

One thing is not redaction: text a repository or a remote wrote (an MCP
server's description, an AGENTS.md) may hold terminal escape sequences,
and the `text` format is read on a terminal. It shows them visibly (an
escape as `\x1b`), and loses no byte; `json` carries the string as it is.

## Phases

Each is a pull request in dax, branched from origin/main, with its own
tests and changelog line. No sibling release is needed: every call above
exists at the pinned tags, but note dax's `go.mod` is behind the
siblings' latest (agentkit v0.0.21 against v0.0.23, agentturn v0.0.41
against v0.0.44, agentsession v0.0.40 against v0.0.42); bumping is a
separate change and is not required here.

1. `Session.Inspect`, the offline path and the static sections.
   - The offline option (no MCP connections, a stand-in workspace, no
     vendor call, no key command) and its test that nothing is dialed,
     executed or written.
   - `Inspection` and the sections: `Prompt` (parts, omissions, nested
     files), `Tools` (description, schema, held back or in full), `Setup`
     with the config layers, `Calls`, `Agents`, `Results`, `IO`,
     `Workspace`, `MCP` (configured, not connected), `Env`.
   - The invariants, here and not at the end: every `Tools()` entry has
     its description and schema in the output; every `Parts()` entry is
     printed; every model call dax makes (main, explore, task, memory
     pass, compaction) is listed in `Calls`.
   - Tests: table-driven, offline, `echo` adapter; a scripted extension
     with a known instruction and tool, asserting both appear with their
     schema; a skill and an AGENTS.md file asserting their parts, an
     over-budget file asserting `Omitted`, a nested file asserting it is
     listed; a project config with a refused field asserting it is
     reported.
2. The flag, the printers, permissions and failure handling.
   - Flag: `-inspect`, `-inspect-online`, `-full`, `-format`, section
     selection; validation as in "Flags" (unknown section, an exclusive
     admin mode, `serve`, a `-p`-only flag refused; `-resume` allowed
     and labelled; `-call` and `-inspect-online` without `-inspect`
     refused); exit before `f.Run`; no recording.
   - Output: the summary by default and the whole section named; stable,
     sorted `json` without volatile fields; the `text` escape display; a
     failed section marked and its own exit status.
   - Permissions: layers 1 and 2, withheld rules, the mode table, the
     hooks listing and the no-run context marker; `-call` (layer 3) with
     `-run-hooks`.
   - Tests: golden files for `text` and `json`, run twice and compared
     byte for byte; a scripted extension with allow, ask and deny rules
     and a tool with a facts claim, each standing as expected; a `-call`
     on bash proving a compound command's verdict (`git status && rm x`
     asks), as the exploit tests do; a project rule withheld while
     untrusted; a hook whose command writes a file, proving nothing is
     written without `-run-hooks`; a `-call` of a tool not in the list
     refused, and one against a served workspace refused offline; an
     unreachable MCP server under `-inspect-online` leaving the other
     sections printed.
   - Docs: README flag table rows, `docs/design.md` note on the mode.
3. Captured request. The capturing streamer, `-p` input and the one-shot
   part, the final request as sent, its hash, and the warning when it
   differs from the static instructions. It makes no network call and
   runs no key command. Test: for a scripted run, the
   captured request equals the request the real first turn sends
   (compare request hashes, as `-verify` does), and the static prompt
   equals the captured instructions when no hook rewrites them.
4. Provenance of settings, per field. The config layers are already in
   `Setup` from phase 1; this says where each effective setting came
   from: default, user config (path), project config (path), flag. This needs
   `config.Resolve` to keep the layer of each field it sets, which is the
   largest change here and touches validation; scope it separately and
   keep fields' precedence tests. Include what was refused in the project
   layer and why. `/inspect` command in the running front and in
   ACP's available commands; `dax attach` shows the served session's
   inspection through `Controls`.
5. Hardening. Widen phase 1's invariants to a test that fails when a new
   part, tool source, config field, flag, written path or model call is
   added without a place in `Inspection` (iterate the config's fields,
   the flag set and the extension list, as `agentsmd_budget_test.go`
   guards the AGENTS.md budget), so transparency does not drift as dax
   grows.

## Open questions

- One flag with sections (as above), or `-print-system-prompt`,
  `-print-tools` and so on? Sections keep the flag table small; the
  separate flags are easier to find in `-h`.
- Decided: offline by default, `-inspect-online` to connect.
- Decided: `-resume` is allowed and labelled; the `-p`-only flags
  (`-timeout`, `-result`, `-trajectory`, `-snapshot`) are refused.
- Should the model get git state? Separate from this plan. Inspect shows
  it as "recorded, not sent" today. If the model is to get it, that is a
  new extension part, with a prompt-cache cost (a part rendered each
  turn breaks the cache) to weigh against staleness.
- Decided: `-call` is in the first version. Open: hooks are skipped by
  default and listed, with `-run-hooks` to run them; check `Would` and
  the hooks runner (above).
- Decided: sub-agents, the memory pass and compaction are in the first
  version (`Calls`, `Agents`).
- Decided: no redaction of the output; secrets are never collected.
- Decided: `json` is versioned and stable from the start, since its
  purpose is to be diffed.

## Checks

`GOWORK=off GOFLAGS=-mod=readonly make check` before any commit, per
`AGENTS.md`; changelog, commit and PR as the `release` skill says.
