# A model catalogue: named models, each with its provider and its use

Status: draft for review (2026-12-11). Nothing built.

Repositories: dax; open-responses (stage 1, a release dax waits on for
switching the main model across providers). No agentkit or agentturn
change in the recommended shape.

Replaces section 4 of [subagent-models.md](subagent-models.md) (a
`profile:id` model reference) and changes its section 2 (the
sub-agent model becomes the default entry).

## The problem

- **Which model to use for what is nowhere.** `task` and
  `peer_create` take `model: subagent | main | <id>`, and the guidance
  is one fixed sentence (`ext/agents/task.go:39`). The person's view of
  what each model is for (a cheap one for reading, the main one for
  judgement, a second one for a review) can only be written in
  `~/.dax/AGENTS.md`, which every config shares, so it can name roles
  but no model.
- **One provider per session.** The provider is built once
  (`cli.go:375`); `/model` and a sub-agent's `model` change only the
  id sent (`agent/agent.go:1885-1901`, `ext/agents/model.go:102-118`).
  The user keeps four config files (claude-cli, anthropic, ollama,
  openrouter) and picks one at start. A sub-agent on a local model
  while the main runs on Claude cannot be had.
- **A model the user chose still asks.** Any id other than the two
  configured ones claims `task_model` and asks
  (`ext/agents/model.go:126-146`), even when the user named it in their
  own config.
- **A session is pinned to its provider on resume.** `dax:provider`
  in the header refuses a resume under another (`agent/recorded.go:108-113`).

## Decisions (the user, 2026-12-11)

- A config field, not AGENTS.md text: named entries, each saying what
  it is for.
- **Each entry carries its provider** (and connection), so `task`,
  `peer_create` and `/model` can move between providers by name.
- **A listed entry runs without asking.**
- **A raw id outside the list is still accepted, and asks first** (the
  `task_model` rule as today), in case a model is applied by hand.
- **No `subagent` role.** `main` stays (the model running now).
  **`default_model`** names the entry a call that names none gets.
- **Switching the main model across providers is in scope**, sized
  first (below): the whole prefix is rebuilt from the record each
  request, so it is reachable.

## The proposal

### 1. Config

```json
"models": {
  "opus":  {"provider": "claude-cli", "model": "claude-opus-5-5",
            "use": "design and API decisions, review, unclear failures"},
  "haiku": {"provider": "claude-cli", "model": "haiku",
            "use": "searches, reading many files, routine edits with a complete brief"},
  "glm":   {"provider": "openrouter", "model": "z-ai/glm-5.3-flash",
            "api_key_env": "OPENROUTER_API_KEY", "use": "bulk summarising"},
  "local": {"provider": "ollama", "model": "qwen3.5:9b",
            "use": "work whose content must not leave the machine"}
},
"model": "opus",
"default_model": "haiku"
```

- An entry: `provider`, `model`, `use`, and the connection fields the
  top level has today (`base_url`, `api_key_env`, `api_key_command`,
  `api_key_login`, `headers`, cache TTL), `effort`, `think`, and an
  optional `context_window`. Validated per entry by the function the
  top level's checks move into (`internal/config/config.go:1150-1175`,
  `2978-3019`).
- `model`, `plan_model`, `act_model` and `default_model` name an entry,
  or, with no `models`, a model id of the top-level provider as today:
  the top-level `provider`/`model`/`subagent_model` are the one-entry
  shorthand, so every existing config keeps working. `subagent_model`
  is read as `default_model` and logged as renamed.
- **Ids unique per connection.** Two entries may share a provider and
  an id only with the same connection (an entry per effort, say);
  the same id on two connections is refused. The router (section 3),
  agentturn's reasoning omission by model name
  (`agentturn/agent.go:438-448`) and the price lookup all key on the
  id, and all three are then right.
- User layer only: `models` and `default_model` join the project
  refusals (`config.go:1176-1193`); an entry carries a key command.
- Every entry's key variable joins `Settings.Credentials()`
  (`config.go:3217`) and the tools' scrubbed environment
  (`cli.go:502`).
- Prices: looked up by the entry's id as today; an entry may carry
  `price` to override the table (an OpenRouter id like
  `anthropic/claude-…` falls back to the bare Claude price today,
  `agenteval/price/price.go:126-130`).
- README table lines, precedence tests.

### 2. What the model sees and what asks

- `task`'s and `peer_create`'s `model` description lists the entries:
  name, provider, use, the default marked, then `main`, then "or a
  model id, which asks the user". It replaces `spelled`
  (`ext/agents/model.go:46`). Fixed at assembly, as today; no prompt
  part added.
- `configured` (`model.go:86`) counts `main`, every entry name and
  every entry's id: no `task_model` claim. Anything else claims it and
  asks, unchanged.
- A name that is both an entry and an id of another provider is the
  entry.

### 3. Sub-agents and peers on another provider (medium, dax only)

