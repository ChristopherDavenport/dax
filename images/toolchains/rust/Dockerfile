# The Rust fragment: the Rust toolchain through rustup, on the base or on
# the image before it, for a box whose work builds Rust.
#
# RUST_VERSION picks the toolchain and has no default; the Makefile takes
# it from the host (`rustc --version`), and the build fails when it is
# empty. rustup-init is checked against the sum published beside it at
# build time, so no sum is written here.
ARG BASE=dax-workspace-base:latest
FROM ${BASE}

ARG RUST_VERSION
ARG TARGETARCH

# rustup installs into RUSTUP_HOME and CARGO_HOME at /usr/local, not under
# a user's home, so every user of the image can run the toolchain.
RUN set -eux; \
    [ -n "${RUST_VERSION}" ] || { echo "RUST_VERSION is empty: pass --build-arg RUST_VERSION=..." >&2; exit 1; }; \
    case "${TARGETARCH}" in \
      amd64) triple=x86_64-unknown-linux-gnu ;; \
      arm64) triple=aarch64-unknown-linux-gnu ;; \
      *) echo "no rustup-init for '${TARGETARCH}'" >&2; exit 1 ;; \
    esac; \
    cd /tmp; \
    base="https://static.rust-lang.org/rustup/dist/${triple}"; \
    curl -fsSL -o rustup-init "${base}/rustup-init"; \
    curl -fsSL -o rustup-init.sha256 "${base}/rustup-init.sha256"; \
    sum=$(awk '{ print $1 }' rustup-init.sha256); \
    echo "${sum}  rustup-init" | sha256sum -c -; \
    chmod +x rustup-init; \
    RUSTUP_HOME=/usr/local/rustup CARGO_HOME=/usr/local/cargo \
      ./rustup-init -y --no-modify-path --profile minimal --default-toolchain "${RUST_VERSION}"; \
    rm rustup-init rustup-init.sha256; \
    chmod -R a+rX /usr/local/rustup /usr/local/cargo

# The box sets CARGO_HOME to its own registry overlay, so the image's
# CARGO_HOME is only where the binaries live. RUSTUP_TOOLCHAIN makes rustup
# use the toolchain installed here, rather than download the one a
# project's rust-toolchain.toml names.
ENV RUSTUP_HOME=/usr/local/rustup PATH=/usr/local/cargo/bin:$PATH RUSTUP_TOOLCHAIN=${RUST_VERSION}
