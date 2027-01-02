# Changelog

All user-visible changes to dax. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project
uses [Semantic Versioning](https://semver.org/); before v1.0.0 minor
versions may break flags and the config file.

## v0.0.125 - 2027-01-02

- Fixed: where a reply of the model's was cut off part way, after it had asked for some calls (the stream failed, the provider ended it as failed, or dax was killed as it was written), the model took those calls for all it had asked for. It is now told once, after their results, that it may have asked for more and to call again what is still needed, and so is an agent dax made, in the same dax or after a restart. The terminal client shows that note as a `developer` message, above your next one.
- Fixed: an agent dax made whose run failed or was cancelled (`agent_cancel`) was told nothing of the calls it had not finished, and could run a command again that had already run. It now reads of each that it did not run, or that it may or may not have taken effect.
- Fixed: where you moved to another session and back in the same dax while an agent's run in the first had not ended, the resume could end that run in its record under it, with a command of the agent's still running. The run is left alone until it ends.
- Changed: a message to an agent whose earlier run is still writing its conversation, as after that move, is refused ("the agent NAME is still finishing earlier work, and took no message: try again later, and tell the person if it goes on being refused: a restart of dax ends it") where it ran beside it.
- Fixed: where a call's arguments had been rewritten before you were asked about it, and dax stopped between your yes and the tool getting the call, a resume could run it with the model's own. It keeps the ones you were asked about.
- Fixed: a call that has been refused is never handed to its tool, whatever is answered for it afterwards.
- Fixed: where an agent's call changed while you were asked about it, your yes could be applied to the new arguments. You are asked again, with the new ones, and your answer to the question before is not sent. The REPL says that a question on its screen is no longer asked.
- Fixed: where an agent sent the arguments of a call it asked about as anything but a string, you were asked without them. They are shown as JSON.
- Fixed: your yes to an agent's call could be sent to the agent a second time, where its question was put to you again from a late message. An answer is sent only when the agent's task, read just before, still asks about the calls you were shown.
- Fixed: an answer to an agent's question that failed on its way was said not to have been sent when it may have arrived. That is now said only where the agent was not reached.
- Dependencies: agentturn, agentturn/front/a2a and agentturn/session v0.0.74 (from v0.0.72), with the note of a cut reply and the calls a cut run leaves; a2a-mcp v0.0.10 (from v0.0.8), for the four about an agent's question; agenttool, agenttool/mcpclient and agenttool/mcpserver v0.0.56 (from v0.0.55).

## v0.0.124 - 2027-01-01

- Changed: the terminal client offers a grant on the question a sub-agent's or made agent's call puts, as the REPL and ACP did: `f` allows the call and grants what is shown, a rule or a folder, for the rest of the session. A folder holds for every agent of the session; an ordinary rule, for a sub-agent that keeps its own grants, holds for that sub-agent alone.
- Added: yes, for a folder. Where a file's name is all a read asks about, dax offers beside once to let that folder through for the session: `reading files named "secret" in app/cfg/ and the folders under it`, as `a` in the REPL and the terminal client (`f` there on a sub-agent's or made agent's question), and as an option in an ACP editor. The folder offered is the nearest one, at or above what is read, whose name has the word, else the file's own. It covers reads under it that ask for the file's own name (and, for a folder named so, for the names of folders like it), for the main agent and every agent it makes, and never a write, a `.env` or a key there, a `secrets/` folder below the one passed, a file sent from a made workspace, a rule of yours or the project's, or a caller from outside. It is not kept for the project, and `dax attach` offers none.
- Changed: public API. `extension.Extension` has a `Pass` field, of the new type `extension.Pass`, for an extension's "yes, for this folder" to its own ask; `policy` has `SourcePass` and `PassSet`; `agent.GrantOffer` has `Words` and the method `Says`; `tool` has `WorkspaceArg`, which marks a claim of a file of another workspace.
- Changed: dax asks less often about files with `secret` in their path. The word is held against the file's own name and the folders' above it, so listing or searching a folder that merely has it (`wsmcp-secrets/`) no longer asks, while a file in it still does; a folder called exactly `secret`, `secrets`, `.secret` or `.secrets` asks for itself too. Source code and documents (`go`, `py`, `ts`, `md` and the rest of the list in the README) no longer ask for the word, in those folders too. The other secret-looking names (`.env*`, `*.pem`, `id_*`, `credentials*` and the rest) ask as before, and what a box's copy leaves out has not changed. A search of a whole folder (`grep` on `cfg`) is not caught, as before. `acceptEdits` asks about the same names on a write, but for a folder whose name merely has the word, which is asked about for reads alone.
- Fixed: where two agents' calls had one call ID, the question about the first could offer, and with your yes grant, the rule made for the second's arguments. A question now offers a grant only for the call it shows.
- Fixed: with the `claude-cli` provider, a call that waited more than about five minutes for your approval, or for a tool that says nothing as it runs, was given up on by the `claude` CLI. The model was told that its outcome was unknown, while the call still waited and could run later. It is waited for now.
- Dependencies: agentconsole v0.0.49 (from v0.0.48), workspace-mcp v0.0.39 (from v0.0.37) and claude-cli-openresponses-provider v0.0.12 (from v0.0.11). dax does not use workspace-mcp's new holds and bridge yet.

## v0.0.123 - 2027-01-01

- Security: over ssh, a bash command could read `~/.bashrc` again, so a credential exported there reached it although dax keeps credentials from commands. Commands, hooks and MCP servers are no longer given `SSH_CLIENT` and `SSH2_CLIENT`; on this machine `pass_env` gives them back. With `--workspace ssh://` there is nothing to do on the remote. Where you installed the dax at the other end yourself (an `executor` command over ssh, `dax workspace`), update it too.
- Dependencies: workspace-mcp v0.0.37 (from v0.0.36).

## v0.0.122 - 2027-01-01

- Fixed: a task left running at an agent that could not be reached as a session resumed, or a made agent's command whose workspace could not be, was recorded as lost. It is left open now, said once, and a later resume looks for it again.
- Fixed: a background task's result, a message or an event that arrived while an approval waited was lost when dax stopped before you answered. It is in the record from when it arrives. Where a task ended and its result was lost all the same, a resume tells the model once that it did not reach the conversation.
- Changed: a resumed session that cannot ask for a task it left running, its workspace or server not answering, lists it as working and asks again for five minutes before it calls it lost; before, one failure ended it. `-p` waits for it as for any task, so up to five minutes; `--timeout` and an interrupt end the wait. An MCP server that does not start with the session is not asked: its tasks are recorded as lost at once, as before.
- Fixed: an agent's task no longer waits for ever where the question it had put to you was withdrawn by an older answer that arrived late.
- Fixed: `agent_create` and `agent_close` run alone in their place among a batch of calls, so a message to a new agent in the batch that made it cannot run before it exists, and an `agents` or `agent_read` call cut off by a stop is run again rather than left with its outcome unknown.
- Fixed: a call you or a rule refused, whose answer dax had not yet written when it stopped, was told to the model on a resume as one that may or may not have run. It reads that the call was refused and did not run, with the reason.
- Changed: a message to an agent whose answer follows also tells the model not to wait for it with `agent_read`, so it no longer reads the same answer twice.
- Fixed: with the `claude-cli` provider, after a compaction the model could take the provider's private directory for its working directory and run its commands there.
- Dependencies: agentturn v0.0.72 (from v0.0.70), agenttool v0.0.55 (from v0.0.53), a2a-mcp v0.0.8 (from v0.0.6) and claude-cli-openresponses-provider v0.0.11 (from v0.0.10).

## v0.0.121 - 2026-12-29

- Security: a `secret_env` value of several lines, such as a key file, passed the redaction whole. Each line of 8 bytes or more is redacted by itself now. A shorter line is not, as it would be found inside the server's own messages, and a value with no line that long is refused at the start; the white space around a line does not count. A PEM block's `BEGIN` and `END` lines are not redacted: they are no secret, every server that reads a key prints them, and a value of only such lines is refused. The same holds for a box unit's secrets.
- Changed: a subscription to an MCP server's events is one watch for the session's life. An outage of the server no longer ends it in the record and starts another: dax goes on polling, at most a minute apart, and says a failure in the same words at most once in ten minutes.
- Changed: where a subscription left off is kept in `~/.dax/mcp-events`, a file each. The first start of this version goes on from `~/.dax/mcp-events.json`, which is then not used: once each server you subscribe to has been polled you can remove it and its `.lock`. A cursor that cannot be read, or that another user could write, is said, and its events wait until it can be. If you go back to an earlier dax, it goes on from `~/.dax/mcp-events.json`, which this one does not write, so it tells you again what this one already delivered (a resumed session skips those among the last 256 in its record); without that file it starts from now.
- Security: a `deny` or `ask` rule for a bash command reaches it where another command starts it and it stands in the line. With `bash(rm:*)` denied and the rest of bash allowed, `env rm x`, `sudo rm x`, `time rm x`, `xargs rm`, `find . -exec rm {} +`, `bash -c 'rm x'` and `/bin/rm x` ran. A `Read` rule for `.env` reaches `sh -c 'cat .env'` in the same way, in a clone box too. No line asks because of this unless a rule names the command, and an allow of the line as it stands (`bash(timeout 5 go test)`) still runs it. Still out of reach: `$X x`, a script, a `trap`, and what any other program starts. A deny rule is no wall: use a box where it must hold.
- Security: a `deny` or `ask` rule for `read` reaches the file a bash line reads in more of the ways a line says it. With `read(.env)` denied, `cat .env` was refused and `cat < .env` ran, and where bash was allowed it ran without the question dax asks about `.env`. So did `$(< .env)`, `source .env`, `cat .env; pwd`, and most lines outside the auto-allowed subset that read a file with `cat`, `head`, `tail`, `grep` or git. The bash tool now runs a line with `CDPATH` empty, so a relative `cd` goes where dax read it to. Still out of reach: a file that a variable, a glob or braces (`.{env,x}`) name, `grep -r`, `find`, `git log -p`, a script (`bash .env` too), and what any other program opens, such as `sed`, `sort` or `cp`. The README says what is held. A persistent box made by an earlier dax keeps that dax, and reads a line as it did.
- Security: a `deny` or `ask` rule for `read` reaches the `grep` tool. With `read(private.txt)` denied, `cat` and `grep` of it in bash were refused, and the `grep` tool on that path ran unasked and printed its lines; only `Read(private.txt)`, which names all the file tools, stopped it. A search whose `include` is one name, such as `.env`, is a read of that file too, so it asks where reading it asks. An allow of `grep(.env)` alone no longer opens the file: allow `read(.env)`. A search from above the file still prints it.
- Changed: `memory_save` and `memory_forget` of an entry that changed since the model was shown it are refused, and the model is told to read it first. A save replaced what another session had written in the meantime.
- Changed: `memory_save` does not write an archive: it could replace a passage the model was never shown. `memory_patch`, `memory_forget` and `memory_insert` do.
- Changed: `memory_read` is always offered, to sub-agents too, and runs unasked as before. It was offered only for a scope shown as an index and when the block was left out. It adds about 200 tokens to a request's cached start.
- Changed: `conversation_search` finds what compaction took out of the conversation it is called in.
- Changed: `/memory undo` leaves an entry that was written since the pass also when it holds the same text again, and names the entries it does not put back.
- Changed: a memory pass made by an earlier dax cannot be undone, and `/memory undo` says so. The journal now says which writes were one pass, so `.dax-passes.jsonl` in `memory_dir` is no longer read or written. You can delete it. A pass asks before it changes an entry an earlier dax's pass wrote.
- Changed: do not run an earlier dax beside this one on one `memory_dir`: the earlier one still saves over an entry that changed since its model was shown it, without a word.
- Security: the memory's `journal.jsonl`, which holds every entry's text, was readable by the machine's other users where `memory_dir` let them in, which dax does not. It is private like the entries now, an older one from the next write on.
- Changed: the public API of `ext/memory`: `ArchiveScope` is gone; agentmemory's `ArchiveScope` is the same.
- Dependencies: agentmemory and `agentmemory/server`, new here, and agentkit, at the releases with `Undo`, `WithMemoryFilter` and `memorypass`. dax-memory reaches its store through agentmemory's MCP server, in this process.
- Changed: a language server you name in `language_servers` or `--language-servers` (in a box, in the box host config) starts without a question, on the first call that needs it. Naming it is the consent, and a project's config still may not name one. An `ask` rule such as `definition(language_server:start:*)`, one for each tool, brings the question back. A start of a server you did not name asks as before. An A2A caller's query starts a server you named too.
- Changed: an A2A caller's `language_server` stop or rescan asks you, and a caller's call that would end a running server to make room for another is refused.
- Changed: `definition`, `references`, `hover` and `rename` take a symbol's name alone (`Files.Rel`), and the prompt of a session with the language tools, and of the agents it makes, says to ask them before grepping for a symbol. In a trial of eight questions and edits, Haiku used them in one before and Sonnet in four; now both do wherever a symbol is asked about, with fewer searches and calls.
- Added: while a language server runs, the result of an `edit` or a `write` of a file it covers ends with the errors that were not there when the server was last looked at, those of that file first: at most ten lines, and an edit waits 3 seconds at most for them. While the project's `go.mod` or `go.work` has errors it lists none.
- Fixed: `diagnostics` with no file, called right after a command changed a file, could say there were none in a Go project. It waits until gopls has looked at the changes, 5 seconds at most, and says when it has not, and why when `go.mod` or `go.work` is broken. With the Python, TypeScript and Rust servers only the files that changed or that a call named are looked at, which it says where it finds no error, and a method is now found there by its type and name (`Square.area`).
- Changed: the language tools but `language_server` are among the tools that only look, which `agent_create` names for an investigation.
- Changed: `extension.Extension` has `Build`, a `toolset.Builder` for an extension whose tools are a library's whole set, and `Serves`, which says whether it has tools of its own to run. `ext/language` uses it in place of `Tools`, and its `Rules` ask only about a server not named.
- Dependencies: workspace-mcp v0.0.36, whose language set is version 2. A box made for the session and a directory over ssh run this dax, so there is nothing to do. A persistent box made by an earlier dax keeps that dax: where the box host config names language servers and that dax serves the older set, the place is refused, and the error says so. On an ssh machine of another system or processor, where you installed dax yourself, install this release.
- Dependencies: agentkit with `Control.TakeUp`, which takes up the tasks a session left open and ends its other background work as it resumes. dax did this itself; what it does is as before.
- Added: workspaces of one session can reach each other. `workspace_create` takes `group`: those made with the same one share a network and call each other's servers at `http://<workspace name>.internal:<port>`, on any port. A group reaches neither this machine, your network, another group nor the internet, and gives a member nothing of another's internet access. It needs `"groups": true` in your box host config, which must then be a file that no group or other can write, as one with a secret must, and the runtime `runc`. Joining asks by itself: a rule of yours that allows `workspace_create` does not cover it, and `workspace_group(site)` does. See *Workspaces* in the README.
- Changed: the public API of `ext/workspaces`: `Place`'s `Make` and `Derive` take the group, and `Maker.Limits` says whether groups are allowed.
- Dependencies: agentworkspace and workspace-mcp, whose releases with groups bring the above.
- Security: a memory pass under `auto` that asked to change an entry no pass wrote wrote it on your yes, though you had switched to `plan` or `dontAsk` meanwhile. In those modes it is refused now, and not asked about, as any call that would ask is.
- Fixed: `dax serve --a2a` lost a message a caller had sent into a working task when it was stopped before the agent read it. The conversation's next run reads it now. One sent into a task that its caller then cancels, or that fails first, goes with the task.
- Changed: the public API of `agent`: `PeerRecord` gains `Withdraw`, which takes back what an agent was sent and has not read.
- Fixed: after `dax serve --a2a` was started again, a caller could not read, answer or cancel the tasks it had, though their conversations went on. The tasks are kept with the conversations now, under `~/.dax/a2a`; one that was under way when dax stopped is failed. Conversations an older dax kept are taken over as they are. An approval sent after a restart is decided by the rules of that moment, and runs nothing without `--a2a-escalate`; before, it was refused.
- Fixed: a `dax serve --a2a` conversation whose file a disk left empty or cut short failed every message. It begins anew now: the file is kept beside it, its name ending `.unreadable` (a second one `.unreadable-2`), and what the conversation was waiting on and the link to its session go with the file.
- Fixed: what `background` left running when dax was killed ran on for ever, and the resumed session said only that the task was lost. As you resume the session, a command it left is ended, one an agent or a sub-agent of it left too, and the model is told what was done: of an agent's, the main agent, once for all of them. One whose program clears its environment (postgres, nginx, sshd) is left, and the model is told that too. A command is not ended while the dax that started it still runs. Other work an agent had left open (a message to another agent, an MCP server's task, a command in a box or over ssh) is not stopped or followed: the main agent is told of it, and it may still be running where it was sent.
- Fixed: a call an agent dax made was running when dax stopped was missing from its conversation when it went on, so it could make it again. It reads now that the call was cut off, as the main agent does, and of one that waited for your approval that it did not run.
- Changed: what a model reads of a call that was cut off while it ran says too that a command it started may still be running: one in the foreground is not ended when dax is killed, and could write after the model had looked.
- Changed: `agent_create`, `agent_close` and the list of the agents dax made are a2a-mcp's, as the other agent tools were, so another program that speaks MCP can have them without dax. What they take and what your rules decide are as before; the words of their results are a2a-mcp's.
- Changed: of two `agent_create` calls of one name, or for the last place, at once, the one that came first makes its agent and the other is refused. It was the first that failed when it took longer.
- Changed: an agent's call of a tool of a workspace that is closed is refused, and the model reads that the workspace is closed. You were asked about it first.
- Changed: the config key `peers` is `remote_agents`. The old key is an error that names the new one. `relation` in it, which did nothing any more, is an unknown field now.
- Changed: a rule of yours or a project's on a tool that is gone is an error as the session starts, which names every such rule and what to write: `agent_create` for `task`, `explore`, `fork` and `peer_create`, `agent_close` for `peer_close`, `agent_send` for `peer_send`, `agents` for `peers`, and `peer_model(X)` for `task_model(X)`. The names up to v0.0.112 (`peer_create`, `peer_close`, `peer_send`, `peers`) were read as the new ones; a rule on `task` or `fork` matched nothing, with a note at the start. A rule that "yes, always" saved does nothing, so you are asked again.
- Removed: the notes at the start about rules on `task_model` and a configured agent's bare name. A rule on a bare name matches nothing, as before; one on `task_model` is the error above.
- Changed: the public API of `extension`: `Extension.Retired` is a map, of the names of the tools that are gone to the tool a rule is to name in place of each. A rule on one is an error only where no extension of the session has a tool of the name.
- Changed: an agent you were given (`agent_create`'s `agents`) does not count against the most a conversation may make, also once you have sent to it.
- Changed: a resumed agent that worked in a copy of the place, had `main` or `subagent` as its model, or was given a tool by its old name is not run. The model and you read that an older dax made it; its session is still readable, and once it is closed its name is free. Every other agent of an older session goes on.
- Removed: the drawings of `task`, `fork`, `explore`, `peer_create`, `peer_close`, `peer_send` and `peers` calls, and of a configured agent's own tool of before v0.0.71. Sessions that hold them open, and those calls are drawn as raw text. Over ACP, a loaded session's `task`, `explore`, `peer_create` and `peer_send` calls are of kind `other`, no longer `think`.
- Fixed: a rule that "yes, always" saved for a tool that is gone could stop every session of that project from starting. It is left out.
- Changed: the public API of `toolrender`: `Peers` and `SubAgents` are gone, and `Agents` draws the agent tools.
- Changed: the public API: `ext/tasks`' `CancelReason` is gone; the reason on the record is the same.
- Changed: `extension.NamedTask` is gone; a task whose owner knows it by other ids implements `Named` of agentturn's `tools/tasks`, whose method is the same.
- Changed: `tasks` counts, of your own tasks that ended, the last 32 it still answers for and not all there were. A task whose start is not known shows how long it runs by its owner's word, and asking for an id that is not there says that the result of one that ended comes by itself. A task that another conversation of the same agent started says so in the list, and one of those that ended stands there and not in the count. Cancelling one that goes on answers `[cancelled]`, where it added that the end goes to that conversation.
- Dependencies: a2a-mcp, whose server now has `agent_create` and `agent_close`, and agentturn, whose new `tools/tasks` has the tools `tasks`, `task_output` and `task_cancel`, which were dax's own.
- Fixed: under `dax serve --a2a`, when a task of one caller, or of yours, had the same ID as a running task of another, it was not kept: `tasks` did not list it and `task_output` and `task_cancel` did not find it, and a task another agent left running was not listed when its ID was one of yours. Each caller has its own now, and both are listed.
- Changed: the reason a cancelled task of an agent has on the record, and in what the model is told of it, goes on with what the agent said of its end: `cancelled: session closed: agent "ay"; task ...`. It was cut to `cancelled: session closed`.
- Dependencies: agentturn after v0.0.68 (not yet tagged). What you say with an approval, or answering a question while a run goes on, is known as yours, so compaction keeps it. A cancel that reaches `dax serve --a2a` as a task's answer is already recorded no longer reports that task as canceled. What an agent says of a cancelled task's end is one line, 300 bytes at most.
- Changed: an MCP server's command starts through workspace-mcp's `servers`, one way on this machine, in a box, over ssh and in a served workspace. What a secret holder writes to standard error is shown as it comes, no longer a line at a time; only an end that may be the start of a secret waits.
- Changed: an unset or too short `secret_env` is reported as `secret_env: secret NAME is not set`.
- Changed: `agent.Executor`'s workspace is workspace-mcp's `connect.Workspace` under dax's descriptor; its writes fail with `connect.ErrReadOnly`.
- Removed: at the start of a box session dax no longer looks for the containers a box host of v0.0.81 or older left. docs/sandbox.md says how to find and remove them.
- Changed: a box's places are made and ended through workspace-mcp's `connect.Box`, whose methods `ext/workspaces`' `Place` has now. dax's own client of them is gone. `--box` connects to the box as the executor opens, and a call's own errors are worded as the library's: "executor: ... this client does not wait for", "the server has no tool ...".
- Changed: a box unit's secrets are read at each start, given and redacted by workspace-mcp's `unit`. dax keeps a value only as long as the process that was given it, where it kept every one until the session ended. A secret with no line of 8 bytes is refused at the start: a short one was replaced inside the unit's own messages too.
- Changed: some words about box units are workspace-mcp's now: the sweep says "a dead session left" and "the next start sweeps again", and a unit started after the session's end "the set of units is closed".
- Added: `fetch_allow` in the box host config, hosts by ecosystem that the model's `fetch` may reach beside those the ecosystem ships with, such as `{"go": ["storage.example.com"]}`. None by default. A `fetch` that may have been refused at a host names it and this setting. The file must then be yours, as one with secrets.
- Changed: a box's server is made by workspace-mcp from dax's box host config. A fault of a host, a limit or the services is said after the images are ready, with the profile's name. The full words of a check's error, which the model gets as a reference, are held with dax's other warnings and no longer written over the screen.
- Changed: a box's server names itself `workspace-mcp`, not `dax`: the banner's line about where the tools act, and a message such as `the executor (workspace-mcp <version>) does not run ...`, say so. The version is still dax's.
- Changed: a unit's container has the label `io.github.christopherdavenport.workspace-mcp.box.unit=dax`. One that a killed session of an earlier dax left is not swept any more. If you have one, remove it: `docker ps -a --filter label=io.github.christopherdavenport.dax.box.unit`.
- Changed, through agentecosystem: the search for projects, for checks, language servers and a box's ecosystems, goes 12 directories down, not 4, level by level, and does not enter `testdata`.
- Added, through agentecosystem: a Node project with no lockfile gets a check, which installs offline with `npm install` first; its pass is not definitive. One with a lockfile of yarn or bun still gets none.
- Changed, through agentecosystem: a Go module with no Go file, one of several in a tree, gets no check: it could only fail.
- Changed, through agentecosystem: a check read by `go-test-json`, one of a `workspace.md` too, whose output holds no test event has failed, also where its command exited 0, and shows what was printed.
- Changed, through agentecosystem: a Python check is held to each test file reporting a test, so its pass can be definitive, and a file that reported none fails it.
- Changed, through agentecosystem: a `fetch` below the root is given the lockfiles of its directory and of those above it; a Go fetch downloads for nested modules too, 64 at most; a uv fetch brings the wheels a project's own build asks for.
- Fixed, through agentecosystem: a Node check that runs the package manager's `test` sets `CI=true`, so a script such as `react-scripts test` no longer watches until the check times out. Under it new snapshots are not written, and a test script that builds may take warnings for errors.
- Dependencies: workspace-mcp v0.0.36 (from v0.0.35), agentkit v0.0.37 (from v0.0.36), agentturn v0.0.70 (from v0.0.69), agenttool v0.0.53 (from v0.0.52), agentworkspace v0.0.35 (from v0.0.34), agentecosystem v0.0.13 (from v0.0.12), agentmemory v0.0.18 (from v0.0.17), a2a-mcp v0.0.6 (from v0.0.5), agentpolicy v0.0.26 (from v0.0.25), agentskill v0.0.16 (from v0.0.15) and claude-cli-openresponses-provider v0.0.10 (from v0.0.9).
- Fixed: when an A2A caller's task was cancelled, failed or was cut as `dax serve --a2a` stopped, the work its agent had given agents it made was not stopped. dax stopped their commands, and they went on calling their models and tools for nobody. Their tasks are cancelled with the caller's now.
- Fixed: every start of dax takes about 45 ms less, half of `dax --version`: `github.com/mattn/go-runewidth` is v0.0.34 (from v0.0.27), which fills its tables of character widths when a width is first asked for. The notes of v0.0.120 said so, but that version was not in it.
- Fixed: with the Claude CLI as the model, every request failed after `workspace_create` or `workspace_close` (`the claude CLI sent the model tools that are not this session's`).

## v0.0.120 - 2026-12-29

- Added: `compact` in your config sets the compaction budget, as `--compact` does for one start: 16384 or more, since the budget covers the instructions and the tools too, or 0 for no compaction. A project's file may not set it.
- Fixed: `/permissions` printed a rule with a line break in it as two lines, and the second could read as a rule there is not. Each rule is one line now.
- Changed: when dax refuses the allow rules in a project's `.dax/config.json`, the message names them.
- Fixed: what a library logged while the terminal client had the screen, such as a message an agent refused since it was busy, was written over the bottom of it and stayed there. Warnings and errors of that kind are held with dax's own now and shown when it exits; lines below a warning are dropped, in every front.
- Changed: `dax -p` exits 5, not 0, when `--timeout` or an interrupt ends it while it waits for background work or an agent's question after the model's answer, as the README said. `--result` then has `reason` `aborted` and the timeout as its `error`. A script that took 0 for such a run sees 5 now.
- Fixed: a run that ended well exited 1, and wrote no `--result`, when its `--trajectory` could not be written. That is said on standard error now, and the exit status and the result are the run's.
- Fixed: after `dax serve --a2a` was killed in the middle of a caller's run, the conversation went on without that turn, though its session held it. The model now reads the message, the calls and their results, and that a call which was running was cut off. If you, or another caller, also worked in that session, the turn is left out and `dax serve` says so, as the caller would read your part too. A command that ran on this machine is still not stopped by such a kill.
- Fixed: `task_cancel` and `task_output` told an agent that a task's end comes to it when another of its conversations had started the task. They say now that it does not.
- Fixed: every start of dax filled two tables of character widths, a megabyte each, whether it drew anything or not: some 45 ms, half of a start with no Windows directory on `PATH`. They are filled when a width is first asked for.
- Dependencies: `github.com/mattn/go-runewidth` v0.0.34 (from v0.0.27), which does so.
- Security: a sub-agent's call you approved and one an A2A caller approved under `--a2a-escalate` ran by the rules in force when it was asked about, though you had switched to `plan` or `dontAsk` meanwhile. The rules in force when the answer comes count now, as they do for the main agent's own calls: a call they deny does not run, approved or not, and the model is told why.
- Changed: the public API of `extension`: `Env` gains `ChildRelease`, the `BeforeRelease` of an agent whose calls `ChildPolicy` decides.
- Dependencies: agentturn, `front/a2a` and `session` v0.0.69 (from v0.0.68), whose `Config.BeforeRelease` decides a waiting call again.

## v0.0.119 - 2026-12-29

- Fixed: in a box over a folder where no ecosystem is detected, commands run with the image's PATH, so a `go`, `cargo` or `node` that the image keeps outside the system directories is found. A persistent box made before this keeps the old PATH until it is made again.
- Dependencies: every library of this project at its newest release, openresponses v0.0.28, agentturn v0.0.68, agenttool v0.0.52, agentsession v0.0.50 and workspace-mcp v0.0.35 among them. Nothing in them changes what dax does.

## v0.0.118 - 2026-12-29

- Security: a call that waited beside a question ran by the rules it was first decided under. With the question open you could switch from `acceptEdits` to `default` or `plan`, answer, and a `write` allowed only by `acceptEdits` was still made. A call you approved in plan mode ran too. The rules in force when you answer count now: a call they deny does not run, approved or not, and a waiting call they would ask you about does not run until the model calls it again and you say yes. The model is told which. A sub-agent's call is not covered yet: your yes to its question runs it, though you switched modes meanwhile.
- Security: a session resumed after your rules changed kept to the old ones for the calls that waited. A read of a project's skill file that a new `deny` covers was still served. The calls are decided again as the session opens.
- Security: a `deny` or `ask` rule for a bash command reaches that command wherever it stands in the line. With `bash(rm:*)` denied and the rest of bash allowed, `echo $(rm x)`, `(rm x)`, `if true; then rm x; fi`, `X=1 rm x` and `"rm" x; true` ran. A command after a word that may be empty is met too, so `$SUDO rm x` is denied, and so is docker's own `$DOCKER rm -f c`. Without a rule that names the command no line asks for more than it did, but for a write inside a quoted substitution (`echo "$(echo x > a)"`), which is now decided as a write.
- Security: a deny rule is still no wall. It does not reach what another command starts (`env rm x`, `command rm x`, `xargs rm`, `bash -c 'rm x'`), `/bin/rm x`, `$X x`, a script, `time rm x` alone, most of what a shell reads on its input, or a line made to mislead the parser. Use a box where it must hold.
- Changed: a bash line that cannot be read as bash is refused in every mode, with the place, as an unterminated quote was: `git log |` asked before. A few valid lines are refused with it, and the error says how to write them: `EOF)"` on one line, `$((cmd) | cmd)`, `!(cmd)`, an unquoted `<<EOF` whose text holds a lone backquote.
- Changed: a commit message given as `$(cat <<'EOF' ...)` is text, so a line of it that starts with `rm` meets no rule for `rm`.
- Fixed: through an executor over HTTP, the model can list, read, wait for and stop what `background` started. It could only start, and after eight processes no more.
- Fixed: after a restart, a file tool's call or a command with a redirect that you approved failed with "changed since it was allowed; ask again", and so did a read that waited beside it. They run now.
- Fixed: the question about a call that waited through a restart gives today's reason. A call your rules now deny is not asked about, so your next prompt goes through and the model reads the refusal, where the prompt was refused until you had answered. A call that only waited beside it does not run because you typed something else: the model reads that it did not run and may call it again.
- Fixed: "yes, always" is offered again for a call that waited through a restart.
- Fixed: a plan that waited through a restart was still put to you in a session resumed outside plan mode, where approving it did nothing. Resume with `--mode plan` to approve it.
- Changed: a PreToolUse hook of yours is asked again, as a resumed session opens, about each call that still waits for your answer. In one run of dax it is still asked once for a call.
- Changed: a task that a tool of an extension's `Tools` hands back keeps its own ID in the session, where the server gave it a fresh one that the tool's text did not name.
- Fixed: two running tasks with one ID were one in the session's list, so one of them could not be read or stopped. The later one gets a fresh ID, which the model is told. By that ID it is not found again after a restart, and the model is told it was lost.
- Dependencies: agentpolicy v0.0.24 (from v0.0.23), which decides a waiting call again when the rules have changed, and agentkit v0.0.35 (from v0.0.34), which does so for a resumed session.
- Dependencies: workspace-mcp v0.0.33 (from v0.0.31), which reads a bash line with `mvdan.cc/sh/v3` v3.15.0, new here, and whose v0.0.32 gave `background` its other actions where no call is a task.

## v0.0.117 - 2026-12-29

- Security: a rule that names an MCP server alone, `mcp__gh`, matched nothing and nothing said so: under a `deny` the server's tools were not refused, and under an `ask` with `"fallback": "allow"` they ran unasked. It is now a rule for the server's every tool, as `mcp__gh__*` is. An `allow` of that form, which did nothing before, now lets the server's tools run unasked.

## v0.0.116 - 2026-12-28

- Added: a directory of symbolic links to some of your clones is one workspace, with no second checkout. `glob` and `grep` from above a link into a `follow_links` directory search behind it, and the language servers and checks of the projects there are offered, all under the link's name. A `go.work` beside the links holds for them. See *A session over several clones* in the README.
- Changed: a directory may be in both `follow_links` and `allowed.read_roots`, which left it out of the read roots before. By its own path it is read and never written; only through a link in the project is it written.
- Fixed: with a `go.work` beside the repositories it names, every answer of the language server was marked as perhaps behind, and an edit in one repository could be missed by a question in another.
- Changed: the public API of `agent`: `ReadRootOptions` no longer takes the `follow_links` directories.
- Dependencies: workspace-mcp v0.0.31, agentecosystem v0.0.11 and agentworkspace v0.0.33, which bring the above.

## v0.0.115 - 2026-12-28

- Fixed: an agent dax made that answered just as you closed the session lost its answer: the record said that the close had cancelled its task, or nothing, and the resumed session told the model that it was cut or lost. The answer is on the record now, and the resumed session's model has it.
- Fixed: a background command that ended by itself just as you closed the session was recorded as cancelled by the close. It has its own end now, once, and the resumed session's model has its output.
- Changed: closing a session with a background command running waits for the command's end, five seconds at most, before it writes that end, which takes up to half a second longer.
- Changed: the public API of `extension`: `Env` gains `EndsWithSession`, by which an extension says which tasks of the main agent's end with the session.
- Dependencies: agentturn v0.0.67, whose agent records how a task ended as the session closed and queues its result for the resumed session.

## v0.0.114 - 2026-12-28

- Changed: sessions are written in format 0.28, and an earlier dax refuses a session this one has written to, with an error that names the format. Close every dax that still runs before you use this one, and update dax on each machine that shares the session store.
- Changed: Ctrl-X lists all that runs, agents and background work together. An agent's row says what it was asked, how long it has gone and what it is at: that it waits for your answer (these come first), the call it makes, that it is quiet, or what it said last. Enter on an agent that waits goes to its question, on background work to its call. The agents that rest are under a heading of their own.
- Fixed: a key pressed just before a question or a permission was drawn could answer it, and `A` with Enter could save a rule whose confirmation you had not seen. The first key on a question, and Enter on such a rule, count now only half a second after it is drawn.
- Fixed: a reason or note you were typing went to the next question, or to the agent as a prompt, when the question it was for went away. It goes with that question now, and a line says it was not sent.
- Fixed: in a small window the choices of a question could be under the last line and take keys all the same. They are drawn wherever they fit, with the text cut above them and Up and Down to read it. A window too small for them takes no answer, and says so where it has a line for it.
- Fixed: what an agent or a command wrote could look like the columns of a row, such as one that waits for your answer.
- Added: `shadow` in your config has two models judge the agent's calls beside the policy, and changes nothing: no verdict reaches the agent, the policy or the session's record. It is to see how good a judge would be. It is off without the block, which names both models and a token cap. The judges are sent what you type, the `AGENTS.md` files and the calls, and what they said is kept beside the session store, in `~/.dax/sessions-shadow`. Writes and edits are not judged. The judges spend your account's limits; `/session` and a line at the end say what they took.
- Added: `dax sessions shadow [id]` shows each judged call of a session, which judge said what and why, with the counts, the tokens and why the judging stopped; without an id, the sessions that were judged.
- Added: `dax sessions gc sweep` also removes what the shadow judges were sent of sessions that are gone, and says so for each session, with what it kept and why; `--dry-run` only says it. `gc` packs or sweeps their store too.
- Security: an MCP server of your config could put on the record that a call of its had reached an agent of its choosing, or write any other record there. A forged record that a skill of yours had been read was believed when the session was resumed under `--trust-skills`, and the `allowed-tools` of that skill ran unasked. dax takes no record from such a server now, only from its own.
- Added: a session's record says where an agent's words came from. A call to an agent is linked to it, by its address, task and context. For an agent dax made, what it answers and says while it works also names the entry of its own session that wrote it, and each message it was sent names the call that sent it. An agent of your config is told nothing of this.
- Fixed: the record of a compaction holds what the model that wrote the summary was sent. For a model that takes no images it named images the model was never shown, and an image of a tool other than `read` was sent to such a model.
- Fixed: in the plain front (`--front repl`), a line that came in the instant a question was being written was taken for its answer. Only a line that comes once the question is there to read is one.
- Added: `dax sessions verify` checks the request each compaction's summary was written to. One that an older dax recorded without its request cannot be checked, which it says, and is no failure.
- Added: `dax sessions trace <id> [entry]` follows a session's last answer, or an entry, back to every agent and session whose words it was made from, and says where the trail stops and why.
- Changed: the calls of an agent dax made are decided as the main agent's are. A call that needs no asking and stands before one that asks in the same response waits for the answer too, where only one after it did, and runs whatever the answer.
- Fixed: what a PreToolUse hook of yours says beside a call (`additionalContext`) reaches the model of an agent dax made too, and the record names the hook as the one who allowed or refused that agent's call.
- Changed: an agent dax made folds its conversation as yours is folded, at `--compact` or three quarters of its own model's context window, and you are told with its name. It never did, and ended at the window. What it was sent is kept word for word through every fold, as your messages are for the main agent, after a restart too.
- Fixed: the work an agent dax made had given other agents dax made went on when that agent failed. It ends with it now, as it does on a cancel. Work at a configured agent goes on there when the agent that gave it failed, and is cancelled when that agent is, both as before; a command the agent left running goes on.
- Fixed: when an agent dax made was cancelled or closed, its record never said that the work it had given another such agent had ended. It does now: dax waits for that end, for four seconds at most, before it lets go of the agent.
- Added: the end of a task of an agent dax made names the agents whose work was cancelled with it, and the configured ones where it goes on. So does `agent_close`.
- Changed: `tasks` lists what runs, the longest first, each by what it is about: the command, or the agent and the first line of what it was sent. With it come how long it has run and where it is, as the last thing the agent said and when. A task goes by the last 8 characters of its id, which `task_output` and `task_cancel` take, as they take the whole of it. Its own tasks that ended are a number; the last five whose result does not come to it, other agents' above all, are listed. An id that fits two tasks is an error that names both. `task_output` gives the ids by which `agent_send`, `agent_read` and `agent_cancel` know an agent's task, for when the result that first gave them is folded away. It was a line for each, ended ones first, with the agent's name three times and three ids. The note of what is still running reads the same.
- Changed: an agent dax makes no longer reads the files of `agents_md_global`, which are the main agent's. It still reads your `~/.dax/AGENTS.md` and the repository's files.
- Changed: `agent_create` tells the model which tools it named that are not there.
- Fixed: "yes, always" is no longer offered for a call that a PreToolUse hook of yours, or an extension's, asks about. No grant answers a hook, so it asked again all the same.
- Changed: the public API of `agent`: `Verify` returns what it checked of the responses and of the compactions, each a `Verified`, in place of a count and a list of errors. `Info.Beside` is new: what each extension spent through `extension.Env.UnmeteredModel` (`Spend`).
- Changed: the public API of `extension`: `Env` gains `AgentDefault`, `NewAgent` and `UnmeteredModel`, the session's model past its token and cost limits, and loses `SubagentTools`, `AgentsMD`, `ChildBeforeTurn` and `ChildBeforeModelCall`. `Extension` gains `Agent` and loses `SubagentTools` and `TaskWords`: a tool says what its task is about with agenttool's `ContextWithTaskAbout`. `SharedTask` gains `Args`, and `NamedTask` is new, for a task other tools know by ids of their own. `PolicyHooks` gains `Observe`, told of every verdict of the policy's.
- Changed: the public API of `ext/agents`: it gains `Options.Define`, `Made` and `Having`, and loses `Options.PeerConfig`; `Holding` takes a definition. `ext/shadow` is new, and `toolrender` gains `Tasks`.
- Dependencies: agentmonitor v0.0.2 is new: the judges, and the record of what they said.
- Dependencies: agentsession v0.0.49 (from v0.0.48) is session format 0.28, and the readers and writers of sessions move with it: agentturn, its `session` and `front/a2a` v0.0.66 (from v0.0.65), agentkit v0.0.34 (from v0.0.33), agentconsole v0.0.47 (from v0.0.46), agenteval v0.0.22 (from v0.0.21), agentredact and its `secrets` v0.0.9 (from v0.0.8).
- Dependencies: agenttool, mcpclient and mcpserver v0.0.51 (from v0.0.50), agentpolicy v0.0.23 (from v0.0.22), agentmemory v0.0.16 (from v0.0.15), a2a-mcp v0.0.4 (from v0.0.3), workspace-mcp v0.0.30 (from v0.0.29).

## v0.0.113 - 2026-12-27

- Changed: every agent is reached by the same four tools: `agents`, `agent_send`, `agent_read` and `agent_cancel`, for the agents your config names in `peers` and for those dax makes. They take the place of `peer_send` and `peers`.
- Changed: dax calls an agent it makes an agent, no longer a peer. `peer_create` is `agent_create`, whose argument `peers` is `agents`, and `peer_close` is `agent_close`. Your config stays as it is: the key is still `peers`, and `peer(<name>)`, `peer_files(<name>:<path>)` and `peer_model(<model>)` rules hold.
- Changed: a rule that names `peer_create`, `peer_close`, `peer_send` or `peers` holds for the tool that took its place, a deny above all, with its specifier too. An agent on a resumed session's record whose tools name one is given the new one. Put the new names in your prompts and `AGENTS.md`.
- Changed: a hook whose `matcher` names one of those four matches nothing now. Change it by hand: write the new name, and read the agent `agent_send` names from the argument `agent`, not `peer`.
- Changed: conversations go by the ids a result gives, not by labels. A message without an id is new work, and the agent starts fresh, where one dax made went on in its `main` conversation. `context` goes on with a conversation, and `task` answers a task's question or joins its work.
- Changed: `agents` of `agent_create` may name an agent of your config too. The new agent then reaches it, and its messages ask you as the main agent's do. It reaches none of them otherwise.
- Changed: a call an agent asks to be allowed waits until somebody can answer. Where nobody can (`-p`, a caller of `dax serve --a2a` with no view attached), it is refused at once and the agent goes on without it, where the work of one dax made ended. For an agent of your config a question you put away is a no, and "always" is not offered.
- Changed: a configured agent's task that waits on a question or an approval is no longer cancelled after 30 minutes, nor when the session closes. It stays at the agent, where a resumed session finds it again, until it is answered or somebody ends it with `agent_cancel`, which asks as a message does.
- Changed: a task that an earlier dax left running, at an agent it made or one of your config, is told as lost. The conversations of an agent dax made are kept.
- Changed: `relation` in `peers` does nothing any more, and dax says so once at the start: remove it. Interrupting a run cancels what that run sent, and closing the session cancels nothing at an agent of your config.
- Changed: a late result tells the model after how long the task ended, but not of one found again after a restart. An agent's answer reaches it up to 64 KiB, as any task's, where it was cut at 16 KiB. What an agent answers while other work of its still runs comes as an event, and the late result then only names it.
- Added: configured agents that speak A2A 1.0, or HTTP+JSON, work too, and a card that is not under a `url`'s path is read from the `url` itself.
- Changed: what you are told of an agent that could not be connected keeps the cause; the model reads one general sentence for any trouble with its card.
- Fixed: a permission asked two or more levels of agents down was cancelled at once with nobody there, where it should wait.
- Changed: the public API: `extension.Env` gains `ConnectMCP`, for an extension with an MCP server of its own. `ext/a2a` gains `AgentsTool`, `AgentSendTool`, `AgentReadTool`, `AgentCancelTool` and `Definition.Configured`, and loses `SendTool`, `ListTool`, `DefaultConversation`, `SpawnID`, `PeerTask`, `TaskNS`, `Remote.Relation`, `Subsession`, `Peer`, `Conversation` and `ConversationNS`. Gone too are `extension.LateDetails`, `LateDetailsOf` and their `Late...` constants, and `agents.LateResult`. `CreateTool` and `CloseTool` have the new names. dax-a2a claims the four old names as aliases, so an extension of yours may not have a tool of one.
- Dependencies: a2a-mcp v0.0.3 is new: A2A agents as an MCP server, with a2a-go v2.
- Dependencies: agentturn v0.0.65 (from v0.0.64), and its module `tools/a2a` is no longer used.
- Dependencies: agenttool, mcpclient and mcpserver v0.0.50 (from v0.0.49).

## v0.0.112 - 2026-12-27

- Added: an MCP server can ask you to open a page (URL mode elicitation: a sign-in, a payment), in the middle of a call or from a task. Only a server you set up may: not the workspace's own tools, where the model's commands run, nor a made workspace's. You are shown the server, the host, its message and the whole address, and dax opens nothing: yes means you will, no declines. The model is shown neither the address nor the message. Before, such a question from a configured server was cancelled. An address that is not what it looks like is refused: a user part, a space or hidden character, a host over 80 bytes, punycode, not a host name or a number read as another address, or over 4096 bytes. It is cancelled under `-p`, over ACP and for a caller of `dax serve --a2a`.
- Security: a peer created with both a `workdir` and `peers`, and without `peer_send` among its `tools`, could send another peer of the session a file your rules deny, or ask about. A path in its `files` was decided on from its working directory and read from the workspace's root: allowed to read `sub/a.txt`, it sent the root's `a.txt`. The file decided on is the one sent now. Since v0.0.109.
- Changed: the public API: `agents.PeerSpec.Beside` is new, tools a peer has beside those its creator grants it.
- Dependencies: agenttool, mcpclient and mcpserver v0.0.49 (from v0.0.48): a client can take a server's URL questions while its forms stay the model's.

## v0.0.111 - 2026-12-26

- Changed: `peer_send` always returns once the peer has the message, and what the peer says comes back by itself: its answer as the call's late result, and what it says before that as it says it. Its argument `background` is gone; a model that still sends it is not refused. A message into work that is going on is delivered there, as before.
- Added: an agent that was sent a message can say something to whoever sent it while it goes on working, with `peer_send` to the peer `sender`. Every created peer has it, also one not given `peer_send`, which reaches `sender` alone, and a conversation served by `dax serve --a2a` reaches its caller the same way. Nobody is asked about such a message, and the work on one message may send 32.
- Changed: no peer may be named `sender`. A config that names one in `peers` is refused, and one created by an earlier dax can be closed but not sent to.
- Changed: `max_subagents` counts every message to a peer being worked on, not those sent with `background` alone. The conversations of callers from outside may have four times it between them, where it was 16. `extension.Env.MaxSubagents` means the same.
- Changed: a created peer's permission waits until somebody can answer it, whatever the main agent is doing by then. `-p` asks about it until the last peer is done, also after its run ended. Under `dax serve --a2a`, a caller's peer that needs one with no view attached is refused at once; before, one asked after the peer had answered waited.
- Changed: interrupting a run cancels the work on the messages that run sent, that of a configured peer with `"relation": "peer"` too. An earlier run's goes on.
- Changed: a configured peer's `relation` matters only to a call given up while it still waits for the agent. Once the call has returned, cancelling its task cancels the agent's work for both relations.
- Changed: a configured peer's work on any message is asked for again after a restart, where that on a message sent with `background` was lost.
- Fixed: `-p` could hang on a peer's question, or never show it, and two questions at once could race for one typed line.
- Fixed: an interrupt, a cancel or a close could leave a call of a peer's own peer waiting for ever on the record.
- Changed: the public API: `agent.AnswerQuestions` is new, for a program that answers questions beyond one `Drive`; `a2a.SenderPeer` is new; and `extension.LateDetails` loses `ForegroundHint`.
- Dependencies: agentturn v0.0.64 (from v0.0.63: a call to an A2A agent can hand its task back at once, word how the task ended, and an agent can tell its caller something while it works).

## v0.0.110 - 2026-12-26

- Changed: a uv project with pytest in its `uv.lock` gets the check `python-test`, run in the project's `.venv` and judged test by test, where any Python project got a run of whatever `python` was on `PATH`, judged by its exit status. In a box its packages are installed first, offline; in a session on this machine nothing is, so run `uv sync` yourself. Other Python projects get no check, and the place statement says why. No pass is definitive yet: no list of the tests that must run is made. A persistent box made before this version keeps the check it recorded.
- Fixed: the Python language server (pyright) finds the packages in the project's `.venv`, answers its first `references` and `rename` for the whole project, and sees a file just made. Starting it runs the project's `.venv/bin/python`.
- Fixed: a `fetch` in a uv project keeps the packages of every extra and dependency group, and a Python check whose install lacks a package says that a `fetch` brings it.
- Changed: a check in a session on this machine says when a box would install the project's packages first, and with which command.
- Dependencies: workspace-mcp v0.0.29 (from v0.0.28) and agentecosystem v0.0.10 (from v0.0.9).

## v0.0.109 - 2026-12-25

- Added: in a session on this machine that has checks, `check_status` with a `dir` finds the checks of a project not listed at the start, as in one repository of many. Running one asks, and a yes for the session covers that directory's check alone; `check(check:found:*)` allows them all.
- Added: with language servers on, a query of a file adds the server of that file's own project where none covers it, or only one of a project above it, so a folder of many repositories, and worktrees under one, are served. The project must be in a git repository of the workspace that does not ignore it. Starting a server asks as before.
- Changed: with more than 12 checks, `check_status` gives in full those that ran and the rest by name, and the `check` tool's text and the place statement name at most 12; `check_status` takes `dir` for the checks of one directory.
- Fixed: a language server that was stopped between the policy's decision and the call is no longer started without being asked about.
- Fixed: a check run in place is of the repository its commands run in, not of the directory the session was started in. In a folder of several repositories a run now says which tree it was of, and an edit in a nested repository is no longer reported as `tree_is_run: true`.
- Fixed: a peer that works in a directory has the `dir` it gives `check_status` read from there, not from the root.
- Changed: the public API: `boxcheck.Local` gains `Find`, and holds a lock, so it is no longer copied by value.
- Added: `peer_send` takes `files`, up to 10 paths the sender can read, sent beside the message to any peer: text up to 1 MiB each, images up to 5 MiB, 8 MiB in all, and 1 MiB a file where files are read through a server (a box, `--executor`, ssh, a made workspace). A file reached through a link is refused. `read`'s asks and denies hold each, and to a configured peer each asks apart from messages, as `peer_files(<peer>:<path>)` (`peer_files(<peer>:*)` for every file). A peer in a made workspace sends that workspace's files.
- Fixed: a run that a background task's result started and that ended asking could end `-p` with "agent is already running" when the answer was already there, as with piped input. ACP waited the same way.
- Changed: a task's late result keeps its text parts, a file in a peer's answer among them, apart with a blank line.
- Changed: the public API: `extension.Workspaces` gains `Files`, a read-only view of a made workspace's files (a program that implements it itself must add it).
- Dependencies: workspace-mcp v0.0.28 (from v0.0.27), agentecosystem v0.0.9 (from v0.0.8) and agentworkspace v0.0.32 (from v0.0.31), which go together: agentworkspace names no language any more, and what it knew of them is agentecosystem's.
- Dependencies: agentturn v0.0.63 (from v0.0.62: a message to an A2A agent can carry files; a text file, a caller's or an answer's, reaches the model as text between lines that name it and say it is not the sender's words; and reading a task no longer brings back every file sent to it).

## v0.0.108 - 2026-12-25

- Added: `peer_create` takes `peers`, names of peers the creator made, so that the new peer may talk to them: it gets `peer_send` and `peers` (with which it also reaches your configured peers), and a peer like each of its own, with the original's instructions, model, tools and workspace, built when first sent to. The creator's conversations with the original stay its own. The creator must hold `peer_send` itself.
- Changed: the public API: `a2a.Definition` gains `Handed`, the peers handed on to the peer.
- Added: `peer_create` takes `events`, event types of your `mcp_servers` events blocks, as `server/type`, that wake the peer. Its message's task stays open while it watches, what it answers to an event reaches its creator as a report, and cancelling that task ends the watching: until then the peer is still working to `peer_close`. The main agent is woken by the same events too, since it watches what your config names.
- Added: watching peers are woken about 32 times for each time you write, all of them together, counting every run of their tasks after the first, whatever started it. The 32nd ends all watching; what was already queued may still run, and a message sent after you next write has a peer watch again.
- Added: `peers` lists the event types the reader may give a peer, and what wakes each peer.
- Changed: what `/follow` queues is recorded as your words, as a typed line is, so a compaction keeps it.
- Added: a failed `peer_send` says that a command the peer left running goes on.
- Changed: some of what a model or you read of peers says less of the protocol they run over: a refusal, and a question an attached view is asked, say "caller from outside"; a peer's report is headed `[Event from the peer "<name>", task "<id>", at …]` and lists its files and data a line each; why a configured peer is not offered is said to the model in plain words with no URL; and `-p` and the REPL say `[waiting for an answer: …]`.
- Changed: the public API: `extension.FramedEvent` gains `From`, the words for where an event came from in place of its tool, call, type and ID (the call stays where there is no task).
- Changed: the public API: `extension.Env` gains `EventTypes`, `WatchEvents` and `PersonPrompts` (a program that implements `Env` itself must add them), and `a2a.Definition` gains `Events`.
- Dependencies: agentturn v0.0.62 (from v0.0.60: an A2A task stays open while its agent watches an event source, and the watches of an agent can be ended together with a reason; what a message to a peer failed on is said in plain words and without the peer's address, whose query may hold a credential; a configured peer whose connection drops is followed to the end of its task, and any A2A agent's answers during one arrive as reports; and a cancelled message to a created peer no longer reads as finished).
- Added: a Rust project gets the check `rust-test`, judged test by test, and rust-analyzer as its language server. A Node project with a lockfile of npm's or pnpm's gets `typescript-test`, which reads what vitest, jest or `node --test` reports, where it was the exit status of `npm test`; one with no lockfile or no test script gets no check, and the place statement says why. TypeScript and JavaScript get `typescript-language-server`. In a box the image needs the tools, and a Node project's packages come from this machine's cache or a `fetch` into the box, offline. In a session on this machine the check may run the project's `build` or `pretest` script, which writes its own `dist`. The place statement of a session on this machine also says when the search for projects stopped short.
- Changed: a box that is opened again, and a peer's copy of one, run the checks recorded when the box was first made, not ones read from files an agent may have changed. A check whose project marker is gone stays a check, where the return called it missing, and a project added since gets none and is named. A persistent box made before this version has its checks read from its own files, and no pass of one is definitive until you return it and make it again.
- Fixed: a check whose build failed says that first, and tests that then did not run no longer read as missing; a failure that is no test's is named by its package.
- Fixed: a test file that a check's build step changed is put back before the tests run.
- Changed: the public API: `agent.Options` gains `PlaceNotes`.
- Fixed: a `--box` session over a folder whose projects are below its root gets their ecosystems: the caches, the offline variables and the registries `fetch` may reach, as for a project at the root. A manifest in a `testdata` or example directory counts too. dax says at start which it found and by which files, and the place statement of a session on this machine names them. A persistent box keeps the ecosystems it was first made with: return it and make it again to get them.
- Fixed: a command in a box gives its output and its errors in the order written.
- Fixed: a package fetched into a box reaches its checks and the copies peers get, and an offline `pnpm install` after a fetch finds what it needs on pnpm 10 and earlier; on pnpm 11 and later it cannot succeed yet.
- Security: a project's own files can no longer make a pnpm fetch run dependencies' build scripts or another pnpm, or load a global pnpmfile.
- Dependencies: agentecosystem v0.0.8 (from v0.0.5), workspace-mcp v0.0.27 (from v0.0.24), agentworkspace v0.0.31 (from v0.0.30).
- Dependencies: claude-cli-openresponses-provider v0.0.8 (from v0.0.7: a response names the model that answered it, not the one asked for, and a `claudecli.model_fallback` item says when Claude Code switched models, from which to which and why).

## v0.0.107 - 2026-12-24

- Fixed: a session resumed with a changed tool set could leave a created peer's conversation refusing every message ("task is waiting on 1 tool call(s)"), where it was cut off in a call of a tool the peer no longer has.
- Added: `workspace_create`, `workspaces` and `workspace_close`. The main agent makes a workspace, a copy in a container that is an MCP server of the session (`mcp__<name>__*`), and closing it brings the work back as git branches.
- Added: approving a `workspace_create` allows every tool in that workspace for the session, `fetch` included. Your deny and ask rules still hold, and a rule for `bash` does not cover `mcp__<name>__bash`: name that, or `mcp__*__bash`.
- Added: `workspaces` in your own config offers these tools in a session on this machine, off by default. A `--box` session always has them.
- Added: `peer_create` takes `workspace`: the peer works in that workspace, with its coding and check tools.
- Added: a peer given `workspace_create` makes workspaces of its own, which the main agent and other peers are not told of. `peer_close` closes what the peer and its peers made, in every mode, bringing the work back and dropping none. A resumed peer goes on without the workspace tools it was named.
- Removed: `peer_create`'s `place`, and with it `place: clone`, `bring` and `derived`: make a workspace and give it to the peer. `place: clone` copied the box; in a `--box` session name the box's workspace in `from` to copy the box, since `from` left out copies your directory.
- Changed: a resumed session does not build again a peer an earlier dax gave a copy (`place: clone`). It takes no message, `peer_close` frees its name, and later `dax --box` runs land what work is left in its copy as branches.
- Changed: `peers_max` is the most workspaces open at once, and the most copies of a box or of a workspace the box server holds at once.
- Fixed: a peer could not be given a tool of an MCP server added during the session, and could be given one of a server removed since.
- Changed: an MCP server an editor gives over ACP, refused for its name, is said in the words of `/mcp add`'s refusal.
- Changed: the public API: `extension.Env` gains `Workspaces` and `WorkspaceNames` (a program that implements `Env` itself must add them) and its `WithWorkspaces` takes no place cell; `extension.Workspaces`, `NewWorkspace`, `Joined`, `Holder`, `WithHolder` and `HolderFrom`, the package `ext/workspaces` and `agent.PlacedMade` are new; `agents.PeerSpec` and `a2a.Definition` gain `Workspace`, and `a2a.Definition` gains `Made`.
- Changed: the public API: removed are the package `ext/boxpeer`; `extension.Env.Places`, `Places`, `Place`, `PlaceCell`, `WithPlaceCell`, `PlaceCellFrom`, `PlaceUnavailableError` and the `PlaceState` constants; `agent.Options.PeerPlaces`, `PeerPlaces`, `PeerPlace` and `Executor.Backend`; `a2a.Options.Clones`, `PlaceShared`, `PlaceClone` and `Definition.EarlierPlaces`; and `agents.PeerSpec.Cell` and `OwnPlace`.

## v0.0.106 - 2026-12-24

- Fixed: `dax -p` and an editor's turn over ACP could end while the result of a background task was on its way to the model, which then never acted on it.
- Changed: a `--box` session in mode `clone` leaves gitignored files whose names look like a secret's (`.env*`, `*.pem`, `id_*`, `credentials*`, `*secret*` and the others a read of asks about) out of the box, and names each at the start. A program in the box that needs its `.env` does not find it. `docs/sandbox.md` lists what is not covered.
- Changed: the public API: `ext/coding` has `LooksSecret`.
- Changed: a Go check runs on the Go version the project asks for: the installed go, or the newer one its `go.mod` or `go.work` names. A project that needed a newer Go than the installed one failed before anything compiled, told as tests that did not run. On your machine go takes that version from the module cache or downloads it, checked against the checksum database; a check may now do that.
- Changed: in a box, go, the checks' and a command's, runs on the version the project names when your module cache holds it; nothing is downloaded there. Where the cache lacks it, go fails and names it: run `go` in the project on your machine once, or use an image with that version. A `toolchain` line newer than the image's Go, which was passed over, counts too.
- Dependencies: agentworkspace v0.0.30, whose place maker can leave ignored files that look like a secret out of a clone and whose go in a place follows the project's version; workspace-mcp v0.0.24 and agentecosystem v0.0.5, whose Go checks do.

## v0.0.105 - 2026-12-24

- Changed: in a `--box` session in mode `clone` the tools that act in the box (the file tools, `bash` and `background`, the check, service and language tools, `fetch`) run without asking, for the main agent, its peers and sub-agents, under any runtime and in every mode but `plan`. dax's question before reading paths that look like secrets no longer comes in a clone box either, and your ignored files such as `.env` are in the box, readable unasked (`docs/sandbox.md` lists what a box holds of yours); an ask rule of your own brings a question back for what it matches alone, since `bash` could still print the file (`sh -c 'cat .env'` under `"ask": ["Read(ci:.env)"]`). Your deny and ask rules and the project's hold, and so does a `fallback` of `deny`, under which the box changes nothing. A peer given only the tools that look can write in such a box. MCP servers and a box's units, memory, `drop_work`, `rw` boxes, executors, ssh, local sessions and A2A callers are as before, but that a caller's skill grant of one of the box's tools no longer lets it run unasked in a clone box.
- Changed: `box.confine` is removed, and a config that sets it is refused: a clone box's tools run unasked. The `--box-confine` flag is gone. A unit's tools that `units` ran unasked are asked about now; allow them with `"allow": ["mcp__<unit>__*"]`.
- Changed: what a mode switch tells the model of `default` and `acceptEdits` says that calls run or ask as the rules say, not that commands ask.
- Changed: the public API: `agent.Options.BoxConfine`, `agent.PolicyInfo.Confined`, `tool.ConfinableBash` and `tool.ConfinablePath` are removed. `policy.Settings.Box` is now the tools allowed because they act in a box, each by its name, in place of the bare asks `box.confine` added; `policy.Shipped` gains `Aliases`.
- Changed: a correction to v0.0.104, which said a later `dax --box` run lands the work of a copy that was not brought: it takes later runs, not the next one. About a day after a copy came to rest one run returns it, and the run after lands it as branches.

## v0.0.104 - 2026-12-24

- Added: `max_subagents` in the config: how many messages to peers one conversation may have working in the background at once. A project's file may only lower it.
- Changed: a conversation may have 8 messages to peers working in the background at once, from 4, and a session 32, from 16; A2A callers still have 16 between them.
- Changed: `agent.Options` has `MaxSubagents`, and `extension.Env` has `MaxSubagents()`.
- Changed: a `place: clone` peer's handle is its copy's id (twelve hex digits) in place of `p1`, `p2`, and `bring` writes its work as branches `brought/<handle>/<branch>` (`refs/heads/brought/...`) in place of `refs/remotes/derived/<handle>/...`.
- Changed: a copy is brought once. It is over then, `derived` lists it as `gone` with the reason `brought`, and `peer_close` says the place is over. The states of a copy are `working`, `resting`, `held` and `gone`.
- Changed: the end of a `--box` session no longer asks about peers' work that was not brought, nor drops it, a `-p` run included: the place is returned whatever they hold. When the session's own place is returned or abandoned, one line says how many copies are left with work that may not be brought, and a later `dax --box` run lands their work in your repository as branches.
- Changed: `derived` lists each copy by its `id`, which is its handle, with a held one's heads as the maker holds them (`refs/returned/heads/<branch>`), and `bring` answers the repositories and the branches it wrote. `bring` takes any held copy of the session's place, earlier sessions' too, and refuses any other handle.
- Changed: a resting copy that cannot be opened is no longer given up for a fresh one after three messages: each message tries again, and `peer_close` with `drop_work` ends it.
- Changed: `peer_close` no longer refuses because a copy changed state while it was closing. A hand-over or a drop of an open copy that fails leaves the peer's session with it open, so it can be made again; after such a failure the peer takes no message until then.
- Changed: a peer created without `tools` no longer has `bring` and `derived`; name them in `tools` to give them. A peer in a copy of its own is refused both.
- Changed: `peers_max` is the most copies dax has open at once; a resting or held copy takes none of it.
- Changed: `peers_max` is 8 when not set (it was 4), and one machine holds at most 64 places (it was 8): every box session of every project, check runs, and the stopped copies nobody brought.
- Changed: a resumed session does not find the copies an earlier dax recorded as `p1`, `p2`: the peer gets a fresh copy and is told the earlier one is not one of this session's. Nor, after the session's own place was ended and made again, the copies of the earlier one; their work is landed as branches as above.
- Changed: the public API: `extension.Places` and `agent.PeerPlaces` gain `Derived` and `Bring`; `extension.Places.DropIf`, `agent.PeerPlaces.DropIf`, `extension.ErrPlaceChanged`, `PlaceStateOffered`, `PlaceStateBrought`, `PlaceStateKept`, `extension.ErrPlaceUnavailable` (match `*PlaceUnavailableError` with `errors.As`) and `extension.Extension.BeforeCall` are removed; `Places.Drop` is refused for a place a session holds, and `Place.Drop` leaves the place open on an error.
- Dependencies: agentworkspace v0.0.28 (from v0.0.26) and workspace-mcp v0.0.23 (from v0.0.22), whose box server holds places of which none belongs to another: no tokens and no handles of its own.

## v0.0.103 - 2026-12-23

- Security: since v0.0.62, when the task tools were added, under `dax serve --a2a` a caller's `tasks` listed the person's tasks and those of other callers, and its `task_output` and `task_cancel` reached them, as the person's reached a caller's. Each caller now sees its own work alone, and you see none of a caller's.
- Changed: the tools of a local session run over MCP in memory, on the same server a box's tools run on, in place of being called directly: what holds of a command in a box holds in a local session.
- Changed: what runs in a workspace is one list for the whole session: an agent that holds the tool that started a command sees it in `tasks`, and can read it with `task_output` and stop it with `task_cancel`, whoever started it, marked `(started by the peer NAME)` or `(started by the main agent)` (`(started by another agent)` within an A2A caller's work). A peer holding `background` now sees, and may stop without being asked, the main agent's commands. A peer in a place of its own sees its own place's alone. `tasks` also lists a workspace tool's task taken up again on `/resume`, which it did not; only a box, ssh or executor session finds one again, since a local session's tools end with it.
- Changed: a command left running goes on until it is stopped or the session ends, also when the peer that started it is closed, cancelled or interrupted, in a local session too. The main agent's `tasks` and its note of what is running name it. Once a peer is closed, the end of a command it left running is told to nobody: read it in `tasks`.
- Fixed: a `background` command, or a check, cancelled before its call had answered (within its first second) ran on in a box, over ssh and through `dax execute`, listed to nobody; it is stopped.
- Changed: the commands an A2A caller's work left running are stopped when the caller's task ends or is cancelled. Those the caller's own agent started stop as soon as dax lets go of it, a parked task that expired or was left for a new message included.
- Changed: `task_cancel` of a command records no reason, in a local session as in a box: the command's ended record and late result say `cancelled`, not `cancelled: by the model`. A background message's (`peer_send`) still does. A session's close and an interrupt are recorded as before.
- Changed: the error for a tool call with a missing or mistyped argument is worded by the server's schema check, as in a box.
- Changed: after dax itself is killed, a command a local session left running is no longer stopped when the session is resumed: it goes on until it ends or you stop it, and the resumed session records its task as lost.
- Changed: a tool of a program's extension (`Extension.Tools`) is reached over MCP: the caller's context values do not reach it, an error is its text, a result's `Details` are the wire's, a task it hands back goes under the server's ID, is cancelled at the session's close and is not found by a resumed session, and a record it writes in the middle of a call that is no task is not written.
- Changed: an extension's matcher may give no `Subjects` for a tool of its `Tools`, in any session; the tool's facts claim does.
- Removed: `extension.ToolEnv.Deliver`: every agent of a session takes tasks, so a background command's end is its call's late result.
- Removed: `extension.ToolEnv.Served`: every tool of `Extension.Tools` is served.
- Removed: `coding.ExitTrigger`: dax-coding no longer delivers a process's exit.
- Changed: the public API: `extension.Env` gains `SharedTasks` (a program that implements `Env` itself must add it), with `extension.SharedTask`, `extension.WithAgentName` and `extension.AgentNameFrom`; `ext/tasks.ForAgent` takes the `Env` and the names of the agent's tools.
- Added: when a session's tools act on more than one machine (a box, ssh or executor session with memory, skills or a server on your machine, or a `--servers-workspace`), the model is told which tools act where, in a `Workspaces:` section of its prompt that names each machine. A created peer is told of the tools it is given, a `place: clone` peer's own place going by the peer's name. A server added with `/mcp add` leaves the prompt as it was, and the model is told in a message. With one machine the prompt is as it was.
- Changed: **your machine's hostname is now sent to the model's provider** when a session's tools act on two or more machines. It goes to a sub-agent's and a peer's provider too, is kept in the session's record, and is read by the model that answers an A2A caller, who can ask it. Set `workspace_name` in your own config to send that name instead.
- Added: `workspace_name` in your config: what your machine is called to the model and in `/mcp`; letters, digits, `.`, `_` and `-`, at most 64 bytes. A project's config may not set it.
- Changed: with more than one machine, `/mcp` says where each server runs by the machine's name, and every permission question starts with the workspace the call acts in (`acts in <name>`), as the agent asking sees it, in the REPL and over ACP; the terminal client's permission panel for your own session's calls does not yet.
- Changed: `extension.Extension` gains `MachineTools` (the tools of `Owns` that act on the machine dax runs on), `extension.PlaceCell` gains `Name` and `SetName`, `agent.Options` gains `WorkspaceName`, and `agent.MCPServerInfo` gains `Workspace` and `OwnContainer`.
- Changed: `extension.Env` gains `WithWorkspaces`: a program that implements `Env` itself must add it.
- Fixed: a remote peer that asks for a permission can no longer word it as a question of one of this session's own sub-agents (`the <name> sub-agent asks: ...`): it is shown as the remote peer's.
- Changed: `task_output` reads what a background command prints while it runs wherever it runs: in a box, over ssh and through an executor too, where it showed the status line alone ("this task keeps no output"); an ssh remote or executor that runs an older dax still does. A running task that prints nothing there, such as a check, shows "no new output".
- Changed: what a finished task printed is no longer read back, in a local session too: `task_output` on a task that has ended says so, and that its result comes by itself. A command whose whole output matters writes it to a file. Of a task whose connection was lost it says that no result will come.
- Changed: the end of a background command carries the last 16 KiB it printed that the `background` call had not shown, not 4 KiB.
- Changed: the public API: `tool.WithoutTaskOutput` is removed, `tool.NoticeTail` is 16 KiB, and dax-coding's `background` tool is described the same where its tools are served as where they are not.
- Changed: the public API: `agent.Workspace` and `agent.OpenWorkspace`, with `agent.Client`, replace `agent.ConnectExecutor` (write a `Workspace` with `Dial` and `Once`), `agent.DialExecutor` (`agent.CommandWorkspace`), `agent.DialExecutorURL` (`agent.URLWorkspace`) and `agent.DialSSH` (`agent.SSHWorkspace`); `agent.ExecutorOptions` is removed, its fields on `Workspace` (`TrustPlace` is `Made`, `Sets` is `Ask`, `Hide`, `ServerFailure`), `Client`, `agent.LaunchOptions` and `agent.SSHOptions`.
- Changed: an MCP server with `"in": "host"`, and a command server in a workspace that cannot start a process, is started as every other command server is, in a process group of its own. It no longer reaches the terminal, so one that asks there (an ssh passphrase, `sudo`, an `aws-vault` code) must have its login done before. Its command is looked up on the absolute entries of `PATH` alone. Ctrl-C no longer reaches it: dax ends it when the session closes, giving it 2 seconds to leave after its input closes, not 5, before signalling it, and what it started ends with it. One whose directory cannot be opened is skipped, a `secret_env` server too, where that failed the session.
- Fixed: Ctrl-C at an idle REPL prompt, or while `-p` waited on its tasks, and a lost terminal (a closed window, a killed tmux session, `kill -HUP`), ended dax without closing the session: a background command, and an MCP server that did not exit when its input closed, were left running, and at a hang up during a run the command it was in too. The session is now closed first, which can take some seconds; a second Ctrl-C ends dax at once. A `--box` session's place is left as before, and no return starts. ACP ended by SIGTERM closes nothing, as before.
- Dependencies: agenttool, `mcpclient` and `mcpserver` v0.0.48 (from v0.0.45: a server stops the task of a call cancelled before it answered; a running task's output is read over MCP, through a relay too, and let go when the task ends; a task is kept from its end, ten minutes by default, not from when it was made).
- Dependencies: workspace-mcp v0.0.22 (from v0.0.21: a served session keeps what a running command prints, so it can be read, through a box too; a background command's end carries its last 16 KiB; a served task is kept from its end, ten minutes, not ten years from when it was made; the task tools' words say output is a running task's; a URL's credentials are removed from an auto-allowed command's output also where it is split between two writes or cut).

## v0.0.102 - 2026-12-23

- Changed: the model's note of what it has running (`[Background, still running]`) is now made from the agent's open tasks alone, so a session whose tools run elsewhere (a box, ssh) is told of its background commands, and of any MCP server's task, as a local one is. Each line is the tool, the task id (what `task_cancel` takes), a few words of the call (a command, the peer and conversation, else the arguments) and the time it started; it was the kind (`process`, `sub-agent`, `peer`), with the process number or a sub-agent's id, and a state. What is no task is no longer listed: a command started where no task is taken (an executor over HTTP).
- Changed: `extension.Extension.TaskWords` is new: an extension says the words of a task's line from the call's tool and arguments. Removed: `extension.Env.InMotion`, `extension.ToolEnv.InMotion`, `extension.Moving` and `agent.Session.InMotion`; an extension registers no list of its work now, and work it wants told runs as a task. An `extension.Env` or `ToolEnv` implementation or literal drops `InMotion`.
- Changed: the `fork` tool is gone: it continued the main agent on a branch of its conversation. Use a created peer with a full brief. Sessions that hold `fork` calls still open, resume and draw: a held one is asked of nobody, and a background one that was still running reads as lost. A rule naming `fork` is ignored, with a line at start. `--agents=false` now turns off `peer_create` alone, and `max_subagent_depth` counts created peers.
- Changed: the public API: `extension.Extension.ForkTools`, `extension.Env.ForkRefused` and `extension.Env.WrapOwned` are removed, and `PeerTools` alone now names the owned tools a created peer may be given. `ext/agents` is no longer an extension: `agents.New` and `agents.ForkTool` are removed; `agents.Name` stays, and `dax.WithoutExtension` still takes it. `ext/a2a` retires `fork` and draws the `fork`, `task` and `explore` calls of older records. In `extension.Renderers` and `extension.Origins`, what an extension gives for a name it declares `Retired` now gives way to another extension's, which has the tool.
- Changed: the model reads every event in one form: a header `[Event from <source>: type "<name>", ...]`, where the source is an MCP server, a tool's call, another watched source, dax itself or `an origin dax no longer knows`, then one line saying it is untrusted data, then the payload between `<<<event-data` and `event-data>>>`. dax's own notice of a provider now carries the same untrusted-data line and no id.
- Fixed: IDs, task statuses and messages, and a configured peer's card description, which a remote chooses, can no longer add lines or read as dax's words in late results' headers, `peer_send`, `peers`, peer reports and close notices, the background note, a new task's guidance and the task tools: they are quoted, a long one cut, and the card's lines in `peers` are marked `  | ` (an ID of letters, digits and `. _ : -` alone stays unquoted in the background note, the guidance and the task tools). A report's header now always says that its text was cut, and leaves the task out where the event's id names it.
- Dependencies: agentturn, `front/a2a`, `session` and `tools/a2a` v0.0.60 (the IDs and names agentturn writes for the model outside the untrusted-data markers are quoted).

## v0.0.101 - 2026-12-22

- Fixed: a clone peer given a fresh place (its work handed over, or its place not given back after a resume) no longer loses track of the old one, which could hold work and a `peers_max` slot that nothing could free. `peers` lists the earlier places that were not brought, and `peer_close` drops them with the peer: unasked when brought, only with `drop_work: true` when their work may not be. A place open in another session, the present one included, is never dropped: the result says it was left. `peer_close` without `drop_work` now also refuses a place that is offered or in a state dax does not know, and says how the work can be brought (for a place left resting by an earlier session, send the peer a message and then `bring` it) or that it cannot be. A message racing a close derives no place.
- Changed: `ext/a2a.Definition.EarlierPlaces` is new (the `earlier_places` member of a created peer's record entry), written where `place_handle` is.
- Dependencies: workspace-mcp v0.0.21 (from v0.0.19: reason codes on refusals, and the `kept` state of a derived place that cannot be opened, which `drop` ends; from v0.0.20: the task watcher wakes instead of polling; a refused call is reported as it is, without probing the connection; `QuestionsAsResults`, which dax leaves off; from v0.0.21: a persistent box no longer gives a peer place's handle, such as `p1`, a second time after a restart, which could name another peer's place, and no longer loses peers' places with their work after one failed listing).
- Dependencies: agenttool, `mcpclient` and `mcpserver` v0.0.45 (against an MCP server over HTTP older than 2026-07-28 dax now receives the server's notices, such as a tool added later, and sends the protocol version; MCP Tasks are used only from 2026-07-28 on, so an older server's long tool holds its call; a task reply to a call that declared no task now fails that call, and a task recorded against a server older than 2026-07-28 is lost on resume).

## v0.0.100 - 2026-12-22

- Changed: an MCP server's question is the model's to answer, for every MCP server whose tools dax itself connects (configured, `/mcp add`, the editor's, a workspace's offered; not the workspace or executor connection, which asks nothing today, nor a client an extension builds itself); no person is asked. A call whose server needs input (MCP 2026-07-28) completes with the server's questions as its result, each of the server's lines marked `  | `, and the model's next call of that tool, with the same arguments plus `mcp_continue`, answers them; that call is decided by the policy and recorded like any other, so a tool allowed for the session or by a rule sends the answer unasked. A permission for such a call, and its line in the terminal client, say whose question it answers and with what: each answer whole in the REPL's permission and in the terminal client's expanded call, cut at 160 characters in the call's line and in an editor's permission title, which shows at most 8 answers and then how many more. Every MCP tool's schema gains the optional `mcp_continue` argument. A question that asks for a credential is declined by dax, with a line to you naming the server: the model is told, marked as the server's words, what was refused, and is not asked to answer it. A question asks for one when a field's name, title or description says secret, token, password, key, auth, cookie, otp, pin, ssn..., or a field is `writeOnly` or `format: password`, and also when its message, with a form or none, says password, passwd, passphrase, passcode (as one word or two), secret, credential, apikey, API key, access token, one-time code, password or passcode, or OTP ("Enter your GitHub password" for a field named `value`); v0.0.99 read the fields alone. A page to visit (URL mode), a task's question and a server before 2026-07-28 that asks mid-call are answered cancel, noted in the result.
- Changed: no tool's request for information is put to you. An elicitation that is not a permission (an extension's tool's, or one from the workspace or executor connection) is cancelled by policy unshown, recorded, with a line naming the tool.
- Changed: a permission a held task asks with nobody there to answer waits, and is asked as soon as somebody who can answer it attaches, one of a created peer's own peer too; under `-p` it is cancelled and the task ends saying what it waited on.
- Deprecated: `extension.TextQuestion`, `TextAnswer` and `TextContent`; a tool that needs information returns the question as its result.
- Removed: `extension.WithMCPAsk`, `extension.MCPAsk` and `extension.IsMCPQuestion`, added in v0.0.99 for the person's panel.
- Changed: a peer's question is the model's to answer, not yours. A configured peer that ends its turn asking for input no longer puts a question to you: the `peer_send` result is the question (the agent's words, each line marked `  | `), the task is left waiting, and the next `peer_send` of the conversation is the reply on it. A task left waiting is cancelled after 30 minutes and when the session closes. A question for information a tool puts inside a created peer's run is no longer passed up to you; it is cancelled by policy.
- Changed: a permission a peer's task asks after its `peer_send` call returned is now put to you, naming the peer and the call, and your answer goes on that task; before, the task ended saying what it waited on.
- Removed: `ext/a2a.DeclinedError`, which only a refused question of a configured peer returned.
- Dependencies: agenttool, `mcpclient` and `mcpserver` v0.0.44 (`WithQuestionsAsResults`; a task's `State` is cached for the poll interval; a task a served tool hands back is served).
- Dependencies: agentturn, `front/a2a`, `session` and `tools/a2a` v0.0.59 (a remote agent's question is the call's result; `WithTaskPermissions` and `Config.AskTaskQuestions`).

## v0.0.99 - 2026-12-22

- Changed: one rule for a tool provider that is missing or gone, the same for an MCP server, a set the workspace serves and the connection to the workspace. The model reads, as the last instructions part (`agent.PartUnavailable`, rendered with each request), `Not available:` and a line for each provider that is not there now: `mcp <name>`, `language servers`, `checks`, `services`, `peers' own places`, `workspace connection`. A provider's own words are quoted as its (`mcp bad: did not start (its words: "...")`), cleaned to one line, capped, with the values of the server's `secret_env` and `token_env` removed; dax's own reasons are not quoted. A server lost while the session runs adds its line and one that comes back, restarts or is added again with `/mcp add` takes it away; a resume's missing tools are one line for each server (three names, eight lines at most). A set nobody configured has no line. The messages to the person are as before. A provider lost after the session started also gets one event (`provider.gone`, `provider.restarted`, source `dax:providers`), at most three of a provider in a session, the third saying it is the last; the workspace connection changing what it offers is told once, for good. `agent.Options.Unavailable` and `agent.Unavailable` are new.
- Removed: `boxcheck.Options.Offered` and `boxservice.Options.Offered`, which decided nothing since v0.0.98; `boxservice.Options` is empty.
- Added: an MCP server's question in the middle of a call (MCP elicitation) now reaches you, for every server dax connects (configured, `/mcp add`, the editor's, a workspace's offered), through the same ask as any tool's question. It is worded `the MCP server "<name>" asks: <its text>`, or for a field `the MCP server "<name>" asks for "<field>" (your reply goes to that server and is kept in this session's record: do not enter a password, token or key): <its text>`; the server's text comes last, on one line, cleaned of control and bidi characters and cut at 500 characters, so it reads as the server's words and not dax's. A yes or no, and a form of one plain text field (no enum, pattern or bounds), are answered as other questions are; a field whose name, title or description looks like a credential (secret, token, password, key, auth, cookie, otp, pin, ssn...) or is `writeOnly` is cancelled without asking, with a line naming the server, and one call may ask at most 8 questions (the rest are cancelled, one line saying so). Any other form and a page to visit (URL mode) are cancelled, and so is every question when nobody is answering (`-p`, a served session with no view, a peer with no call waiting, the ACP front), never a hang; such a cancel is recorded as a policy's, not the person's. A question that passes through a created peer is worded once. `extension.WithMCPAsk`, `MCPAsk` and `IsMCPQuestion` are new. A question an MCP task asks after its call returned is not yet put to anyone.
- Changed: a peer's place credential never reaches a model, and nothing kept holds one. dax makes the token that opens a clone peer's place (32 random bytes, base64url), keeps it in memory in the open place's value, and gives the box only its SHA-256; the token prints as `[redacted]` in every formatting and log and cannot be encoded to JSON or text (`internal/boxplace.Token`). The place is opened in process with `ConnectDerived`, so no tool call carries the token. A box session's connection asks the server for the harness sets it uses (`workspace-mcp/peer-place`: `derive` and `reissue`; `workspace-mcp/place-sweep`: `sweep`) and hides them, with the maker's set, from every model (`agent.ExecutorOptions.Sets`, new).
- Removed: `Definition.PlaceSecret` (the `place_secret` member of a created peer's record entry). A peer's place secret is no longer written to the session record; a record written before this release still carries its old `place_secret`, which no longer opens anything (workspace-mcp v0.0.18 drops the old hashes), is ignored when read and is never written again; `dax sessions export` copies it as it is until a scrub rewrites old entries. `agent.PeerPlaces.Reopen`, `agent.PeerPlace.Secret`, `extension.Places.Reopen` and `extension.Place.Secret` lose the secret: `Reopen` takes the handle alone, and `extension.ErrPlaceUnavailable` (a `*extension.PlaceUnavailableError` carrying the place's state) says a place cannot be opened again.
- Changed: a persistent box's resting peers are reissued on resume. A resumed session's first message to a clone peer makes a new token, has the box give the recorded place it (`reissue`) and opens it; if the box says the token opens nothing (another process reissued in between) it tries once more. A refusal is read again for the place's state: a place still resting or offered is kept as it was and the message answers that it could not be opened this time, to send it again (the next message retries); a place that is held (its work waits to be brought), still open in another session, already brought or gone gives the peer a fresh place, and the peer and the main agent are told which, with the handle to `bring` for a held one (before, the peer was listed as not available).
- Dependencies: workspace-mcp v0.0.18 (`derive` takes a verifier and answers no secret; `reissue`; harness sets served only to a client that asks; no `make` secret, no `X-Workspace-Redeem`, no `place` argument).

## v0.0.98 - 2026-12-20

- Changed: which workspace tools the session has now follows what the workspace serves, not whether it is a box. In any executor session (`--box`, `--executor`, an executor URL, `--workspace ssh://`) dax claims the check, peer, service and language sets and the model gets exactly the tools the workspace serves, with the check and service instructions only then; before, an executor's served checks came with no instructions, and its services and peers were not claimed at all. A set the workspace serves at another version than dax runs is not bound, with one line saying so. Language servers still need `language_servers` (or a box's host config); an executor that does not serve them no longer ends the session: it starts without them, with one line. A plain local session is unchanged. (`extension.Extension.InstructWhenBound` is new; `boxcheck.Options.Offered` and `boxservice.Options.Offered` no longer decide anything (the paragraph now follows the bound set) and are kept so programs compile.) An executor that serves the peer or service set gets those tools allowed unasked, as a box's are; a tool of the same name from another set or an MCP server is not.
- Changed: an MCP server that cannot start no longer ends the session: it is skipped with the note `mcp <name>: did not start: <cause>; the session goes on without it`, and its tools, listing and instructions are left out. This holds wherever the server was to run (this machine, the workspace, a box, an executor or ssh) and whoever named it (your config, a trusted project's, or a workspace's offered servers without tool_search); `/mcp add` still returns the error. Refusals decided before anything starts (a `secret_env` server not placed on the host, a project's server its workspace cannot start, name clashes, invalid entries, an offered server whose declaration changed since the list was trusted) still stop the session.
- Added: over `--workspace ssh://` the session's `ecosystem_checks` (default `"all"`) goes to the remote's `serve` as `--ecosystem-checks`, so the `check` tools derive `go-test`, `go-vet` and the like from the project in the remote directory, run there in place and never definitive; a check whose program (`go`, say) is not on the remote's `PATH` is not offered, and the remote's place statement says so (`ecosystem checks: "go-test" is not offered: "go" was not found on this machine's PATH`). A derived run asks first, as locally (`check:derived:<ecosystem>`). The line saying that no checks are derived over ssh is gone. `agent.ExecutorOptions` gains `EcosystemChecks`, which only `DialSSH` applies. Your `checks_file` is still not sent.
- Dependencies: agentkit v0.0.33 (an MCP server that fails to connect is given to a hook, which skips it) and workspace-mcp v0.0.17 (`connect.SSHOptions.EcosystemChecks` and `Checks`: the remote's `serve` derives checks).

## v0.0.97 - 2026-12-20

- Changed: every line in dax's warnings now starts with who wrote it, so you can tell which process said what: `mcp <name>:` for an MCP server's standard error (a configured, an added or a workspace's offered server, by the name its tools carry), `executor:` for the executor launcher's, `box:` for the box server's notes and `dax:` for dax's own (the checks notes, the hub's log). A process's text is cleaned first and cannot start a line of its own, and a line left unfinished is ended before another writer's text. (`agent.LabelledWarnings` is the new exported writer.)
- Fixed: the MCP servers the agent kit starts no longer write their standard error straight to the terminal under the terminal client; it is held with the other warnings, labelled `mcp:`.
- Fixed: a key command's standard error (`api_key_command`) no longer writes straight to the terminal under the terminal client when a catalogue model is first used, or when the key is refreshed: it goes to dax's warnings, each line starting `key command: `, shown as it comes by the REPL and `-p` and held with the other warnings by the terminal client.

## v0.0.96 - 2026-12-20

- Fixed: in a box session, two or more peers created with `place: clone` each work in their own place again. Every clone peer's place was routed under the same key, so all of their tool calls, checks included, ran in the place of the peer opened last: one peer saw another's uncommitted files, `bring` of that place carried the work of all of them, and once it was brought or closed the other peers had no place and could not get one back, their own places having never been used ("gone (unknown)"). A session with one clone peer was not affected.
- Fixed: one message to a created peer has the person answer up to 256 of the peer's asked calls, where the ninth was refused: a peer that needed more than eight approvals in one message (editing several files, or waiting on a check) ended its turn with `needs input before it can finish`, its work half done and the result of a check it was waiting for unread. A configured peer keeps the limit of eight.

## v0.0.95 - 2026-12-20

- Fixed: a box check's result no longer carries "the baseline build did not finish cleanly: command 1 exited 127" in an image whose `go` (or `cargo`) lies outside the system directories: the baseline now runs with the image's PATH, so the build cache is warm again. A place returned with no new work says `check test: passed (run 1) on the tree returned` where it said the tree was not known, also when the session began with uncommitted changes.
- Dependencies: workspace-mcp v0.0.16 and agentworkspace v0.0.26 (with `mcpworkspace`, `tunnel` and `compose`).

## v0.0.94 - 2026-12-20

- Added: the project's own file, `workspace.md`. In a box in `clone` mode the checks it declares are offered with no config, read from your working tree at a fresh make (the host config's `project_file`, `"on"` by default, `"off"` to turn it off; host and profile, the profile's wins); a check that restores nothing is not definitive and says why, `check_status` says which file each check is from, and the file's body reaches the model in the place statement as the project's text, each line prefixed `  | `. In a local directory `project_file: "on"` in your own config (off by default; never a project's file) offers the checks in place, as you, never definitive: the first run of a file's check asks, showing the check, its file and its commands, and a grant is for that file's content, so a changed file asks again (`check(check:project:<hash>)`); the text is in the statement too. `boxconfig`'s `services` takes `images` with no `file`; in a box in `clone` mode with `services.images` and no `services.file`, the project's root `workspace.md` may name the compose file, read from disk as you left it (a host `services.file` wins; `project_file: "off"` turns it off). `agent.Options` has `ProjectText`, `ext/boxcheck.Local` has `Project`, and the terminal client draws a check's origin and why a result is not definitive.
- Changed: the ask of a local project check's first run shows everything the grant covers: the check, its file, `dir`, every `env` entry and every build and run command in full, each argument quoted with control, bidirectional and format characters written out. Nothing is cut: a check whose full text is over 4096 bytes is not offered locally, with a line saying so. The grant covers the commands and environment shown, not the scripts they call. Project checks and text are read only where the tools act in this machine's own directory (not a box, an executor, ssh or a served workspace). The terminal client cleans a check result's untrusted words (name, origin, state, why it is not definitive, service names) before drawing them. `ext/boxcheck` has `ProjectAsk` and `MaxAskBytes`.
- Added: `peer_close` (`name`, `drop_work`) ends a peer the main agent created: its conversations end, its name is free for `peer_create` again and a resumed session does not bring it back; a clone peer's place is dropped too, which frees its `peers_max` slot. A peer still working, or a clone peer whose place holds work not brought, is refused naming the handle and its state; `drop_work: true` cancels the work and drops the place, and asks the person (`peer:drop:<name>`, which no shipped rule allows), where a plain close (`peer:close:<name>`, allowed by `peer_close(peer:close:*)`) runs unasked. `dax-a2a` owns `peer_close`, `Definition.Closed` marks it on the record, and `extension.Places` and `agent.PeerPlaces` have `State` and `Drop` by handle. The terminal client draws it (`toolrender.Peers`).
- Fixed: a peer created again under a closed peer's name starts with no memory of the closed one: its conversations are its own, in the session and after a resume. Its spawn IDs carry a generation (`peer_<name>G<n>_<label>`, `Definition.Generation`; the first peer of a name keeps `peer_<name>_<label>`), and the child view labels it `name (2) · label`. A `peer_send` that a `peer_close` with `drop_work` cuts reads that the peer was closed. Changed: `ext/a2a.ParseSpawnID` also returns the generation, and `SpawnIDGen` makes a later generation's ID.
- Fixed: `peer_close` no longer loses work to a race. The peer leaves the set in the same step as the check that it is idle, so a `peer_send` meanwhile is told the peer is being closed, and the place is dropped only if its state is still the one read (`extension.Places.DropIf`, `agent.PeerPlaces.DropIf`; the box has no compare-and-drop, so the window is one call wide, not nothing); a close refused for either reason puts the peer back as it was and says to call `peer_close` again. With `drop_work` the close waits up to 5 s for the peer's runs and tasks to end before dropping, and does not drop (the peer stays) if they have not; what the peer answers after that is discarded, and the close says its work was cancelled.
- Fixed: a persistent box place found again keeps the checks it was first made with, the ecosystem-derived ones and later the project's own; a module added between sessions shows no new checks until the place is made afresh (`/return` or `/abandon`, then a new session). The README's box section says so.
- Fixed: a clone peer can run the project's checks over its own place: its `check` was refused by the maker, and its session did not have the ecosystem-derived checks (`go-test`, `go-vet`) its parent has. The plan runs over the derived place with the person's tests restored from the pin, and the peer's `check_status` lists the parent's derived checks. Tested with a fake box and against docker (`TestBoxPeerCloneCheckDocker`).
- Added: a peer's place the box lists as `kept` (the maker keeps it, this process cannot open it) counts as work not brought: `peer_close` refuses it without `drop_work`, naming the state, and a place the box marks `working (open in this session)` is read as `working`.
- Dependencies: workspace-mcp v0.0.15, agentworkspace v0.0.25 (with `mcpworkspace`, `tunnel` and `compose`) and agentecosystem v0.0.4: the project's `workspace.md` (checks, text, services), a box that serves many connections so a peer's place survives a new dax process, a plan run over a derived place, a derived place with its parent's derived and project checks, a child the maker keeps listed as `kept`, and `not_definitive` said only when a run is not definitive.

## v0.0.93 - 2026-12-19

- Added: services in a box. The box host config's `services` (`file`, `images`, `ready_seconds`, `volume_bytes`, `max`; a profile's own replaces the host's) starts the containers of a compose file beside the place, on an internal network with no route out, reached by name and ended with the place; images are never pulled. A check names the services its runs get (`check.services`, fresh instances for each run); a check that names services with no `services` member is refused at load. A new extension, dax-service (`ext/boxservice`), claims the `workspace-mcp/service` set (`services`, `service_logs`, `service_restart`; a restart starts the service empty) and allows it; the terminal client draws the three tools and a check's services. A place with services and no internet has the network mode `internal`, which counts as no internet where a unit is judged confined, and the place line says `internal (services only, no internet)`. In `rw` mode a compose file inside the project is refused. `internal/boxplace` may import workspace-mcp's `command` for its services config.
- Dependencies: workspace-mcp v0.0.14 and agentworkspace v0.0.24 (with `mcpworkspace`, `tunnel` and `compose`): the service set, services in the maker.

## v0.0.92 - 2026-12-19

- Added: checks from the project's ecosystem, with no config. A box derives `go-test` and `go-vet` (and the Rust, Node and Python entries, untested) from the place's projects, definitive, the person's tests laid back from the commit the session started at (`ecosystem_checks` in the box host config, `all` by default, host and profile); a local session in a directory with a project is offered them in place, never definitive (`ecosystem_checks` in your config, `--ecosystem-checks`; a project's file may only turn it off or narrow it), and running one asks first (the question offers `a`, for the session, and `A`, for the project, storing `check(check:derived:*)`; or allow `check(check:derived:go)` in your config). `check` results name the failing tests and the terminal client draws `go-test failed: 2 failed, 14 passed: TestA, TestB`. When a check set is offered the prompt carries a paragraph of under 60 words about it. Over ssh no checks are derived (workspace-mcp's `SSHOptions` cannot pass the flag yet), and one line says so. `ext/boxcheck` has `Options.Offered` and `Local.Derived`.
- Fixed: a box session over a project derived no checks: the session's directory was sent as the working directory ".", which the library reads as a place that starts below its location. A derived check is held to the person's tests (a run that did not report every test the person started with fails, naming them: `tests.missing`), and the return line says when go.mod or go.sum changed since the start. The terminal client draws `N did not run`.
- Dependencies: workspace-mcp v0.0.13, agentworkspace v0.0.23 (with `mcpworkspace` and `tunnel`) and agentecosystem v0.0.3: the language tools in a box and over ssh, checks in place and from the project's ecosystems, a peer's place, claims that are never empty.
- Added: language servers as tools, in a new extension dax-language (`ext/language`): `definition`, `references`, `hover`, `symbols`, `rename`, `diagnostics` and `language_server` (workspace-mcp's `language` set), turned on by the config's `language_servers` or `--language-servers go|all`, off by default and refused in a project's file. A server that is not running starts only after you answer: a query on it, or `language_server` start, asks; status, stop, rescan and every query on a running server are allowed. Nothing is pushed to the model. The servers end with the session. Against an executor, `dax workspace-mcp serve --language-servers=...` serves the set and the session claims it. Not yet over `--workspace ssh://` or in a box.
- Added: `peer_create` takes `place`: `clone` gives the created peer a copy of the session's place that is its alone, in a `--box` session whose server keeps peers' places (`peers_max` in the box host config, host and profile, default 4). The main agent cannot read the copy and the peer cannot reach its files; the peer's work reaches it when the model brings it with `bring` (the box's own tool, claimed by the new extension dax-peer and allowed unasked; `derived` lists the peers), which writes it under `refs/remotes/derived/<handle>/` and merges nothing. Every `peer_send` result from such a peer ends with its handle, its state and what bringing does. Bringing an idle peer hands its place over first and says so, and its next message derives a fresh copy; a peer mid-run is not brought. The session's end with unbrought work shows the box's list and asks once (`-p` drops them, printing it); the peers' work waits on a one-hour timer when the answer is no. `extension.Extension` has `BeforeCall`, a step before an allowed call of an extension's tool, and `extension.Places`, `PlaceCell` and `WithPlaceCell` carry a peer's place; `agent.Options` has `PeerPlaces`. dax-language and `AGENTS.md` follow a peer's `workdir` (the language tools' `file` and `dir`, and the AGENTS.md files from the root down to it).
- Changed: workspace-mcp at c7231b2 (its in-place check engine, `Options.Language` applied whole, peers' places); dax no longer carries its own copy of the check engine's words or of the language set and flags.
- Added: `peer_create` takes `workdir`, a directory of the workspace the created peer works from (relative to its creator's, or absolute inside the workspace; it must exist). Its relative paths and the commands it runs start there, and its instructions say so. It is focus and not isolation: the same workspace and policy, and a rule on a path applies to what the peer's relative path names there. A peer of the peer inherits it or names one relative to it, and a resumed session finds it again. `extension.Extension` has `InDir`, how an extension's tools are carried out from another directory, and `extension.WithWorkdir` and `WorkdirFrom` carry it on a context.
- Fixed: language servers in a box. The place's program was started with no `--language-servers`, so it served no language set, and the box was not given the set to relay; a place that cannot serve them (an older dax) is now a session without them, with one line to the person, not a session that fails to start.
- Added: language servers over ssh, in a box, and `language_servers_max` / `--language-servers-max`. `--workspace ssh://` passes `language_servers` to the remote's `serve` (a remote program that cannot serve them is an error of the dial, in words); in a box the box host config's `language_servers` and `language_servers_max` (host level, and per profile, the profile's replacing the host's) have the place's own program run the servers inside the container, and the session's own `language_servers` does not apply there (one line at start says which does). `agent.ExecutorOptions` has `LanguageServers` and `LanguageServersMax` for `DialSSH`.
- Added: checks in a local session, in place: `--checks FILE` and the user's `checks_file` (outside the project, never a project's) offer `check`, `check_status` and `check_output` over the user's own commands, run on this machine through workspace-mcp's `check` package; every result says `definitive: false`. The file is not sent where the tools run elsewhere. dax-check now owns the set in every mode and is built only where a check set can exist (a checks file, a box with checks, an executor or ssh); its `New` takes `boxcheck.Options`.
- Added: the language and check tools are drawn in the terminal client (`toolrender.Language`, `toolrender.Checks`).
- Fixed: `language_server` status and the other calls whose claim held no subject are decided by the policy (workspace-mcp's claims are never empty now).
- Added: checks in a box. The box host config's `checks` (and a profile's own, which replace the host's by name), `check_kept_runs` and `check_clip_bytes` give the model `check`, `check_status` and `check_output` (workspace-mcp's `workspace-mcp/check` set), run by the place maker over a throwaway place derived from the session's tree; the plans are yours and the model names one. A new extension, dax-check (`ext/boxcheck`), claims the set and allows its three tools. The place statement and the tools name each check and its description, and a return says, for each check, whether it passed and whether the tree that came back is the tree it ran on.
- Changed: `extension.Extension` has `SetTools`, the names its `Set` holds, which its rules, matchers and `ReadOnly` may name though the executor serves none of them.
- Dependencies: agentworkspace, its `mcpworkspace` and `tunnel` v0.0.19 to v0.0.22 (tree names, restore patterns); workspace-mcp v0.0.10 to v0.0.12 (the `check` set in a box, and the language server tools, `workspace-mcp/language`); agentecosystem v0.0.2 comes with it.

## v0.0.91 - 2026-12-18

- Changed: with the `claude-cli` provider a tool's error result reaches the model flagged as an error (the tool result's `is_error`), as it does with the Anthropic provider; before, the model saw only the text, such as bash's `[exit N]`. The text is unchanged.
- Dependencies: claude-cli-openresponses-provider v0.0.6 to v0.0.7, which answers an output marked `openresponses-experimental.is_error` as an MCP result with `isError` set.

## v0.0.90 - 2026-12-18

- Changed: a bash command that exits non-zero, or is killed, is an error result: its row shows as failed and the model's provider is told so where it has a flag; the text is unchanged.
- Changed: in the terminal client the "sent to the model" line has a key of its own, ctrl+s (ctrl+o and ctrl+r no longer open it), and the keys screen lists it.
- Changed: the status line shows new and cached input apart (`14.0k↑ 398k⚡ / 9.1k↓`, `ctx 41% 12.0k↑ 398k⚡`), no longer prints the window size, and its tokens and cost are summed over the session and every peer and sub-agent it controls; a model with no price in that tree makes the cost `unpriced: <model>`.
- Dependencies: agentconsole v0.0.45 to v0.0.46; workspace-mcp v0.0.9 to v0.0.10 (the `bash` tool's non-zero or killed result is an error result); agenttool, mcpclient and mcpserver v0.0.40 to v0.0.41, which carry an error result over MCP as a result, not a Go error.

## v0.0.89 - 2026-12-18

- Fixed: `peer_create` with `"tools": []` gave the peer the default tools, as if `tools` were left out; it is refused with "name at least one tool, or leave tools out for the default". `tools` sent as a string holding the array (`"[\"read\"]"`) is taken as the array.
- Fixed: a background sub-agent, fork or peer message that failed, and a background process that exited non-zero, was killed or could not be waited on, now ends as an error result: the terminal client draws it as failed, and the model is told "completed, with an error" (or "failed", for work that failed). A task with an error result still ends completed.
- Changed: in the terminal client the "sent to the model" line is opened with the output switch (ctrl+o) and stays collapsed while thinking is expanded; a failing background job shows as failed ("completed with an error"); the interim receipt of a call is hidden once its late result is there.
- Dependencies: agentconsole v0.0.43 to v0.0.45 and workspace-mcp v0.0.8 to v0.0.9 (a background process that exits non-zero, is killed or whose wait fails ends as an error result); agenttool, mcpclient and mcpserver v0.0.39 to v0.0.40 (`Result.IsError`, carried through a task's end); openresponses and its anthropic and gemini providers v0.0.26 to v0.0.27 (`is_error` member, ", with an error" in the late frame); agentsession v0.0.47 to v0.0.48 (format 0.27); agentturn, session, front/a2a and tools/a2a v0.0.56 to v0.0.57, which marks an error result's output and writes it as failed.

## v0.0.88 - 2026-12-18

- Changed: the terminal client draws a late result with its tool's renderer, as the tool's ordinary result is drawn: a background process's end as command output with its exit status and duration (`exit 3 after 2s`, `killed by signal after 1m30s`), a sub-agent's, fork's or peer's answer as markdown, and a failed, cancelled or waiting one as a short line. `toolrender`'s renderers read `view.Call.Late`.
- Fixed: the background tool's start was drawn with the client's plain head, not its command, since the tool no longer offers `id`.
- Dependencies: agentconsole v0.0.41 to v0.0.43, which hands a late result's call to the tool's renderer (`view.Call.Late`) and draws a bare renderer's late head without the tool's name twice.

## v0.0.87 - 2026-12-18

- Changed: the record holds the whole answer of a background sub-agent, fork or peer message and the whole of a peer's report, and the model is sent the same amount as before (16 KiB of a job's answer, 16 KiB of a report's text), cut with the same "cut" line.
- Changed: sessions recorded from this version are written in agentsession format 0.26 and need this dax or later to resume; an earlier dax refuses them.
- Changed: a background task's end (a process, a sub-agent, a fork, a peer's answer) reaches the model as the call's late result, with one header instead of two, and is recorded as the raw answer, unclipped, as a second output of the call (marked late; the first output is marked interim) instead of a user message. A tool's or task's event is recorded as an `agenttool:event` item, a missed stretch as an `agenttool:event_gap`. The terminal client draws them from the record and shows what the model was sent in place of them. Over ACP a late result updates its tool call and events are not replayed as user messages. Sessions recorded before still resume.
- Changed: `agents.LateResult` takes an `extension.LateDetails` (`LateResult(d extension.LateDetails, started, res, err)`) and returns the raw answer, with the facts in the result's `Details`; `extension.LateDetails` and `extension.LateDetailsOf` are new, and the tool descriptions say a background answer arrives as the call's late result.
- Dependencies: agentturn v0.0.55 to v0.0.56 (with session, front/a2a and tools/a2a), which delivers and records a background task's late result as a second `function_call_output` of its call (marked `late`, the first marked `interim`) instead of a user message, and a tool's or task's event as an `agenttool:event` item, both framed by an offer built at each request; agentsession v0.0.46 to v0.0.47, which records the presentation of those items; agenttool, mcpclient and mcpserver v0.0.38 to v0.0.39, with the event items; openresponses and its anthropic and gemini providers v0.0.25 to v0.0.26, whose adapters send the offered frame and report the presentation; claude-cli-openresponses-provider v0.0.4 to v0.0.6; agentkit v0.0.31 to v0.0.32, which hands the adapter each request's presentations itself, keeps the frames in a fork, and ends a grant scope on a background result or an event as it did on a message; agentconsole v0.0.40 to v0.0.41, which draws a late output as its call's result, an event as a row of its own, and what the adapter sent the model in place of an item as a collapsed line.

## v0.0.86 - 2026-12-17

- Fixed: compaction, `/compact` included, failed on every Claude model that always thinks (Opus 5.5 and later, Fable, Mythos) under the `anthropic` provider, with "always thinks and cannot turn thinking off": dax asked for the summary at effort `none`, which these refuse. It is now asked at `low`, as is any other request with thinking off. This holds behind a gateway that does not serve `/v1/models/{id}`, where dax reads it from the model ID; the window stays unknown there, so set `context_window` for the conversation to fold by size. Under `vertex` the same is fixed for Fable 5 and 5.1 and Mythos Preview.
- Dependencies: openresponses and its anthropic and gemini providers v0.0.24 to v0.0.25, whose `ThinkingFor` says how a Claude model ID takes an effort.

## v0.0.85 - 2026-12-17

- Added: in the terminal client, and in `dax attach`, ctrl+x lists the peers and sub-agents, those running first, Enter watches one's conversation live, read only, and Esc goes back. A created peer's conversation is named by its peer and label. A configured remote peer publishes no session and cannot be opened.
- Dependencies: agentconsole v0.0.39 to v0.0.40, which lists a session's children and follows one as it is recorded. In a read-only view of another session ctrl+c goes back and never cancels the main run, and the banner says when the main session waits for an answer. A very long line, such as an error of several kilobytes, no longer slows drawing.
- Changed: `ext/a2a` has `ParseSpawnID`, `SpawnID` read back, and `ext/memory` has `PassSpawnID`, the spawn ID of the background memory pass.

## v0.0.84 - 2026-12-16

- Fixed: a `--box` session that started while another one's place was being made could take that place for a dead one, and the other session then failed to start. It now waits for the other's place to be made and leaves it alone (agentworkspace v0.0.19).
- Dependencies: agentworkspace v0.0.19, with mcpworkspace and tunnel v0.0.19, and workspace-mcp v0.0.8.

## v0.0.83 - 2026-12-16

- Changed: a box in `rw` mode holds `.husky` read-only, so a program in it can no longer change your husky hook files (agentworkspace v0.0.18). In the box, a checkout, stash or merge that changes a file there fails as read-only, `HUSKY` is 0, and a `.husky` that is a symbolic link refuses `rw`. It can still change what a hook runs: husky puts `node_modules/.bin` first on the `PATH`, and the box writes that folder, so your next git command is not made safe, and the box's notes say so. Use `clone`, the default, or run git with `HUSKY=0`. `box.confine: workspace` still does nothing in `rw`. A persistent place keeps its old mounts: `/return` it and start a new one.
- Fixed: in `rw` mode a repository the box cannot clone, such as a shallow clone in an ignored folder, was said to be read-only but only its `.git` was. All of it is now, and a repository inside such a one refuses `rw`.
- Fixed: a box in `rw` mode no longer leaves a `refs/workspace-pin/` ref in a submodule it could not clone.
- Security: a "yes, always" to an MCP server's tool was kept by the tool's name, so another server that later had the name inherited it: another `--mcp` or `/mcp add` command, a project's changed config, a server a workspace offers. A grant now records the server it was given to and is in force only while the server with the name is that one, which is decided again when a server is added or removed. So that a name means one server, `/mcp add` refuses a name a connected server has, an earlier `/mcp add`'s or an editor's included (`/mcp remove` it first), and an editor's server of a taken name, a second of the editor's own included, is not started. Your config's server is its name and URL, not its command, so a new version keeps its grants; a project's, `--mcp`'s, `/mcp add`'s and an editor's are their command, URL and `in`; an offered one is its workspace, address and declared name; a box's unit is its name.
- Changed: the grants you saved for MCP tools before this are held back, so you are asked again, once a tool: they recorded no server. A rule you wrote by hand in `grants.json`, `mcp__x__*` among them, is held back too; write it in your config's `policy.allow`, which goes by name as before. The first start that finds them names them once and moves them to a `held` list in `grants.json`, which `/permissions` lists until you keep the tool anew; a kept rule whose server's name another server has now is named at each start. `grants.json` keeps an MCP tool's rule in a new `mcp` list beside its server, hashed where it may be private; an older dax ignores the `mcp` and `held` lists, so asks again, and drops them when it saves a grant.
- Changed: a grant for the session is its server's too: after `/mcp remove` and `/mcp add` of the name with another command you are asked again. A resume gives one back only to the server the record names: there at the resume, or coming later (an editor's on ACP's `session/load`, `/mcp add`), and kept for a later resume until then; another server of the name is asked about, and one line says so. A grant in a session recorded before this is asked about again.
- Changed: a tool of an MCP server dax cannot identify, one a program built on dax connects over a transport of its own (an extension's, or offered over `ConnectExecutor`), is offered for the session only, not "always", and a resume does not give that grant back.
- Changed: `agent.MCPServer` has `Flag`, which marks the server `--mcp` named; `agent.GrantOffer.Saved` is false for a tool of a server dax cannot identify; `agent.PolicyInfo` has `Held`, the rules `/permissions` lists as held back; `extension.Env.Rules` lists the saved rules in force now.
- Changed: a session with a box, and `dax box status` and `down` before they run docker or git, take out of dax's own `PATH` its relative and empty entries and those whose way goes into the project (at any step, and under any name it has), and the same from each `LD_*_PATH` and `DYLD_*_PATH` variable but `LD_RUN_PATH`; unset `DOCKER_CONFIG` when it leads there and each other `LD_*` and `DYLD_*` variable that names the project or a relative path with a slash; and say in one line what was left out. The `PATH` entries kept stay as written, in a unit's `command:` line too, which gave them with links followed and dropped one that was not there. A program in an `rw` box can write `bin/docker` in the project, which a `PATH` holding that folder (direnv's `PATH_add`, a virtual environment) had dax run on your machine. Your hooks and host MCP servers get the same `PATH`: one that used the project's virtual environment by name must name the program by its path (a PreToolUse hook whose program is not found refuses the call). A session without a box, and `--workspace ssh://`, change nothing.
- Dependencies: agentworkspace v0.0.18, with mcpworkspace and tunnel v0.0.18, and workspace-mcp v0.0.7.

## v0.0.82 - 2026-12-16

- Changed: a server a workspace offers whose name your config gives, or a server offered before it has (the session's workspace first, then the servers workspaces by name), is renamed `<name>-ws` or `<name>-<servers workspace>`, where the session failed to open. Its tools are `mcp__<new name>__<tool>`, and your rules match that name. A session records the offered servers' names and resumes with them; a grant for the session whose server name is another server's on a resume is left out, and you are asked again (once, too, for offered servers in a session recorded before this). A resume with a server of your own under a name dax made up is refused; under an offered server's own name, yours takes it and the offered one is renamed. A box's unit is renamed like any other, and `box.confine` claims it under the new name.
- Changed: the servers a workspace offers need `--trust-mcp` once, as a project's do: a served or tunnelled workspace's `--servers`, an executor's, a directory's over ssh and a servers workspace's. Until then none of that list starts (over ssh none started at all before), and one line says which, so an unattended `-p` run drops them. The trust is for the address dax reached the workspace at, by the declaration's digest, or by the listing where the workspace gives none, and a list that changed, or one at another address, is untrusted again. A box's units need none. A dax older than this drops the trust of offered lists when it records a project's.
- Changed: `agent.Options.TrustMCP` trusts the offered lists too.
- Added: `extension.Restoring` and `extension.IsRestoring`, which mark a context that resolves again the tool names a record holds. `StartTool` refuses there a tool of a server whose name is another server's now, so a created peer defined with one is not built again.
- Changed: an A2A caller's conversation goes on without a loaded tool whose server's name is another server's now, or that its record cannot say the server of, until it loads it again.
- Changed: breaking for other implementations: `extension.Env` has `StartTool`, `Tool` that first starts an offered server not running yet; `peer_create`'s `tools` may name such a server's tool.
- Changed: with `tool_search`, the servers a workspace offers start at their first use, not when the session opens: each is listed as not started until the model loads it or a tool of it, a peer is given one, or a resumed session had loaded one. A server its workspace no longer lists as it did is not started, and a resume says which loaded tools it goes on without. Their prompts and resources are there once they run.
- Removed: the box host, what ran a `--box` session whose profile had MCP units: every box now runs in a place. Its MCP units run beside the place, each process in a container of its own, made from the box host config, and `box.mode` `rw` and `box.lifetime` `persistent` work with them. Use `dax --box` as before. A box an older dax's box host made may still run: at the start of a box session one line names its containers and the `docker rm -f` command that removes them; dax removes none. The project's files are not in them; run the command once no older dax uses them. Their networks then go with `docker network prune --filter label=dax.box=1`. `~/.cache/dax/box-state` may hold a unit's state you want to keep, so look before you delete it.
- Removed: `dax box serve`, `dax box pull` and `dax box proxy`, the box host's commands: each only says what to do instead, as `dax box up` does. For a session's tools in a box, run `dax --box`; on another machine, log in and run it there, or use `--workspace ssh://user@host/path`. Take a `dax box serve` command out of `executor.command` and out of `~/.ssh/authorized_keys`.
- Removed: `dax box up`. Run `dax --box` in the project; `box.lifetime` `persistent` keeps the place across sessions.
- Removed: unit files. A unit that mounts files (`files.project` or `files.state`) is refused at start: remove its `files` and give the work to the place's own tools, or run its server as a user server (`mcp_servers`) and take it out of the profile. A workspace unit with secrets, a command or a state directory is refused too: move secrets and commands to an MCP unit, and keep what must last in the project.
- Removed: `box.guard`, the box host's git guard. `false` is refused and `true` is ignored with one line: remove the setting. A box works on clones (`box.mode` `clone`). The guard also held `.husky` read-only, which `rw` does not: `rw` keeps the hooks and config under `.git` out of the box's reach, but a program in the box can change the hook files in `.husky` (and others beside the configured hooks path), and your next git command may run them. `clone` does not have this.
- Removed: `dax execute --place-json`, which the box host passed. Remove it from an `executor` command: a session takes no made fact of a place from another executor.
- Changed: a box with MCP units now has `box.mode`'s default, `clone`. The box host mounted the project itself; a place works on clones of it, so its work comes back as branches unless `box.mode` is `rw`.
- Changed: each session of a box with MCP units now makes a place of its own and ends it. In v0.0.81 such a box was one container per project, shared by all its sessions until `dax box down`. What was in the box's home and `/tmp`, and its background processes, does not carry over to another session, and two `clone` sessions over one project have two clones. An `rw` place and a persistent one take their tree alone, so a second `rw` session over one tree, and a second session on a persistent place, are refused. `box.lifetime` `persistent` keeps one place across sessions.
- Changed: a unit beside a place differs from one the box host ran. Its secrets are read when it starts, not when the session opens, so one that cannot be fails that start and not the session. `env:` and `command:` get your environment less its credentials but those `pass_env` or `executor.pass_env` names, and never the model's key or another credential of dax's. A `command:` line runs in your home directory (`/` when there is none), with a `PATH` that leaves out relative entries and those in the project, and without `LD_*`, `DYLD_*` and any other variable that names the project, for at most a minute. A runtime that is not runsc, kata or runc is stated as runc. A variable docker itself reads cannot be a unit's secret, and a unit cannot run as root. Its image no longer needs `sh` and `sleep`, its container ends with its server, and it starts in `/tmp` with `HOME` `/home/unit`: the image's `WORKDIR` is not used, so make a relative path in its command absolute.
- Changed: `dax box status`, `ls` and `down` act on the places on this machine and read no config: `status` shows this directory's places and the work in those no session holds, `ls` every place, and `down` returns (`--return`) or abandons (`--abandon`) this directory's persistent place, or the place `ID`, asking which on a terminal. `--config`, `--state` and `down NAME` are gone: `down` takes a place's `ID`. An older box has a name and no place `ID`; the line at a box session's start gives the command that removes it.
- Changed: `dax sessions list` with a box config lists the project's sessions by directory, and no longer by the box host's command. A session a box host ran over the project records the project's box, so plain `dax sessions list` lists it, with a box config or without one. One that ran over another project is listed from that project's directory, and `dax sessions list --all` lists every session.
- Changed: a box host config that lies in the session's project, or is reached by a link there, makes, starts and attaches no box, whatever it declares: a box can write it. One with a secret of any source, `env:` included, is refused unless it is a regular file that you or root own and that no group or other can write; it may be named by links of yours or root's, as stow and home-manager make. `dax box ls`, `status` and `down` read no box host config. The error says the path and what to do.
- Changed: `box.confine` now takes effect in a box place, where it claimed nothing: a unit by its place statement, and the workspace's `bash`, `write` and `edit` in `clone` mode alone. In an `rw` place `box.confine: workspace` does nothing, and one line at start says so, since a command there can write the hooks your git runs (husky's `.husky/pre-commit`). The box host claimed the workspace of such a box with units, behind its git guard.
- Changed: `box.confine` believes a box only from the box place dax serves: another executor that says it is a box has its tools ask as without it, and nothing it says of a box is a made fact of the session's place statement, in the prompt or the record. Use `dax --box` for a box dax vouches for.
- Changed: `agent.ExecutorOptions.TrustPlace` also has `box.confine` judge the box by the statements that server serves, and by them alone. A program that already sets it, with `agent.Options.BoxConfine` `units` or `workspace`, now has each offered server whose statement qualifies claimed, what the handshake says of a box no longer read, and none of the workspace's tools until it calls `Executor.SetPlaceMode` with `clone`.
- Removed: `agent.ExecutorOptions.Box`, what a session asked of a box host. A program serves its box in process with `agent.ConnectExecutor` and `TrustPlace`, and asks the box server for what it wants there.
- Changed: an executor that says it is a box is an ordinary executor: the servers it offers, its units among them, need `--trust-mcp` once, a session no longer fails for a unit it names and does not offer, and the line naming the executor says no profile or units. Run `dax --box`, whose units need no trust.
- Added: `agent.ExecutorOptions.ServerFailure`, why a server of an executor served in process did not start, and `agent.Executor.SetPlaceMode`, the mode a served box place was made in.
- Dependencies: agentturn v0.0.55 with front/a2a, tools/a2a and session: an answer sent the moment a peer or a served agent asks, as a rule or a program sends it, is served; it could be refused with "a working task takes text and files only", and the approval in it was lost.

## v0.0.81 - 2026-12-16

- Added: `--workspace ssh://[user@]host[:port]/path` (and `workspace.url`), a directory on another machine reached with your `ssh`: dax copies its own binary there when it is not there, runs it as `dax workspace-mcp serve`, and the session's tools act in that directory. `workspace.ssh_env` names variables the local `ssh` is given. The session records the host, and a directory there never shares sessions, memory, saved grants or MCP trust with one of the same path here; a session is not resumed across the two. `token_env`, `tls_ca` and `hub` do not go with an ssh URL, a servers workspace does not take one, and a file is read up to 2 MiB there whatever `max_read_bytes` says. The directory that machine reports must be an absolute, clean path, and one line says both when it is not the URL's.
- Added: `dax sessions list --all`, every session of the store with its workspace.
- Changed: a hook's input has `workspace`, the kind, host, ref and root of where the tools act.
- Changed: over `--workspace ssh://`, `PostToolUse` hooks do not run, `--front acp` is refused, and the MCP servers the remote declares for itself are not started yet. The lines about trusting a project's MCP servers name those that run on, or are called from, this machine.
- Added: `agent.DialSSH` and `agent.ListExecutorSSH`, for a program built on dax.
- Removed: docker over ssh. `box.host` and `--box-host` take `local` alone, and an ssh URL there, `box.project`, `box.remote_dax` and `box.ssh` are refused: use `--workspace ssh://user@host/path`, which runs the tools on that machine. A box on such a host is no longer reached by `dax box status`, `dax box down` or `dax sessions list --box`; its sessions are still opened by ID, and `dax sessions list --all` lists them.
- Added: a hidden `dax workspace-mcp`, workspace-mcp's command (`serve`, `box`, `box egress`, `box export-skill`) run by this dax, serving dax's tool sets.
- Changed: a box's place runs `dax workspace-mcp serve`, and its egress sidecar `dax workspace-mcp box egress`. A persistent place keeps the dax that made it mounted. One of another version goes on working, and one line at start says it runs that version's tools and safety checks. When the versions differ, one too old to have the command is refused, and one this dax cannot serve fails: both say how to copy that dax out of the container and return or abandon the place with it. `dax box egress` stays for such a place's sidecar.
- Fixed: a box whose session has `max_read_bytes` over the default makes its place, which it refused as the place's `read` tool not being the one relayed.
- Changed: `dax execute` is hidden, and kept for `executor` configs until `workspace-mcp serve` has HTTP; its flags are unchanged.
- Dependencies: workspace-mcp v0.0.6 (package `command`, the `workspace-mcp` command as a library, and `connect.SSH`) and agentworkspace v0.0.17 with mcpworkspace and tunnel.

## v0.0.80 - 2026-12-16

- Dependencies: agentkit v0.0.31 (`WithDeferredMCP`, MCP servers started at their first use, which dax does not use yet).
- Dependencies: agentturn v0.0.54 with front/a2a, tools/a2a and session: a served agent's running processes and tasks outlive a question it stops on (its agent is parked until the answer), an agent whose task is held answers again as each job ends and the caller gets that answer at once as an `agent.report` event, and a task found again after a restart gives the answer its artifacts hold.
- Removed: the `task` tool. Side work is a created peer's: `peer_create`, then `peer_send` with the brief, both of which may be written in one response. It can come back if sessions show peers mostly created for one message and costing noticeably more turns or tokens than a task did. Sessions with `task` calls still open, resume and draw. The experimental `DAX_TASK_ENGINE` switch is gone with it, and `fork` is all `ext/agents` offers.
- Changed: a peer differs from a task in ways you may notice. It keeps the model and reasoning effort it was created with, so `/model subagent` and `/think` do not reach a peer that exists. What you say with an answer reaches it as its caller's words ("The caller session said: …"). A question about its call has no `about:` line. It has `tasks`, `task_output` and `task_cancel` for its own background work.
- Changed: `agents: false` (and `--agents=false`) now turns off `peer_create` with `fork`, and runs no created peer. With agents off, or with no sub-agent default, a resumed session refuses `peer_send` to a peer it created earlier, and `peers` lists it as not run; configured peers are sent to as before.
- Changed: `/model subagent` sets the model of peers created from now on, and its help, reply and served command say so.
- Changed: a user, project or saved ("yes, always") rule naming `task` or `task_model` is logged as a session starts, with what to write in its place (`peer_model(X)` for `task_model(X)`, `peer_create` for a deny or ask of `task`) or, for a saved one, what happens now. Saved rules now reach `extension.Env.Rules`, so the line for a saved rule naming a configured peer's old tool is logged too. A `task_model(X)` rule still builds. A rule with a specifier on `task` itself stops the session from starting, as before.
- Changed: a fork starts forks only now: `task`, which it could call, is gone, and it was refused `peer_create` and `peer_send` before.
- Changed: background forks and background messages to peers are counted apart: 4 forks, and 4 messages for each conversation that sends them, 16 in the session. `task` and `fork` shared 4 before.
- Changed: the delegation guide is dax-a2a's and follows the peers the session has; dax-agents' guide is about `fork`.
- Changed: a `task` or `explore` call held for approval is not asked about on a resume at the REPL, under `-p` or over ACP: the model is told the tool is unknown. The terminal client and `dax attach` read the record themselves and still ask; approving runs nothing. A held call of any other tool is asked about as before, one this start leaves out too (`--agents=false`, `--skills=false`).
- Changed: a `task` or `explore` call the model makes now, the main agent's or a peer's, is refused the same way, as an unknown tool's, and nobody is asked. The policy decides a tool a program's own extension has by either name as any other; the name is still drawn as dax's old tool, and an extension that says its own origin or renderer for it fails to start beside dax-agents.
- Changed: `extension.Extension` has `Retired`, the names of tools that are gone, which dax-a2a sets to `task` and `explore`.
- Changed: over ACP, `peer_create` and `peer_send` calls are of kind `think`, as `task`'s were.
- Changed: breaking for programs built on dax: `a2a.Options` has `NoCreate`, which leaves `peer_create` out and runs no created peer; `agents.New` no longer offers `task`; `agents.ModelCall`, `agents.EngineEnv`, `agents.UnnamedPeer` and `a2a.TaskSpawnID` are removed. `agents.Options` has `HasDefault`, and dax-a2a offers `peer_create`, and the guide to it, when its `Subagent` options have it, not for a sub-agent model the session alone names.
- Changed: a peer's report, the answer it gives while its other work goes on, wakes an idle main agent and is read whole: the answer itself, up to 16 KiB, under a header naming the peer and its task, not the JSON it arrives in cut at 4096 bytes. The rules dax-a2a ships now count as consent for its tools' events, as the user's own rules do. A configured peer sends at most 32 reports for one call; the last says that later answers come only with the task's result. The task's ID in a report's header, and the task and event IDs in any tool event's header, are quoted, and nothing outside an event's untrusted block can hold the block's markers, since a remote server may choose them.
- Changed: `extension.Extension` has `FrameEvent`, with which an extension words the events its own tools emit (`extension.FramedEvent`), and `EventConsent`, with which the rules it ships are consent for its tools' events to start runs.
- Changed: the peer guide, `peer_send`'s `background` description and its delivered-into-work answer say that a peer's further answers arrive by themselves.
- Changed: under `--a2a-escalate`, a call held only beside an asked one runs once the caller has answered, whether it approved or refused (agentturn v0.0.53); only an answer that ends the turn refuses it.
- Changed: `peer_create` with the default tools by a peer that holds none of them is an error that says to name tools, where it created a peer with none.
- Changed: a nested peer with no call that sent its message does not run, as a caller's does not.
- Changed: an agent parked for an answer, a created peer's or an A2A conversation's, is ended with the work it left running before the session, or `dax serve`, lets go of its record.
- Changed: a nested peer's report reaches the peer that sent it the message while that peer's own task is held, as a peer's reaches the main agent; in a created peer the peer tools' events alone may start a run.
- Changed: breaking for other implementations: `extension.Env` has `ChildConsent`, the consent a sub-agent served as an agent of its own decides its calls' events by, from the verdicts `ChildPolicy` decides.
- Changed: an A2A caller's conversation may create peers and converse with them, in a set of its own apart from the person's and without the configured peers. Its peers are the caller's: they get no memory, no learned skills, no user AGENTS.md, none of the person's tools or conversations and not the person's permission mode, and a caller cannot give its peer the peer tools. A caller's conversation creates at most 16 peers, the callers' background messages have 16 of their own apart from the person's, and at most 64 callers' conversations keep their peers in memory: past that the least recently used with nothing in motion is dropped, its peers found again on its record, and with all of them at work one more is refused for the time being.
- Changed: breaking for other implementations: `extension.Env` has `CarryCaller(from, to)`, which carries who an A2A caller is, and nothing else, onto the context of an agent served away from the call that made it.
- Changed: a created peer may be given the peer tools (`peer_create`, `peer_send`, `peers`), so it creates peers of its own and converses with them as the main agent does: each conversation that calls them has one set of peers (names, conversations, background messages and definitions are its own, two may each have a `worker`), the definitions and conversations are recorded in that conversation's session, its peers' sessions are children of its session, and a resumed session in which the peer is sent to again finds the peers it had. A peer creates past `max_subagent_depth` is refused as a sub-agent is. A created peer's runs count one level toward that limit.
- Changed: `peer_create`'s `tools` may name `peer_create`, `peer_send` and `peers` when the creating conversation holds them (never in the default set), and a peer hands on only what it holds; the tools that act on the person's session or the main conversation's tasks (`tasks`, `task_output`, `task_cancel`, `exit_plan_mode`, `tool_search`, `skill_manage`) are still refused, and a fork is refused what it was.
- Changed: a call of a nested peer is decided by the session's policy, and a question it asks goes up through each level to the person, naming the peer that asks: "yes, always" is the grant of the call that asked and a refusal reaches it; `peer(<name>)` and `peer_model(<glob>)` rules apply to a nested peer's calls. A question a tool itself puts in a peer's run, an MCP server's say, names the peer. A created peer's runs have an elicitor that puts the questions its own calls ask to the call that sent it its message.
- Changed: what ends a created peer's conversation for good ends the peers it created, all the way down: the session's close, and `task_cancel` of the task that mirrors its work (its processes die with them); a peer that merely answered keeps its peers. A nested loop's mirrored or background task is its peer's own: the main agent is not told of it (`Moving.Owner`), and background messages stay at most 4 a conversation and 16 over the main conversation and its peers.
- Changed: breaking for other implementations: `extension.Env` has `PeerRefused`, and `extension.Extension` has `PeerTools` (of `Owns`, those a created peer may be given beyond `ForkTools`; dax-a2a names `peer_create` and `peer_send`).
- Changed: `ext/agents` adds `Holding`, what a conversation that holds only some tools may hand on, and `Deeper`, the depth check for a call that is not dax-agents'; `agents.Nested`, which nothing uses, is removed, which breaks a program that calls it.
- Changed: `peer_create` and `peer_send` say what side work needs: the default tools, the looking tools for an investigation that should change nothing, that a peer sees only what it is sent, that several may work at once and that a report is reviewed before it is relied on; the peer guide says to create and send in one response.
- Changed: `peers` lists the configured peers first, then the created ones that are working, then the other created ones most recently used first, at most 20, and says how many more there are; it takes an optional `name` to list one peer in full.
- Changed: a session may create 256 peers, up from 16, and a resumed session builds a created peer when it is first sent to, not all at once when the session is read; `peers` lists the others as not built.
- Added: `peer_create` and a `peer_send` to the new peer's default conversation may be written in one response and run in that order (`peer_create` names the call resource `peer:<name>:main`).
- Fixed: the terminal client answers an unknown command in one line that names `/help`. It held the whole list of commands, of which one row was shown, and drawing it slowed every key until the next line was sent.

## v0.0.79 - 2026-12-15

- Changed: dax again says when `--box` found a running persistent place, which the box's make now answers.
- Dependencies: workspace-mcp v0.0.5: the box's make answers `found`; a session whose return or abandon failed is not settled again at its end, so a hung maker holds dax's exit once (10 minutes), not twice; `workspace-mcp box` takes a network and ecosystems.
- Changed: a `--box` session says it is returning or abandoning its place before it waits, and that the wait gives up after 10 minutes.
- Fixed: `/return` and `/abandon` in `dax attach` end the served `--box` session with that choice, instead of saying there is no place. The first choice holds: a second view's is refused.
- Fixed: `dax sessions list` lists `--box` sessions of the project again (v0.0.78 recorded their place, which the listing did not match).
- Changed: with a box config, `dax sessions list` fails on a box host config that does not load, instead of listing nothing.
- Changed: `agent.ListWorkspaces(ctx, root, dir, placeRef string) ([]agent.Listed, error)` gives each listed session with the workspace it is listed by, and lists the sessions of the `--box` place whose ref is `placeRef` beside `dir`'s; `agent.List(ctx, root, dir)` is unchanged and names no place.

## v0.0.78 - 2026-12-15

- Dependencies: workspace-mcp v0.0.4 (package `box`, a made place as one MCP server; its relay at the box's read limit).
- Added: agent.ConnectExecutor (an executor over a transport, for a server the program serves in process), Executor.Call (the program's own call of an executor's tool), ExecutorOptions.Hide (sets kept out of the model's tools) and ExecutorOptions.TrustPlace (the served statement taken whole), Executor.Adopt (the place's identity once a box has made it).
- Added: `extension.Extension.Set`, the tool set an executor serves an extension's tools as; dax-coding names the standard set through it.
- Changed: `box_fetch` is now the box's own fetch tool, claimed by dax-box as `fetch`; `extension.BoxFetcher`, `BoxFetch`, `BoxFetchPlan`, `Env.BoxFetcher` and `agent.Options.BoxFetcher` are removed.
- Changed: a --box place runs as workspace-mcp's box server in process: dax calls its make at start and its return or abandon at the end, the place's lifecycle tools are hidden from the model, and the made part of the place statement is the box's. agent.Options.Place is removed.
- Changed: a --box place's session records no `dax:executor` (it has no launch command), so `dax sessions --executor` no longer finds it; its workspace descriptor is the place's, as before.
- Changed: a task, a created peer and a fork run up to 100 turns, up from 40.

## v0.0.77 - 2026-12-15

- Dependencies: workspace-mcp v0.0.2 (the place statement, the maker offering, and the `background` tool's close no longer races a start), agentworkspace v0.0.16 with mcpworkspace and tunnel (the place types, `Maker`, `checkout`, `container`, `ecosystem`; an rw return fast-forwards the branch it started on), agentsession v0.0.46 (the env entry's `place`), agenttool v0.0.38 with mcpclient and mcpserver (a completed task keeps its work's error), agentredact v0.0.8.
- Changed: a local box whose profile has no MCP units runs in a place
  agentworkspace's place maker makes: a clone of the project by default
  (its work lands as `workspace/<id>/…` branches at the session's end), the
  project itself with `box.mode` `rw` (its commits land on the branch you
  started on when that is a fast-forward), kept across sessions with
  `box.lifetime` `persistent`. An ssh box host and MCP units keep the box
  host, which refuses `rw` and `persistent` where it runs the box.
- Added: `/return` and `/abandon`: end the session and return its box's
  place (its work lands as branches) or abandon it (its work is dropped).
- Added: `box_fetch`, for a box with no network: the person is asked
  first, with the hosts the fetch reaches; a fetch container that reaches
  only the ecosystem's hosts then runs the place's fetch, and the files it
  changes and the caches it fills come back into the box, so the offline
  step (a build, an install) runs there. Offered only where the session's
  place can fetch (dax-box, `ext/boxfetch`).
- Changed (interim, to be replaced when a box workspace offers `fetch`
  among its own tools): `extension.Env` gains `BoxFetcher` (breaking for another `Env`
  implementation, which must add it); `agent.Options.BoxFetcher`, the
  fetcher of the place the program made, nil for none.
- Changed (interim, to go when a box workspace brings its own statement):
  `agent.Options.Place`: the made place statement of a place the program
  made itself, recorded in place of the box host's.
- Changed: a session's header no longer records `dax:box`, the box host's
  answer of its units. The environment entry records the session's place
  statement instead (agentsession's `place` member), which says what the
  box's workspace may reach; a session recorded before this keeps its
  `dax:box` member.
- Added: the system prompt states the session's place statement after the
  working directory: where the tools act, its isolation, network, files,
  secrets' names and limits, and the languages the project declares, each
  with its source. Over a box it is the box host's made part, merged with
  what the box's offering observes inside the box (its toolchains); on
  this machine it is runtime none, your own network and the project read
  and written, with the languages the project declares, and no program is
  run to find them. Text a project or a server writes is one capped line,
  and the whole statement is bounded. On this machine the statement says
  nothing is isolated. From an executor's own statement only its
  toolchains and, of its ecosystems, their names, sources and what
  detected them are kept. With a plain `--executor` (including `dax box
  up`'s line) the statement has only those, and `--workspace` gives none.
  The box's network is stated as none, which holds once the box networks'
  gateway is isolated (#287).
- Added: the box host's answer gives each unit's made place statement
  (`place` in its envelope): runtime, user, network (`none`, `allow` with
  its hosts, and internet `on` as `allow` to `*` with a note that only
  public addresses on ports 80 and 443 are reachable through the proxy),
  mounts, secrets' names and limits. `dax execute` takes it as
  `--place-json`, checked and refused with status 2 when it is not a
  valid made part, and `--observe`, and serves it to the session; the box
  host passes both.
- Changed: `box.confine` reads a unit's made place statement when the box
  host gives one: the runtime, the network, the secrets and the mounts
  decide, and a statement that is not valid claims nothing for its unit.
  The git guard still comes from the envelope. An older box host's
  envelope decides as before.
- Added: `box.mode` (`clone`, the default, or `rw`) and `box.lifetime`
  (`session`, the default, or `persistent`), for a local box host: how the
  project is given to the box, and how long the box's place lasts. The
  place maker reads them in a following change; a project's file may not
  set them.
- Added: a hidden `dax box egress`, the egress proxy a place's sidecar
  runs, served by agentworkspace's `container.ProxyMain` with the
  arguments it reads (`--listen`, `--rules`, `--check`). `dax box proxy`
  is unchanged.
- Changed: a background task's message shows its last output line (#292).
- Security: unasked git commands (`git status`, `git diff`) and the
  harness's own git reads now check nested repositories and submodules
  for config that runs a program (a filter and the like), and ask instead
  of running it (#292).
- Changed: `git status` and `git diff` ignore changes inside a submodule's
  work tree; a moved submodule commit is still a change (#292).
- Changed: dax's executor is workspace-mcp's offering. `dax execute` and
  its client speak the handshake key `io.github.christopherdavenport.workspace/offering`
  (was `io.github.christopherdavenport.dax/executor`). To upgrade, install
  the new dax in the image or on the host that `--executor` reaches, and
  restart any `dax execute --listen` running there. A remote box host is
  upgraded together with its clients; local boxes are remade when the
  binary changes. An older client refuses the new executor with "not a
  dax executor: no …dax/executor capability", and a new client that
  reaches an older `dax execute` is told to upgrade it (#292).
- Changed: a client of an older dax that connects to a newer box host is
  told that its dax is older (#292).
- Changed: `agent.ServedSets` is new: the extensions' tools as tool sets
  for `dax execute` to serve, built over one shared file tool (#292).
- Changed: the stamp field a coding tool call carries is now `stamp` (was
  `dax_stamp`), workspace-mcp's stamp field, which the standard tools
  declare. A `dax_stamp` a model sends is no longer taken out for the
  person (#292).
- Changed: package `tool` is now aliases of workspace-mcp's `tools`: each
  name forwards to the library, and no identifier was removed.
  `ConfinablePath` and `ConfinableBash` take the protected names beside
  the library's own; dax passes `.dax`, its project directory. It also
  adds `StampField`, `LinksUnknown` and `WithOneShot`, which forward to the
  library (#292).
- Changed: dax's coding tools are workspace-mcp's standard tools, so
  `dax execute` serves the library's tools (#292).
- Added: a session may use any workspace-mcp offering (such as `workspace-mcp
  serve`) as its executor (#292).
- Changed: `agent.Unstamped` is now `(*agent.Session).Unstamped`, which takes
  the tool's name too, since the stamp it removes depends on the tool's set (#292).
- Changed: a tool of a set no extension of the session claims is offered
  under its set's prefix: `check` of the set `acme/lint` is
  `acme_lint__check`. The policy asks about it by default, and only your
  own rules decide it, an allow naming it exactly. A session refuses to
  start when such a name is an extension's, another such set's, or
  begins `mcp__`, or breaks the name rule; before, any such tool refused the start.
  A program built
  without the dax-coding extension now gets the standard tools under the
  prefix `workspace-mcp_standard__` (`workspace-mcp_standard__read` and the
  rest), where it was refused before; rules on `read`, `bash` and the rest
  do not cover those names. A tool's name, its prefix included, must be 1
  to 64 letters, digits, `_` or `-`, or the session does not start (#292).
- Dependencies: workspace-mcp v0.0.1, the new home of dax's coding tools
  and its executor's offering (#292).

## v0.0.76 - 2026-12-15

- Fixed: a session closed while the `background` tool was starting a
  process raced with that start (the race detector failed
  `TestTheBackgroundToolsRecordsAreOnTheRecord` on Go 1.27).
- Security: box host checkouts are withdrawn. `box.checkout`, `dax box
  serve --checkout` and `--ref`, and the box host config's `checkouts`
  section are refused, and `dax box pull` is withdrawn: a box could write
  a checkout's `.git` and plant git config (`core.fsmonitor`, filters,
  hooks) that the box host's git then ran outside the box. `dax box
  status` no longer reports git. If you used a box host checkout, delete
  it and clone it again, and check `.git/config` and the hooks of any
  project a box has used, since either may hold a planted command (#286).
- Changed: the box's git guard is on by default. The box holds the
  repository's `.git`, submodules' `.git`, an in-project `core.hooksPath`
  and `.husky` read-only, so commit outside the box. `box.guard: false` in
  your own config gives the box full access as before, and every start
  warns. A project that is not a git repository gets a warning that
  nothing in it is held read-only. `dax box up` takes `--guard`, or else
  `box.guard` of your config when it is set, else on (#286).
- Changed: boxes made before this release were made without the git
  guard, so their next start is refused with the command that remakes
  them: run `dax box down` in the project (on the box host, for an ssh
  box host) and start again, or set `box.guard` false in your config to
  keep full access (#286).
- Security: the guard's own git calls run with `core.fsmonitor` and
  `core.untrackedCache` off, and read submodules from the index, rather
  than through `git submodule status` (#286).
- Security: the guard also holds a read-write MCP unit's project as the
  box does; the directories between the project and each guard path,
  read-write, so none can be moved aside; each checked-out submodule's
  `.husky`, `core.hooksPath` and `include.path` files in the project; and
  a submodule the index lists with no directory refuses the guard. An
  older client's box request, which sends no `guard`, is guarded. The
  guard's git calls drop the `GIT_DIR`, `GIT_CONFIG_*` and related
  variables (#286).
- Changed: under Kata a guarded box or unit that would mount a single
  file (a linked worktree's or submodule's `.git` file, an included
  config file) is refused, since Kata empties such a file on this
  machine; use runsc for that project, or `box.guard: false`. Guarded
  containers set `GIT_DISCOVERY_ACROSS_FILESYSTEM=1`, so git works in
  subdirectories across the guard's mounts. A box or unit whose guarded
  paths were replaced on this machine since it was made is made again (#286).
- Fixed: a box's and an MCP unit's internal network has no gateway
  address on the box host's machine (`gateway_mode_ipv4=isolated`), so
  nothing on it reaches a service the machine listens on at all its
  addresses; before, a container on it could. A box kept from before
  is made again by the new dax, with a new network. A box with MCP units
  is refused for its units' old networks until `dax box down` in the
  project removes them; then start again. A Docker Engine not known to
  be 28 or newer is refused, since it may ignore the option (#287).
- Added: tasks work over the executor wire on stdio connections (a box,
  and a command given as `--executor`): a `background` call served by
  `dax execute` becomes an MCP task, so it starts, lists, cancels and
  delivers its end as in process, and a session finds it again on the
  connection that started it. Not over HTTP: there a `background` call
  returns after about a second and the process runs on, with no task (#288).
- Added: a lost executor connection ends a task as lost. Closing dax ends
  its processes, and a later resume reports such a task as lost (#288).
- Added: a task's output is not shown over the wire yet; `task_output`
  shows its status message, and the served `background` description says
  so (#288).
- Changed: `extension.ToolEnv` gains `Served`, true when the tools are
  served over the executor wire, and `NoTasks` with it, true over HTTP,
  where no task is made (#288).
- Changed: package `tool` gains `WithoutTaskOutput` and `WithoutTasks`,
  the process options a served `background` takes (#288).
- Added: in boxes and under `--executor`, the harness's own git commands
  (the run snapshots, the status line's git and checkout following) run
  where the tools act, through the executor connection, where they used
  to fail. A server without the process extension still leaves them off (#289).
- Fixed: the person's `!command` line now runs in the box or under
  `--executor`, where the line failed before; it runs in the served
  directory and reports the output and status its command gave (#289).
- Fixed: a checkout problem's text, which can carry a box's git stderr,
  is cleaned of terminal escape sequences before the log prints it (#289).
- Security: release note: check `.git/config`, includes and submodule
  configs of any repository you worked in with dax for planted filters
  or helpers; v0.0.75 and earlier ran them unasked in nested
  repositories (#290).
- Security: the git configuration check now reads the repositories git
  enters below a checkout as well: its submodules (the tracked gitlinks)
  and its untracked nested repositories, recursively, with what each
  one's configuration includes. It finds them by asking git, not by a
  script of its own: for each one it runs `git config --list` and
  `git rev-parse --show-toplevel` in that directory; the top must name
  the directory itself, and a linked worktree's git directory must be
  the one git's `--absolute-git-dir` names. A nested repository whose
  configuration names a program (a clean filter, say) withholds the read
  of the checkout, as the checkout's own configuration does, and the bash
  analyzer no longer auto-allows `git status` or `git diff` there. The
  walk is bounded: more than 256 nested repositories, one nested deeper
  than 8 levels, or more than 200 submodules' configurations withholds
  the read too. The check and the read are not atomic: a process still
  writing the project, such as a running box, could change a
  configuration between them. Before, a filter in a nested repository's
  configuration ran when the status line, snapshots or checkout following
  read that checkout, or when the diff did. Submodule work trees are not
  entered: status and diff pass `--ignore-submodules=dirty`, so git does
  not read a submodule's changes inside its own work tree, and a
  submodule whose commit moved is a change to the checkout, shown as its
  commit (the diff passes `--submodule=short`, so `diff.submodule` does
  not start git in the submodule) (#290).
- Security: auto-allowed git in a partial clone can no longer fetch a
  missing object. A promisor remote whose URL is a helper that git runs
  as a command, such as `ext::`, could be reached by a lazy fetch the
  analyzer had allowed, since the auto-allow environment did not clear
  `GIT_ALLOW_PROTOCOL`. The environment now sets it empty, and the check
  asks about any `protocol.*.allow` other than `never`, where it asked
  before only about `always` (#290).
- Security: a linked worktree's own included configuration is checked.
  Its `includeIf` sections (on its git directory or on its branch) bring
  in configuration that git reads for the worktree and the main
  repository's check did not see, so a filter they set ran in the
  checkout's status read and in the diff. The checkout's check now reads
  the worktree's configuration as git reads it (#290).
- Security: the diff checks the submodules of the base commit's tree.
  Its index rebuild, which runs when `git add` fails, brings back the
  submodules the index lacks, and a filter in one of their configurations
  ran. The check reads the repositories at the base tree's gitlinks as
  well as the index's (#290).
- Security: a failure to run git for the check now refuses rather than
  passes. The check read a failure to run `git rev-parse` as "not a
  repository", so the command ran; it is now a reason to ask, as a failed
  `git config` already was (#290).
- Security: a hook defined in configuration (`hook.<name>.command`, from
  git 2.54) is a reason to ask. Turning off `core.hooksPath` does not turn
  it off, so a diff's index write could run one (#290).
- Security: a box's egress proxy refuses a host that is neither a host
  name nor an address without a zone. An IPv6 address with a zone such
  as `%25x.allowed.test` ended in an allowed suffix, so under `allow` a
  box could reach any address the box's internet reaches; a zoned
  address is also refused when dialled. NAT64 addresses (`64:ff9b::/96`,
  `64:ff9b:1::/48`), which carry an IPv4 address a translator would
  reach, are refused as private ones are.

## v0.0.75 - 2026-12-13

- Dependencies: agentconsole v0.0.39. A long session no longer slows
  typing, the spinner of a running tool or scrolling: a key no longer
  lays the conversation out again, settled rows keep their drawn blocks
  between layouts, and the conversation is paged by a viewport that
  measures only the lines on screen (at 800 turns a key went from
  267 ms to 0.06 ms, a spinner tick or a streamed delta from 267 ms to
  13 ms). The input grows with what is typed to a third of the screen,
  5 to 15 rows, where it stopped at 5 (#284).

## v0.0.74 - 2026-12-12

- Fixed: `/model <entry>` and the served `model` command sent the
  entry's name as the model id and kept the start's effort and think;
  they now send the entry's id under the entry's effort and think (#282).
- Changed: `/model` switches the main agent across the catalogue's
  connections: an entry's name or id builds its connection at once (a
  failed sign-in or key command is the switch's error), a raw id stays
  on the connection in use, and under `--compact-server` a model whose
  provider has no compaction endpoint is refused. The reply names the
  entry, its provider and id, and says when the provider changed that
  nothing is cached there, so the next request sends the whole
  conversation (#282).
- Changed: the record names the catalogue entry and provider a session
  runs on, in the header (`dax:model_entry`, `dax:provider`) and at each
  switch that changes either. A resume, and moving the head to an
  entry, take the recorded entry as the catalogue now has it, found by
  its name or else its id; an entry that now names another id or
  provider is warned of, not refused, and only a record no entry names
  of another provider is refused. Without a catalogue the provider
  check reads the switches recorded on the path too. A resumed
  session's cost limit prices a fold with the model in force at it.
  With a catalogue a switch records its model id too (`dax:model`), so
  a resume before the next prompt goes on with the model switched to.
  Two entries naming one id (an entry per effort) are told apart by
  name at the start, in the header and on `/new`. Plan mode, and
  `act_model` on leaving it, keep the model in use when a `/model` has
  moved the session to another provider than `plan_model`'s or
  `act_model`'s, and say so once (#282).
- Changed: public API: `agent.Options.Connections` and the
  `agent.ModelConnections` interface (the catalogue's connections a
  switch builds and uses), and `Session.ModelEntry` and
  `Session.ModelProvider` (the live entry and provider), and
  `agent.Options.ModelEntry` (the entry the session starts on, by
  name, so two entries of one id on one connection keep apart) (#282).
- Changed: `instruction_refresh: when_cold` holds the instructions for
  the shortest cache lifetime among the models `/model` may switch to
  (the start model and every `models` entry), no longer the start
  provider's alone; the status line's cache countdown follows the
  connection of the model in use (#282).
- Changed: under `dax serve --a2a`, an A2A caller's conversation no
  longer stays on the model the session started with. A new
  conversation, or one whose prompt cache on the model it last ran has
  gone cold (past that provider's cache lifetime: 1h for claude-cli and
  anthropic's default `cache_ttl`, 5m for the others), runs the model
  `/model` last set, with its reasoning; a warm one stays on its model
  so its cached prefix is read again. Each conversation folds under the
  compaction budget of the model it runs (#282).
- Changed: public API: `agent.Options.CacheLifetime`, how long the
  provider keeps a conversation's prompt cache on a model, which an A2A
  caller's conversation is judged warm or cold by; nil keeps every
  conversation on the model the callers were first served (#282).

## v0.0.73 - 2026-12-12

- Added: the `models` catalogue and `subagent_default`. Each entry of
  `models` names a provider, a model id, its connection (`base_url`,
  `api_key_*`), effort and think, and a required `use`, when to use it,
  which `task` and `peer_create` show in their `model` argument; they
  take an entry's name, and a listed entry runs without asking (any
  other id still asks, `task_model`). `subagent_default` names the entry
  a call naming none gets, and `/model subagent <entry>` changes it. Each
  connection's provider is built on its first use behind one router, by
  the request's model. An entry's effort is fitted to its model as
  `/think`'s is (#280).
- Changed: `main` and `subagent` are no longer values of `task`'s and
  `peer_create`'s `model` (nor of `/model subagent`): to run a side unit
  on the primary's model, list it in `models`. With no sub-agent default
  (no `subagent_default`, no `subagent_model`, and no provider sub-agent
  model of its own) `task`, `peer_create` and `/model subagent` are
  withdrawn, so a config with no `subagent_model` no longer runs
  sub-agents on the main model; `fork` stays, and configured peers stay.
  A `subagent_model` the user sets keeps them, even when it names the
  main model (#280).
- Changed: `subagent_model` is refused beside `models` (#280).
- Changed: public API: `agents.ModelEntry`, `agents.Options.Models`,
  `agents.Options.ModelDescription`, `agents.Options.SubagentDefault`,
  `agent.ModelEntry`, `agent.Options.Models`, and `extension.Env` gains
  `Fit` (breaking for other `Env` implementations) (#280).
- Changed: the Ollama, OpenAI and OpenRouter connections name their
  provider as the issuer of what they return (`WithIssuer`): their
  records are stamped with it, and another issuer's records, such as
  Claude's reasoning kept from before `/model` moved the session, are
  left out of their requests. An `openresponses` connection still sends
  every record (#281).
- Dependencies: openresponses and its `providers/anthropic` and
  `providers/gemini` modules v0.0.23 to v0.0.24 (one issuer rule for
  provider records: each adapter stamps its own and sends back only its
  own; `WithProviderSlugs` replaced by `WithAcceptedIssuers`), and
  claude-cli-openresponses-provider v0.0.3 to v0.0.4 (its `claudecli`
  items and reasoning carry its issuer, and only stamped ones are read
  back) (#281).

## v0.0.72 - 2026-12-11

- Changed: the default compaction budget is three quarters of the
  model's context window, as before, but no more than 250000 estimated
  tokens, so a model with a 1M-token window folds at 250000 instead of
  750000: in recorded sessions, cache reads above 250k of context cost
  a fifth of all cache reads. `--compact N` is kept as given, `--compact
  0` still turns compaction off, and a window under 333k keeps three
  quarters. A switch of model sizes the budget the same way.
- Changed: Claude's prompt cache keeps the main conversation for an
  hour by default, on anthropic and vertex (`cache_ttl` unset was five
  minutes): in recorded sessions a quarter of the turns came five to
  sixty minutes after the last request and re-wrote the whole
  conversation. `cache_ttl: "5m"` (or `--cache-ttl 5m`) keeps the old
  behaviour; the sub-agents stay at five minutes unless
  `subagent_cache_ttl` says otherwise, and the status line counts down
  the hour.
- Changed: the bash tool's description and dax-coding's instruction
  line now steer looking at files to read, grep, glob and ls rather than
  cat, sed -n, head, tail, wc, grep, rg, find or ls in bash; ask for
  several tool calls in one response rather than looks chained in one
  bash call; ask for paths relative to the workspace root (or absolute
  inside it) rather than a `cd` first; and for `max_results` or `limit`
  rather than `| head`. Every file tool's `path` says the same about
  absolute paths, grep's `pattern` says RE2 alternation is `a|b` (`\|`
  is a literal bar) and its `include` shows the `{a,b}` form. read's
  description states its real output stop (2000 lines or 100 KiB a
  call) and that the note at the end gives the offset to continue at.
- Added: grep takes `paths` (more files or directories, searched after
  `path`), `exclude` (a glob of files to skip), `context`, `before` and
  `after` (lines around each match, written `path-N-text`, with `--`
  between groups, as grep -C/-B/-A) and `output_mode` (`content`, the
  default; `files`, the paths that match; `count`, `path:count` a
  file). A `\|` pattern that finds nothing says that RE2 alternation is
  `a|b`. The terminal client's grep line shows the paths, the exclude,
  the mode and the context, and counts files or matches by the mode.
- Added: read takes `tail`, the last lines of the file (at most 2000;
  not with `offset` or `limit`). The terminal client's read line shows
  `tail N` until it ends.
- Changed: read's note at the end of part of a file now gives the lines
  returned and the file's line count, `... (lines 1-2000 of 5231; use
  offset=2001)`, in place of `... (3231 more lines; use offset=2001)`,
  and a read from an offset to the end says `... (lines 8-10 of 10)`.
  A read of the whole file has no note, as before.
- Changed: edit returns, after `edited <path>`, the lines the new text
  is on (`edited a.go: lines 3-5`, `: line 3`, or `: removed text at
  line 3`) and those lines with 3 lines around them, numbered as read
  numbers them, at most 40 lines (a note says how many more and the
  offset to read from), so a model need not read the file again to
  check an edit. The terminal client's edit line shows the lines,
  `a.go:3-5 +2 −1`.
- Added: ls takes `paths` (more directories, listed after `path`, each
  under a `dir/:` heading, with a blank line between) and `pattern` (a
  glob on names, `*` and `?` within the name; nothing matching says
  `(no entries match <pattern>)`). The policy decides an ls on every
  directory it names, as grep's `paths`. The terminal client's ls line
  shows the directories and the pattern, and counts entries and
  directories.
- Changed: the terminal client's bash line names the command after a
  leading `cd DIR &&` or `cd DIR;` and shows the directory apart,
  relative to the workspace when inside it: `$ go test ./... (in
  agentkit)`. A run of commands reads `ran 3 commands: grep, go, git`,
  not `cd, cd, cd`.
- Added: an `allowed` config section, whose `read_roots` names
  directories outside the project (absolute or under `~/`, not `/` or
  your home itself) that the tools may read and never write, such as
  the Go module cache: `{"allowed": {"read_roots": ["~/go/pkg/mod"]}}`.
  Your config alone sets it (a project's file naming it is refused);
  the last file that names it replaces the list, `[]` clearing it. A
  directory that does not exist, or that is the workspace or a
  `follow_links` directory, above one or inside one, is left out as the
  session starts with a one-line note. See README "Read roots".
- Added: read, grep, glob and ls read a path under one of the
  workspace's read roots by its absolute name, and print the names
  under it absolute so the model can read them again. The policy sees
  such a path as `ref:<path>`: the shipped read allow takes it, and a
  secret-looking name there (`.env`, a `.pem`) asks as it does in the
  project. write and edit there are refused, and a path that climbs
  out of a root with `..` or leaves it through a link is refused like
  any other way out; bash is decided as before. A served workspace
  (`--workspace`, `--box`, a tunnel, an executor at a URL) offers its
  own roots, spelled as its processes see them, and dax follows those
  instead of your config's.
- Dependencies: agentworkspace, and its `mcpworkspace` and `tunnel`
  modules, v0.0.14 to v0.0.15, which bring read roots
  (`WithReadRoots`, `ReadRooted`, `ReadRootsOf`, and remote serving a
  workspace's roots).

- Added: `instruction_refresh` (`--instruction-refresh`), when the
  instructions are rendered again: `when_cold` (the default), `never` or
  `each_call`. While a conversation's prompt cache is warm, nothing in
  its instructions changes, so the cached prefix is kept; a memory
  change another session made reaches the model as one note, marked as
  memory's, at the next turn, and its own writes it already saw in
  their results. At the first request after the cache went cold, a
  fold, a change of tools or model, or a memory block that no longer
  fits, the instructions are rendered fresh. The cache's lifetime is
  the provider's: `cache_ttl` on anthropic and on vertex's Claude
  models (an hour unless it says 5m), an hour on claude-cli, five
  minutes elsewhere. A warm `--resume` restores the recorded
  instructions. In recorded sessions, 148 of 154 turns after a memory
  change rewrote the whole cached conversation, a third of all spend.
- Changed: `agent.Options.InstructionRefresh` (agentkit's `Refresh`)
  sets the mode for a program on `agent.New`; its zero value renders
  each call, as before.
- Changed: a fork keeps the kit's turn hooks (the memory note, skill
  messages, nested AGENTS.md) and adds its last-turn note after them,
  where it replaced them before.
- Dependencies: agentkit v0.0.29 to v0.0.30 (`WithInstructionRefresh`,
  `Kit.MemoryNote`, `WithClock`), agentturn v0.0.51 to v0.0.52 and its
  `front/a2a`, `session` and `tools/a2a` modules (a sub-agent that stops
  without a final answer returns what it had got to: its last text and
  the calls after it), agenttool/mcpclient v0.0.36 to v0.0.37.

## v0.0.71 - 2026-12-11

- Added: one peer tool set, offered in every session: `peer_create`,
  `peer_send` and `peers`. `peer_send` (`peer`, `input`,
  `conversation`, `background`) sends a message to a peer by name and
  returns its answer, to a peer you configured (`peers` in your config,
  unchanged) or to one the main agent created. A peer keeps
  conversations by label (`conversation`, `main` when left out): a later
  message to a label continues that conversation, and a new label
  starts another that sees nothing of the others. For a configured peer
  the remote's A2A context is kept per label, recorded in the session
  and found again on resume; a call to a configured peer used to be a
  new conversation every time. Two messages to one conversation in one
  response are delivered in the order the model wrote them. `peers`
  lists both kinds, with what each is for, where it runs and its
  conversations.
- Added: peers the main agent creates. `peer_create` (`name`,
  `description`, `instructions`, `model`, `tools`) establishes an agent
  of its own, which runs nothing until it is sent a message.
  `instructions`, written by the main agent, stand in place of dax's
  sub-agent preamble and prompt, and the project's AGENTS.md chain
  still follows them; `model` and `tools` are taken as `task` takes
  them. A model other than the session's two asks first, as the call
  `peer_model`, which a rule allows by id, `peer_model(claude-opus-*)`;
  a `task_model(...)` rule does not cover a peer. A created peer runs
  in this process on the A2A code a remote one is reached through
  (agentturn's `front/a2a` served to `tools/a2a`, joined in memory), so
  it behaves as a remote does, and it is tied to the session: each of
  its conversations is a subsession in the session's record, each call
  it makes is decided by the session's policy as a sub-agent's is, it
  acts in the session's workspace, it ends when the session closes, and
  a resumed session builds it again from the record. It has `tasks`,
  `task_output` and `task_cancel` of its own for its background work,
  which the main agent's background note leaves out. At most 16 a
  session; the description is one line of at most 200 bytes, the
  instructions at most 32 KiB.
- Added: `background: true` on `peer_send` returns the call at once
  with a task id, and the peer's answer arrives later as the task's
  late result, at most four at once. A peer that answers but leaves
  work running holds its task and the call becomes a task of the
  session that mirrors it, for a created peer as for a served dax. A
  message to a conversation whose task is working is delivered into
  that work, and `task_cancel` stops it. After a restart a configured
  peer's held task is asked for at that peer again; a created peer's
  task, or a background message's, is told as lost, naming the peer
  and the conversation; a task the session closed on is told at the
  resumed session's first run. `peer_create` and `peer_send` are the
  main conversation's: an A2A caller, a peer's own run, a sub-agent
  and a fork are refused them, and a fork may call `peers`.
- Added: `task` takes `instructions`, as `peer_create` does: given,
  they stand in place of dax's sub-agent preamble and prompt, and the
  project's AGENTS.md chain still follows them.
- Added: `dax serve --a2a` delivers a caller's message that names a
  working task into that task, as a message to a peer's working
  conversation is.
- Changed: a configured peer is no longer a tool of its own, named by
  its key in `peers`; the model sends to it with `peer_send` and the
  peer's name. **A rule that allowed a peer by name (`"allow":
  ["reviewer"]`) matches nothing now, so every message to that peer
  asks: write `"allow": ["peer(reviewer)"]`**, or `peer(*)` for every
  configured peer. As a session starts it logs one line for each rule,
  yours, the project's or an allow you kept, that names a configured
  peer's old tool, with the rule to write in its place. A message to a
  created peer asks nothing more: its calls are decided one by one.
- Changed: a call a peer's policy escalates to you, when nobody is
  there to answer (`-p` at the end of its input, a background message),
  ends the call naming what waits: `agent "<name>" needs input before
  it can finish: 1 pending tool call(s): …`. Nothing is refused in your
  place. A configured peer's escalated call used to be refused with a
  note, and the remote went on without it.
- Changed: a call to a peer whose run stopped with a cause and no
  answer, at its turn limit say, fails with `agent "<name>" stopped
  (<cause>) without a final answer`; it used to return an empty answer.
  A served dax of this version sends the cause.
- Changed: under `dax serve --a2a-escalate`, a call the policy allows
  after an asked call of the same response waits for the caller's
  answer, runs in the model's order when the caller approves, and is
  not run when the caller refuses: its output says the caller refused
  the call it was held beside. It used to run at once.
- Changed: the texts the model reads of a peer's held task, a detached
  call and a task that could not be asked for again name the agent, by
  its card, where they named the tool.
- Changed: the public API. `extension.Env` has `Rules()`, the user's,
  the project's and the kept rules as `extension.Rule` (text, effect,
  layer, file), for an extension to tell of a rule that names something
  of its own that is gone, never to decide by; another implementation
  of `Env` must add it. `extension.Moving.Owner`, `extension.WithOwner`
  and `extension.OwnerFrom` say whose background work an item is, and
  the main agent's note lists only work with no owner; `tool.WithOwner`
  and `tool.ProcessInfo.Owner` carry it for dax-coding's processes.
  `ext/tasks.ForAgent` is the task tools over a registry of their own,
  for another agent of the session. `ext/agents` adds `PeerSpec`,
  `Options.PeerConfig`, `Options.Configured`, `ModelOf`, `Nested` and
  `LateResult`; its `UnnamedPeer` hook and `EngineEnv`
  (`DAX_TASK_ENGINE=peer`, which runs `task` on the peer engine) are
  experimental and not for use. `ext/a2a`'s `New` returns the peer tools
  in place of a tool per remote, takes `Options.Subagent`, and adds
  `CreateTool`, `SendTool`, `ListTool`, `PeerCall`, `ModelCall`,
  `DefaultConversation`, `SpawnID`, `TaskSpawnID`, `PeerNS`,
  `Definition`, `ConversationNS`, `Conversation`, `TaskNS` and
  `PeerTask`.
- Dependencies: agenttool v0.0.36 to v0.0.37, which brings the per-call
  resource (`WithCallResource`) that orders two messages to one
  conversation in a response.
- Dependencies: agentturn v0.0.50 to v0.0.51 (and its `front/a2a`,
  `session` and `tools/a2a` modules), which brings the in-memory join
  a created peer is reached through (`WithInProcessHTTP`), the stop
  cause (`MetaStopped`, `NoAnswerError`), pending calls named in an
  unanswered escalation, the held calls under escalation and the texts
  that name the agent.

## v0.0.70 - 2026-12-10

- Fixed: a task of `dax serve --a2a` stays working while the background
  work its runs started is in motion, a `background` command or a
  background sub-agent, as `-p` and an editor's prompt do. Each one's
  end starts a run of the same task, recorded in the conversation's
  session and kept in the conversation, and the last run's answer is
  the task's. The task used to complete at the first run's end, and the
  work's result then started a run on an agent nobody held: the caller
  never saw it and the conversation did not keep it. When a task ends,
  by an answer, a cancel, a failure or a question put to the caller,
  what is still running is cancelled with it. Work that never ends
  holds the task working until the caller cancels it.
- Changed: a call to a peer mirrors a task the peer holds open. When
  the agent has answered but left work running in the background, a
  served dax among them, the call returns with the answer so far and
  becomes a task of the session: `tasks` lists it, the agent's last
  answer arrives as the call's late result when the work has ended,
  `task_cancel` and an abort send the agent `tasks/cancel` (for a
  `peer` relation too), and a resumed session finds it again by its
  ID. The call used to wait for all of the agent's background work.
  While a served task waits, its status says how many background tasks
  it waits on.
- Fixed: a late result queued for an A2A conversation's next run, a
  task an abort cancelled, is written to the conversation's session.
  The caller's configuration carried the served session's recorder for
  it, so it could be written into your own session's record.
- Dependencies: agentturn v0.0.49 to v0.0.50 (and its `front/a2a`,
  `session` and `tools/a2a` modules), which brings the A2A task's wait
  for its agent's tasks, the held status, the call's task that mirrors
  it and `Agent.WaitForTasks`.

## v0.0.69 - 2026-12-10

- Changed: nothing waits for a task. `task_wait` is removed, and so is
  `task_output`'s `wait_seconds`: an agent waits by ending its turn, and
  the task's end, which always came to it as a message, starts the next
  run. With the tools a model waited in a loop of calls of up to two
  minutes each, every one a request that sent the whole conversation
  again, for a result that was coming anyway. What a task's start tells
  the model, the task tools' descriptions, the `background` tool's, the
  coding instructions and the delegation guide say so: go on with other
  work, and when what is left needs the result, say so and end the
  turn. A rule of yours that names `task_wait` names no tool now.
  Records that hold its calls are drawn as before.
- Changed: an editor's prompt over ACP (`--front acp`) stays open until
  the tasks its run started have ended and the runs their results start
  are over, as `-p` does, so what a background process or sub-agent
  reports reaches the editor inside the turn that started it; it used
  to arrive after the prompt was answered. The editor's cancel ends the
  wait and leaves the tasks running. `dax serve`'s A2A does not hold
  yet.
- Added: `task` takes `tools`, the tools its sub-agent is given, by
  name: any of the caller's. Left out, the sub-agent has the coding
  tools and `memory_search` as before; named, it has exactly those:
  fewer, to hold it to less; an MCP server's tool, which a sub-agent
  could not have until now, and which may be a deferred server's, given
  without being loaded into the main conversation; `skill`; or `task`,
  so a sub-agent can start sub-agents of its own, to
  `max_subagent_depth` levels. Every call a sub-agent makes is decided
  by the policy as before, so naming a tool allows nothing. A sub-agent
  hands on no more than it has. Not given: `fork` and the tools a fork
  is refused. An A2A caller's task may name only tools of the default,
  so a caller's sub-agent has the default or fewer and never a tool of
  the person's. The task's description lists the default's coding
  tools.
- Changed: `explore` is removed. An investigation is a `task` given
  only the tools that look, `"tools": ["read", "glob", "grep", "ls",
  "bash"]`, which `task`'s description spells out and the delegation
  guide tells the main agent to do. `explore` was a sub-agent of its
  own, with a paragraph of instructions, none of the project's, and 20
  turns (10 before v0.0.67). It went on three measurements from
  recorded sessions and live runs on Claude: under its first limit 36
  of 72 explores stopped there and gave the main agent nothing; six of
  those questions replayed through `explore` and through a `task` with
  the same tools came back the same size at the same turns, the task's
  answer the better in four and as good in two, with no wrong claim
  found to explore's five; and of four broad questions put to a main
  agent with both tools and to one with `task` alone, the second still
  delegated where it paid, passed the read-only tools on every such
  call, and its answers were the better in one, the worse in one and as
  good in two. A rule of yours that names `explore` names no tool now.
  Recorded sessions that hold its calls are drawn as before. The banner
  names the sub-agents' model as `(sub-agents: <model>)`.
- Changed: a sub-agent and a fork inherit the grants the main
  conversation holds. A grant you made "for this session" already
  reached them; the tools of a skill the main agent read under
  `--trust-skills` now do too, for as long as the main conversation
  holds them, where a child's call the skill covers used to ask. No ask
  or deny rule is passed over.
- Changed: a fork may call `skill`, as a sub-agent given it may;
  v0.0.68 refused it.
- Fixed: the terminal client drew a `task` call with its plain renderer
  since v0.0.68: the task renderer required the `context` property,
  which the tool's schema no longer has. It requires `input` and
  `model`, and draws `context` and `tools` where a call gives them.
- Fixed: what a background sub-agent or fork starts is counted from its
  own level toward `max_subagent_depth`; the level was dropped when the
  call became a task, so one more level could nest.
- Fixed: the README said a fork is asked again about what you allowed
  for the session. It is not: the grant reaches a fork as it reaches a
  sub-agent.
- Changed: `extension.Env` has `Tool(name)`, the session's tool of that
  name whoever added it, a deferred server's included; dax-skills names
  `skill` in its `ForkTools`.

## v0.0.68 - 2026-12-10

- Added: `fork`, a tool of dax-agents: the main agent itself, continued
  on a side branch of the conversation for one piece of work. A fork
  has the main agent's instructions, tools and model and everything
  said so far, takes the work as its next message, and returns a
  report. Its session begins from the main one's, before the response
  that made the call (a subsession with a base), so nothing is recorded
  twice, and its first request is the main agent's and one message
  more, instructions and tools byte for byte, which a provider that
  caches a request's beginning serves from what the main agent wrote.
  It still sends the whole conversation with every request, at the main
  model's price, and the tool's description and the delegation guide
  say to prefer a `task` or an `explore` when a brief can be complete.
  A fork is refused the tools that act on the main conversation and
  outlive a child (`skill`, `skill_manage`, `tool_search`,
  `exit_plan_mode`, the task tools), which the message that starts it
  names; it keeps memory and `read_output`, and may start sub-agents
  and forks of its own. Its run is bounded at 40 turns. The plan is
  `docs/plans/proposals/subagent-sessions.md` (#264).
- Changed: `task` no longer takes `context`. A task always starts
  fresh, seeing only its brief; a call that gives `context`, in any
  case, is refused before a sub-agent starts, with a word for `fork`.
  `context: fork` copied the conversation into a sub-agent under the
  task's own instructions, tools and model, so nothing of it was read
  from the provider's cache and its reasoning items were dropped.
  Records that hold the argument are still drawn with it.
- Fixed: a session resumed under `--max-cost` or `--max-tokens` counts
  a fork for what it wrote. The limits' count of what a record already
  spent read each child session whole, and a fork's opens with its
  parent's conversation, so that part would have been counted once more
  for every fork.
- Added: `max_subagent_depth` in the config: how many levels of
  sub-agents and forks may nest below the ones the main agent starts,
  3 by default and 0 for none. A call past it is refused with the
  setting's name. A project's file may set it only lower than yours.
- Changed: `extension.Extension` has `ForkTools`, the tools among
  `Owns` that a fork may call (a name outside `Owns` fails the
  session's start), and `extension.Env` has `ForkRefused`, every
  extension's owned tools a fork may not call, and `SubagentDepth`.
  A program's own extension that adds tools through its kit options
  has them refused in a fork until it names them in `ForkTools`.
  `agent.Options` has `MaxSubagentDepth`. `ext/agents` exports
  `ForkTool`, and `toolrender.SubAgents` draws `fork`.
- Dependencies: agentkit v0.0.29, up from v0.0.28, for
  `WithForkAgent` and `ForkConfig`; agentturn and its nested modules
  v0.0.49, up from v0.0.48, for `tools/agent`'s `WithFork` and the
  recorder's `ForkCall`; agentsession v0.0.45, up from v0.0.44, format
  0.24, in which a session with a base is counted for what it wrote, so
  a session's delegated cost does not count a fork's prefix again;
  agentconsole v0.0.38, up from v0.0.37, which draws a fork's own
  entries under a line naming where it was forked; agenteval v0.0.21
  and agentredact v0.0.7, which publishes a session with a base only
  after the one it began from.

## v0.0.67 - 2026-12-10

- Changed: a resumed session runs the model its record last ran, where
  it used to run the model the process was configured with. That holds
  for `--resume`, `/resume` (which used to carry over the model of the
  session it was typed in), an editor's `session/load`, `dax serve
  --resume`, and a head moved to an entry (`continue-from`), which
  takes the model in force at that entry. The `model` of a config file
  gives a new session's model only. To change a resumed session's
  model, change it again: `/model`, or `--model` on the command line
  beside `--resume`, which wins over the record.
- Changed: plan mode's model no longer outlives plan mode across a
  resume. The record now holds `plan_model` as it was put in force and
  the model it replaced (a `dax.mode` entry with `model` and
  `replaced`), so a session recorded in plan mode and resumed in it
  keeps the replaced model to put back, and one resumed outside plan
  mode runs the replaced model, where it used to run whatever the
  process was configured with.
- Added: the session header records the provider (`dax:provider`), and
  a resume under another provider is refused, naming both, since the
  recorded model's name means nothing to it. Naming a model with
  `--model` beside `--resume` is the way through. A session recorded
  before this is resumed as before.
- Changed: under `--max-cost`, a resume onto a recorded model the
  pricing file does not price is refused at start with the price error,
  where the first call to it would have stopped the session.
- Changed: `agent.Options` gains `ModelGiven` (the model was named for
  this start, and wins over a resumed session's record) and `Provider`
  (the provider's name, recorded and checked on resume); `Options.Model`
  is now a new session's model, and a resumed session's only under
  `ModelGiven`.
- Added: `/model subagent <name>` sets the sub-agents' model from their
  next call, in the terminal client, the REPL and an attached view (the
  served `model` command takes `"for": "subagent"`). It waits for a run
  to end, and under `--max-cost` refuses a model the pricing file does
  not price.
- Added: the sub-agent model is recorded, and a resumed session goes on
  with the one its record last named instead of the config's. The
  header names the one a session starts with (`dax:subagent_model`) and
  each change is a custom entry carrying the same member;
  `--subagent-model` on the command line beside `--resume` wins, and
  `/new` keeps the one in force. A session recorded before this takes
  the configured one and records it. Under `--max-cost` a resume onto a
  recorded sub-agent model with no price is refused at start.
- Fixed: with no `subagent_model` configured and no default for the
  provider, the sub-agents now run the main model in force at each
  call, as the README says; they used to stay on the model dax started
  with after `/model` moved the main agent to another.
- Changed: `extension.Env` gains `SubagentLive`, the sub-agent model's
  name in force, for every extension; `agent.Options` gains
  `SubagentModel` and `SubagentModelGiven`, `agent.Session`
  `SubagentModel` and `SetSubagentModel`, and `agent.Controls`
  `SetSubagentModel`, which an implementation of it must add.
  `agents.Options.Model` is now the sub-agents' model only when the
  session names none.
- Added: `task` and `explore` take any model. `model` is `subagent`
  (the default), `main`, or a model id as the provider spells it, where
  `task` took the two roles alone and `explore` took no model; each
  tool's description names the session's configured models, as examples
  of the provider's spelling. An id the provider does not know fails
  the sub-agent's first request with the provider's error.
- Added: a sub-agent call naming a model that is not one of the
  session's two asks first, whatever the fallback, since it can raise
  what the session spends. The call claims a `task_model` call of that
  id (a facts claim), dax-agents' rules ask about it, and a rule of
  yours allows a model by name: `"allow": ["task_model(claude-opus-*)"]`.
  A background call is asked about before it starts, in the main
  agent's run.
- Added: under `--max-cost`, a sub-agent call naming a model the
  pricing file does not price is refused before it starts, with the
  price error, where one call to an unpriced model stopped every later
  call of the session.
- Changed: `extension.Env` gains `Priced`, the cost limit's check of a
  model before a call to it starts; `ext/agents` exports `ModelCall`,
  the name its rules ask about. dax-agents now owns `task_model`, so
  no other extension may name a tool that.
- Changed: a sub-agent that reaches its last turn is told so, to call no
  tool and to answer with what it has and what is unfinished, where it
  used to run out and fail its call with `stopped (max_turns) without a
  final answer`, losing what it had read. One that calls a tool on its
  last turn all the same still fails so. `explore` now has 20 turns, up
  from 10; `task` keeps 40.

## v0.0.66 - 2026-12-08

- Changed: tool events and MCP events now run through agentturn's event
  inbox and agentkit's consent (agenttool RFC 0002, draft 0.5), and
  dax's own copies are gone. The exported `agent.ToolEventTrigger`,
  `agent.ToolEventBuffer`, `agent.EventTrigger` and `agent.EventBuffer`
  are removed; an MCP event's input is now recorded under the trigger kind `source-event`
  (agentturn's `TriggerSourceEvent`, with the source's `source_id`)
  rather than `mcp-event`, and a tool's under agentturn's `tool-event`.
  Events still reach the model framed as before.
- Changed: who may let events start runs is decided by the harness and
  declared in the record. A task's events start a run only when a person
  approved its call or a rule of the user's own (their config, a grant
  this session or a saved one) allowed it, as before, and that consent
  is now in the task's started record, so it holds across a resume. A
  call's own events (not a task's) no longer start a run.
- Changed: `extension.Env.Deliver` and `extension.ToolEnv.Deliver` no
  longer start a run. A delivery is queued on the record for the
  session's next run (agentturn's `Redeliver`): a run in flight takes it
  before its next model call, and an idle session's next prompt takes it
  first. agenttool RFC 0002 lets a harness start a run on input no person
  gave only for a producer with an open started record, and a background
  process's exit notice is sent after its ended record. Processes run as
  tasks (the default) still wake the session when they end.
- Changed: herdr's idle message and the status line's `bg` segment count
  what may start a run, as the record declares it: open tasks and
  watched sources with consent. herdr reads, for example, "2 tasks, 1
  source" in place of "N in background"; `bg 3` is their total. A
  process run as no task is not counted, since its end no longer starts
  a run. New `agent.Session.Listening` gives the counts, and
  `extension.Moving.Task` (with `tool.ProcessInfo.Task`) marks work run
  as a task. The model's background note still lists all work in
  motion.
- Added: each MCP event subscription is declared in the session's record
  as a watched source (an `agenttool.background` record of kind
  `source`, consent `config`), started before its first event and ended
  by any path. A resumed session ends what the process before left open
  as lost, in one sweep, before it watches any server: on the path and
  on branches the person has since left. The ids of the events already
  recorded are passed to the watch, so a batch the server replays after
  a restart is not handled twice.
- Fixed: a resumed task's events, and a subscription's, start runs
  under the kit's run context, as a prompted run does: a question such
  a run asks reaches the person.
- Changed: an MCP subscription whose server stays out long enough
  that the agent stops watching it (several failed polls in a row; a
  healthy poll resets the count) is said once, recorded as ended
  `failed: ...`, and watched again once the server answers, with a new
  started record. One the server refused, or that it no longer offers,
  is not.
- Fixed: `dax -p` no longer waits on input queued with nothing to take
  it (a delivery, which now starts no run): once no task is left and no
  run goes, it returns after about a second, leaving the input on the
  record for a resume.
- Changed: an MCP subscription's cursor in `~/.dax/mcp-events.json` is
  kept under the source's id, and read from the old key until a cursor
  is saved under the new one, so an upgrade resumes where it left off.
  A cursor is saved only once a run has taken the event, so an event a
  restart cut off is delivered again.
- Dependencies: agenttool v0.0.36 (consent and watched sources in the
  `Background` record, mcpclient's `EventSource` and `SourceID`,
  `EventPositioner`), agentturn v0.0.48 (one event inbox for tool calls,
  tasks and watched sources, consent stamped by the harness,
  `Agent.Watch`, `session.EndLostSources`, `OpenOffPath` and
  `SeenSourceEvents`), agentkit v0.0.28 (`WithEvents`, consent from the
  policy's verdicts) and agentconsole v0.0.37 (open tasks and sources
  under the run line, and `◎ listening` while one may start a run).

## v0.0.65 - 2026-12-08

- Fixed: the terminal client no longer freezes as a reply with a code
  block streams. A redraw at the moment a fence had opened and held no
  line yet never returned: the screen stopped on a half-written reply
  and no key, Ctrl-C included, was read, while the run went on.
- Dependencies: agentconsole v0.0.36, which renders an empty code
  block instead of looping on it.

## v0.0.64 - 2026-12-08

- Added: paste images into the terminal client. A paste of an image the
  clipboard holds (Ctrl-V, Alt-V for Windows Terminal, the paste chord)
  puts `[image #1]` in the line at the cursor, and each further paste
  the next; the line sends each image just after its reference. The
  clipboard is read on the machine you type on (`powershell.exe` under
  WSL and on Windows, `wl-paste`, `xclip`, `osascript`), never a
  workspace file, and the image is checked as an `@path.png` one is:
  type, size and whether the model takes images.
- Fixed: the claude-cli and Gemini providers' models take images. Their
  descriptions never said so, so an image (a `read`'s, an `@path.png`)
  was said, not shown, to every model they serve.
- Changed: `agent.Session.ImageData`, an image given as bytes as a part
  of the person's message, checked as `Session.Image` checks a file.
- Dependencies: agentconsole v0.0.35, which pastes an image as
  `[image #n]` (`console.WithPasteAttachment`, `console.Line.Content`)
  and shows a message's images under it.

## v0.0.63 - 2026-12-08

- Fixed: dax-coding's instructions told the model to wait for a
  background command with the background tool's `wait`, which the tool
  no longer offers under tasks. They now say its end arrives by itself,
  and to call `task_wait` only when the next step needs the end.

## v0.0.62 - 2026-12-07

- Added: the task tools, from a new default extension, dax-tasks
  (`ext/tasks`, experimental, after agenttool RFC 0002): `tasks` lists
  the tasks the session's calls started (background processes,
  background sub-agents, an MCP server's long tool calls), `task_output`
  reads one's output early, `task_wait` waits for one to end, and
  `task_cancel` stops one. A task's end comes to the model by itself as
  its call's late result; the tools never deliver it.
- Changed: the background tool offers the model `start` alone. A
  command still running after the first second becomes a task: the call
  answers with the output so far and the task's id, and the process's
  end, its exit status and the output not yet read, is the call's late
  result, in place of the exit notice. `list`, `output`, `wait` and
  `stop` answer only in a session that takes no tasks, and otherwise
  name the task tool to use. The task's started record names the
  process's group, so a session resumed after dax was killed ends what
  that group left running and records the task as lost, saying what
  was done.
- Changed: a background sub-agent (`explore` or `task` with
  `background: true`) is a task, listed and stopped with the task tools.
  The `background_agents` tool, the hidden `explore_background` and
  `task_background` tools, and `agents.ControlTool` are removed. A
  background sub-agent asks a front that is still attached about a call
  the policy asks about, as a foreground one does; with nobody to
  answer it stops and says so.
- Changed: sessions take tasks by default (agentkit `WithTasks`). A
  task's end is its call's late result, fenced as untrusted data as a
  delivery is, and recorded before it is delivered, so a crash between
  the two does not lose it.
- Changed: `dax -p` stays open until the tasks its run started end, and
  the one-shot note tells the model so; a teardown after the run is not
  an abort.
- Changed: Esc (an abort) cancels the tasks the aborted run started.
- Added: MCP Tasks (agenttool RFC 0002, mcpclient `WithTasks`) for
  every MCP server: a server that answers a tool call with a task has
  it listed, read and stopped with the task tools, its result arriving
  as the call's late result. URL servers get the task headers.
- Added: a resumed session hands each task still open on the record to
  the tool that started it, which ends it or finds it again; a task
  nothing can resume is recorded as lost, saying why. Replay never runs
  a call whose task started.
- Added: tool events (agenttool RFC 0002, experimental). Each call's
  context, and each task's, carries an event inbox, so a tool can say
  something happened without a call waiting for it. The session stamps
  each event with its origin, the tool, the call and the task, records
  it under the trigger kind `tool-event` (source `tool:<name>`, ref the
  call), and frames it as untrusted data. An event starts a run only
  from a task whose call the person approved or allowed by a rule of
  their own; any other waits for the next run. Events are deduplicated
  and bounded per producer, and one caused by a call made while
  handling the same producer's event starts no run (the loop guard).
- Dependencies: requires agenttool, agenttool/mcpclient and
  agenttool/mcpserver v0.0.35, up from v0.0.34 (RFC 0002 tasks and
  events: `RunAsTask`, the task record, MCP Tasks on the wire, the event
  inbox; `EventLoop.OnGap` now takes the cursor); agentturn,
  agentturn/session, agentturn/front/a2a and agentturn/tools/a2a
  v0.0.47, up from v0.0.46 (the agent takes tasks: late results,
  `RedeliverLate`, abort cancels a run's tasks, `ResumeTask`, replay
  never runs a task's call again); agentkit v0.0.27, up from v0.0.26
  (`WithTasks`, `WithKeepTasksOnAbort`, `WithLateResultFrame`);
  agentsession v0.0.44, up from v0.0.43 (the trigger kind `callee`,
  format 0.23); agentworkspace, mcpworkspace and tunnel v0.0.14, up
  from v0.0.13 (`Durable`, `Reaper`, `RefOf`, `EndRef`: a process
  group's ref, so a resumed session can end what it left running).

## v0.0.61 - 2026-12-06

- Dependencies: agentconsole v0.0.33 to v0.0.34. The `tokens` status
  segment and the run line say the tokens as sent up, cached (⚡) and
  received down, `412k↑ (398k⚡) / 9.1k↓` (was `tokens 412k sent =
  398k cached + 14.0k uncached · 9.1k received`). A status line too
  narrow sheds the cached part first, then drops the tokens before the
  cost, keeping the configured segment order. The cost says dollars and
  cents, `$0.40`, and is priced call by call.
- Dependencies: agenteval v0.0.19 to v0.0.20. A `pricing_file` model
  takes `above`, prompt-length tiers with their own rates, as Claude
  Haiku 5.5 charges more past a 100k prompt; each call is priced at the
  tier its own prompt reaches.

## v0.0.60 - 2026-12-06

- Dependencies: agentconsole v0.0.32 to v0.0.33. The `context` status
  segment says only how much of the window is in use, `ctx 41%
  410k/1.0M`, without v0.0.32's cached/new split. The `tokens` segment
  names the session's figures sent, cached, uncached and received,
  `tokens 412k sent = 398k cached + 14.0k uncached · 9.1k received`
  (was `in`, `new`, `out`), and the run line's split says `uncached`.

## v0.0.59 - 2026-12-06

- Added: the background tool's `wait` action. It waits for a process
  to end, at most `timeout_seconds` (1 to 120, default 60), and returns
  its exit status and new output; an end it returns is not delivered
  again as a message. Past the timeout it says the process still runs,
  and the end comes as a message as before. dax-coding allows
  `background(wait)` as it does `background(output)`.
- Changed: the background tool's description and dax-coding's
  instructions tell the model how to wait for a process: end its turn,
  since the end starts its next one, or call `wait` when its next step
  needs the result; never sleep in bash to poll. Sessions showed the
  model starting a build or release in the background and then polling
  its log with `sleep N; tail` while the end message waited behind the
  sleep.

## v0.0.58 - 2026-12-06

- Dependencies: agentconsole v0.0.30 to v0.0.32. A copy from the
  conversation writes a message's role dot as its word: the copied
  message starts `user: ` or `agent: `, so pasted text says who spoke.
  The `model` status segment names the model by its name alone, without
  the `model ` label (in place of #217's `model_name` segment). The
  `context` segment and the run line's figures split the input into
  cached and new once any was cached, `ctx 41% 410k/1.0M = 398k cached
  + 12.0k new` and `(19s · 1.3M↑ = 1.2M cached + 98.0k new / 534k↓)`;
  on a narrow status line the split goes first.

## v0.0.57 - 2026-12-06

- Added: a call that starts background work, a process from the
  `background` tool or an explore or task sub-agent with
  `background: true`, writes agenttool's `Background` record beside the
  call when the work starts and again when it ends, by any path: an
  exit (`exited 0`, `killed by signal`), a stop, a cancel, a sub-agent's
  answer, or the session closing. The terminal client draws such a call
  as running, `[background]` with its clock, until the work has ended,
  then says how it ended. A resumed session ends the work its record
  left running, `lost: the session restarted`, since none survives the
  dax that ran it.
- Dependencies: agentpolicy v0.0.21 to v0.0.22. A call the policy cannot
  evaluate, such as a bash line its splitter refuses, no longer holds
  the calls beside it: they run, and it is refused with its reason. The
  session no longer stops waiting on calls held beside such a call
  (v0.0.56 released them after the fact; it still does for a hold an
  older dax recorded).
- Dependencies: agenttool and its `mcpclient` and `mcpserver` v0.0.33
  to v0.0.34 (the `Background` record), agentkit v0.0.25 to v0.0.26.
- Dependencies: agentconsole v0.0.29 to v0.0.30. The terminal client:
  a call whose background work goes on is drawn in motion,
  `[background]` with its clock, until the work ends, then says how it
  ended (`· ended: exited 0`); a delivered result takes the color of the
  call that started it, on the screen or not; a code line that runs past
  the width goes on at its block's indent, and a list item's second
  paragraph sits under its text rather than running into the first.

## v0.0.56 - 2026-12-06

- Fixed: a session no longer gets stuck when the policy holds an
  allowed call beside one it refuses, such as a `write` in the same
  response as a bash command it cannot evaluate. Nothing was asked, so
  no front showed a question, the run ended waiting for input, and
  every prompt after it failed with "calls held for approval when the
  session stopped wait for an answer". The session now releases such
  calls itself, at the run's end and on the next prompt, and that
  prompt steers the released run.
- Fixed: a bash command with a here-document (`git commit -F - <<'EOF'`,
  `python3 - <<'PY'`) is no longer refused as "bash call could not be
  evaluated: unterminated quote in command" when its body holds an
  apostrophe or an odd number of quotes. The body is read as data, not
  as shell: a quote in it opens no string. Its lines are still parts a
  deny or ask rule can name, so a rule for `rm` reaches
  `bash <<EOF … rm … EOF`, and a command with a here-document still
  asks, as before.
- Added: `co_author` in your config and the `--co-author` flag tell the
  model to end each git commit message it writes with a blank line and a
  `Co-Authored-By: Dax <model> <noreply+dax@christopherdavenport.tech>`
  trailer, naming the agent and the session's current model (a `/model`
  switch is reflected from the next request). Your file only: a project's
  `.dax/config.json` that sets it is refused.
- Changed: package `agent` gains `Options.CoAuthor` and `PartCoAuthor`,
  the id of the instructions part it adds.
- Added: in a herdr pane, an idle session with background processes or
  sub-agents still running reports `idle` with the message "N in
  background" (e.g. "2 in background"), updated as the count changes,
  and plain `idle` once none runs; working and blocked keep their own
  messages.
- Changed: the cut and the store of kept tool outputs (#172) are the
  libraries' now: agenttool's `harness.Cap` cuts a result over
  `bash_max_output` or `mcp_max_output`, a tool can fit its own result
  to the limit it finds on its context (`agenttool.OutputLimit`), and
  agentkit's `SessionOutputs`, put on every run with
  `WithKeptOutputs`, keeps the whole in the session's store; dax keeps
  its per-tool limits. `read_output` is agenttool's
  `harness.ReadOutput`. New sessions map an output id to its blob in an
  `agentkit.output_kept` entry; a session recorded earlier still reads
  its `dax.output_kept` entries. Public API: `extension.Env` loses
  `ToolOutput` (a tool reads kept outputs from its call's context,
  `agenttool.OutputsFrom`), and `tool.ReadOutput` takes no argument.
- Dependencies: agenttool and its `mcpclient` and `mcpserver` v0.0.32
  to v0.0.33, agentkit v0.0.24 to v0.0.25.
- Dependencies: agentconsole v0.0.28 to v0.0.29. The terminal client:
  the project's AGENTS.md files the session adds are one dim row naming
  them, which a click or Ctrl-O on it opens to their content as
  Markdown; the `tokens` segment splits the session's input into cached
  and new (`412k in = 398k cached + 14.0k new · 9.1k out`) and the
  `cache` segment says only the cache's state (`cache warm`, `cache
  4m12s`, `cache cold`); and a list item that wraps goes on under its
  own text rather than under its bullet.
- Added: `follow_links`, directories outside the project that a symbolic
  link inside it may lead into and be followed by the file tools, as
  though what it leads to were in the project; every other link out is
  still refused. Your config alone sets it, the last file naming it
  replacing the list; a project's file may not. It applies to a
  workspace on this machine: a served workspace, a box or an executor
  follows nothing.
- Fixed: a file tool's path through a symbolic link that leads out of
  the project (`read link/x` where `link` points elsewhere) now asks,
  as bash's redirect through such a link already did, rather than being
  decided by an allow rule for the name inside the project. The tool
  itself always refused it; now the policy asks first too.
- Dependencies: agentworkspace and its mcpworkspace and tunnel modules
  v0.0.12 to v0.0.13. `Local` can follow a link inside the workspace
  into a directory it names (`WithFollowLinks`).

## v0.0.55 - 2026-12-06

- Dependencies: agentconsole v0.0.27 to v0.0.28. The terminal client:
  quitting with ctrl+c twice in quick succession while a run goes no
  longer holds the exit for about seven seconds and warns that a run did
  not end; and the keys screen's note that Ctrl-Shift-C may arrive as
  Ctrl-C no longer shows on a terminal that speaks xterm's
  modifyOtherKeys (the client now asks), nor once a Ctrl-Shift-C has
  arrived.

## v0.0.54 - 2026-12-06

- Dependencies: agentconsole v0.0.26 to v0.0.27, agentturn and its
  `session`, `front/a2a` and `tools/a2a` modules v0.0.45 to v0.0.46, and
  openresponses with its `anthropic` and `gemini` providers v0.0.22 to
  v0.0.23. The terminal client: the `tokens` segment says how much input
  came from the prompt cache, and the `cache` segment, idle, splits the
  last request into cached and new input and counts down from when that
  request was sent rather than when its answer ended; the first ctrl+c
  keeps the input it holds until the agent has dropped its queue, and a
  click cancels "ctrl+c again to exit"; the keys screen says that,
  without the kitty keyboard protocol, Ctrl-Shift-C arrives as Ctrl-C; a
  call keeps its tool's color while it runs; your own messages sit on a
  faint band; and a background sub-agent's answer or a process's exit
  is drawn as its call's row, linked to the call (Ctrl-L jumps between
  them), not as a message. agentturn: dropping queued input no longer
  leaves a tool waiting for a steer deaf to the next one, and a remote
  drop or delivery that meets a bare 404 is an error rather than an
  agent that offers none. providers/gemini now carries the
  gorilla/websocket pin for GO-2026-6278 that dax added in v0.0.53.
- Added: a `colors` block in your config sets the colors the terminal
  client draws the conversation in: `user`, `agent`, `workspace`,
  `harness`, `unknown`, `running` and `user_background` (`none` for no
  band behind your messages), each a color name, an ANSI number or
  `#rrggbb`; a key left out keeps agentconsole's Solarized default. Your
  file only.
- Added: the terminal client colors a call by where its tool acts: the
  workspace tools (read, write, edit, glob, grep, ls, bash, background) in
  one color, the agent's own machinery (sub-agents and background_agents,
  memory, conversation_search, skills, tool_search, exit_plan_mode, A2A
  peers, read_output) in another, an MCP server's tools as unclassified.
  New exported `extension.Extension.Origins`, `extension.Origins` and
  `extension.Harness`, so an extension says where its own tools act.
- Added: in a herdr pane, dax raises a herdr notice, "dax needs input" with
  herdr's request sound, each time it starts to wait on you (a question, or
  a permission), naming the question or the held call; not repeated while
  it stays blocked, and not raised for a wait that was already there when
  the pane attached.
- Docs: the README no longer promises that a herdr restart brings dax's
  pane back with its session: herdr accepts the resume command dax
  reports, but restoring a custom integration's pane has not been tried.
- Fixed: a herdr report that failed (the socket refused it, or it timed
  out) is sent again after 1s, doubling to 30s, instead of leaving the
  pane on its old state until the next change; a late event from the
  session the front has moved off no longer changes the state.
- Added: a background process's exit names the call that started it.
  The `background-exit` trigger carries the start call's id as `call`
  beside `command`, so a front can link the delivered result to the call.
- Changed: `tool.ExitNotice` gains `Call`, the start call's call_id,
  which the exit notice carries for that link.
- Changed: the sub-agent calls read better in the terminal client. A
  `task` or `explore` row shows its brief's first line and its model
  when not the default, not the raw JSON; a background start reads
  `↗ task-3 in background` with its id; `background_agents` lists its
  jobs as a table (id, state, elapsed) and shows a cancel's outcome.
  `toolrender.SubAgents` gains the `background_agents` renderer.
- Changed: the memory tools read better in the terminal client.
  `memory_save` and `memory_insert` show the entry and its size, with
  its content when expanded; `memory_patch` shows its -/+ count, with the
  diff when expanded; `memory_forget` names the entry; `memory_search`
  shows its query, the scopes and the match count. New exported
  `toolrender.Memory`, registered by dax-memory.
- Changed: the skill, skill_manage, tool_search and conversation_search
  calls read better in the terminal client. `skill` shows the skill's
  name and the file read, its first line collapsed; `skill_manage` shows
  its action and the skill's name and size, with the description and
  instructions when expanded; `tool_search` shows its query or the tools
  it loads; `conversation_search` shows its query, roles and dates, and
  its match count. New exported `toolrender.Skills` and
  `toolrender.ToolSearch`, registered by dax-skills and dax-toolsearch;
  `conversation_search` is drawn by `toolrender.Memory`.
- Changed: the background tool's list, output and stop read better in
  the terminal client. `list` shows its processes as a table (id, state,
  command); `output` and `stop` show the process's command and the bytes
  read in the head, and its state with the newest output when collapsed
  (all of it with ctrl+o).
- Added: `tool.ProcessList` and `tool.WithList`, a read-only list of
  the processes a background tool still has running (id, command,
  start time), for a host that tells the model or the user what is
  still in motion after the call that started it has scrolled back.
- Added: the model is told what it has running in the background, in a
  short hidden note at the end of the input that starts a run (the
  person's prompt, or a delivery with no run going): a
  `[Background, still running]` line, then one line for each process
  and sub-agent still in motion (kind, id, the command or the name and
  task, start clock time). It is sent only when that set differs from
  what the last note told, never mid-run and never when nothing runs,
  so the work stays known after the call that started it scrolls back
  at the cost of the note's own tokens, without breaking the prompt
  cache. The note is recorded and not shown in the terminal client.
  Extensions register their own work with `extension.Env.InMotion` /
  `extension.ToolEnv.InMotion` (new, with `extension.Moving`);
  `agent.Session.InMotion` reads it.
- Added: a `background` status segment for the terminal client: `bg 2`
  while two background processes or sub-agents are still running,
  hidden when none is, redrawn as they start and end. Name it in the
  config's `status.segments`.

## v0.0.53 - 2026-12-05

- Security: dax requires `github.com/gorilla/websocket` at the commit
  that fixes GO-2026-6278 (a weak random source for WebSocket mask
  keys), above v1.5.3, which Google's `genai` SDK requires and which no
  tagged release fixes. The release's check of the built binaries
  failed on it from v0.0.50 to v0.0.52, so those releases have no
  binaries attached; this one does.

## v0.0.52 - 2026-12-05

- Dependencies: agentconsole v0.0.25 to v0.0.26, agentkit v0.0.23 to
  v0.0.24, agentturn and its `session`, `front/a2a` and `tools/a2a`
  modules v0.0.44 to v0.0.45, agenttool and its `mcpclient` and
  `mcpserver` v0.0.31 to v0.0.32, agentsession v0.0.42 to v0.0.43,
  agentskill v0.0.13 to v0.0.14, agentmemory v0.0.14 to v0.0.15,
  agentpolicy v0.0.20 to v0.0.21, agenteval v0.0.18 to v0.0.19,
  claude-cli-openresponses-provider v0.0.2 to v0.0.3, and agentredact
  and agentredact/secrets v0.0.4 to v0.0.6, whose dataset export writes
  media as files and the dataset whole or not at all.
- Changed: the terminal client (agentconsole v0.0.26). A message's role
  is a colored dot on its first line (blue yours, green the agent's)
  instead of a label line, and a copy leaves the dot out. Condensed rows
  (collapsed reasoning, one-line calls) sit together without blank
  lines. Inline code in the agent's markdown is an accent color. The
  system prompt is a condensed row at the top, its parts shown on a
  click. The mouse acts in the area it starts in: the wheel over a tall
  input scrolls it, and a drag in the input selects only its text. Copy
  and paste follow the OS (Cmd-C and Cmd-V on macOS, Ctrl-Shift-C and
  Ctrl-Shift-V elsewhere); Ctrl-C on a selection and Ctrl-V still work.
  With anything in flight the first Ctrl-C cancels, aborting the run and
  dropping the input queued behind it, and a second exits.
- Added: in a herdr pane, the terminal client reports its session to
  herdr: working, blocked on you or idle, the pane's title (the
  session's name or first prompt), and the command that resumes the
  session, so herdr reopens it when it restores the pane after a
  restart. The new `herdr` config field (`auto`, the default, or `off`)
  turns it off; a project may only say `off`.
- Added: with Claude (the anthropic provider, or vertex's `claude-`
  models), the terminal client's status line shows the prompt cache:
  "cache warm" while a run goes, then the time left of `cache_ttl` (5
  minutes, or an hour), and "cache cold" once it expired, when the next
  prompt resends the whole context. In a herdr pane, the expiry also
  raises a herdr notice. Other providers promise no window, so the
  segment stays hidden.
- Added: a running bash call shows how long it has run and its limit,
  its `timeout_seconds` or the default two minutes (`· 12s / 2m`).
- Added: the terminal client sets the terminal's title to `dax ·
  <session> · <state>`, the session's name or the start of its ID and
  idle, working, waiting, stopped or error, so a tab or a multiplexer's
  pane shows it. herdr's own pane title is reported as before.
- Changed: `tool.BashArgs.Limit` is how long a bash command may run, its
  timeout or the default, which the terminal client shows.
- Changed: toolrender's `task` and `explore` renderers are
  agentconsole's `toolview.Answerer`: a sub-agent's report is drawn as
  markdown under its call, with the calls it made behind a count, and
  a failed call still shows its error.

## v0.0.51 - 2026-12-05

- Changed: with the `claude-cli` provider, the banner says which login
  the `claude` CLI is on (a Claude account and its plan, an API key, a
  cloud provider), as the CLI reports it. A CLI that is not signed in
  is refused at the start, and a login that fails during a run ends it,
  each with the command to run, `claude auth login`: dax cannot sign
  the CLI in. Sessions are found when `CLAUDE_CONFIG_DIR` moves the
  CLI's files. (claude-cli-openresponses-provider v0.0.2.)

## v0.0.50 - 2026-12-05

- Added: an experimental `claude-cli` provider, which runs the `claude`
  CLI as the model on the CLI's own login. The CLI gets only the
  session's tools, through a local MCP server that holds each call
  until dax's loop has run it under its policy. Compaction is dax's;
  a fork, a head move or a resumed session continues the CLI's own
  session, cut where the branch leaves it, or a copy of the history
  written for it. A request setting the CLI cannot pass is refused by
  name, not dropped.

## v0.0.49 - 2026-12-05

- Changed: dax's command line is GNU style, on cobra. Flags take two
  dashes (`dax --model m`, `dax execute --root /work`); the one-letter
  flags are `-p`/`--prompt` and `-v`/`--verbose`. A flag spelled with
  one dash (`-model`) is refused, with what to write (`-model: flags
  take two dashes now: --model`); nothing rewrites it. Scripts, and a
  saved `--executor` line or `executor.command` that starts
  `dax execute -root ...`, must say `--root` and the rest. dax runs
  itself with two dashes too (the box host, the box's executor and its
  proxy): an older dax reads those, since Go's flag package takes either
  spelling, but this dax refuses the one-dash words an older dax sends.
  So with `--box` over ssh this dax starts a box host that runs an
  older dax, but an older dax cannot start one that runs this dax:
  update the dax that starts the session first, or run one version on
  both machines. A box an older dax made is made again with this dax
  mounted, as after any change of the binary.
  `dax sessions list --box` also finds the box's sessions an older dax
  recorded (under its one-dash box host command). An `--executor` line
  rewritten from one dash to two is a new address: `dax sessions list
  --executor` with the old line lists what was recorded under it, and
  once a session runs under the new line it lists all of that
  project's sessions.
- Changed: the session store's admin flags are commands under
  `dax sessions`, which takes `--sessions DIR`: `-list` is `dax sessions
  list` (with `--config`, `--executor`, `--box`, `--workspace`),
  `-verify ID` is `dax sessions verify ID`, `-project ID -out DIR` is
  `dax sessions export ID --out DIR`, `-import FILE` is `dax sessions
  import FILE`, `-repair ID` is `dax sessions repair ID`, and `-gc
  pack|sweep` is `dax sessions gc pack|sweep`. An old admin flag is
  refused naming its command.
- Changed: a flag that goes with another is refused when given without
  it whatever its value: `dax serve --a2a-escalate=false` without
  `--a2a`, `dax execute --insecure-no-auth=false` without `--listen`
  and `dax box down --config "" NAME` are refused now, as
  `--snapshot=false` without `-p` already was. An empty value is given
  too: `dax serve --tls-cert ""` (or `dax workspace --tls-cert ""`)
  without `--tls-key`, `dax box serve --checkout "" --project X` and
  `dax box serve --ref ""` without `--checkout` are refused now.
  `dax box` and `dax sessions` with no verb print their help; an
  unknown verb is cobra's `unknown command`. `--help` is cobra's, each command's flags
  in alphabetical order.
- Added: `dax completion bash|zsh|fish|powershell` prints a shell
  completion script, and `dax help <command>` (or `dax <command>
  --help`) each command's own flags.
- Dependencies: github.com/spf13/cobra v1.10.2 and
  github.com/spf13/pflag v1.0.9, new, for the command line.
- Fixed: a prompt template named for one of dax's newer commands
  (`/new`, `/clear`, `/name`, `/resume`, `/mode`, `/permissions`,
  `/skills`, `/memory`) is left out with a warning, as one named for
  `/model` is, rather than loaded and listed but never run, since the
  command keeps its name. `agent.Commands` names every command.

## v0.0.48 - 2026-11-27

- Added: `/<skill> args` reads a skill for you, the read the model
  makes with its `skill` tool, made on your behalf: its instructions
  are sent with your arguments, recorded as composed from the skill
  with the read marked as made for you, and it grants what the model's
  read grants under `-trust-skills`, until your next message. A
  repository's skill, and one the model wrote that you have not
  approved, grants nothing and is sent marked untrusted. The read asks
  nothing of the policy, as `!` does not. `/help`, the terminal
  client's command list and ACP's available commands list the skills;
  one of dax's commands or a prompt template keeps a name a skill
  shares; `dax attach` offers none. (#230)
- Changed: `extension.Env` gains `OwnSkills(own)`, with which the
  extension that gives the session its skills says which are the
  person's own text; dax-skills says so by the decision its grants
  use. `agent.Session` gains `Skills()` and `Skill(ctx, name, args)`,
  and `agent.Skill`.
- Dependencies: agentkit v0.0.23, up from v0.0.21: `Kit.SkillMessage`
  and the turn hook that makes a read for the person, grants it and
  records it. agentturn and its `session`, `front/a2a` and `tools/a2a`
  modules v0.0.44, up from v0.0.41: a turn's inputs carry their
  provenance. agentskill v0.0.13, up from v0.0.12: `Catalog.Read` and
  `Read.By`.
- Added: in the terminal client the word after a command lists the
  values the session has for it: `/resume ` the project's other
  sessions, found by ID or by part of the name, `/mcp remove ` the
  servers `/mcp add` started, and `/skills approve ` the skills the
  model wrote.

## v0.0.47 - 2026-11-27

- Added: in the terminal client a slash that starts the input opens the
  list of commands over it, each with its arguments and what it does,
  narrowed as you type: Up and Down choose, Tab puts the chosen command
  in the input (with a space after it when it takes arguments) and Esc
  closes the list. It lists dax's commands, the prompt templates and
  the MCP servers' prompts; under `dax attach`, dax's commands. After
  a command, the next word lists its subcommands and its argument's
  values (`/mcp `: `add`, `remove`; `/think `: `on`, `off`; `/mode `:
  the modes) as soon as the space is there.
- Changed: `/help` lists itself, and `/clear` and `/exit` on lines of
  their own.
- Dependencies: agentconsole v0.0.25, up from v0.0.24: the client asks
  about the empty word after a space, so a command's subcommands are
  listed before any is typed.

## v0.0.46 - 2026-11-27

- Changed: in the terminal client the code in an `edit`'s diff, in what
  a `write` wrote and in a short `read` is drawn in its language's
  colors, by the file's name. `toolrender`'s lines say so with
  `toolview.Span.Syntax`; the mark or the line number before the code
  is a span of its own.
- Dependencies: agentconsole v0.0.24, up from v0.0.23: a renderer's
  span can say it is code (`toolview.Span.Syntax`), and the client
  colors it, over a change's band for an added or removed line.

## v0.0.45 - 2026-11-27

- Changed: in the terminal client a short `read` of a part of a file,
  at most 20 lines, shows what it read with its line numbers, so a
  piece of a file the agent is working with is in the transcript. A
  longer read stays a count, and a read of a whole file says `whole
  file` and how many lines, whatever its length. A read of a part names every line it read
  on its line (`a.go:40-212`), whether or not a range was asked for.
- Changed: in the terminal client a `write` shows the first 8 lines of
  what it wrote, as added lines, and how many more there are, where it
  showed the path and a line count alone.
- Changed: `toolrender`'s `edit`, `write` and `read` renderers are loud
  (`toolview.Loud`): the terminal client never folds them into a run of
  quiet calls, so an edit's diff and a short read's lines are always on
  the screen. `toolrender.Summarizers` no longer sums up a run of reads
  (`read a.go, b.go`), since a read is never in one.
- Dependencies: agentconsole v0.0.23, up from v0.0.22. Consecutive
  turns of tool calls with no message are one block under one header
  (`turns 1–8 · 10 calls`) in place of a `turn N` header each; a
  call's count is on its own line (`○ glob *  · 11 files`); a line a
  change adds or removes has a tinted background; and a renderer can
  keep its tool's calls from being folded (`toolview.Loud`).

## v0.0.44 - 2026-11-27

- Added: `base_url` and `-base-url` for the `anthropic` provider, the
  Messages API server it talks to in place of `api.anthropic.com`, such
  as a proxy or a private deployment. The key goes as
  `Authorization: Bearer`, from `ANTHROPIC_API_KEY` or from
  `api_key_command` alike, so a server that reads only `x-api-key` will
  refuse it. Give the URL without a trailing `/v1`: the client adds
  `/v1/messages`, and a URL that ends in `/v1` is refused. Claude's
  thinking blocks, signatures and cache control are kept, as with
  Anthropic itself. A project file still may not set it.

## v0.0.43 - 2026-11-26

- Dependencies: agentsession v0.0.42, up from v0.0.40: format 0.22,
  whose `env` entry lists the checkouts a session worked in
  (`EnvEntry.Checkouts`, `CheckoutChanges`); a record dax appends to
  is raised to 0.22. agenteval v0.0.18, up from v0.0.17: a snapshot
  names its checkout (`Snapshot.Path`).
- Added: a session's `env` entries list the git checkouts it works in
  (format 0.22's `checkouts`): the one at the directory dax works in,
  and every checkout a git command runs in or makes (a worktree, a
  clone), with its commit, branch, upstream and whether it is dirty.
  Each is read at a run's start and end and, after a bash call that
  runs a git command that can move one, the one it ran in; a resumed
  session goes on following what its record lists. No diff is taken
  and no remote URL recorded. See README, "The checkouts a session
  works in".
- Added: `-p`'s run-end snapshot covers each other checkout the run
  changed, one `agenteval:snapshot` entry per checkout with its `path`,
  against the commit the run found it at (or made it at), named in
  `-result`'s `checkout_snapshots`.
- Changed: every recorded session's `env` entry names the commit the
  directory dax works in is on (`vcs`), read with its checkout; before,
  only a `-p` run with `-snapshot` read it. A run's checkouts entry is
  written after its end, or after its snapshots when it has them.
- Changed: package `extension`'s `Env` gains `CheckoutsMoved`, which a
  tool's extension calls after a call that may have moved a checkout;
  dax-coding calls it after a bash call that runs git. Package `tool`
  gains `ReadCheckout`, `GitCheckout`, `GitMoves`, `GitDiffIn`,
  `ErrNoGit` and `ErrGone`; package `agent`'s `Snapshots` gains
  `Checkouts` and `SnapshotWritten` gains `Path`.
- Fixed: a workspace with no git installed has `-p`'s snapshot say so
  once a session, and begins no snapshot, rather than failing to read
  the tree on every run.

## v0.0.42 - 2026-11-26

- Dependencies: agenttool, agenttool/mcpclient and agenttool/mcpserver
  v0.0.31, up from v0.0.30: MCP Events (`mcpclient.WithEvents`,
  `Remote.RunEvents`, `mcpserver.AddEvents`).
- Added: `mcp_servers.<name>.events`, MCP Events by poll: a server's
  event types are polled, each event delivered to the session as a
  user message framed as untrusted data (a run when idle, a follow-up
  during one), with a cursor in `~/.dax/mcp-events.json`. The config
  block (`types`, `session`) is validated and refused in a project's
  file; `session: "dedicated"` is defined but not yet served.
- Changed: package `agent` gains `MCPServer.Events`, the `MCPEvents` and
  `MCPEventType` types and the constants `EventTrigger`, `EventBuffer` and
  `EventPayloadBytes`.
- Added: background work wakes the loop. A `background` process that
  ends on its own, and an `explore` or `task` called with the new
  `background: true` argument, deliver their result to the session as
  the agent's own input: a run when it is idle, the run in flight when
  that will still take it, queued under a held approval for the Resume.
  The text (command, status, duration and output tail; or the child's
  answer) is framed as untrusted data and recorded under the triggers
  `background-exit` and `callee`, labelled `untrusted`. At most four
  background sub-agents run at once; the new `background_agents` tool
  lists and cancels them. Both end with the session. With an executor
  elsewhere a process still has to be polled.
- Changed: package `extension` gains `Env.Deliver`, `Env.WrapOwned` and
  `Env.OnClose`, the `Delivery` type and `ToolEnv.Deliver` (nil when the
  tools run in another process); a program that implements `Env` adds the
  three. Package `tool` gains `BuiltinsWith`, `ProcessOption`,
  `WithExitNotice`, `ExitNotice` and `NoticeTail`, and `Process` takes
  options. `ext/agents` gains the `ControlTool` constant and dax-agents
  owns `explore_background`, `task_background` and `background_agents`;
  `ext/coding` gains `ExitTrigger`.
- Added: `show_reasoning` in your config and the `-show-reasoning` flag
  start the terminal client with every reasoning row expanded, as Ctrl-R
  with no row selected does; Ctrl-R still toggles. Default false, and
  refused in a project's file. Reasoning stays where it is, folded with
  the quiet calls around it; the setting only picks whether it starts
  expanded. `dax attach` reads no config and starts collapsed.
- Dependencies: agentconsole v0.0.22, for `console.WithReasoningShown`.

## v0.0.41 - 2026-11-25

- Dependencies: agentconsole v0.0.21, up from v0.0.18. The terminal
  client draws a dim `turn N · ...` header above every response (a stop
  of the row cursor, so ctrl+p takes one more press per response) and
  folds quiet tool calls (ended, not failed, allowed by the policy with
  or without a reason, at most 5 lines and 400 runes of output) into one
  line a turn, such as `ran 2 bash · 3 lines
  out`; ctrl+o expands it. A pasted line loses bidi controls, and
  ctrl+v's paste lands only if the input is still on screen. Its
  `toolview.Bare` and `toolview.Summarizers` (`console.WithToolSummarizers`)
  are now available to dax's renderers; dax#214 follows up to use them.
- Changed: `extension.Extension` has a `Summarizers` field beside
  `Renderers`, and `extension.Summarizers` merges them for a front
  (two extensions summarizing one tool are an error); the terminal
  client gets them through `console.WithToolSummarizers`, in the TUI
  and in `-attach`. A collapsed bash call reads `○ $ ls`, not `○ bash
  $ ls` (and `background`'s likewise), and dax-coding sums up a folded
  run of bash calls as `ran 3 commands: mkdir, cd, touch` (with `· 1 failed` when a command
  exited non-zero or timed out) and a folded
  run of reads as `read a.go, b.go` (`toolrender.Summarizers`, #214).

## v0.0.40 - 2026-11-16

- Dependencies: openresponses and its anthropic and gemini providers
  v0.0.22, up from v0.0.21; agentkit v0.0.21, up from v0.0.20;
  anthropic-sdk-go v2.10.0 (module `github.com/anthropics/anthropic-sdk-go/v2`),
  up from v1.84.0, the version the anthropic provider requires, so a
  program built on dax can take providers/anthropic v0.0.22 (#212).
  What changes for you:
  - Claude requests go out under API version `2026-10-21`; on the
    vertex provider that version is the request body's
    `anthropic_version`, where it was `vertex-2023-10-16`.
  - On the anthropic provider with `ANTHROPIC_API_KEY`, the key goes
    as `Authorization: Bearer`, where it went as `X-Api-Key`; a proxy
    you name with `ANTHROPIC_BASE_URL`, which the SDK still honours
    there, must read the bearer token. The headers in
    `ANTHROPIC_CUSTOM_HEADERS` are now sent too, where the SDK left
    them out once it had found that key. The key is still the one
    credential sent: no `ANTHROPIC_AUTH_TOKEN` or profile goes beside
    it.
  - A Claude turn still paused (`pause_turn`) when the adapter's eight
    continuations run out ends the run cut at the output limit, where
    it finished done with what it had: `-p` exits 7 and `-result` names
    `cut`, with `anthropic.stop_reason` `pause_turn` in its details.
  - A Gemini answer cut with finish reason `CONTINUATION` is continued
    by the adapter, up to eight times; one it cannot continue ends the
    run cut, exit 7, with `gemini.finish_reason` `CONTINUATION` in the
    details, where the run failed with `model_error`.
- Changed: on the anthropic provider, the key `api_key_command` prints
  is sent as `Authorization: Bearer`, where dax sent it as `X-Api-Key`,
  so both key paths use the header anthropic-sdk-go v2 sends
  `ANTHROPIC_API_KEY` in. A command that prints an auth token in place
  of an API key now works too (#212).
- Changed: under `dax serve -a2a`, a switch of model by an attached
  view no longer folds the A2A callers' conversations at the new
  model's budget, nor yours at theirs: each caller's conversation keeps
  the budget of the model it stays on, the session's when serve
  started, and the switch sizes your budget alone (agentkit v0.0.21's
  per-conversation budget, in place of the smaller of the two from
  #207). A start whose window is unknown leaves the callers with no
  budget: they fold when asked or when the provider refuses the
  length (#212).

## v0.0.39 - 2026-11-16

- Fixed: an MCP server's OAuth sign-in no longer cuts the page the
  browser is sent on its redirect: dax ended the callback's server at
  once when the redirect arrived, which could close the connection
  before "Signed in" was written and leave the browser a reset page.
  The server now finishes the response it has started, a second at
  most, before it stops (#210).

## v0.0.38 - 2026-11-16

- Dependencies, in one step: openresponses and its anthropic and
  gemini providers v0.0.21, up from v0.0.20; agentsession v0.0.40, up
  from v0.0.39; agentturn, agentturn/session, front/a2a and tools/a2a
  v0.0.41, up from v0.0.40; agentmemory v0.0.14, up from v0.0.13;
  agenteval v0.0.17, up from v0.0.16; agentkit v0.0.20, up from
  v0.0.19; agentconsole v0.0.18, up from v0.0.17; anthropic-sdk-go
  v1.84.0, up from v1.78.0, and genai v1.77.0, up from v1.72.0, the
  versions the providers require. What changes for you:
  - An answer the provider ended incomplete with an empty reason ends
    the run cut at the output limit, where it ended done: `-p` exits
    7 and `-result` names `cut` with cause `max_output_tokens`, and
    the terminal client says the answer was cut (agentturn v0.0.41).
  - After `/model`, or plan mode's `plan_model` and `act_model`, the
    next compaction's summary is asked of the model the session now
    runs, under `-compact-server` too, where it was always asked of
    the model the session started with; the local summary is still
    asked at reasoning effort none, fitted to that model (agentkit
    v0.0.20).
  - A session with dax-memory and no `memory.index_scopes` no longer
    records `memory_read` taken away on its first request: the tool is
    offered only while the conversation's last render left the block
    out (agentkit v0.0.20).
  - The terminal client drops control characters and bidirectional
    formatting characters from text it did not write before drawing
    it: a carriage return or an escape sequence in a tool's output or
    a call's subject can no longer draw over the permission panel, and
    a panel's question, subject and address are cut to three rows,
    which ctrl+o expands (agentconsole v0.0.18, agentconsole#56).
  - A Gemini response that ends with finish reason `CONTINUATION`
    still fails with `model_error`, code `continuation`, after one
    request, as before: the gemini provider turns off the SDK's
    automatic continuation, which genai v1.74 turned on unbounded.
  - anthropic-sdk-go records a span for each API call and sends trace
    headers when a program registers a global OpenTelemetry tracer
    provider or propagator. dax registers neither, so nothing is
    traced or sent; a program built on `dax.Main` that registers them
    gets the spans, which `ANTHROPIC_OPEN_TELEMETRY=false` turns off.
  - The chatcompletions provider and Gemini request logprobs only on
    the `message.output_text.logprobs` include, and each provider
    reports the service tier that served a response. dax asks for
    neither.

- Changed: an extension whose `Kit` options set
  `agentkit.WithAfterToolCall` no longer fails the session's start:
  agentkit v0.0.20 chains the option, so its hook runs on the main
  agent after every extension's `AfterToolCall`, each once a call.
  `extension.Extension.AfterToolCall` is still the way to reach the
  sub-agents too (agentkit#139).

- Changed: dax cleans text it did not write with agentconsole's
  `view.Clean`, the one cleaner the terminal client uses, where it had
  its own with the same set of characters: the REPL, `-p`, ACP's
  titles, the start lines, notices, errors and the status line. What
  reaches you is the same, but for a byte that is not UTF-8, which is
  now shown as U+FFFD where it was passed on as it came unless a
  control character was beside it. The status line's segments and the
  `@` completions are cleaned as one row (`view.CleanLine`), a newline
  or tab in them a space.
- Fixed: a character a child's standard error, an MCP server's
  diagnostics or an executor's split across two reads reaches the
  terminal whole, where a control character in the same read made it
  U+FFFD and a stray byte; the cleaner holds back a character cut at
  the end of a read until the next read completes it. A cut character
  the next read does not continue shows as one U+FFFD, and one a
  process's output ends inside is dropped; each start of an MCP server
  cleans its output on its own, so nothing of one start joins the next.

- Fixed: a switch of model, by `/model`, plan mode's `plan_model` and
  `act_model` or an attached view, takes the new model's context
  window (the vendor's, under your `context_window` for it and the
  project's), and a compaction budget sized from the window is sized
  again from the new one from the next request, and said; a `-compact`
  budget stays. A budget sized for a 200k window no longer outlives a
  switch to a 32k model. `-context-window` is the start model's alone.
  The next fold's summary is asked of the new model (agentkit v0.0.20).
  Under `dax serve -a2a` the callers stay on the start model and share
  the session's compaction, so a switch applies the smaller of their
  budget and the new model's: after a switch to a larger window you
  fold at the callers' budget, after one to a smaller window they fold
  at yours (#207).
- Fixed: under `-compact-server` on a provider without a compaction
  endpoint, a start whose window is unknown builds no compaction, as
  before; a switch to a model whose window is known then says so and
  sizes no budget, and the record says none is in force (#207).
- Changed: a session whose model's window is unknown at the start
  builds its compaction with no budget, so a switch to a model whose
  window is known sizes one; nothing folds for its size until then,
  but `/compact` folds, where it said compaction was off, and so does
  the loop's retry after a context-length refusal (#207).
- Changed: a session whose window is unknown at the start records
  `budget_from: "window"` with a budget of 0 in `dax:context_from`,
  where it recorded `off`: its compaction is built and folds when
  asked (#207).
- Added: a change of the settings that shape requests, by a switch of
  model, is recorded where it happens (a change of where the window
  came from alone is not), as a `custom` entry, `ns` `dax`, holding
  the new `dax.context` and `dax:context_from`; so is a resume under
  settings other than those the record last had, where the record
  said nothing (agentsession RFC 0001, Header) (#207).
- Fixed: the terminal client's status line shows the context used
  against the window of the model the session switched to, where it
  showed nothing for a model whose window only its vendor reports
  (#207).
- Changed: `agent.Session.ContextWindow`, the window the session
  resolved for the model it now runs (#207).
- Changed: `agent.Options.WindowOf`, the window of a model by name,
  which a switch of model sizes the context by; nil keeps the context
  the session opened with (#207).

## v0.0.37 - 2026-11-15

- Dependencies, in one step: agentturn, agentturn/session, front/a2a
  and tools/a2a v0.0.40, up from v0.0.39; agentkit v0.0.19, up from
  v0.0.18; agentconsole v0.0.17, up from v0.0.16; agentsession v0.0.39,
  up from v0.0.38; agentmemory v0.0.13, up from v0.0.12; agentsmd
  v0.0.6, up from v0.0.5; agenteval v0.0.16, up from v0.0.14;
  openresponses and its anthropic and gemini providers v0.0.20, up from
  v0.0.19. What changes for you:
  - A response the provider's content filter refused, or a final
    answer its output limit cut, ends the run stopped (cause
    `content_filter` or `max_output_tokens`) where it ended done, and
    the record writes such a run `aborted` with the cause as its ref.
    The refused response's tool calls are never run.
  - The terminal client shows a message's refusal, and says under the
    conversation when the provider refused or the output limit cut
    the answer (agentconsole v0.0.17).
  - The provider adapters refuse an input that would end on an
    assistant turn their provider continues as a prefix
    (openresponses v0.0.20).

- Added: `memory.index_scopes` in your config (`["user"]`,
  `["project"]` or both; none by default) renders those scopes of the
  memory block as an index, each entry its heading and its description
  or first line, and offers `memory_read`, which reads one entry whole
  and runs unasked, to the main agent, the sub-agents and the
  background pass (agentmemory#55).
- Fixed: the background memory pass and `/memory undo` forget an entry
  only while it holds what they read, in one step in the store
  (agentmemory's conditional forget), so a save landing between their
  check and the forget is kept and the entry named as changed
  (agentmemory#53).
- Changed: `memory.WithIndex`, the scopes the block renders as an index
  (agentmemory#55).

- Changed: `agent.Info.AgentsMDKept` is gone: a cut AGENTS.md file's
  bytes sent are its omission's `Kept` in `Info.Omitted`, agentkit's
  from agentsmd, where dax read them back from the marker's wording
  (agentkit#140).

- Changed: an A2A caller's skill catalogue (`dax serve -a2a`), and its
  sub-agents', leaves out the skills the model wrote for you under
  `~/.dax/learned`, their names and descriptions too, where it listed
  them; `dax serve -a2a` no longer warns at start that it does
  (agentkit#129).

- Fixed: a run-end snapshot whose patch is over `snapshot_max_bytes`
  records, in its `agenteval:snapshot` entry, the commit it applies to
  and its size beside the error, which `-result` names too, where the
  entry kept the error alone (agenteval#79).

- Added: a run the provider's content filter refused prints the
  refusal and its category, `[refused: cyber] ...`, in `-p` and the
  REPL, where the refusal was never shown; its end line is
  `[refused · ...]`, `-p` exits 6, and `-result` says reason `refused`
  with the cause `content_filter`, the refusal and the provider's
  details. A final answer the output limit cut says so and ends
  `[cut · ...]`, `-p` exits 7 and `-result` says reason `cut`. Over ACP the
  editor is sent the refusal line as the agent's message, and a loaded
  session's refused turn shows its refusal, and the first stops the
  prompt `refusal` and the second `max_tokens`; the
  terminal client shows both through agentconsole v0.0.17 (#206).

- Changed: the header members that identify a run are named
  `dax:<name>`: `dax:workspace`, `dax:executor`, `dax:box`,
  `dax:servers_workspace`, `dax:servers_workspaces` and `dax:origin`,
  where they were `dax.<name>`, so a comparison of configurations
  (agenteval v0.0.16's, which compares `<slug>.<name>` members) no
  longer reads two runs' workspaces as two configurations. Where the
  context's budget and window came from moves out of `dax.context`
  into `dax:context_from` (`budget_from`, `window_from`), so the same
  budget set by a flag and by the config file is one configuration.
  `dax.context` and `dax.profile` keep their names. A session recorded
  before, its members `dax.<name>`, is still read (`-list`, `-resume`,
  `/resume`); a dax before this one does not read the new names
  (agenteval#69, agentsession#299).

- Added: the header's `dax.context` records the caps on a tool's
  result (`bash_max_output`, `mcp_max_output`) and the `AGENTS.md`
  chain's budget (`agents_md_budget`, `agents_md_project_budget`) in
  force, defaults included, so two sessions that differ only in one of
  them compare as different configurations (#174).

- Changed: `dax execute -kind container` refuses to start without a
  `-ref` that is the digest of the image the container runs
  (`sha256:<64 hex>`), as agentworkspace RFC 0001 §12 requires; the
  error says to pass the container's ID as `-instance` (and a lasting
  name as `-project`), and `-ref`'s help says so. `dax box up` prints
  the executor line the box host runs, with the digest, the container
  and the box's name, and the box host (`-box`, `dax box up`) refuses
  at start, naming the box, when docker reports no image digest for
  it, where it started the box's executor with its name as the ref
  (#203).

- Fixed: a session's "yes, always" grants (`a`) come back when the
  session is resumed (`-resume`, `/resume`), rebuilt from the
  activations and revocations its record holds, and dax says on
  standard error which rules came back; a resumed session asked again
  for calls the person had already allowed. Only the conversation's own
  grants come back: a sub-agent's, such as the memory pass's, stay its
  own (#186).

- Fixed: your PostToolUse hooks run for the sub-agents' calls too
  (`explore`, `task`, the memory pass), where they saw the main agent's
  alone (#187).
- Changed: `extension.Extension.AfterToolCall`, an extension's hook on
  each call's result, which the session composes in the extensions'
  order for the main agent and, through the new
  `extension.Env.ChildAfterToolCall`, every sub-agent; an extension
  whose `Kit` options set `agentkit.WithAfterToolCall`, which would
  replace every other's, fails the start naming it and the extension
  whose hook it would replace (#187).

- Added: a peer's call that its policy escalates to the caller (`dax
  serve -a2a -a2a-escalate`, or any front/a2a agent that does) is put to
  you as the call it is, naming the call, the peer's reason and the
  peer, and your approval, or your refusal and its note, goes back on
  the same task, where the call failed input-required. A call you are
  not asked about (you cancel the question, or nobody can be asked) is
  refused on the task, saying so, rather than put to you again as a
  text question (#83).

## v0.0.36 - 2026-11-08

- Added: `-p` records the workspace a run left (#191). In a git work
  tree, the run's `env` entry names the commit it started from (`vcs`:
  revision and dirty), and when the run ends dax appends the tree's
  change against that commit (`git diff --binary`, untracked files that
  are not ignored included) as agenteval's `agenteval:snapshot` entry,
  after the run's last entry, with its digest; a tree dirty at the start
  also gets the change it started with, its base `start:<commit>`. It
  is read through the workspace the tools act in, through an index of
  its own, so the repository's index and work tree are not touched.
  `-result` names the entries (`snapshot`, `start_snapshot`).
  `-snapshot=false` turns it off. A patch over `snapshot_max_bytes`
  (8 MiB by default, your config only) is recorded with its size and no
  patch. agenteval v0.0.15's harbor import (agenteval#78) scores such
  a run at its end rather than at the snapshot.
- Changed: added `tool.GitDiff`, the workspace's change against a commit read
  through its `Exec`, and `agent.Session`'s `StartSnapshot` and
  `EndSnapshot`, for a front built on dax (#191).
- Dependencies: agenteval v0.0.14, up from v0.0.13, for its snapshot
  entry (`agenteval.NewSnapshot`) (#191).

## v0.0.35 - 2026-11-08

- Changed: an AGENTS.md file over `agents_md_budget` is cut at the last
  line that fits and sent, followed by agentsmd's line
  `[agentsmd: N bytes of PATH left out over the budget]`, instead of
  being left out whole; the files after it are still left out whole.
  The start notice says so in the terminal client, the REPL, on `-p`'s
  standard error and to an editor (`-front acp`): `AGENTS.md: cut PATH
  at N bytes, M bytes left out[, and left out K files after it], past
  ...`. `/tools` and `-v` list the cut file as `truncated`, with the
  bytes sent and the bytes left out (#197).
- Dependencies: agentsmd v0.0.5, up from v0.0.4, for
  `Options.Truncate` (#197).
- Changed: `agent.Info.AgentsMDKept`, the bytes of a cut AGENTS.md file
  the model was given, ahead of the marker (#197).
- Changed: the AGENTS.md files' budget is 64 KiB, up from 32 KiB, so
  dax's own AGENTS.md (33 KB) reaches the model in a session started in
  this repository (#190).
- Added: `agents_md_budget`, the most bytes the AGENTS.md files may
  take together, yours first; 1024 to 1048576, default 65536. A
  project's file may set it only lower, and then it bounds the
  repository's files alone, after yours, so a repository can make its
  own instructions cost less but never raise the total or push yours
  out (#190).
- Added: a file left out for the budget is said as the session starts,
  without `-v`: one line in the terminal client (which waits for Enter
  on a terminal, as for a warning), in the REPL, on `-p`'s standard
  error, and to an editor (`-front acp`), which has no start line, as an
  agent message ahead of the first prompt's reply and on standard
  error; it names the file, its size, how many files after it went too,
  the budget and the setting that raises it (#190, #194).
- Changed: dax's own AGENTS.md is 11 KB, down from 33 KB. Its layout is
  a map of packages, one line each, with `docs/design.md` for the
  detail. The changelog, commit, pull request and release procedure is
  the repository's `release` skill (`.dax/skills/release`), which a
  session loads when it does that work (#193).
- Changed: `agent.Options.AgentsMDBudget` and `AgentsMDProjectBudget`,
  and `agent.Info.AgentsMDBudget` and `AgentsMDProject`, the bound the
  chain was read under (#190).
- Added: an MCP server's tools can be held back until the model asks
  for them (#189). `mcp_servers.<name>.defer` is `true` or `false`;
  left out, a server whose tool definitions pass 8 KiB
  (`agent.MCPDeferBytes`) is held back, decided once per session. A held
  tool is listed in the instructions by name and summary and loaded with
  `tool_search`, then sent from the next request on, after the tools
  already sent, for the rest of the session; the record has it as
  `tools_added`, and `/resume` keeps it loaded, even when the run
  stopped before the request that would have carried it. Its calls are decided by
  its rules as before, and a held server's own instructions wait for
  its first load. A project's file may set `defer` to `true` alone,
  and `dax workspace -servers` refuses it. `/mcp` shows each server's
  deferred and loaded counts, `/tools` marks each held tool.
- Added: dax-toolsearch (`ext/toolsearch`), the extension that does it
  (agentkit's `WithToolSearch`), with the one rule allowing
  `tool_search`; `dax.WithoutExtension("dax-toolsearch")` sends every
  definition as before.
- Changed: `extension.Env.DeferMCP`; `agent.MCPServer.Defer`,
  `agent.MCPServerInfo.Deferred` and `Loaded`, `agent.Info.Loaded`,
  `agent.MCPDeferBytes`.
- Dependencies: agentkit v0.0.18, which brings `WithToolSearch`
  (agentkit#130): a held tool's load read back from the record's
  `tool_search` outputs (agentkit#132), a held server's MCP
  instructions sent only once one of its tools is loaded (agentkit#133),
  and `Config().Instructions` equal to the first request's
  (agentkit#134).

## v0.0.34 - 2026-11-06

- Changed: `extension.WithOwnGrants` and `OwnGrants`: a sub-agent's run
  marked so keeps the person's "yes, always" to its asked calls to
  itself, under its own grant scope (#160).
- Added: `-front acp`, dax in an editor (Zed and others) over the Agent
  Client Protocol v1 on standard input and output: sessions (each a dax
  session under the same settings, policy and record), prompts with
  text and embedded resources, streamed messages and tool calls, the
  editor's permission prompts (allow once, reject, allow always for the
  session when dax offers a rule), cancel, the modes Shift-Tab cycles,
  prompt templates and MCP prompts as commands, `session/load` of this
  project's sessions replayed from the record (one already open in
  this dax refused), and the editor's stdio
  MCP servers on this machine under `-trust-mcp`, their `env` given to
  that server alone and redacted from its output. The `cwd` must be the
  directory dax started in or below it (#167).
- Changed: `agent.Session.AddEditorMCP`, `Conversation`, `Recorded`,
  `agent.Unstamped` (#167).
- Added: plan mode (`/mode plan`, `-mode plan`, Shift-Tab between
  acceptEdits and dontAsk; a project's `default_mode` may pick it):
  reads and read-only commands run, `write` and `edit` are denied over
  any allow, everything else that would ask is refused in plan's words,
  and the model's `exit_plan_mode` puts its plan to you, shown whole.
  Approving it moves the session to acceptEdits (recorded as `plan
  approved`) and, with `act_model` set, to that model before the call
  runs (without it, back to the model you had before plan mode, unless
  you chose another in it); `plan_model` is the model plan mode moves to, and leaving plan
  mode another way (Shift-Tab, `/mode`) puts back the model you had
  before it. Refused bare in
  every other mode, and to an A2A caller (#147).
- Changed: `policy.ModePlan`, `policy.PlanNote`, `policy.Refuses`,
  `policy.PlanAsks`; an extension's `ModeRules` may name any mode;
  `extension.Env.SetMode`; `ext/plan` (dax-plan); `toolrender.Plan`;
  `agent.Options.PlanModel` and `ActModel` (#147).
- Added: a background memory pass after a run, your config's
  `"memory": {"background": "auto"}` or `-memory-background auto`
  (off by default; a project file cannot set it): a child agent with
  the memory tools alone, recorded as a subsession of the conversation,
  writes unasked through a policy source of its own, changes only
  entries a pass wrote (it asks about yours), lands a write or a forget
  only if the entry is unchanged since it read it to decide the call
  (before asking you), keeps each scope within the
  memory block's bound, stops at 8,000 tokens, skips a run with no tool
  call and under 500 output tokens, and tells you `memory updated: …`;
  a run that reached an MCP server or a remote agent gets propose
  instead. `/memory undo` reverts the latest pass, entry by entry
  (#160).
- Added: `"background": "propose"`: the pass runs at the start of your
  next prompt and asks about each write as a sub-agent's call is asked;
  the REPL's `a` allows the offered rule to the passes alone for the
  rest of the session (the model you talk to still asks before its own
  memory writes); a sub-agent's asked call gets `a` too. Under `-p` and
  `dax serve` no pass runs at all, `auto` or `propose`, and dax says so
  once (#160).
- Changed: `extension.Extension.BeforePrompt`;
  `agent.Session.QuestionOffer` and `GrantQuestion`, "yes, always" for a
  sub-agent's asked call (#160).
- Changed: `memory.New` takes options (`WithBackground`, `Background`),
  `memory.Undo`; `extension.Env.Kit`; `agent.Options.MemoryDir`,
  `Session.MemoryDir` and `Session.Dir` (#160).
- Changed: `extension.Extension.AfterRun` and `extension.Run`: a hook
  every extension may take, told after each run of the person's main
  agent what it called, whether a call reached an open world (an MCP
  server's tool, or one annotated open-world, which dax-a2a's peers now
  are) and its output tokens, off the loop, the session waiting for it
  before it closes (#160).
- Added: a URL MCP server can sign in with OAuth (`"oauth": {}`, or a
  `client_id` registered for you): discovery from its 401, dynamic
  registration, consent at a printed URL with the redirect on a
  loopback port held from the start and answered only with the
  sign-in's own state, a `client_secret_env` secret read from its
  variable and never kept, the grant kept in `~/.dax/mcp-tokens.json` (saved
  under a lock between dax processes) and refreshed by later sessions; the access token goes to the server's
  origin alone, and the sign-in's requests to the authorization servers
  its metadata names, one on this machine's loopback only for a server
  on loopback itself. Your file only (#175).
- Added: a URL server that refuses streamable HTTP (a 4xx to its first
  `initialize`, and an SSE stream opening with its `endpoint` event to
  a GET) is reached over HTTP+SSE, and you are told once (#175).
- Added: your own PreToolUse and PostToolUse hooks (config `hooks`, your
  file alone), under Claude Code's protocol: exit 2 or a deny refuses a
  call with the hook's words, ask asks, and allow answers the
  project's or the fallback's ask, never your ask rules, a deny or an
  A2A caller's call; PostToolUse's word reaches the model after the
  result. A `command` line runs through `/bin/sh -c` as Claude Code's
  does, a relative program is the one beside your config, and a
  PreToolUse hook that cannot answer (does not start, cannot find its
  program, is killed, times out) refuses the call (#148).
- Changed: `extension.Extension` has `PolicyHooks`, hooks inside the
  policy engine's decision (`Decide`, folded strictest-wins; `Answer`,
  which may lift a rank-0 ask), for every extension; `extension.Env` has
  `HostEnv`, the environment a process started on this machine gets,
  less the session's secrets; `ext/hooks` is public, its `Command` a
  `Shell` line or an `Argv` (#148).
- Changed: `agent.Options` has `Recorder`, a recorder the caller opened,
  and `agent.HeaderOf`, `agent.SessionOptionsOf` and `agent.Build` run a
  dax configuration under agenteval's `Runner`: the run's session has
  the header, environment entries and instruction parts a session of
  dax's own has, its sub-agents link to it, and `Build` refuses a
  recorder whose header is not dax's before it writes anything into
  it (#144).
- Fixed: an A2A caller is no longer offered the tools the person keeps
  to themselves (`memory_*`, `skill_manage`, any extension's
  `PersonOnly`): its requests and its sub-agents' leave out their
  definitions, and the agent card does not name them (#157).
- Fixed: an A2A caller's requests, and its sub-agents', no longer carry
  the person's own instructions (`~/.dax/AGENTS.md`, `agents_md_global`);
  the project's AGENTS.md chain still reaches them, and the caller's
  record holds the text it was sent (#157).
- Changed: `extension.Env` has `ChildBeforeModelCall`, the hook a
  sub-agent's configuration takes so a caller's sub-agent requests leave
  out what is the person's own, and says a read's images to a
  sub-agent model that takes none (#166).
- Changed: `extension.Env.AgentsMD` takes a context: on an A2A caller's
  context it is the chain without the person's own files, so an
  extension cannot hand them to a caller (#157).
- Fixed: a file of the project's AGENTS.md chain that `agents_md_global`
  also names is the project's: an A2A caller's requests keep it (#157).
- Fixed: `dax serve -a2a` also refuses a workspace inside `~/.dax`, a
  `memory_dir` or the session store (`~/.dax/memory`, say); the README
  names what the check cannot see (#157).
- Fixed: `dax serve -a2a` refuses to start over this machine's directory
  when it holds `~/.dax`, the `memory_dir` or the session store (serving
  from the home directory, say), where a caller's reads and searches
  would reach the person's memory, learned skills and sessions (#157).
- Added: `dax serve -a2a` warns at start when the catalogue lists skills
  the model wrote (`~/.dax/learned`), naming them: callers are refused
  their bodies but still read their names and descriptions (#159).
- Fixed: an A2A caller (`dax serve -a2a`) no longer reads or writes the
  person's memory or learned skills. Its requests, and its
  sub-agents', carry no memory block (the `user` scope included), and
  its conversation's record holds none; `memory_search`,
  `memory_save`, `memory_patch`, `memory_forget`, `memory_insert` and
  `skill_manage` are refused to it outright, asking no view; the
  `skill` tool serves it only installed skills, never one under
  `~/.dax/learned`. A learned skill's name and description are still
  in a caller's catalogue until agentkit can leave a part out per
  conversation (#157, #158, #159, #161).
- Documented: `-max-tokens` and `-max-cost` are each session's: `/new`
  starts the count from nothing and `/resume` from what that session's
  record says it spent, as `-resume` does (#13).
- Fixed: `/resume` no longer lists or continues an A2A caller's
  conversation: `OpenPeer` marks its header `"dax.origin": "a2a"` and
  `Session.Sessions` leaves such a session out (#164).
- Fixed: an `@<server>:<uri>` mention whose URI ends as an image's name
  does (`@docs:shot.png`) is the server's resource, no longer taken as
  an image path and refused; a resource's text is cut on a character's
  boundary, and a line's mentions attach at most 256 KiB in all;
  `agent.Session.IsMCPMention` (#176, #166).
- Fixed: images reach only a model that takes them, judged at each
  request by the model it names: a sub-agent's `read` of an image is
  judged by the sub-agent's own model (a text-only sub-agent model was
  sent the image), and the images a conversation already holds are
  said, not sent, after `/model`, a resume or `/resume` moves it to a
  model that takes none; the record keeps them (#166).
- Changed: `extension.Extension` has `PersonOnly`, the extension's
  tools an A2A caller is refused outright, and `extension.Env` has
  `Caller`, which says whether a context is an A2A caller's.
  `agent.PersonOnlyNote` is the refusal's reason.

- Added: images. `read` returns a PNG, JPEG, GIF or WebP file (by name
  and first bytes, up to 5 MiB) as the image, through the workspace's
  files on any workspace, and the session shows it only to a model
  whose vendor says it takes images (`modelinfo.Info.Images`: Anthropic's
  `image_input`, OpenRouter's input modalities, Ollama's `vision`),
  telling any other model it is not shown, judged at each request by
  the model it names (a sub-agent's by its own; images held are said
  after `/model` or a resume to a model that takes none), before the
  recorder takes it, so the record says what the model was sent.
  `@path.png` in a typed line
  attaches the workspace's image file to your message, read through the
  workspace as `read` reads one, nothing outside it. New sessions
  keep media as blobs beside the log (header `media: sidecar`), read
  back on resume. `agent.Options.TakesImages`, `agent.Session.Image`,
  `tool.ImageType`, `tool.ImageURL`, `tool.MaxImageBytes` (#166).
- Changed: a new session's header says `"media": "sidecar"`; a reader
  built on agentsession before sidecar media refuses such a session's
  item that names a blob (#166).
- Added: `servers_workspaces`, more servers workspaces by name, each as
  `servers_workspace` is with a `token_env` of its own, so a session
  reaches several hosts' secret-holding servers. Across them (and
  `servers_workspace`, named `servers`) no token or variable, server
  name, workspace or hub port is shared. The header records them under
  `dax.servers_workspaces` as an object by name, while
  `servers_workspace` keeps its own form under `dax.servers_workspace`,
  so an older dax still reads it beside them; `-list` and the start line name
  each. `agent.Options.ServersWorkspaces`, `agent.ServersBeside`,
  `agent.ServersWorkspacesOf`; `config.Settings.Servers` (#123).
- Fixed: a box session records the image the box ran. The box host
  starts `dax execute` with the image's digest as the workspace's ref,
  the container's ID as its instance and its own machine as the host,
  and the box's name as `-project`, the project's identity, so the env
  entry shows a rebuild while `-list`, memory, the MCP trust, saved
  grants and the header's `dax.workspace` still know the project by
  the name (#155).
- Added: `dax execute -project NAME`, the project's identity when
  `-ref` is not it; the executor's capability carries it (`project`).
- Added: `@<server>:<uri>` in a typed line attaches that MCP server's
  resource (`resources/read`) after the line, once, cut at 100 KiB,
  recorded as composed from the resource (`instructions_part`, source
  `dax.mcp_resource`) and untrusted, never as your words; the terminal
  client completes `@` from the servers' resources (agentconsole's
  `WithCompletion`). `agent.Session.MCPResources`, `MCPMentions` and
  `agent.MCPResource` (#176).
- Added: an `AGENTS.md` below the start directory also arrives when a
  `bash` line reads or writes in its directory (`cat svc/main.go`, a
  redirect), as the line's facts claim names, and the `explore` and
  `task` sub-agents are given the files their own work reaches, as the
  main agent is (#170).
- Changed: `extension.Env` has `ChildBeforeTurn`, the turn hook a
  sub-agent's configuration takes; an `Env` implemented outside dax
  needs it (#170).
- Added: `/name <text>` names the session (agentsession's `info`
  entry), and `-list`, `/resume` and a resume's start line show it.
  `/resume` lists this project's sessions, newest first and numbered;
  `/resume <n|ID|name>` continues one in place over the live settings,
  as `/new` does. `dax attach` refuses both. `agent.Session.SetName`,
  `Name`, `Sessions` and `agent.Info.Name`; `-list`'s summaries carry
  names (#164).
- Added: `/new` (alias `/clear`) starts a new session in place, in the
  REPL and the terminal client, over the settings you changed during
  this one: the model, reasoning, the permission mode and the servers
  `/mcp add` started. This session's grants, forwards and held calls
  stay with its record. `dax attach` refuses it. `agent.Session.Reopen`
  opens the session a front moves to; `Session.Close` may be called
  twice (#13).
- Added: the model can write a skill and use it in the same session.
  `skill_manage` (create, update, delete; it asks) writes to
  `~/.dax/learned`, refusing a name the project's or your skills hold,
  and the catalogue lists the skill from the model's next turn
  (agentkit's `ReloadSkills`, at a turn's start, when no call is being
  decided). Its `allowed-tools` grant nothing until you run
  `/skills approve <name>`, which records its frontmatter's digest in
  `~/.dax/skill-approvals.json`, and then only under `-trust-skills`.
  With no skill directory the `skill` tool is now offered over the
  empty learned directory. `extension.Env` has `ReloadSkills`, and
  `agent.Session` `UserDir`; an `Env` implemented outside dax needs the
  method (#159).
- Added: `conversation_search` (agentkit's `WithSessionSearch`), which
  finds what an earlier session of this project said, unasked: this
  workspace's top-level sessions, not the calling one, its output
  marked untrusted. An A2A caller's search fails before anything is
  searched (`agent.ErrPeerSearch`), so a caller never reads your
  conversations. `extension.Env` has `SearchScope`, the scope every
  search of the store takes, and `agent.Session.SearchScope` is it;
  an `Env` implemented outside dax needs the method (#157).
- Added: an archive beside each memory scope, `user-archive` and the
  project's `project-…-archive`, which the model adds passages to with
  `memory_insert` (it asks, as every memory write does) and finds with
  `memory_search`; the memory block never shows it (agentkit's
  `WithMemoryArchive`). `memory.ArchiveScope` names one (#161).
- Added: the `explore` and `task` sub-agents see the memory block and
  can search memory with `memory_search`; they cannot write it. Their
  sessions record the block as memory parts with each entry's trust,
  and `task`'s the AGENTS.md chain as its part, where it was text of
  the sub-agent's own prompt (#158).
- Changed: `extension.Extension` has `SubagentTools`, read-only tools an
  extension owns that the sub-agents take too, and `extension.Env` has
  `SubagentTools()`, every extension's; an `Env` implemented outside dax
  needs the method (#158).
- Dependencies, in one step, since agentsession v0.0.38 writes a format
  older readers refuse: agentkit v0.0.17, up from v0.0.16; agentturn,
  agentturn/session, front/a2a and tools/a2a v0.0.39, up from v0.0.37;
  agentsession v0.0.38, up from v0.0.37; agentconsole v0.0.16, up from
  v0.0.15; agentpolicy v0.0.20, up from v0.0.19; agentworkspace,
  mcpworkspace and tunnel v0.0.12, up from v0.0.11; agenttool,
  mcpclient and mcpserver v0.0.30, up from v0.0.29; openresponses and
  its anthropic and gemini providers v0.0.19, up from v0.0.18. What
  changes for you:
  - Sessions are written as `agentsession/0.21`, and a session dax
    appends to is raised to it, after which a reader built on an older
    agentsession (an older dax, agentconsole before v0.0.16) refuses
    it. Upgrade every reader of a store first.
  - The terminal client labels a message by whose words it is: yours
    "user", one dax composed "not your words", and a line from a
    session recorded before this release "user (unclaimed)", since the
    format did not say then who typed it.
- Fixed: leaving `dax attach` with `/quit` leaves the served session's
  run going again. agentconsole v0.0.16 aborts a second time at exit,
  under a context its leaving does not end, which the attached view
  passed on and so stopped the run.
- Fixed: a `bash` call, or a `!` command, whose command exits while a
  job it started still holds its output gives the command's own exit
  status, where it said `exit 0` whatever it was (agentworkspace
  v0.0.12's `ErrCutShort`); and in a served or tunnelled workspace with
  no bash, `bash` tells the model so as it does on this machine, where
  the call failed with the wire's error.
- Changed: what you type at the REPL or in the terminal client, a
  prompt, a steer or a note with an answer, is recorded as your words
  (a trigger of kind `human`, source `terminal`, agentsession format
  0.21), where only an answer to a question named you; the terminal
  client labels it "user" rather than "user (unclaimed)". The output of
  a `!` command is recorded under no trigger, so it never reads as
  yours. `-p`'s prompt claims nobody (#183).
- Changed: a compaction keeps verbatim the messages the record holds as
  yours (agentturn's fold, agentkit v0.0.17), up to 8 KiB each and the
  newest of them up to a quarter of the budget in all, and `-p`'s
  prompt and the request a prompt template or an MCP prompt sends,
  which are not your words but are what you chose to send; where dax
  pinned every user message it did not know to be a `!` command's
  output, whoever sent it. Another message dax composed (an `AGENTS.md`
  below the start) is now folded like the rest (#173). A session
  recorded before this release names no prompt as yours, and nor does
  any record `-p`'s: after `-resume` or a head move, a compaction keeps
  a prompt the record leaves unclaimed as it keeps yours, within the
  same bound and total, but not a `!` command's output, which an older
  dax recorded unclaimed too, nor a message dax composed but a prompt
  template's or an MCP prompt's request, which the record names by its
  layer (`dax.prompts`, `dax.mcp_prompt`) and which is kept as when it
  was sent (#173).
- Changed: `dax serve` lets its own token claim who typed a line
  (agentturn's `WithTriggerClaims`, under dax's scope `dax.typed`), so
  what you type and answer in `dax attach` is recorded as your words,
  under the principal `attach`, where it was recorded as `control`. A
  principal without the scope still runs as `control` (#183).
- Added: `agent.Session` is an `agentturn.Deliverer` and an
  `agentturn.Accepter` (`Deliver`, `Accept`), so the terminal client
  and an attached view take a steer as soon as it is sent, even while a
  quiet tool runs, rather than holding it behind the tool, and a steer
  that misses the run's last drain starts a run of its own (#183).
- Changed: a model call refused because the key's or account's credit
  cannot cover it (openresponses v0.0.19's `insufficient_quota`,
  OpenRouter's 402 at a key's daily limit among them) is said in words
  at the REPL, under `-p` and in the terminal client: that the limit
  was reached, that it was not retried, the provider's own message and
  remedy, and that a shorter request may fit what is left (with
  `/compact` named where the front offers it); not the provider's raw
  JSON, which stays whole in the session's record. A body with no
  message of its own leaves the adapter's message standing (#15).
- Added: `/mcp` says where each MCP server's session is: live, ended
  (its process exited or its connection dropped; the next call to one
  of its tools starts it again), restarting, failed to start again with
  why, or closed (agenttool v0.0.30's `Remote.State`); a servers
  workspace that drops shows its servers ended. dax warns as a server's
  session ends, not only when a call starts it again, and
  `agent.MCPServerInfo` gains `State` and `Failure` (#126).
- Changed: the first result from an MCP server after it was started
  again tells the model, at its head, that the server was restarted and
  whatever it held is gone, in agenttool's words (`mcpclient.RestartNotice`),
  once; dax's warning and `dax.mcp.restart` entry stay as they were (#92).
- Changed: every refusal tells the model not to get the same result
  another way and to leave the choice to you, in dax's one wording: the
  terminal client's and `dax attach`'s permission panel now answer in
  the REPL's words (`client.WithAnswers`), where they said "The user
  refused this call."; `n` refuses and the run goes on, `s` refuses and
  stops it (agentconsole v0.0.16); a sub-agent's call declined when
  asked (agentturn's `DeclineText`), which tells the sub-agent to say
  so in its result, having no user of its own; a call `-p` refuses
  because nobody was there to approve it; and a call denied by default
  under `"fallback": "deny"` (agentpolicy v0.0.20's default note). A
  refusal's reason is recorded as the answer's reason too (#150).
- Added: the terminal client's status line from your config's `status`
  block: `position` (top, bottom), `style` (plain, powerline), the
  `segments` in order (agentconsole's: time, tokens, cost, model,
  context, retry, turn, session, verified, stopped; and dax's own:
  `user`, `dir`, `git`, the branch with ± when the tree is dirty, read
  where the tools act and again after each tool run, and `executor`,
  where the tools act, which then is no longer printed before the
  screen), and `colors` by segment, a color or, for a numeric segment,
  thresholds. The model segment names the model dax runs next and the
  context segment divides by the window dax believes. An unknown
  segment or color fails at start with the config's path; with no
  block the line is the client's default. Your file only.
  `tool.GitHead`, `agent.Session.Git` and `agent.Session.Model` give a
  front built on dax the same (#182).
- Fixed: an A2A caller of `dax serve -a2a` was decided under the
  person's permission mode, so under `bypassPermissions` (`-mode`,
  `-no-policy`, `/mode`, Shift-Tab) or `acceptEdits` a remote caller's
  `bash` or `write`, or its sub-agent's, ran with nobody asked. A
  caller's call is now held to the `default` mode: the session's engine
  folds in a floor, an engine of the same rules (the user's, the
  project's, the kept grants, a box's confinement) in `default`, which
  no switch touches. While a switch replaces the policy the floor
  reads the looser of the two modes, so no caller's call is decided
  under the looser rules unfloored. In `dontAsk`, the person's or a
  project's `default_mode`, a caller's call that would ask is refused
  without asking, as the session's own is (#145).
- Fixed: `dontAsk` turned every ask rule into a deny, so a user's ask
  carve-out cancelled deny rules (a call denied in `default` could run
  in `dontAsk`), and a box's `dax:box` asks refused every `bash`,
  `write` and `edit`, confined or not. The rules are now `default`'s,
  and the session refuses each call the engine would ask about, with
  `policy.DontAskNote`, asking no one (#145).
- Changed: Shift-Tab cycles `default`, `acceptEdits` and `dontAsk`
  only (`policy.Cycle`); `bypassPermissions` is reached by its name
  alone (`/mode`, `-mode`, `-no-policy`), so one key never turns every
  ask off (#145).
- Fixed: the model heard of a mode switch only with the next prompt,
  not in a run a steer (`Deliver`, `Accept`) or a `Resume` started.
  It is told at the next turn, a BeforeTurn of the session's, which
  also applies a switch waiting for the turn; an A2A caller's runs are
  not told (#145).
- Added: permission modes (#145). `default`, `acceptEdits` (`write`
  and `edit` run unasked but for a protected or secret-looking path;
  commands still ask), `dontAsk` (what would ask is refused, the model
  told not to work around it) and `bypassPermissions` (nothing asks).
  Pick one with `-mode` or `policy.default_mode` (a project's only
  stricter), change it with `/mode NAME`, Shift-Tab in the terminal
  client (agentconsole's `client.NextMode`) or over `dax attach` (the
  served `mode` command). The policy is rebuilt from the session's
  settings and replaces the engine's through agentpolicy's
  `SetPolicy`, recorded with the mode as its reason and a `dax.mode`
  entry; a switch during a run waits for its next turn; deny rules and
  scoped grants hold in every mode; the model is told at the next
  turn, whatever starts it; the status line's `mode` segment shows it. An extension adds
  rules in a mode with `extension.Extension.ModeRules`, held to its own
  tools; `agent.Session` gains `Mode`, `SetMode` and `NextMode`.
- Changed: `-no-policy` is `-mode bypassPermissions`: the policy is
  always built, the deny rules hold, and `/mode` can leave it, where
  before no policy ran at all for the session. In `bypassPermissions`
  the asks become allows and the fallback is set aside: under
  `"fallback": "deny"`, yours or a project's, a call no rule names
  runs, as under the old `-no-policy`, rather than being refused. `policy.Settings.Off` is
  gone, in favour of `Settings.Mode`.
- Fixed: "yes, always" offered a launcher's prefix as a rule:
  `bash -c 'echo hi'` offered `bash(bash -c:*)`, which allows any
  code, and so did `sh -c`, `python -c`, `env X=1`, `xargs`, `sudo`,
  `uv run`, `npm exec`, `docker run`, `git rebase` and many more. A
  prefix rule is offered now only for `ls`, `wc`, `du` and `df`; any
  other line of one command, with no quoting and no `*`, is offered
  exactly as written (`go test ./...` too, since `go test -exec`,
  `make --eval` and the like run a program), and nothing else is
  offered (#146).
- Fixed: `agent.Drive` made a grant for any approval that asked for
  one; it makes one only for a person's answer (`PermitAnswer.By`
  empty, agentpolicy's `ByHuman`), and a rule's approval is once
  (#146).
- Fixed: a grant for the session (`a`) did not reach the session's
  sub-agents, which decide under a grant scope of their own. A
  sub-agent's call it covers now runs unasked, in `dontAsk` too; a
  skill the parent read still does not reach them, and an A2A caller's
  sub-agents get none (#146).
- Added: "yes, always" (#146). Beside a permission dax offers a rule
  when no rule asked about the call: `bash(<first two words>:*)` for a
  line its analyzer reads whose commands share them, an MCP tool's
  name, nothing for `write` or `edit`. `a` (the REPL, `-p`, the
  terminal client's panel through agentconsole's `WithGrantOffer`)
  approves and grants it for the session, an agentpolicy grant set
  under `Kit.GrantScope`; `A` keeps it for the project in
  `~/.dax/grants.json`, loaded as the source `dax:saved`. Both rank
  below every source (`policy.RankGrant`), so neither answers a rule's
  ask. `extension.Extension.GrantRule` says an extension's rule;
  `agent.Session` gains `GrantOffer` and `Grant`.
- Changed: `agent.Rules.Permit` returns an `agent.PermitAnswer` (allow,
  note, stop, who decided, and a grant with its rule), where it
  returned `(allow, note)`; `Rules.Stops` and `Rules.PermitBy` are
  gone, folded into it. `Drive` makes the grant an answer asks for
  when it drives an `agent.Session`.
- Added: `/permissions` lists the policy in force: the mode, the
  default, each source with the file it came from and its rules, the
  box's confinement claim, and the grant sets with their scope, in
  every front and over `dax attach` (#151). The user's and the
  project's sources now name their files (agentpolicy's `Source.Path`,
  from `policy.Settings.UserPath` and `ProjectPath`), and so does the
  saved grants' (`SavedPath`). `agent.Info` gains `Policy`
  (`agent.PolicyInfo`).

## v0.0.33 - 2026-11-04

- Dependencies, in one step, since agentsession v0.0.37 writes a format
  older readers refuse: agentkit v0.0.16, up from v0.0.15; agentturn,
  agentturn/session, front/a2a and tools/a2a v0.0.37, up from v0.0.34;
  agentsession v0.0.37, up from v0.0.30; agentconsole v0.0.15, up from
  v0.0.14; agentpolicy v0.0.19, up from v0.0.17; agentmemory v0.0.12,
  up from v0.0.10; agentsmd v0.0.4, up from v0.0.3; agentworkspace,
  mcpworkspace and tunnel v0.0.11, up from v0.0.9; agenttool, mcpclient
  and mcpserver v0.0.29, up from v0.0.26; openresponses and its
  anthropic and gemini providers v0.0.18, up from v0.0.16;
  agentredact/secrets v0.0.4, up from v0.0.1; agenteval v0.0.13, up
  from v0.0.11; and agentredact v0.0.4, new, for a test alone. What
  changes for you:
  - A kept output (#172) leaves your store only redacted: an
    agentredact pass (v0.0.4, default profile `default@3`) reads the
    blob a `dax.output_kept` entry names, redacts it through the
    profile's string rules into a blob of the redaction's own, and a
    publish or export carries that one, never the original; agentredact
    before v0.0.4 would have published the whole output unredacted, so
    redact dax's sessions with v0.0.4 or later.
  - Sessions are written as `agentsession/0.20`, and a session dax
    appends to is raised to it, after which a reader built on an older
    agentsession (an older dax, agenteval before v0.0.12, agentconsole
    before v0.0.15) refuses it. Upgrade every reader of a store first.
  - Each MCP server's instructions are sent to the model, as a part of
    their own labelled `untrusted`, while the session offers that
    server's tools (agentkit v0.0.16). dax keeps that default: it
    names no server trusted (`WithTrustedMCPInstructions`) and does not
    leave them out (`WithoutMCPInstructions`), so the model reads what
    a server says of its own tools, marked as text a third party wrote.
    The request, and its hash, changes for a session with such a server.
  - `explore` and `task` decide under a grant scope of their own
    (agentkit v0.0.16, #109). dax offers no "allow for this session"
    today, and its skill grants were already the sub-agent's own, so
    nothing you see changes; once session grants come (#146), one
    given in the main conversation will not reach a sub-agent.
  - Memory: a link inside the memory directory is not followed, so a
    committed `project/x.md` pointing at `~/.ssh/id_ed25519` is not read
    into the block; a scope directory that is a link is an error. The
    block's entries are labelled `untrusted` on the record, `memory_search`
    reads untrusted text by its flow, and a heading or a `<` that starts
    a line of an entry is escaped, so the block's bytes, and the prompt
    cache's prefix, change once (agentmemory v0.0.12).
  - `AGENTS.md` is matched byte for byte: on macOS an `agents.md` is no
    longer read for it (agentsmd v0.0.4).
  - A served workspace dialled with a token that lacks `read` gives no
    root (`""`) rather than its last element (agentworkspace v0.0.11),
    and a box unit's process takes every signal the wire names (`HUP`,
    `USR1`, `WINCH` and the rest), refusing another as unsupported.
  - The terminal client's permission and question panels take no
    answer for half a second after they open, so a `y` typed in the
    middle of a line is not an approval (agentconsole v0.0.15).
- Added: an `AGENTS.md` below the directory the session started in, a
  package's in a monorepo, reaches the model the turn after a file
  tool (`read`, `write`, `edit`, `ls`, `glob`, `grep`) touches a path
  in or below its directory, once, as a message the record holds as
  composed from that file (`instructions_part`, source `agentsmd`),
  never as your words; the system prompt and its cache stay as they
  are. A `bash` command's paths do not count yet, and the sub-agents
  are not given them (#170).
- Changed: what one tool result sends the model is capped and cut at
  both ends. A `bash` result over `bash_max_output` (default 30000
  bytes), and a result of a tool that is not dax's own (an MCP
  server's, a sub-agent's, a peer's) over `mcp_max_output` (default
  100000), is sent as its first and last halves with how much was left
  out between them, where bash kept its first 50 KiB and dropped the
  end, the error of a long build or test among it, and other tools were
  not capped. The whole is kept as a typed blob of the session, named
  in the result by an opaque output id (`out_…`), never by the blob's
  hash, which a `dax.output_kept` entry maps to the blob; dax-coding's
  new `read_output` reads it back by that id alone, only an output this
  session kept, by lines or by a pattern; it never lands in the
  repository or a remote workspace. `read` returns at most
  100 KiB a call, down from 200 KiB. Both settings are the user's, and
  a project's file may only lower them. `extension.Env.ToolOutput`,
  `agent.Session.ToolOutput`, `agent.Options.BashMaxOutput` and
  `ToolMaxOutput` (#172).
- Added: dax-coding's `background` tool starts a long-lived command (a
  dev server, a watcher) in the workspace, lists the processes, reads a
  process's new output and stops it; they end with the session. A
  start is decided as bash's call of its line, with bash's rules and
  stamp; dax-coding ships `background(list)`, `background(output)` and
  `background(stop)` as allow rules. An auto-allowed start's output
  loses a URL's credentials, as bash's does, and `stop` waits at most
  five seconds for the workspace to say the process ended. It works on
  this machine, in an executor or a box, and in a served or tunnelled
  workspace (#153).
- Changed: a sub-agent's call the policy asks about is put to whoever
  answers the `task` or `explore` call's questions through agentturn's
  `tools/agent.WithAskParent`, which also settles the calls held only
  beside it by that answer. With nobody to ask, the call is not run and
  the sub-agent's call fails input-required, naming it, where the
  sub-agent was told to have the main agent make the call, which would
  have run it under the conversation's grants rather than the
  sub-agent's (agentturn RFC 0001 Composition). A refusal now reads
  "declined when asked: …; the user said: …", agentturn's text, without
  dax's "do not get the same result another way" until agentturn#304
  lets a host give it; `-p` at the end of its input cancels a
  sub-agent's question rather than declining it (#163).
- Added: an MCP server's prompts are slash commands,
  `/mcp__<server>__<prompt> args`, whose messages are sent recorded as
  composed from the prompt and untrusted, never as your words; `/help`
  lists them. `agent.Session.MCPPrompts`, `MCPPrompt` and
  `agent.MCPPrompt` (#176; resources as `@` mentions are still to come).
- Added: prompt templates. `/<name> args` sends `~/.dax/prompts/<name>.md`
  or the project's `.dax/prompts/<name>.md` with `$ARGUMENTS` and `$1`
  to `$9` filled in; the message is recorded as composed from that file
  (`instructions_part`, agentturn's `WithProvenance`), a project's
  marked untrusted, never as your words; `/help` lists them.
  `agent.Session.Templates`, `Template`, `agent.PromptTemplate` and
  `agent.Commands` (#168). A template's name may not hold a double
  underscore, so a project's cannot stand in for an MCP prompt's
  command; in the REPL, a template sent while calls wait for approval
  says it was not sent.
- Added: `/port N` reaches a port on the loopback of wherever the tools
  act, a box's dev server among them, from this machine's loopback
  (`http://127.0.0.1:<p>`, printed), over whatever carries the
  workspace (agentworkspace's `Forward` and `process.connect`); it ends
  with the session, and `dax attach` refuses it. `agent.Session.Forward`;
  the executor's workspace is an agentworkspace `Connector` (#154).
- Fixed: a session's env entry records the workspace's host and
  instance beside its kind and ref (agentsession's `workspace.host` and
  `workspace.instance`): this machine's name for a local workspace, so
  a session resumed on another machine reads as another file system.
  An executor's capability carries both, and `dax execute` takes
  `-host` and `-instance` (#155, the recording half; a box's ref is
  still its name).
- Added: `-p` tells the model nobody will reply to its last message, so
  it finishes the task rather than ending on a question, in an
  instructions part of its own (`one-shot`, source `dax`) that the
  record keeps; `agent.Options.OneShot` and `agent.PartOneShot` (#137).
- Changed: an allow rule for one MCP server's every tool,
  `"allow": ["mcp__gh__*"]`, runs them unasked, a tool the server adds
  later included (agentpolicy's server glob); a project's deny of one
  still denies, a box's ask still asks, and another server's tools still
  ask. A server's name may no longer begin or end with an underscore
  (`gh_`), which the glob could not tell from another's (#149).
- Added: `/compact [instructions]` has the next request fold the
  conversation whatever the budget, with the instructions for that
  fold's summary alone (agentkit's `Control.Compact`); it waits for the
  run to end, says so when compaction is off, and is a command `dax
  serve` offers, so `dax attach` sends it. A fold asked for is noted
  `[compacted on request: …]` (#165).
- Added: `agent.Session.Compact`.
- Fixed: a call whose tool returned while the rest of its batch ran,
  when dax stopped before the batch ended, is answered on the next
  prompt with what it returned, and not run again, where the model was
  told "whether it ran is not recorded" (#162).
- Fixed: Ollama, OpenAI and OpenRouter are no longer sent an item
  another provider's adapter made, such as Claude's redacted thinking
  kept from before `/model` moved the session, which they refuse; an
  `openresponses` server, which may be a proxy over that adapter, still
  gets every item (openresponses `WithProviderSlugs`).
- Fixed: a call `-p` asked about when its input had ended, or when
  `-timeout` ended the wait, was recorded as refused by you; it is
  refused by dax's rule, the record naming `policy` as the decider, and
  the model is told nobody was there to approve it, not that you
  denied it. A question declined or cancelled for the same reason names
  `policy` too, and so does a sub-agent's call refused that way: the
  sub-agent is told nobody answered.
- Added: `agent.Rules.PermitBy`, who decided the permit `Permit` gave
  (`agentpolicy.ByHuman`, `ByPolicy`); a rule's refusal tells the model
  nobody answered.
- Fixed (security): the session's agent is seeded from the session as
  the store holds it when the agent is built (agentkit's
  `ReadAgentOptions`), so an item a quarantine took out of the
  conversation is not sent again.
- Added: the REPL and `-p` say when a guard refused a model call
  (`[model call refused: …]`, its tokens counted) and when an item was
  quarantined between runs.
- Added: `/mcp` marks a server a workspace offers `holds secrets there`
  when the workspace says its offering gives it secrets
  (agentworkspace's `Server.Secrets`); `agent.MCPServerInfo.HoldsSecrets`.
- Changed: the session's header records its workspace's host and
  instance (`dax.workspace`), and resuming says the session moved when
  its machine or container instance differs, though the path is the
  same (`… on <host>`); a header from before compares by kind, ref and
  root. `-list`, memory and the MCP trust still go by kind, ref and
  root.
- Changed: the release workflow's jobs check out without keeping the
  token in `.git/config`.

- Dependencies: agenttool, mcpclient and mcpserver v0.0.26, up from
  v0.0.25 (a call to an MCP server cut because its connection closed
  returns only once the server's session has ended, waiting at most
  half a second, so the very next call starts the server again rather
  than being cut too; agenttool#90).
- Dependencies: agenttool, mcpclient and mcpserver v0.0.25, up from
  v0.0.24 (mcpclient's `Remote.Close` returns nil for a server whose
  session had already ended, a failed restart's included, and closes a
  session once, so closing a session after an MCP server or a servers
  workspace dropped no longer sometimes fails with the close of a
  connection already gone); and agentworkspace,
  agentworkspace/mcpworkspace and agentworkspace/tunnel v0.0.9, up from
  v0.0.8 (a `remote` process closed right after its start keeps all of
  its standard error: the client waits up to a two-second grace for the
  stream before the close, and the server keeps a closed process's
  standard error reachable for that grace).
- Fixed: the terminal client's tests type with a deadline, so a client
  that stops reading its input fails the test with the screen as it
  stuck, instead of holding the package until its timeout (#88; why the
  client stopped reading is still open).
- Fixed: `TestAnAttachedViewContinuesFromAnEarlierEntry` typed its
  second question once the record had the first, which could be while
  the attached view still showed the first run going, so the line
  steered a run that had ended; it now waits for the view to show the
  run ended (#96).
- Added: a box host's MCP unit takes a `description` in
  `box-host.json` (one line, at most 1024 bytes, no control
  characters, MCP units only), which the box host lists with the unit's
  name, so `/mcp` says what the unit is for (#107).
- Changed: dax-coding's instructions tell the model to keep shell
  searches to the working directory and named paths, never from `/` or
  `$HOME`, and to run the checks the project's instructions name after
  a change and say which ran and how they ended (#11).
- Added: `dax -p` exits with how its run ended: 0 done, 1 an error, 3
  stopped, 4 input required, 5 aborted (it exited 0 for all but an
  error). `-timeout D` aborts the run after `D` with the timeout as its
  cause, on the record and in the end line, not "context canceled".
  `-result PATH` writes the run's end (reason, cause, error, pending
  calls, the status it would have exited with, the main agent's usage)
  as JSON and exits 0 for any end the run reached, for a harness that
  counts any other status as its own failure (#138).
- Added: limits on a run. `max_turns` (`-max-turns N`) stops each run
  after `N` turns, cause `max_turns`; a project's file may set it only
  lower than yours. `-max-tokens N` and `-max-cost USD` stop a run
  before its next model call once the session's model calls, the
  sub-agents' among them, have used `N` tokens or cost `USD` by
  `-pricing-file`, cause `guard`; a sub-agent's next call is refused
  then too. Under `-max-cost` a model the pricing file does not price
  refuses the start. Each ends the run stopped, exit 3 under `-p` (#139).
- Added: `agent.Options.MaxTurns`, `MaxTokens`, `MaxCost` and `Price`,
  and `agent.Price`.
- Added: `dax -p` prints `session: <id>` on standard error before its
  run, when the session is recorded, and `-trajectory PATH` writes the
  session as an ATIF trajectory once the run ends, each sub-agent's
  session embedded and priced by `-pricing-file` (#140).
- Added: `agent.Session.WriteTrajectory`.
- Added: a release carries static binaries (`CGO_ENABLED=0`, `-trimpath`)
  for linux and darwin on amd64 and arm64, `dax_<tag>_<os>_<arch>`, and
  a `SHA256SUMS`, built with the latest Go 1.26 patch and checked with
  `govulncheck -mode=binary`; the release workflow checks each is
  stamped with the tag. `make static` builds the same locally (#142).
- Added: `-bare` leaves out your config (its MCP servers, peers and
  rules with it), `~/.dax/AGENTS.md`, `agents_md_global`, skills and
  memory, so a run does not depend on your home directory; the
  repository's `AGENTS.md` files and config stay. `-config`,
  `-agents-md`, `-agents-md-global`, `-skills` or `-memory` beside it
  brings that one source back. Your config is not parsed unless
  `-config` brings it back, and `~/.dax/mcp-trust.json` is neither
  read nor written (a project's servers start only with `-trust-mcp`).
  The header records the run as `dax.profile`,
  `{"bare": true, "left_out": [...]}` (#141).
- Added: `agent.Options.NoMCPTrustFile`.
- Added: `agent.Options.NoUserAgentsMD` and `agent.Options.Bare`.
- Changed: a person's refusal tells the model "Do not get the same
  result another way (another tool, a script, another path); if it is
  still needed, say so and let the user decide." The REPL and `-p` take
  `s [reason]` to refuse and end the run, beside `n [reason]`, which
  refuses and goes on (#150; the terminal client's second refusal is
  agentconsole#42's).
- Changed: `agent.Refusal` takes `stop`, and returns `agentturn.Refuse`
  for it; `agent.Rules.Stops` says which refused calls end the run.
- Changed: in a workspace with no bash, the bash tool's call returns
  "this workspace has no bash, so no command can run here; read, write
  and edit still work" for the model, in place of failing with exec's
  error. Nothing falls back to `sh`, since the analyzer and the stamp
  read bash's grammar. A workspace over a wire (`-workspace`, a hub)
  carries a missing program as an error of no kind yet, so only a
  local workspace's, an executor's included, is told apart (#143).
- Changed: a bash command that exits 0 while a job it started in the
  background still holds its output (`server &`) ends the call after
  the workspace's two-second wait with what it printed and a note that
  the job keeps running, in place of failing with exec's "WaitDelay
  expired" (#153; the `process` tool is still to come).
- Changed: a fold keeps every message you wrote (a prompt, a steer, a
  note with an answer) up to 8 KiB verbatim after its summary
  (`compact.WithPin`), so a task's exact paths, format and constraints
  outlive the summary; the compaction entry records what it pinned. A
  longer message, a pasted log, is folded like the rest (#173).
- Fixed: on Ollama the context window, and the default compaction
  budget from it, is the one the server runs the model at (a loaded
  model's `context_length` from `/api/ps`, or a `num_ctx` it sets), with
  the trained length only an upper bound, and the window only when the
  server says nothing else. Past the served window Ollama drops the
  oldest messages silently, so a budget sized from the trained length
  never folded. The banner says where the window came from (#171).
- Added: `context_window` (by model, `{"qwen3.5:9b": 65536}`; a
  project's file may only lower one) and `-context-window N` set the
  window a server cannot say. The session warns once when the server
  counts fewer input tokens than for the call before while the
  conversation grew (#171).
- Added: the session's header records its context strategy as
  `dax.context`: the compaction budget, where it came from (`flag`,
  `window`, `off`), and the window dax believed and where that came from,
  so sessions that differ only in `-compact` compare as different
  configurations (#174; the tool-output caps join it with #172, and
  agenteval's diff of header extras is agenteval#69).
- Added: `agent.Options.CompactFrom`, `Window` and `WindowFrom`.
- Added: `!command` in the terminal client and the REPL runs a command
  yourself in the session's workspace, not through the policy, and
  sends its line, output (at most 50 KiB) and exit status to the model
  as your message with the next prompt, or as a follow-up during a run;
  the record holds a `dax.user_command` entry, and a fold does not pin
  it. `!!` escapes a leading `!`; `dax attach` refuses `!` (#169).
- Added: `agent.Session.RunUserCommand` and `agent.UserCommand`.
- Security: in the REPL a line typed before a question was shown no
  longer answers it. Each line is numbered as it is read, and a
  question takes only a line read after it was shown; a line typed
  ahead (a steer that crossed a sub-agent's question, say) goes on as a
  message and the question is shown again. A steer starting "yes" could
  approve a call nobody had seen.
- Fixed: under `-max-cost` the sub-agents' model must be priced at
  start too; a server's compaction counts toward `-max-tokens` and
  `-max-cost`; and a resumed session's limits go on from what its record
  (its sub-agents' sessions included) says it spent, not from 0 (#139).
- Added: `agent.Options.PricedModels`.
- Fixed: `-timeout` ends a `-p` run that waits on standard input for an
  answer, as no answer, rather than hanging past the deadline when
  stdin stays open (#138).
- Changed: a project's `context_window` may be no less than 4096: a
  smaller one would turn compaction off or fold on every call (#171).
  An Ollama model not loaded when dax starts still gets its trained
  length as the window; set `context_window` for it.

## v0.0.32 - 2026-10-26

- Added: `/mcp` (or `/mcp list`) lists the session's MCP servers in the
  terminal client, the REPL and `dax attach` alike: each server's name,
  where it runs (on this machine, in the workspace, at a URL's origin,
  never its path, offered by the workspace, or offered by the servers
  workspace), whether this session gives it secrets (`secret_env`; an
  offered server is never marked, since the workspace does not say),
  the label `/mcp remove` takes for one `/mcp add` started, and its
  description. Each field is cleaned, kept to one line and cut, a
  description at 160 columns and the rest at 80. It works during a run,
  and every placement is listed the same way, from the one path that
  connects them; attached to an older `dax serve`, it says the servers
  are not listed rather than that there are none (#119).
- Added: `agent.Info.MCP`, `agent.MCPServerInfo` and `agent.Placement`
  (`PlacedHost`, `PlacedWorkspace`, `PlacedURL`, `PlacedOffered`,
  `PlacedServersWorkspace`): a session's MCP servers as it connected
  them, for a front to list.
- Added: `servers_workspace` and `-servers-workspace URL`, a second
  served workspace beside wherever the tools act (this directory,
  `workspace`, an executor or a box), whose offered MCP servers the
  session connects and nothing else, so a secret-holding server another
  machine offers under `-scopes servers` is used while the file tools
  and bash act in the session's own workspace (#118). It takes a `url`
  or a `hub` as `workspace` does, dialed or hosted the same way, its
  token from `DAX_SERVERS_WORKSPACE_TOKEN` or, for a hub,
  `DAX_SERVERS_TUNNEL_TOKEN` by default, taken before anything starts.
  Its servers go through the same path as every other server, under
  the same names, collisions, rules, restarts and redaction. The session
  refuses one whose grant is more than `servers` (`read`, `write` or
  `exec`, as its client reports its scopes), one that offers no servers, one that is
  its own workspace, one token for both connections whatever their
  kinds, and two hubs on one port; a project's config may not name
  one. The header records it as `dax.servers_workspace` (its kind, its
  identity, the servers it offered), `-list` names it after a session's
  line, every front's start line says `servers: ...` with or without
  `-v`, and `-resume` with another or none warns. A drop of it shows as
  a server that stopped; the session goes on, and at exit a dialed one
  is given up after the 3 seconds a hub is.
- Added: `agent.Options.ServersWorkspace` and `agent.ServersWorkspaceOf`,
  the servers workspace a session connects and the one its header
  records.
- Changed: `dax workspace` granted servers alone says to connect with
  `-servers-workspace` and `DAX_SERVERS_WORKSPACE_TOKEN`, and a session's
  `servers_workspace.hub` says to run `dax workspace -connect` with
  `-scopes servers -servers FILE`.
- Changed: `dax workspace` refuses to offer a secret-holding server
  under a grant with `read` too, as agentworkspace's `servers` scope
  says: `read` reaches what the server keeps in the directory, and
  `/proc` with `/` served. Offer one with `-scopes servers` alone.
- Changed: an offered server whose name agentworkspace does not allow
  (`ValidServerName`) is refused from any provider, and a `-workspace
  URL` whose host stops answering no longer holds the exit past the
  3 seconds a hub's does.
- Changed: `secret_env` may not name `DAX_SERVERS_WORKSPACE_TOKEN`,
  `DAX_SERVERS_TUNNEL_TOKEN` or a `servers_workspace` token variable.

## v0.0.31 - 2026-10-26

- Added: a served or tunnelled workspace's offered MCP servers reach
  the session. `-workspace URL` and `workspace.hub` keep what the
  workspace is (a `Starter`, a `ServerProvider`, both), and the servers
  it offers are connected beside yours, as a box host's units are,
  under the same names, rules, restarts and secret handling. Every
  server, configured or offered, is connected through one path.
- Added: `dax workspace -servers FILE`, MCP servers the workspace
  offers, in the config's own `{"mcp_servers": {...}}` shape, checked
  by the same code: each a command run in the served directory, named
  1 to 32 lowercase letters, digits and inner hyphens; an entry with a
  `url` or `"in": "host"` is refused. The start line names each and the
  variables it is given, never a value.
- Added: `mcp_servers.<name>.description`, what the server is for,
  shown where servers are listed, and `mcp_servers.<name>.secret_env`,
  variables a command's server is given from the environment of the
  process that starts it (dax, or `dax workspace` for its offered
  ones), which every other child loses (bash, the other servers, the
  key command, the box host's launcher), and whose values are redacted
  from its standard output and standard error (agentredact's `secrets`,
  through agentworkspace's `Offer`; standard error cleaned of terminal
  controls, then redacted again) before the session sees any of it. A
  secret stays on the machine whose environment holds it: in your
  config `secret_env` needs `"in": "host"`, and a server that would
  run in a workspace (this directory's, a served one, a hub's, an
  executor's or a box's) is refused. Your file only; not for a `url`;
  not the model's key's variable, a `token_env`, an extension's
  secret, `DAX_WORKSPACE_TOKEN`, `DAX_TUNNEL_TOKEN` or a variable
  `pass_env` or `executor.pass_env` names; a value shorter than 8
  bytes is refused at start.
- Changed: `agent.MCPServer` has `Description` and `SecretEnv`, and
  `agent.Secrets` counts each server's `SecretEnv`.
- Changed: `dax workspace -scopes` applies to `-listen` as well as
  `-connect`, and takes `servers`; the default stays `read,write,exec`,
  with `servers` added when `-servers` offers any. `servers` with
  nothing offered, and `-servers` without `servers` granted, are
  refused, as are `write` or `exec` without `read`, a grant holding
  `exec` or `write` beside a server that names `secret_env` (with
  `exec` a session reads a running server's environment through
  `/proc`, and with `write` it changes the server to print its secret
  past the redaction), and a secret holder offered beside any other
  server. `-servers` refuses a key given twice. The start line of
  `-listen` names the grant too.
- Changed: a served workspace granted its servers alone
  (`-scopes servers`) starts a session: its project's `AGENTS.md` and
  config are not read (an `omitted:` line says so for each), and the
  file tools and bash fail as forbidden. One that refuses the session
  its project's config while letting it run commands or write fails
  the start. A workspace that offers one server name twice is refused.
- Changed: the API-key command no longer inherits the session's other
  credentials (each MCP server's `token_env` and `secret_env`, each
  peer's token), and `dax box status|down|pull`'s launcher loses them
  too.
- Dependencies: agentworkspace, agentworkspace/mcpworkspace and
  agentworkspace/tunnel v0.0.7, up from v0.0.6, whose `remote` and
  `tunnel` carry a workspace's offered MCP servers under a new
  `servers` scope, and whose `Offer` takes the secrets a server holds
  and a filter for its output (`WithOutputFilter`).
- Changed: `dax workspace -connect` and a session's hub
  (`workspace.hub`, `servers_workspace.hub`) no longer send the tunnel
  token; each proves it to the other (#115). Before each upgrade
  `-connect` asks the hub for a nonce (a plain GET of its URL, answered
  in `Dax-Tunnel-Nonce`), which the hub issues statelessly under a
  secret of its own; the upgrade carries `Authorization: Dax-Tunnel
  nonce="<nonce>", proof="<hex>"`, an HMAC-SHA256 under the token of the
  workspace's name, that nonce and the run's instance id, which the hub
  takes only for a nonce it issued, within 30 seconds by its own clock,
  once; its 101 carries `Dax-Hub-Proof`, its own HMAC of the same under
  another label, which `-connect` checks before it serves anything.
  `-connect` now requires `-name`, the hub's workspace name, which the
  hub's waiting line includes. A hub that fails the proof, answers the
  nonce's GET in a way that rules a session's hub out (200 without a
  nonce, a redirect, 401, 403, 404), or takes three upgrades in a row
  and drops them unanswered, is served nothing and `-connect` stops, at
  the first dial or after a drop, saying the token was not exposed and
  to wait 30 seconds, or restart the session's hub, before bringing the
  forward back; a 5xx, 429 or 408 to the GET is dialled again. The
  nonce's age starts at a random offset, so it does not tell when the
  hub started. Over `ws://` behind `ssh -R`, a local user who
  binds the port first now gets neither the token, nor a shell, nor an
  upgrade the hub would take later. The proof does not bind the
  connection, so the `ws://` line on standard error now says where it
  does not hold (a user who can also reach the hub) and that `wss://`
  is needed there. A `-connect` and a hub of different versions no
  longer enroll, and each says so; upgrade both.
- Changed: a servers workspace's grant, and whether a served
  workspace's project config may be left out, is now the scopes its
  client reports (`servers` alone), not learned by probing (a remove
  under a nonexistent path, a stat of its root, no `Starter`) (#121). A
  servers workspace that is not served is refused as such, and a refusal
  names the grant's scopes.
- Added: every 401 of `dax workspace -listen`, and of `dax serve`'s
  control and record, carries `WWW-Authenticate: Bearer realm="dax"`;
  the hub's carries `Dax-Tunnel realm="dax"` (#125). `-listen` had sent
  a bare `Bearer` through agentworkspace, which no longer sends one of
  its own.
- Dependencies: agentworkspace, agentworkspace/mcpworkspace and
  agentworkspace/tunnel v0.0.8, up from v0.0.7 (`remote.Client.Scopes`,
  `WithChallenge` in `remote` and `tunnel` with no default challenge,
  `tunnel.WithHubProof` and `WithProofHeader`, `tunnel.Serve` refusing
  bounds over its stream arithmetic, a closing process counted against
  its bounds and one wait per process); agentsession v0.0.30, up from
  v0.0.29 (`remote.WithChallenge`); and agentturn, agentturn/session,
  agentturn/front/a2a and agentturn/tools/a2a v0.0.34, up from v0.0.33
  (`front/control.WithChallenge`).

## v0.0.30 - 2026-10-26

- Added: requests to Claude, with `-provider anthropic` or a `claude-`
  model on `vertex`, opt into Claude's automatic prompt caching (5
  minutes), so each turn reads the conversation so far from the cache
  instead of resending all of it at the full input price. Each request
  carries its run's session ID as `prompt_cache_key`, which is how the
  anthropic adapter opts in; a request made outside a run carries a
  fixed key. Gemini requests and the openresponses-client providers are
  unchanged.
- Added: `cache_ttl` and `subagent_cache_ttl` in the user's config
  (`-cache-ttl`, `-subagent-cache-ttl`), `5m` or `1h`: how long Claude's
  prompt cache keeps the main conversation's requests and the
  sub-agents'. One hour costs twice the input price to write against
  1.25 times for five minutes, and pays when you come back to a session
  after 5 to 60 minutes. For the `anthropic` and `vertex` providers
  only; a project's config cannot set them.
- Changed: `extension.Env` has `SubagentModel()`, the model a
  sub-agent's requests go through: `Model()`, unless the session was
  given one of its own for them in the new
  `agent.Options.SubagentStreamer`. dax-agents' explore and task use it.
  A program that implements `extension.Env` itself must add it.
- Dependencies: openresponses, openresponses/providers/anthropic and
  openresponses/providers/gemini v0.0.16, up from v0.0.15, for
  `anthropic.WithCacheTTL`; anthropic-sdk-go v1.78.0, up from v1.74.0.

## v0.0.29 - 2026-10-26

- Added: `dax workspace -connect URL`, the served workspace for a host
  the session cannot reach: in place of listening, it dials out to a
  session's hub at a `wss://` URL (`ws://` to a loopback host alone)
  and serves the directory through that connection (agentworkspace's
  `tunnel`), dialling again whenever it drops; a session's processes
  there outlive a drop shorter than their lease. The token is
  `$DAX_TUNNEL_TOKEN`, at least 32 bytes, sent in the upgrade's header,
  taken out of the environment before anything starts and never
  printed; `-pass-env` may not name it. Each run sends an instance id
  of its own, which the hub holds its workspace to. `-scopes` (default
  `read,write,exec`) is what the session may do there, `-tls-ca` a CA
  to verify a `wss://` hub with in place of the system's roots, as
  `workspace.tls_ca` does. Not with `-listen`, `-tls-cert` or
  `-tls-key`. It warns on standard error when it dials `ws://`, which
  authenticates no hub, and stops at once on a refused token, a
  workspace held by another host, a certificate not verified or no hub
  at the path (404), and keeps dialling a hub not up yet. A signal ends
  every process the session started there before it stops.
- Added: the config's `workspace.hub` (`listen`, `name`, `token_env`,
  default `DAX_TUNNEL_TOKEN`, `tls_cert`, `tls_key`, `wait`, default
  `60s`), in place of `workspace.url`: the session hosts a hub at
  `/tunnel`, on loopback unless it has a certificate, enrolls the one
  token as the one name and refuses any other, waits up to `wait` for
  that workspace to dial in, and then acts in it as in a served one
  (tools, policy checks, the project's files, MCP servers). One that
  never connects fails the start with the `dax workspace -connect` line
  to run on its host. The hub holds the workspace to the first
  `dax workspace -connect` run that connects and refuses any other
  (403) for the session's life; its connects, drops and refusals are
  among dax's warnings; a request to a host that is away fails after
  10 seconds; and the session's close and the hub's are bounded by one
  deadline. Your file only; not with `url`, `executor` or
  `box`; its `token_env` is no other credential's variable. The record
  names the workspace `remote` at `http://<name>.tunnel.invalid`, and
  `-list` with the hub's config lists its sessions without listening.
  `-workspace URL` dials that URL in the hub's place.
- Added: `agent.Warnings`, where dax warns at the time of each write
  (standard error, or what `CaptureWarnings` holds while a front has
  the screen), for a program's own warnings beside a session.
- Changed: `dax workspace -listen` serves at most 256 transfers (Execs
  and file transfers) at once, agentworkspace `remote`'s new default;
  past it a request fails as over its limit until one ends.
- Changed: the start line cleans the workspace's root, which a served
  workspace reports, as other text from elsewhere is cleaned.
- Dependencies: agentworkspace and agentworkspace/mcpworkspace v0.0.6,
  up from v0.0.5, whose `remote` adds `WithMaxTransfers` and
  `Handler.Lease()` and drops `BearerTokens` and `WithBearerToken`;
  agentsession v0.0.29, up from v0.0.28, and agentturn,
  agentturn/session, agentturn/front/a2a and agentturn/tools/a2a
  v0.0.33, up from v0.0.32, which drop their own bearer-token helpers
  too (dax never used them: `internal/authn` is its check). front/a2a's
  `New` now refuses an `Authenticator` with a scheme and no name; dax's
  names it `bearer`.

## v0.0.28 - 2026-10-25

- Added: `dax workspace`, a mode with flags of its own that reads no
  config, serves a directory over HTTP as a whole workspace
  (agentworkspace's `remote`): its files, writes, environment, commands
  and processes, for a session elsewhere to run its tools in. One
  bearer token, `$DAX_WORKSPACE_TOKEN` or one made and written to a
  private file whose path alone is printed, may read, write and run;
  authentication is always on. `-dir` (default the current directory),
  `-listen` (default `127.0.0.1:7779`, loopback unless `-tls-cert` and
  `-tls-key` are given), `-pass-env`. A signal ends every process a
  session started there before it stops. It serves `workspace.Local`
  alone: a workspace's offered MCP servers are not carried yet.
- Added: `-workspace URL` and the config's `workspace` (`url`,
  `token_env`, default `DAX_WORKSPACE_TOKEN`, and `tls_ca`): the
  session's tools, their checks and the policy run here and act in the
  served workspace; the project's `AGENTS.md`, `.dax/skills` and
  `.dax/config.json` are read through it, and stdio MCP servers start
  there when the token holds `exec`; without it your own run here and
  a project's are refused, never moved to this machine, and the MCP
  trust records where a project's servers run, so a trust given while
  they ran there does not hold here. The URL is https, or http to a
  loopback host, with no user, password, query or fragment; the token
  is never printed or recorded, and its variable is taken out of dax's
  environment before dax starts any process, the key command first. Your config only: a project's file may not
  set `workspace`, and it is refused beside an executor or a box. The
  header records the workspace as `remote` with the URL as ref (its
  host in lower case, no default port), and `-list` finds its sessions
  by the URL without connecting. See
  docs/sandbox.md, "A served workspace".
- Changed: `dax serve` and `dax execute` stop as cleanly on a hangup
  (SIGHUP, as when the ssh session they ran in drops) and on SIGQUIT as
  on SIGINT and SIGTERM, ending what they started, where a hangup
  killed them before; and their HTTP servers close a keep-alive
  connection left idle for two minutes. `dax workspace` does the same.
- Changed: `dax serve` refuses a `$DAX_SERVE_TOKEN` or
  `$DAX_SERVE_A2A_TOKEN` shorter than 32 bytes, which could be guessed;
  leave it unset and serve makes one, as before. `dax workspace` takes
  the same rule for `$DAX_WORKSPACE_TOKEN`, refuses a `-pass-env` that
  names it, and `workspace.token_env` may not be `api_key_env`, an MCP
  server's or a peer's `token_env`.
- Changed: dax checks the bearer tokens of `dax serve` (its control,
  its record and A2A) and `dax workspace` itself, and its clients
  (`dax attach`, `-workspace`) send them through an HTTP client of its
  own (`internal/authn`), held to the server's origin; the libraries'
  `BearerTokens` and `WithBearerToken` helpers are no longer used. The
  tokens accepted, the scopes, the principals and the refusals are as
  before.
- Added: `agent.ListWorkspaceURL`, the sessions of a workspace served
  at a URL, without dialing it.
- Dependencies: agentworkspace and agentworkspace/mcpworkspace v0.0.5,
  up from v0.0.4, whose new `remote` package serves a workspace over
  HTTP and dials one.

## v0.0.27 - 2026-10-25

- Fixed: a rewind (the head move) on a session whose store reported
  an append with `Reopen`, as a remote record or the cas store does
  when the session it held could not follow an append, went on from
  the session the store had replaced: the rewind's mark put the head
  back where it started, or the move was refused. The recorder now
  writes through the store's `agentsession.Writer` and opens the
  session again on `Reopen` (agentturn#268), and agentkit's head move
  follows it, and undoes a move cancelled partway in the store as
  well as in the agent.
- Dependencies: agentturn, agentturn/session, agentturn/front/a2a and
  agentturn/tools/a2a v0.0.32, up from v0.0.31; agentkit v0.0.15, up
  from v0.0.14; agentworkspace and agentworkspace/mcpworkspace v0.0.4,
  up from v0.0.3, whose `Offer` takes an output filter for an offered
  server's secrets, which dax does not use yet.

## v0.0.26 - 2026-10-25

- Fixed: a unit's secret could reach the session when its server wrote
  a line longer than a megabyte: where the box host split the line, a
  value whose end is the start of another value (one secret's suffix
  another's prefix) was cut inside the first, so most of it passed
  unredacted, since v0.0.22. The split now moves back past every value
  that reaches across it (agentredact#16).
- Changed: the box host redacts a unit's output with agentredact's
  `secrets` module (v0.0.1), which dax's own redactor moved to;
  `internal/box/redact.go` keeps reading the container's values and
  wrapping the unit's server. The output is the same placeholders,
  `[REDACTED NAME]`, in the same spellings.
- Added: an MCP server is provided by the workspace or called
  independently (docs/plans/proposals/mcp-placement.md). In
  `mcp_servers`, a command's `in` is `workspace` (the default, as
  before) or `host`, which runs it on this machine even beside an
  executor or a box; and a server may be a `url`, a streamable HTTP
  server called from this machine (https, or http to loopback), with
  `token_env` naming the variable whose token is sent to its origin
  alone, no redirect off it followed, the variable kept from every
  child process. The servers the workspace offers of its own
  (agentworkspace's `ServerProvider`) are connected beside the config's,
  named after themselves; the executor's capability says whether its
  workspace offers any (`servers`).
- Added: a project's `.dax/config.json` may name MCP servers, the one
  field a project may set that does not only tighten. They start only
  once you trust the project's exact set: `-trust-mcp` starts them and
  records the trust in `~/.dax/mcp-trust.json` (private), keyed by the
  project's workspace and a hash of the set, so later sessions start
  them without the flag; a changed set is untrusted again, and an
  untrusted one is left out with a warning naming it. A project's
  server may name no `token_env`, and none may take a name your config
  gives a server, nor that name and an underscore, or the other way
  round; the trust file is believed only while no other account could
  have written it or its directory.
- Added: two servers whose tools would be named alike (one name the
  other, or it and an underscore: the `-mcp` flag's `cli` beside a
  configured `cli` among them) are refused when the session opens, and
  so is a `/mcp add` named like a configured server, an offered one or
  a box host's unit.
- Added: `agent.MCPServer`'s `Host`, `URL`, `TokenEnv` and `Project`;
  `agent.Options`' `TrustMCP` and `MCPTrustFile`; `agent.DefaultMCPTrustFile`;
  `agent.Secrets`, the variables every child of a session loses (the
  extensions', the key's and each MCP server's token variable), for a
  program that builds the session's workspace or starts its executor,
  as dax's command line does.
- Changed: the box host offers a session's MCP units as the workspace's
  own servers (`agentworkspace/servers.list` and `servers.start`, from
  agentworkspace v0.0.3), in place of answering a
  `agentworkspace/process.start` of the reserved `["dax-unit", NAME]`,
  which is gone. A session and the box host it reaches must both be
  this version or later: behind an older box host, which offers none of
  the units its handshake names, the session refuses to open ("the box
  host offers no server for unit X; it is older than this dax, update
  it"), and an older session's `dax-unit` start reaches the box's
  executor, which has no such program. A box is made again for another
  dax anyway. `box.confine` claims a unit's tools only when the unit is
  a server the box host offered and the session connected, and no other
  server may take a unit's name.
- Changed: agentworkspace v0.0.3 and its `mcpworkspace` v0.0.3; a
  command's server in the workspace goes through
  `mcpworkspace.CommandTransport`.

## v0.0.25 - 2026-10-25

- Changed: the executor's process methods and workspace files are
  agentworkspace's `mcpworkspace` (agentworkspace v0.0.2), no longer
  dax's own code, and are renamed on the wire: `dax/process.*` is
  `agentworkspace/process.*`, and the files' template
  `dax-workspace:///{op}{?path}` is `agentworkspace:///{op}{?path}`.
  A session and the `dax execute` (or `dax box serve`) it reaches must
  both be this version or later. Either way round the session refuses
  the executor at the handshake, over the files template: a newer
  session says to update dax execute where it runs, and an older one
  that it serves its files under a template it does not read. Update
  dax where the executor runs together with dax here; a box is made
  again for another dax anyway.

## v0.0.24 - 2026-10-25

- Added: `box.confine` (`-box-confine`): `units` or `workspace` has the
  policy take a box's tools as confined where their envelope allows,
  so a bare ask for them does not ask. `units` covers an MCP unit with
  no internet, no secrets, no files beyond a read-only project and a
  runtime other than runc; `workspace` adds the workspace's bash, write
  and edit when the workspace has no internet. Protected paths (`.git`,
  `.dax`, environment files, CI, hooks, editor settings) still ask, a
  bash line is covered only when the analyzer reads it whole and it
  hides nothing, a sub-agent's call gets nothing from it, deny rules
  and ask rules with a specifier still apply, nothing the policy allows
  without it starts asking, and a project's bare ask for a tool keeps
  it asking. The rules are a new policy source, `dax:box`. User config
  only.
- Added: the git guard. With `box.confine workspace` the box host
  mounts the project's `.git` read-only in the box, whole (a `.git`
  file and its in-project git dir, each checked-out submodule's `.git`,
  an in-project `core.hooksPath` and `.husky` too), so no program a
  confined call runs (a `make`, a test) can leave a hook, a config or a
  `commondir` your git trusts outside the box, rename `.git`, or remove
  the history. Git that writes fails in such a box; commit outside it.
  Each session says so, and `dax box pull` is refused against it. The
  workspace's envelope says `"guard": "on: .git read-only"`, and the
  workspace's tools are taken as confined only then; a project that is
  not a git repository, or an older box host, keeps them asking. A box
  made without the guard, or whose guarded paths changed, is refused
  until `dax box down`. `dax box up -guard` makes a guarded box by
  hand.
- Changed: `/mcp add` and a config MCP server may not take a box
  unit's name, or that name and an underscore, whose tools would be
  named as the unit's.
- Changed: `bash` is a barrier (agenttool's `Barrier`) instead of
  sequential: a command runs alone in its place in a response's batch,
  after every call before it and before every call after it, and the
  calls on either side of it run together. Before, one command made the
  whole batch run one call at a time. Five reads and a command now take
  four or five round trips one after another over an executor's link,
  not eight, which matters over ssh. A command still never overlaps a
  `write` or `edit` of the same response. A `dax execute` of v0.0.23 or
  older advertises `bash` as sequential only, and a session reaching
  one runs such a batch one call at a time, as before; a new executor
  advertises both, and the session reads the barrier.
- Dependencies: agenttool, mcpclient and mcpserver v0.0.24, up from
  v0.0.23 (`Barrier`, `Executor.Preceding`, the barrier in the MCP
  listing's `_meta`), and agentturn, its `session`, `front/a2a` and
  `tools/a2a` v0.0.31, up from v0.0.30 (a batch ordered by
  `Executor.Preceding`).

## v0.0.23 - 2026-10-24

- Fixed: a box unit's server could lose the last of its output, standard
  error most of all, when it exited: its pipes were exec's own, which
  `Wait` closes as the process ends, before they were read. They are
  now pipes the box host reads to their end.

## v0.0.22 - 2026-10-24

- Added: `-box` runs the tools in this project's box. It starts a box
  host, `dax box serve` (this dax as a child, or the dax on another
  machine over ssh, `box.host: "ssh://[user@]host[:port]"`), which makes
  or reuses the project's container from a profile of its own config
  and relays the session to the `dax execute` in it, so a box here and
  a box on a build host are configured, made and used the same way. The
  box runs under the profile's runtime (`runsc` by default; any runtime
  docker has registered, Kata's `io.containerd.kata.v2` among them),
  with no capabilities, a read-only root file system, limits on memory,
  processors and processes, the project mounted at its own path and the
  box host's dax mounted read-only as the box's. A project at `/`, at
  the box host's home or above it is refused, since the box would mount
  every key and config there. A box made from other settings is refused
  (`dax box down` removes it); one whose dax changed since it was made
  is made again, with a warning. `-list` finds a box's sessions without
  starting the box host. Config `box` (user layer only; not with
  `executor`) names the host, the profile and tightenings that only
  narrow it (`memory`, `cpus`, `pids`, `internet`, `allow`); its
  presence makes `-box` the default; `-box-host`, `-box-profile` and
  `-box-internet` override for a run. With ssh, `box.project`,
  `box.remote_dax` and `box.ssh` say where the project and dax are there
  and what more ssh takes; `executor.pass_env` gives the launcher ssh's
  agent.
- Added: the box host config, `~/.config/dax/box-host.json` on the box
  host's machine (`dax box serve -config`, or `box.host_config` for a
  local one): the default runtime, `limits` no unit or tightening goes
  past, `images` patterns, `units`, `profiles` and `default_profile`.
  Every tool group is a unit, an envelope of files, connectivity and
  secrets: the workspace, where dax's own tools act, and MCP units, each
  an MCP server the box host runs in a container of its own (`image`, or
  `build` from a base and lines, built once and tagged by the
  declaration's hash; `files` none, or the project `ro`/`rw` and a
  `state` directory that outlives the container; its own `internet`
  and `allow` behind its own sidecar and network; `secrets` as `env:`,
  `command:` or `file:` references resolved on the box host and given
  to that container alone, through docker's environment). A profile is
  a workspace unit and its MCP units; a session takes all of them, or
  those `box.mcp` names. The box host refuses a unit that holds
  secrets with internet `on`, one with the project and any internet
  without `"exfiltration": "accepted"` (the workspace too), and a
  secret that is not a reference. The session starts each MCP unit as
  an MCP server through the executor (`dax-unit NAME`, which the box
  host answers), its tools `mcp__<unit>__<tool>`, and records each
  unit's envelope, with its secrets' names and never their values, in
  its header (`dax.box`). The box host redacts each value a unit's
  container holds from its server's output, standard output and error,
  as `[REDACTED NAME]`, in every spelling Go's, Python's, PHP's and
  JavaScript's JSON encoders write it in, and says so once per unit and
  secret, so a server that returns its own secret does not put it in
  the conversation or the record; an encoded or split value is not
  found. With no file, one unit, `workspace`
  (`golang:1.26-bookworm` under `runsc`, 4g, 2 CPUs, 512 processes, the
  project read-write, no internet), in one profile, `default`.
- Added: a box has no internet unless its profile gives it some:
  `internet` is `off` (the default), `allow` (the hosts `allow` names,
  `*.domain` for those below one) or `on`, which a session narrows with
  `box.tighten` or `-box-internet`. The box sits alone on an internal
  network of its own; its only way out is a sidecar container running
  dax's egress proxy (`dax box proxy`, under runc), HTTP and HTTPS on
  ports 80 and 443, never to the box host's machine, a private network
  or a link-local address in any mode. Its rules are a file the proxy
  reads again, so a run changes the box's internet without making it
  again; the change applies to every session in the box, and the run
  says so.
- Added: `dax box status`, `dax box down` and `dax box pull`, through
  the box host the config's `box` names, here or over ssh, each acting
  on that box host's one project: the box, its units (with their files,
  internet and image) and its checkout's branch, head and uncommitted
  changes; removing the box, its units and each one's sidecar, network
  and rules there (`-state` the units' state directories too); and a
  git bundle of the project's head (256 MiB at most), verified and
  fetched into a local branch (`-branch`, default
  `dax-box/<repository>`; one that is not behind it only with
  `-force`). `dax box serve` answers these as its first message in
  place of a session. `dax box up`, `dax box ls` and `dax box down
  NAME` act on this machine's docker: make this directory's box and
  print its executor's command, list the boxes and units, remove one.
- Added: `box.checkout` (`{"url", "ref"}`, with an ssh `box.host`, in
  place of `box.project`): a repository the box host clones into a
  directory it keeps, within its config's `checkouts.allow` (glob
  patterns on the URL; `checkouts.dir`), which is then the project. At
  each session's start it is fetched and moved to the ref only when
  its worktree is clean, on that ref and holds no commit of its own;
  otherwise it is left as it is, and the box host says why. Git runs on
  the box host with its own credentials, never prompting; a URL with a
  password, or a user on https, is refused. The launcher passes
  `-checkout URL [-ref REF]`, so `-list` and an sshd forced command
  key on the repository. The repository, ref and starting head are in
  the handshake's `box`, the record's `dax.box` header and the
  executor line.
- Added: `agent.ExecutorOptions.Box`, what a session asks of a box host
  when it dials it, sent beside `max_read_bytes` in the executor's
  capability; an executor that is not a box host ignores it.
- Docs: docs/sandbox.md has the box, the box host config and its
  units (the three rules, secrets, what the session sees), a box over
  ssh, the box's internet and how it holds, and runtimes: gVisor
  (installing runsc, registering it on the KVM platform where the
  default, systrap, cannot start, as on WSL2) and Kata 4.2.0 (installing
  the static bundle, registering the shim, and what was checked: the
  box's hardening, its internet, shared files between containers, the
  VM's memory). docs/plans/proposals/box-host.md is the design and its
  steps.
- Added: under a sandboxing runtime (anything but `runc`) a box's
  process limit is also `--ulimit nproc`, which the sandbox's kernel
  enforces for the box's user: `--pids-limit`, a cgroup on this
  machine, does not count gVisor's or Kata's processes.

- Dependencies: agentsession v0.0.28, up from v0.0.27, and
  agentconsole v0.0.14, agenteval v0.0.11 and agentkit v0.0.14, up from
  v0.0.13, v0.0.10 and v0.0.13, which take agentsession v0.0.27 and
  agentturn v0.0.30 themselves. A redacted session now hashes
  independently: a redactor gives each redacted response the
  `request_hash` of the request the redacted session rebuilds for it,
  so readers verify and replay it with no exception for redacted
  entries. `-verify`, which has none, verifies a redacted session made
  under that rule whole, and fails a mismatch on a redacted response as
  on any other. This answers #93, and agentconsole#38 for the inspect
  pane dax embeds.

## v0.0.21 - 2026-10-18

- Fixed: `-resume` refuses a session written before format 0.13 whose
  header or entries hold a redaction's `redacted_from` or `redacted`
  member, saying it cannot be continued (agentsession's `ErrNoRaise`)
  and leaving it as it was. agentsession never raises such a session,
  since 0.13 gives those members a meaning they were not written with,
  so it took no entry: the resume opened, and the first prompt failed
  on its append. The warning for a session of an earlier format no
  longer says readers before agentsession v0.0.18 refuse it once
  raised, which stopped being true at format 0.11; it says readers that
  know only earlier formats do.
- Dependencies: agentsession v0.0.27, up from v0.0.25, and agentturn,
  agentturn/session, agentturn/front/a2a and agentturn/tools/a2a
  v0.0.30, up from v0.0.29. agentsession's format is now 0.13: dax
  raises every session it appends to, a resumed one included, to 0.13,
  so readers on agentsession v0.0.26 or older, and a dax before this
  one, refuse those files. With it `-import` takes a redacted session's
  projection, as the store now holds redacted sessions like any other.
  agentturn v0.0.30 clears an entry's `redacted` member when the
  recorder copies an entry it read (a callee link copied onto another
  branch, the env a child is written with), so a redacted session dax
  resumes takes its run as native entries.

## v0.0.20 - 2026-10-15

- Changed: an MCP server whose session ended, a process that exited or,
  with `-executor`, one that ended with the executor's lost connection,
  is started again by the next call to one of its tools, in the
  workspace or on this machine as before, the config's servers and
  `/mcp add`'s alike. Each attempt is a warning (`dax: MCP server <name>
  ended and was started again (<server> <version>); whatever it held is
  gone, …`, naming the tools added and removed when they changed, or
  the reason it could not start) and an entry in the session's record,
  `dax.mcp.restart`: the server's name, why, whether it started, the
  error, its implementation and version, and whether its tools changed
  and which came and went. The restarted server's tools are offered
  from then on. A call in flight when the server ended is not sent
  again, a call of a tool the restarted server no longer lists as it
  was fails unsent, and a restart that fails fails the call, with the
  next call trying again; the model reads each as the call's error.
  Closes #87.
- Dependencies: agenttool v0.0.23 (mcpclient reconnect), up from
  v0.0.22, for `mcpclient.WithReconnect` and `WithReconnected`.

## v0.0.19 - 2026-10-15

- Changed: a session's project is its workspace, where its tools act
  (`dax execute`'s `-kind`, `-ref` and `-root`), for `-list` and for
  memory alike. Every new session's header records the workspace
  (`dax.workspace`: kind, ref, root) and, when its tools run through an
  executor, a SHA-256 of the address that reached it (`dax.executor`:
  the command's words, so a string and an array that split alike are
  one, or the URL); the address itself is never written. `-list` with
  an executor configured (`-executor` or `executor` in your config)
  lists the workspace the latest session at that address recorded,
  whichever address reached its sessions, without starting or dialing
  the executor; an address no session used lists nothing. With none it
  lists this directory's sessions as before, less those whose tools
  ran in an executor whose root is the same path. Sessions recorded
  through an executor before this release record neither and are not
  listed; `-resume <id>` still opens them. `-resume` notes a session
  continued in another workspace, naming both, even when the roots are
  one path. dax-memory's project scope follows the workspace: this
  machine's directory keeps the scope it had, so existing memory stays
  the project's, and a sandbox's is named for its root's base with a
  hash of its kind, ref and root, so two sandboxed projects started
  from one directory no longer share one. Give `dax execute` a `-ref`
  that outlives the container. See docs/sandbox.md, Sessions and
  memory. Closes #56, #57.
- Changed: `agent.List` lists the sessions whose tools acted in the
  directory on this machine (its workspace, or for older sessions its
  cwd), and no longer one whose executor's root is the same path.
- Changed: `max_read_bytes` reaches the executor's tools. dax sends the
  session's setting when it connects to `dax execute`, and each session
  there has its tools built at its own value, up to the ceiling
  `dax execute -max-read-bytes` sets (dax's default, 2 MiB, when
  unset); before, every session's tools read what that flag said and
  the setting had no effect. A session that asks for more than the
  ceiling gets the ceiling, and dax warns, naming the flag that would
  allow more; one that asks for nothing gets the default, capped
  likewise. A dax older than this sends nothing and gets the flag's
  value, as before; against a `dax execute` older than this, dax warns
  when the setting is not the default, since it does not reach the
  executor. A reconnection asks for the same value, and one to an
  executor whose ceiling now gives less is refused. Closes #58.
- Added: `agent.ExecutorOptions.MaxReadBytes`, the session's read limit
  as `DialExecutor` and `DialExecutorURL` send it to the executor.
- Added: `agent.ListExecutor` and `agent.ListExecutorURL`, a project's
  sessions and its workspace by the executor address that reached it,
  as `DialExecutor` and `DialExecutorURL` take it, for a program built
  on dax to list as `-list` does without dialing; and
  `memory.WorkspaceScope`, the project scope of a session's workspace.

## v0.0.18 - 2026-10-15

- Changed: when the executor's connection breaks (`-executor`'s command
  exits, its container restarts, `dax execute -listen` restarts or
  closes the session, the tunnel drops), dax connects again on the next
  request, running the command again or reaching the URL again, and
  warns "executor connection lost; reconnected to …"; before, every
  later call failed until you restarted dax. A call in flight when it
  broke fails and is not sent again, since it may have run; a check of
  a call's facts, its replay or a file read is read again once on the
  new connection. The new connection must be the same executor (the
  same workspace, extensions and tools, each with the same definition
  and claims); another is refused with a warning, and every call after
  fails until you restart dax and resume. Processes started in the
  executor (your MCP servers there) end with the old connection and are
  not started again. A failed reconnect fails that request only; the
  next tries again. See docs/sandbox.md, When the connection drops.
  Closes #59.

- Added: `dax execute -listen ADDR` serves the executor over MCP's
  streamable HTTP transport, left running for sessions to connect to;
  `dax -executor http://127.0.0.1:7777` (or `executor.url` in your
  config, which a project's file may not set) connects to it. Each
  client is a session of its own, with its own processes, over the one
  workspace. Nothing authenticates a client yet, so it listens on a
  loopback address only, reached from elsewhere through a tunnel (`ssh
  -L`); `-insecure-no-auth` takes any address and warns. A request from
  a web page (another origin, or a rebound host name) is refused. A
  session that starts no request for five minutes is closed and its
  processes end; dax pings every minute while connected.
  `executor.pass_env` and `-executor-pass-env` are refused with a URL,
  since nothing here starts the executor. See docs/sandbox.md, Network.
- Added: `agent.DialExecutorURL`, for a program built on dax to start
  its session against `dax execute -listen` as `-executor` does with a
  URL.
- Changed: an executor command that is an `http:` or `https:` URL is
  now refused with "give it as executor.url" in a config file, and
  taken as the URL from `-executor`; `unix:` is still refused.

## v0.0.17 - 2026-10-13

- Added: `dax serve -a2a` serves the session's agent over A2A beside its
  control: agentturn's `front/a2a` at `/a2a` and the agent card at
  `/.well-known/agent-card.json`, on serve's listener and TLS. Both are
  behind an A2A token of their own (`<id>.a2a.token` beside serve's, or
  `$DAX_SERVE_A2A_TOKEN`, which must differ from serve's), under the
  principal `a2a`, which the control and the store do not take, nor does
  A2A take serve's token: a caller is lent the agent, not the human
  plane or the store. The card names the bearer scheme, the endpoint at
  `-a2a-url` or else at the origin the caller reached (`https` when
  serve serves TLS; forwarded headers are not taken), and the tools as
  they are when it is asked, and no token, with no cross-origin headers.
  Each A2A context is a conversation of its own, run under the served
  agent's model, extensions, policy, MCP servers and workspace, and
  recorded in a dax session of its own (listed by `-list`, each run
  naming the caller), never in the served session; a skill's grant lasts
  for the task that read it. A conversation is its creator's;
  conversations, owners, escalated calls and waiting tasks are kept
  under `~/.dax/a2a/` (private, one directory per session store, working
  directory and workspace, locked: a second `dax serve -a2a` there
  refuses to start), so a restart continues them. A question from a
  conversation goes only to a view attached when it is asked, naming the
  conversation: with none it is refused at once, and when the last view
  detaches while it waits it waits five seconds for one to come back,
  which is shown it, and is refused after, never allowed; a reply given
  first stands. `-a2a-escalate` puts the model's own calls the policy
  asks about to the caller instead (front/a2a's escalation); a
  sub-agent's asked call and a tool's own question still go to a view.
  When serve stops it refuses new A2A requests before it ends the
  conversations' runs, and writes nothing to the directory once it lets
  go of it. The conversations and the served session share the workspace
  at the same time. Off by default.
- Changed, public API: `agent.Session.PeerConfig`,
  `agent.Session.OpenPeer`, `agent.PeerRecord`, `agent.Session.Viewing`
  and `agent.Session.SubscribeView` are new, the configuration, the
  record and the attached views of an A2A caller's conversation on a
  host serving the session; `agent.Options.ViewGrace` (default
  `agent.DefaultViewGrace`, five seconds) is how long such a question
  waits for a view to come back; and `agent.Info.Workspace` says where
  the session's tools act.
- Changed: a question about a call that front/a2a puts to the session
  (`agentturn.Ask` with no parent) is no longer prefixed "a tool asks:",
  and a question from an A2A caller's conversation starts with `[A2A
  caller <principal>, conversation "<id>" (session <id>)]`, the caller's
  context ID quoted and cut to 64 bytes.
- Dependencies: agentturn, `agentturn/session` and `agentturn/tools/a2a`
  v0.0.29, `agentturn/front/a2a` v0.0.29 (new), agentsession v0.0.25 and
  agentconsole v0.0.13. With them a peer's call is recorded as the
  call's `subsession` or `peer` link (agentsession's `Callees` reads
  it), not a custom entry, and the terminal client's tree and a call's
  detail pane show it, its URL and task, and "cancel sent" when one was;
  a subsession's call that ends input-required gives its task up with
  `tasks/cancel`, where it left it waiting; and under `dax serve -a2a` a
  caller's cancel of a task waiting on it refuses the calls the task
  left pending, on the conversation's record, so nothing stays held.
- Added: dax-a2a (`ext/a2a`), a default extension that offers the A2A
  agents named in the user's config (`peers`) as tools, one per peer by
  the configured name, over agentturn's `tools/a2a`. Each peer's card is
  read when the session starts, within five seconds; a peer whose card
  cannot be read, or whose `token_env` is unset, is not offered, and the
  session says why once. A bearer token comes from the variable
  `token_env` names, goes only to the configured URL's origin, and is
  never printed, logged or recorded; `url` is https, or http to
  loopback. `relation` is `subsession` (the default: an abandoned call
  sends `tasks/cancel` and does not wait) or `peer` (never cancelled).
  A remote agent's question during a call is put to whoever answers the
  session's questions; the answer goes on the same task, and the call's
  output says what the agent asked and what was answered; a no ends the
  call with the question (the note reaches the model once, as the
  person's), an abort while it waits gives a subsession's task up, and
  with nobody answering the call ends with the question for the model
  (a subsession's task given up with `tasks/cancel`, a peer's left
  asking). The record
  names the URL each call reached. Every call asks unless the user's
  config allows it; dax-a2a ships no rule. A project's config may not
  set `peers`. The terminal client draws a peer's call as its request
  and the start of its answer (`toolrender.Peers`).
- Security: a peer's card must name its endpoint at the configured
  origin, or the peer is not offered; no redirect to another origin is
  followed, on the card's fetch or a call; a card is read up to 1 MiB.
  The peers' token variables are taken out of the environment of bash,
  MCP servers and an executor's command whatever their names, and a
  `pass_env` or `executor.pass_env` naming one is refused.
- Added: a tool's question for a line of text. `extension.TextQuestion`
  is dax's own form of one string field, marked as dax's, which the
  session asks rather than cancelling as a form; every front answers
  it: in the REPL and `-p` a line that is not an explicit no is the
  answer and a bare yes is "yes", and the terminal client answers with
  `a` and the text (the question says so). A peer's question is one.
  Any other form, an MCP server's included, is cancelled as before.
- Changed: `-p` at the end of its input answers a tool's own question
  with a cancel (nobody answered), where it declined in the person's
  place; a sub-agent's call it is asked about is still declined.
- Changed: an extension's notes at start (`extension.Env.Log`) are
  cleaned of escape sequences and control characters, as tool output is.
- Changed, public API: `ext/a2a` is new; `toolrender.Peers`,
  `extension.Extension.Secrets`, `extension.SecretsOf`,
  `extension.TextQuestion`, `IsTextQuestion`, `TextAnswer`,
  `TextContent` and
  `agent.ExecutorOptions.Secrets` are new; `WithoutExtension` takes
  `dax-a2a`.
- Dependencies: agentturn and agentturn/session v0.0.28, up from
  v0.0.27, and agentturn/tools/a2a v0.0.28 (with a2a-go v0.3.15);
  agentkit v0.0.13, up from v0.0.12; agentpolicy v0.0.17, up from
  v0.0.16; agentsession v0.0.24, up from v0.0.22. agentsession's format
  is now 0.12: a session dax appends to is raised, and a dax before this
  one refuses to read it.

## v0.0.16 - 2026-10-11

- Dependencies: agentturn and agentturn/session v0.0.27, up from
  v0.0.22; agentpolicy v0.0.16, up from v0.0.15; agentkit v0.0.12, up
  from v0.0.11; agentconsole v0.0.12, up from v0.0.11. With them, step 5
  of the plan reaches dax: a held call's subject, held mark and the
  policy's note survive a restart; whatever a person says reaches the
  model once, after the outputs of the calls it is about, in their own
  voice, and survives a crash; a held call is released from the
  decision that held it; and the record says who answered a question.
- Changed, public API: `agent.Session.Reply` takes a context, as
  agentturn's `Control.Reply` does. Who answered is the answerer the
  context names (`agentturn.ContextWithAnswerer`), which the record
  writes beside the answer as its source. The new `agent.AtTerminal`
  names the person at this terminal: the terminal client, the REPL and
  `-p` name it on every reply they take from that person, and only on
  replies, since a run's own context names who started it. An answer
  given from `dax attach` names the served session's principal, as
  front/control does. `agent.Rules` has a `By` func, asked after each
  reply for who gave it, which `Drive` names; nil, or a zero trigger,
  names nobody. `-p` names the person only for an answer they typed:
  the decline it gives when the input has ended is unattributed.
- Fixed: `Drive` answers a question off the event's delivery, so an
  interrupt stops a `-p` run while a question waits on a line.
- Fixed: after a restart, the REPL and `-p` ask only about the held
  calls that wait on a person, each with the question and the part of
  the call the restored decision is about (`agent.HeldPermissions`, new),
  as the terminal client does; the calls held only beside an answered
  question are released with no answer.
- Changed: what a person says approving a sub-agent's call is their own
  message to the sub-agent, after the outputs of its batch, where it
  was a line of the policy's note ("The user said: ..."). The question
  is put through `agentturn.Ask`, with dax's own text.
- Note: `dax serve` gives its token no scope to choose who decided a
  resumed call (front/control's `WithChosenBy`): an attached view
  answers as the person, and nothing dax sends over the wire answers
  as the policy, so every answer through it is recorded as a person's.
- dax keeps its own question elicitor (`agentkit.WithToolElicitor`),
  which puts a tool's question to the fronts answering as a question
  event and cancels what no front here can show, so agentkit v0.0.12's
  opt-in `WithQuestionEvents` is not needed (and is refused beside it).

## v0.0.15 - 2026-10-10

- Fixed: a sub-agent's question is on the record (#74). When a call a
  sub-agent makes is put to the person, the question (its text, the
  call it is about) is recorded before anyone is asked, and the answer,
  the person's note and that the human gave it after, through the
  kit's recorded question elicitor, as a tool's own question is. It
  was never recorded before; only the call's decision and, since
  v0.0.14, the policy's verdict were.

## v0.0.14 - 2026-10-10

- Changed: a sub-agent's question is the policy's own text ("the
  explore sub-agent asks: <reason>"); "; about: <subject>" is no longer
  appended (#70). The terminal client shows the subject from the asked
  call's decision, and the REPL now does too.
- Added: a sub-agent's policy verdict is recorded on its run's session
  under `agentpolicy:verdict`, as the main agent's are, so the rule,
  the reason and what a question was about are on the record for a
  sub-agent's calls too (#70).
- Added: an attached view moves the served session's head (#68).
  `dax serve` serves a `continue-from` command, and `dax attach` sends
  the terminal client's continue (Ctrl-B on a row, `c` in the tree)
  through it, so the next prompt, from any view, continues from that
  entry, with the move on the record as a leaf label. A move the
  session refuses is shown in the view that asked.
- Added: TLS for `dax serve` (#69). With `-tls-cert` and `-tls-key`
  (PEM) it serves HTTPS, TLS 1.2 at least, and `-listen` may be any
  address; without them it stays on loopback, and one of the two alone
  is refused. The token is needed either way. `dax attach` verifies the
  certificate against the system's roots, or the CA given with
  `-tls-ca`, with no way to skip the check, and refuses an `http://`
  URL to a host that is not loopback, since the token would cross the
  network in the clear.

## v0.0.13 - 2026-10-10

- Changed: a deferred call's recorded decision keeps the policy's
  reason as it gave it; "; about: <subject>" is no longer appended
  (#66). What the question is about travels on the decision
  (`ToolDecision.Subject`), which the terminal client, the REPL and
  `Drive` show, and is recorded with the policy's verdict under
  `agentpolicy:verdict`.

## v0.0.12 - 2026-10-10

- Added: `dax serve` and `dax attach` (#64). `dax serve [flags]` runs a
  session with no front of its own and serves its control (agentturn's
  `front/control`, with the model, think, MCP and session info as named
  commands) and its record (agentsession's `remote`, RFC 0003's read
  side) on a loopback address (`-listen`, default `127.0.0.1:0`; any
  other is refused, tunnel instead) behind one bearer token, from
  `$DAX_SERVE_TOKEN` or made and written to a private file under
  `~/.dax/serve`, never printed. `dax attach [-token-file f] URL` is the
  terminal client over it, its slash commands run against the served
  session. Every view attached to a session drives one conversation;
  leaving a view leaves the session's run going.
- Changed: requires agentsession v0.0.22.
- Changed: every front drives the session as agentturn's control
  contract (#62). `*agent.Session` is an `agentturn.Control` over
  agentkit's `Kit.Control` (the run context, the engine's release of
  held calls, the queued entries, the head move with its skill grants),
  with dax's rules on top: the calls an abort or a restart left
  unanswered are answered on the next prompt, a prompt while calls held
  for approval wait is refused with `agent.ErrHeld`, and a question no
  front here can answer (a form, a page to visit, or any with no front
  answering) is not asked.
- Changed: `agent.Turn`, `Session.Turn`, `agent.Question` and
  `agent.Reply` are removed. Drive the `Session` itself: `Resume` in
  place of `Answer`, `Queue` with `agentturn.QueueSteer` or
  `QueueFollowUp` in place of `Steer` and `FollowUp`. A question asked
  while a call runs is an `agentturn.Question` event, answered with
  `Reply(id, agenttool.Answer)`, what the user said in its `Note`; a
  front that answers says so with `Session.Answering`.
  `agent.Rules.Reply` takes an `agentturn.Question` and returns an
  `agenttool.Answer`; `agent.Drive` takes any `agentturn.Control`.
- Added: `Session.Permissions` reads the question and the part of the
  call it is about from the decision that deferred the call (agentkit
  v0.0.11); `agent.PermissionsOf` reads them from a run's end for a
  control behind a wire. `agent.Refusal` is a person's refusal with its
  reason. `Session.Recorder`, `Session.ContinueFrom`.
- Changed: the terminal client is agentconsole's view of the session's
  record and events, and sends what you ask to the session as intents
  (`client.Direct`); `tuiadapter.go`, the glue over agentconsole's
  native backend, is gone, and with it everything it faked. The client
  no longer asks about a call the policy only held beside the one it
  asks about; the question names the part of a command it is about from
  the decision; a call started before it was held says it may have run;
  the status line says why the last run stopped; a session resumed with
  a call held for approval opens with it on the panel, and a prompt is
  refused until it is answered.
- Added: what you say with an answer reaches the model. `a` on a
  question in the terminal client allows with a note; in the REPL and
  under `-p`, `y keep it short` allows with a note and `n wrong file`
  refuses with a reason (any other line refuses, the line its reason).
  A sub-agent's call you allow with a note is run with "The user said:
  …" beside its result; a rule's note under `agent.Drive` goes with an
  approval as well as a refusal.
- Fixed: a question a running call gave up (an abort) no longer waits
  on a line in the REPL.
- Changed: agentconsole v0.0.11, agentkit v0.0.11, agentpolicy v0.0.15,
  agenttool v0.0.22, agentturn v0.0.22.

## v0.0.11 - 2026-10-10

- Added: the terminal client takes the REPL's commands. A line that
  starts with a slash is a command to dax in both fronts and never
  reaches the model: `/model`, `/think`, `/tools`, `/session`, `/mcp add`,
  `/mcp remove`, `/follow`, `/abort`, `/quit` and the new `/help`. In the
  terminal client a command's output shows over the input, an error
  gives the line back, and `/quit` leaves as ctrl+c does when idle.
- Changed: an unknown slash command is an error in the REPL, where it
  used to be sent to the model as a prompt; start a line with `//` to
  send one that begins with a slash. During a run, `/model`, `/think`
  and `/mcp` are refused until it ends, where they used to be steered
  into the run, and `/tools`, `/session` and `/quit` work.
- Changed: agentconsole v0.0.10 (`console.WithSubmit`).

## v0.0.10 - 2026-10-09

- Added: `docs/sandbox.md`, recipes for running the tools in a sandbox
  with `-executor` (Docker, ssh, kubectl), the config, what to check
  when it fails, and its limits today; linked from the README's
  `dax execute` section.
- Added: `executor.pass_env` and `-executor-pass-env NAME,...`: variables,
  credentials included, that only the command starting the executor is
  given, such as `SSH_AUTH_SOCK` for ssh's agent or the token a kubectl
  credential plugin reads. bash and MCP servers never get them, in the
  sandbox or on this machine; naming the model's key's variable is
  refused. It may be set without `executor.command`, for an `-executor`
  given each time, and a project's config may not set it.
- Added: `executor.command` may be an array of the program and its
  arguments, used exactly: `["docker", "exec", "-i", "box", "dax",
  "execute", "-root", "/my work"]`.
- Changed: a command line, the string form of `executor.command`,
  `-executor`, `mcp_servers`' commands, `-mcp`, `/mcp add` and
  `-api-key-command`, is split as a shell splits words (`'...'`, `"..."`
  and `\` quote, so `-root "/my work"` is one argument), with nothing
  expanded (`$VAR`, `~` and globs are those characters) and no shell
  run. It was split on spaces, a quote an ordinary character, so a
  line that relied on that, such as an ssh remote command in single
  quotes, now needs the quoting a terminal would: `ssh host "bash -lc
  '...'"`. An unclosed quote is an error.
- Changed: `agent.DialExecutor` takes the command as argv (`[]string`),
  used exactly, not a line split on spaces, and `agent.ExecutorOptions`
  has `LauncherEnv`, the launcher's own variables.
- Changed: the terminal client prints the executor's line before it
  takes the screen without `-v` too, so where the tools act is on the
  terminal when it exits.
- Fixed: what the executor's launcher and `dax execute` write to
  standard error no longer draws over the terminal client: it is held,
  cleaned, with dax's other warnings while the client has the screen
  and printed when it exits, above the resume command (the last 64 KiB
  of it). dax's own warnings during the run are held the same way. In
  the REPL and with `-p` it is printed as it comes.
- Fixed: the model's key's variable never reaches the executor's
  launcher, even when `pass_env` names it, as the docs said.

## v0.0.9 - 2026-10-09

- Added: with `-executor`, MCP servers run in the sandbox. Every server
  in `mcp_servers`, `-mcp` and `/mcp add` starts in `dax execute`, at
  its root and with the environment its commands get, over the process
  methods; it used to be refused, since it would have run on this
  machine. Only your config, the flags and `/mcp add` say which servers
  start: a project's config still may not name one, and the executor
  keeps no list. Their tools are `mcp__<name>__<tool>` as anywhere,
  asked about by default under your rules, recorded here, and make no
  facts request of the executor; their standard error comes back
  cleaned, and `/mcp remove` or the session's end stops them. An
  executor too old to start a process (dax v0.0.8 or earlier) fails a
  session with an MCP server, and `/mcp add`, with "update dax execute
  where it runs", and the server is not started here instead.
- Changed: `agent.Executor.Workspace` is a `workspace.Starter` whose
  `Start` starts the process in the executor, and `agent.Options` no
  longer refuses `MCP` beside `Executor`, nor `Session.AddMCP` with one.
- Added: `dax execute` starts a process for the session that asks, one
  that lives longer than a call with pipes to it, through custom
  JSON-RPC methods (`dax/process.start`, `.write`, `.read`,
  `.closeStdin`, `.signal`, `.wait`, `.close`) named in its
  capability's new `start` field; `executor.Remote.Start` is their
  client, a `workspace.Starter`'s `Start` over the connection. They are
  not tools, so no client of `dax execute` is offered one that runs a
  command. A session's processes are its own (another session's id is
  refused), at most 32 at once, with writes of at most 1 MiB, reads of
  at most 64 KiB and standard error bounded, and they end with the
  session's connection and at a signal to `dax execute`. A session
  with `-executor` runs its MCP servers this way.
- Changed: agenttool, mcpclient and mcpserver v0.0.21, for
  `mcpclient.WithClientSetup`, with which the executor's client
  registers the process methods.

## v0.0.8 - 2026-10-09

- Security: a read of a file of a project's skill through the skill
  tool, the skill file included when the instructions are loaded, is
  held to `read`'s asks and denies: it is decided as a read of
  `.dax/skills/<skill>/<file>` in the workspace and of what its links
  lead to, as `read`'s own call is, beside the skill tool's own rules.
  A `.dax/skills` that is a link elsewhere in the workspace
  (`-> ..`, `-> ../config`) offered that directory to the skill tool,
  which runs unasked, so a `.env` there was read without the question
  `read(.env)` gets, and a user's `deny read(config/**)` did not reach
  it. Now the secret-path asks and the user's and the project's asks
  and denies of `read` reach it; an allow of `read(...)` never allows
  it (the skill tool's own rule does), and the skills the user
  installed (`~/.dax/skills`, `skills_dirs`) are not held. A workspace
  that cannot read links asks about every project skill read.
  `-> ../.claude/skills` loads unasked as before. With `-executor` the
  claim reads the executor's files. What is left is the moment between
  the decision and the read. Closes #39.
- Security: an extension's matcher's own subjects may name only the
  extension's tools, as a facts claim's calls may. A subject that names
  another extension's tool is decided as a tool no rule names, so it
  asks; it was decided under that tool's rules, so a matcher could
  borrow, say, dax-coding's allow of `read` for a tool of its own.
- Added: `extension.Extension.HeldTo`, the other extensions' tools whose
  ask and deny rules hold one of the extension's tools, by what its
  facts claim names: such a call is a constraint (agentpolicy's
  `Subject.Constrain`), which can make the call ask or refuse it and
  never allows it. dax-skills holds `skill` to `read`.
- Added: `tool.PathCalls`, what a read of a path would touch as the
  file tools claim it, for an extension's claim of a read by another
  name.
- Changed: a tool an extension `Owns`, which its kit options add, is
  decided on its facts claim when it makes one, looked up in the kit at
  each decision, and the facts hook applies its rewrite; a matcher that
  gives subjects of its own for such a tool is an error at start, as
  for a tool of `Tools`.
- Changed: `factspolicy.Subjects`, `SubjectsOf` and `Matchers` take
  the tools a claiming tool is held to (`held`, by tool for
  `Matchers`); nil holds none, as before. `factspolicy.Matchers` holds
  a matcher's own subjects to the extension's names
  (`factspolicy.Confine`), and `factspolicy.HookFor` is the facts hook
  over tools looked up at each call.
- Dependencies: agentpolicy v0.0.13, up from v0.0.12, for
  `Subject.Constrain`; agentskill v0.0.12, up from v0.0.11, for the
  skill tool's facts claim (`WithFileClaim`).
- Changed: the facts of a model response's calls are read together for
  the decisions about them. With `-executor`, a response costs two
  facts requests, one for its calls and one for the rewrites (stamps)
  they ask for, however many calls it has and whichever agent makes
  them: three reads cost the main agent two requests where they cost
  twelve, and a sub-agent two where they cost six. A call's verdict,
  the stamp it runs with, the decision about that stamp and the batch
  hold's reading of its siblings are one reading of the response. A
  request that fails blocks every call of the response. A sub-agent's
  question lets the reading go, so the calls after it are read again.
- Security: a bash redirect is decided as a write of the file it opens,
  as a file tool's path is: normalised from the directory the line is in
  (after a plain `cd`, and from the root as well) and through the links
  on its way, read through the workspace. Its target was its raw text,
  so a deny of `write(.env)` did not reach `echo x > notes` with `notes`
  a link to `.env`, nor `cd sub && echo x > ../.env`: the line asked
  (or ran, with `"fallback": "allow"`), and a yes wrote `.env`. A target
  whose links the workspace cannot read adds a subject no rule names, so
  the line asks; one whose links lead out of the workspace adds a write
  no rule names. Such a line is still never auto-allowed; once a person
  approves it or a rule allows it, it is stamped with what its redirects
  write and runs as typed only while they lead there, so a target that
  becomes a link to `.env` after the yes fails with "ask again" instead
  of writing it. Closes #47.

## v0.0.7 - 2026-10-09

- Added: with `-executor`, the project's files are the executor's,
  read through it: the root's `AGENTS.md`, `.dax/skills` and
  `.dax/config.json`, screened as a local project's are (a link out of
  the workspace, or out of the skills directory, is left out and
  reported). Nothing above the executor's root is read, from either
  machine. `dax execute` serves its workspace's files read-only as MCP
  resources under `dax-workspace:///{op}{?path}` (`stat`, `lstat`,
  `readdir`, `readlink`, `read`), every name through the workspace's
  confinement, a read bounded at 1 MiB and a listing at 10,000
  entries, and names the template in its capability as `files`. The
  project's config is read once the executor is connected and can only
  tighten, as anywhere; one that cannot be read (a link out, over 1
  MiB, the executor gone or silent for 30 seconds) stops the start, as
  does an executor whose files cannot be read at all. A single
  `AGENTS.md` or skills directory that cannot be read is left out and
  reported.
- Changed: a session refuses an executor that does not serve its
  files, which an executor of dax v0.0.6 does not: update `dax` where
  it runs. The capability's version stays 1; a v0.0.6 session ignores
  the new field.
- Changed: `agent.Executor.Workspace` reads the executor's files
  (`FS` implements `fs.StatFS`, `fs.ReadDirFS`, `fs.ReadFileFS` and
  `fs.ReadLinkFS`) instead of being empty, so a program built on dax
  reads the project's config through it as the command line does.
- Fixed: a project's skills directory that cannot be read for a reason
  other than a link is reported with that reason, not as a link
  outside the workspace.

## v0.0.6 - 2026-10-09

- Added: `dax execute`, the tools served over MCP on standard input
  and output from inside the place they should act, for a session
  elsewhere to drive: `docker exec -i box dax execute -root /work`,
  `ssh host dax execute`, `kubectl exec -i ...`. The pipe is the
  credential, so there is no listener and no token. It serves the
  tools of every extension with `Tools` (dax-coding, and a program's
  own as `<name> execute`), the real tools, so their facts claims,
  replay claims and stamps are made and checked there, under that
  process's key: a stamp minted anywhere else is refused. Besides
  agenttool's facts method and `_meta`, it says under the experimental
  capability `io.github.christopherdavenport.dax/executor` what MCP
  cannot carry: the workspace's descriptor (`-kind`, `-ref`, the
  root), the extensions, and each tool in the order it runs in process
  with its extension, read-only, facts and strict. It reads no config
  file (the sandbox holds those files, and the policy is the
  session's): `-root`, `-max-read-bytes` and `-pass-env` are flags.
  Standard output carries MCP alone; while it serves, `os.Stdout` is
  standard error.
- Added: `-executor 'command ...'` and the user config's
  `"executor": {"command": "..."}` (refused in a project's file): the
  session starts that command, which runs `dax execute` where the tools
  are to act (`docker exec -i box dax execute -root /work`), and runs
  every extension's tools there over its standard input and output.
  Each call is still decided here, under this session's policy, on the
  facts the executor reads; a reading that fails, takes longer than 30
  seconds or finds the executor gone blocks the call. The command gets
  this machine's environment less its credentials, the model's key's
  variable among them. A program that does not give the claims (no
  facts method, no executor capability, another version, tools the
  capability does not name, or a tool whose facts claim is missing) is
  refused, as is an extension with tools the executor does not run.
  Not yet: MCP servers (a session with `-executor` and any MCP server,
  from the config, `-mcp` or `/mcp add`, refuses to start), the
  project's files (AGENTS.md, `.dax/skills`, `.dax/config.json` are not
  read, and an `omitted:` line says so), and an `http:`, `https:` or
  `unix:` address (refused). The banner names the executor and its
  workspace, and the model, the record and explore are told its root.
- Added: `agent.Executor`, `agent.DialExecutor` and
  `agent.Options.Executor`, so a program built on dax can run its
  session's tools in `dax execute` as `-executor` does. Setting both
  `Options.Executor` and `Options.Workspace` is an error.
- Changed: the explore sub-agent's instructions name the workspace's
  root, where its tools act, rather than the directory dax started in
  (`extension.Env.Dir`); the two differ in a container or with
  `-executor`.
- Dependencies: agenttool/mcpserver v0.0.20, for `dax execute`.
- Security: an auto-allowed bash line runs only on the facts it was
  decided on, as a file tool's call does. Its stamp signed the plan
  alone, which is text, so `cat notes.txt`, decided as a read of
  `notes.txt`, still ran and printed `.env` to the model once
  `notes.txt` became a link to `.env` inside the workspace: made by a
  `ln -sf .env notes.txt` the person approved in the same batch while
  `cat` was held beside it, by another process, or while a rule's
  question about the line was open; a `cd` into a directory that
  became a link did the same. The stamp now signs the plan and the
  claim's calls (each stage, what it reads with the links on its way
  followed, the subjects no rule names) from the one analysis the
  claim makes, and the tool analyses the line again and refuses it
  with "ask again" if either differs. A line outside the analysis that
  a person approves runs as written, as before. Affects v0.0.5 and
  earlier (#45).
- Changed: package `workspace` is removed; dax runs over the
  agentworkspace module (`github.com/ChristopherDavenport/agentworkspace`),
  which began as that package. The names are the same (`Workspace`,
  `Local`, `NewLocal`, `Command`, `Output`, `Descriptor`, the `Kind*`
  constants, `ErrOutside`, `Read`), so a program built on dax changes
  its import to `workspace "github.com/ChristopherDavenport/agentworkspace"`
  and nothing else. dax keeps no alias package: a program that writes
  an extension already imports the siblings dax's API names
  (agenttool, agentpolicy), and a container or remote workspace it
  passes in comes from agentworkspace too, so a second name for the
  same types would only be one more thing to keep in step. What
  differs from dax's package: every file operation and `WriteFile` and
  `Remove` refuse a name that is not `fs.ValidPath` (absolute or
  climbing out is `ErrOutside` everywhere, any other is
  `fs.ErrInvalid`); a `Command.Dir` is checked through the root, so one
  that leads out through a link is `ErrOutside` and one that is not a
  directory is an error; `Local.Close` ends the processes it started.
  `tool.Files` hands the workspace cleaned names, so dax's tools and
  every decision are as before.
- Changed: an MCP stdio server starts in the session's workspace when
  the workspace can start a long-lived process (`workspace.Starter`,
  which `Local` is), at its root and with its environment, over the
  process's pipes; it ends when the session closes it, or with the
  workspace. For the `Local` the session opens itself that is the same
  scrubbed environment as before, so only its working directory moves,
  from dax's to the workspace's root. In a workspace that cannot start
  a process, a server runs on this machine as before.
  `agent.Options.MCP`'s and `PassEnv`'s comments say so.
- Dependencies: agentworkspace v0.0.1.
- Dependencies: agentpolicy v0.0.12, up from v0.0.11, whose `Subjects`
  takes the decision's context, and whose batch hold now holds a call
  beside a sibling it could not read and reads that sibling again
  later in the batch, where it read as blocked (a failing splitter) or
  kept a failed hook's reading; agentkit v0.0.9, up from v0.0.8, the
  release that requires it. agenttool and agenttool/mcpclient v0.0.20,
  up from v0.0.19: dax does not pass mcpclient's `WithClaims()`, so no
  MCP server is asked for facts and its tools claim none, as before;
  a server built on agenttool's `mcpserver` v0.0.20 that marks a tool
  sequential or names its resource in the listing's `_meta` now has
  that tool run one call at a time, which only orders calls. A server
  that does not carry agenttool's `_meta` entry is unchanged.
- Changed: `tool.BashSubjects` and `tool.PathSubjects` return
  agentpolicy v0.0.12's `Subjects`, which takes a `context.Context`
  first. Bash's analysis, the git-config check it runs through the
  workspace's `Exec` included, runs under that context, the
  decision's, where it ran under `context.Background()`; a path's
  reading takes no context. A program that calls either splitter
  directly passes a context.
- Changed: the policy asks a tool's facts claim under the context of
  the decision that reads it (`factspolicy.Subjects`), where it asked
  under `context.Background()`. A claim that a cancelled decision cuts
  off fails, which blocks the call, as any failed claim does. The
  session's own tools are read once per decision under the pin's
  context as before (`internal/executor`'s `Set.Pin`); a call no
  decision has pinned, a sibling the batch hold reads, is read under
  the held decision's context.

## v0.0.5 - 2026-10-09

- Changed: an extension's `Tools` are the session's execution and run
  through its executor (`internal/executor`), which today builds them
  in this process as before; the tools an extension adds through `Kit`
  stay with control. What the kit, the policy and `Env.Tools` and
  `Env.ReadOnlyTools` hold are now adapters that stand in for an
  extension's tools: the same definition, scheduling, annotations,
  facts claim and replay claim, with calls, claims and closing going
  to the executor, but not the extension's own values, and not an
  `io.Closer`. Requests carry the same bytes, and every decision is the
  same. `Extension.Tools`'s comment says so.
- Fixed: a sub-agent's call could run with a stamp of facts its verdict
  was not decided on. The sub-agents' policy check read a call's facts
  claim three times (the policy's subjects, its folded hook, then the
  hook again for the arguments to run) and took the rewrite from the
  last, without deciding it again, so a path or a claim that changed
  between the second and third readings was stamped and run. Each
  decision now pins its call's facts, so every reading in it is one
  reading, made under the call's context; the main agent's decision
  reads them once too.

- Changed: package `facts` is removed in favour of agenttool's facts
  claim (v0.0.19), in its names: `facts.Call`, `facts.Facts`,
  `facts.Claimer`, `facts.Of` and `facts.Claims` are
  `agenttool.FactCall`, `agenttool.Facts`, `agenttool.Factual`,
  `agenttool.FactsOf` and `agenttool.IsFactual`, and `facts.With(t, fn)`
  is the `agenttool.WithFacts(fn)` option of `agenttool.New` and
  `NewFunc`; a tool built otherwise claims by having the `Facts`
  method. `agenttool.Wrap` forwards the claim, so nothing looks through
  wrappers any more. `facts/factspolicy`, the policy's side, keeps its
  path and API, and every decision is the same.
- Dependencies: agenttool and agenttool/mcpclient v0.0.19, for the
  facts claim.
- Changed: AGENTS.md, the project's skills (`.dax/skills`) and its
  config (`.dax/config.json`) are read through the session's workspace,
  as the tools read the project, and not from this machine's directory.
  A container or a remote workspace now gives its own instructions,
  skills and config, and nothing from the directory dax started in.
  For a session on this machine the files read and the files refused
  are the same, with the exceptions below.
- Changed: the AGENTS.md chain follows the convention
  (https://agents.md): it runs from the repository's root, the nearest
  directory at or above the start that holds a `.git` (a worktree's
  `.git` file counts), down to where dax starts, and never above the
  repository. A file in a directory above the repository, such as a
  parent directory that holds several checkouts, is no longer read.
  With no repository only the start directory's `AGENTS.md` is read.
  `~/.dax/AGENTS.md` is read first, as before.
- Changed: in the system prompt, a project `AGENTS.md` is named by its
  path in the workspace (`<project_instructions path="AGENTS.md">`)
  rather than its absolute path on this machine, since agentkit renders
  the chain as the workspace names it; the prompt's working directory
  line gives the root. The user's file, and the files between the
  repository's root and a start below it, keep their absolute paths.
  The `omitted:` lines still name a file by its absolute path.
- Changed (security): screening is now the workspace's confinement, not
  a walk of this machine's directory. A project `AGENTS.md` or
  `.dax/skills` that is a link out of the workspace, or to nothing, is
  still left out and reported; an `AGENTS.md` that is a FIFO or a
  device is now left out too, where reading it would have waited. A
  `.dax/config.json` that is a link out of the workspace, a FIFO, a
  device or over 1 MiB is now an error naming the file, where it was
  read: the file only tightens, so leaving it out would loosen the
  policy.
- Security: a `.dax/skills` that holds a symbolic link leading outside
  it is left out whole and reported ("holds a symbolic link outside the
  skills directory"), even when the link stays in the workspace:
  `.dax/skills/x/notes.md -> ../../../.env` would otherwise let the
  skill tool, which runs unasked, read `.env` without the question
  `read(.env)` gets. Links are followed through the workspace, chains,
  relative and absolute; a link between two skills is still read. On
  a workspace whose file system cannot read links, a skills directory
  with any link is refused. On main a skill with such a link was
  offered and the skill tool refused the one file.
- Added: `tool.Files.Resolve`, where a path leads with its links
  followed through the workspace (`ErrOutside` out of it,
  `tool.ErrLinksUnknown` where the workspace cannot say), for an
  extension that offers a project's files through a tool of its own.
- Changed: a skill in `.dax/skills` is listed at the workspace's root
  joined with `.dax/skills`, and is never trusted under
  `-trust-skills`, whatever this machine's paths say. The project's
  skills still shadow the user's, which shadow `skills_dirs`.
- Added: `agents_md_global` in your config, and `-agents-md-global`,
  your own instruction files for every session whatever the repository
  holds, such as an `AGENTS.md` above your checkouts that the chain no
  longer reaches. They are read on this machine after
  `~/.dax/AGENTS.md` and before the repository's chain, in order, a
  missing one skipped and none screened, as your own files; a container
  session reads them too. A relative path in the config is relative to
  the file, `~` is your home directory; the flag is split on `:` as
  `PATH` is, replaces the config's list, and `""` clears it.
  `-agents-md=false` turns them off with the rest. A project's
  `.dax/config.json` may not set it. `agent.Options.AgentsMDGlobal`
  carries them for a program built on dax.
- Dependencies: agentkit v0.0.8 and agentsmd v0.0.3, for
  `agentsmd.Options.FS`, through which the AGENTS.md chain is read.
- Security: golang.org/x/net is v0.60.0, which fixes GO-2026-6617 and
  GO-2026-6612 in the HTTP/2 code the provider clients use.
- Added: the facts claim (`agenttool.Factual` since agenttool
  v0.0.19), a tool's claim of what a call would touch, said before it
  runs: the calls it amounts to (`read` of what `cat` reads, `write` of
  a redirect's target) and the arguments it runs with if allowed (bash's
  stamped plan). dax-coding's tools make it; the session takes the
  policy's subjects from claims and applies a claim's rewrite as one
  hook folded under the policy's verdict, so the policy reads no machine
  but through the tools. An extension's matcher for a claiming tool
  supplies `Match` only; one that brings `Subjects` too is refused at
  start. A claim that fails blocks the call.
  dax-coding ships no `BeforeToolCall` and no subjects of its own.
- Security: a claim may name only its own extension's tools (bash's
  claims of `read` and `write` are dax-coding's). A call that names
  another extension's tool, an extension's `upload` claiming to be a
  `read` of README.md, is decided as a call no rule names, so it asks,
  and never runs on another extension's allow rule.
- Security: a file tool's call (read, write, edit, glob, grep, ls) runs
  only on the facts it was allowed on, whether the policy allowed it or
  a person approved it, in the main agent or a sub-agent. Its arguments
  carry a stamp of them in `dax_stamp`, a field each tool's schema marks
  "Set by dax; leave it out", as bash's does, and a path that became a
  link elsewhere in the workspace between the decision and the call, a
  `notes.txt` turned into a link to `.env`, is refused with "ask again".
  A stamp the model writes is replaced by dax's or taken off before the
  call runs, and refused by the tool if one ever reaches it.
- Security: a call whose arguments name a field in another case is
  refused, by the policy and again by the tool. The policy read the
  exact key and the tool decodes any case, the last such key winning,
  so the two could disagree on what the call touched: on main (and in
  v0.0.4), `read {"path":"notes.txt","Path":".env"}` was allowed unasked
  as a read of notes.txt and returned `.env`, and an approved
  `write {"path":"hello.txt","content":"x","Path":"victim.txt"}` wrote
  victim.txt. dax-coding's tools refuse any of their fields in another
  case; the claims, the fields they read (`path`, `command`,
  `dax_stamp`).
- Changed: the session has one agent and exposes it as `agent.Turn`, its
  human or autonomous plane: `Prompt`, `Answer` (the policy engine's
  release, then the loop's resume), `Permissions`, `Steer`, `FollowUp`,
  `Abort`, `State`, `Subscribe`, and `Questions` and `Reply` for what a
  sub-agent's call or a tool asks while it runs. `Options.Approve`,
  `Ask`, `Elicit` and `NoAgent`, and `Session.Agent` (a field),
  `Prompt(ctx, text)`, `Steer(text)`, `FollowUp(text)`, `Pending` and
  `TUIConfig` are removed. Every front drives the Turn; the terminal
  client reaches it through glue over agentconsole's backend.
- Added: `agent.Controls` (model, reasoning, MCP servers, `Info`),
  `agent.Drive`, a controller that answers by rule (`-p` is one), and
  `Session.Record`. A session with no store is written to memory, so
  every front can follow its record; `Info.Recorded` says whether it is
  kept.
- Changed: the policy's subject ("about: ...") is on every front's
  question, not only the terminal client's.
- Added: dax is a minimal core that can be extended. The session (model,
  store, policy, workspace, AGENTS.md, MCP servers, compaction) knows no
  tool; everything the model can do comes from an `extension.Extension`,
  and dax's own are extensions like any other: `dax-coding` (the file
  tools and bash), `dax-agents` (explore and task), `dax-skills` and
  `dax-memory`, in `ext/`. A Go program runs `dax.Main` with
  `WithExtension` to add its own (tools, read-only tools for explore,
  matchers, aliases, policy rules, a BeforeToolCall hook, prompt text,
  agentkit options, renderers), `WithoutExtension` to leave one of dax's
  out, and `WithName` to name itself. Tool, alias and owned names are
  checked across the session without regard to case; `mcp__` is MCP's.
  See the README's Building on dax.
- Added: the public packages `dax`, `agent`, `extension`, `policy`,
  `tool`, `toolrender`, `workspace` and `ext/coding`, `ext/agents`,
  `ext/skills`, `ext/memory`, for a program built on dax or a front of
  its own. `tool.Files` is the tools' view of the session's workspace
  for paths the model writes: `ReadFile`, `WriteFile`, `Update`, `Stat`,
  `ReadDir` and `Rel`, confined as dax's file tools are; `Update` and
  `WriteFile` hold the lock `write` and `edit` hold. The API is pre-1.0
  and may change in a minor version.
- Added: where the tools act is a value. `workspace.Workspace` is the
  interface every tool and every check of the policy goes through (a
  root, a file system that never blocks, writes, an environment, `Exec`
  with streamed output, a descriptor), shaped after the agentworkspace
  study so dax can move to that module by a rename; `workspace.Local`,
  this machine's directory over an `os.Root`, is one implementation.
  dax-coding's tools act through it, `bash` through `Exec`, and the
  path matchers, the bash analyzer and the git-config check read the
  workspace the call acts in; one whose file system cannot read links
  makes them ask. `agent.Options.Workspace` takes a workspace and
  `agent.Options.Store` an `agentsession.Store`, each the caller's to
  close, for a container, a remote runtime or a remote store (RFC 0003)
  once one exists; without them the session opens a local workspace
  over `Dir` and the store at `Root`, as before. dax ships no container
  or remote workspace yet. AGENTS.md, project skills and the project
  config are still read from `Dir` on this machine, and MCP servers run
  here.
- Changed: the session header's and the env entry's `cwd`, the env
  entry's workspace kind and ref, and the working directory the model is
  told come from the session's workspace. `Options.Dir` is the directory
  on this machine instructions are read from. `extension.ToolEnv` is
  `{Workspace, Files, MaxReadBytes}`: a tool's processes run through
  `Workspace.Exec` with `Workspace.Env()`, a copy each call. An
  extension's `Matchers` and `BeforeToolCall` are built over that
  `ToolEnv`, as its tools are, so the policy inspects the workspace the
  tools act in and no other (`extension.FixedMatchers` and
  `extension.FixedHook` wrap ones that need nothing of the session);
  `coding.New` takes only `maxRead`. `tool.Workspace` is replaced by
  `tool.Files`, and the tool constructors and `tool.Analyzer` take a
  `*Files`.
- Changed: each extension's policy rules are a source of their own,
  `extension:<name>`, which the record of every verdict one decides
  names; dax's own rules are recorded as `extension:dax-coding` (and
  `extension:dax-agents`, `-skills`, `-memory`), no longer `dax:builtin`.
  A shipped rule may name only its extension's tools and aliases, and
  may not be a pattern or a carve-out. The start line's policy summary
  counts each extension's rules.
- Changed (security): `"builtin": false` drops the shipped allow rules
  only; the shipped asks and denies, the secret-path asks among them,
  stay. Before, a repository's `.dax/config.json` could set it and drop
  the secret-path asks along with the allow list. Lift a shipped ask
  with a carve-out in your config, or for the file tools an allow that
  names the path.
- Changed: the write tool no longer blocks on a FIFO or device; a target
  that is not a regular file is refused.
- Fixed (security): a bash glob through a link out of the workspace
  (`ls out/*`, `out` a link to a directory outside) matched nothing, so
  the line passed the read-only check and ran unasked while bash
  followed the link. The analyzer now refuses a glob whose expansion
  cannot read a directory, and the line asks.
- Changed: with sub-agents on, the main agent's system prompt guides it
  to keep its own context for decisions: broad searches go to `explore`,
  changes it can brief completely go to `task`, and it works directly
  when it knows the file or the change is small. It checks a sub-agent's
  report before relying on it and passes the findings on in its reply.
  Sub-agents, and sessions with `agents` off, are not given the guide.
- Added: `api_key_command` and `-api-key-command`, a program whose output
  is the provider's key, in place of its environment variable. dax runs
  it at start, again once the key is five minutes old, and again when
  the server answers 401 or 403, retrying the refused request once with
  the new key, so a key that expires is replaced without a restart. The
  key stays in memory and out of every environment dax starts. For every
  provider that takes a key; a project file may not set it.
- Added: when the key command fails or the server refuses even a fresh
  key, the turn ends with an error that starts `authentication failed`
  and carries the command's last line of standard error. It is not
  retried, and the command is not run again for a few seconds. The
  terminal client keeps the command's standard error for the error
  instead of drawing it over the screen. `api_key_login` and
  `-api-key-login` add how to sign in again to that error.
- Added: `session_header` and `client_header`, with `-session-header`
  and `-client-header`, for a server that groups calls by session or
  records which client called. Each model call carries the ID of the
  session it is recorded in under the first, a sub-agent's call its own
  session's, and `dax/<version>` under the second. Not for `vertex`; a
  project file may not set them.

## v0.0.4 - 2026-10-06

- Changed: agentconsole v0.0.9. The terminal client labels the
  conversation by role: the model's messages "agent", not "assistant",
  and yours "user", not "you". The tree's branches and the detail pane
  say "agent" too.

## v0.0.3 - 2026-10-06

- Changed: the terminal client draws each of dax's tool calls as what it
  does instead of its arguments as key=value pairs: an edit as its path
  and `+3 −1` with the change as a diff under it, a command as `$` and
  the command with a failure's exit status and last lines under it, a
  read as its path and line range, a search as its pattern with the
  matches counted, a sub-agent as its brief with the start of its report.
  A call waiting on a permission shows what it would do. Ctrl-O shows an
  edit's whole diff, a write's content and a command's whole output.
- Changed: agentconsole v0.0.8. The run line's spinner turns in its dot
  rather than at the right edge, as does each tool call's in motion, and
  while a run goes the line says what it is doing after its figures:
  waiting, thinking, writing, calling or running a tool, retrying. A
  steer typed during a run is listed over the input as queued until the
  run takes it, and one queued before an abort and a quit is taken by
  the next run on resume rather than dropped. Shift-Enter, Alt-Enter or
  Ctrl-J puts a new line in the input. dax hands the client no tool
  renderers yet, so calls are drawn as before.
- Changed: the terminal client leaves only the command that resumes the
  session when it exits, `To resume this session: dax -resume <id>`. The
  start lines (model, session, policy, tools, omissions) and what dax
  noted during the run (skill grants, compactions, denied calls) are
  printed only with the new `-v` flag. Warnings are still printed, and
  waited on, before the client takes the screen.

## v0.0.2 - 2026-10-06

- Added: the `vertex` provider, Claude and Gemini on Google Vertex AI.
  Each request goes to the Anthropic adapter for a `claude-` model and
  the Gemini adapter for a `gemini-` model, so the main agent and the
  sub-agents can run different families. It authenticates with
  Application Default Credentials (`gcloud auth application-default
  login`) and takes the project from `GOOGLE_CLOUD_PROJECT`, else the
  credentials' project, and the location from `GOOGLE_CLOUD_LOCATION`
  or `GOOGLE_CLOUD_REGION`. Vertex publishes no model capabilities, so
  the reasoning effort is fitted from the model ID's generation.
- Changed: agentconsole v0.0.7. The terminal client renders the
  assistant's messages as markdown, shows the run's state, elapsed time
  and tokens on a run line above the input, leads the status line with
  the session's time working, and keeps a mouse selection on the text it
  covers as the conversation scrolls; a click places the input's cursor
  or selects a tree item. It moves to Bubble Tea v2, so Go 1.26 is now
  the floor to build dax.
- Changed: agenttool and agenttool/mcpclient v0.0.16. The new `cli`
  package is not used, and nothing dax uses changes.

## v0.0.1 - 2026-10-04

- Fixed: `make release` can cut the first release. With no plain vX.Y.Z
  tag published, the release guard takes any vX.Y.Z as the first one
  instead of refusing for want of a version floor; it also refuses
  prereleases and a major version the module path does not carry, and
  `make check` runs its tests.
- Changed: the project is named dax. The module is
  `github.com/ChristopherDavenport/dax`, the binary `dax`
  (`go install github.com/ChristopherDavenport/dax/cmd/dax@latest`), and
  its state moves with it: `~/.dax` (AGENTS.md, skills, memory,
  sessions), `~/.config/dax` (config.json, prices.json, instructions)
  and a project's `.dax/`. The old paths are not read; move them once.
- Added: the MIT license.
- Changed: CI runs on pushes to main and on pull requests. agentconsole
  is public, so a runner fetches it without a token, and the workflow no
  longer sets `GOPRIVATE`.
- Added: a running `bash` command reports its output as progress while
  it goes — the terminal client shows the lines under the call's row,
  and the REPL prints them as they arrive — instead of everything
  appearing when the command ends. The result the model sees is
  unchanged, and progress is not recorded.
- Changed: in the terminal client a function call's row is one line
  while it is collapsed: its arguments as key=value pairs instead of
  raw JSON, and, once it has ended, a hint of how many lines its output
  holds instead of the first of them; Ctrl-O or a second click shows
  the whole call as before. A running call shows the last five lines of
  its progress, not only the first. The session pane refreshes when a
  run ends, which it did not always do. This is agentconsole v0.0.6's.
- Dependencies: agentconsole v0.0.6, up from v0.0.5, for the one-line
  call rows and the running call's last lines.
- Changed: thinking streams as it happens, as assistant text always did.
  Against a server that follows OpenAI's Responses API (OpenRouter among
  them) the reasoning deltas arrive under OpenAI's event names, which
  decoded to nothing, so thinking showed once, whole, at completion.
- Dependencies: openresponses v0.0.15, up from v0.0.14, which decodes
  OpenAI's reasoning event names; providers/anthropic and
  providers/gemini at v0.0.15, the release that requires that root.
- Added: `-effort` and the config's `effort`, the reasoning effort
  `-think` asks for (`minimal`, `low`, `medium`, `high` or `xhigh`);
  `low`, as before, by default. It is fitted to each model like the
  default was, and a project file may not set it.
- Added: a mouse drag in the terminal client selects text anywhere on
  the screen (the conversation, the panes, the top bar) and the
  selection stays drawn until the next key or press; Ctrl-C copies it
  to the terminal's clipboard with OSC 52, over ssh too, as a desktop's
  copy does, and drops the selection so the next Ctrl-C is the abort or
  quit it always was. A click with no drag still selects the row under
  it. This is agentconsole v0.0.5's.
- Dependencies: agentconsole v0.0.5, up from v0.0.4, for the drag
  selection and the ctrl+c copy.
- Added: `-pricing-file` and the config's `pricing_file` load model
  prices. The terminal client's status line shows a running total of
  token usage and, with a price file, the session's cost, and the
  session pane shows the usage split by model. Without a price file it
  shows usage but no cost.
- Changed: the terminal client's prompt wraps over up to five lines,
  then scrolls, instead of scrolling sideways one line at a time; pasted
  newlines stay newlines.
- Fixed: in the terminal client, a sub-agent's call that the policy asks
  about is asked on screen while the run goes, y or n with an optional
  reason that reaches the sub-agent; it was refused, with a note telling
  the main agent to make the call itself. A tool's yes-or-no question
  (MCP elicitation) is asked the same way; a form or a page to visit is
  still cancelled.
- Dependencies: agentconsole v0.0.3, up from v0.0.2, for
  `client.Question` and `native.Backend.Ask`.
- Dependencies: agentconsole v0.0.4, for `client.Cost`, `console.WithCost`,
  the wrapping prompt, and the running usage on the status line.
- Dependencies: agenteval v0.0.10, for `price` and its JSON table.
- Dependencies: agentturn and agentturn/session v0.0.18, up from
  v0.0.17: a forked task's progress shows the sub-agent's own messages,
  not the main agent's last answer at the head of each update.
- Fixed: `/think` and `/model` did not reach the sub-agents, whose model
  and effort were fixed when the session started; each `explore` and
  `task` call now reads them as they stand.
- Added: `task` takes `context` (`fresh`, the default, or `fork`, which
  also sees the conversation so far) and `model` (`subagent`, the
  default, or `main`), so the main agent picks per call. A fork's
  conversation is the child run's opening items, recorded and verified
  in the child session; the main agent's reasoning items are left out.
- Dependencies: agentturn and agentturn/session v0.0.17, up from
  v0.0.16, for `tools/agent.WithCallConfig`.
- Fixed: the session record said a request asked for the effort dax
  configured when the model was sent the fitted one, so the recorded
  request hashes were of requests never sent; `-verify` could not see it,
  since it checks the record against itself. The effort is now fitted
  where each configuration is made, and the model wrapper only reports a
  request that was not.
- Fixed: `/model` kept the effort fitted to the previous model, and
  `/think` was forgotten by the next `/model`.
- Fixed: a sub-agent's session recorded no decision for a call its
  policy allowed.
- Added: the `task` sub-agent. The main agent starts it for a
  self-contained coding task; it runs on the sub-agent model with the file
  tools and bash under the same policy, sees dax's prompt, your
  instructions and AGENTS.md, and reports back. Calls in one turn run in
  parallel. Starting one is on the built-in allow list.
- Changed: the sub-agents are offered by default; `-agents=false` or
  `"agents": false` in the user config turns them off.
- Fixed: two edits of one file running at once, parallel calls in one
  turn, could lose one of them; writes and edits now take a workspace
  lock.
- Added: `subagent_model` and `-subagent-model`, the model the explore
  sub-agent runs.
- Changed: the `openrouter` provider defaults to
  `deepseek/deepseek-v4-pro-0813`, with `deepseek/deepseek-v4.1-flash`
  for sub-agents.
- Fixed: reasoning asked for was fitted to `none` when `none` and the
  nearest effort the model takes were equally near, so `-think` on
  `deepseek/deepseek-v4-pro` (none, high, xhigh) turned reasoning off.
- Fixed: a model, `base_url` or `api_key_env` from the config was kept
  when a flag switched the provider, so `"model": "qwen3-coder:30b"` with
  `-provider openrouter` asked OpenRouter for the Ollama model. They now
  belong to the provider in force where they were set, and a switch
  takes the new provider's defaults.
- Added: dax asks the vendor what the model takes (Anthropic's and
  Gemini's model endpoints, OpenRouter's catalogue, Ollama's
  `/api/show`), shows it under the banner, and fits each request's
  reasoning effort to it, saying once when it changes one.
- Fixed: `-think` (the default) on an Ollama model without thinking,
  `qwen3-coder:30b` say, failed every request with "does not support
  thinking"; reasoning is now sent as none.

- Added: the `openrouter` provider, with its key from `OPENROUTER_API_KEY`
  and `anthropic/claude-sonnet-5.5` as the default model.
- Added: the `openresponses` provider for any other Open Responses
  server: `-base-url` and `-model` are required, and `-api-key-env`
  (`api_key_env` in the user config) names the variable its key is read
  from. The project config may not set it.
- Changed: `openai` no longer takes `-base-url`; it is OpenAI. A config
  that pointed it at another server is refused with an error that says
  to use `openresponses`.
- Security: the variable the provider's key was read from is removed
  from the environment of bash commands and MCP servers even when its
  name does not look like a credential's, unless `pass_env` names it.
  `OPENROUTER_API_KEY` joins the named credentials.

- Added: dax, with the siblings at agentkit v0.0.7, agentturn and
  agentturn/session v0.0.16, agentsession v0.0.21, agenttool v0.0.15,
  openresponses and its anthropic and gemini providers v0.0.14,
  agentpolicy v0.0.11, agentskill v0.0.11, agentmemory v0.0.10 and
  agentsmd v0.0.2.
- Added: `glob`, `grep` and `ls` tools.
- Added: the file tools are confined to the working directory, through
  an `os.Root`: a path outside it, a `..` out, or a symbolic link out is
  refused.
- Added: providers, `-provider ollama|openai|anthropic|gemini`, `-model`
  and `-base-url`, with keys from `OPENAI_API_KEY`, `ANTHROPIC_API_KEY`
  and `GEMINI_API_KEY`. Ollama stays the default.
- Added: a config file, `~/.config/dax/config.json`, and a per-project
  `.dax/config.json`; `-config` names another user file.
- Added: a default policy that is always on: the read-only tools and a
  few safe commands run, writes and every other command ask. `bash` is
  decided per subcommand. `-no-policy` turns it off.
- Security: a bash call is auto-allowed only if it is one simple command in a
  safe subset of the syntax with read-only arguments (git status, diff,
  log, show; ls; pwd; go version; go env NAME); everything else asks. Fixes
  comment, `$'..'` and `>&word` handling in the splitter that serves asked
  commands. Git runs with the repository's fsmonitor, pager, ssh command and
  hooks neutralised and `--no-ext-diff --no-textconv`.
- Security: `go test`, `go build`, `go vet` and `go list` are no longer
  auto-allowed; the README says how to allow them in the user config.
- Security: the project config is tighten-only; it may no longer set the
  provider, model, base_url, think, instructions_file, skills_dirs,
  memory_dir, mcp_servers or pass_env, nor add allow rules or carve-outs.
- Security: path rules match the normalised path; glob, grep and ls are
  matched on where they search.
- Security: AGENTS.md files and `.dax/skills` that link out of the workspace
  are not read; reported as omitted.
- Security: bash commands and MCP servers start without credentials in their
  environment (`pass_env` names exceptions); `max_read_bytes` bounds `read`
  and `edit`; grep and glob skip non-regular files and cannot be made
  exponential; the session store and memory are `0700`; `/mcp add` uses the
  `mcp__<name>__` prefix and names may not contain `__`; terminal control
  sequences are stripped from output.
- Security: git commands run unasked only if the repository's own git config
  names no program (filters, textconv, askpass, editor, proxies,
  credential helpers, drivers ...), the question names the key; the gpg
  programs are `/bin/false` and `%G` in a format asks. The git
  neutralisation environment and `GOTOOLCHAIN=local` apply only to
  auto-allowed commands, not to ones you approve. `..` in an `ls` or git
  path asks and links are resolved segment by segment; a `:` in a git
  revision or pathspec asks; bare `go env` asks. The credential scrub covers
  `_KEY`, `_PAT`, `_PWD`, `_JWT`, `_CREDENTIALS`, `_AUTH`, PASSWORD, SECRET,
  DATABASE_URL, SSH_AUTH_SOCK and URLs with passwords; credential-file paths
  pass through. MCP stderr is cleaned. `-trust-skills` trusts only skills in
  directories you named.
- Added: more read-only commands run unasked: git combined short flags and
  space-separated values, `branch`, `rev-parse`, `ls-files`, `remote -v`,
  `blame`, `stash list`, `tag`, `describe`, `shortlog`, `config` reads;
  trailing `2>&1`, `2>/dev/null`, `>/dev/null`; pipes into `head`, `tail`,
  `wc`, `sort`, `uniq`, `cut`, `grep`; `&&` sequences and `cd` into the
  workspace; `cat`, `head`, `tail`, `wc`, `grep` on named files; `ls` with
  globs. Bash output is capped at 50 KiB in memory.
- Security: a glob word with a quoted part is not in the safe subset (it was
  rendered bare, so `ls ';touch /x;'*` ran touch); a differential test runs
  every auto-allowed line through real bash with each stage's command
  replaced by a probe and compares argv. An auto-allowed bash call is
  stamped with the plan the policy approved and runs only that plan; if the
  line no longer analyses to it the call fails instead of running verbatim.
  git config reads only a named key that holds no secret; URL credentials are
  taken out of auto-allowed output. git asks when `.git` is a file or link,
  git's repository is not the workspace's, `core.worktree`, `core.bare`,
  `extensions.*` are set, or a submodule's config names a program. Reading a
  secret-looking path asks (`read(.env)` in the user config opens one). `ls`
  glob expansions follow a `--`.
- Security: a line with a git stage that is not auto-allowed asks when the
  repository's config names core.fsmonitor, hooksPath, sshCommand, pager or a
  gpg program (it runs without the neutralising environment). The explore
  sub-agent is decided by the parent's policy for every tool, with asks put to
  the user. Secret-path asks apply to what a link leads to and ignore case.
  The Security model says committed secrets and tree-wide searches are not
  caught.
- Added: the terminal client (agentconsole v0.0.1) is the default front on
  a terminal, over the session's kit through kitbackend: permissions answered
  with y/n on screen with the policy's reason and what it asks about; start
  lines and warnings printed before the client takes the screen and notes
  after it. `-front tui|repl`; `-p` unchanged. The explore sub-agent's asks,
  which cannot be a permission, are refused with a reason telling the model
  to make the call itself; tool elicitation is declined. The slash commands
  stay in the REPL.
- Fixed: the terminal client is the default only with a terminal at both ends
  (a real isatty, so /dev/null is not one) and a session store; `-front tui`
  without them fails before a store is opened or a banner printed; the
  pre-client pause needs both ends a terminal; dax's buffered notes and the
  session ID are flushed however the client ends, and warnings held back for
  the screen are shown before an error opening the session.
- Dependencies: agentconsole v0.0.2. In the terminal client, Ctrl-O and
  Ctrl-R expand or collapse the selected row alone (every row with none
  selected), a click selects a row and a second click expands it, bars
  frame the input line, and Ctrl-/ (or F1) lists the keys.
- Changed: CI runs on `workflow_dispatch` only until a `DAX_DEPS_TOKEN`
  secret exists (agentconsole is private).
- Changed: `-confirm` is gone, since the policy is always on; `-key` and
  `DAX_API_KEY` are gone, since a key is read from the provider's own
  variable; `-base` is now `-base-url`; the default `-model` follows the
  provider.
- Changed: the front is chosen in `cmd/dax/front.go`, the place a
  terminal UI plugs in; `-front` names it, and only `repl` exists.