- `internal/provider` / `cli.go`: a `provider.Model` per connection,
  built **lazily** on first use (claude-cli checks its login and starts
  processes; a key command runs), cached, closed at exit, each wrapped
  in its own `modelinfo` describer.
- **One routing streamer** as `Options.Streamer`: it sends each request
  by `req.Model` to its entry's streamer, the main provider for an id
  no entry names. Recommended over an agentkit setter: the meter
  (`agent.go:964`), the image filter, compaction (captured at
  `agentkit/kit.go:1829-1833`) and `fork` (`ForkConfig(k.Config())`)
  all keep working unchanged, and the kit rule holds (a product could
  build the same `Config` by hand). Ids unique per connection make the
  route unambiguous.
- `Fit`, `TakesImages` and the window pick by entry
  (`cli.go:602-604`, `631-635`, `738-749`).
- `ext/agents/model.go` `pick`: an entry name resolves to its id and
  effort; `peer.go` and `ext/a2a/peers.go` keep the entry name in the
  peer's definition (it keeps `Model` as given already, so resume
  re-resolves it).
- A child records its entry beside its model (`dax` custom entry, the
  `subagent.go:58-97` precedent).

### 4. Switching the main model across providers (large)

dax side:
- `/model <entry>`, the served `model` command and plan mode take
  entry names; with the router, `setModel` stays an id change.
- **Record the entry at start and at each change** (header member and
  a `dax` custom entry), resolve it on resume against the current
  config; the `dax:provider` refusal becomes "the recorded entry is not
  configured" (error naming it). A record with no entry member keeps
  today's header rule.
- The meter's `seed` prices each response by its recorded entry
  (`agent/limits.go:162-199`).
- `InstructionRefresh` takes one cache TTL from the start provider
  (`cli.go:650`): use the shortest across entries, or the live one.

History across providers. Every adapter rebuilds the request from the
input items each time; claude-cli rewrites a history it did not
produce as a fresh CLI session (`claudecli.go:628-661`, `synth.go`).
What breaks, all in open-responses:
1. **`claudecli.*` items reach the next provider.** claude-cli writes
   `claudecli.session`, `claudecli.rate_limit` and
   `claudecli.compact_boundary` into the transcript; agentturn's
   default filter drops only types with `:` (`agentturn/config.go:805`);
   the anthropic and gemini adapters refuse an unknown type
   (`providers/anthropic/request.go:100`, `:655`; gemini
   `request.go:66`, `:656-661`) and `ClientAdapter` forwards it
   (`clientadapter.go:85`). Fix: add `claudecli.` to each adapter's
   other-provider slugs (and `docs/extensions.md:213`), or skip any
   slugged type not the adapter's own. **Blocks moving off claude-cli.**
2. **Reasoning with no issuer reaches Claude.** `ClientAdapter`
   (openrouter, ollama, openai) stamps no issuer, and the anthropic
   adapter replays unstamped reasoning with `encrypted_content` as a
   thinking block (`anthropic/request.go:737-739`), which Claude
   refuses. Fix: stamp an issuer in `ClientAdapter`. (With ids unique
   per connection, agentturn already leaves out another model's
   reasoning, so this matters for records made before the attribution
   and for the openresponses pass-through provider.)
3. **Claude signatures are not checked against model or login**:
   claude-cli's thinking (subscription) could be replayed to the API.
   Same-id-two-connections is refused by section 1, which closes the
   case dax can reach; an issuer of `anthropic/<model>` would close it
   in the adapter.
4. **OpenAI `rs_…` reasoning ids under `store:false`** may answer
   "item not found". Untested; fix in `ClientAdapter.prepare`.

Costs of a switch, to say in `/model`'s reply: no cache on the new
provider; Gemini 3 drops earlier reasoning; claude-cli loses
non-inline images and files.

## Stages

1. open-responses: `claudecli.` among the other-provider slugs in every
   adapter; `ClientAdapter` stamps an issuer. A release.
2. dax: `models`, `default_model`, entries in `task`/`peer_create`,
   listed entries unasked, lazy per-connection providers, the router,
   per-entry modelinfo and prices. No sibling release needed.
3. dax: `/model <entry>` across providers, entry recorded per change,
   resume by entry, after stage 1's release. A live run per provider
   pair the user uses (claude-cli ↔ anthropic, claude-cli → openrouter,
   → ollama, and back).

## Open questions

1. `use` required on every entry, or optional with no line in the
   description?
2. `subagent_model` read as `default_model` with a log line, or
   refused with a message naming the new field?
3. `/model subagent <name>` and the recorded `dax:subagent_model`:
   become `/model default <entry>` and a recorded default entry?
4. With no `default_model` and `models` given: the entry `model`
   names (the main), or refuse at start?
5. Two claude-cli connections in one process share
   `~/.dax/claude-cli`: untested; allow one claude-cli connection
   until it is?
6. An A2A caller's conversation after `/model`: which entry it runs on
   (not checked).
