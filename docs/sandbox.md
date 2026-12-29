# Running dax's tools in a sandbox

dax can run its tools in a container, a pod or another host while the
session stays on your machine: start `dax execute` there, and start dax
here with `--executor` set to the command that starts it, or to the URL
where `dax execute --listen` serves. Or keep the tools here and serve
only the directory they act in: `dax workspace` there, `--workspace`
here (see [A served workspace](#a-served-workspace-dax-workspace)),
or for a host you cannot reach, `dax workspace --connect` there dialling
the hub `workspace.hub` hosts here (see [A workspace that dials
in](#a-workspace-that-dials-in)).
These are recipes for daily use; what `dax execute` serves and how is in the
README's [The tools in a sandbox](../README.md#the-tools-in-a-sandbox-dax-execute).

## A box: `dax --box`

For a container, dax does the recipes below itself:

```sh
cd ~/src/app
dax --box
```

A box is a **place**: a container that agentworkspace's place maker
makes on this machine's docker, from the box host config, for the
project you start dax in. dax runs workspace-mcp's box server in its
own process, makes the place at the session's start and ends it at the
session's end. The place runs this dax, mounted read-only, as `dax
workspace-mcp serve`, and the session's tools act through it. The pipe
is the credential: there is no port, and no token.

The place's lifecycle tools are dax's own and hidden from the model,
which has the box's `fetch` beside its workspace tools. A directory
that is `/`, your home or above it is refused, since its mount would
hand the tools every key and config there, and so is a path with a
colon.

### How the project is given to the box

`box.mode` says:

- `clone`, the default: the box works on clones of the repository, and
  its work comes back as branches when the place is returned. Your
  files and your `.git` are not the box's to write.
- `rw`: the box works on the project's own files. The place holds the
  repository's `.git` config and hooks, and the hook files in `.husky`,
  out of the box's reach, but not what a hook runs: your project's
  scripts, its `node_modules/.bin` (which husky puts first on the
  `PATH`, so even for `sh`), and other hook managers' files, such as
  `lefthook.yml` and `.pre-commit-config.yaml`. A program in the box can
  change those, and your next git command may run them on your machine.
  `clone` does not have this. Read what a box changed before you run
  git, or run it with hooks off (`HUSKY=0` for husky's). In the box, a
  checkout or merge that changes a file in `.husky` fails as read-only.

### What dax looks up on your machine

In `rw` a program in the box can write `bin/docker` in the project, and
your `PATH` may hold that folder (direnv's `PATH_add`, a virtual
environment). So a session with a box, and `dax box status` and `down`
before they run docker or git, take out of dax's own environment what
would have your machine run something of the project's:

- from `PATH`, the relative and empty entries, and those whose way goes
  into the project at any step, so a link to a link in the project goes
  even when that leads out again. The project is known by any name it
  has: through a link, in another case on a disk that does not tell them
  apart, through a bind mount of it. The entries kept stay as you wrote
  them, one that is not there among them;
- `DOCKER_CONFIG`, when its way goes into the project (docker runs
  plugins from it). docker then uses `~/.docker`;
- from each `LD_*_PATH` and `DYLD_*_PATH` variable but `LD_RUN_PATH`,
  the entries `PATH` would lose: `LD_LIBRARY_PATH=/opt/lib:` becomes
  `/opt/lib`, its empty last entry being the working directory. One with
  nothing left is unset;
- each other `LD_*` and `DYLD_*` variable that names the project or a
  relative path with a slash (`LD_PRELOAD=./x.so`). `LD_RUN_PATH`, a
  linker's, and `LD_DEBUG_OUTPUT` load nothing, and are unset only when
  they name the project.

Everything dax starts after that has this environment: the key command,
`claude`, docker and what docker starts by name (credential helpers, a
context's `ssh`), git, your hooks and your host MCP servers. No other
variable changes. One line at start says what was left out, when
something was. It holds in either `box.mode`, since a persistent place
found running keeps the mode it was made in. A session without a box,
and `--workspace ssh://`, change nothing. The project is the directory
dax started in, and for `dax box down` the place's too; `/` and a
directory that holds your home are no project, as no box is made over
them. If nothing is left of `PATH`, it is `/usr/bin:/bin`.

A hook or an MCP server that found a program of the project's by name
no longer does: name it by its path, knowing that a program in an `rw`
box can change it. A PreToolUse hook whose program is not found refuses
the call.

This leaves open:

- a program your hooks, MCP servers or `api_key_command` name by a path
  into the project, and the project's code they run;
- a link in a `PATH` folder that is kept which points into the project;
- a `PATH` folder in another project that a box has written;
- a bind mount of a folder inside the project, which is not known for
  the project's;
- a later session without a box, or your own shell, which finds what
  the box left there;
- variables of a language that name the project (`PYTHONPATH`,
  `NODE_OPTIONS`, `PERL5LIB`, `RUBYLIB`, `BASH_ENV`): a Python, Node,
  Perl, Ruby or shell program dax starts (the key command, a hook, an
  MCP server) loads the project's code. They are left alone, since hooks
  and servers may need them;
- a version manager's shims (asdf, mise, pyenv), which read the
  project's `.tool-versions` or the like from the working directory;
- `dax attach`, whose `$EDITOR` and clipboard programs are looked up in
  its own shell's `PATH`;
- `DOCKER_HOST` and `DOCKER_CERT_PATH` naming the project, and plugin
  folders named in your own docker config.

### How long the place lasts

`box.lifetime` says: `session` (the default) makes the place at the
session's start and returns it at its end; `persistent` keeps one
place per project running across sessions. `/return` carries a place's
work back and ends it, `/abandon` ends it without landing the work;
both work from `dax attach` too and end the served session. A place
whose session died is returned or abandoned by the next session's
sweep, or with `dax box down`.

A place with `lifetime` `session` is one session's. Two `clone`
sessions over one project have two places, each with its own home,
`/tmp`, processes and clones. An `rw` place and a persistent place take
their tree alone: a second `rw` session over one tree, a second session
on a persistent place, and any other box session over the tree of
either, are refused.

Up to v0.0.81 a box with MCP units was one container per project,
shared by all its sessions until `dax box down`. Now each session makes
its own place: what was in the box's home and `/tmp`, and its
background processes, does not carry over. `box.lifetime` `persistent`
keeps one place across sessions.

### What the session says, and what the box host config decides

What a box is made of, its image, runtime, limits, internet and
secrets, is the box host config's, `~/.config/dax/box-host.json`. The
session names one of its profiles, which of the profile's MCP units it
wants, and may only narrow the rest. Your config's `box`:

```json
{
  "box": {
    "profile": "go",
    "tighten": { "memory": "2g", "internet": "allow", "allow": ["proxy.golang.org"] }
  }
}
```

| `box.` | |
|---|---|
| `host` | `local`, the default and the one value |
| `profile` | one of the box host config's profiles; empty is its default |
| `tighten` | `memory`, `cpus`, `pids`, `internet` (`off` < `allow` < `on`), `allow` (hosts within the profile's): each only narrows; a widening is refused, saying why |
| `mcp` | which of the profile's MCP units this session gets; empty is all of them, and one the profile does not have is refused (see [Units](#units)) |
| `host_config` | the box host config to read in place of `~/.config/dax/box-host.json` (an absolute path) |
| `mode` | `clone` (the default) or `rw` (see above) |
| `lifetime` | `session` (the default) or `persistent` (see above) |

| Flag | |
|---|---|
| `--box`, `--box=false` | run in a box, or here despite the config's `box` |
| `--box-host local` | in place of `box.host` |
| `--box-profile NAME` | in place of `box.profile` |
| `--box-internet off\|allow\|on` | narrow the profile's internet for this run |

Only your config can name a box; a project's `.dax/config.json` may
not, and `box` is refused beside an `executor` that names a command or
a URL.

### The box host config

With no file there is one unit, `workspace` (`golang:1.26-bookworm`
under `runsc`, 4g, 2 CPUs, 512 processes, no internet), and one
profile, `default`, of that unit alone. A file says more:

```json
{
  "runtime": "runsc",
  "limits": { "memory": "8g", "cpus": 4, "pids": 1024 },
  "images": ["golang:*", "node:*", "python:*", "registry.example.com/mcp/*"],
  "default_profile": "go",
  "units": {
    "workspace": { "image": "golang:1.26-bookworm" },
    "go-net":    { "image": "golang:1.26-bookworm", "allow": ["proxy.golang.org", "sum.golang.org"],
                   "exfiltration": "accepted" },
    "fetch":     { "build": { "base": "python:3.12-slim-bookworm",
                              "run": ["pip install --no-cache-dir mcp-server-fetch==2026.8.18"] },
                   "command": ["mcp-server-fetch", "--ignore-robots-txt"],
                   "allow": ["docs.example.com"] },
    "github":    { "image": "registry.example.com/mcp/github:1.0",
                   "command": ["github-mcp", "stdio"],
                   "description": "GitHub, as this machine's account",
                   "allow": ["api.github.com"],
                   "secrets": { "GITHUB_TOKEN": "env:GITHUB_TOKEN" } }
  },
  "profiles": {
    "go":      { "workspace": "go-net", "mcp": ["fetch", "github"] },
    "offline": { "workspace": "workspace" }
  }
}
```

| | |
|---|---|
| `runtime` | the runtime a unit that names none runs under: any runtime docker has registered (see [Runtimes](#runtimes)) |
| `limits` | ceilings no unit and no tightening goes past |
| `images` | glob patterns every image, and every build's base, must match; none means any |
| `default_profile` | the profile a session that names none gets; needed when there are several and none is `default` |
| `units` | the tool groups, each an envelope (see [Units](#units)) |
| `profiles` | what a session asks for: `workspace`, the one unit dax's own tools run in, `mcp`, the MCP units beside it, and `checks` |
| `language_servers`, `language_servers_max` | the ecosystems whose language servers the place's own program may run inside the container, or `all`, and how many at once; in a profile the profile's list replaces the host's (`[]` turns them off). The config is the consent for what runs there, and the image needs the server (gopls for Go); see the README's "Language servers" |
| `ecosystem_checks` | `"all"` (the default), `"off"` or a list of ecosystems: the checks the box derives from the place's own projects with no config (`go-test` and `go-vet` for a Go module, the person's tests laid back from the commit the session started at). At the top and in a profile, the profile's replacing the host's; a check in `checks` of the same name replaces a derived one; see the README's "Checks" |
| `fetch_allow` | hosts, by ecosystem, that the model's `fetch` may reach beside those the ecosystem ships with, such as `{"go": ["storage.example.com"]}`; none by default. An entry opens ports 80 and 443 of that one host to what a fetch runs, in every profile, so allow only a host you know. The file must then be your own, as one with secrets |
| `peers_max` | how many made workspaces are open at once (`workspace_create`, see the README's "Workspaces"), and how many copies the box server holds at once; at the top and in a profile, the profile's replacing the host's; 0 is the default, 8, at most 16. Beside it, the places of every box session on the machine, check runs and the stopped copies nobody brought are at most 64 together |
| `groups` | `true` lets made workspaces join a group, a network they share and on which they reach each other by name and nothing else (`workspace_create`'s `group`, see the README's "Workspaces"); `false`, the default, refuses it. At the top only, and only in a file no one else can write (below). It needs the runtime `runc`: under `runsc` or `kata` docker's name lookup does not answer in the container |
| `checks`, `check_kept_runs`, `check_clip_bytes` | the named checks every profile has, which a profile's own of the same name replace, and their bounds; see the README's "Checks in a box" |
| `checkouts` | withdrawn and refused: dax ran git in a directory a box writes; remove it |

A field it does not know, a value docker would misread, a unit past the
limits or outside the images, an internet that says two things, and a
unit that breaks one of the [three rules](#the-three-rules) are refused
when the session starts, before anything is made.

A box can write its project, so a config that lies there, or is reached
by a link there, makes no box, whatever it declares. A config with a
secret, of any source, says what your machine reads and where it is
sent, one with `"groups": true` opens one place to another, and one with
`fetch_allow` opens a host to what a fetch runs, so each is refused unless it is a regular file that you or root own and that no
group or other can write (`chmod go-w`). It may be named by a link, as
stow and home-manager make: the file at the end is what is checked, and
each link on the way must be yours or root's. `dax box ls`, `status`
and `down` read no box host config.

### Units

Every tool group is a unit: the workspace, where dax's own tools act on
the project, and each MCP server that runs for a session. A unit is an
envelope of what it can reach and what secrets it holds. The policy is
the session's, as for any tool: a unit's tools ask, as
`mcp__<unit>__<tool>`, until a rule says otherwise.

| `units.NAME.` | |
|---|---|
| `kind` | `workspace` or `mcp`; `mcp` when `command` is set, `workspace` otherwise |
| `image`, `build` | the image, or `{"base": IMAGE, "run": [LINE, …]}`: built once (`FROM base` and a `RUN` per line) as `dax-unit/<unit>:<12 hex digits of the declaration's hash>`, and built again only when the declaration changes |
| `runtime`, `memory`, `cpus`, `pids` | as the workspace's, within `limits`; an MCP unit's default is 1g, 1 CPU, 256 processes |
| `files` | `"none"`, the default of an MCP unit. A unit mounts nothing, so an MCP unit that names `project` or `state` is refused at start, and so is a workspace unit with `state` or a read-only project. The workspace is the place's, and has the project as `box.mode` says |
| `internet`, `allow` | the unit's own, through a sidecar of its own |
| `secrets` | MCP units only: `{"NAME": "env:VAR" \| "command:LINE" \| "file:/abs/path"}`, resolved on this machine when the unit starts |
| `command` | MCP units only: the server's argv in its container. A workspace unit with one is refused |
| `exfiltration` | `"accepted"`: see rule 2 |
| `description` | MCP units only: what the server is for, which the session lists with the unit's name (`/mcp`); one line of at most 1024 bytes, no control characters |

#### Units beside a place

The profile's MCP units run beside the place, each process in a
container of its own that ends with it, made from the unit's `image` or
`build`, `command`, `description`, `runtime`, limits and `internet`.
The config's `limits` and `images` hold for them. A unit reaches the
hosts its `allow` names (`on` is every host) through a sidecar of its
own, which runs in the workspace's image; `off` is no network. It
mounts nothing. A unit with a secret needs hosts, and not `on`, as rule
1 says, and may not be given a variable docker itself reads (`PATH`,
`HOME`, `DOCKER_*`, `SSH_*` and the like). A runtime other than runsc,
kata or runc is run as it is named and stated as runc.

The units are listed with the box (`/mcp`), and each starts at its
first use, in `/tmp` with `HOME=/home/unit` (the image's `WORKDIR` is
not used, so a relative path in its `command` must be made absolute).
Its image is made ready when the session opens. A unit that does not
start says why.

`dax box ls` and `dax box down` do not show the units beside a place: a
dax that dies leaves their containers, which the next session with a
box removes in the background (only those no live dax holds), saying
what failed to be removed.

#### The three rules

1. **A secret needs an allowlist.** A unit with `secrets` has
   `internet` `allow` or `off`, never `on`: a token reaches only the
   hosts it is for, and a server that misbehaves cannot send it
   anywhere else. A unit with a secret and no host is refused, since it
   could use the secret for nothing.
2. **Files and connectivity together are declared.** A unit with the
   project and any internet is the one way the project's contents can
   leave without the session seeing them, so it needs `"exfiltration":
   "accepted"`. The workspace is held to it too: a workspace unit with
   an allowlist needs it, and its default internet, `off`, keeps it on
   the safe side.
3. **A secret is a reference.** Its name is a variable's name, its
   value `env:VAR`, `command:LINE` or an absolute `file:` path; a value
   written in the config is refused.

The model carries data between units: a unit cannot read the project,
so for the model to send it code the code is in a call's arguments,
where the policy and the record see it.

#### Secrets

A unit's secrets are read when it starts, and again at each restart, on
this machine: `env:` reads your session's environment less its
credentials, but those `pass_env` or `executor.pass_env` names, and
never the model's key or another credential dax holds for itself (a
configured agent's or a server's token); `file:` reads the file; `command:` runs
the line with `/bin/sh` in your home directory (`/` when there is
none), with that same environment, for at most a minute, its `PATH`
without relative and empty entries and those whose way goes into the
project ([as dax's own](#what-dax-looks-up-on-your-machine)), where a
box can write a program, and without the `LD_*` and
`DYLD_*` variables and any other that names the project. A value is
given to the one `docker create` that takes it, through docker's
environment, and is in no argument, log, error or record; docker keeps
it in the container's configuration while the unit runs, which `docker
inspect` shows to whoever can run docker here. A unit's credential is
yours, the same for every session. The workspace's bash never sees a
unit's secret: they are in different containers. Nor does it see your
own: a server your config gives `secret_env` runs on your machine
(`"in": "host"`), never in the box.

#### A server that returns its secret

A server can hand its own secret back as output: a tool that prints its
environment, an error that quotes the token it was refused with. The
session would then hold it as conversation, send it to the model's
provider, and record it. So what a unit's server writes, standard
output and error, is redacted before any of it is passed on: each value
of a variable its `secrets` name becomes `[REDACTED NAME]`. A value is
matched as written and as JSON encoders write it inside a string, and
so is each line of 8 bytes or more of a value that has several, such as
a key file. A shorter line is not found, and a value with no line that
long, the white space around it not counted, is refused: replacing it
would break the server's own messages. Going line by line has a cost: a
line of a value that the server also writes for its own reasons, such as
`"type": "service_account",` of a JSON key, is replaced there too. And a
line is matched as the value has it, so what a server decodes out of one,
such as the key inside that JSON, is not found.

It is a backstop, not a guarantee. A value the server encodes another
way (base64, reversed, hashed), splits across two messages or two
calls, or transforms is not found, and a server that means to leak its
secret can. What holds then is the unit's envelope: a secret only
reaches the hosts its `allow` names (rule 1). agentredact's pass over a
recorded store is the other half: it finds secrets nobody declared
(patterns, home paths, identities) in a session being published, and
cannot know a unit's values.

### What the place is made with

The place runs under the profile's runtime (see
[Runtimes](#runtimes)): a runtime docker does not know fails the
session, and dax never falls back to another. It runs as your user,
with no capabilities and no way to gain any, a read-only root file
system, memory for `/tmp` and its home, the profile's memory, CPU and
process limits narrowed by the session's `tighten`, and, under a
sandbox, a process limit its kernel enforces for the box's user. Its
image needs sh and git, the bash the tools run, and a glibc at least as
new as the one this dax was built against (a dax built by `go install`
links glibc; an image without it, alpine, needs a dax built with
`CGO_ENABLED=0`).

```sh
dax box ls              # every place on this machine
dax box status          # this directory's places, and the work in those no session holds
dax box down --return   # carry this directory's persistent place's work back and end it
dax box down --abandon  # end it without landing its work
dax box down --abandon ID
```

These read no config. `down` asks which of `return` and `abandon` on a
terminal when neither flag is given. A held place, one a running
session uses, is left to that session's `/return` and `/abandon`. A
place whose record cannot be read is not ended: `down` says where its
directory is, with work that may not be returned yet, for you to remove
by hand.
`dax box up` is gone: run `dax --box`. So are the box host's `serve`,
`pull` and `proxy`; each says what to do instead.

### A persistent place made by another dax

A persistent place keeps the dax that made it mounted, at
`/usr/local/bin/workspace-offer`. One of another version goes on working.
When this dax cannot serve it, the error says how to copy that dax out of
the running container and return or abandon the place with it. It copies
with `docker exec <container> cat`: `docker cp` would give the file now at
the mounted path on this machine, which an upgrade has replaced.

That older dax reads your `~/.config/dax/box-host.json`, the project's
`.dax/config.json` and the session store strictly, and may refuse what a
newer dax wrote:

- If it refuses the session store, run it with `--sessions "" --front
  repl`, where `/return` and `/abandon` work.
- If it refuses a config file, take out the member it names while you run
  it, and put it back afterwards.
- If the container was restarted since the upgrade, it now mounts the
  newer dax. Install the version that made the place apart (`GOBIN=<dir>
  go install github.com/ChristopherDavenport/dax/cmd/dax@<version>`) and
  use that binary.

### What an older dax's box host left

Up to v0.0.81, `dax --box` also ran a box through a "box host". That is
gone, and dax removes nothing it left. These list its containers:

```sh
docker ps -a --filter label=dax.box
docker ps -a --filter label=dax.box.proxy
docker ps -a --filter label=dax.box.of
```

The project's files are not in these containers: the box host mounted
them from this machine. An older dax may still use them, so remove them
(`docker rm -f <name>`) once none does. Read the names first: a
container of your own, made from an image you committed out of an old
box, carries its labels and is listed too, and so is a place dax makes
now over such an image (its name starts with `agentworkspace-`).

Its networks and files are left too. After removing the containers,
`docker network prune --filter label=dax.box=1` removes its networks,
and `~/.cache/dax/box` and `~/.cache/dax/box-state` (a unit's state
directory, if you want to keep what it built, first) can be deleted.

A box host over ssh is gone as well. `box.host` and `--box-host` take
`local` alone, and `box.project`, `box.remote_dax` and `box.ssh` are
refused. To work in a directory on another machine, use `--workspace
ssh://user@host/path` (the README's [A directory over
ssh](../README.md#a-directory-over-ssh---workspace-ssh)). For a box
there, log in and run `dax --box` on that machine. Delete any forced
command for the old box host from that machine's
`~/.ssh/authorized_keys` (`command="… dax box serve …"`). The sessions
recorded on such a box are still opened by ID, and `dax sessions list
--all` lists them.

Box host checkouts were withdrawn before that: dax ran git in a
directory a box writes, so a box could plant git config
(`core.fsmonitor`, filters, hooks) that the git outside then ran. If you
used one, delete it and clone it again, and check `.git/config` and the
hooks of any project a box has used.

### The box's internet

A box has no internet unless its profile gives it some.

| a profile's `internet` | |
|---|---|
| `off` (the default) | no network at all |
| `allow` | only the hosts its `allow` names: `proxy.golang.org`, or `*.githubusercontent.com` for every name below it (not the domain itself) |
| `on` | any host |

An `allow` list alone means `allow`; `internet: "allow"` with no hosts,
or `on` or `off` beside a list, is refused. A session narrows it with
`tighten` or `--box-internet`: `off` under any profile, `allow` with
hosts the profile's list covers (any hosts under `on`), `on` only under
`on`. Hosts are names, never addresses, ports or URLs.

A place with internet sits on an internal network of its own with no
route out, whose bridge has no address on this machine (Docker's
`gateway_mode_ipv4=isolated`, which needs Docker 28 or newer), beside
its egress sidecar: `dax workspace-mcp box egress`, this dax mounted
read-only, the only way out. It serves HTTPS through `CONNECT` and plain
HTTP to the hosts the place is given, on ports 80 and 443, and in every
mode refuses a destination that resolves to this machine, a private
network, a link-local address (a cloud's metadata service) or shared
address space.

So from a box the internet is HTTP and HTTPS through that proxy, even
`on`: no DNS (a name resolves only in the proxy), no ssh, no other TCP,
no UDP. git over https, `go get` through the module proxy, curl, pip and
npm read the proxy variables; a program that ignores them has no way out
at all. Push from your machine, not from the box. A persistent place
keeps the network it was made with.

## Runtimes

A box runs under whichever runtime its profile names, any docker has
registered; nothing in dax behaves differently by runtime. What
differs is what has been verified.

### gVisor (`runsc`)

The default, and the one verified: the box's processes talk to
gVisor's kernel, not the machine's. Install Docker Engine and runsc
from their apt repositories
([docker](https://docs.docker.com/engine/install/ubuntu/),
[gVisor](https://gvisor.dev/docs/user_guide/install/)), then register
it with docker:

```sh
sudo runsc install
sudo systemctl restart docker
docker run --rm --runtime=runsc busybox dmesg   # "Starting gVisor..."
```

On some kernels the default platform, systrap, cannot start a
sandbox. Under WSL2 (kernel 6.6) every container fails with

```
docker: Error response from daemon: OCI runtime start failed: starting container: starting root container: urpc method "containerManager.StartRoot" failed: EOF
```

and runsc's boot log says `panic: failed to create a syscall thread`.
Find out which platforms work with runsc alone, as yourself:

```sh
runsc --rootless --network=none --platform=kvm --debug --debug-log=/tmp/runsc/ do true
```

On WSL2 `kvm` (when `/dev/kvm` is there) and `ptrace` both work. Point
docker's `runsc` at the faster one, and keep the other as a runtime of
its own:

```sh
sudo runsc install --runtime=runsc -- --platform=kvm
sudo runsc install --runtime=runsc-ptrace -- --platform=ptrace
sudo systemctl restart docker
```

A profile with `"runtime": "runsc-ptrace"` then names the second.

### Kata Containers (`io.containerd.kata.v2`)

A VM per container, with a kernel of its own. Verified with Kata 4.2.0
(the static bundle: runtime-rs, QEMU, virtiofsd) under WSL2, kernel
6.6, where it runs nested on `/dev/kvm`. Install the bundle and
register the shim with docker:

```sh
sudo tar --zstd -xf kata-static-4.2.0-amd64.tar.zst -C /
sudo ln -sf /opt/kata/runtime-rs/bin/containerd-shim-kata-v2 /usr/local/bin/
# /etc/docker/daemon.json, beside runsc's entries:
#   "runtimes": { "kata": { "runtimeType": "io.containerd.kata.v2" } }
sudo systemctl restart docker
docker run --rm --runtime kata busybox uname -r   # the guest's kernel, not this machine's
```

The 4.x static bundle carries only the Rust runtime; its shim finds
`/opt/kata/share/defaults/kata-containers/runtime-rs/configuration.toml`
(QEMU, virtio-fs) without more setup. A profile names it `kata`, as
registered, or `io.containerd.kata.v2`, which docker also takes.

What a box under Kata does, as checked here:

- The hardening holds as under gVisor: the box's user, no
  capabilities, a read-only root, the project writable, and the dax
  binary's single-file mount, read-only. A box starts in about two
  seconds.
- Docker's name server does not answer inside a Kata box on a
  user-defined network, as under gVisor (it answers on `127.0.0.11` in
  the container's namespace, and the guest has a loopback of its own),
  so the sidecar stays under `runc` for Kata too. The box's internal
  network holds: no route out, the sidecar reached at its address, and
  the three internet modes as under gVisor.
- Two containers sharing the project see each other's writes at once,
  and the host's: a new file, a new directory, an append, a file
  rewritten under an open descriptor. A read-only mount refuses writes.
  virtio-fs's `cache = "auto"` (the default) is enough.
- `--memory 4g` gives the guest about 3.9 GiB; QEMU itself takes about
  360 MiB of this machine's memory on top while idle. `--cpus 2` shows
  as three processors, Kata's own vCPU and two.
- The process limit is the box's user's (`--ulimit nproc`), as under
  gVisor; see [What a box does not do](#what-a-box-does-not-do).

### Fewer questions in a box

In a box made in mode `clone`, the tools that act in the box run without
asking: `read`, `write`, `edit`, `glob`, `grep`, `ls`, `bash` and
`background`; `check`, `check_status` and `check_output`, a derived
check's run included; `services`, `service_logs` and `service_restart`;
the [language tools](../README.md#language-servers), a server's start
included; and `fetch`. So do your sub-agents' calls of them.
There is nothing to set, and it holds under every runtime, `runc` too,
with any internet the box has. What a call writes stays in the box until
it is returned, and comes back to you as git branches.

That is every question of dax's own about these tools, the one before
reading a path that looks like a secret (`.env`, a key) included: what
is in the box is what a command there can read anyway.

What still holds:

- **Deny rules**, yours, the project's and dax's own.
- **A `fallback` of `deny`**, yours or a project's: the box then changes
  nothing, so only what a rule allows runs.
- **Your ask rules and the project's.** An ask rule brings the question
  back for what it matches and no more: `"ask": ["Read(ci:.env)"]` asks
  before `read`, `cat` or `sh -c 'cat .env'` opens it, while a script, or
  another program such as `sed`, still prints the file. To be asked before every command,
  write `"ask": ["bash"]`, with `background`, `write` and `edit` beside
  it for the rest of what changes files.
- **`plan` mode**, which refuses what it refuses anywhere. Under
  `dontAsk` the box's tools run.
- **Everything that is not the box's**: memory, MCP servers (the box's
  units among them), `agent_close` with `drop_work`, and the rest of the
  session's tools. To run a unit's tools unasked, allow them by name:
  `"allow": ["mcp__<unit>__*"]`.
- **A2A callers** of `dax serve --a2a`: a caller's call of one of these
  tools is decided as it is without a box, in every mode, so it asks an
  attached view and is refused with none.

An agent given only the tools that look (`read`, `glob`, `grep`, `ls`,
`bash`) is not held to reading in a clone box: only the policy held its
`bash` to looking, so it can write there.

In an `rw` box nothing changes: the box writes your own files, so every
rule and question is as on your machine. The mode is what the place was
made in, which for a persistent place found running may not be what
`box.mode` says now; a mode dax cannot read is not taken for `clone`.
dax takes a box's word only from the box place it serves itself: an
executor, a workspace or a directory over ssh that says it is a box is
asked about as any other.

The box's tools show in `/permissions` as allow rules of source
`dax:box`. What runs in the box is otherwise the box's business, not the
policy's: a command can rewrite anything in the clone, CI config and
environment files included, and none of that runs on your machine until
you take the branches and run it. Read what comes back before you do, or
use mode `rw`, or ask rules, for a project you want to be asked about.

A clone box holds more of yours than the files you committed, and its
tools now read all of it without asking:

- your gitignored files, but for those whose names look like a secret's
  (below): each file up to 1 MiB, 64 MiB in all, and ignored directories
  whole (up to 64 of them), as overlays;
- your uncommitted changes and untracked files;
- where the box's directory is not itself a repository, everything else
  in it, as an overlay;
- each repository's whole object store, read-only at
  `/checkout/objects/N`: every branch's and tag's history, and stashes
  and dropped commits while git keeps them;
- your dependency caches for the project's languages, whole (Go's module
  cache, npm's and Cargo's among them), so the source of private
  dependencies, your other projects' too;
- a repository that cannot be cloned, bound read-only with its `.git`,
  a token in its remote URL included.

A gitignored file or directory whose name looks like a secret's stays
out, and the start of the session names each: `.env*`, `.npmrc`,
`.netrc`, `.pgpass`, `.git-credentials`, `id_*`, `credentials*`,
`*.pem`, `*.key`, `*.p12`, `*.pfx`, `*secret*`, `.kube/config`,
`.docker/config.json`, `.aws` and `.ssh`, in any case. It is a guard by
name and covers only that. Still in the box are such a file inside a
directory that is ignored itself (`node_modules/p/.env`), one that is
not ignored, one outside every repository, one in a repository that
cannot be cloned, one ever committed, and what a persistent box made by
an earlier dax holds. A made workspace (the README's "Workspaces") leaves
the same out, and the answer that makes it names them. A program that
needs its `.env` does not find it there: give it what it needs another
way, or use mode `rw`, which mounts the project as it is.

Not there: the model's key and the rest of dax's environment (unless a
file above holds them), the units' secrets, and your git credentials
(the remote URLs of a cloned repository are stripped of them). Where the
box has internet, or `fetch` is offered, a command can send any of the
above out and nobody is asked: use an offline profile and deny `fetch`
(`"deny": ["fetch"]`, since an offline box is offered it too), or keep
the secret out of the project directory.

`box.confine`, which did some of this on request, is gone and refused:
remove it from your config. The `--box-confine` flag is gone with it.

### What a box does not do

It limits what an approved call can reach; how often you are asked
changes only in a `clone` box (see [Fewer questions in a
box](#fewer-questions-in-a-box)). Its
internet is what [The box's internet](#the-boxs-internet) gives it, and
`on` is any host on the internet. Its process limit is per user: under
gVisor and Kata, `--pids-limit` does not hold (both started 1000
processes under a limit of 100 here), and `--ulimit nproc` does (95 and
97); a box's processes, all the box's user's, count against it
together. And anything mounted is reachable: in `rw`
mode, your project's files, read-write.

## What runs where

In the sandbox: dax-coding's tools (`read`, `write`, `edit`, `glob`,
`grep`, `ls`, `bash`) and every check of what a call would touch, the
project's `AGENTS.md`, `.dax/skills` and `.dax/config.json` (read from
the sandbox, not from your checkout), and your MCP servers. On your
machine: the model and its key, the policy and every decision, the
questions you answer, memory, your own `~/.dax/AGENTS.md`,
`agents_md_global` and skills, and the session record. The key never
enters the sandbox: the command that starts the executor gets your
environment less its credentials, but those you name for it, and never
the key's variable. The
connection is that command's standard input and output (a `docker
exec -i`, an `ssh`, a `kubectl exec -i`); there is no port, listener or
token. With `--listen` (see [Network](#network)) the connection is HTTP
to a server left running there, and there is a port, still with no
token.

## Getting dax into the sandbox

Each release carries static binaries for linux and darwin on amd64 and
arm64, which run in an image without glibc too; or build it with `go
install`. The sandbox needs the dax that carries workspace-mcp's offering
for MCP servers and to connect at all: an older one is refused when the
session connects, with a message to upgrade it. The tools need `bash`,
`sh` and `git` there.

## Docker

A Go image has all of that:

```dockerfile
FROM golang:1.26
RUN go install github.com/ChristopherDavenport/dax/cmd/dax@v0.0.9 \
 && mv /go/bin/dax /usr/local/bin/dax
# A writable home for any user the container runs as (go's build cache).
RUN mkdir -m 1777 /home/dax
ENV HOME=/home/dax
```

For a project that is not Go, copy the binary into its own image:

```dockerfile
FROM golang:1.26 AS dax
RUN CGO_ENABLED=0 go install github.com/ChristopherDavenport/dax/cmd/dax@v0.0.9

FROM your-project-image
COPY --from=dax /go/bin/dax /usr/local/bin/dax
```

Start one long-lived container per project, with the checkout mounted
at the same path as on your machine and running as you, so the files
it writes stay yours and git does not call the checkout's ownership
dubious:

```sh
docker build -t dax-sandbox .
cd ~/src/app
docker run -d --init --name app-box --user "$(id -u):$(id -g)" \
  -v "$PWD:$PWD" -w "$PWD" dax-sandbox sleep infinity
dax --executor "docker exec -i app-box dax execute --root '$PWD' --kind container --ref $(docker inspect -f '{{.Image}}' app-box) --instance $(docker inspect -f '{{.Id}}' app-box) --project app-box"
```

Your shell fills in `$PWD` inside the double quotes; the single quotes
reach dax, which splits the line as a shell splits words, so a
checkout whose path has a space stays one argument (one whose path has
a single quote needs the array form, under Config).

`-i` and not `-t`: the pipe carries MCP. `--root` must exist in the
container; it is where every tool acts and nothing above it is read.
`--kind` and `--ref` are what the record and the banner call the
workspace. A container's `--ref` is the digest of the image it runs, which
`dax execute --kind container` requires (agentworkspace RFC 0001 §12),
and `--instance` its ID; `--project` is then the project's identity with
`--root`: the sessions `dax sessions list` finds and the memory scope are keyed by
it (see [Sessions and memory](#sessions-and-memory)). Give a name that
outlives the container and its image.

The tools' commands and MCP servers get `dax execute`'s environment,
which is the container's (the image's `ENV`, `docker run -e`), less
anything that looks like a credential. To give them one, set it on the
container and name it: `-e GITHUB_TOKEN` on `docker run`, and
`--pass-env GITHUB_TOKEN` on `dax execute`. Nothing from your machine's
environment reaches them.

## ssh

For a directory on a machine you reach with ssh, use `--workspace
ssh://user@host/path`: dax copies itself there and starts the server (the
README's [A directory over
ssh](../README.md#a-directory-over-ssh---workspace-ssh)). The recipe
below is the longer way, with a command of your own. Use it when you need
words the URL does not carry.

Install dax on the host with the same `go install`, then:

```sh
dax --executor-pass-env SSH_AUTH_SOCK \
  --executor "ssh -T -o BatchMode=yes build-host \"bash -lc 'exec dax execute --root ~/src/app --kind remote --ref build-host'\""
```

dax splits the line as a shell would split it, so the remote command,
in double quotes, is one argument to ssh. ssh sends it to the host,
whose shell parses it again, so the single quotes, `~` and `$HOME`
inside it work on that side. Here they run `dax execute` under a login
shell (`bash -l`): a non-interactive ssh session often lacks the
`PATH` with `~/go/bin` and the Go toolchain, and the tools' commands
inherit `dax execute`'s environment. The tools run as the user you log
in as, with that user's files and rights on the host. In your config
the array form needs one layer of quoting less:

```json
{
  "executor": {
    "command": ["ssh", "-T", "-o", "BatchMode=yes", "build-host", "bash -lc 'exec dax execute --root ~/src/app --kind remote --ref build-host'"],
    "pass_env": ["SSH_AUTH_SOCK"]
  }
}
```

`-T` asks for no terminal, and `BatchMode=yes` makes ssh fail rather
than ask for a password, a passphrase or a new host key, since dax
holds the terminal. Connect by hand once first. dax removes
`SSH_AUTH_SOCK` from the command's environment along with the other
credentials unless you name it for the launcher, as above
(`--executor-pass-env`, or `pass_env` under `executor`). Only the
command that starts the executor gets it: bash and the MCP servers do
not, in the sandbox or, when you run dax without an executor, on your
machine. (The top-level `pass_env` would hand it to them too.)

## kubectl

Run the same image, pushed where your cluster pulls from, as a pod, and
put the project in it (`git clone` inside, or `kubectl cp`):

```sh
kubectl run app-box --image=dax-sandbox --command -- sleep infinity
kubectl exec app-box -- git clone https://github.com/me/app /home/dax/app
dax --executor "kubectl exec -i app-box -c app-box -- dax execute --root /home/dax/app --kind container --ref app-box"
```

`kubectl run` names the container after the pod; name yours with `-c`.
`KUBECONFIG` reaches kubectl, but an exec credential plugin that reads
a token from your environment (`AWS_SESSION_TOKEN`, say) does not get
it unless `executor.pass_env` (or `--executor-pass-env`) names it.

## Network

Rather than starting `dax execute` for each session, leave it running
where the project is and connect to it by URL. On the host:

```sh
dax execute --listen 127.0.0.1:7777 --root ~/src/app --kind remote --ref build-host
```

It prints where it serves (`dax execute: serving /home/me/src/app at
http://127.0.0.1:7777`) and runs until a signal. Here, tunnel to it and
connect:

```sh
ssh -N -o ExitOnForwardFailure=yes -L 7777:127.0.0.1:7777 build-host &
dax --executor http://127.0.0.1:7777
```

or in your config:

```json
{
  "executor": { "url": "http://127.0.0.1:7777" }
}
```

**Nothing authenticates a session to it yet.** Anyone who reaches the
address can run commands as the user it runs as, so it listens on a
loopback address only, and ssh's tunnel is what decides who reaches
it. `--insecure-no-auth` takes any address (`--listen :7777`) and prints
a warning; use it only on a network where everyone who can reach the
port may already run commands there. A web page cannot reach it: a
request from another origin, or one that came to the loopback address
under another host name, is refused.

Each session is a session of its own on the server, with its own MCP
servers and processes, over the one workspace: two sessions write the
same files. A session that starts no request for five minutes is
closed and its processes end; dax pings every minute while it runs, so
that is only a session whose dax went away without closing it. The
launcher's environment does not apply: `executor.pass_env` and
`--executor-pass-env` are refused with a URL, and the tools get the
environment `dax execute` was started with. Its standard error stays on
the host's terminal.

## Config

Put the executor in your own config (`~/.config/dax/config.json`):

```json
{
  "executor": {
    "command": "docker exec -i app-box dax execute --root /home/me/src/app --kind container --ref app-box",
    "pass_env": ["SSH_AUTH_SOCK"]
  }
}
```

`command` is a command line, split as a shell splits words (`'...'`,
`"..."` and `\` quote; `--root "/home/me/my app"` is one argument) and
run directly, with no shell: nothing is expanded, so `$PWD`, `$HOME`,
`~` and `*` reach the program as those characters. `--executor`, `--mcp`,
`mcp_servers` and `--api-key-command` split the same way. Or give the
program and its arguments as an array, used exactly:

```json
{
  "executor": {
    "command": ["docker", "exec", "-i", "app-box", "dax", "execute", "--root", "/home/me/my app"]
  }
}
```

`pass_env` names the variables only that command gets (see ssh); it
may stand alone, without `command`, when you give `--executor` each
time. Since the root is fixed, a shell function suits several projects
better:

```sh
daxbox() { dax --executor "docker exec -i $(basename "$PWD")-box dax execute --root '$PWD' --kind container --ref $(basename "$PWD")-box" "$@"; }
```

- `--executor ""` runs one session on this machine despite the config.
- A project's `.dax/config.json` may not set `executor`; dax refuses the
  file. Only your config and the flags say where the tools run.
- `max_read_bytes` in your config applies to the sandbox's tools too,
  up to the ceiling whoever runs the sandbox sets with `dax execute
  --max-read-bytes` (dax's default, 2 MiB, when unset). dax sends the
  setting when it connects, each session gets its own, and a session
  that asks for more than the ceiling gets the ceiling, with a warning
  naming the flag that would allow more. A `dax execute` older than
  this takes no setting and applies its own flag; dax warns when your
  setting is not the default. A dax older than this sends none, and
  gets the flag's value.
- MCP servers are configured as usual (`mcp_servers`, `--mcp`) and start
  in the sandbox, at its root, so their commands must exist there.
  `/mcp add <name> <command>` (in `--front repl`) starts one there
  mid-session. A server with `"in": "host"`, or a `url`, is called from
  this machine instead, beside the sandbox; its tools are asked about
  as they are without one. A project's config names servers only you trusted
  with `--trust-mcp`, and so does what an executor offers; a box's
  units, which your own config names, need no trust.
- Your `pass_env` and `executor.pass_env` apply only to the command
  that starts the executor (and `pass_env` to the tools when you run
  dax without one); what the sandbox's commands get is `dax execute`'s
  `--pass-env`.
- A project's `.dax/config.json` may not set `executor.pass_env`
  either; it is part of `executor`.
- `--config ~/.config/dax/sandbox.json` keeps a second config for
  sandboxed sessions, with the executor and rules of their own. It
  replaces your config rather than adding to it.

## Checking it

With an executor, the terminal client and the REPL print a line for
it at the start: its name and version, kind and ref, and root,

```
executor: dax v0.0.9 · container app-box · /home/me/src/app
```

The terminal client prints it before it takes the screen, and it is on
the terminal again when the client exits; `dax -v` prints the rest of
the banner with it.

Ask the model to run `hostname`; the answer should be the sandbox's (a
container's ID, under docker).

When it fails:

| What you see | What it means |
|---|---|
| `--executor: executor: ...` and the launcher's own error above it | the command did not start `dax execute`: the container is not running, `dax` is not on the sandbox's `PATH`, ssh could not log in, or `--root` does not exist there |
| `... not a workspace-mcp server: ...` | the command started something else that speaks MCP, or an older dax whose offering this one does not read (its message says to upgrade it); the rest of the line says what is missing |
| `... not a workspace-mcp server: ... it does not serve the files of its workspace ...; update the server where it runs` | the sandbox's dax is too old to serve the files the session reads its project through |
| `... cannot start a process: the server offers no processes ...` | the sandbox's server offers no processes, and the session has an MCP server; start it with processes enabled, or update it |
| `the executor's workspace cannot be read: ...` | it connected, then did not answer a read of its root within 30 seconds, or went away |
| `--executor: config <root>/.dax/config.json: ...` | the sandbox's project config is invalid or sets a field a project may not; fix it there. dax will not start without it, since it can only tighten |
| a call blocked mid-session | the executor did not answer within 30 seconds or is gone; quit, bring it back, `dax --resume <id>` |

Anything the launcher or `dax execute` writes to standard error comes
to your terminal, cleaned of control characters. Under the terminal
client nothing draws over the screen: what comes before it takes the
screen is printed above it (dax waits for Enter on what came while the
session opened), and what comes while it runs is held and printed when
it exits, above the resume command. In the
REPL and with `-p` it is printed as it comes. Keep the launcher quiet
(ssh's `-o LogLevel=ERROR`) so a start does not stop for a warning.

Speed: each model response costs two facts requests (its calls, then
their stamps) however many calls it makes, then its calls: those
between two shell commands go out together, and each command runs
alone, after the calls before it and before the calls after it. So a
response of five reads and one command costs at most five round trips
one after another (two for the facts, then the reads before the
command, the command, and the reads after it), and four when the
command comes first or last, where dax v0.0.23 ran every call of such
a response one at a time, eight in all. A `dax execute` of v0.0.23 or older
advertises `bash` as sequential only, and a session reaching one runs
such a response one call at a time, as before. The project's
`AGENTS.md`, config and skills are read over the pipe at the start, and
a project skill's files when it loads. Over `docker exec` this is
quick; over ssh each response pays a few round trips.

## Sessions and memory

A session's project is its workspace: the kind, ref and root `dax
execute` names (`--kind`, `--ref`, `--root`). The record keeps it in the
session's header, and, for a session run through an executor, a hash of
the address that reached it (the `--executor` command's words, or its
URL); the address itself is not written, since a command line can carry
what you would not want in a session file you share.

`dax sessions list` lists the project you would work on if you started dax
here. With no executor configured it is this directory on this
machine, as before; a sandboxed session whose root happens to be the
same path is not one of them. With one configured, by `--executor` or
your config's `executor`, it takes the latest session that address
reached, and lists every session recorded in that session's workspace,
whichever address reached them (a `docker exec` one day, a URL the
next). It does not start or connect to the executor: an address no
session used yet lists nothing. A command given as a string and as an
array is one address when they split into the same words.

One limit: an address stands for the machine it reached last. If one
address leads to different machines over time, say the same
`127.0.0.1:7777` tunnel pointed at another box, `dax sessions list` shows only the
latest box's project; the others are still there, and `dax --resume
<id>` opens any of them. Sessions recorded through an executor before
dax kept the workspace (v0.0.18 and earlier) have neither, so `dax sessions list`
does not find them from the executor either; `--resume <id>` still
works.

`--resume` notes when a session continues in another workspace than the
one it was recorded in, naming both (`recorded in container
app-box:/work, continuing in /home/me/src/app`), even when the two
roots are the same path.

The project's memory scope follows the workspace too. On this machine
it is the directory's, as before; in a sandbox it is named for the base
of the root with a hash of the kind, ref and root, so two sandboxed
projects started from one directory here keep two memories, and one
sandbox keeps one memory wherever you start dax.

All of this is as stable as `--kind`, `--ref` and `--root`. A container's
default ref is its hostname, which changes when the container is
recreated, and with it the project; the recipes here pass `--ref`, and
yours should too.

## When the connection drops

If the executor's connection breaks (the `docker exec` or `ssh` dies,
the container restarts, `dax execute --listen` restarts or closes the
session as idle, the tunnel drops), dax connects again on the next
request: it runs the `--executor` command again, as it ran it first, or
connects to the URL again, and prints `executor connection lost;
reconnected to …`. There is no reconnect loop in the background; if the
executor cannot be reached, that request fails saying so, and the next
one tries again.

What survives: the session, its record and its policy, and the tools,
since the new connection must be the same executor. What does not:

- A call that was running when the connection broke fails and is not
  sent again, since it may have run; the model sees the error. A check
  of what a call would touch, or a read of the project's files, has no
  effect, and is read again once on the new connection.
- Processes started in the sandbox for the session end with the old
  connection. dax warns as each MCP server's session ends (`dax: MCP
  server <name>'s session ended …`), and `/mcp` lists it `ended`. Your
  MCP servers among them are started again, on the new
  connection, by the next call to one of their tools, with a warning
  (`dax: MCP server <name> ended and was started again …`) and an entry
  in the session's record (`dax.mcp.restart`). Whatever a server held
  (open handles, subscriptions) is gone, and the first result from it
  after the restart tells the model so, at its head. The restarted server's tools
  are offered from then on, even when they differ, and the warning says
  which were added or removed; a call the model made of a tool the
  restarted server no longer lists as it was is not sent, and fails
  saying so. A server that cannot be started again warns with the
  reason and fails the call, and the next call tries again. dax does
  the same for a server on your machine that exits.
- A call allowed before the drop and sent after it may be refused by the
  new executor (its stamp no longer matches); ask again.

The new connection must name the same workspace (kind, ref and root),
run the same extensions and offer the same tools with the same
definitions and claims, since the model was offered those tools and the
record names that workspace. The new connection asks for the same
`max_read_bytes` and must give the same: a `dax execute` restarted with
a lower `--max-read-bytes` is another executor. One that does not
(another container, a `dax execute` with other tools) is refused with a
warning, and every
call after fails, without connecting again, until you restart dax and
resume the session (`dax --resume <id>`).

## A served workspace: `dax workspace`

An executor is one cut between the session and the place its tools
act: at the tool calls. `dax execute` runs the tools there, makes their
facts claims there, and the session sends it each call it allowed. A
served workspace is the other cut: at the primitives. `dax workspace`
serves a directory as a whole workspace over HTTP, every stat, read,
write, command and process a request of its own (agentworkspace's
`remote`), and the session runs the tools here over it.

| | `--executor` (`dax execute`) | `--workspace` (`dax workspace`) |
|---|---|---|
| The tools and their facts claims | there | here |
| What crosses the wire | one call, its facts, its output | every file operation and process the tools and the checks make |
| The policy, the model, its key, the record, memory | here | here |
| bash, git, the MCP servers' processes | there | there |
| The project's `AGENTS.md`, `.dax/skills`, `.dax/config.json` | read through it | read through it |
| Authentication | none yet (`--listen` is loopback only) | one bearer token, always |
| TLS | no | `--tls-cert`, `--tls-key` |
| A program's own extensions | must be the executor's too | run here, unchanged |

A check that reads the project (a path rule following a link, the bash
analyzer's stats and globs, the git-config check) is a few round trips
over a served workspace where an executor's is one; a call that only
runs a command costs the same. Pick the executor when the link is slow
or the tools should never leave the sandbox; pick a served workspace
when the session's own tools (a program's extensions) should act there
unchanged, or when you want a token and TLS between the two.

### Serving and connecting

On the machine with the project:

```sh
dax workspace --dir ~/src/app
```

```
dax workspace: serving /home/me/src/app at http://127.0.0.1:7779
token: /home/me/.dax/serve/workspace-7779-1a2b3c4d.token
connect: DAX_WORKSPACE_TOKEN="$(cat /home/me/.dax/serve/workspace-7779-1a2b3c4d.token)" dax --workspace http://127.0.0.1:7779
or in your config: {"workspace": {"url": "http://127.0.0.1:7779", "token_env": "DAX_WORKSPACE_TOKEN"}}
```

It runs until a signal, reads no config, and says this on standard
error. The token is `$DAX_WORKSPACE_TOKEN` when set, which must be at
least 32 bytes (`openssl rand -base64 32`); otherwise it makes
one and writes it to a file only you can read, removed when it stops,
and prints the file's path, never the token. Copy the token to the
machine you run dax on, by whatever you trust, and put it in the
variable there. The token's holder may read and write the directory
and run any command as the user `dax workspace` runs as; there is no
`--insecure-no-auth`. The served directory's commands get its
environment less anything that looks like a credential, unless
`--pass-env` names it, as `dax execute`'s do; `--pass-env` may not name
`DAX_WORKSPACE_TOKEN`, the server's own token.

Without a certificate it listens on loopback only (`127.0.0.1`, `::1`,
`localhost`; port 0 picks one), and another machine tunnels:

```sh
ssh -N -o ExitOnForwardFailure=yes -L 7779:127.0.0.1:7779 build-host &
DAX_WORKSPACE_TOKEN=... dax --workspace http://127.0.0.1:7779
```

With `--tls-cert` and `--tls-key` it serves HTTPS on any address, and the
session verifies the certificate against the system's roots or the CA
your config names:

```json
{
  "workspace": { "url": "https://build-host:7779", "token_env": "BUILD_WS_TOKEN", "tls_ca": "/home/me/.config/dax/build-ca.pem" }
}
```

| `workspace.` | |
|---|---|
| `url` | https, or http to a loopback host; no user, password, query or fragment. `--workspace URL` replaces it, `--workspace ""` clears it |
| `token_env` | the variable holding the token; default `DAX_WORKSPACE_TOKEN`. dax takes it out of its own environment as soon as the settings are read, before it starts any process (the key command first), so no child here inherits it, and never prints or records it. `pass_env` and `executor.pass_env` may not name it, nor may it be `api_key_env` or an MCP server's or a configured agent's `token_env` |
| `tls_ca` | for https: a CA certificate (PEM) in place of the system's roots; nothing skips the verification |

Only your config and the flags can name a workspace: a project's
`.dax/config.json` that sets `workspace` is refused, since it would send
the session's files and commands to a machine the repository chose.
`workspace` with `executor` (a command or a URL) or `box` is refused,
saying which to clear; `executor.pass_env` alone may stay.

### What runs where

Here: the model and its key, the policy and every decision, the
questions you answer, dax-coding's tools and every extension's, their
facts claims, memory, your own `~/.dax/AGENTS.md`, `agents_md_global`
and skills, and the session record. There: every file the tools read,
write or list, every command `bash` runs, every check's stat, glob and
`git config`, and the MCP servers (`mcp_servers`, `--mcp`, `/mcp add`),
started through the served workspace at its root with its environment
(a server with `"in": "host"`, or a `url`, is called from here, as
always). The project's `AGENTS.md`, `.dax/skills` and
`.dax/config.json` are the served directory's, read through it, and
the config's layer can only tighten, as anywhere.

A token whose principal lacks `exec` (a program serving `remote` with
read and write alone) still connects: reads and writes work, and
`bash`, the git-config check and every command fail as forbidden.
Your own MCP servers, which the workspace cannot start, run on this
machine with its environment scrubbed, as in any workspace that cannot
start a process. The project's command servers do not: they run in
its workspace or not at all, so a trusted one fails the session's start,
saying so, as with an executor that cannot start a process. The MCP
trust records where the servers run, so a set trusted while they ran
in the workspace is not trusted to run here. The start line says so
(`starts no process there`). `dax workspace`'s token holds what
`--scopes` grants, `read`, `write` and `exec` by default (see
[Scopes](#scopes)).

### Where an MCP server runs

An MCP server can run in four places, and its interface is one in all
of them: the same tools, named `mcp__<name>__<tool>`, under the same
rules, the same trust for a project's, restarted the same way when it
ends, its standard error cleaned among the session's warnings, and its
secrets (`secret_env`) given and redacted the same way. The session
connects every one through one path (`mcpStart` in `agent/agent.go`);
only how the process is reached differs.

| Placement | Named by | Runs | Reached |
|---|---|---|---|
| at the control | your `mcp_servers` with `"in": "host"`, or any command when the workspace cannot start a process | on this machine, with its environment scrubbed | its pipes |
| at a URL | `mcp_servers` with `url` | wherever it is served | streamable HTTP from this machine, its `token_env` sent to its origin alone |
| a command in the workspace | `mcp_servers`' commands, `--mcp`, `/mcp add`, none holding a secret | in the workspace (served, tunnelled, an executor's, a box's), at its root with its environment | the workspace's process, over whatever wire the workspace rides |
| offered by the workspace | the workspace: `dax workspace --servers`, a box's units; or a servers workspace beside it (`servers_workspace`) | where that workspace runs it | started by name there (`workspace.ServerProvider`), over the same wire |

One definition moves between them unchanged: an entry of your
`mcp_servers` is an entry of a `--servers` file. Its `secret_env` means
the same in both, under one rule: **a secret stays on the machine whose
environment holds it, and its server runs and is filtered there.** The
process that starts the server (dax, or `dax workspace`) gives it those
variables from its own environment and no other child, and reads what
it writes through agentredact's `secrets` filter (agentworkspace's
`Offer` with `WithOutputFilter`, as a box redacts a unit's;
standard error cleaned of terminal controls, then redacted again), so
the value is `[REDACTED NAME]` before the session, the model or the
record sees it. In your config that means `"in": "host"`: a secret
holder runs on this machine, never in a workspace, whatever the
workspace, executor or box, since the session's own bash runs in a
workspace as its user and reads a running process's environment from
`/proc`; a `secret_env` server placed in one is refused. A secret
another machine holds is that machine's to offer, with `dax workspace
--servers` there, where the value never leaves it.

### Scopes

`--scopes` is the grant of the one token, set the same way for
`--listen` and `--connect`:

| scope | the session may |
|---|---|
| `read` | read the files: the tools' reads, the checks' stats and globs, the project's `AGENTS.md`, skills and config |
| `write` | write and remove files |
| `exec` | run commands and start processes: bash, the git-config check, its own MCP servers there |
| `servers` | list and start the servers `--servers` offers, and talk to them over their pipes, and nothing else |

The default is `read,write,exec`, and `servers` too when `--servers`
offers any. `servers` is refused with nothing offered, and `--servers`
without `servers` granted. No scope implies another, but `write` and
`exec` each need `read`: a session that acts on the project must read
its rules, which only tighten. Under `servers` alone the session
dials, reads no file (every file tool fails as forbidden, and the
project's `AGENTS.md`, skills and config are not read, each with an
`omitted:` line: no layer of the project's applies, since nothing
there can be touched), starts no command (bash fails as forbidden) and
is told the directory's last name, not its path. A workspace another
program serves that refuses the session its project's config but lets
it run commands or write there fails the session's start.

Your rules match an offered server by its name, whatever workspace
offers it: a rule for `mcp__gh__*` covers the `gh` any workspace you
connect to offers, a box's units, a served workspace's or a hub's.
A workspace that lists one name twice is refused.

A server that holds secrets is offered only to a grant of `servers`
alone, beside no other server, and `dax workspace`
refuses any other offer before it serves or dials: every server it
offers runs as its user in its directory, so one that runs a command
or writes a file would read the holder's secret too. The redaction covers what the server writes and nothing else:
with `exec` the session runs commands as the server's user and reads a
running server's environment from `/proc/<pid>/environ`; with `write`
it changes the server's code, config or `PATH` in the directory and
has it print the secret in an encoding the filter does not know; with
`read` it reads what the server keeps in the directory (an OAuth
refresh token, a cache), and with `/` served, `/proc/<pid>/environ`
too. So
offer a secret-holding server from a workspace of its own, with
`--scopes servers`, beside the workspace the session's tools act in:
the session's `servers_workspace` (or `--servers-workspace URL`), a
second connection, dialed or through a hub of its own as `workspace`'s
is, whose offered servers it connects through the same path and nothing
else. The session refuses a servers workspace that grants `exec`,
`write` or `read` (the grant is the scopes the served workspace's
client reports, as its server said them at the dial: anything but
`servers` alone is refused, and so is a workspace that is not served),
one that offers
none, one that is its own workspace, and one token for both
connections. Its
servers' names are held to the same rules as the workspace's offered
ones (one that is taken is renamed `<name>-<servers workspace>`, README
"Names of offered servers"), and its list, as theirs, starts only once
you have trusted it (README "Trusting offered servers"). A drop of it is a server that stopped:
the next call tries to start it again, with the same warning and
restart entry, and the session goes on in its own workspace; at exit,
a dialed one is given up after the same 3 seconds a hub is. A hub
holds to the first `dax workspace --connect` run that enrolled, so only
that run reconnecting brings the servers back; a restarted one is
refused for the session's life.

### Sessions and memory

The session's header records the workspace as `remote`, with the URL
as its ref and the served root as its root; the token is in no part of
it. The URL is normalised: its scheme and host in lower case, no
default port (80 for http, 443 for https), no query, fragment or
trailing slash, so `http://LOCALHOST:7779/` and `http://localhost:7779`
are one workspace (`http://127.0.0.1:7779` is another: dax does not
resolve names). `dax sessions list --workspace URL` (or
with your config's `workspace`) lists the sessions recorded in the
workspace the latest session at that URL recorded, without connecting;
like an executor's address, a URL stands for whatever served there
last. `--resume` notes a session continuing in another workspace, and
the memory scope is the workspace's, as for an executor: two served
directories keep two memories, and so do two URLs. The identity is the
URL and the root alone, so two machines reached in turn through the
same tunnel URL, each serving a directory at the same path (`/work`),
are one workspace: one `dax sessions list`, one memory scope (what dax remembered
of one project is offered in the other's prompt) and one MCP trust.
Give each its own local port (`ssh -o ExitOnForwardFailure=yes -L 7780:127.0.0.1:7779 other-host`)
to keep them apart.

A servers workspace is recorded beside the session's own, never as
it: the header's `dax:servers_workspace` holds its kind, its identity
(the URL normalised the same way, or a hub's workspace's ref by its
name) and the names of the servers it offered, and no root or token.
`dax sessions list` and `--resume`, the memory scope and the MCP trust key on the
session's own workspace alone; `dax sessions list` ends a session's line with
`servers remote <identity>` when it had one.

### A workspace that dials in

A served workspace is dialled by the session, so the session must reach
it. A host behind NAT or a firewall turns that around: the session
hosts a hub, and the workspace's host dials out to it
(agentworkspace's `tunnel`). One WebSocket carries everything, and
inside it is `remote` unchanged, so the tools, their checks, the
policy, the project's files, the MCP servers and the record work as
over `--workspace`; only who dials whom differs.

| | `--workspace` (`dax workspace --listen`) | `workspace.hub` (`dax workspace --connect`) |
|---|---|---|
| Who dials | the session dials the workspace | the workspace dials the session's hub |
| Who listens, and needs a certificate off loopback | the workspace's host | the session's machine |
| The token | made by `dax workspace` or `$DAX_WORKSPACE_TOKEN`; the session sends it | `$DAX_TUNNEL_TOKEN` at both ends, never sent: each proves it to the other with an HMAC of a nonce the hub issues |
| What the session may do | `--scopes`, set at the workspace's end; read, write and exec by default | the same |
| Its identity | the URL | `http://<name>.tunnel.invalid` |

The session's machine, in your config:

```json
{
  "workspace": {
    "hub": { "listen": ":7780", "name": "build", "tls_cert": "/home/me/.config/dax/hub.pem", "tls_key": "/home/me/.config/dax/hub-key.pem", "wait": "2m" }
  }
}
```

The session listens at `listen`, takes upgrades at the path `/tunnel`
alone, and waits up to `wait` (default 60 seconds) for the workspace
`name` to connect, printing on standard error what to run on its host:

```
workspace.hub: waiting up to 2m0s for workspace build at wss://build.example:7780/tunnel; on its host run: DAX_TUNNEL_TOKEN=... dax workspace --connect wss://build.example:7780/tunnel --name build
```

On the host:

```sh
DAX_TUNNEL_TOKEN=... dax workspace --dir ~/src/app --connect wss://build.example:7780/tunnel --name build
```

| `workspace.hub.` | |
|---|---|
| `listen` | the address the hub listens at; loopback (`127.0.0.1`, `::1`, `localhost`) unless `tls_cert` and `tls_key` are given. Port 0 picks one |
| `name` | the workspace's name, a DNS label (lower-case letters, digits and hyphens, at most 63): the one name the token enrolls, and the workspace's identity |
| `token_env` | the variable holding the token; default `DAX_TUNNEL_TOKEN`, at least 32 bytes. dax takes it out of its environment as soon as the settings are read, before it starts any process, and never prints or records it. `pass_env` and `executor.pass_env` may not name it, nor may it be `api_key_env`, an MCP server's or a configured agent's `token_env`, or `workspace.token_env` |
| `tls_cert`, `tls_key` | the certificate and key (PEM) the hub serves `wss://` with, both or neither |
| `wait` | how long to wait for the workspace to connect, a Go duration; default `60s`. Past it the session does not start, and the error says what to run on the host |

`hub` is in place of `url`: give one. `--workspace URL` dials that URL
instead, and `--workspace ""` clears the hub too. Only your config can
name a hub; a project's `.dax/config.json` that sets one is refused,
and so is `hub` beside an executor or a box. There is no flag form of
the hub.

`dax workspace --connect` dials `wss://`, verified against the system's
roots or, with `--tls-ca`, that certificate in their place (as
`workspace.tls_ca` and `attach --tls-ca`; `--tls-ca` with `ws://` is
refused), or `ws://` to a loopback host alone, and follows no redirect. It
never sends `$DAX_TUNNEL_TOKEN` (see [Proving the hub](#proving-the-hub)),
takes it out of its environment before the workspace starts any
process, refuses `--pass-env` naming it, and never prints it. `--scopes` ([Scopes](#scopes),
as `--listen`'s) is what the session may do there, decided at the
workspace's end, and `--servers` offers servers through the hub as at
an address: without `exec` the workspace
starts no process, so bash fails as forbidden, your MCP servers run on
the session's machine and the project's not at all, as with a token
without `exec` above. The hub enrolls an upgrade proved with the one
token as the one name and refuses any other upgrade before it is
answered (401, with `WWW-Authenticate: Dax-Tunnel realm="dax"`), and a
request from a web page.

The hub holds its workspace to one `dax workspace --connect` run. Each
run sends an instance id of its own on every upgrade (random, made once
for the run, so its redials keep it, and covered by the upgrade's MAC),
and the hub takes the first that connects with the token: an upgrade
proved with the token and another id, a
second host or a second run on the first in another directory, is
refused 403 for the session's life, and that run stops, saying the
hub's workspace is held by another host. The hub warns that it refused
it. So the workspace the session describes (its root, environment and
whether it starts processes) is the one every request goes to; a run
of the first host that stopped and started again is refused too, and
takes a new session.

Without a certificate the hub is on loopback, which the host reaches
through a tunnel of its own:

```sh
ssh -N -o ExitOnForwardFailure=yes -R 7780:127.0.0.1:7780 build-host &   # here
DAX_TUNNEL_TOKEN=... dax workspace --connect ws://127.0.0.1:7780/tunnel --name build   # there
```

`ExitOnForwardFailure` makes ssh stop when it cannot take the port
there, rather than run on with a warning. `ws://` is not encrypted and
TLS proves no hub, so the two ends prove the token to each other
instead, and another user who binds `127.0.0.1:7780` there first gets
neither the token nor the workspace, within the limits
[Proving the hub](#proving-the-hub) states.

The host dials again whenever the connection drops, with a growing,
jittered wait, and the session's requests while it is away wait for it
as long as their own bounds allow. One `remote` handler serves every
connection, so the session's processes there, its MCP servers among
them, outlive a drop shorter than their lease (30 seconds): a restarted
hub or a token rotated at the session's end within the lease is dialled
again, and past it `dax workspace --connect` stops with the refusal. A
first upgrade refused stops it at once, saying so, as does a hub that
fails the proof or issues no nonce at any dial, first or not, and so
does, before it has connected, an answer no
redial would change: a certificate the
roots (or `--tls-ca`) do not verify, or no hub at the path (404). A hub
not up yet, a refused connection or a timeout are dialled again. A
signal stops it, and every process the session started there ends
first, each wait bounded as `--listen`'s are.

On the session's side the hub's connects, drops and refusals are among
dax's warnings, which the terminal client holds and shows with the
others. A request that should be answered at once (a stat, a listing,
a file's first answer, a process's start) waits up to 10 seconds for a
host that is away, not remote's 30, then fails; streams, waits, Execs
and writes are bounded by their own contexts alone.

The session's header records the workspace as `remote`, with
`http://<name>.tunnel.invalid` as its ref and the served root as its
root, and `dax sessions list` with your config's hub lists its sessions by that
name without listening. No `workspace.url` can name that ref (it is
http to a host that is not loopback), so a served workspace cannot pass
for one that dialled in. The identity is the name and the root alone:
two hosts enrolled under one name, each serving a directory at the same
path, are one workspace, one `dax sessions list`, one memory scope and one MCP
trust, as two machines reached through one URL are, though in turn:
within one session the hub takes no second host. Give each host a
name, and a hub, of its own.

When the session ends it closes itself (the MCP servers in the
workspace with it), then the workspace, which ends its session and
processes there, then the hub and every connection to it, then its
server, all within one deadline of 3 seconds: with the host gone, the
hub is closed under what still waits for it, and the processes there
are left to the host's lease.

### Proving the hub

Neither end sends the token. Before each upgrade `dax workspace
--connect` asks the hub for a nonce, a plain `GET` of the hub's URL
(`http://` or `https://` in place of `ws://` or `wss://`), which the
hub answers with

```
Dax-Tunnel-Nonce: <its age in ns, from a random offset>.<26 random base32>.<32 hex>
```

the last part the hub's MAC of the rest under a secret it makes at its
start (never the token), so it issues nonces without keeping any. An
answer that rules a session's hub out (200 without a nonce, a redirect,
401 as an older dax hub gives, 403, 404) ends the run; one a hub gives
for a while (a 5xx, 429 or 408, as through a proxy while the hub
restarts), or no answer at all, is dialled again. The
upgrade then carries

```
Dax-Workspace-Instance: <the run's instance id, 32 hex digits>
Authorization: Dax-Tunnel nonce="<that nonce>", proof="<hex>"
```

where `proof` is HMAC-SHA256, keyed by the token, of
`dax-tunnel workspace v2`, the workspace's name (`--name`, the hub's
`name`), the nonce and the instance id, each followed by a zero byte.
The hub takes it only for a nonce it issued itself, at most 30 seconds
ago by its own clock (the other host's clock does not matter), and
only once (it holds the nonces it has taken until they expire, at most
1024), and answers the 101 with

```
Dax-Hub-Proof: <hex HMAC-SHA256, keyed by the token, of "dax-tunnel hub v2", the name, the nonce and the instance id, each followed by a zero byte>
```

which `--connect` checks before it serves a single request.

What that proves, with the hub behind `ssh -o ExitOnForwardFailure=yes
-R` and another user of the workspace's host taking the port first:
they learn no token; they cannot answer with the MAC they were sent
(the labels differ); and the upgrade they captured is over a nonce
they made up, which the hub never issued, so it is refused when they
replay it through the forward once it is back up (the hub warns of a
nonce it did not issue). Nor does a proof for one hub replay at another
that holds the same token: the name, and each hub's own secret, are in
it (a live relay to another hub of the same name and token is the
relay case below; give each session's hub its own token, or name).
Nothing is served to a hub that fails the proof, and `--connect` stops,
at the first dial or after a drop alike, at the first 101 that fails
it, at a nonce answer that rules a session's hub out, and at the third
upgrade in a row it sent after a nonce that got no answer a hub gives
(no 101, 401, 403 or 503: a real hub never takes an upgrade and drops
it). So an impostor that takes the port after a drop gets at most three
upgrades, and only if it hands out nonces it fetched from the hub
earlier; one that never answers the nonce's `GET` is dialled again as
an unreachable hub is, and gets none. A hub that refuses the proof
(another token, another name, or a dax older than v0.0.31, whose hub
takes the token itself) stops it too.

**What it does not prove.** It does not bind the connection: an
impostor on the workspace's host that can reach a hub of this name and
token while it holds the port (the hub's own host, another forward of
its own) relays the `GET` and the upgrade at once, passes, and sits
between the two on a plain connection. And one that fetched nonces
from the hub while the forward was up, then takes the port after a
drop, can hand them to `--connect` and replay each upgrade it gets (at
most three, above) within that nonce's 30 seconds. The token is not
exposed either way. So when `--connect` stops at a hub that failed the
proof, wait 30 seconds, or restart the session's hub (a new secret, so
every nonce it issued is unknown), before you bring the forward back;
rotate `$DAX_TUNNEL_TOKEN` only if it may have leaked some other way. Where the hub is reachable other
than through the forward, give it `tls_cert` and `tls_key` and dial
`wss://` with `--tls-ca` naming its CA, whose TLS binds the connection.
`--connect` says so on standard error each time it dials `ws://`.

### Limits

- No reconnect beyond the lease. Each file request stands alone, so a
  restarted `dax workspace` answers the next one. A started process
  lives in a session the client renews every 10 seconds on a 30-second
  lease: a session that lapses (the server restarted, the network gone
  for a whole lease) ends every process it started, and their reads
  and waits fail with `no such session`. MCP servers among them start
  again on the next call to one of their tools, as when an executor's
  connection drops, without what they held.
- A call in flight when the connection breaks fails, and is not sent
  again.
- One servers workspace a session (`servers_workspace`), beside its own
  workspace; servers from several hosts that each hold a secret need a
  workspace each, and today only one is connected.
- A hub is one session's: it holds one workspace, under the one name
  its token enrolls, and ends with the session. `dax serve` does not
  host a hub for several sessions yet.
- Through a tunnel: a WebSocket message of at most 64 KiB (each end
  writes under it), at most 1,024 requests at once, and `dax workspace
  --connect` holds at most 4 sessions, 32 processes and 128 transfers,
  so no number of open streams starves a renewal. Both ends ping after
  15 seconds without a frame and close the tunnel 15 seconds after an
  unanswered ping, and the host dials again. A process's pipes open
  when the connection dropped fail and are not resumed.
- `dax workspace --listen` serves at most 256 transfers at once (Execs
  and file transfers, agentworkspace's `remote` default since v0.0.6);
  past that a request fails as over its limit until one ends.
- The server's bounds: a write of at most 32 MiB, a listing of at most
  10,000 entries (a directory with more fails to list, so `glob`,
  `grep` and `ls` over it fail), 16 MiB of each stream of a command
  whose output is not streamed, and at most 32 processes in a session.
  A dax session opens its session there at its first MCP server, and
  the one token is one principal, which holds at most 8 sessions at
  once: a ninth dax session with an MCP server fails to start it until
  another ends.
- Your own skills are read here; a skill that runs a script from its
  directory finds no such file there unless you put it there.

## Limits today

- A `unix:` executor is refused ("not supported yet").
- An executor at a URL authenticates no one, and is served over plain
  HTTP; keep it on loopback behind a tunnel.
- An executor's sandbox does not loosen the policy: every rule and
  question is as on your machine. A `clone` box this dax makes is the
  exception ([Fewer questions in a box](#fewer-questions-in-a-box)).
- A dropped connection is made again (see
  [When the connection drops](#when-the-connection-drops)), but a call
  in flight fails, and your MCP servers in the sandbox start again
  without what they held: an open handle or a subscription is gone.
- Your own skills are read on your machine; a skill that runs a script
  from its directory finds no such file in the sandbox unless you put
  it there.
- Memory stays on your machine; the sandbox cannot read or write it.
- A served workspace (`--workspace`, or `workspace.hub` for one that
  dials in) reconnects only as its lease allows, carries no MCP servers
  a workspace offers of its own, and ends its processes when its
  session is lost (see [its limits](#limits)).
- The terminal client's own screen does not name the executor: its
  line is printed above the client, and the client (agentconsole) has
  no header for it yet.
