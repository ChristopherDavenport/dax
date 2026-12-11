# Choosing models: the recorded model wins, and a sub-agent takes any model

Status: draft for review (2026-12-09). Nothing built. The first of two
proposals; the second, [subagent-sessions.md](subagent-sessions.md),
waits on a prototype and on this one.

Repositories: dax alone. No sibling release.

## The problem

The need that started this: a review pass on another model. A
sub-agent cannot be given one.

- **The main model** is set by `model` / `--model` and changed with
  `/model <name>` (`commands.go:266` → `Session.SetModel`,
  `agent/agent.go:1815`). The change is recorded: the next run writes a
  `config` delta with the new `model`. When a session is resumed, the
  model the process runs with wins over the recorded one
  (`agent/agent.go:928`, `:1116`; `agent/names_test.go:45` asserts it).
- **The sub-agent model** is `subagent_model`, read once at start into
  `agents.Options.Model` (`dax.go:188`, `ext/agents/agents.go:110`).
  Nothing changes it during a session, nothing records it in the
  parent, and `extension.Env` has no getter for it (`Env.Live` returns
  the main model and `/think` alone, `agent/extension.go:472`).
- **`task`** takes `model: subagent|main` and refuses any other value
  (`ext/agents/task.go:41`, `:98-105`). **`explore`** takes no model:
  always the sub-agent model, in 10 turns
  (`ext/agents/agents.go:130-163`).
- **A child out of turns returns nothing.** Its call fails with
  "stopped (max_turns) without a final answer"
  (`agentturn/tools/agent/agent.go:1245`), and what it read is lost.
  Both explores of the session that wrote this ended so, after 30
  seconds.

## Decisions (the user, 2026-12-09)

- **The recorded model wins** on resume, main and sub-agent alike, over
  the config file. To change it, change it again.
- **`model` takes `subagent`, `main`, or a model id as the provider
  spells it.** No table of roles per provider ("doesn't scale").
- **`model` and `context` are independent** arguments.

## The proposal

### 1. The recorded model wins

On every resume path, read the recorded model and put it in force; the
config gives only a new session's model.

- `resumed()` (`agent/agent.go:1637`): read the leaf's
  `Context().Settings.Model` and, when set and different,
  `SetModel(recorded)`, before `resumedContext` (`:1679`), so the
  context is sized once for the model in force.
- `Reopen` (`agent/reopen.go:92-104`) calls `resumed(id)` and then
  `SetModel` with the live model, which would undo it: with an id, it
  skips that `SetModel`.
- **The served `continue-from` command** moves the head without
  `resumed()` (`serve.go:618-629`): it takes the model recorded at the
  entry it moves to.
- **Plan mode.** The model to put back when plan mode is left
  (`modes.before`, `agent/mode.go:51-54`) is in memory alone, and the
  `dax.mode` entry is written (`mode.go:268-279`) but never read: a
  resume starts in the process's mode. The mode entry gains the model it
  replaced; a resume reads the last one, and a session recorded in plan
  mode on `plan_model` and resumed outside it runs the replaced model,
  not `plan_model`.
- **The meter** is priced at open for the configured model
  (`agent/limits.go:39-48`); under `max_cost` the recorded model is
  checked for a price when it is put in force, and a resume onto an
  unpriced model fails with the price error, before anything spends.
- **The provider is recorded** too: `dax:provider` in the header
  (nothing records it today, `agent/identity.go`). A model id means
  nothing to another provider, so a resume under a different provider
  than the one recorded is refused, naming both, unless the resume
  names a model itself (open question 1).
- **An outside A2A caller's conversation** is not changed by this. Its
  configuration is `PeerConfig()`, read once when serving starts
  (`serve_a2a.go:110`), so it runs the model in force then; with
  `dax serve --resume` that is now the recorded one. ACP `session/load`
  goes through `Reopen` (`acp.go:285`).
- `names_test.go:45` flips. New tests: a plan-mode session resumed in
  and out of plan mode; `continue-from`; a resume under another
  provider; a resume onto an unpriced model under `max_cost`.

### 2. The sub-agent model is recorded and settable

- **Recorded in the parent** as `dax:subagent_model`: a header member
  when the session starts, a `custom` entry, `ns` `dax`, when it
  changes. Not a dotted member: it shapes the children's requests, not
  the session's own, and RFC 0001 reserves `<slug>.<name>` for settings
  that change the session's own requests
  (`agentsession/docs/rfcs/0001-agent-session-format.md:267-282`). Each
  child's `config` records the model it ran.
- **Recorded wins**, as section 1: read from the last such entry, else
  the header.
