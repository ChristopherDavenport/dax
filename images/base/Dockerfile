# dax-workspace-base: the image a box's commands run in.
#
# ubuntu:24.04, pinned by digest (the tag at the time of pinning is below).
# The host runs Ubuntu 24.04, so this image's glibc, git and bash are the
# host's, and a dax built on the host runs in the box.
#
# ubuntu:24.04
FROM ubuntu@sha256:168a88cc61bdd95c8f871e3903d4e0a525e340c2b28a70dadd6d1503ecc7c391

# gcc and libc6-dev are the C compiler and the glibc headers: cgo needs
# them, so `go test -race` builds, and Rust's linker runs cc. They are in
# the base so every toolchain fragment on top has them.
RUN DEBIAN_FRONTEND=noninteractive apt-get update \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
      bash \
      git \
      ca-certificates \
      coreutils \
      findutils \
      grep \
      sed \
      gawk \
      diffutils \
      patch \
      make \
      curl \
      procps \
      less \
      openssh-client \
      xz-utils \
      unzip \
      tzdata \
      gcc \
      libc6-dev \
 && rm -rf /var/lib/apt/lists/*

# The box runs as the host's uid, with HOME on a tmpfs, so no user is made
# here, and ubuntu's own user (uid 1000) is removed: otherwise a host uid
# of 1000 would be named "ubuntu" in the box, and any other uid nothing.
RUN userdel --remove ubuntu

# The box sets HOME and GOPATH itself; these are the same values for
# an image run on its own.
ENV LANG=C.UTF-8 LC_ALL=C.UTF-8 HOME=/home/dax

# The box mounts a tmpfs on /home/dax; this directory is its mount point,
# and it is writable by any uid when the image is run alone.
RUN mkdir -p /home/dax && chmod 1777 /home/dax

WORKDIR /home/dax
CMD ["sleep", "infinity"]
