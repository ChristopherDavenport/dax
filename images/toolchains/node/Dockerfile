# The Node.js fragment: Node.js with npm, and pnpm when PNPM_VERSION is
# set, at /usr/local/node, on the base or on the image before it. For a
# box whose work runs JavaScript or TypeScript.
#
# NODE_VERSION picks the release and has no default; PNPM_VERSION picks
# the pnpm to install on it. The Makefile takes both from the host, and
# the build fails when NODE_VERSION is empty. An empty PNPM_VERSION skips
# pnpm, so npm is the only package manager. The archive is checked against
# the release's SHASUMS256.txt, fetched from the same directory at build
# time, so no sum is written here.
ARG BASE=dax-workspace-base:latest
FROM ${BASE}

ARG NODE_VERSION
ARG PNPM_VERSION
ARG TARGETARCH

# npm prints an update notice on each run otherwise, which would end up in
# a box's command output.
ENV npm_config_update_notifier=false

# Node names its amd64 build x64, so the architecture is mapped first.
RUN set -eux; \
    [ -n "${NODE_VERSION}" ] || { echo "NODE_VERSION is empty: pass --build-arg NODE_VERSION=..." >&2; exit 1; }; \
    case "${TARGETARCH}" in \
      amd64) arch=x64 ;; \
      arm64) arch=arm64 ;; \
      *) echo "no Node.js archive for '${TARGETARCH}'" >&2; exit 1 ;; \
    esac; \
    base="https://nodejs.org/dist/v${NODE_VERSION}"; \
    file="node-v${NODE_VERSION}-linux-${arch}.tar.xz"; \
    curl -fsSL -o "/tmp/${file}" "${base}/${file}"; \
    curl -fsSL -o /tmp/SHASUMS256.txt "${base}/SHASUMS256.txt"; \
    line=$(grep " ${file}\$" /tmp/SHASUMS256.txt) || { echo "SHASUMS256.txt has no ${file}" >&2; exit 1; }; \
    cd /tmp; \
    echo "${line}" | sha256sum -c -; \
    mkdir -p /usr/local/node; \
    tar -C /usr/local/node --strip-components=1 -xJf "/tmp/${file}"; \
    rm "/tmp/${file}" /tmp/SHASUMS256.txt

ENV PATH=/usr/local/node/bin:$PATH

# The prefix is the Node directory, so pnpm's bin lands on the PATH above.
# The version is checked against the one asked for, since npm resolves a
# range as well as an exact version.
RUN set -eux; \
    if [ -n "${PNPM_VERSION}" ]; then \
      npm install -g --prefix /usr/local/node "pnpm@${PNPM_VERSION}"; \
      got=$(/usr/local/node/bin/pnpm --version); \
      [ "${got}" = "${PNPM_VERSION}" ] || { echo "pnpm reports ${got}, not ${PNPM_VERSION}" >&2; exit 1; }; \
    fi