- **`extension.Env` gets the live sub-agent model**: `Env.Live` grows to
  return it (or a `SubagentLive()` beside it), held on `Session` beside
  `live.main`; `agents.Options.Model` becomes the starting value. Every
  extension reads it the same way; the memory pass, which takes the
  main model unless its own is set (`ext/memory/pass.go:263-266`), is
  unchanged.
- **`/model subagent <name>`** sets it. Idle-only, as `/model` is; the
  served `model` command (`serve.go:578-590`) has no idle check today
  and gains one with the new form. It is a session command, not config:
  `subagent_model` stays refused in the project layer
  (`internal/config/config.go:1134`).

### 3. Any model id on `task` and `explore`

- **`model`** on both tools: `subagent` (default), `main`, or an id in
  the provider's spelling. The description names the live main and
  sub-agent models, so the model sees how the provider spells an id.
  Reasoning effort is fitted to the id as today
  (`ext/agents/agents.go:120-124`).
- **No list is needed first.** An id the provider does not know fails
  the child's first request with the provider's own error, at once and
  at no cost. Listing is section 6, later.
- **A facts claim, and an ask.** A rule cannot name `task(model:…)`
  today: neither tool claims facts, and dax-agents ships only
  `Allow: explore, task` (`ext/agents/agents.go:75`). Each tool claims
  itself and, for an id other than the two configured models, a call
  `task_model {model}`, which dax-agents' rules ask about, since it can
  raise spend; a user's rule allows a model by name. With the policy
  test AGENTS.md requires. The call is decided before the child
  starts, so a background call's ask is asked of the person in the
  parent, never from inside a child with no front
  (`ext/agents/background.go:160-166`).
- **A price per call.** Under `max_cost` a call to a model with no
  price sets `meter.unpriced`, and every later check fails for the rest
  of the session (`agent/limits.go:64-85`); only the configured models
  are checked at start (`cli.go:637-642`). A sub-agent call naming a
  model is refused before it starts when the model has no price, through
  a check `Env` offers; `unpriced` stays for a model the session reached
  anyway.

### 4. Another provider, in process

A child's configuration carries its own streamer as well as its model
name (`Model` and `ModelName`, `ext/agents/task.go:75-76`). So a model
the session's provider cannot reach needs no second process:
`model: "profile:id"` names one of the user's config files (the
`--config` profiles: `claude.json`, `research.json`), dax builds that
file's provider through `internal/provider` (`New`,
`internal/provider/provider.go:191`) once and keeps it, and the child
runs on it under the session's policy, meter and store.

- User config files only; a project file names no profile.
- The profile's keys are read as that file says, from the environment,
  as the session's own are.
- Priced and asked about as section 3: the claim carries the profile.

It follows section 3 and is separate from it.

### 5. A child out of turns answers

A child that reaches its last turn is told so and answers with what it
has, instead of failing with nothing.

- dax-only first: the child's `BeforeTurn` (`Env.ChildBeforeTurn`,
  `agent/extension.go:437`) returns items; on the last turn it adds a
  developer note: this is the last turn, call no tool, answer now with
  what you found and say what is unfinished.
- If a child still ends without an answer, the call's error carries the
  child's last text, where today it carries only the cause
  (`agentturn/tools/agent/agent.go:1245`). That part is agentturn's and
  can follow.
- `explore`'s 10 turns rise to 20; whether `explore` stays is
  [subagent-sessions.md](subagent-sessions.md)'s measurement.

### 6. Listing models (later)

`/model` with no argument lists the provider's models. Nothing lists
today: `internal/modelinfo` describes one model by id (`Describe`,
`vendors.go:34`, `:78`, `:126`, `:193`). A `Lister` beside `Describer`:
anthropic and gemini through their SDKs, openrouter's `/models`,
ollama's `/api/tags`, claude-cli its aliases. With it, an unknown id on
`task` is refused with the list rather than by the provider. Nothing
above waits on it.

## Order

1. Sections 1 and 2: the recorded model wins; the sub-agent model
   recorded, on `Env`, settable.
2. Section 5: the last-turn note. Independent; it can go first.
3. Section 3: any id, the claim and its ask, the per-call price.
4. Section 4: `profile:id`.
5. Section 6: listing.

Each is a pull request of its own with its README and CHANGELOG lines.

## Open questions

1. **A model named with the resume.** Recorded wins over the config
   file. Is `--model` given on the command line with `--resume` "changing
   it again", so it wins, with the config file's value never doing so?
   Recommended: yes, and it is the way out of a resume under another
   provider.
2. **The ask for a model**: one subject for any unconfigured model, or
   should a model cheaper than the session's main model be allowed
   without asking? Recommended: one subject; a user's rule allows what
   they use.
