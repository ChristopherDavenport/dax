# dax-workspace-go: the base with the Go toolchain, for a box whose work
# builds Go.
#
# GO_VERSION picks the release. The archive's sha256 is pinned per
# architecture, taken from https://go.dev/dl/?mode=json&include=all. When
# GO_VERSION changes, change both sums too: the build fails on a mismatch,
# and on an architecture with no sum here.
ARG BASE=dax-workspace-base:latest
FROM ${BASE}

ARG GO_VERSION=1.26.12
ARG GO_SHA256_AMD64=625e6b3f7170876645a980a9c5813c1bba8b3182ba2d06f002b8dcbb599b9f1f
ARG GO_SHA256_ARM64=f9d17b1a3568a74cf5ff519f43de64dd6b90460fb0fc875324b3df8aba991428
ARG TARGETARCH

RUN set -eux; \
    case "${TARGETARCH}" in \
      amd64) sha="${GO_SHA256_AMD64}" ;; \
      arm64) sha="${GO_SHA256_ARM64}" ;; \
      *) echo "no Go archive pinned for '${TARGETARCH}'" >&2; exit 1 ;; \
    esac; \
    [ -n "${sha}" ] || { echo "no sha256 pinned for go${GO_VERSION} on ${TARGETARCH}" >&2; exit 1; }; \
    curl -fsSL -o /tmp/go.tar.gz "https://go.dev/dl/go${GO_VERSION}.linux-${TARGETARCH}.tar.gz"; \
    echo "${sha}  /tmp/go.tar.gz" | sha256sum -c -; \
    tar -C /usr/local -xzf /tmp/go.tar.gz; \
    rm /tmp/go.tar.gz

# GOTOOLCHAIN=local: the image's Go is the one that runs; a module's
# go line never fetches another.
ENV PATH=/usr/local/go/bin:$PATH GOTOOLCHAIN=local GOPATH=/home/dax/go
