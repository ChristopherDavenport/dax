# The Go fragment: the Go toolchain at /usr/local/go, on the base or on the
# image before it, for a box whose work builds Go.
#
# GO_VERSION picks the release and has no default: the Makefile takes it
# from the host (`go env GOVERSION`), and the build fails when it is empty.
# The archive's sha256 is not written here, since the version is not known
# to this file: it is read from go.dev's release list at build time. The
# build fails when that list has no sum for this release and architecture,
# and when the download does not match the sum.
ARG BASE=dax-workspace-base:latest
FROM ${BASE}

ARG GO_VERSION
ARG TARGETARCH

# The release list is pretty-printed JSON. Each file is an object whose
# "filename" line comes before its "sha256" line, so awk takes the first
# sha256 after the line that names this archive.
RUN set -eux; \
    [ -n "${GO_VERSION}" ] || { echo "GO_VERSION is empty: pass --build-arg GO_VERSION=..." >&2; exit 1; }; \
    case "${TARGETARCH}" in \
      amd64|arm64) ;; \
      *) echo "no Go archive for '${TARGETARCH}'" >&2; exit 1 ;; \
    esac; \
    file="go${GO_VERSION}.linux-${TARGETARCH}.tar.gz"; \
    curl -fsSL -o /tmp/go-releases.json 'https://go.dev/dl/?mode=json&include=all'; \
    sha=$(awk -v f="${file}" 'index($0, "\"filename\": \"" f "\"") { hit = 1; next } hit && /"sha256":/ { gsub(/.*"sha256": *"|".*/, ""); print; exit }' /tmp/go-releases.json); \
    [ -n "${sha}" ] || { echo "go.dev lists no ${file}" >&2; exit 1; }; \
    curl -fsSL -o /tmp/go.tar.gz "https://go.dev/dl/${file}"; \
    echo "${sha}  /tmp/go.tar.gz" | sha256sum -c -; \
    tar -C /usr/local -xzf /tmp/go.tar.gz; \
    rm /tmp/go.tar.gz /tmp/go-releases.json

# GOTOOLCHAIN=local: the image's Go is the one that runs; a module's
# go line never fetches another.
ENV PATH=/usr/local/go/bin:$PATH GOTOOLCHAIN=local GOPATH=/home/dax/go
