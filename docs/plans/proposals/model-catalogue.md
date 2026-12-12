# A model catalogue: named models, each with its provider and its use

Status: stages 1 and 2 shipped (openresponses v0.0.24 with
claude-cli-openresponses-provider v0.0.4; dax v0.0.73). Stage 3 built
on branch `model-switch` (2026-12-12): `/model <entry>` across
providers, the entry and provider recorded per change and resumed by,
A2A callers by the prompt cache, instruction refresh by the shortest
lifetime among the entries.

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
- **No roles.** Neither `subagent` nor `main` is a value of `model`:
  the primary's model is not offered to a side unit; to use it there,
  list it in `models`. **`subagent_default`** names the entry a call that
  names none gets.
- **`fork` stays**, always: it is the primary continued, on the
  primary's model, not a side unit.
- **Switching the main model across providers is in scope**, sized
  first (below): the whole prefix is rebuilt from the record each
  request, so it is reachable.
- **`use` is required** on every entry: an entry with no use gives the
  model no guidance.
- **`subagent_model` is refused** once `models` exists, with a message
  naming `subagent_default`.
- **No `subagent_default`, no sub-agents**: the session does not use
  sub-agents.
- **The primary unit and side units.** The main model is the primary
  unit; sub-agents and created peers are side units, and the primary
  should almost never run a side unit directly. So with neither
  `models` nor a default (`subagent_default`, or `subagent_model` in the
  shorthand), only the primary exists and the delegation tools are
  withdrawn: no `task`, no `peer_create`, no `/model subagent`. The
  primary keeps its own tools.
