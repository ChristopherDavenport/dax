# Workspace images

This directory holds the images a box runs. A box is dax's project
container (see [Runtimes](../docs/sandbox.md#runtimes) for the runtimes it
can run under). Nothing in dax changes by runtime, so one image serves
gVisor (`runsc`), Kata and `runc` alike. The check in `parity.sh` shows
whether it behaves the same under each.

## The images

`base/Dockerfile` builds `dax-workspace-base:latest` from `ubuntu:24.04`,
pinned by digest. It holds bash, git, ca-certificates, coreutils,
findutils, grep, sed, gawk, diffutils, patch, make, curl, procps, less,
openssh-client, xz-utils, unzip, tzdata, gcc and libc6-dev (cgo, `go test
-race` and Rust's linker need them), installed without recommended
packages. It sets `LANG=C.UTF-8`, `HOME=/home/dax` and a `/home/dax` the
box can mount a tmpfs over. It makes no user: the box runs as the host's
uid.

## Toolchains

Each language is a directory under `toolchains/`: `go`, `node`, `rust` and
`uv`. Each `Dockerfile` takes `ARG BASE`, adds one toolchain at a version
given as a build argument, and fails clearly when that version is empty or
the architecture is not amd64 or arm64.

- `go`: the Go toolchain at `/usr/local/go` (`GO_VERSION`).
  `GOTOOLCHAIN=local` keeps the image's Go the one that runs.
- `node`: Node.js with npm at `/usr/local/node` (`NODE_VERSION`), and pnpm
  (`PNPM_VERSION`) when that is set.
- `rust`: the Rust toolchain through rustup, at `/usr/local/rustup` and
  `/usr/local/cargo` (`RUST_VERSION`).
- `uv`: uv and uvx (`UV_VERSION`), and the Python versions in `UV_PYTHONS`,
  a space-separated list, under `/usr/local/uv/python`.

`TOOLCHAINS` names the fragments to stack on the base, in order; it
defaults to `go`. Each build starts from the image before it, and the tags
are cumulative: `dax-workspace-go`, then `dax-workspace-go-node`, and so
on. The last tag is the stack's image, and `make` prints its name.

The versions come from this host unless given: `GO_VERSION` from
`go env GOVERSION`, `NODE_VERSION` from `node --version`, `PNPM_VERSION`
from `pnpm --version`, `RUST_VERSION` from `rustc --version`, `UV_VERSION`
from `uv --version`, and `UV_PYTHONS` from the unique versions that
`uv python list --only-installed --python-preference only-managed` shows.
Each one is overridden on the command line, as in
`make -C images toolchains TOOLCHAINS=go GO_VERSION=1.26.12`. `make -C images
versions` prints each version a build will use, so you can see them before
building.

Each archive is checked against the sums its release publishes, which the
build downloads: go.dev's release list for Go, the release's
`SHASUMS256.txt` for Node, and the `.sha256` files beside rustup-init and
the uv archive. No version or sum is written into a Dockerfile, so the
build fails when a download does not match its sum.

## Why ubuntu:24.04

The host runs Ubuntu 24.04, so the base has the same glibc (2.39), git
(2.43.0) and bash (5.2.21). A dax built on the host with `go install` is
a binary the image can run, with no second build.

## Building

```sh
make -C images all      # builds the base, then the Go image (dax-workspace-go:latest)
make -C images go       # the Go image alone, on the base
make -C images toolchains TOOLCHAINS="go node rust uv"
                        # builds dax-workspace-go-node-rust-uv:latest
make -C images versions # prints the versions the builds will use
```

Building needs network access for the apt packages and the toolchain
downloads.

## Using one

A unit's `image` in the box host config names it (see
[The box host config](../docs/sandbox.md#the-box-host-config)). The
`images` list there must match it too. For example:

```json
{
  "images": ["dax-workspace-go:*"],
  "units": { "workspace": { "image": "dax-workspace-go:latest" } }
}
```

A stack built with `TOOLCHAINS` has its own tag, so the list names it:

```json
{
  "images": ["dax-workspace-go-node-rust-uv:*"],
  "units": { "workspace": { "image": "dax-workspace-go-node-rust-uv:latest" } }
}
```

## Checking parity

```sh
make -C images parity      # RUNTIMES ?= runc runsc kata, IMAGE ?= dax-workspace-go:latest
./images/parity.sh IMAGE RUNTIME...
```

`parity.sh` runs one probe on the host and in the image under each
runtime, with the box's docker flags and no network. It prints one row
per key: the host's value, then each runtime's. A row reads `same` when
every runtime matches the host, `DIFFERS` when one does, and `expected`
when the key differs by design. The keys `home`, `gomodcache` and
`kernel` are expected: the box's home is a tmpfs at `/home/dax`, its
module cache is there, and a sandbox has its own kernel. The script exits
0 when every other key matches under every runtime it ran. A runtime
docker does not have is skipped, with a message.

The last run, with `dax-workspace-go:latest` under `runc`, `runsc` and
`kata`, exited 1 with these rows that differ and are not expected:

- `go`: the image has Go 1.26.12, the host 1.26.11, which govulncheck
  flags. Bring the host up, or rebuild the image from the host's release:
  `GO_VERSION` is the host's by default, so `make -C images go` is enough.
- `user`: the host shows its name, the box none (`id -un` fails). The
  base removes `ubuntu:24.04`'s own `ubuntu` user at uid 1000, so the
  answer does not depend on whether the host's uid happens to be 1000.
- `git_identity`: the host has one in its git config; the box's home is a
  tmpfs, so the box has none.
- `nproc` under `kata`: 1 against the host's 32. A Kata VM has the vCPUs
  its configuration gives it. `parity.sh` passes neither `--cpus` nor an
  annotation; a box under Kata sets the VM's vCPUs with the
  `io.katacontainers.config.hypervisor.default_vcpus` annotation, since
  `--cpus` (CPU hotplug) fails under WSL2's nested KVM
  (`../docs/sandbox.md`, Runtimes).

## Not the image's to fix

These need dax or the machine running the box, not a change to the images:

- `user`: a name for the host's uid would need the host's passwd entry,
  mounted into the box read-only. That exposes the host's account names,
  so it is dax's decision, not the image's.
- `git_identity`: the box's git identity. Passing the host's identity into
  the box is dax's decision, since it is the user's data.
- `nproc` under `kata`: the vCPU count of the Kata VM, set by Kata's own
  configuration. Whether it should be expected is for the user to decide.
