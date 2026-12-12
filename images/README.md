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
openssh-client, xz-utils, unzip and tzdata, installed without recommended
packages. It sets `LANG=C.UTF-8`, `HOME=/home/dax` and a `/home/dax` the
box can mount a tmpfs over. It makes no user: the box runs as the host's
uid.

`go/Dockerfile` builds `dax-workspace-go:latest` on the base. It adds the
Go toolchain at `/usr/local/go` (`GO_VERSION`, 1.26.12 by default). The
archive's sha256 is pinned per architecture, and the build fails when the
download does not match. `GOTOOLCHAIN=local` keeps the image's Go the one
that runs.

## Why ubuntu:24.04

The host runs Ubuntu 24.04, so the base has the same glibc (2.39), git
(2.43.0) and bash (5.2.21). A dax built on the host with `go install` is
a binary the image can run, with no second build.

## Building

```sh
make -C images all      # builds the base, then the Go image
```

Building needs network access for the apt packages and the Go archive.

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
  flags. Bring the host up, or pin the image to the host's release by
  changing `GO_VERSION` and both sums in `go/Dockerfile` together.
- `user`: the host shows its name, the box none (`id -un` fails). The
  base removes `ubuntu:24.04`'s own `ubuntu` user at uid 1000, so the
  answer does not depend on whether the host's uid happens to be 1000.
- `git_identity`: the host has one in its git config; the box's home is a
  tmpfs, so the box has none.
- `nproc` under `kata`: 1 against the host's 32. A Kata VM has the vCPUs
  its configuration gives it. `parity.sh` passes no `--cpus`; the box
  does, and under Kata `--cpus 2` gives three vCPUs
  (`../docs/plans/proposals/box-host.md`, Runtimes).

## Not the image's to fix

These need dax or the machine running the box, not a change to the images:

- `user`: a name for the host's uid would need the host's passwd entry,
  mounted into the box read-only. That exposes the host's account names,
  so it is dax's decision, not the image's.
- `git_identity`: the box's git identity. Passing the host's identity into
  the box is dax's decision, since it is the user's data.
- `nproc` under `kata`: the vCPU count of the Kata VM, set by Kata's own
  configuration. Whether it should be expected is for the user to decide.