- **Several claude-cli connections**: find out whether they can run
  side by side (answered in section 5: one instance serves them all).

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
"subagent_default": "haiku"
```

- An entry: `provider`, `model`, `use` (required, non-empty), and the connection fields the
  top level has today (`base_url`, `api_key_env`, `api_key_command`,
  `api_key_login`, `headers`, cache TTL), `effort`, `think`, and an
  optional `context_window`. Validated per entry by the function the
  top level's checks move into (`internal/config/config.go:1150-1175`,
  `2978-3019`).
- `model`, `plan_model`, `act_model` and `subagent_default` name an entry,
  or, with no `models`, a model id of the top-level provider as today:
  the top-level `provider`/`model` are the one-entry shorthand, and a
  config with no `models` keeps `subagent_model` as today, so every
  existing config keeps working. Beside `models`, `subagent_model` is
  refused: "subagent_model: name an entry in subagent_default".
- **No default: no side units.** With no `subagent_default` (or, with no
  `models`, no `subagent_model`), `task`, `peer_create` and
  `/model subagent` are withdrawn; configured peers stay (they are the
  user's own agents, not side units of the primary model). Today a
  config with no `subagent_model` runs sub-agents on the main model
  (`ext/agents/agents.go:146-155`); that changes, so it gets a
  `Changed:` line.
- **Ids unique per connection.** Two entries may share a provider and
  an id only with the same connection (an entry per effort, say);
  the same id on two connections is refused. The router (section 3),
  agentturn's reasoning omission by model name
  (`agentturn/agent.go:438-448`) and the price lookup all key on the
  id, and all three are then right.
- User layer only: `models` and `subagent_default` join the project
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
  name, provider, use, the default marked, then "or a model id, which
  asks the user". No `main`, no `subagent`: the primary's model is
  not offered to a side unit. To run side units on it, list it as an
  entry. It replaces `spelled` (`ext/agents/model.go:46`). Fixed at
  assembly, as today; no prompt part added.
- `configured` (`model.go:86`) counts every entry name and every
  entry's id (in the shorthand, `subagent_model`): no `task_model`
  claim. Anything else claims it and asks, the primary's id included
  unless it is listed. `main` and `subagent` as values are refused,
  naming the entries (a `Changed:` line). A created peer recorded
  before with `model: "main"` or `"subagent"` is restored on the
  model its definition resolved to (`ResolvedModel`,
  `ext/a2a/peers.go:94-97`), not refused.
- `fork` is the primary continued, on the primary's model, and stays
  whatever the catalogue holds; it takes no `model`.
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
- **An A2A caller's conversation after `/model`** (user, 2026-12-11):
  it goes on with the model it was running, unless the prefix rules
  apply: the model is part of the prefix, so it moves only when the
  conversation's cache is cold, as instructions do under
  `instruction_refresh: when_cold`. Today `dax serve --a2a` takes
  `PeerConfig` once at start (`serve_a2a.go:110`) and every caller
  conversation stays on the start model for good (`agent/window.go:50`,
  `pinCaller`), new ones included. Change: each conversation records
  its model (it does: its own session, `OpenPeer`); a run whose
  conversation is cold, or a new conversation, takes the primary's
  model now; a warm one keeps its own. The fold budget follows the
  model each conversation runs (`pinCaller` per conversation, not one
  for all callers).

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

### 5. Several claude-cli entries (found out 2026-12-11)

- **One instance serves them all.** A claude-cli instance takes the
  model per request (`--model`, or `set_model` on a live process,
  `claude-cli-openresponses-provider/settings.go:192-217`), effort and
  thinking too, and keeps one conversation per host session id
  (`claudecli.go:516`), so the main model and children already run side
  by side on one instance (`provider.go:395-397`). dax gives claude-cli
  no connection settings (`claudecliCheck` refuses key, URL, headers;
  cache TTL refused), so every claude-cli entry has the same connection
  and the router sends them all to the one instance dax builds today.
- **A second instance** would only be needed for another binary or
  another login (`CLAUDE_CONFIG_DIR`, `ANTHROPIC_*`). Another login is
  out: the provider's terms rules say "No account switching, pooling or
  use on another person's behalf" (`AGENTS.md:27`, `README.md:73`).
  dax refuses a claude-cli entry with connection settings, so there is
  one claude-cli connection per process.
- **If that ever changes**, each connection gets its own directory
  (`~/.dax/claude-cli/<connection>`, `dax/internal/provider/claudecli.go:43`).
  Two instances over one directory are safe across different sessions
  (run directories are UUIDs, state is per CLI session, Close is
  scoped), but not when one session spans both: `resumable` reads every
  state file (`claudecli.go:744-750`) while `running` sees only its own
  conversations (`:914-921`), so the second can `--resume` a CLI session
  the first has live.
- **The same gap exists today across processes**: `dax --resume X` in
  two processes at once can resume one CLI session twice. Fix in the
  provider, apart from this proposal: an exclusive lock per CLI session
  (`state/<sid>.lock`, taken in `launch`, released in `close`/`relaunch`,
  skipped by `resumable`) and a per-writer temp name for the state file.
  Offline test with the fake CLI: one key across two instances, the
  second does not resume the first's live session (fails today).
- **Live check (2026-12-11, Haiku, installed dax, `--bare`)**: two
  `dax --provider claude-cli --model haiku -p …` at once both answered,
  left no run directory and wrote one state file each; one session
  whose `task` named `haiku` answered through the child, with two state
  files (main and child) on one instance and no run directory left.

## Stages

1. open-responses: `claudecli.` among the other-provider slugs in every
   adapter; `ClientAdapter` stamps an issuer. A release.
2. dax: `models`, `subagent_default`, entries in `task`/`peer_create`,
   listed entries unasked, lazy per-connection providers, the router,
   per-entry modelinfo and prices. No sibling release needed.
3. dax: `/model <entry>` across providers, entry recorded per change,
   resume by entry, after stage 1's release. A live run per provider
   pair the user uses (claude-cli ↔ anthropic, claude-cli → openrouter,
   → ollama, and back).

## Open questions

Answered 2026-12-11: `use` required; `subagent_model` refused beside
`models`; no `subagent_default` means no sub-agents; several claude-cli
connections found out: one instance serves every claude-cli entry, and
a second login is ruled out by the provider's terms (section 5).

Answered too: with no default, `task`, `peer_create` and
`/model subagent` are withdrawn (the primary and side units); `fork`
stays; `main` is not offered as a model for a side unit (list the
model to use it).

Answered: the default is the **sub-agent default**, so the commands
stay as they are: `/model <entry>` sets the primary, `/model subagent
<entry>` sets the sub-agent default (`commands.go:275`), the served
`model` command keeps `for: subagent`, and `dax:subagent_model` keeps
its name, now holding an entry name. `/model subagent` is withdrawn
when there is no default.

The config field is `subagent_default`. An A2A caller's conversation
keeps its model until its cache is cold (section 4).

None open.
